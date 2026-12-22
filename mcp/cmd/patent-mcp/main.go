package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"github.com/runstor/go-patent-mcp/internal/patent"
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
	mcpServer := server.NewMCPServer("go-patent-mcp", patent.Version)
	tool := mcp.NewTool("search_cn_patents",
		mcp.WithDescription("Search Chinese patent publications through the patent provider router: EPO OPS (official machine-readable API, primary when EPO_OPS credentials are configured) with Google Patents web index as fallback. Returns candidate records for prior-art review; zero hits can also mean blocked access or the 18-month publication blind spot, so check blocked/parse_ok and provider in the response. Not a legal novelty conclusion. IMPORTANT retry discipline: if the response contains error.code GOOGLE_PATENTS_TEMPORARILY_UNAVAILABLE or GOOGLE_PATENTS_RATE_LIMITED, do NOT call this tool again until retry_after_secs has elapsed; tell the user the data source is temporarily unavailable, or use diagnose_patent_provider / an alternative patent source instead."),
		mcp.WithString("query", mcp.Description("Structured mode (default): technical keywords matched per term_mode (phrase = exact phrase, terms = whitespace-split quoted terms AND-joined — use terms for prior-art recall). Raw mode (raw_expression=true): a complete Google Patents expression, passed through as-is; date params still apply and field params are rejected")),
		mcp.WithString("title", mcp.Description("Title keywords; mapped to the (ti) field operator")),
		mcp.WithString("abstract", mcp.Description("Abstract keywords; mapped to the (ab) field operator")),
		mcp.WithString("claims", mcp.Description("Claim keywords; mapped to the (clm) field operator")),
		mcp.WithString("applicant", mcp.Description("Applicant/assignee name; mapped to the (pa) field operator, e.g. competitor monitoring")),
		mcp.WithNumber("limit", mcp.Description("Maximum records to return (default 10)"), mcp.Min(1), mcp.Max(50), mcp.DefaultNumber(10)),
		mcp.WithNumber("page", mcp.Description("1-based result page; total_results/total_pages in the response tell whether more pages exist"), mcp.Min(1), mcp.Max(100), mcp.DefaultNumber(1)),
		mcp.WithString("date_from", mcp.Description("Optional lower bound YYYY-MM-DD")),
		mcp.WithString("date_to", mcp.Description("Optional upper bound YYYY-MM-DD; the day itself is included by the upstream date operators — pass the next day for an exclusive bound")),
		mcp.WithString("date_field", mcp.Description("Which date the bounds apply to. Note: filings younger than 18 months may not be published yet; zero hits is not proof of absence"), mcp.Enum("filing", "publication", "priority"), mcp.DefaultString("filing")),
		mcp.WithString("sort_by", mcp.Description("Optional sort"), mcp.Enum("relevance", "newest")),
		mcp.WithString("term_mode", mcp.Description("How structured-mode values match: phrase = quoted exact phrase (precision); terms = whitespace-split quoted terms AND-joined (use for prior-art recall)"), mcp.Enum("phrase", "terms"), mcp.DefaultString("phrase")),
		mcp.WithBoolean("raw_expression", mcp.Description("Advanced mode: treat query as a complete Google Patents expression without escaping; date params still apply; field params are rejected")),
	)
	mcpServer.AddTool(tool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args := request.GetArguments()
		str := func(name string) string { s, _ := args[name].(string); return s }
		query, title, abstract, claims, applicant := str("query"), str("title"), str("abstract"), str("claims"), str("applicant")
		termMode := str("term_mode")
		rawExpression := false
		if b, ok := args["raw_expression"].(bool); ok {
			rawExpression = b
		}
		if query == "" && title == "" && abstract == "" && claims == "" && applicant == "" {
			return mcp.NewToolResultError("at least one of query, title, abstract, claims or applicant is required"), nil
		}
		limit, err := intArg(args, "limit", 10)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		page, err := intArg(args, "page", 1)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		dateFrom, dateTo, dateField, sortBy := str("date_from"), str("date_to"), str("date_field"), str("sort_by")
		if sortBy != "" && sortBy != "relevance" && sortBy != "newest" {
			return mcp.NewToolResultError("sort_by must be relevance or newest"), nil
		}
		if dateField != "" && dateField != "filing" && dateField != "publication" && dateField != "priority" {
			return mcp.NewToolResultError("date_field must be filing, publication or priority"), nil
		}
		if limit < 1 || limit > 50 {
			return mcp.NewToolResultError("limit must be between 1 and 50"), nil
		}
		if page < 1 || page > 100 {
			return mcp.NewToolResultError("page must be between 1 and 100"), nil
		}
		for name, value := range map[string]string{"date_from": dateFrom, "date_to": dateTo} {
			if value == "" {
				continue
			}
			if _, err := time.Parse("2006-01-02", value); err != nil {
				return mcp.NewToolResultError(name + " must use YYYY-MM-DD"), nil
			}
		}
		if dateFrom != "" && dateTo != "" && dateFrom > dateTo {
			return mcp.NewToolResultError("date_from must not be after date_to"), nil
		}

		result, err := router.Search(ctx, patent.SearchOptions{
			Query: query, Title: title, Abstract: abstract, Claims: claims, Applicant: applicant,
			Limit: limit, Page: page, DateFrom: dateFrom, DateTo: dateTo, DateField: dateField, SortBy: sortBy,
			TermMode: termMode, RawExpression: rawExpression,
		})
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		payload, err := json.MarshalIndent(result, "", "  ")
		if err != nil {
			return nil, fmt.Errorf("encode result: %w", err)
		}
		if result.Blocked {
			fmt.Fprintf(os.Stderr, "WARN blocked/parse failure for %q: %s\n", query+title+abstract+claims+applicant, result.BlockedReason)
		}
		return mcp.NewToolResultText(string(payload)), nil
	})
	detailTool := mcp.NewTool("get_patent_detail",
		mcp.WithDescription("Fetch one patent's detail from the patent provider router (EPO OPS biblio+claims when configured, Google Patents detail page as fallback): abstract, claims, legal status/events, applicant, inventors, dates, IPC/CPC codes, backward citations, similar documents and worldwide family. Use it to verify a candidate found by search_cn_patents before citing it in a disclosure. Fields are best-effort; blocked/parse_ok and provider must be checked. IMPORTANT retry discipline: if the response contains error.code GOOGLE_PATENTS_TEMPORARILY_UNAVAILABLE or GOOGLE_PATENTS_RATE_LIMITED, do NOT call this tool again until retry_after_secs has elapsed; tell the user the data source is temporarily unavailable, or use diagnose_patent_provider / an alternative patent source instead."),
		mcp.WithString("publication_number", mcp.Required(), mcp.Description("Patent publication number, e.g. CN123456A, US2024000123A1")),
		mcp.WithNumber("claims_limit", mcp.Description("Maximum number of claims to return (0 = all; default 20)")),
	)
	mcpServer.AddTool(detailTool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args := request.GetArguments()
		pub, _ := args["publication_number"].(string)
		claimsLimit, err := intArg(args, "claims_limit", 20)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if claimsLimit < 0 || claimsLimit > 100 {
			return mcp.NewToolResultError("claims_limit must be between 0 and 100"), nil
		}
		if err := patent.ValidatePublicationNumber(pub); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		result, err := router.FetchDetail(ctx, pub, claimsLimit)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		payload, err := json.MarshalIndent(result, "", "  ")
		if err != nil {
			return nil, fmt.Errorf("encode result: %w", err)
		}
		if result.Blocked {
			fmt.Fprintf(os.Stderr, "WARN blocked/parse failure for %s: %s\n", result.PublicationNumber, result.BlockedReason)
		}
		return mcp.NewToolResultText(string(payload)), nil
	})

	diagnoseTool := mcp.NewTool("diagnose_patent_provider",
		mcp.WithDescription("Report every patent provider's status: per-provider configured/available/circuit-breaker/diagnosis (EPO OPS auth or quota failures; Google Patents google.com vs patents.google.com probe) plus the shared proxy path, and which provider is currently active. Also reports the persistent cache layer (cache: persistent/path/entries/bytes). Low-frequency, cached 5 min; call it when search_cn_patents or get_patent_detail returns blocked=true; do NOT use it to probe whether a block has lifted — results are cached and probes do not bypass circuit breakers. No cookies or credentials are sent or logged."),
	)
	mcpServer.AddTool(diagnoseTool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		diagnosis := router.Diagnose(ctx)
		payload, err := json.MarshalIndent(diagnosis, "", "  ")
		if err != nil {
			return nil, fmt.Errorf("encode diagnosis: %w", err)
		}
		return mcp.NewToolResultText(string(payload)), nil
	})

	if err := server.ServeStdio(mcpServer); err != nil {
		router.Close()
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	router.Close()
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
