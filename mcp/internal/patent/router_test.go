package patent

import (
	"context"
	"errors"
	"testing"
)

// fakeProvider is a controllable Provider for router tests.
type fakeProvider struct {
	name       string
	configured bool
	search     func(SearchOptions) (SearchResponse, error)
	detail     func(string) (DetailResponse, error)
	status     ProviderStatus
}

func (f *fakeProvider) Name() string      { return f.name }
func (f *fakeProvider) Configured() bool  { return f.configured }
func (f *fakeProvider) Search(ctx context.Context, opts SearchOptions) (SearchResponse, error) {
	if f.search == nil {
		return SearchResponse{}, errors.New("no search stub")
	}
	return f.search(opts)
}
func (f *fakeProvider) FetchDetail(ctx context.Context, pub string, claimsLimit int) (DetailResponse, error) {
	if f.detail == nil {
		return DetailResponse{}, errors.New("no detail stub")
	}
	return f.detail(pub)
}
func (f *fakeProvider) Diagnose(ctx context.Context) ProviderStatus {
	if f.status.Provider == "" {
		return ProviderStatus{Provider: f.name, Configured: f.configured, Diagnosis: "upstream_ok", Available: true}
	}
	return f.status
}

func TestRouterFailsOverOnBlockedAndKeepsProviderErrors(t *testing.T) {
	blocked := &fakeProvider{name: "google_patents", configured: true, search: func(SearchOptions) (SearchResponse, error) {
		return SearchResponse{Blocked: true, Error: &MCPError{Code: CodeTempUnavailable, Message: "503", Provider: "google_patents", Retryable: true, RetryAfterSecs: 60}}, nil
	}}
	ok := &fakeProvider{name: "epo_ops", configured: true, search: func(SearchOptions) (SearchResponse, error) {
		return SearchResponse{Results: []Result{{PublicationNumber: "CN1A"}}, Count: 1, ParseOK: true}, nil
	}}
	r := NewRouter(blocked, ok)
	resp, err := r.Search(context.Background(), SearchOptions{Query: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Blocked || resp.Count != 1 || resp.Provider != "epo_ops" {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if len(resp.ProviderErrors) != 1 || resp.ProviderErrors[0].Code != CodeTempUnavailable {
		t.Fatalf("provider_errors not carried: %+v", resp.ProviderErrors)
	}
}

func TestRouterDoesNotFailOverOnValidZeroResults(t *testing.T) {
	empty := &fakeProvider{name: "epo_ops", configured: true, search: func(SearchOptions) (SearchResponse, error) {
		return SearchResponse{Results: []Result{}, Count: 0, ParseOK: true}, nil
	}}
	secondCalled := false
	second := &fakeProvider{name: "google_patents", configured: true, search: func(SearchOptions) (SearchResponse, error) {
		secondCalled = true
		return SearchResponse{}, nil
	}}
	r := NewRouter(empty, second)
	resp, _ := r.Search(context.Background(), SearchOptions{Query: "x"})
	if resp.Blocked || resp.Count != 0 || secondCalled {
		t.Fatalf("zero-result answer must end failover: blocked=%v count=%d secondCalled=%v", resp.Blocked, resp.Count, secondCalled)
	}
}

func TestRouterSkipsUnconfiguredProvider(t *testing.T) {
	unconfigured := &fakeProvider{name: "epo_ops", configured: false, search: func(SearchOptions) (SearchResponse, error) {
		t.Fatal("unconfigured provider must not be called")
		return SearchResponse{}, nil
	}}
	ok := &fakeProvider{name: "google_patents", configured: true, search: func(SearchOptions) (SearchResponse, error) {
		return SearchResponse{Results: []Result{{PublicationNumber: "CN2A"}}, Count: 1, ParseOK: true}, nil
	}}
	r := NewRouter(unconfigured, ok)
	resp, _ := r.Search(context.Background(), SearchOptions{Query: "x"})
	if resp.Blocked || resp.Count != 1 || resp.Provider != "google_patents" {
		t.Fatalf("unexpected: %+v", resp)
	}
}

func TestRouterAggregateErrorPreservesSingleFailureContract(t *testing.T) {
	blocked := &fakeProvider{name: "google_patents", configured: true, search: func(SearchOptions) (SearchResponse, error) {
		return SearchResponse{Blocked: true, Error: &MCPError{Code: CodeTempUnavailable, Message: "503", Provider: "google_patents", Retryable: true, RetryAfterSecs: 180}}, nil
	}}
	r := NewRouter(&fakeProvider{name: "epo_ops", configured: false}, blocked)
	resp, _ := r.Search(context.Background(), SearchOptions{Query: "x"})
	if resp.Error == nil || resp.Error.Code != CodeTempUnavailable || resp.Error.RetryAfterSecs != 180 || !resp.Error.Retryable {
		t.Fatalf("single-provider contract broken: %+v", resp.Error)
	}
}

func TestRouterAggregateErrorMultiProvider(t *testing.T) {
	mk := func(name, code string, retry int) *fakeProvider {
		return &fakeProvider{name: name, configured: true, search: func(SearchOptions) (SearchResponse, error) {
			return SearchResponse{Blocked: true, Error: &MCPError{Code: code, Message: code, Provider: name, Retryable: retry > 0, RetryAfterSecs: retry}}, nil
		}}
	}
	r := NewRouter(mk("epo_ops", CodeEPOAuthFailed, 0), mk("google_patents", CodeTempUnavailable, 120))
	resp, _ := r.Search(context.Background(), SearchOptions{Query: "x"})
	if resp.Error == nil || resp.Error.Code != CodeAllProvidersUnavailable {
		t.Fatalf("want aggregate code, got %+v", resp.Error)
	}
	if !resp.Error.Retryable || resp.Error.RetryAfterSecs != 120 {
		t.Fatalf("want retryable with max retry_after_secs=120, got %+v", resp.Error)
	}
	if len(resp.ProviderErrors) != 2 {
		t.Fatalf("want 2 provider errors, got %d", len(resp.ProviderErrors))
	}
}

func TestRouterDetailFailsOver(t *testing.T) {
	blocked := &fakeProvider{name: "epo_ops", configured: true, detail: func(string) (DetailResponse, error) {
		return DetailResponse{Blocked: true, Error: &MCPError{Code: CodeEPOUnavailable, Message: "503", Provider: "epo_ops", Retryable: true}}, nil
	}}
	ok := &fakeProvider{name: "google_patents", configured: true, detail: func(string) (DetailResponse, error) {
		return DetailResponse{PublicationNumber: "CN1A", Title: "t", ParseOK: true}, nil
	}}
	r := NewRouter(blocked, ok)
	resp, err := r.FetchDetail(context.Background(), "CN1A", 5)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Blocked || resp.Title != "t" || resp.Provider != "google_patents" {
		t.Fatalf("unexpected: %+v", resp)
	}
}

func TestRouterValidationErrorNotMaskedAsProviderFailure(t *testing.T) {
	bad := &fakeProvider{name: "epo_ops", configured: true, search: func(SearchOptions) (SearchResponse, error) {
		return SearchResponse{}, errors.New("bad date")
	}}
	r := NewRouter(bad)
	_, err := r.Search(context.Background(), SearchOptions{Query: "x"})
	if err == nil || err.Error() != "bad date" {
		t.Fatalf("validation error must surface directly, got %v", err)
	}
}
