package patent

import (
	"encoding/json"
	"fmt"
	"strings"
)

// xhrResponse mirrors the JSON returned by patents.google.com/xhr/query.
// Only fields we consume are declared; the payload has many more.
type xhrResponse struct {
	Results *struct {
		TotalNumResults int `json:"total_num_results"`
		TotalNumPages   int `json:"total_num_pages"`
		Cluster         []struct {
			Result []struct {
				Patent *xhrPatent `json:"patent"`
			} `json:"result"`
		} `json:"cluster"`
	} `json:"results"`
}

type xhrPatent struct {
	PublicationNumber string          `json:"publication_number"`
	Title             json.RawMessage `json:"title"`
	Snippet           string          `json:"snippet"`
	Assignee          json.RawMessage `json:"assignee"`
	Inventor          json.RawMessage `json:"inventor"`
	FilingDate        string          `json:"filing_date"`
	PublicationDate   string          `json:"publication_date"`
	PriorityDate      string          `json:"priority_date"`
	PDF               string          `json:"pdf"`
}

// parseXHRLimited decodes one page of the xhr/query JSON payload. It returns
// parseOK=false when the payload cannot be interpreted (upstream layout change),
// which callers must surface instead of reporting an empty result set.
// parseXHRLimited returns parseWarnings describing fields that looked
// structurally wrong even when decoding succeeded, so a caller can tell
// "genuinely zero hits" from "upstream schema drifted".
func parseXHRLimited(body []byte, limit int) (results []Result, totalResults, totalPages int, parseOK bool, parseWarnings []string, err error) {
	var payload xhrResponse
	if decErr := json.Unmarshal(body, &payload); decErr != nil {
		return nil, 0, 0, false, nil, fmt.Errorf("decode xhr/query JSON: %w", decErr)
	}
	if payload.Results == nil {
		// A well-formed JSON object without results indicates a blocked or
		// consent page served as JSON, or an upstream schema change.
		return nil, 0, 0, false, nil, fmt.Errorf("xhr/query payload has no results object")
	}
	parseOK = true
	totalResults = payload.Results.TotalNumResults
	totalPages = payload.Results.TotalNumPages
	// Consistency checks: a positive total with no cluster at all is a schema
	// drift signal, not a "no prior art" result.
	if totalResults > 0 && len(payload.Results.Cluster) == 0 {
		parseWarnings = append(parseWarnings, fmt.Sprintf("total_num_results=%d but cluster array is empty (schema drift?)", totalResults))
	}
	if totalResults == 0 && totalPages == 0 && len(payload.Results.Cluster) == 0 {
		parseWarnings = append(parseWarnings, "empty payload: zero total and no cluster (legitimate zero-hit or upstream change; verify with a second query)")
	}
	results = make([]Result, 0, limit)
	// The same publication can appear in several clusters (exact match plus
	// family/similar groupings); dedupe keeps the first occurrence.
	seen := make(map[string]struct{})
	missingPub, seenPatents := 0, 0
	for _, cluster := range payload.Results.Cluster {
		for _, item := range cluster.Result {
			if item.Patent == nil {
				continue
			}
			seenPatents++
			p := item.Patent
			if p.PublicationNumber == "" {
				missingPub++
				continue
			}
			if _, duplicate := seen[p.PublicationNumber]; duplicate {
				continue
			}
			seen[p.PublicationNumber] = struct{}{}
			res := Result{
				PublicationNumber: p.PublicationNumber,
				Title:             firstRawString(p.Title),
				Abstract:          cleanText(p.Snippet),
				Applicant:         cleanText(firstRawString(p.Assignee)),
				FilingDate:        normalizeDate(p.FilingDate),
				PublicationDate:   normalizeDate(p.PublicationDate),
				PriorityDate:      normalizeDate(p.PriorityDate),
				PDFURL:            absGoogleURL(p.PDF),
				PatentURL:         "https://patents.google.com/patent/" + p.PublicationNumber + "/en",
			}
			for _, inv := range rawStringList(p.Inventor) {
				// A single inventor string may pack several names with "; ".
				for _, piece := range strings.Split(inv, ";") {
					if cleaned := cleanText(piece); cleaned != "" {
						res.Inventors = append(res.Inventors, cleaned)
					}
				}
			}
			results = append(results, res)
			if len(results) >= limit {
				break
			}
		}
	}
	if seenPatents > 0 && missingPub == seenPatents {
		parseWarnings = append(parseWarnings, fmt.Sprintf("all %d patent entries lack publication_number (schema drift?)", seenPatents))
	} else if missingPub > 0 {
		parseWarnings = append(parseWarnings, fmt.Sprintf("%d/%d patent entries lack publication_number and were skipped", missingPub, seenPatents))
	}
	return results, totalResults, totalPages, parseOK, parseWarnings, nil
}

// sniffBlocked reports whether an HTTP-200 body is actually HTML (challenge,
// consent or error page) rather than the expected JSON.
func sniffBlocked(body []byte) (bool, string) {
	trimmed := strings.TrimLeft(string(body), "\ufeff \t\r\n")
	if trimmed == "" {
		return true, "empty response body"
	}
	if strings.HasPrefix(trimmed, "<") {
		return true, "upstream returned an HTML page instead of JSON (challenge/consent/error page)"
	}
	return false, ""
}

// firstRawString handles fields that may arrive as a string, a list or absent.
func firstRawString(raw json.RawMessage) string {
	list := rawStringList(raw)
	if len(list) == 0 {
		return ""
	}
	return list[0]
}

func rawStringList(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		return []string{single}
	}
	var many []string
	if err := json.Unmarshal(raw, &many); err == nil {
		return many
	}
	return nil
}

// normalizeDate accepts 2021-08-17 and 20210817 and always yields YYYY-MM-DD.
func normalizeDate(s string) string {
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
	switch len(digits) {
	case 8:
		return digits[0:4] + "-" + digits[4:6] + "-" + digits[6:8]
	case 10:
		return s
	default:
		return cleanText(s)
	}
}

func absGoogleURL(u string) string {
	if u == "" {
		return ""
	}
	if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
		return u
	}
	return "https://patents.google.com" + u
}

func cleanText(s string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
}
