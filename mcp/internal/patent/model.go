package patent

// Result is a normalized candidate record. Search output is evidence for review,
// not a legal opinion or a novelty determination.
type Result struct {
	PublicationNumber string `json:"publication_number"`
	Title             string `json:"title"`
	// Snippet is the upstream SEARCH-RESULT fragment (query-highlighted), NOT
	// the patent's full abstract. Use get_patent_detail for the real abstract
	// before quoting it in any report.
	Snippet         string   `json:"snippet,omitempty"`
	Applicant       string   `json:"applicant,omitempty"`
	Inventors       []string `json:"inventors,omitempty"`
	FilingDate      string   `json:"filing_date,omitempty"`
	PublicationDate string   `json:"publication_date,omitempty"`
	PriorityDate    string   `json:"priority_date,omitempty"`
	PDFURL          string   `json:"pdf_url,omitempty"`
	PatentURL       string   `json:"patent_url"`
}

// MCPError is the structured error contract between the MCP server and the
// calling agent. When Error is non-nil the result list is NOT evidence of
// absence; the agent must honor Retryable/RetryAfterSecs and must not repeat
// the call until retry_after_secs has elapsed (or the diagnosis changes).
type MCPError struct {
	Code           string `json:"code"`
	Message        string `json:"message"`
	Provider       string `json:"provider"`
	Retryable      bool   `json:"retryable"`
	RetryAfterSecs int    `json:"retry_after_secs,omitempty"`
}

// Structured error codes, surfaced verbatim so agents can branch on them.
const (
	CodeTempUnavailable = "GOOGLE_PATENTS_TEMPORARILY_UNAVAILABLE" // 503 or circuit breaker open
	CodeRateLimited     = "GOOGLE_PATENTS_RATE_LIMITED"            // 429
	CodeForbidden       = "GOOGLE_PATENTS_FORBIDDEN"               // 403: do not auto-retry
	CodeChallenge       = "GOOGLE_PATENTS_CHALLENGE_PAGE"          // 200 with HTML challenge/consent page
	CodeTransportError  = "GOOGLE_PATENTS_TRANSPORT_ERROR"         // proxy/network unreachable or timeout
	CodeParseError      = "GOOGLE_PATENTS_PARSE_ERROR"             // payload unreadable / schema drift

	// EPO OPS provider error codes
	CodeEPOUnavailable  = "EPO_OPS_TEMPORARILY_UNAVAILABLE" // 5xx/408 or circuit breaker open
	CodeEPORateLimited  = "EPO_OPS_RATE_LIMITED"            // 429
	CodeEPOForbidden    = "EPO_OPS_FORBIDDEN"               // 403: quota/access, do not auto-retry
	CodeEPOAuthFailed   = "EPO_OPS_AUTH_FAILED"             // 401: bad credentials or expired token
	CodeEPOTransport    = "EPO_OPS_TRANSPORT_ERROR"         // proxy/network unreachable or timeout
	CodeEPOParse        = "EPO_OPS_PARSE_ERROR"             // payload unreadable / schema drift
	CodeEPOBadRequest   = "EPO_OPS_BAD_REQUEST"             // 400: CQL syntax rejected
	CodeEPONotFound     = "EPO_OPS_NOT_FOUND"               // 404: publication not in OPS
	CodeEPONotConfigured = "EPO_OPS_NOT_CONFIGURED"         // credentials absent

	// Router-level code when every configured provider failed
	CodeAllProvidersUnavailable = "PATENT_PROVIDERS_UNAVAILABLE"
)

// ProviderFailure records one provider's failure inside a router-aggregated
// response so the agent can see which sources were tried and why they failed.
type ProviderFailure struct {
	Provider       string `json:"provider"`
	Code           string `json:"code"`
	Message        string `json:"message"`
	Retryable      bool   `json:"retryable"`
	RetryAfterSecs int    `json:"retry_after_secs,omitempty"`
}

// SearchResponse is the MCP-facing result envelope. Blocked/ParseOK exist so a
// caller can distinguish "no hits" from "the upstream page could not be read";
// an empty result list must never be read as proof that prior art does not exist.
type SearchResponse struct {
	Query         string   `json:"query"`
	Expr          string   `json:"expr,omitempty"`
	SearchURL     string   `json:"search_url"`
	Source        string   `json:"source"`
	RetrievedAt   string   `json:"retrieved_at"`
	Page          int      `json:"page"`
	PerPage       int      `json:"per_page,omitempty"`
	TotalResults  int      `json:"total_results,omitempty"`
	TotalPages    int      `json:"total_pages,omitempty"`
	Count         int      `json:"count"`
	Results       []Result `json:"results"`
	ParseOK       bool     `json:"parse_ok"`
	Error         *MCPError `json:"error,omitempty"`
	Provider       string            `json:"provider,omitempty"`
	ProviderErrors []ProviderFailure `json:"provider_errors,omitempty"`
	Blocked        bool              `json:"blocked"`
	BlockedReason  string            `json:"blocked_reason,omitempty"`
	// ParseWarnings lists structural oddities (schema drift, entries missing
	// publication numbers) that do not block but weaken confidence in a zero
	// or partial result. The Skill must surface them next to any "no hits" claim.
	ParseWarnings []string `json:"parse_warnings,omitempty"`
	Notice        string   `json:"notice"`
}

// LegalEvent is one entry of the patent's legal-events timeline.
type LegalEvent struct {
	Date  string `json:"date,omitempty"`
	Title string `json:"title,omitempty"`
}

// Citation is one backward/similar reference row on the detail page.
type Citation struct {
	PublicationNumber string `json:"publication_number"`
	Title             string `json:"title,omitempty"`
	Applicant         string `json:"applicant,omitempty"`
	PublicationDate   string `json:"publication_date,omitempty"`
	URL               string `json:"url,omitempty"`
}

// FamilyApplication is one member of the worldwide (simple patent family).
type FamilyApplication struct {
	CountryCode       string `json:"country_code"`
	ApplicationNumber string `json:"application_number"`
}

// DetailResponse is the MCP-facing envelope for get_patent_detail.
type DetailResponse struct {
	PublicationNumber string   `json:"publication_number"`
	Title             string   `json:"title,omitempty"`
	Abstract          string   `json:"abstract,omitempty"`
	Claims            []string `json:"claims,omitempty"`
	ClaimsTotal       int      `json:"claims_total,omitempty"`
	// ClaimsParseOK is false when the page has claims markup but fewer claims
	// were extracted than the page declares, or none at all.
	ClaimsParseOK       bool     `json:"claims_parse_ok"`
	ClaimsParseWarnings []string `json:"claims_parse_warnings,omitempty"`
	// LegalStatus is the title of the LAST event in the page timeline; DOM
	// order is not guaranteed to be time order and it is not CNIPA data, so it
	// is a low-confidence hint. Consumers must read legal_events instead.
	LegalStatus           string              `json:"legal_status,omitempty"`
	LegalStatusConfidence string              `json:"legal_status_confidence,omitempty"`
	LegalEvents           []LegalEvent        `json:"legal_events,omitempty"`
	Applicant             string              `json:"applicant,omitempty"`
	Inventors             []string            `json:"inventors,omitempty"`
	FilingDate            string              `json:"filing_date,omitempty"`
	PublicationDate       string              `json:"publication_date,omitempty"`
	PriorityDate          string              `json:"priority_date,omitempty"`
	Classifications       []string            `json:"classifications,omitempty"`
	BackwardCitations     []Citation          `json:"backward_citations,omitempty"`
	SimilarDocuments      []Citation          `json:"similar_documents,omitempty"`
	Family                []FamilyApplication `json:"family,omitempty"`
	DetailURL             string              `json:"detail_url"`
	PDFURL                string              `json:"pdf_url,omitempty"`
	Source                string              `json:"source"`
	RetrievedAt           string              `json:"retrieved_at"`
	ParseOK               bool                `json:"parse_ok"`
	ParseWarnings         []string            `json:"parse_warnings,omitempty"`
	Provider              string              `json:"provider,omitempty"`
	ProviderErrors        []ProviderFailure   `json:"provider_errors,omitempty"`
	Error                 *MCPError           `json:"error,omitempty"`
	Blocked               bool                `json:"blocked"`
	BlockedReason         string              `json:"blocked_reason,omitempty"`
	Notice                string              `json:"notice"`
}

const detailNotice = "详情信息由 Google Patents 详情页尽力解析，字段可能缺失；权利要求以官方文本为准。" +
	"同族与引用信息用于 FTO/现有技术线索，不构成法律结论。正式引用前请在 CNIPA 官方库复核原文。"

const defaultNotice = "结果仅为查新候选证据；检索覆盖、排序和上游索引可能不完整。" +
	"申请日在18个月内的申请可能尚未公开，零命中不等于不存在。" +
	"正式交底前请在 CNIPA 官方公布库(epub.cnipa.gov.cn)复核原文。不构成新颖性/创造性或法律结论。"
