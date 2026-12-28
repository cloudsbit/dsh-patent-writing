// patent-mcp serves the three patent tools over MCP stdio, implemented on
// the official SDK github.com/modelcontextprotocol/go-sdk.
//
// Tools are registered with the low-level Server.AddTool: no input schema
// validation happens in the SDK, so every handler keeps the same manual
// validation, error wording, and JSON output formatting as before. The
// input schemas (schemas.go) are byte-identical to what the previous
// mcp-go-based build served.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/runstor/go-patent-mcp/internal/patent"
)

const (
	searchDesc   = "Search Chinese patent publications through the patent provider router: EPO OPS (official machine-readable API, primary when EPO_OPS credentials are configured) with Google Patents web index as fallback. Returns candidate records for prior-art review; zero hits can also mean blocked access or the 18-month publication blind spot, so check blocked/parse_ok and provider in the response. Not a legal novelty conclusion. IMPORTANT retry discipline: if the response contains error.code GOOGLE_PATENTS_TEMPORARILY_UNAVAILABLE or GOOGLE_PATENTS_RATE_LIMITED, do NOT call this tool again until retry_after_secs has elapsed; tell the user the data source is temporarily unavailable, or use diagnose_patent_provider / an alternative patent source instead."
	detailDesc   = "Fetch one patent's detail from the patent provider router (EPO OPS biblio+claims when configured, Google Patents detail page as fallback): abstract, claims, legal status/events, applicant, inventors, dates, IPC/CPC codes, backward citations, similar documents and worldwide family. Use it to verify a candidate found by search_cn_patents before citing it in a disclosure. Fields are best-effort; blocked/parse_ok and provider must be checked. IMPORTANT retry discipline: if the response contains error.code GOOGLE_PATENTS_TEMPORARILY_UNAVAILABLE or GOOGLE_PATENTS_RATE_LIMITED, do NOT call this tool again until retry_after_secs has elapsed; tell the user the data source is temporarily unavailable, or use diagnose_patent_provider / an alternative patent source instead."
	diagnoseDesc = "Report every patent provider's status: per-provider configured/available/circuit-breaker/diagnosis (EPO OPS auth or quota failures; Google Patents google.com vs patents.google.com probe) plus the shared proxy path, and which provider is currently active. Also reports the persistent cache layer (cache: persistent/path/entries/bytes). Low-frequency, cached 5 min; call it when search_cn_patents or get_patent_detail returns blocked=true; do NOT use it to probe whether a block has lifted — results are cached and probes do not bypass circuit breakers. No cookies or credentials are sent or logged."
)

func main() {
	// Provider priority: EPO OPS (official machine-readable API) first when
	// credentials are configured, Google Patents web index as the fallback.
	// Both are always registered so diagnostics can report every source.
	providers := []patent.Provider{
		patent.NewEPOClient(patent.EPOConfigFromEnv(), 45*time.Second),
		patent.NewClient(45 * time.Second),
	}
	router := patent.NewRouter(providers...)

	srv := mcp.NewServer(&mcp.Implementation{Name: "go-patent-mcp", Version: patent.Version}, nil)
	srv.AddTool(&mcp.Tool{
		Name:        "search_cn_patents",
		Description: searchDesc,
		InputSchema: json.RawMessage(searchSchema),
	}, searchHandler(router))
	srv.AddTool(&mcp.Tool{
		Name:        "get_patent_detail",
		Description: detailDesc,
		InputSchema: json.RawMessage(detailSchema),
	}, detailHandler(router))
	srv.AddTool(&mcp.Tool{
		Name:        "diagnose_patent_provider",
		Description: diagnoseDesc,
		InputSchema: json.RawMessage(diagnoseSchema),
	}, diagnoseHandler(router))

	if err := srv.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		router.Close()
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	router.Close()
}

// searchHandler adapts router.Search into an MCP tool handler, preserving
// the argument validation of the previous implementation.
func searchHandler(router *patent.Router) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args := arguments(req)
		str := func(name string) string { s, _ := args[name].(string); return s }
		query, title, abstract, claims, applicant := str("query"), str("title"), str("abstract"), str("claims"), str("applicant")
		termMode := str("term_mode")
		rawExpression := false
		if b, ok := args["raw_expression"].(bool); ok {
			rawExpression = b
		}
		if query == "" && title == "" && abstract == "" && claims == "" && applicant == "" {
			return errorResult("at least one of query, title, abstract, claims or applicant is required"), nil
		}
		limit, err := intArg(args, "limit", 10)
		if err != nil {
			return errorResult(err.Error()), nil
		}
		page, err := intArg(args, "page", 1)
		if err != nil {
			return errorResult(err.Error()), nil
		}
		dateFrom, dateTo, dateField, sortBy := str("date_from"), str("date_to"), str("date_field"), str("sort_by")
		if sortBy != "" && sortBy != "relevance" && sortBy != "newest" {
			return errorResult("sort_by must be relevance or newest"), nil
		}
		if dateField != "" && dateField != "filing" && dateField != "publication" && dateField != "priority" {
			return errorResult("date_field must be filing, publication or priority"), nil
		}
		if limit < 1 || limit > 50 {
			return errorResult("limit must be between 1 and 50"), nil
		}
		if page < 1 || page > 100 {
			return errorResult("page must be between 1 and 100"), nil
		}
		for name, value := range map[string]string{"date_from": dateFrom, "date_to": dateTo} {
			if value == "" {
				continue
			}
			if _, err := time.Parse("2006-01-02", value); err != nil {
				return errorResult(name + " must use YYYY-MM-DD"), nil
			}
		}
		if dateFrom != "" && dateTo != "" && dateFrom > dateTo {
			return errorResult("date_from must not be after date_to"), nil
		}

		result, err := router.Search(ctx, patent.SearchOptions{
			Query: query, Title: title, Abstract: abstract, Claims: claims, Applicant: applicant,
			Limit: limit, Page: page, DateFrom: dateFrom, DateTo: dateTo, DateField: dateField, SortBy: sortBy,
			TermMode: termMode, RawExpression: rawExpression,
		})
		if err != nil {
			return errorResult(err.Error()), nil
		}
		payload, err := json.MarshalIndent(result, "", "  ")
		if err != nil {
			return nil, fmt.Errorf("encode result: %w", err)
		}
		if result.Blocked {
			fmt.Fprintf(os.Stderr, "WARN blocked/parse failure for %q: %s\n", query+title+abstract+claims+applicant, result.BlockedReason)
		}
		return textResult(string(payload)), nil
	}
}

// detailHandler adapts router.FetchDetail into an MCP tool handler.
func detailHandler(router *patent.Router) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args := arguments(req)
		pub, _ := args["publication_number"].(string)
		claimsLimit, err := intArg(args, "claims_limit", 20)
		if err != nil {
			return errorResult(err.Error()), nil
		}
		if claimsLimit < 0 || claimsLimit > 100 {
			return errorResult("claims_limit must be between 0 and 100"), nil
		}
		if err := patent.ValidatePublicationNumber(pub); err != nil {
			return errorResult(err.Error()), nil
		}
		result, err := router.FetchDetail(ctx, pub, claimsLimit)
		if err != nil {
			return errorResult(err.Error()), nil
		}
		payload, err := json.MarshalIndent(result, "", "  ")
		if err != nil {
			return nil, fmt.Errorf("encode result: %w", err)
		}
		if result.Blocked {
			fmt.Fprintf(os.Stderr, "WARN blocked/parse failure for %s: %s\n", result.PublicationNumber, result.BlockedReason)
		}
		return textResult(string(payload)), nil
	}
}

// diagnoseHandler adapts router.Diagnose into an MCP tool handler.
func diagnoseHandler(router *patent.Router) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		diagnosis := router.Diagnose(ctx)
		payload, err := json.MarshalIndent(diagnosis, "", "  ")
		if err != nil {
			return nil, fmt.Errorf("encode diagnosis: %w", err)
		}
		return textResult(string(payload)), nil
	}
}

// arguments decodes the raw JSON arguments of a tools/call request into the
// map form the validation helpers expect. Missing arguments decode to an
// empty map.
func arguments(req *mcp.CallToolRequest) map[string]any {
	args := map[string]any{}
	if len(req.Params.Arguments) > 0 {
		if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
			args = map[string]any{}
		}
	}
	return args
}

// textResult returns the JSON payload as the tool's text content.
func textResult(payload string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: payload}}}
}

// errorResult reports a tool-level failure (CallToolResult.IsError), matching
// the previous mcp-go NewToolResultError behavior.
func errorResult(message string) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{&mcp.TextContent{Text: message}},
	}
}

// intArg reads an optional JSON number argument and rejects non-integer
// values (JSON numbers arrive as float64; 10.5 must not be silently truncated).
func intArg(args map[string]any, name string, def int) (int, error) {
	value, present := args[name]
	if !present || value == nil {
		return def, nil
	}
	number, ok := value.(float64)
	if !ok {
		return def, fmt.Errorf("%s must be a number", name)
	}
	if number != math.Trunc(number) {
		return def, fmt.Errorf("%s must be an integer", name)
	}
	return int(number), nil
}
