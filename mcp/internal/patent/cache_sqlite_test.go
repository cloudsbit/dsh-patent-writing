package patent

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestMain disables the persistent cache for the package's existing tests so
// they never touch the user's real cache DB (~/.cache/go-patent-mcp/cache.db).
// Tests that exercise the SQLite layer set PATENT_CACHE_PATH to a temp dir.
func TestMain(m *testing.M) {
	if os.Getenv("PATENT_CACHE_DISABLED") == "" {
		os.Setenv("PATENT_CACHE_DISABLED", "1")
	}
	os.Exit(m.Run())
}

func TestSQLiteCachePutGetPersistsAcrossReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "cache.db")
	c, err := openSQLiteCache(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	// Use the real clock: openSQLiteCache prunes expired rows with time.Now().
	now := time.Now().Truncate(time.Second)
	body := []byte(`{"results":[1,2,3]}`)
	c.put("k1", "https://example.test/q?x=1", body, 24*time.Hour, now)

	got, exp, ok := c.get("k1", now.Add(time.Hour))
	if !ok || !bytes.Equal(got, body) {
		t.Fatalf("get after put: ok=%v body=%q", ok, got)
	}
	if want := now.Add(24 * time.Hour); !exp.Equal(want) {
		t.Fatalf("expiry = %v, want %v", exp, want)
	}
	c.close()

	// Reopen: the row must still be there (a new session/process).
	c2, err := openSQLiteCache(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer c2.close()
	got, _, ok = c2.get("k1", now.Add(2*time.Hour))
	if !ok || !bytes.Equal(got, body) {
		t.Fatalf("get after reopen: ok=%v body=%q", ok, got)
	}
	var hits int
	if err := c2.db.QueryRow(`SELECT hits FROM cache WHERE key = 'k1'`).Scan(&hits); err != nil {
		t.Fatalf("hits query: %v", err)
	}
	if hits != 2 {
		t.Fatalf("hits = %d, want 2 (one get before close, one after)", hits)
	}
	entries, bytesUsed, err := c2.stats()
	if err != nil || entries != 1 || bytesUsed != int64(len(body)) {
		t.Fatalf("stats = (%d, %d, %v), want (1, %d, nil)", entries, bytesUsed, err, len(body))
	}
}

func TestSQLiteCacheExpiredRowsAreMissesAndPruned(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.db")
	c, err := openSQLiteCache(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer c.close()
	now := time.Unix(1_700_000_000, 0)
	c.put("short", "", []byte("x"), time.Minute, now)
	c.put("long", "", []byte("y"), time.Hour, now)

	if _, _, ok := c.get("short", now.Add(2*time.Minute)); ok {
		t.Fatal("expired entry returned as hit")
	}
	if got, _, ok := c.get("long", now.Add(2*time.Minute)); !ok || string(got) != "y" {
		t.Fatal("unexpired entry must still hit")
	}
	entries, _, _ := c.stats()
	if entries != 1 {
		t.Fatalf("entries after expired get = %d, want 1", entries)
	}

	// Reopen with a clock past both TTLs: pruneExpired drops everything.
	c.now = func() time.Time { return now.Add(2 * time.Hour) }
	c.close()
	c2, err := openSQLiteCache(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer c2.close()
	entries, _, _ = c2.stats()
	if entries != 0 {
		t.Fatalf("entries after prune on open = %d, want 0", entries)
	}
}

func TestSQLiteCacheEvictsBeyondMaxRows(t *testing.T) {
	c, err := openSQLiteCache(filepath.Join(t.TempDir(), "cache.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer c.close()
	now := time.Unix(1_700_000_000, 0)
	for i := 0; i < cacheDBMaxRows+10; i++ {
		c.put(strings.Repeat("k", 1)+string(rune('a'+i%26))+time.Unix(int64(i), 0).Format("150405.000"), "", []byte("b"), time.Hour, now)
	}
	entries, _, err := c.stats()
	if err != nil {
		t.Fatalf("stats: %v", err)
	}
	if entries > cacheDBMaxRows {
		t.Fatalf("entries = %d, want <= %d", entries, cacheDBMaxRows)
	}
}

func TestGuardRehydratesFromSQLiteAcrossInstances(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.db")
	t.Setenv("PATENT_CACHE_PATH", path)
	t.Setenv("PATENT_CACHE_DISABLED", "")

	g1 := newGuardInterval(time.Second)
	if g1.store == nil {
		t.Fatal("g1 store = nil, want persistent store")
	}
	key := cacheKey("https://patents.google.com/xhr/query?url=q%3Dtest")
	body := []byte(`{"results":{"total_num_results":1}}`)
	g1.cachePutURL(key, "https://patents.google.com/xhr/query?url=q%3Dtest", body, time.Hour)
	g1.store.close()

	// A second guard (new process / session) has an empty memory cache and
	// must answer from the SQLite file, rehydrating memory.
	g2 := newGuardInterval(time.Second)
	if g2.store == nil {
		t.Fatal("g2 store = nil")
	}
	defer g2.store.close()
	got, ok := g2.cacheGet(key)
	if !ok || !bytes.Equal(got, body) {
		t.Fatalf("g2.cacheGet = (%q, %v), want cached body", got, ok)
	}
	if _, inMem := g2.cache[key]; !inMem {
		t.Fatal("persistent hit must rehydrate the in-memory cache")
	}
	st := g2.cacheStats()
	if !st.Persistent || st.Path != path || st.Entries != 1 || st.Bytes != int64(len(body)) {
		t.Fatalf("cacheStats = %+v", st)
	}
}

func TestGuardPersistentCacheDisabledByEnv(t *testing.T) {
	t.Setenv("PATENT_CACHE_PATH", "")
	t.Setenv("PATENT_CACHE_DISABLED", "1")
	g := newGuardInterval(time.Second)
	if g.store != nil {
		t.Fatal("store must be nil when PATENT_CACHE_DISABLED=1")
	}
	if st := g.cacheStats(); st.Persistent {
		t.Fatalf("cacheStats = %+v, want persistent=false", st)
	}
	// In-memory cache still works.
	g.cachePut("k", []byte("v"), time.Hour)
	if got, ok := g.cacheGet("k"); !ok || string(got) != "v" {
		t.Fatal("in-memory cache must still work without the persistent layer")
	}
}

func TestDefaultCachePath(t *testing.T) {
	t.Setenv("PATENT_CACHE_PATH", "")
	t.Setenv("PATENT_CACHE_DISABLED", "")
	p := defaultCachePath()
	if p == "" {
		t.Skip("os.UserCacheDir unavailable in this environment")
	}
	if !strings.HasSuffix(p, filepath.Join("go-patent-mcp", "cache.db")) {
		t.Fatalf("defaultCachePath = %q", p)
	}
	t.Setenv("PATENT_CACHE_PATH", "off")
	if c, err := openSQLiteCache(defaultCachePath()); c != nil || err != nil {
		t.Fatalf("off path: cache=%v err=%v, want nil,nil", c, err)
	}
}
