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
	got, total, pages, parseOK, err := parseXHRLimited([]byte(sampleXHR), 10)
	if err != nil { t.Fatal(err) }
	if !parseOK { t.Fatal("parseOK should be true") }
	if total != 37 || pages != 4 { t.Fatalf("unexpected totals: %d %d", total, pages) }
	if len(got) != 1 { t.Fatalf("want 1 result, got %d", len(got)) }
	r := got[0]
	if r.PublicationNumber != "CN123456A" { t.Fatalf("unexpected publication number: %s", r.PublicationNumber) }
	if r.Title != "一种测试技术" { t.Fatalf("unexpected title: %s", r.Title) }
	if r.Abstract != "技术摘要 示例" { t.Fatalf("unexpected abstract: %q", r.Abstract) }
	if r.Applicant != "测试公司" { t.Fatalf("unexpected applicant: %s", r.Applicant) }
	if r.FilingDate != "2020-01-01" || r.PublicationDate != "2021-08-17" || r.PriorityDate != "2020-01-02" {
		t.Fatalf("unexpected dates: %s %s %s", r.FilingDate, r.PublicationDate, r.PriorityDate)
	}
	if r.PDFURL != "https://patents.google.com/pdf/CN123456A.pdf" { t.Fatalf("unexpected pdf url: %s", r.PDFURL) }
	if r.PatentURL != "https://patents.google.com/patent/CN123456A/en" { t.Fatalf("unexpected url: %s", r.PatentURL) }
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
	got, total, pages, parseOK, err := parseXHRLimited([]byte(variantXHR), 10)
	if err != nil { t.Fatal(err) }
	if !parseOK { t.Fatal("parseOK should be true") }
	if total != 2 || pages != 1 { t.Fatalf("unexpected totals: %d %d", total, pages) }
	if len(got) != 2 { t.Fatalf("want 2 deduped results, got %d: %+v", len(got), got) }
	first := got[0]
	if first.PublicationNumber != "CN777777A" { t.Fatalf("unexpected first: %s", first.PublicationNumber) }
	if first.Title != "变体字段样本" { t.Fatalf("duplicate should keep first occurrence title: %s", first.Title) }
	if len(first.Inventors) != 2 || first.Inventors[0] != "王五" || first.Inventors[1] != "赵六" {
		t.Fatalf("inventor string should split on ';': %v", first.Inventors)
	}
	if got[1].PublicationNumber != "CN888888B" { t.Fatalf("unexpected second: %+v", got[1]) }
}

func TestParseXHRLimitedWithoutResultsIsNotOK(t *testing.T) {
	_, _, _, parseOK, err := parseXHRLimited([]byte(`{"foo":1}`), 10)
	if err == nil { t.Fatal("want error for missing results object") }
	if parseOK { t.Fatal("parseOK should be false") }
}

func TestSniffBlockedDetectsHTML(t *testing.T) {
	blocked, reason := sniffBlocked([]byte("<html><body>consent</body></html>"))
	if !blocked || reason == "" { t.Fatal("HTML body must be reported as blocked") }
	if blocked, _ := sniffBlocked([]byte("{}")); blocked { t.Fatal("JSON body must not be blocked") }
}

func TestSearchURLBuildsExprAndParams(t *testing.T) {
	c := NewClient(0)
	url, expr, err := c.SearchURL(SearchOptions{
		Title: "备份", Abstract: "预演", Applicant: "鼎甲", DateFrom: "2020-01-01",
		DateTo: "2024-12-31", DateField: "publication", Page: 2, SortBy: "newest",
	})
	if err != nil { t.Fatal(err) }
	for _, want := range []string{"%28ti%29%E5%A4%87%E4%BB%BD", "%28ab%29%E9%A2%84%E6%BC%94", "%28pa%29%E9%BC%8E%E7%94%B2", "country%3ACN", "after%3Apublication%3A20200101", "before%3Apublication%3A20241231", "sort=new", "page=2"} {
		if !strings.Contains(url, want) { t.Fatalf("url missing %s: %s", want, url) }
	}
	if expr != "(ti)备份 AND (ab)预演 AND (pa)鼎甲 AND country:CN AND after:publication:20200101 AND before:publication:20241231" {
		t.Fatalf("unexpected expr: %s", expr)
	}
}

func TestSearchURLRequiresAtLeastOneTerm(t *testing.T) {
	c := NewClient(0)
	if _, _, err := c.SearchURL(SearchOptions{}); err == nil { t.Fatal("want error for empty options") }
}



func TestParseDetailPageExtractsFields(t *testing.T) {
	got, err := ParseDetailPage([]byte(sampleDetailHTML), "CN123456A", 10)
	if err != nil { t.Fatal(err) }
	if !got.ParseOK { t.Fatal("parseOK should be true") }
	if got.Title != "一种测试技术" { t.Fatalf("title: %q", got.Title) }
	if got.Abstract != "测试摘要内容" { t.Fatalf("abstract: %q", got.Abstract) }
	if got.Applicant != "测试公司" { t.Fatalf("applicant: %q", got.Applicant) }
	if len(got.Claims) != 2 || got.ClaimsTotal != 2 { t.Fatalf("claims: %d/%d %v", len(got.Claims), got.ClaimsTotal, got.Claims) }
	if !strings.Contains(got.Claims[0], "步骤A") { t.Fatalf("claim1: %q", got.Claims[0]) }
	if got.LegalStatus != "Granted" { t.Fatalf("legalStatus: %q", got.LegalStatus) }
	if got.FilingDate != "2020-01-01" { t.Fatalf("filingDate: %q", got.FilingDate) }
	if got.PublicationDate != "2021-08-17" { t.Fatalf("publicationDate: %q", got.PublicationDate) }
	if got.PriorityDate != "2020-01-02" { t.Fatalf("priorityDate: %q", got.PriorityDate) }
	if len(got.Inventors) != 2 { t.Fatalf("inventors: %v", got.Inventors) }
	if len(got.Classifications) != 1 || got.Classifications[0] != "H04L 63/08" { t.Fatalf("classifications: %v", got.Classifications) }
	if len(got.BackwardCitations) != 1 || got.BackwardCitations[0].PublicationNumber != "CN999999A" { t.Fatalf("citations: %+v", got.BackwardCitations) }
	if got.BackwardCitations[0].URL != "https://patents.google.com/patent/CN999999A/en" { t.Fatalf("citation url: %s", got.BackwardCitations[0].URL) }
	if len(got.SimilarDocuments) != 1 || got.SimilarDocuments[0].PublicationNumber != "US888888B2" { t.Fatalf("similar: %+v", got.SimilarDocuments) }
	if len(got.Family) != 1 || got.Family[0].CountryCode != "CN" { t.Fatalf("family: %+v", got.Family) }
	if !strings.HasSuffix(got.PDFURL, "CN123456A.pdf") { t.Fatalf("pdf: %s", got.PDFURL) }
}

func TestParseDetailPageClaimsLimit(t *testing.T) {
	got, err := ParseDetailPage([]byte(sampleDetailHTML), "CN123456A", 1)
	if err != nil { t.Fatal(err) }
	if len(got.Claims) != 1 { t.Fatalf("claims limit: %d", len(got.Claims)) }
	if got.ClaimsTotal != 2 { t.Fatalf("claims total should still be 2: %d", got.ClaimsTotal) }
}

func TestParseDetailPageRejectsForeignMarkup(t *testing.T) {
	if _, err := ParseDetailPage([]byte("<html><body>captcha</body></html>"), "CN123456A", 10); err == nil {
		t.Fatal("want error for non-patent HTML")
	}
}

func TestValidatePublicationNumber(t *testing.T) {
	for _, ok := range []string{"CN123456A", "us2024000123a1", "CN112233445B"} {
		if err := ValidatePublicationNumber(ok); err != nil { t.Fatalf("%s should pass: %v", ok, err) }
	}
	for _, bad := range []string{"", "hello", "CN12 34A", "一种技术"} {
		if err := ValidatePublicationNumber(bad); err == nil { t.Fatalf("%q should fail", bad) }
	}
}

func TestNormalizeDate(t *testing.T) {
	if got := normalizeDate("20210817"); got != "2021-08-17" { t.Fatalf("got %s", got) }
	if got := normalizeDate("2021-08-17"); got != "2021-08-17" { t.Fatalf("got %s", got) }
	if got := normalizeDate(""); got != "" { t.Fatalf("got %s", got) }
}
