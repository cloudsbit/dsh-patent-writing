package patent

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const xhrBase = "https://patents.google.com/xhr/query"

// SearchOptions intentionally keeps the interface small and transparent.
// Field params (Title/Abstract/Claims/Applicant) are mapped to Google Patents
// field operators so callers do not need to remember the raw syntax.
type SearchOptions struct {
	Query     string // free-form terms or a full Google Patents expression
	Title     string // (ti)...
	Abstract  string // (ab)...
	Claims    string // (clm)...
	Applicant string // (pa)...
	Limit     int
	Page      int    // 1-based
	DateFrom  string // YYYY-MM-DD; optional
	DateTo    string // YYYY-MM-DD; optional
	DateField string // filing (default) | publication | priority
	SortBy    string // relevance | newest
	// RawExpression (raw_expression mode): Query is a complete Google Patents
	// expression passed through untouched apart from the country filter.
	// Default (structured mode) escapes field values into exact phrases.
	// TermMode controls how structured-mode values match:
	//   phrase (default): quoted exact phrase — highest precision
	//   terms: whitespace-split quoted terms joined by AND — recall-oriented
	TermMode      string
	RawExpression bool
}

// quoteTerm escapes and wraps one term into a quoted exact phrase so
// parentheses, quotes and boolean operators typed by a user cannot break the
// expression grammar.
func quoteTerm(v string) string {
	cleaned := strings.Join(strings.Fields(strings.TrimSpace(v)), " ")
	if cleaned == "" {
		return ""
	}
	cleaned = strings.ReplaceAll(cleaned, "\\", "\\\\")
	cleaned = strings.ReplaceAll(cleaned, "\"", "\\\"")
	return "\"" + cleaned + "\""
}

// structuredTerms renders one structured-mode value according to the term
// mode: phrase (default) = one quoted exact phrase (precision); terms =
// whitespace-split quoted terms joined by AND (recall-oriented; the Skill
// composes separate queries for synonym groups rather than OR-ing all).
func structuredTerms(mode, val string) string {
	cleaned := strings.Join(strings.Fields(strings.TrimSpace(val)), " ")
	if cleaned == "" {
		return ""
	}
	if mode == "terms" {
		quoted := make([]string, 0, 4)
		for _, t := range strings.Fields(cleaned) {
			quoted = append(quoted, quoteTerm(t))
		}
		return strings.Join(quoted, " AND ")
	}
	return quoteTerm(cleaned)
}

// fetchError carries the classification that decides retry behavior and the
// user-facing blocked reason. Permanent errors (4xx other than 429/408) must
// not be retried.
type fetchError struct {
	status     int
	retryable  bool
	retryAfter time.Duration // honored for 429 responses
	msg        string
}

func (e *fetchError) Error() string { return e.msg }

type Client struct {
	httpClient *http.Client
	userAgent  string
	maxRetries int
}

func NewClient(timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = 45 * time.Second
	}
	return &Client{
		httpClient: &http.Client{Timeout: timeout},
		userAgent:  "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0 Safari/537.36 go-patent-mcp/0.6.3",
		maxRetries: 3,
	}
}

// buildExpr turns the fielded options into one Google Patents expression and
// also returns it so the response can be audited against what was searched.
func (o SearchOptions) buildExpr() (string, error) {
	if o.RawExpression {
		q := strings.TrimSpace(o.Query)
		if q == "" {
			return "", fmt.Errorf("raw_expression mode requires a query expression")
		}
		var fieldParams []string
		for name, val := range map[string]string{"title": o.Title, "abstract": o.Abstract, "claims": o.Claims, "applicant": o.Applicant} {
			if strings.TrimSpace(val) != "" {
				fieldParams = append(fieldParams, name)
			}
		}
		if len(fieldParams) > 0 {
			return "", fmt.Errorf("raw_expression mode rejects field params (%s); write field operators into the query expression", strings.Join(fieldParams, ", "))
		}
		// Date bounds still apply in raw mode; assemble and return here.
		parts := []string{q, "country:CN"}
		field := o.DateField
		if field == "" {
			field = "filing"
		}
		compact := func(d string) string { return strings.ReplaceAll(d, "-", "") }
		if o.DateFrom != "" {
			parts = append(parts, "after:"+field+":"+compact(o.DateFrom))
		}
		if o.DateTo != "" {
			parts = append(parts, "before:"+field+":"+compact(o.DateTo))
		}
		return strings.Join(parts, " AND "), nil
	}
	mode := o.TermMode
	if mode == "" {
		mode = "phrase"
	}
	if mode != "phrase" && mode != "terms" {
		return "", fmt.Errorf("term_mode must be phrase or terms")
	}
	var parts []string
	add := func(op, val string) {
		if v := structuredTerms(mode, val); v != "" {
			parts = append(parts, "("+op+")"+v)
		}
	}
	add("ti", o.Title)
	add("ab", o.Abstract)
	add("clm", o.Claims)
	add("pa", o.Applicant)
	if q := structuredTerms(mode, o.Query); q != "" {
		parts = append(parts, q)
	}
	if len(parts) == 0 {
		return "", fmt.Errorf("at least one of query, title, abstract, claims or applicant must be set")
	}
	parts = append(parts, "country:CN")
	field := o.DateField
	if field == "" {
		field = "filing"
	}
	switch field {
	case "filing", "publication", "priority":
	default:
		return "", fmt.Errorf("date_field must be filing, publication or priority")
	}
	compact := func(d string) string { return strings.ReplaceAll(d, "-", "") }
	// Google Patents date operators are inclusive of the given day
	// (after:D = on/after D, before:D = on/before D per upstream docs);
	// callers needing an exclusive upper bound should pass date_to + 1 day.
	if o.DateFrom != "" {
		parts = append(parts, "after:"+field+":"+compact(o.DateFrom))
	}
	if o.DateTo != "" {
		parts = append(parts, "before:"+field+":"+compact(o.DateTo))
	}
	return strings.Join(parts, " AND "), nil
}

func (c *Client) SearchURL(opts SearchOptions) (string, string, error) {
	expr, err := opts.buildExpr()
	if err != nil {
		return "", "", err
	}
	values := url.Values{}
	values.Set("expr", expr)
	if opts.SortBy == "newest" {
		values.Set("sort", "new")
	}
	if opts.Page > 1 {
		values.Set("page", strconv.Itoa(opts.Page))
	}
	return xhrBase + "?" + values.Encode(), expr, nil
}

// fetchWithRetry runs fetch with classified retries: 429 honors Retry-After,
// 5xx and transport errors back off 2s/4s; other 4xx (403 included) fail
// immediately. Context cancellation interrupts both requests and backoff.
func (c *Client) fetchWithRetry(ctx context.Context, requestURL string) ([]byte, error) {
	var body []byte
	var lastErr error
	for attempt := 0; attempt < c.maxRetries; attempt++ {
		if attempt > 0 {
			delay := time.Duration(attempt) * 2 * time.Second
			if fe, ok := lastErr.(*fetchError); ok && fe.retryAfter > 0 {
				if fe.retryAfter > 30*time.Second {
					fe.retryAfter = 30 * time.Second
				}
				delay = fe.retryAfter
			}
			if err := sleepContext(ctx, delay); err != nil {
				return nil, err
			}
		}
		body, lastErr = c.fetch(ctx, requestURL)
		if lastErr == nil {
			return body, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		fe, ok := lastErr.(*fetchError)
		if ok && !fe.retryable {
			return nil, fe
		}
	}
	return nil, lastErr
}

func sleepContext(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (c *Client) Search(ctx context.Context, opts SearchOptions) (SearchResponse, error) {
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

	searchURL, expr, err := c.SearchURL(opts)
	if err != nil {
		return SearchResponse{Query: opts.Query, SearchURL: searchURL, Blocked: false, ParseOK: false, Notice: defaultNotice}, err
	}

	body, lastErr := c.fetchWithRetry(ctx, searchURL)
	if lastErr != nil {
		return SearchResponse{
			Query: opts.Query, Expr: expr, SearchURL: searchURL, Source: sourceLabel(),
			RetrievedAt: nowUTC(), Page: page, Count: 0, ParseOK: false, Blocked: true,
			BlockedReason: lastErr.Error(), Notice: defaultNotice,
		}, nil
	}

	if blocked, reason := sniffBlocked(body); blocked {
		return SearchResponse{
			Query: opts.Query, Expr: expr, SearchURL: searchURL, Source: sourceLabel(),
			RetrievedAt: nowUTC(), Page: page, Count: 0, ParseOK: false, Blocked: true,
			BlockedReason: reason, Notice: defaultNotice,
		}, nil
	}

	results, totalResults, totalPages, parseOK, parseWarnings, parseErr := parseXHRLimited(body, limit)
	resp := SearchResponse{
		Query: opts.Query, Expr: expr, SearchURL: searchURL, Source: sourceLabel(),
		RetrievedAt: nowUTC(), Page: page, PerPage: limit,
		TotalResults: totalResults, TotalPages: totalPages,
		Count: len(results), Results: results, ParseOK: parseOK,
		ParseWarnings: parseWarnings, Notice: defaultNotice,
	}
	if parseErr != nil {
		resp.Blocked = true
		resp.BlockedReason = parseErr.Error()
	}
	if len(parseWarnings) > 0 {
		fmt.Fprintf(os.Stderr, "WARN parse warnings for %q: %s\n", expr, strings.Join(parseWarnings, "; "))
	}
	return resp, nil
}

const detailBase = "https://patents.google.com/patent/"

// FetchDetail retrieves and parses one patent detail page. Blocked/parse
// failures are reported in the response (not swallowed) so a caller never
// mistakes an unread page for a data-free patent.
func (c *Client) FetchDetail(ctx context.Context, pub string, claimsLimit int) (DetailResponse, error) {
	pub = strings.ToUpper(strings.TrimSpace(pub))
	if err := ValidatePublicationNumber(pub); err != nil {
		return DetailResponse{}, err
	}
	detailURL := detailBase + pub + "/en"

	body, lastErr := c.fetchWithRetry(ctx, detailURL)
	if lastErr != nil {
		return DetailResponse{PublicationNumber: pub, DetailURL: detailURL, Source: sourceLabel(),
			RetrievedAt: nowUTC(), ParseOK: false, Blocked: true, BlockedReason: lastErr.Error(), Notice: detailNotice}, nil
	}
	if blocked, reason := sniffBlocked(body); blocked {
		return DetailResponse{PublicationNumber: pub, DetailURL: detailURL, Source: sourceLabel(),
			RetrievedAt: nowUTC(), ParseOK: false, Blocked: true, BlockedReason: reason, Notice: detailNotice}, nil
	}
	resp, parseErr := ParseDetailPage(body, pub, claimsLimit)
	resp.Source = sourceLabel()
	resp.RetrievedAt = nowUTC()
	if len(resp.ParseWarnings) > 0 {
		fmt.Fprintf(os.Stderr, "WARN detail parse warnings for %s: %s\n", pub, strings.Join(resp.ParseWarnings, "; "))
	}
	if parseErr != nil {
		resp.ParseOK = false
		resp.Blocked = true
		resp.BlockedReason = parseErr.Error()
		resp.Notice = detailNotice
	}
	return resp, nil
}

// fetch performs one HTTP GET and classifies the outcome into fetchError.
func (c *Client) fetch(ctx context.Context, requestURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Accept", "application/json, text/html, */*")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("Referer", "https://patents.google.com/")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, &fetchError{retryable: true, msg: fmt.Sprintf("Google Patents request failed: %v", err)}
	}
	defer resp.Body.Close()
	// Read one byte past the cap so an oversized body is detected explicitly
	// instead of silently truncated (which would surface as a bogus parse error).
	const maxBodySize = 8 << 20
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxBodySize+1))
	if readErr != nil {
		return nil, &fetchError{retryable: true, msg: fmt.Sprintf("read response: %v", readErr)}
	}
	if len(raw) > maxBodySize {
		return nil, &fetchError{status: resp.StatusCode, retryable: false, msg: fmt.Sprintf("response_too_large: upstream body exceeds %d MiB limit", maxBodySize>>20)}
	}
	body := raw
	status := resp.StatusCode
	switch {
	case status == http.StatusTooManyRequests:
		return nil, &fetchError{status: status, retryable: true, retryAfter: parseRetryAfter(resp.Header.Get("Retry-After")), msg: "Google Patents returned HTTP 429 (rate limited; backing off per Retry-After)"}
	case status == http.StatusRequestTimeout:
		return nil, &fetchError{status: status, retryable: true, msg: "Google Patents returned HTTP 408 (request timeout; retrying)"}
	case status == http.StatusForbidden || status == http.StatusUnauthorized:
		return nil, &fetchError{status: status, retryable: false, msg: fmt.Sprintf("Google Patents returned HTTP %d (access denied; consider proxy configuration; not retried)", status)}
	case status >= 500:
		return nil, &fetchError{status: status, retryable: true, msg: fmt.Sprintf("Google Patents returned HTTP %d (server error; retrying)", status)}
	case status != http.StatusOK:
		return nil, &fetchError{status: status, retryable: false, msg: fmt.Sprintf("Google Patents returned HTTP %d", status)}
	}
	return body, nil
}

// parseRetryAfter understands seconds and HTTP-date forms; unknown forms
// return 0 and the caller falls back to its default backoff.
func parseRetryAfter(value string) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(value); err == nil && seconds >= 0 {
		return time.Duration(seconds) * time.Second
	}
	if when, err := http.ParseTime(value); err == nil {
		if d := time.Until(when); d > 0 {
			return d
		}
	}
	return 0
}

func sourceLabel() string { return "Google Patents (web index; not an official CNIPA API)" }

func nowUTC() string { return time.Now().UTC().Format(time.RFC3339) }
