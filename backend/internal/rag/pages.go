package rag

import "strings"

// PageText is the full text of one document page, as shown by the source
// preview. OCR is true when the page was transcribed from a scan.
type PageText struct {
	Page int    `json:"page"`
	Text string `json:"text"`
	OCR  bool   `json:"ocr,omitempty"`
}

// BuildPages folds sections into one entry per page, ordered by page.
// Sections without a page (non-paged formats) are ignored. Headings are kept
// as ATX lines so the page reads as it was chunked.
func BuildPages(sections []Section) []PageText {
	var out []PageText
	idx := map[int]int{}
	for _, sec := range sections {
		if sec.Page <= 0 {
			continue
		}
		body := sectionMarkdown(sec)
		if body == "" {
			continue
		}
		i, ok := idx[sec.Page]
		if !ok {
			idx[sec.Page] = len(out)
			out = append(out, PageText{Page: sec.Page, Text: body, OCR: sec.OCR})
			continue
		}
		out[i].Text += "\n\n" + body
		out[i].OCR = out[i].OCR || sec.OCR
	}
	return out
}

func sectionMarkdown(sec Section) string {
	text := strings.TrimSpace(sec.Text)
	if sec.Heading != "" {
		text = strings.TrimSpace("## " + sec.Heading + "\n\n" + text)
	}
	return text
}

func sectionsMarkdown(sections []Section) string {
	parts := make([]string, 0, len(sections))
	for _, sec := range sections {
		if m := sectionMarkdown(sec); m != "" {
			parts = append(parts, m)
		}
	}
	return strings.Join(parts, "\n\n")
}

// FindPage returns the page numbered n (1-based).
func FindPage(pages []PageText, n int) (PageText, bool) {
	for _, p := range pages {
		if p.Page == n {
			return p, true
		}
	}
	return PageText{}, false
}
