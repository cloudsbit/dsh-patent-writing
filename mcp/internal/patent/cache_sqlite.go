package patent

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite" // pure-Go SQLite driver: no CGO, cross-compiles with CGO_ENABLED=0
)

// The persistent response cache is one SQLite file shared by every session /
// process that runs this MCP server. It stores the same bodies the in-memory
// guard cache holds (keyed by the sha256 of the request URL), so searches and
// patent details survive a restart instead of re-hitting the upstream — which
// is exactly what the rate limiter and circuit breaker exist to avoid.
//
// Configuration (environment):
//
//	PATENT_CACHE_PATH      database file; "off" disables the persistent layer
//	PATENT_CACHE_DISABLED  "1"/"true" disables the persistent layer
//
// Default: <os.UserCacheDir()>/go-patent-mcp/cache.db (Linux ~/.cache/...,
// macOS ~/Library/Caches/..., Windows %LocalAppData%\...). The in-memory
// layer stays as the hot path; the DB is consulted only on a memory miss and
// rehydrates the memory entry with the remaining TTL.
//
// Concurrency: WAL journal + busy_timeout(5000) let several processes read and
// write the same file; the database/sql pool is limited to one connection
// because SQLite allows a single writer and per-connection PRAGMAs (busy_timeout)
// must stay in effect. Writes are one row per cached response.
const (
	cacheDBMaxRows  = 2000 // hard bound on stored responses; oldest rows are evicted
	cacheDBFilename = "cache.db"
)

// CacheStats is the persistent cache layer's state, surfaced in diagnostics.
type CacheStats struct {
	Persistent bool   `json:"persistent"`
	Path       string `json:"path,omitempty"`
	Entries    int    `json:"entries"`
	Bytes      int64  `json:"bytes"`
}

type sqliteCache struct {
	db   *sql.DB
	path string
	mu   sync.Mutex // serializes writes from this process
	now  func() time.Time
}

const cacheSchemaCache = `CREATE TABLE IF NOT EXISTS cache (
	key        TEXT PRIMARY KEY,
	url        TEXT NOT NULL DEFAULT '',
	body       BLOB NOT NULL,
	created_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	hits       INTEGER NOT NULL DEFAULT 0
)`

const cacheSchemaExpires = `CREATE INDEX IF NOT EXISTS idx_cache_expires ON cache(expires_at)`
const cacheSchemaCreated = `CREATE INDEX IF NOT EXISTS idx_cache_created ON cache(created_at)`

// defaultCachePath resolves the configured database path; "" disables the
// persistent layer.
func defaultCachePath() string {
	if v := strings.TrimSpace(os.Getenv("PATENT_CACHE_PATH")); v != "" {
		return v
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("PATENT_CACHE_DISABLED"))) {
	case "1", "true", "yes", "on":
		return ""
	}
	dir, err := os.UserCacheDir()
	if err != nil || dir == "" {
		return ""
	}
	return filepath.Join(dir, "go-patent-mcp", cacheDBFilename)
}

// sqliteDSN builds the URI filename with per-connection PRAGMAs. The path is
// escaped only for the characters that would terminate the URI (?, #, %).
func sqliteDSN(path string) string {
	p := filepath.ToSlash(path)
	p = strings.NewReplacer("%", "%25", "?", "%3F", "#", "%23").Replace(p)
	return "file:" + p + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
}

// openSQLiteCache opens (creating if needed) the persistent cache. A "" or
// "off" path returns (nil, nil): the persistent layer is simply disabled.
func openSQLiteCache(path string) (*sqliteCache, error) {
	if path == "" || strings.EqualFold(strings.TrimSpace(path), "off") {
		return nil, nil
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create cache dir %s: %w", dir, err)
		}
	}
	db, err := sql.Open("sqlite", sqliteDSN(path))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	for _, stmt := range []string{cacheSchemaCache, cacheSchemaExpires, cacheSchemaCreated} {
		if _, err := db.Exec(stmt); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("init cache schema: %w", err)
		}
	}
	c := &sqliteCache{db: db, path: path, now: time.Now}
	c.pruneExpired()
	return c, nil
}

// get returns the cached body for key if present and unexpired, together with
// its absolute expiry (so the caller can rehydrate the memory layer with the
// remaining TTL).
func (s *sqliteCache) get(key string, now time.Time) ([]byte, time.Time, bool) {
	if s == nil || s.db == nil {
		return nil, time.Time{}, false
	}
	var body []byte
	var expires int64
	if err := s.db.QueryRow(`SELECT body, expires_at FROM cache WHERE key = ?`, key).Scan(&body, &expires); err != nil {
		return nil, time.Time{}, false
	}
	exp := time.Unix(expires, 0)
	if !exp.After(now) {
		s.mu.Lock()
		_, _ = s.db.Exec(`DELETE FROM cache WHERE key = ? AND expires_at <= ?`, key, now.Unix())
		s.mu.Unlock()
		return nil, time.Time{}, false
	}
	s.mu.Lock()
	_, _ = s.db.Exec(`UPDATE cache SET hits = hits + 1 WHERE key = ?`, key)
	s.mu.Unlock()
	return body, exp, true
}

// put stores body under key with the given TTL, pruning expired rows and
// evicting the oldest rows beyond cacheDBMaxRows.
func (s *sqliteCache) put(key, rawURL string, body []byte, ttl time.Duration, now time.Time) {
	if s == nil || s.db == nil || ttl <= 0 {
		return
	}
	exp := now.Add(ttl)
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.db.Exec(`INSERT INTO cache (key, url, body, created_at, expires_at, hits)
		VALUES (?, ?, ?, ?, ?, 0)
		ON CONFLICT(key) DO UPDATE SET
			url = excluded.url, body = excluded.body,
			created_at = excluded.created_at, expires_at = excluded.expires_at, hits = 0`,
		key, rawURL, body, now.Unix(), exp.Unix()); err != nil {
		return
	}
	_, _ = s.db.Exec(`DELETE FROM cache WHERE expires_at <= ?`, now.Unix())
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM cache`).Scan(&n); err == nil && n > cacheDBMaxRows {
		_, _ = s.db.Exec(`DELETE FROM cache WHERE key IN (SELECT key FROM cache ORDER BY created_at ASC LIMIT ?)`, n-cacheDBMaxRows)
	}
}

func (s *sqliteCache) pruneExpired() {
	if s == nil || s.db == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _ = s.db.Exec(`DELETE FROM cache WHERE expires_at <= ?`, s.now().Unix())
}

// stats reports row count and payload size for diagnostics.
func (s *sqliteCache) stats() (entries int, bytes int64, err error) {
	if s == nil || s.db == nil {
		return 0, 0, nil
	}
	err = s.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(LENGTH(body)), 0) FROM cache`).Scan(&entries, &bytes)
	return entries, bytes, err
}

func (s *sqliteCache) close() {
	if s == nil || s.db == nil {
		return
	}
	_ = s.db.Close()
}
