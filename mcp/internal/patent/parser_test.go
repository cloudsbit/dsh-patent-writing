package patent

import (
	"strings"
	"testing"
)

const sampleXHR = `{
  "results": {
    "total_num_results": 37,
    "total_num_pages": 4,
    "cluster": [
      {
        "result": [
          {
            "patent": {
              "publication_number": "CN123456A",
              "title": "一种测试技术",
              "snippet": "技术摘要  示例",
              "assignee": "测试公司",
              "inventor": ["张三", "李四"],
              "filing_date": "20200101",
              "publication_date": "2021-08-17",
              "priority_date": "20200102",
              "pdf": "/pdf/CN123456A.pdf"
            }
          }
        ]
      }
    ]
  }
}`

var sampleDetailHTML = `<!doctype html><html><head><meta name="DC.title" content="一种测试技术"/><meta name="DC.description" content="测试摘要内容"/></head><body>
<div id="events">
  <dd itemprop="events"><time datetime="2020-01-02">2020-01-02</time><dd itemprop="title">Priority to CN</dd></dd>
  <dd itemprop="events"><time datetime="2020-01-01">2020-01-01</time><dd itemprop="title">Application filed by 测试公司</dd></dd>
  <dd itemprop="events"><time datetime="2021-08-17">2021-08-17</time><dd itemprop="title">Publication of CN123456A</dd></dd>
  <dd itemprop="events"><time datetime="2023-05-01">2023-05-01</time><dd itemprop="title">Granted</dd></dd>
</div>
<span itemprop="assigneeOriginal">测试公司</span>
<span itemprop="inventor"><span itemprop="name">张三</span></span>
<span itemprop="inventor"><span itemprop="name">李四</span></span>
<span itemprop="Code">H04L 63/08</span>
<section itemprop="claims"><div class="claims">
  <div class="claim" num="1"><div class="claim-text">1. 一种测试方法，其特征在于包括步骤A。</div></div>
  <div class="claim" num="2"><div class="claim-text">2. 根据权利要求1所述的方法，还包括步骤B。</div></div>
</div></section>
<table><tr itemprop="backwardReferences"><td><span itemprop="publicationNumber">CN999999A</span></td><td><span itemprop="title">现有测试装置</span></td><td><span itemprop="assigneeOriginal">对手公司</span></td><td><time itemprop="publicationDate">2019-06-01</time></td><td><a href="/patent/CN999999A/en">link</a></td></tr>
<tr itemprop="similarDocuments"><td><span itemprop="publicationNumber">US888888B2</span></td><td><span itemprop="title">Testing apparatus</span></td><td></td><td></td></tr></table>
<li itemprop="applications"><span itemprop="countryCode">CN</span><span itemprop="applicationNumber">2020123456789.X</span></li>
<a href="https://patentimages.storage.googleapis.com/x/CN123456A.pdf">pdf</a>
</body></html>`

func TestParseXHRLimitedExtractsPatent(t *testing.T) {
	got, total, pages, parseOK, _, err := parseXHRLimited([]byte(sampleXHR), 10)
	if err != nil {
		t.Fatal(err)
	}
	if !parseOK {
		t.Fatal("parseOK should be true")
	}
	if total != 37 || pages != 4 {
		t.Fatalf("unexpected totals: %d %d", total, pages)
	}
	if len(got) != 1 {
		t.Fatalf("want 1 result, got %d", len(got))
	}
	r := got[0]
	if r.PublicationNumber != "CN123456A" {
		t.Fatalf("unexpected publication number: %s", r.PublicationNumber)
	}
	if r.Title != "一种测试技术" {
		t.Fatalf("unexpected title: %s", r.Title)
	}
	if r.Snippet != "技术摘要 示例" {
		t.Fatalf("unexpected snippet: %q", r.Snippet)
	}
	if r.Applicant != "测试公司" {
		t.Fatalf("unexpected applicant: %s", r.Applicant)
	}
	if r.FilingDate != "2020-01-01" || r.PublicationDate != "2021-08-17" || r.PriorityDate != "2020-01-02" {
		t.Fatalf("unexpected dates: %s %s %s", r.FilingDate, r.PublicationDate, r.PriorityDate)
	}
	if r.PDFURL != "https://patents.google.com/pdf/CN123456A.pdf" {
		t.Fatalf("unexpected pdf url: %s", r.PDFURL)
	}
	if r.PatentURL != "https://patents.google.com/patent/CN123456A/en" {
		t.Fatalf("unexpected url: %s", r.PatentURL)
	}
}

// Variant payload: inventor packed as a "A;B" string, assignee as an array,
// and the same publication repeated across two clusters — must dedupe.
const variantXHR = `{
  "results": {
    "total_num_results": 2,
    "total_num_pages": 1,
    "cluster": [
      {
        "result": [
          {
            "patent": {
              "publication_number": "CN777777A",
              "title": "变体字段样本",
              "assignee": ["公司甲", "公司乙"],
              "inventor": "王五;赵六"
            }
          }
        ]
      },
      {
        "result": [
          {
            "patent": { "publication_number": "CN777777A", "title": "变体字段样本(重复)" }
          },
          {
            "patent": { "publication_number": "CN888888B" }
          }
        ]
      }
    ]
  }
}`

func TestParseXHRLimitedVariantFieldsAndDedupe(t *testing.T) {
	got, total, pages, parseOK, _, err := parseXHRLimited([]byte(variantXHR), 10)
	if err != nil {
		t.Fatal(err)
	}
	if !parseOK {
		t.Fatal("parseOK should be true")
	}
	if total != 2 || pages != 1 {
		t.Fatalf("unexpected totals: %d %d", total, pages)
	}
	if len(got) != 2 {
		t.Fatalf("want 2 deduped results, got %d: %+v", len(got), got)
	}
	first := got[0]
	if first.PublicationNumber != "CN777777A" {
		t.Fatalf("unexpected first: %s", first.PublicationNumber)
	}
	if first.Title != "变体字段样本" {
		t.Fatalf("duplicate should keep first occurrence title: %s", first.Title)
	}
	if len(first.Inventors) != 2 || first.Inventors[0] != "王五" || first.Inventors[1] != "赵六" {
		t.Fatalf("inventor string should split on ';': %v", first.Inventors)
	}
	if got[1].PublicationNumber != "CN888888B" {
		t.Fatalf("unexpected second: %+v", got[1])
	}
}

func TestParseXHRLimitedWithoutResultsIsNotOK(t *testing.T) {
	_, _, _, parseOK, _, err := parseXHRLimited([]byte(`{"foo":1}`), 10)
	if err == nil {
		t.Fatal("want error for missing results object")
	}
	if parseOK {
		t.Fatal("parseOK should be false")
	}
}

func TestParseXHRLimitedWarnsOnSchemaDrift(t *testing.T) {
	// Positive total but no cluster: must warn so a zero count is not read as "no prior art".
	_, total, _, parseOK, warnings, err := parseXHRLimited([]byte(`{"results":{"total_num_results":12,"total_num_pages":2,"cluster":[]}}`), 10)
	if err != nil || !parseOK {
		t.Fatalf("unexpected: %v %v", parseOK, err)
	}
	if total != 12 {
		t.Fatalf("total: %d", total)
	}
	if len(warnings) == 0 {
		t.Fatal("want schema-drift warning for empty cluster with positive total")
	}

	// Legitimate zero-hit: zero total, zero pages, no cluster -> informational warning only.
	_, _, _, _, warnings, err = parseXHRLimited([]byte(`{"results":{"total_num_results":0,"total_num_pages":0}}`), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 1 {
		t.Fatalf("want exactly one informational warning, got %v", warnings)
	}

	// Entries present but all lacking publication_number: warning.
	_, _, _, _, warnings, err = parseXHRLimited([]byte(`{"results":{"total_num_results":2,"cluster":[{"result":[{"patent":{"title":"x"}},{"patent":{"title":"y"}}]}]}}`), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) == 0 {
		t.Fatal("want warning for entries missing publication_number")
	}
}

func TestSniffBlockedDetectsHTML(t *testing.T) {
	blocked, reason := sniffBlocked([]byte("<html><body>consent</body></html>"))
	if !blocked || reason == "" {
		t.Fatal("HTML body must be reported as blocked")
	}
	if blocked, _ := sniffBlocked([]byte("{}")); blocked {
		t.Fatal("JSON body must not be blocked")
	}
}

func TestSearchURLBuildsExprAndParams(t *testing.T) {
	c := NewClient(0)
	url, expr, err := c.SearchURL(SearchOptions{
		Title: "备份", Abstract: "预演", Applicant: "鼎甲", DateFrom: "2020-01-01",
		DateTo: "2024-12-31", DateField: "publication", Page: 2, SortBy: "newest",
	})
	if err != nil {
		t.Fatal(err)
	}
	// The inner query is nested inside the outer "url" param, so every
	// character is percent-encoded twice (e.g. '(' → %2528).
	// The query lives in the inner q= param, so its characters are encoded
	// twice; country/date/sort/page are separate inner params (country:CN and
	// after: inside q are ignored by Google).
	for _, want := range []string{"url=q%3D", "%2528ti%2529%2522%25E5%25A4%2587%25E4%25BB%25BD%2522", "%2528ab%2529%2522%25E9%25A2%2584%25E6%25BC%2594%2522", "%2528pa%2529%2522%25E9%25BC%258E%25E7%2594%25B2%2522", "country%3DCN", "after%3Dpublication%253A20200101", "before%3Dpublication%253A20241231", "sort%3Dnew", "page%3D1"} {
		if !strings.Contains(url, want) {
			t.Fatalf("url missing %s: %s", want, url)
		}
	}
	if expr != "(ti)\"备份\" AND (ab)\"预演\" AND (pa)\"鼎甲\" AND country:CN AND after:publication:20200101 AND before:publication:20241231" {
		t.Fatalf("unexpected expr: %s", expr)
	}
}

func TestSearchURLRequiresAtLeastOneTerm(t *testing.T) {
	c := NewClient(0)
	if _, _, err := c.SearchURL(SearchOptions{}); err == nil {
		t.Fatal("want error for empty options")
	}
}

func TestSearchURLRawExpressionMode(t *testing.T) {
	c := NewClient(0)
	url, expr, err := c.SearchURL(SearchOptions{
		Query:         "(ti)备份 AND (ab)(Kubernetes OR K8s)",
		RawExpression: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	wantExpr := "(ti)备份 AND (ab)(Kubernetes OR K8s) AND country:CN"
	if expr != wantExpr {
		t.Fatalf("raw expr mangled: %s", expr)
	}
	if !strings.Contains(url, "url=q%3D%2528ti%2529") {
		t.Fatalf("raw expr url: %s", url)
	}
	// Terms mode: whitespace-split quoted terms joined by AND (recall-oriented).
	_, expr3, err := c.SearchURL(SearchOptions{Query: "增量备份 数据去重", TermMode: "terms"})
	if err != nil {
		t.Fatal(err)
	}
	if expr3 != "\"增量备份\" AND \"数据去重\" AND country:CN" {
		t.Fatalf("terms mode wrong: %s", expr3)
	}
	// term_mode validation.
	if _, _, err := c.SearchURL(SearchOptions{Query: "x", TermMode: "bogus"}); err == nil {
		t.Fatal("bogus term_mode must error")
	}
	// Raw mode: dates must still apply.
	_, expr4, err := c.SearchURL(SearchOptions{
		Query: "(ti)backup", RawExpression: true,
		DateFrom: "2020-01-01", DateTo: "2024-12-31", DateField: "publication",
	})
	if err != nil {
		t.Fatal(err)
	}
	if expr4 != "(ti)backup AND country:CN AND after:publication:20200101 AND before:publication:20241231" {
		t.Fatalf("raw mode dropped dates: %s", expr4)
	}
	// Raw mode: field params are rejected.
	if _, _, err := c.SearchURL(SearchOptions{Query: "(ti)x", RawExpression: true, Title: "y"}); err == nil {
		t.Fatal("raw mode must reject field params")
	}
	// Escaping test: hostile structured input must be quoted and internal quotes escaped.
	_, expr2, err := c.SearchURL(SearchOptions{Title: "a\"b OR (c)"})
	if err != nil {
		t.Fatal(err)
	}
	if expr2 != "(ti)"+string(rune(34))+"a"+string(rune(92))+string(rune(34))+"b OR (c)"+string(rune(34))+" AND country:CN" {
		t.Fatalf("escaping wrong: %s", expr2)
	}
	if _, _, err := c.SearchURL(SearchOptions{RawExpression: true}); err == nil {
		t.Fatal("raw_expression with empty query must error")
	}
}

func TestParseDetailPageExtractsFields(t *testing.T) {
	got, err := ParseDetailPage([]byte(sampleDetailHTML), "CN123456A", 10)
	if err != nil {
		t.Fatal(err)
	}
	if !got.ParseOK {
		t.Fatal("parseOK should be true")
	}
	if got.Title != "一种测试技术" {
		t.Fatalf("title: %q", got.Title)
	}
	if got.Abstract != "测试摘要内容" {
		t.Fatalf("abstract: %q", got.Abstract)
	}
	if got.Applicant != "测试公司" {
		t.Fatalf("applicant: %q", got.Applicant)
	}
	if len(got.Claims) != 2 || got.ClaimsTotal != 2 {
		t.Fatalf("claims: %d/%d %v", len(got.Claims), got.ClaimsTotal, got.Claims)
	}
	if !strings.Contains(got.Claims[0], "步骤A") {
		t.Fatalf("claim1: %q", got.Claims[0])
	}
	if !got.ClaimsParseOK {
		t.Fatalf("claims_parse_ok should be true: %v", got.ClaimsParseWarnings)
	}
	if got.LegalStatusConfidence != "low" {
		t.Fatalf("legal_status_confidence should be low, got %q", got.LegalStatusConfidence)
	}
	if got.LegalStatus != "Granted" {
		t.Fatalf("legalStatus: %q", got.LegalStatus)
	}
	if got.FilingDate != "2020-01-01" {
		t.Fatalf("filingDate: %q", got.FilingDate)
	}
	if got.PublicationDate != "2021-08-17" {
		t.Fatalf("publicationDate: %q", got.PublicationDate)
	}
	if got.PriorityDate != "2020-01-02" {
		t.Fatalf("priorityDate: %q", got.PriorityDate)
	}
	if len(got.Inventors) != 2 {
		t.Fatalf("inventors: %v", got.Inventors)
	}
	if len(got.Classifications) != 1 || got.Classifications[0] != "H04L 63/08" {
		t.Fatalf("classifications: %v", got.Classifications)
	}
	if len(got.BackwardCitations) != 1 || got.BackwardCitations[0].PublicationNumber != "CN999999A" {
		t.Fatalf("citations: %+v", got.BackwardCitations)
	}
	if got.BackwardCitations[0].URL != "https://patents.google.com/patent/CN999999A/en" {
		t.Fatalf("citation url: %s", got.BackwardCitations[0].URL)
	}
	if len(got.SimilarDocuments) != 1 || got.SimilarDocuments[0].PublicationNumber != "US888888B2" {
		t.Fatalf("similar: %+v", got.SimilarDocuments)
	}
	if len(got.Family) != 1 || got.Family[0].CountryCode != "CN" {
		t.Fatalf("family: %+v", got.Family)
	}
	if !strings.HasSuffix(got.PDFURL, "CN123456A.pdf") {
		t.Fatalf("pdf: %s", got.PDFURL)
	}
}

func TestParseDetailPageClaimsLimit(t *testing.T) {
	got, err := ParseDetailPage([]byte(sampleDetailHTML), "CN123456A", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Claims) != 1 {
		t.Fatalf("claims limit: %d", len(got.Claims))
	}
	if got.ClaimsTotal != 2 {
		t.Fatalf("claims total should still be 2: %d", got.ClaimsTotal)
	}
}

func TestParseDetailPageClaimsMarkupButNoClaims(t *testing.T) {
	html := `<html><head><meta name="DC.title" content="T"/></head><body><section itemprop="claims"><div class="nothing"></div></section></body></html>`
	got, err := ParseDetailPage([]byte(html), "CN123456A", 10)
	if err != nil {
		t.Fatal(err)
	}
	if got.ClaimsParseOK {
		t.Fatal("claims_parse_ok must be false when claims markup yields no claims")
	}
	if len(got.ParseWarnings) == 0 {
		t.Fatal("parse_warnings should carry the claims warning")
	}
}

func TestParseDetailPageRejectsForeignMarkup(t *testing.T) {
	if _, err := ParseDetailPage([]byte("<html><body>captcha</body></html>"), "CN123456A", 10); err == nil {
		t.Fatal("want error for non-patent HTML")
	}
}

func TestValidatePublicationNumber(t *testing.T) {
	for _, ok := range []string{"CN123456A", "us2024000123a1", "CN112233445B"} {
		if err := ValidatePublicationNumber(ok); err != nil {
			t.Fatalf("%s should pass: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "hello", "CN12 34A", "一种技术"} {
		if err := ValidatePublicationNumber(bad); err == nil {
			t.Fatalf("%q should fail", bad)
		}
	}
}

func TestNormalizeDate(t *testing.T) {
	if got := normalizeDate("20210817"); got != "2021-08-17" {
		t.Fatalf("got %s", got)
	}
	if got := normalizeDate("2021-08-17"); got != "2021-08-17" {
		t.Fatalf("got %s", got)
	}
	if got := normalizeDate(""); got != "" {
		t.Fatalf("got %s", got)
	}
}
