package patent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// EPO OPS provider: the official machine-readable EPO Open Patent Services
// REST API. It is the primary source when credentials are configured; Google
// Patents remains the fallback. OPS is quota-metered (free tier ~4GB/week),
// so the provider keeps its own response cache, singleflight, rate limiter and
// circuit breaker, and a cached OAuth2 token.
const (
	epoDefaultBaseURL = "https://ops.epo.org/3.2"
	epoPageSize       = 25 // OPS Range block size
	epoDefaultSpacing = 1 * time.Second
	epoTokenTTL       = 18 * time.Minute // OPS tokens live ~20 min; refresh early
	epoMaxBody        = 8 << 20
)

// EPOConfig holds the OPS credentials and endpoint. It is read from the
// environment so credentials never appear in config files committed to git.
type EPOConfig struct {
	ConsumerKey    string
	ConsumerSecret string
	BaseURL        string
}

// EPOConfigFromEnv reads EPO_OPS_CONSUMER_KEY, EPO_OPS_CONSUMER_SECRET and
// the optional EPO_OPS_BASE_URL override.
func EPOConfigFromEnv() EPOConfig {
	cfg := EPOConfig{
		ConsumerKey:    strings.TrimSpace(os.Getenv("EPO_OPS_CONSUMER_KEY")),
		ConsumerSecret: strings.TrimSpace(os.Getenv("EPO_OPS_CONSUMER_SECRET")),
		BaseURL:        strings.TrimSpace(os.Getenv("EPO_OPS_BASE_URL")),
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = epoDefaultBaseURL
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	return cfg
}

// Configured reports whether both credentials are present.
func (c EPOConfig) Configured() bool {
	return c.ConsumerKey != "" && c.ConsumerSecret != ""
}

// EPOClient talks to EPO OPS. One instance is shared by the search and detail
// tools so the token, cache, limiter and breaker are shared too.
type EPOClient struct {
	cfg        EPOConfig
	httpClient *http.Client
	guard      *guard

	tokenMu     sync.Mutex
	token       string
	tokenExpiry time.Time
}

// NewEPOClient builds an OPS client. A zero timeout uses 45s.
func NewEPOClient(cfg EPOConfig, timeout time.Duration) *EPOClient {
	if timeout <= 0 {
		timeout = 45 * time.Second
	}
	return &EPOClient{
		cfg:        cfg,
		httpClient: &http.Client{Timeout: timeout},
		guard:      newGuardInterval(epoDefaultSpacing),
	}
}

// CacheStats reports the persistent cache layer's state (diagnostics).
func (c *EPOClient) CacheStats() *CacheStats { return c.guard.cacheStats() }

// Close releases the persistent cache handle on shutdown.
func (c *EPOClient) Close() { c.guard.close() }

func (c *EPOClient) Name() string      { return "epo_ops" }
func (c *EPOClient) Configured() bool  { return c.cfg.Configured() }
func epoSourceLabel() string           { return "EPO Open Patent Services (OPS) REST API — official EPO data" }

// accessToken fetches and caches an OAuth2 client-credentials token. Tokens
// are refreshed a minute before expiry.
func (c *EPOClient) accessToken(ctx context.Context) (string, error) {
	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()
	if c.token != "" && time.Now().Before(c.tokenExpiry) {
		return c.token, nil
	}
	if !c.Configured() {
		return "", &fetchError{
			code: CodeEPONotConfigured, retryable: false,
			msg: "EPO OPS credentials not configured: set EPO_OPS_CONSUMER_KEY and EPO_OPS_CONSUMER_SECRET",
		}
	}
	form := url.Values{"grant_type": {"client_credentials"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.cfg.BaseURL+"/auth/accesstoken", strings.NewReader(form.Encode()))
	if err != nil {
		return "", &fetchError{code: CodeEPOTransport, retryable: true, msg: err.Error()}
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "go-patent-mcp/"+Version)
	req.SetBasicAuth(c.cfg.ConsumerKey, c.cfg.ConsumerSecret)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", &fetchError{
			code: CodeEPOTransport, retryable: true,
			msg: fmt.Sprintf("EPO OPS token request failed (proxy/network): %v", err),
		}
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", epoHTTPError(resp.StatusCode, "token", raw)
	}
	var loose map[string]any
	if err := json.Unmarshal(raw, &loose); err != nil {
		return "", &fetchError{code: CodeEPOParse, retryable: false, msg: "EPO OPS token response is not JSON"}
	}
	token, _ := loose["access_token"].(string)
	if token == "" {
		return "", &fetchError{code: CodeEPOAuthFailed, retryable: false, msg: "EPO OPS token response missing access_token"}
	}
	ttl := epoTokenTTL
	switch v := loose["expires_in"].(type) {
	case string:
		if n, err := strconv.Atoi(v); err == nil && n > 120 {
			ttl = time.Duration(n-60) * time.Second
		}
	case float64:
		if v > 120 {
			ttl = time.Duration(int(v)-60) * time.Second
		}
	}
	c.token = token
	c.tokenExpiry = time.Now().Add(ttl)
	return token, nil
}

// epoHTTPError classifies an OPS HTTP failure into the structured error codes.
func epoHTTPError(status int, op string, body []byte) *fetchError {
	msg := fmt.Sprintf("EPO OPS %s returned HTTP %d", op, status)
	if detail := epoFaultMessage(body); detail != "" {
		msg += " (" + detail + ")"
	}
	switch {
	case status == http.StatusUnauthorized:
		return &fetchError{status: status, retryable: false, code: CodeEPOAuthFailed, msg: msg + " — credentials rejected or token expired"}
	case status == http.StatusForbidden:
		return &fetchError{status: status, retryable: false, code: CodeEPOForbidden, msg: msg + " — access denied or quota exceeded; check the OPS subscription plan"}
	case status == http.StatusTooManyRequests:
		return &fetchError{status: status, retryable: true, code: CodeEPORateLimited, msg: msg + " — rate limited"}
	case status == http.StatusBadRequest:
		return &fetchError{status: status, retryable: false, code: CodeEPOBadRequest, msg: msg + " — query rejected"}
	case status == http.StatusNotFound:
		return &fetchError{status: status, retryable: false, code: CodeEPONotFound, msg: msg + " — not found in OPS"}
	case status == http.StatusRequestTimeout || status >= 500:
		return &fetchError{status: status, retryable: true, code: CodeEPOUnavailable, msg: msg + " — upstream temporarily unavailable"}
	default:
		return &fetchError{status: status, retryable: false, code: CodeEPOUnavailable, msg: msg}
	}
}

// epoFaultMessage extracts a human-readable message from an OPS fault payload
// (JSON or XML) without echoing the whole body.
func epoFaultMessage(body []byte) string {
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return ""
	}
	var root any
	if err := json.Unmarshal(body, &root); err == nil {
		if v, ok := findKeyRecursive(root, "fault"); ok {
			if m, ok := v.(map[string]any); ok {
				parts := []string{}
				if code := nodeTextFromKey(m, "code"); code != "" {
					parts = append(parts, code)
				}
				if msg := nodeTextFromKey(m, "message"); msg != "" {
					parts = append(parts, msg)
				}
				if len(parts) > 0 {
					return strings.Join(parts, ": ")
				}
			}
		}
	}
	if strings.HasPrefix(trimmed, "<") {
		// crude XML fault extraction: <message>...</message> or <code>...</code>
		if msg := xmlTagText(trimmed, "message"); msg != "" {
			return msg
		}
		if code := xmlTagText(trimmed, "code"); code != "" {
			return code
		}
	}
	if len(trimmed) > 160 {
		trimmed = trimmed[:160] + "…"
	}
	return trimmed
}

func xmlTagText(s, tag string) string {
	open := "<" + tag + ">"
	close := "</" + tag + ">"
	i := strings.Index(s, open)
	j := strings.Index(s, close)
	if i < 0 || j < 0 || j < i {
		return ""
	}
	return strings.TrimSpace(s[i+len(open) : j])
}

// getJSON performs one rate-limited, breaker-protected OPS GET.
func (c *EPOClient) getJSON(ctx context.Context, endpoint, op string) ([]byte, *fetchError) {
	if err := c.guard.wait(ctx); err != nil {
		return nil, &fetchError{code: CodeEPOUnavailable, retryable: true, msg: err.Error()}
	}
	token, terr := c.accessToken(ctx)
	if terr != nil {
		if fe, ok := terr.(*fetchError); ok {
			if fe.status == http.StatusUnauthorized || fe.status == http.StatusForbidden {
				c.guard.trip(fe.msg, fe.retryAfter)
			}
			return nil, fe
		}
		return nil, &fetchError{code: CodeEPOTransport, retryable: true, msg: terr.Error()}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.cfg.BaseURL+endpoint, nil)
	if err != nil {
		return nil, &fetchError{code: CodeEPOTransport, retryable: false, msg: err.Error()}
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "go-patent-mcp/"+Version)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, &fetchError{
			code: CodeEPOTransport, retryable: true,
			msg: fmt.Sprintf("EPO OPS request failed (proxy/network): %v", err),
		}
	}
	defer resp.Body.Close()
	raw, rerr := io.ReadAll(io.LimitReader(resp.Body, epoMaxBody+1))
	if rerr != nil {
		return nil, &fetchError{code: CodeEPOTransport, retryable: true, msg: fmt.Sprintf("read EPO OPS response: %v", rerr)}
	}
	if len(raw) > epoMaxBody {
		return nil, &fetchError{code: CodeEPOParse, retryable: false, msg: "EPO OPS response exceeds 8 MiB limit"}
	}
	if resp.StatusCode != http.StatusOK {
		fe := epoHTTPError(resp.StatusCode, op, raw)
		if resp.StatusCode == http.StatusTooManyRequests {
			fe.retryAfter = parseRetryAfter(resp.Header.Get("Retry-After"))
		}
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusForbidden || resp.StatusCode >= 500 {
			c.guard.trip(fe.msg, fe.retryAfter)
		}
		return nil, fe
	}
	c.guard.success()
	return raw, nil
}

// fetchCachedEPO mirrors Client.fetchCached for OPS responses: cache by URL,
// collapse identical in-flight requests, then hit the guarded upstream.
func (c *EPOClient) fetchCachedEPO(ctx context.Context, endpoint, op string, ttl time.Duration) ([]byte, *fetchError) {
	key := cacheKey(c.cfg.BaseURL + endpoint)
	if body, ok := c.guard.cacheGet(key); ok {
		return body, nil
	}
	var ferr *fetchError
	body, err := c.guard.singleflight(ctx, key, func() ([]byte, error) {
		b, fe := c.getJSON(ctx, endpoint, op)
		if fe != nil {
			ferr = fe
			return nil, fe
		}
		return b, nil
	})
	if err != nil {
		if ferr != nil {
			return nil, ferr
		}
		if fe, ok := err.(*fetchError); ok {
			return nil, fe
		}
		return nil, &fetchError{code: CodeEPOTransport, retryable: true, msg: err.Error()}
	}
	c.guard.cachePutURL(key, c.cfg.BaseURL+endpoint, body, ttl)
	return body, nil
}

// epoCQL builds the OPS CQL expression from the shared SearchOptions. Field
// operators mirror the Google expressions: title/abstract/claims/applicant and
// the date bounds; country:CN is added unless the caller used raw_expression.
func epoCQL(opts SearchOptions) (string, error) {
	termMode := opts.TermMode
	if termMode == "" {
		termMode = "phrase"
	}
	if termMode != "phrase" && termMode != "terms" {
		return "", fmt.Errorf("term_mode must be phrase or terms")
	}
	if opts.RawExpression {
		if strings.TrimSpace(opts.Query) == "" {
			return "", fmt.Errorf("raw_expression mode requires query")
		}
		if opts.Title != "" || opts.Abstract != "" || opts.Claims != "" || opts.Applicant != "" {
			return "", fmt.Errorf("raw_expression mode rejects field params (title/abstract/claims/applicant); write field operators into the query expression")
		}
	}
	dateField := opts.DateField
	if dateField == "" {
		dateField = "filing"
	}
	dateCode := map[string]string{"filing": "ap", "publication": "pd", "priority": "pr"}[dateField]
	if dateCode == "" {
		return "", fmt.Errorf("date_field must be filing, publication or priority")
	}
	clause := func(field, value string) string {
		value = strings.TrimSpace(value)
		if value == "" {
			return ""
		}
		if termMode == "terms" {
			parts := []string{}
			for _, t := range strings.Fields(value) {
				parts = append(parts, fmt.Sprintf("%s=%q", field, t))
			}
			if len(parts) == 0 {
				return ""
			}
			return strings.Join(parts, " AND ")
		}
		return fmt.Sprintf("%s=%q", field, value)
	}
	var parts []string
	if opts.RawExpression {
		parts = append(parts, strings.TrimSpace(opts.Query))
	} else {
		for _, pair := range []struct{ field, value string }{
			{"ti", opts.Title}, {"ab", opts.Abstract}, {"cl", opts.Claims}, {"pa", opts.Applicant},
		} {
			if c := clause(pair.field, pair.value); c != "" {
				parts = append(parts, "("+c+")")
			}
		}
		if strings.TrimSpace(opts.Query) != "" {
			// free-text query: match in title OR abstract (recall-oriented)
			if termMode == "terms" {
				for _, t := range strings.Fields(opts.Query) {
					parts = append(parts, fmt.Sprintf("(ti=%q OR ab=%q OR cl=%q)", t, t, t))
				}
			} else {
				q := strings.TrimSpace(opts.Query)
				parts = append(parts, fmt.Sprintf("(ti=%q OR ab=%q OR cl=%q)", q, q, q))
			}
		}
	}
	if opts.DateFrom != "" || opts.DateTo != "" {
		from, to := opts.DateFrom, opts.DateTo
		if from == "" {
			from = "19700101"
		}
		if to == "" {
			to = time.Now().UTC().Format("20060102")
		}
		parts = append(parts, fmt.Sprintf("%s within \"%s %s\"", dateCode, strings.ReplaceAll(from, "-", ""), strings.ReplaceAll(to, "-", "")))
	}
	if len(parts) == 0 {
		return "", fmt.Errorf("at least one of query, title, abstract, claims or applicant must be set")
	}
	expr := strings.Join(parts, " AND ")
	if !opts.RawExpression {
		// EPO covers worldwide publications; the CN focus of this MCP is kept
		// by the same country restriction the Google expression uses.
		expr = expr + " AND pn=CN"
	}
	return expr, nil
}

// Search implements Provider over EPO OPS published-data search.
func (c *EPOClient) Search(ctx context.Context, opts SearchOptions) (SearchResponse, error) {
	limit := opts.Limit
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}
	page := opts.Page
	if page < 1 {
		page = 1
	}
	expr, err := epoCQL(opts)
	if err != nil {
		return SearchResponse{Query: opts.Query, Blocked: false, ParseOK: false, Notice: defaultNotice}, err
	}
	searchURL := c.cfg.BaseURL + "/rest-services/published-data/search?q=" + url.QueryEscape(expr)
	start := (page-1)*limit + 1
	remaining := limit
	results := []Result{}
	var warnings []string
	total := 0
	parseFailed := false
	var failure *MCPError

	for remaining > 0 {
		size := remaining
		if size > epoPageSize {
			size = epoPageSize
		}
		end := start + size - 1
		endpoint := "/rest-services/published-data/search?q=" + url.QueryEscape(expr) +
			"&Range=" + strconv.Itoa(start) + "-" + strconv.Itoa(end)
		body, ferr := c.fetchCachedEPO(ctx, endpoint, "search", cacheTTLSearch)
		if ferr != nil {
			if ferr.code == CodeEPONotFound {
				// OPS answers 404 when the requested range has no hits: a
				// valid zero-result page, not a blocked upstream.
				warnings = append(warnings, "OPS returned HTTP 404 for the requested range (treated as zero results on this page)")
				break
			}
			failure = structuredError(c.guard, "epo_ops", CodeEPOUnavailable, CodeEPOTransport, ferr)
			break
		}
		docs, t, ws, perr := parseEPOSearch(body)
		warnings = append(warnings, ws...)
		if perr != nil {
			parseFailed = true
			failure = &MCPError{Code: CodeEPOParse, Message: perr.Error(), Provider: "epo_ops", Retryable: false}
			break
		}
		if total == 0 {
			total = t
		}
		if len(docs) == 0 {
			break
		}
		for _, doc := range docs {
			results = append(results, epoResult(doc))
		}
		got := len(docs)
		start += got
		remaining -= got
		if got < size {
			break
		}
	}
	if failure != nil {
		return SearchResponse{
			Query: opts.Query, Expr: expr, SearchURL: searchURL, Source: epoSourceLabel(), Provider: "epo_ops",
			RetrievedAt: nowUTC(), Page: page, PerPage: limit, Count: 0, Results: []Result{},
			ParseOK: false, Blocked: true, BlockedReason: failure.Message, Error: failure,
			ParseWarnings: warnings, Notice: defaultNotice,
		}, nil
	}
	if len(results) > limit {
		results = results[:limit]
	}
	totalPages := 0
	if limit > 0 && total > 0 {
		totalPages = (total + limit - 1) / limit
	}
	return SearchResponse{
		Query: opts.Query, Expr: expr, SearchURL: searchURL, Source: epoSourceLabel(), Provider: "epo_ops",
		RetrievedAt: nowUTC(), Page: page, PerPage: limit,
		TotalResults: total, TotalPages: totalPages, Count: len(results), Results: results,
		ParseOK: !parseFailed, ParseWarnings: warnings, Notice: defaultNotice,
	}, nil
}

// FetchDetail implements Provider: biblio + abstract from the published-data
// endpoint, with an optional fulltext/claims fetch when claimsLimit != 0.
func (c *EPOClient) FetchDetail(ctx context.Context, pub string, claimsLimit int) (DetailResponse, error) {
	pub = strings.ToUpper(strings.TrimSpace(pub))
	if err := ValidatePublicationNumber(pub); err != nil {
		return DetailResponse{}, err
	}
	detailURL := "https://worldwide.espacenet.com/patent/search?q=pn%3D" + url.QueryEscape(pub)
	biblioEndpoint := "/rest-services/published-data/publication/epodoc/" + pub + "/biblio"
	body, ferr := c.fetchCachedEPO(ctx, biblioEndpoint, "biblio", cacheTTLDetail)
	if ferr != nil {
		me := structuredError(c.guard, "epo_ops", CodeEPOUnavailable, CodeEPOTransport, ferr)
		return DetailResponse{
			PublicationNumber: pub, DetailURL: detailURL, Source: epoSourceLabel(), Provider: "epo_ops",
			RetrievedAt: nowUTC(), ParseOK: false, Blocked: true, BlockedReason: me.Message,
			Error: me, Notice: detailNotice,
		}, nil
	}
	doc, perr := parseEPODetail(body)
	if perr != nil {
		me := &MCPError{Code: CodeEPOParse, Message: perr.Error(), Provider: "epo_ops", Retryable: false}
		return DetailResponse{
			PublicationNumber: pub, DetailURL: detailURL, Source: epoSourceLabel(), Provider: "epo_ops",
			RetrievedAt: nowUTC(), ParseOK: false, Blocked: true, BlockedReason: me.Message,
			Error: me, Notice: detailNotice,
		}, nil
	}
	resp := epoDetailResponse(doc, pub, detailURL)
	// Claims live in the fulltext service (claimsLimit 0 = all, >0 = at most
	// that many). A claims fetch failure degrades gracefully: biblio data is
	// still returned, with a parse warning instead of a hard error.
	claimsEndpoint := "/rest-services/published-data/publication/epodoc/" + pub + "/fulltext/claims"
	if cbody, cerr := c.fetchCachedEPO(ctx, claimsEndpoint, "claims", cacheTTLDetail); cerr != nil {
		resp.ParseWarnings = append(resp.ParseWarnings, "claims fetch failed: "+cerr.msg)
	} else if claims := parseEPOClaims(cbody); len(claims) > 0 {
		resp.ClaimsTotal = len(claims)
		if claimsLimit > 0 && len(claims) > claimsLimit {
			claims = claims[:claimsLimit]
		}
		resp.Claims = claims
		resp.ClaimsParseOK = true
	} else {
		resp.ParseWarnings = append(resp.ParseWarnings, "claims payload present but no claims extracted")
	}
	resp.RetrievedAt = nowUTC()
	return resp, nil
}

// Diagnose implements Provider: token + minimal search probe, cached by the
// shared diagnose cache in diagnose.go semantics (own 5-minute cache here).
func (c *EPOClient) Diagnose(ctx context.Context) ProviderStatus {
	st := ProviderStatus{Provider: "epo_ops", Configured: c.Configured()}
	if !c.Configured() {
		st.Diagnosis = "provider_not_configured"
		st.Detail = "set EPO_OPS_CONSUMER_KEY and EPO_OPS_CONSUMER_SECRET to enable EPO OPS (free developer registration at developers.epo.org)"
		return st
	}
	if open, secs, reason := c.guard.breakerState(); open {
		st.CircuitBreaker = "open"
		st.RetryAfterSecs = secs
		st.Diagnosis = "breaker_cooldown"
		st.Detail = reason
		return st
	}
	st.CircuitBreaker = "closed"
	if _, err := c.accessToken(ctx); err != nil {
		fe, _ := err.(*fetchError)
		st.Diagnosis = epoDiagnosisFromError(fe)
		st.Detail = err.Error()
		return st
	}
	if _, ferr := c.fetchCachedEPO(ctx, "/rest-services/published-data/search?q=ti%3Dplastic&Range=1-1", "probe", diagnoseTTL); ferr != nil {
		st.Diagnosis = epoDiagnosisFromError(ferr)
		st.Detail = ferr.msg
		return st
	}
	st.Available = true
	st.Diagnosis = "upstream_ok"
	return st
}

func epoDiagnosisFromError(fe *fetchError) string {
	if fe == nil {
		return "unknown_failure"
	}
	switch fe.code {
	case CodeEPOAuthFailed, CodeEPOForbidden:
		return "auth_failed"
	case CodeEPORateLimited:
		return "rate_limited"
	case CodeEPOTransport:
		return "network_or_proxy_failure"
	case CodeEPOUnavailable:
		return "upstream_unavailable"
	case CodeEPOParse:
		return "parse_error"
	case CodeEPONotConfigured:
		return "provider_not_configured"
	default:
		return "unknown_failure"
	}
}

// ---- OPS JSON parsing helpers ----

func lookupKey(m map[string]any, local string) (any, bool) {
	if m == nil {
		return nil, false
	}
	if v, ok := m[local]; ok {
		return v, true
	}
	for k, v := range m {
		if strings.HasSuffix(k, ":"+local) {
			return v, true
		}
	}
	return nil, false
}

func lookupPath(v any, path ...string) (any, bool) {
	cur := v
	for _, p := range path {
		// descend through lists by taking the first element (OPS wraps
		// repeated elements in arrays)
		if list, ok := cur.([]any); ok {
			if len(list) == 0 {
				return nil, false
			}
			cur = list[0]
		}
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		cur, ok = lookupKey(m, p)
		if !ok {
			return nil, false
		}
	}
	return cur, true
}

// findKeyRecursive searches nested maps/lists for a key with the given local
// name (namespace-stripped). Used to stay tolerant of wrapper differences.
func findKeyRecursive(v any, local string) (any, bool) {
	switch t := v.(type) {
	case map[string]any:
		if val, ok := lookupKey(t, local); ok {
			return val, true
		}
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if val, ok := findKeyRecursive(t[k], local); ok {
				return val, true
			}
		}
	case []any:
		for _, item := range t {
			if val, ok := findKeyRecursive(item, local); ok {
				return val, true
			}
		}
	}
	return nil, false
}

func asList(v any) []any {
	switch t := v.(type) {
	case nil:
		return nil
	case []any:
		return t
	default:
		return []any{t}
	}
}

// nodeText returns the text of a node that is either a string, {"$": "..."} or
// {"#text": "..."}.
func nodeText(v any) string {
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case map[string]any:
		if s, ok := t["$"].(string); ok {
			return strings.TrimSpace(s)
		}
		if s, ok := t["#text"].(string); ok {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

// nodeTextFromKey reads a child element's text by local key name.
func nodeTextFromKey(m map[string]any, key string) string {
	if v, ok := lookupKey(m, key); ok {
		return nodeText(v)
	}
	return ""
}

// attrOf reads an attribute on a JSON node: "@name" or an element named name.
func attrOf(m map[string]any, name string) string {
	if m == nil {
		return ""
	}
	if v, ok := m["@"+name]; ok {
		return nodeText(v)
	}
	if v, ok := m[name]; ok {
		return nodeText(v)
	}
	return ""
}

// flattenText concatenates all text below a node (abstract paragraphs, claim
// text) in a deterministic order, skipping attributes.
func flattenText(v any) string {
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case map[string]any:
		if s, ok := t["$"].(string); ok {
			return strings.TrimSpace(s)
		}
		if s, ok := t["#text"].(string); ok {
			return strings.TrimSpace(s)
		}
		keys := make([]string, 0, len(t))
		for k := range t {
			if strings.HasPrefix(k, "@") {
				continue
			}
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			if s := flattenText(t[k]); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.TrimSpace(strings.Join(parts, " "))
	case []any:
		parts := make([]string, 0, len(t))
		for _, child := range t {
			if s := flattenText(child); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.TrimSpace(strings.Join(parts, " "))
	}
	return ""
}

func epoFormatDate(s string) string {
	s = strings.TrimSpace(s)
	if len(s) == 8 {
		return s[:4] + "-" + s[4:6] + "-" + s[6:]
	}
	return s
}

// epoDocDate picks the docdb date (fallback: first date) from a document-id
// list.
func epoDocDate(v any) string {
	var fallback string
	for _, item := range asList(v) {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		d := epoFormatDate(nodeTextFromKey(m, "date"))
		if d == "" {
			continue
		}
		if attrOf(m, "document-id-type") == "docdb" {
			return d
		}
		if fallback == "" {
			fallback = d
		}
	}
	return fallback
}

// epoPubNumber builds country+number+kind from an exchange-document, falling
// back to the publication-reference document-id list.
func epoPubNumber(doc map[string]any) string {
	country, number, kind := attrOf(doc, "country"), attrOf(doc, "doc-number"), attrOf(doc, "kind")
	if country == "" || number == "" {
		if refs, ok := lookupPath(doc, "bibliographic-data", "publication-reference", "document-id"); ok {
			for _, r := range asList(refs) {
				m, ok := r.(map[string]any)
				if !ok {
					continue
				}
				c, n, k := nodeTextFromKey(m, "country"), nodeTextFromKey(m, "doc-number"), nodeTextFromKey(m, "kind")
				if c != "" && n != "" {
					country, number, kind = c, n, k
					break
				}
			}
		}
	}
	if country == "" || number == "" {
		return ""
	}
	return country + number + kind
}

func epoTitle(doc map[string]any) string {
	v, ok := lookupPath(doc, "bibliographic-data", "invention-title")
	if !ok {
		return ""
	}
	best := ""
	for _, item := range asList(v) {
		m, ok := item.(map[string]any)
		if !ok {
			if s := nodeText(item); s != "" && best == "" {
				best = s
			}
			continue
		}
		lang := strings.ToLower(attrOf(m, "lang"))
		text := nodeText(m)
		if text == "" {
			continue
		}
		if lang == "en" {
			return text
		}
		if best == "" {
			best = text
		}
	}
	return best
}

func epoNameList(v any) []string {
	var out []string
	seen := map[string]bool{}
	for _, item := range asList(v) {
		m, ok := item.(map[string]any)
		if !ok {
			if s := nodeText(item); s != "" && !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
			continue
		}
		name := ""
		for _, key := range []string{"applicant-name", "inventor-name"} {
			nm, ok := lookupKey(m, key)
			if !ok {
				continue
			}
			if nmMap, ok := nm.(map[string]any); ok {
				if n, ok := lookupKey(nmMap, "name"); ok {
					name = nodeText(n)
				}
			}
			if name == "" {
				name = nodeText(nm)
			}
			if name != "" {
				break
			}
		}
		if name == "" {
			name = nodeText(m)
		}
		name = strings.TrimSpace(name)
		if name != "" && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	return out
}

func epoApplicants(doc map[string]any) []string {
	if v, ok := lookupPath(doc, "bibliographic-data", "parties", "applicants", "applicant"); ok {
		return epoNameList(v)
	}
	return nil
}

func epoInventors(doc map[string]any) []string {
	if v, ok := lookupPath(doc, "bibliographic-data", "parties", "inventors", "inventor"); ok {
		return epoNameList(v)
	}
	return nil
}

func epoClassificationSymbol(m map[string]any) string {
	if sym := nodeTextFromKey(m, "classification-symbol"); sym != "" {
		return sym
	}
	section := nodeTextFromKey(m, "section")
	class := nodeTextFromKey(m, "class")
	subclass := nodeTextFromKey(m, "subclass")
	mainGroup := nodeTextFromKey(m, "main-group")
	subGroup := nodeTextFromKey(m, "subgroup")
	if section == "" && class == "" && subclass == "" {
		return ""
	}
	out := section + class + subclass
	if mainGroup != "" {
		out += mainGroup
		if subGroup != "" {
			out += "/" + subGroup
		}
	}
	return out
}

func epoClassifications(doc map[string]any) []string {
	var out []string
	seen := map[string]bool{}
	add := func(v any) {
		for _, item := range asList(v) {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if sym := epoClassificationSymbol(m); sym != "" && !seen[sym] {
				seen[sym] = true
				out = append(out, sym)
			}
		}
	}
	if v, ok := lookupPath(doc, "bibliographic-data", "classifications-ipcr", "classification-ipcr"); ok {
		add(v)
	}
	if v, ok := lookupPath(doc, "bibliographic-data", "patent-classifications", "patent-classification"); ok {
		add(v)
	}
	return out
}

func epoAbstract(doc map[string]any) string {
	v, ok := lookupKey(doc, "abstract")
	if !ok {
		return ""
	}
	best := ""
	for _, item := range asList(v) {
		m, ok := item.(map[string]any)
		if !ok {
			if s := nodeText(item); s != "" && best == "" {
				best = s
			}
			continue
		}
		lang := strings.ToLower(attrOf(m, "lang"))
		text := flattenText(m)
		if text == "" {
			continue
		}
		if lang == "en" {
			return text
		}
		if best == "" {
			best = text
		}
	}
	return best
}

func epoClaims(doc map[string]any) []string {
	v, ok := lookupKey(doc, "claims")
	if !ok {
		return nil
	}
	best := []string(nil)
	for _, item := range asList(v) {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		lang := strings.ToLower(attrOf(m, "lang"))
		claims := extractClaims(m)
		if len(claims) > 0 {
			if lang == "en" {
				return claims
			}
			if best == nil {
				best = claims
			}
		}
	}
	return best
}

func extractClaims(m map[string]any) []string {
	v, ok := lookupKey(m, "claim")
	if !ok {
		return nil
	}
	var out []string
	for _, c := range asList(v) {
		if text := flattenText(c); text != "" {
			out = append(out, text)
		}
	}
	return out
}

// collectExchangeDocs flattens the search-result payload into exchange-document
// maps, tolerating both {"exchange-documents": {"exchange-document": [...]}}
// and {"exchange-documents": [{"exchange-document": {...}}]} shapes.
func collectExchangeDocs(v any) []map[string]any {
	var out []map[string]any
	for _, item := range asList(v) {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if inner, ok := lookupKey(m, "exchange-document"); ok {
			for _, d := range asList(inner) {
				if dm, ok := d.(map[string]any); ok {
					out = append(out, dm)
				}
			}
			continue
		}
		if _, ok := lookupKey(m, "bibliographic-data"); ok || attrOf(m, "country") != "" {
			out = append(out, m)
		}
	}
	return out
}

func firstMap(v any) map[string]any {
	for _, item := range asList(v) {
		if m, ok := item.(map[string]any); ok {
			return m
		}
	}
	return nil
}

// parseEPOSearch extracts exchange-documents and the total count from an OPS
// search response.
func parseEPOSearch(body []byte) (docs []map[string]any, total int, warnings []string, err error) {
	var root any
	if err := json.Unmarshal(body, &root); err != nil {
		return nil, 0, nil, fmt.Errorf("decode EPO OPS JSON: %w", err)
	}
	var bs map[string]any
	if v, ok := lookupPath(root, "world-patent-data", "biblio-search"); ok {
		bs = firstMap(v)
	}
	if bs == nil {
		if v, ok := findKeyRecursive(root, "biblio-search"); ok {
			bs = firstMap(v)
		}
	}
	if bs == nil {
		return nil, 0, nil, fmt.Errorf("EPO OPS response has no biblio-search element (unexpected payload)")
	}
	if t := attrOf(bs, "total-result-count"); t != "" {
		total, _ = strconv.Atoi(t)
	}
	sr, ok := lookupKey(bs, "search-result")
	if !ok {
		return nil, total, []string{"search-result element missing"}, nil
	}
	srMap := firstMap(sr)
	if srMap == nil {
		return nil, total, []string{"search-result is not an object"}, nil
	}
	ed, ok := lookupKey(srMap, "exchange-documents")
	if !ok {
		return nil, total, []string{"exchange-documents element missing"}, nil
	}
	docs = collectExchangeDocs(ed)
	return docs, total, nil, nil
}

// parseEPODetail extracts the single exchange-document from a biblio response.
func parseEPODetail(body []byte) (map[string]any, error) {
	var root any
	if err := json.Unmarshal(body, &root); err != nil {
		return nil, fmt.Errorf("decode EPO OPS biblio JSON: %w", err)
	}
	if v, ok := findKeyRecursive(root, "exchange-document"); ok {
		if m := firstMap(v); m != nil {
			return m, nil
		}
	}
	if v, ok := findKeyRecursive(root, "exchange-documents"); ok {
		if docs := collectExchangeDocs(v); len(docs) > 0 {
			return docs[0], nil
		}
	}
	return nil, fmt.Errorf("EPO OPS biblio response has no exchange-document element")
}

// parseEPOClaims extracts claim texts from an OPS fulltext/claims response.
func parseEPOClaims(body []byte) []string {
	var root any
	if err := json.Unmarshal(body, &root); err != nil {
		return nil
	}
	if v, ok := findKeyRecursive(root, "claims"); ok {
		if m := firstMap(v); m != nil {
			if claims := extractClaims(m); len(claims) > 0 {
				return claims
			}
		}
		if claims := extractClaims(map[string]any{"claims": v}); len(claims) > 0 {
			return claims
		}
	}
	return nil
}

func epoDateFromPath(doc map[string]any, path ...string) string {
	v, ok := lookupPath(doc, path...)
	if !ok {
		return ""
	}
	return epoDocDate(v)
}

// epoResult normalizes one exchange-document into the shared Result shape.
func epoResult(doc map[string]any) Result {
	pub := epoPubNumber(doc)
	res := Result{
		PublicationNumber: pub,
		Title:             epoTitle(doc),
		Applicant:         strings.Join(epoApplicants(doc), "; "),
		Inventors:         epoInventors(doc),
		PublicationDate:   epoDateFromPath(doc, "bibliographic-data", "publication-reference", "document-id"),
		FilingDate:        epoDateFromPath(doc, "bibliographic-data", "application-reference", "document-id"),
		PriorityDate:      epoDateFromPath(doc, "bibliographic-data", "priority-claims", "priority-claim", "document-id"),
	}
	if pub != "" {
		res.PatentURL = "https://patents.google.com/patent/" + pub + "/en"
	}
	return res
}

// epoDetailResponse builds the shared DetailResponse from one exchange-document.
func epoDetailResponse(doc map[string]any, pub, detailURL string) DetailResponse {
	claims := epoClaims(doc)
	resp := DetailResponse{
		PublicationNumber: pub,
		Title:             epoTitle(doc),
		Abstract:          epoAbstract(doc),
		Claims:            claims,
		ClaimsTotal:       len(claims),
		ClaimsParseOK:     len(claims) > 0,
		Applicant:         strings.Join(epoApplicants(doc), "; "),
		Inventors:         epoInventors(doc),
		FilingDate:        epoDateFromPath(doc, "bibliographic-data", "application-reference", "document-id"),
		PublicationDate:   epoDateFromPath(doc, "bibliographic-data", "publication-reference", "document-id"),
		PriorityDate:      epoDateFromPath(doc, "bibliographic-data", "priority-claims", "priority-claim", "document-id"),
		Classifications:   epoClassifications(doc),
		DetailURL:         detailURL,
		Source:            epoSourceLabel(),
		Provider:          "epo_ops",
		RetrievedAt:       nowUTC(),
		ParseOK:           true,
		Notice:            detailNotice,
	}
	return resp
}
