package patent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand"
	"sync"
	"time"
)

// The guard bundles the four upstream-protection layers every Google Patents
// request goes through, shared by ALL tools so the total request volume to the
// proxy exit IP stays low:
//
//  1. cache        — repeat queries/details are answered without touching Google
//  2. singleflight — identical in-flight requests share one upstream call
//  3. rate limiter — global concurrency 1 + minimum spacing between requests
//  4. circuit breaker — 503/429 responses pause ALL upstream traffic with
//     escalating pauses instead of retrying into a blocking IP ban
const (
	rateInterval    = 10 * time.Second  // minimum spacing between upstream requests
	cacheTTLSearch  = 24 * time.Hour    // search results are stable enough for a day
	cacheTTLDetail  = 7 * 24 * time.Hour // granted patent pages rarely change weekly
	breakerStep1    = 60 * time.Second  // first 503/429
	breakerStep2    = 3 * time.Minute   // consecutive 2nd
	breakerStep3    = 10 * time.Minute  // consecutive 3rd
	breakerStepMax  = 30 * time.Minute  // sustained failures
	backoffBase     = 15 * time.Second  // within-request retry base delay
	backoffMax      = 2 * time.Minute   // cap; the breaker handles long pauses
)

var errCircuitOpen = errors.New("circuit open")

type cacheEntry struct {
	body     []byte
	expires  time.Time
}

type flight struct {
	done chan struct{}
	body []byte
	err  error
}

type guard struct {
	mu          sync.Mutex
	interval    time.Duration      // minimum spacing between upstream requests
	nextAllowed time.Time          // rate limiter: earliest next request
	openUntil   time.Time          // circuit breaker: no requests before this
	openReason  string             // why the circuit is open (surfaced to caller)
	consec503   int                // consecutive 5xx/429 responses
	cache       map[string]cacheEntry
	flights     map[string]*flight
}

func newGuard() *guard { return newGuardInterval(rateInterval) }

func newGuardInterval(interval time.Duration) *guard {
	if interval <= 0 {
		interval = rateInterval
	}
	return &guard{
		interval: interval,
		cache:    make(map[string]cacheEntry),
		flights:  make(map[string]*flight),
	}
}

// wait blocks until the rate limiter allows a request and the circuit breaker
// is closed. It fails fast (with the trip reason) while the circuit is open —
// callers surface the message instead of hanging into their own timeouts.
func (g *guard) wait(ctx context.Context) error {
	for {
		g.mu.Lock()
		now := time.Now()
		if !g.openUntil.IsZero() && now.Before(g.openUntil) {
			reason := g.openReason
			remain := g.openUntil.Sub(now).Round(time.Second)
			g.mu.Unlock()
			return fmt.Errorf("circuit breaker open for %s (pause after %s); not retrying into upstream block — try again later", remain, reason)
		}
		if !g.openUntil.IsZero() && !now.Before(g.openUntil) {
			// half-open: allow one probe; keep counters until it succeeds
			g.openUntil = time.Time{}
		}
		if now.Before(g.nextAllowed) {
			delay := g.nextAllowed.Sub(now)
			g.mu.Unlock()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(delay):
			}
			continue
		}
		g.nextAllowed = now.Add(g.interval)
		g.mu.Unlock()
		return ctx.Err()
	}
}

// trip records a 503/429 (or a Retry-After hint) and pauses all upstream
// traffic with an escalating pause. repeatPause > 0 overrides the escalation.
func (g *guard) trip(reason string, repeatPause time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.consec503++
	pause := repeatPause
	if pause <= 0 {
		switch g.consec503 {
		case 1:
			pause = breakerStep1
		case 2:
			pause = breakerStep2
		case 3:
			pause = breakerStep3
		default:
			pause = breakerStepMax
		}
	}
	g.openUntil = time.Now().Add(pause)
	g.openReason = fmt.Sprintf("%s (pause %s, consecutive failures %d)", reason, pause, g.consec503)
}

// success closes the circuit and resets the failure counter after a 200.
func (g *guard) success() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.consec503 = 0
	g.openUntil = time.Time{}
	g.openReason = ""
}

// cacheGet returns a cached body for key if present and unexpired.
func (g *guard) cacheGet(key string) ([]byte, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	e, ok := g.cache[key]
	if !ok || time.Now().After(e.expires) {
		if ok {
			delete(g.cache, key)
		}
		return nil, false
	}
	return e.body, true
}

// cachePut stores a body under key with the given TTL.
func (g *guard) cachePut(key string, body []byte, ttl time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	// bound the cache so a long-lived process cannot grow without limit
	for len(g.cache) >= 512 {
		for k := range g.cache {
			delete(g.cache, k)
			break
		}
	}
	g.cache[key] = cacheEntry{body: body, expires: time.Now().Add(ttl)}
}

// singleflight collapses concurrent identical requests into one upstream call.
func (g *guard) singleflight(ctx context.Context, key string, fn func() ([]byte, error)) ([]byte, error) {
	g.mu.Lock()
	if f, ok := g.flights[key]; ok {
		g.mu.Unlock()
		select {
		case <-f.done:
			return f.body, f.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	f := &flight{done: make(chan struct{})}
	g.flights[key] = f
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		delete(g.flights, key)
		g.mu.Unlock()
		close(f.done)
	}()
	f.body, f.err = fn()
	return f.body, f.err
}

// retryDelay returns the exponential backoff for attempt with 0–20% jitter so
// concurrent jobs do not re-synchronize on the same retry instant.
func retryDelay(attempt int) time.Duration {
	delay := backoffBase << min(attempt, 10)
	if delay > backoffMax || delay <= 0 {
		delay = backoffMax
	}
	jitter := time.Duration(rand.Float64() * float64(delay) * 0.2)
	return delay + jitter
}

func cacheKey(rawURL string) string {
	sum := sha256.Sum256([]byte(rawURL))
	return hex.EncodeToString(sum[:])
}

// breakerState reports the shared circuit breaker so tool handlers can embed
// remaining pause time into structured errors instead of the agent guessing.
func (g *guard) breakerState() (open bool, remainingSecs int, reason string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.openUntil.IsZero() {
		return false, 0, ""
	}
	now := time.Now()
	if !now.Before(g.openUntil) {
		return false, 0, ""
	}
	return true, int(g.openUntil.Sub(now).Round(time.Second).Seconds()) + 1, g.openReason
}

