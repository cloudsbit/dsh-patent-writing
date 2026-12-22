package patent

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Router fans a request out to the configured providers in order and fails
// over to the next one when a provider is unavailable (transport error, HTTP
// error, challenge page, parse failure, or open circuit breaker). A provider
// that answers successfully — including a valid zero-result answer — ends the
// failover: an empty result list is data, never a reason to try another source.
//
// The router never rotates proxies, never retries into a blocked upstream and
// never scrapes a source whose terms forbid automation; each provider owns its
// own protection layer (cache, singleflight, rate limiter, breaker).
type Router struct {
	providers []Provider

	mu        sync.Mutex
	diagCache *MultiDiagnosis
	diagUntil time.Time
}

// NewRouter builds a router over the given providers in priority order.
func NewRouter(providers ...Provider) *Router {
	return &Router{providers: providers}
}

// Providers returns the configured provider list in priority order.
func (r *Router) Providers() []Provider { return r.providers }

// Close releases resources held by the providers (persistent cache handles).
func (r *Router) Close() {
	for _, p := range r.providers {
		if c, ok := p.(interface{ Close() }); ok {
			c.Close()
		}
	}
}

// MultiDiagnosis is the router-level diagnosis output: the union of every
// provider's status plus the shared proxy path information.
type MultiDiagnosis struct {
	Provider               string           `json:"provider"`
	CheckedAt              string           `json:"checked_at"`
	CachedForSecs          int              `json:"cached_for_secs"`
	ProxyConfigured        bool             `json:"proxy_configured"`
	ProxyHost              string           `json:"proxy_host,omitempty"`
	ProxyConnectivity      string           `json:"proxy_connectivity"`
	GoogleComStatus        int              `json:"google_com_status,omitempty"`
	PatentsGoogleComStatus int              `json:"patents_google_com_status,omitempty"`
	CircuitBreaker         string           `json:"circuit_breaker,omitempty"`
	RetryAfterSecs         int              `json:"retry_after_secs,omitempty"`
	ActiveProvider         string           `json:"active_provider,omitempty"`
	Providers              []ProviderStatus `json:"providers"`
	Diagnosis              string           `json:"diagnosis"`
	Detail                 string           `json:"detail,omitempty"`
	Cache                  *CacheStats      `json:"cache,omitempty"`
}

// Diagnose probes every provider (each with its own 5-minute cache) and
// summarizes whether any source is currently usable.
func (r *Router) Diagnose(ctx context.Context) *MultiDiagnosis {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.diagCache != nil && time.Now().Before(r.diagUntil) {
		return r.diagCache
	}
	d := &MultiDiagnosis{
		Provider:      "router",
		CheckedAt:     nowUTC(),
		CachedForSecs: int(diagnoseTTL.Seconds()),
	}
	if p := firstProxyEnv(); p != "" {
		d.ProxyConfigured = true
		if u, err := url.Parse(p); err == nil && u.Host != "" {
			d.ProxyHost = u.Host
		}
	}
	var active string
	var google *ProviderStatus
	configured := 0
	for _, p := range r.providers {
		if d.Cache == nil {
			if cs, ok := p.(interface{ CacheStats() *CacheStats }); ok {
				d.Cache = cs.CacheStats()
			}
		}
		st := p.Diagnose(ctx)
		if st.Configured {
			configured++
		}
		if st.Available && active == "" {
			active = st.Provider
		}
		if st.Provider == "google_patents" {
			copy := st
			google = &copy
		}
		d.Providers = append(d.Providers, st)
	}
	if google != nil {
		d.GoogleComStatus = google.GoogleComStatus
		d.PatentsGoogleComStatus = google.PatentsGoogleComStatus
		d.CircuitBreaker = google.CircuitBreaker
		d.RetryAfterSecs = google.RetryAfterSecs
	}
	switch {
	case !d.ProxyConfigured:
		d.ProxyConnectivity = "not_configured"
	case google != nil && google.GoogleComStatus == 0:
		d.ProxyConnectivity = "unreachable"
	default:
		d.ProxyConnectivity = "ok"
	}
	switch {
	case active != "":
		d.ActiveProvider = active
		d.Diagnosis = "upstream_ok"
	case configured == 0:
		d.Diagnosis = "providers_not_configured"
		d.Detail = "no patent provider is configured: set EPO_OPS_CONSUMER_KEY and EPO_OPS_CONSUMER_SECRET for EPO OPS; Google Patents needs no credentials but may be blocked"
	case configured == 1:
		for _, st := range d.Providers {
			if st.Configured {
				d.Diagnosis = st.Diagnosis
				d.Detail = st.Detail
				break
			}
		}
	default:
		d.Diagnosis = "all_providers_unavailable"
		d.Detail = "no configured provider is usable: " + summarizeStatuses(d.Providers)
	}
	r.diagCache = d
	r.diagUntil = time.Now().Add(diagnoseTTL)
	return d
}

func summarizeStatuses(statuses []ProviderStatus) string {
	parts := make([]string, 0, len(statuses))
	for _, st := range statuses {
		if !st.Configured {
			continue
		}
		parts = append(parts, fmt.Sprintf("%s=%s", st.Provider, st.Diagnosis))
	}
	return strings.Join(parts, "; ")
}

// Search queries the providers in priority order and returns the first
// successful answer. When every configured provider fails, the response
// carries one structured error plus the per-provider failure list.
func (r *Router) Search(ctx context.Context, opts SearchOptions) (SearchResponse, error) {
	var failures []ProviderFailure
	for _, p := range r.providers {
		if !p.Configured() {
			continue
		}
		resp, err := p.Search(ctx, opts)
		if err != nil && resp.Error == nil && !resp.Blocked {
			// caller/validation error: fail over would just repeat it
			return resp, err
		}
		if err == nil && !resp.Blocked && resp.Error == nil {
			if resp.Provider == "" {
				resp.Provider = p.Name()
			}
			resp.ProviderErrors = failures
			return resp, nil
		}
		failures = append(failures, searchFailure(p, resp, err))
	}
	return aggregateSearchFailure(opts, failures), nil
}

// FetchDetail queries the providers in priority order for one publication.
func (r *Router) FetchDetail(ctx context.Context, pub string, claimsLimit int) (DetailResponse, error) {
	var failures []ProviderFailure
	for _, p := range r.providers {
		if !p.Configured() {
			continue
		}
		resp, err := p.FetchDetail(ctx, pub, claimsLimit)
		if err != nil && resp.Error == nil && !resp.Blocked {
			return resp, err
		}
		if err == nil && !resp.Blocked && resp.Error == nil {
			if resp.Provider == "" {
				resp.Provider = p.Name()
			}
			resp.ProviderErrors = failures
			return resp, nil
		}
		failures = append(failures, detailFailure(p, resp, err))
	}
	return aggregateDetailFailure(pub, failures), nil
}

func searchFailure(p Provider, resp SearchResponse, err error) ProviderFailure {
	if resp.Error != nil {
		return failureFromError(p.Name(), resp.Error)
	}
	if err != nil {
		return failureFromError(p.Name(), &MCPError{
			Code: CodeAllProvidersUnavailable, Message: err.Error(), Provider: p.Name(), Retryable: true,
		})
	}
	return failureFromError(p.Name(), &MCPError{
		Code: CodeAllProvidersUnavailable, Message: resp.BlockedReason, Provider: p.Name(), Retryable: true,
	})
}

func detailFailure(p Provider, resp DetailResponse, err error) ProviderFailure {
	if resp.Error != nil {
		return failureFromError(p.Name(), resp.Error)
	}
	if err != nil {
		return failureFromError(p.Name(), &MCPError{
			Code: CodeAllProvidersUnavailable, Message: err.Error(), Provider: p.Name(), Retryable: true,
		})
	}
	return failureFromError(p.Name(), &MCPError{
		Code: CodeAllProvidersUnavailable, Message: resp.BlockedReason, Provider: p.Name(), Retryable: true,
	})
}

// aggregateError builds the router-level MCPError from provider failures. With
// a single failure the provider's code/retry_after_secs are preserved (so
// single-provider deployments keep their exact v0.8.0 contract); with several
// failures the code becomes PATENT_PROVIDERS_UNAVAILABLE and retry_after_secs
// is the longest remaining pause among retryable failures.
func aggregateError(failures []ProviderFailure) *MCPError {
	if len(failures) == 0 {
		return &MCPError{
			Code: CodeAllProvidersUnavailable, Provider: "router",
			Message: "no patent provider is configured", Retryable: false,
		}
	}
	if len(failures) == 1 {
		f := failures[0]
		return &MCPError{
			Code: f.Code, Message: f.Message, Provider: "router",
			Retryable: f.Retryable, RetryAfterSecs: f.RetryAfterSecs,
		}
	}
	parts := make([]string, 0, len(failures))
	anyRetryable := false
	maxRetry := 0
	for _, f := range failures {
		parts = append(parts, fmt.Sprintf("%s: %s", f.Provider, f.Code))
		if f.Retryable {
			anyRetryable = true
		}
		if f.RetryAfterSecs > maxRetry {
			maxRetry = f.RetryAfterSecs
		}
	}
	return &MCPError{
		Code:           CodeAllProvidersUnavailable,
		Message:        "all configured patent providers failed — " + strings.Join(parts, "; "),
		Provider:       "router",
		Retryable:      anyRetryable,
		RetryAfterSecs: maxRetry,
	}
}

func aggregateSearchFailure(opts SearchOptions, failures []ProviderFailure) SearchResponse {
	page := opts.Page
	if page < 1 {
		page = 1
	}
	errObj := aggregateError(failures)
	return SearchResponse{
		Query: opts.Query, Source: "router", RetrievedAt: nowUTC(), Page: page,
		PerPage: opts.Limit, Results: []Result{}, ParseOK: false, Blocked: true,
		BlockedReason: errObj.Message, Error: errObj, ProviderErrors: failures,
		Notice: defaultNotice,
	}
}

func aggregateDetailFailure(pub string, failures []ProviderFailure) DetailResponse {
	errObj := aggregateError(failures)
	return DetailResponse{
		PublicationNumber: pub, Source: "router", RetrievedAt: nowUTC(),
		ParseOK: false, Blocked: true, BlockedReason: errObj.Message,
		Error: errObj, ProviderErrors: failures, Notice: detailNotice,
	}
}
