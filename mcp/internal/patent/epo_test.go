package patent

import (
	"strings"
	"testing"
)

const sampleEPOSearch = `{
  "ops:world-patent-data": {
    "ops:biblio-search": {
      "@total-result-count": "2",
      "ops:search-result": {
        "exchange-documents": {
          "exchange-document": [
            {
              "@country": "CN", "@doc-number": "112345678", "@kind": "A",
              "bibliographic-data": {
                "invention-title": [
                  {"@lang": "zh", "$": "一种存储系统增量备份方法"},
                  {"@lang": "en", "$": "Incremental backup method for storage system"}
                ],
                "parties": {
                  "applicants": {"applicant": [{"@sequence": "1", "applicant-name": {"name": {"$": "鼎甲科技"}}}]},
                  "inventors": {"inventor": [{"@sequence": "1", "inventor-name": {"name": {"$": "张三"}}}]}
                },
                "publication-reference": {"document-id": [{"@document-id-type": "docdb", "date": {"$": "2020-05-01"}}]},
                "application-reference": {"document-id": [{"@document-id-type": "docdb", "date": {"$": "2019-12-01"}}]},
                "priority-claims": {"priority-claim": [{"document-id": [{"@document-id-type": "docdb", "date": {"$": "2018-12-01"}}]}]},
                "classifications-ipcr": {"classification-ipcr": [{"classification-symbol": {"$": "G06F11/14"}}]}
              },
              "abstract": {"@lang": "en", "p": {"$": "An incremental backup method for a storage system."}}
            },
            {
              "@country": "CN", "@doc-number": "112345679", "@kind": "A",
              "bibliographic-data": {
                "invention-title": {"@lang": "en", "$": "Deduplication storage"},
                "publication-reference": {"document-id": [{"@document-id-type": "docdb", "date": {"$": "2020-06-01"}}]}
              }
            }
          ]
        }
      }
    }
  }
}`

func TestEPOParseSearch(t *testing.T) {
	docs, total, warnings, err := parseEPOSearch([]byte(sampleEPOSearch))
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || len(docs) != 2 || len(warnings) != 0 {
		t.Fatalf("total=%d docs=%d warnings=%v", total, len(docs), warnings)
	}
	res := epoResult(docs[0])
	if res.PublicationNumber != "CN112345678A" {
		t.Fatalf("pub=%q", res.PublicationNumber)
	}
	if res.Title != "Incremental backup method for storage system" {
		t.Fatalf("title=%q (English preferred)", res.Title)
	}
	if res.Applicant != "鼎甲科技" || len(res.Inventors) != 1 || res.Inventors[0] != "张三" {
		t.Fatalf("applicant=%q inventors=%v", res.Applicant, res.Inventors)
	}
	if res.PublicationDate != "2020-05-01" || res.FilingDate != "2019-12-01" || res.PriorityDate != "2018-12-01" {
		t.Fatalf("dates pub=%q filing=%q priority=%q", res.PublicationDate, res.FilingDate, res.PriorityDate)
	}
	if res.PatentURL != "https://patents.google.com/patent/CN112345678A/en" {
		t.Fatalf("url=%q", res.PatentURL)
	}
	// second doc: title is a single object, not a list
	res2 := epoResult(docs[1])
	if res2.Title != "Deduplication storage" {
		t.Fatalf("title2=%q", res2.Title)
	}
}

func TestEPODetailResponse(t *testing.T) {
	docs, _, _, err := parseEPOSearch([]byte(sampleEPOSearch))
	if err != nil {
		t.Fatal(err)
	}
	resp := epoDetailResponse(docs[0], "CN112345678A", "https://example.invalid/detail")
	if !resp.ParseOK || resp.Provider != "epo_ops" {
		t.Fatalf("parse_ok=%v provider=%q", resp.ParseOK, resp.Provider)
	}
	if resp.Abstract != "An incremental backup method for a storage system." {
		t.Fatalf("abstract=%q", resp.Abstract)
	}
	if len(resp.Classifications) != 1 || resp.Classifications[0] != "G06F11/14" {
		t.Fatalf("classifications=%v", resp.Classifications)
	}
	if resp.FilingDate != "2019-12-01" || resp.PublicationDate != "2020-05-01" {
		t.Fatalf("dates %q %q", resp.FilingDate, resp.PublicationDate)
	}
}

func TestEPOCQLPhraseAndTerms(t *testing.T) {
	expr, err := epoCQL(SearchOptions{Query: "存储系统增量备份与数据去重", TermMode: "phrase"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(expr, `ti="存储系统增量备份与数据去重"`) || !strings.Contains(expr, "pn=CN") {
		t.Fatalf("phrase expr: %s", expr)
	}
	expr2, err := epoCQL(SearchOptions{Query: "增量备份 数据去重", TermMode: "terms"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(expr2, `ti="增量备份"`) || !strings.Contains(expr2, `ab="数据去重"`) || !strings.Contains(expr2, " AND ") {
		t.Fatalf("terms expr: %s", expr2)
	}
	expr3, err := epoCQL(SearchOptions{Title: "备份", Applicant: "鼎甲", DateFrom: "2020-01-01", DateTo: "2024-12-31", DateField: "publication"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(expr3, `ti="备份"`) || !strings.Contains(expr3, `pa="鼎甲"`) ||
		!strings.Contains(expr3, `pd within "20200101 20241231"`) || !strings.Contains(expr3, "pn=CN") {
		t.Fatalf("field expr: %s", expr3)
	}
	if _, err := epoCQL(SearchOptions{Query: "(ti)backup", RawExpression: true}); err != nil {
		t.Fatalf("raw expr should work: %v", err)
	}
	if _, err := epoCQL(SearchOptions{Query: "(ti)backup", RawExpression: true, Title: "x"}); err == nil {
		t.Fatal("raw mode must reject field params")
	}
	if _, err := epoCQL(SearchOptions{}); err == nil {
		t.Fatal("empty options must error")
	}
}

func TestEPOHTTPErrorClassification(t *testing.T) {
	cases := []struct {
		status int
		code   string
		retry  bool
	}{
		{401, CodeEPOAuthFailed, false},
		{403, CodeEPOForbidden, false},
		{429, CodeEPORateLimited, true},
		{400, CodeEPOBadRequest, false},
		{404, CodeEPONotFound, false},
		{503, CodeEPOUnavailable, true},
	}
	for _, tc := range cases {
		fe := epoHTTPError(tc.status, "search", []byte(`{"fault":{"code":"X","message":"m"}}`))
		if fe.code != tc.code || fe.retryable != tc.retry {
			t.Fatalf("status %d: code=%s retry=%v, want %s/%v", tc.status, fe.code, fe.retryable, tc.code, tc.retry)
		}
	}
}

func TestEPOUnconfigured(t *testing.T) {
	c := NewEPOClient(EPOConfig{}, 0)
	if c.Configured() {
		t.Fatal("empty config must not be configured")
	}
	st := c.Diagnose(nil)
	if st.Diagnosis != "provider_not_configured" || st.Available {
		t.Fatalf("status=%+v", st)
	}
}
