package patent

import "context"

// Version is the MCP server / binary version, shared with the User-Agent.
const Version = "0.10.0"

// Provider is one patent data source behind the MCP tools. The router treats
// every provider as potentially unavailable: it fails over to the next source
// only when a provider errors or reports blocked, NEVER when it returns a
// valid (possibly empty) answer — a zero-result answer is data, not failure.
type Provider interface {
	// Name is the stable identifier used in responses and diagnostics.
	Name() string
	// Configured reports whether the provider has what it needs to run
	// (credentials, etc.). Unconfigured providers are skipped by the router
	// but still listed in diagnostics.
	Configured() bool
	Search(ctx context.Context, opts SearchOptions) (SearchResponse, error)
	FetchDetail(ctx context.Context, pub string, claimsLimit int) (DetailResponse, error)
	// Diagnose runs low-frequency, cached probes and reports availability.
	Diagnose(ctx context.Context) ProviderStatus
}

// ProviderStatus is one provider's line in the diagnosis output.
type ProviderStatus struct {
	Provider       string `json:"provider"`
	Configured     bool   `json:"configured"`
	Available      bool   `json:"available"`
	CircuitBreaker string `json:"circuit_breaker,omitempty"`
	RetryAfterSecs int    `json:"retry_after_secs,omitempty"`
	Diagnosis      string `json:"diagnosis"`
	Detail         string `json:"detail,omitempty"`
	// Google-specific probe results; omitted for other providers.
	GoogleComStatus        int `json:"google_com_status,omitempty"`
	PatentsGoogleComStatus int `json:"patents_google_com_status,omitempty"`
}

// Provider diagnosis values:
//   upstream_ok                      — provider answers and is usable
//   breaker_cooldown                 — provider reachable but its breaker still pauses requests
//   domain_specific_upstream_failure — reachable path, the specific endpoint/domain refuses
//   network_or_proxy_failure         — the probe path itself is unreachable
//   auth_failed                      — credentials rejected (EPO OPS)
//   rate_limited                     — provider throttled us
//   provider_not_configured          — no credentials configured
//   unknown_failure                  — probe failed for an unclassified reason

// failureFromError turns a provider error into the provider_errors entry.
func failureFromError(provider string, err *MCPError) ProviderFailure {
	return ProviderFailure{
		Provider: provider, Code: err.Code, Message: err.Message,
		Retryable: err.Retryable, RetryAfterSecs: err.RetryAfterSecs,
	}
}
