package patent

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// Diagnose runs low-frequency, cached connectivity probes against the proxy
// path and both Google hosts to separate "proxy/network broken" from "Google
// Patents domain-specific failure". Results are cached for 5 minutes so the
// tool can never be used as a retry channel against a blocked upstream, and
// probes carry no cookies or credentials.
const diagnoseTTL = 5 * time.Minute

// Diagnosis is the agent-facing output of diagnose_patent_provider.
type Diagnosis struct {
	Provider               string `json:"provider"`
	CheckedAt              string `json:"checked_at"`
	CachedForSecs          int    `json:"cached_for_secs"`
	ProxyConfigured        bool   `json:"proxy_configured"`
	ProxyHost              string `json:"proxy_host,omitempty"`
	ProxyConnectivity      string `json:"proxy_connectivity"` // ok | unreachable | not_configured
	GoogleComStatus        int    `json:"google_com_status"`
	PatentsGoogleComStatus int    `json:"patents_google_com_status"`
	CircuitBreaker         string `json:"circuit_breaker"` // closed | open
	RetryAfterSecs         int    `json:"retry_after_secs,omitempty"`
	BreakerReason          string `json:"breaker_reason,omitempty"`
	Diagnosis              string `json:"diagnosis"`
	Detail                 string `json:"detail,omitempty"`
}

// Human-readable diagnosis values:
//   proxy_not_configured          — no proxy env; direct egress likely fails in restricted networks
//   network_or_proxy_failure      — even google.com is unreachable through the current path
//   domain_specific_upstream_failure — google.com fine, patents.google.com refusing: domain-level
//                                    block or endpoint-specific restriction; do NOT conclude the
//                                    whole proxy/IP is dead and do not retry patents endpoints
//   upstream_ok                   — patents.google.com answers 200
//   breaker_cooldown              — upstream answers 200 but the breaker is still pausing requests

var (
	diagMu      sync.Mutex
	diagCache   *Diagnosis
	diagExpires time.Time
)

func (c *Client) diagnoseGoogle(ctx context.Context) *Diagnosis {
	diagMu.Lock()
	defer diagMu.Unlock()
	if diagCache != nil && time.Now().Before(diagExpires) {
		return diagCache
	}
	d := c.runDiagnosis(ctx)
	diagCache = d
	diagExpires = time.Now().Add(diagnoseTTL)
	return d
}

// Diagnose implements Provider: it maps the Google-specific diagnosis into the
// provider-agnostic status used by the router.
func (c *Client) Diagnose(ctx context.Context) ProviderStatus {
	d := c.diagnoseGoogle(ctx)
	available := d.Diagnosis == "upstream_ok" || d.Diagnosis == "breaker_cooldown"
	return ProviderStatus{
		Provider:               "google_patents",
		Configured:             true,
		Available:              available,
		CircuitBreaker:         d.CircuitBreaker,
		RetryAfterSecs:         d.RetryAfterSecs,
		Diagnosis:              d.Diagnosis,
		Detail:                 d.Detail,
		GoogleComStatus:        d.GoogleComStatus,
		PatentsGoogleComStatus: d.PatentsGoogleComStatus,
	}
}

func (c *Client) runDiagnosis(ctx context.Context) *Diagnosis {
	d := &Diagnosis{
		Provider:      "google_patents",
		CheckedAt:     nowUTC(),
		CachedForSecs: int(diagnoseTTL.Seconds()),
	}
	// 1. proxy configuration (host only — never credentials)
	proxyURL := firstProxyEnv()
	if proxyURL == "" {
		d.ProxyConnectivity = "not_configured"
		d.Diagnosis = "proxy_not_configured"
		d.Detail = "no HTTPS_PROXY/HTTP_PROXY/ALL_PROXY in the MCP process environment"
	} else {
		d.ProxyConfigured = true
		if u, err := url.Parse(proxyURL); err == nil && u.Host != "" {
			d.ProxyHost = u.Host
		}
	}
	// 2. probes share the proxy-aware transport; 10s cap each
	probeClient := &http.Client{Timeout: 10 * time.Second, Transport: c.httpClient.Transport}
	statusOf := func(target string) int {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return 0
		}
		req.Header.Set("User-Agent", c.userAgent)
		resp, err := probeClient.Do(req)
		if err != nil {
			return 0
		}
		defer resp.Body.Close()
		_, _ = io_CopyDiscard(resp.Body)
		return resp.StatusCode
	}
	d.GoogleComStatus = statusOf("https://www.google.com/generate_204")
	if d.GoogleComStatus == 0 {
		d.GoogleComStatus = statusOf("https://www.google.com/")
	}
	d.PatentsGoogleComStatus = statusOf("https://patents.google.com/")
	// 3. shared circuit breaker state (same state as search/detail tools)
	open, secs, reason := c.guard.breakerState()
	if open {
		d.CircuitBreaker = "open"
		d.RetryAfterSecs = secs
		d.BreakerReason = reason
	} else {
		d.CircuitBreaker = "closed"
	}
	// 4. classify
	switch {
	case d.ProxyConfigured && d.GoogleComStatus == 0:
		d.ProxyConnectivity = "unreachable"
		d.Diagnosis = "network_or_proxy_failure"
		d.Detail = "google.com unreachable through the configured proxy path; check proxy host/port/rules before blaming the upstream"
	case !d.ProxyConfigured && d.GoogleComStatus == 0:
		d.Diagnosis = "proxy_not_configured"
		d.Detail = "google.com unreachable and no proxy configured: direct egress is failing"
	case d.PatentsGoogleComStatus == http.StatusOK:
		d.ProxyConnectivity = "ok"
		if open {
			d.Diagnosis = "breaker_cooldown"
			d.Detail = "patents.google.com answers 200 but the shared circuit breaker is still pausing requests; wait out retry_after_secs"
		} else {
			d.Diagnosis = "upstream_ok"
		}
	case d.GoogleComStatus >= 200 && d.GoogleComStatus < 400:
		d.ProxyConnectivity = "ok"
		d.Diagnosis = "domain_specific_upstream_failure"
		d.Detail = fmt.Sprintf("google.com=%d but patents.google.com=%d: the proxy path works; the failure is specific to the patents domain or its request policy — not evidence that the whole IP/proxy is dead; do not retry patents endpoints before retry_after_secs elapses",
			d.GoogleComStatus, d.PatentsGoogleComStatus)
	default:
		d.ProxyConnectivity = "ok"
		d.Diagnosis = "network_or_proxy_failure"
		d.Detail = fmt.Sprintf("google.com=%d patents.google.com=%d; both probes failed through the proxy", d.GoogleComStatus, d.PatentsGoogleComStatus)
	}
	return d
}

// firstProxyEnv mirrors Go's proxy selection order and reports what the HTTP
// client actually uses; value is returned raw but only Host is ever emitted.
func firstProxyEnv() string {
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		if v := os.Getenv(k); strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// io_CopyDiscard drains and discards a response body so the connection can be
// reused without buffering the payload.
func io_CopyDiscard(r interface{ Read([]byte) (int, error) }) (int64, error) {
	buf := make([]byte, 8192)
	var total int64
	for {
		n, err := r.Read(buf)
		total += int64(n)
		if err != nil {
			return total, nil // io.EOF or any read error ends the drain
		}
	}
}
