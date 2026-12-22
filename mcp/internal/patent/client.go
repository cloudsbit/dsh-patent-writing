package patent

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const xhrBase = "https://patents.google.com/xhr/query"

// SearchOptions intentionally keeps the interface small and transparent.
// Field params (Title/Abstract/Claims/Applicant) are mapped to Google Patents
// field operators so callers do not need to remember the raw syntax.
type SearchOptions struct {
	Query      string // free-form terms or a full Google Patents expression
	Title      string // (ti)...
	Abstract   string // (ab)...
	Claims     string // (clm)...
	Applicant  string // (pa)...
	Limit      int
	Page       int    // 1-based
	DateFrom   string // YYYY-MM-DD; optional
	DateTo     string // YYYY-MM-DD; optional
	DateField  string // filing (default) | publication | priority
	SortBy     string // relevance | newest
}

type Client struct {
	httpClient *http.Client
	userAgent  string
	maxRetries int
}

func NewClient(timeout time.Duration) *Client {
	if timeout <= 0 { timeout = 45 * time.Second }
	return &Client{
		httpClient: &http.Client{Timeout: timeout},
		userAgent:  "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0 Safari/537.36 go-patent-mcp/0.2",
		maxRetries: 3,
	}
}

// buildExpr turns the fielded options into one Google Patents expression and
// also returns it so the response can be audited against what was searched.
func (o SearchOptions) buildExpr() (string, error) {
	var parts []string
	add := func(op, val string) {
		if v := strings.TrimSpace(val); v != "" { parts = append(parts, "("+op+")"+v) }
	}
	add("ti", o.Title)
	add("ab", o.Abstract)
	add("clm", o.Claims)
	add("pa", o.Applicant)
	if q := strings.TrimSpace(o.Query); q != "" { parts = append(parts, "("+q+")") }
	if len(parts) == 0 { return "", fmt.Errorf("at least one of query, title, abstract, claims or applicant must be set") }
	parts = append(parts, "country:CN")
	field := o.DateField
	if field == "" { field = "filing" }
	switch field {
	case "filing", "publication", "priority":
	default:
		return "", fmt.Errorf("date_field must be filing, publication or priority")
	}
	compact := func(d string) string { return strings.ReplaceAll(d, "-", "") }
	if o.DateFrom != "" { parts = append(parts, "after:"+field+":"+compact(o.DateFrom)) }
	if o.DateTo != "" { parts = append(parts, "before:"+field+":"+compact(o.DateTo)) }
	return strings.Join(parts, " AND "), nil
}

func (c *Client) SearchURL(opts SearchOptions) (string, string, error) {
	expr, err := opts.buildExpr()
	if err != nil { return "", "", err }
	values := url.Values{}
	values.Set("expr", expr)
	if opts.SortBy == "newest" { values.Set("sort", "new") }
	if opts.Page > 1 { values.Set("page", strconv.Itoa(opts.Page)) }
	return xhrBase + "?" + values.Encode(), expr, nil
}

func (c *Client) Search(ctx context.Context, opts SearchOptions) (SearchResponse, error) {
	limit := opts.Limit
	if limit <= 0 { limit = 10 }
	if limit > 50 { limit = 50 }
	page := opts.Page
	if page < 1 { page = 1 }

	searchURL, expr, err := c.SearchURL(opts)
	if err != nil {
		return SearchResponse{Query: opts.Query, SearchURL: searchURL, Blocked: false, ParseOK: false, Notice: defaultNotice}, err
	}

	var body []byte
	var lastErr error
	for attempt := 0; attempt < c.maxRetries; attempt++ {
		if attempt > 0 { time.Sleep(time.Duration(attempt) * 2 * time.Second) }
		body, lastErr = c.fetch(ctx, searchURL)
		if lastErr == nil { break }
		if ctx.Err() != nil { break }
	}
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

	results, totalResults, totalPages, parseOK, parseErr := parseXHRLimited(body, limit)
	resp := SearchResponse{
		Query: opts.Query, Expr: expr, SearchURL: searchURL, Source: sourceLabel(),
		RetrievedAt: nowUTC(), Page: page, PerPage: limit,
		TotalResults: totalResults, TotalPages: totalPages,
		Count: len(results), Results: results, ParseOK: parseOK,
		Notice: defaultNotice,
	}
	if parseErr != nil { resp.Blocked = true; resp.BlockedReason = parseErr.Error() }
	return resp, nil
}

const detailBase = "https://patents.google.com/patent/"

// FetchDetail retrieves and parses one patent detail page. Blocked/parse
// failures are reported in the response (not swallowed) so a caller never
// mistakes an unread page for a data-free patent.
func (c *Client) FetchDetail(ctx context.Context, pub string, claimsLimit int) (DetailResponse, error) {
	pub = strings.ToUpper(strings.TrimSpace(pub))
	if err := ValidatePublicationNumber(pub); err != nil { return DetailResponse{}, err }
	detailURL := detailBase + pub + "/en"

	var body []byte
	var lastErr error
	for attempt := 0; attempt < c.maxRetries; attempt++ {
		if attempt > 0 { time.Sleep(time.Duration(attempt) * 2 * time.Second) }
		body, lastErr = c.fetch(ctx, detailURL)
		if lastErr == nil { break }
		if ctx.Err() != nil { break }
	}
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
	if parseErr != nil {
		resp.ParseOK = false
		resp.Blocked = true
		resp.BlockedReason = parseErr.Error()
		resp.Notice = detailNotice
	}
	return resp, nil
}

func (c *Client) fetch(ctx context.Context, searchURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, searchURL, nil)
	if err != nil { return nil, fmt.Errorf("build request: %w", err) }
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("Referer", "https://patents.google.com/")
	resp, err := c.httpClient.Do(req)
	if err != nil { return nil, fmt.Errorf("Google Patents request failed: %w", err) }
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil { return nil, fmt.Errorf("read response: %w", err) }
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return nil, fmt.Errorf("Google Patents returned HTTP %d (rate limited or unavailable; retry later)", resp.StatusCode)
	}
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusUnauthorized {
		return nil, fmt.Errorf("Google Patents returned HTTP %d (access denied; consider proxy configuration)", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Google Patents returned HTTP %d", resp.StatusCode)
	}
	return body, nil
}

func sourceLabel() string { return "Google Patents (web index; not an official CNIPA API)" }

func nowUTC() string { return time.Now().UTC().Format(time.RFC3339) }
