package patent

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/PuerkitoBio/goquery"
)

var pubNumberRE = regexp.MustCompile(`^[A-Z]{2}[0-9]{4,}[0-9A-Z]*\.?[0-9]*$`)

// ValidatePublicationNumber accepts forms like CN123456A, CN123456789B, US2024000123A1.
func ValidatePublicationNumber(pub string) error {
	p := strings.TrimSpace(strings.ToUpper(pub))
	if p == "" {
		return fmt.Errorf("publication_number must not be empty")
	}
	if !pubNumberRE.MatchString(p) {
		return fmt.Errorf("publication_number %q does not look like a patent publication number", pub)
	}
	return nil
}

// ParseDetailPage best-effort extracts structured fields from a Google Patents
// detail page (/patent/<pub>/en). Missing fields stay empty; nothing is synthesized.
func ParseDetailPage(body []byte, pub string, claimsLimit int) (DetailResponse, error) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(string(body)))
	if err != nil {
		return DetailResponse{}, fmt.Errorf("parse detail HTML: %w", err)
	}

	resp := DetailResponse{
		PublicationNumber: strings.ToUpper(strings.TrimSpace(pub)),
		DetailURL:         "https://patents.google.com/patent/" + pub + "/en",
		Notice:            detailNotice,
	}
	if doc.Find("section[itemprop='abstract'], meta[name='DC.description']").Length() == 0 &&
		doc.Find("meta[name='DC.title']").Length() == 0 {
		return resp, fmt.Errorf("detail page has no recognizable patent markup (upstream layout change)")
	}
	resp.ParseOK = true

	resp.Title = cleanText(firstMetaOrSection(doc, "meta[name='DC.title']", "section[itemprop='title'], .title, h1#title"))
	resp.Abstract = cleanText(firstMetaOrSection(doc, "meta[name='DC.description']", "section[itemprop='abstract'] div.abstract, section[itemprop='abstract'], .abstract"))

	// Claims: each claim div keeps its numbering attribute; order preserved.
	doc.Find("section[itemprop='claims'] .claim, .claims .claim").EachWithBreak(func(i int, s *goquery.Selection) bool {
		text := cleanText(claimText(s))
		if text != "" {
			resp.Claims = append(resp.Claims, text)
		}
		return claimsLimit <= 0 || len(resp.Claims) < claimsLimit
	})
	resp.ClaimsTotal = doc.Find("section[itemprop='claims'] .claim, .claims .claim").Length()
	hasClaimsMarkup := doc.Find("section[itemprop='claims'], .claims, [itemprop='claims']").Length() > 0
	resp.ClaimsParseOK = true
	if hasClaimsMarkup && resp.ClaimsTotal == 0 {
		resp.ClaimsParseOK = false
		w := "claims section present but no claim elements extracted (selector drift?)"
		resp.ClaimsParseWarnings = append(resp.ClaimsParseWarnings, w)
		resp.ParseWarnings = append(resp.ParseWarnings, w)
	}
	if !hasClaimsMarkup {
		// Utility models / some CN pages legitimately lack claims; report, do not fail.
		resp.ClaimsParseWarnings = append(resp.ClaimsParseWarnings, "no claims markup on page (utility model or layout variant); claims may be unavailable")
	}
	// The page often states its own claim count; mismatch means partial extraction.
	if declared := cleanText(doc.Find("[itemprop='claims'] .claim-count, .claims .num-claims, #claims-count").First().Text()); declared != "" {
		var n int
		if _, err := fmt.Sscanf(declared, "%d", &n); err == nil && n > 0 && n != resp.ClaimsTotal {
			w := fmt.Sprintf("page declares %d claims but %d extracted", n, resp.ClaimsTotal)
			resp.ClaimsParseOK = false
			resp.ClaimsParseWarnings = append(resp.ClaimsParseWarnings, w)
			resp.ParseWarnings = append(resp.ParseWarnings, w)
		}
	}

	// Legal events: flexible over both timeline and table layouts.
	doc.Find("[itemprop='events'], [itemprop='legalEvents']").Each(func(_ int, s *goquery.Selection) {
		titleSel := s.Find("[itemprop='title']").First()
		if titleSel.Length() == 0 {
			// Some layouts close the event container before the title element,
			// leaving it as a sibling instead of a child.
			titleSel = s.NextFiltered("[itemprop='title']")
		}
		ev := LegalEvent{
			Date:  normalizeDate(cleanText(s.Find("time[itemprop='date'], [itemprop='date']").First().Text())),
			Title: cleanText(titleSel.Text()),
		}
		if ev.Date != "" || ev.Title != "" {
			resp.LegalEvents = append(resp.LegalEvents, ev)
		}
	})
	if len(resp.LegalEvents) > 0 {
		// Last-in-DOM-order event; not guaranteed chronological and not CNIPA
		// data. Keep as a low-confidence hint only.
		resp.LegalStatus = resp.LegalEvents[len(resp.LegalEvents)-1].Title
		resp.LegalStatusConfidence = "low"
	}

	resp.Applicant = cleanText(firstMetaOrSection(doc, "meta[name='DC.contributor']", "[itemprop='assigneeOriginal'], [itemprop='assigneeCurrent'], .assignee"))
	doc.Find("[itemprop='inventor']").Each(func(_ int, s *goquery.Selection) {
		if name := cleanText(s.Find("[itemprop='name']").First().Text()); name != "" {
			resp.Inventors = appendUnique(resp.Inventors, name)
		}
	})
	// Dates from the header timeline.
	resp.PriorityDate = findTimelineDate(doc, "priority")
	resp.FilingDate = findTimelineDate(doc, "filing")
	resp.PublicationDate = findTimelineDate(doc, "publication")

	doc.Find("[itemprop='Code']").Each(func(_ int, s *goquery.Selection) {
		if code := cleanText(s.Text()); code != "" {
			resp.Classifications = appendUnique(resp.Classifications, code)
		}
	})

	resp.BackwardCitations = parseCitations(doc, "backwardReferences")
	resp.SimilarDocuments = parseCitations(doc, "similarDocuments")

	doc.Find("li[itemprop='applications']").Each(func(_ int, s *goquery.Selection) {
		app := FamilyApplication{
			CountryCode:       cleanText(s.Find("[itemprop='countryCode']").First().Text()),
			ApplicationNumber: cleanText(s.Find("[itemprop='applicationNumber']").First().Text()),
		}
		if app.CountryCode != "" || app.ApplicationNumber != "" {
			resp.Family = append(resp.Family, app)
		}
	})

	if pdf, exists := doc.Find("a[href$='.pdf']").First().Attr("href"); exists {
		resp.PDFURL = absGoogleURL(pdf)
	}
	if resp.PDFURL == "" {
		resp.PDFURL = "https://patents.google.com/patent/" + pub + ".pdf"
	}
	return resp, nil
}

func parseCitations(doc *goquery.Document, selector string) []Citation {
	var out []Citation
	rows := doc.Find("tr[itemprop='" + selector + "']")
	if rows.Length() == 0 {
		// Markup stripped of its surrounding <table> (sanitized snippets,
		// test fixtures) keeps the row content without the <tr>.
		rows = doc.Find("[itemprop='" + selector + "']")
	}
	rows.Each(func(_ int, s *goquery.Selection) {
		pub := cleanText(s.Find("[itemprop='publicationNumber']").First().Text())
		if pub == "" {
			return
		}
		c := Citation{
			PublicationNumber: pub,
			Title:             cleanText(s.Find("[itemprop='title']").First().Text()),
			Applicant:         cleanText(s.Find("[itemprop='assigneeOriginal']").First().Text()),
			PublicationDate:   normalizeDate(cleanText(s.Find("time[itemprop='publicationDate'], [itemprop='publicationDate']").First().Text())),
		}
		if href, exists := s.Find("a").First().Attr("href"); exists {
			if u, err := url.Parse("https://patents.google.com" + href); err == nil {
				c.URL = u.String()
			}
		}
		out = append(out, c)
	})
	return out
}

func firstMetaOrSection(doc *goquery.Document, metaSel, bodySel string) string {
	if content, exists := doc.Find(metaSel).First().Attr("content"); exists && strings.TrimSpace(content) != "" {
		return content
	}
	return doc.Find(bodySel).First().Text()
}

// claimText keeps separators between nested claim-text spans.
func claimText(s *goquery.Selection) string {
	var sb strings.Builder
	s.Find(".claim-text").Each(func(_ int, t *goquery.Selection) {
		if sb.Len() > 0 {
			return
		}
		t.Children().Each(func(_ int, ch *goquery.Selection) {
			if txt := cleanText(ch.Text()); txt != "" {
				sb.WriteString(txt + " ")
			}
		})
		if sb.Len() == 0 {
			sb.WriteString(cleanText(t.Text()))
		}
	})
	if sb.Len() == 0 {
		return cleanText(s.Text())
	}
	return sb.String()
}

// findTimelineDate reads the header event timeline rows ("Priority date", "Filing date", "Publication").
func findTimelineDate(doc *goquery.Document, label string) string {
	var got string
	doc.Find("dd[itemprop='events'], li[itemprop='events'], tr[itemprop='events']").Each(func(_ int, s *goquery.Selection) {
		// The row label often sits in a sibling element next to the dated one.
		rowLabel := s.Text()
		for next := s.Next(); next.Length() > 0; next = next.Next() {
			if next.AttrOr("itemprop", "") != "title" {
				break
			}
			rowLabel += " " + next.Text()
		}
		lower := strings.ToLower(rowLabel)
		match := false
		switch label {
		case "priority":
			match = strings.Contains(lower, "priority")
		case "filing":
			match = strings.Contains(lower, "filed by") || strings.Contains(lower, "filing") || strings.Contains(lower, "application filed")
		case "publication":
			match = strings.Contains(lower, "publication") && !strings.Contains(lower, "priority")
		}
		if !match {
			return
		}
		date := cleanText(s.Find("time").First().Text())
		if date != "" {
			got = normalizeDate(date)
		}
	})
	return got
}

func appendUnique(list []string, v string) []string {
	for _, item := range list {
		if item == v {
			return list
		}
	}
	return append(list, v)
}
