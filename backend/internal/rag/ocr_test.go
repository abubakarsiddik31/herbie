package rag

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/abubakarsiddik31/golem/model"
	"github.com/abubakarsiddik31/golem/pdfextract"
)

// scannedPDF is a one-page PDF with a full-page raster and no text layer: what
// a scanner produces.
func scannedPDF() []byte {
	content := "q 612 0 0 792 0 0 cm /Im1 Do Q\n"
	objects := []string{
		"<</Type/Catalog/Pages 2 0 R>>",
		"<</Type/Pages/Kids[3 0 R]/Count 1>>",
		"<</Type/Page/Parent 2 0 R/MediaBox[0 0 612 792]/Contents 4 0 R/Resources<</XObject<</Im1 5 0 R>>>>>>",
		fmt.Sprintf("<</Length %d>>\nstream\n%sendstream", len(content), content),
		fmt.Sprintf("<</Type/XObject/Subtype/Image/Width 1/Height 1/ColorSpace/DeviceRGB/BitsPerComponent 8/Length 3>>\nstream\n%s\nendstream", string([]byte{220, 230, 240})),
	}
	var sb strings.Builder
	sb.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objects))
	for i, obj := range objects {
		offsets[i] = sb.Len()
		fmt.Fprintf(&sb, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	xref := sb.Len()
	fmt.Fprintf(&sb, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, o := range offsets {
		fmt.Fprintf(&sb, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&sb, "trailer\n<</Size %d/Root 1 0 R>>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	return []byte(sb.String())
}

// fakeOCR is an offline OCR engine returning fixed Markdown.
type fakeOCR struct {
	md    string
	calls int
}

func (f *fakeOCR) RecognizePage(context.Context, []byte, string, pdfextract.Rect) ([]pdfextract.TextSpan, error) {
	return nil, errors.New("markdown only")
}

func (f *fakeOCR) RecognizeMarkdown(context.Context, []byte, string, pdfextract.Rect) (pdfextract.MarkdownResult, error) {
	f.calls++
	return pdfextract.MarkdownResult{Markdown: f.md, Usage: model.Usage{InputTokens: 300, OutputTokens: 40}}, nil
}

func TestScannedPDFWithOCRKeepsPageNumbers(t *testing.T) {
	vs, objs := &fakeVS{}, &fakeObjects{}
	ocr := &fakeOCR{md: "# Invoice\n\nTotal due is 4200 dollars."}
	svc := newTestService(vs, objs).WithOCR(ocr)
	key := ObjectKey("u1", "d1", "scan.pdf")
	n, usage, err := svc.Ingest(context.Background(), "u1", "d1", "scan.pdf", "application/pdf", scannedPDF(), "application/pdf")
	if err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	if n != 1 || ocr.calls != 1 {
		t.Fatalf("chunks=%d ocrCalls=%d", n, ocr.calls)
	}
	c := vs.upserts[0].Chunks[0]
	if c.Page != 1 || !strings.Contains(c.Content, "Total due is 4200") || c.Heading != "Invoice" {
		t.Fatalf("chunk lost page/heading: %+v", c)
	}
	if usage.OCRIn != 300 || usage.OCROut != 40 {
		t.Fatalf("ocr usage not reported: %+v", usage)
	}
	var pages []PageText
	if err := json.Unmarshal(objs.data[PagesObjectKey(key)], &pages); err != nil {
		t.Fatalf("pages cache: %v", err)
	}
	got, ok := FindPage(pages, 1)
	if !ok || !got.OCR || !strings.Contains(got.Text, "Total due is 4200") {
		t.Fatalf("page 1 preview: %+v ok=%v", got, ok)
	}
	if !strings.Contains(string(objs.data[ParsedObjectKey(key)]), "Total due is 4200") {
		t.Fatalf("parsed cache must hold OCR text, got %q", objs.data[ParsedObjectKey(key)])
	}
}

func TestScannedPDFWithoutOCRFailsPermanentlyWithClearMessage(t *testing.T) {
	vs, objs := &fakeVS{}, &fakeObjects{}
	svc := newTestService(vs, objs)
	_, _, err := svc.Ingest(context.Background(), "u1", "d1", "scan.pdf", "application/pdf", scannedPDF(), "application/pdf")
	if err == nil || !IsPermanent(err) {
		t.Fatalf("want permanent error, got %v", err)
	}
	if !strings.Contains(err.Error(), "OCR_MODEL") || !strings.Contains(err.Error(), "scanned PDF") {
		t.Fatalf("message must name the missing OCR: %v", err)
	}
	if len(vs.upserts) != 0 {
		t.Fatal("nothing should be indexed")
	}
}

func TestBuildPagesMergesSectionsPerPage(t *testing.T) {
	pages := BuildPages([]Section{
		{Page: 1, Heading: "A", Text: "one"},
		{Page: 1, Text: "two", OCR: true},
		{Page: 2, Text: "three"},
		{Text: "unpaged"},
	})
	if len(pages) != 2 {
		t.Fatalf("pages: %+v", pages)
	}
	if pages[0].Page != 1 || !pages[0].OCR || !strings.Contains(pages[0].Text, "## A") || !strings.Contains(pages[0].Text, "two") {
		t.Fatalf("page 1: %+v", pages[0])
	}
	if _, ok := FindPage(pages, 3); ok {
		t.Fatal("page 3 must not exist")
	}
}

func TestImageAttachmentIndexedThroughOCR(t *testing.T) {
	vs, objs := &fakeVS{}, &fakeObjects{}
	ocr := &fakeOCR{md: "Receipt\n\nTotal 17.50 EUR"}
	svc := newTestService(vs, objs).WithOCR(ocr)
	key := ObjectKey("u1", "d1", "receipt.png")
	n, usage, err := svc.Ingest(context.Background(), "u1", "d1", "receipt.png", "image/png", []byte("\x89PNG fake"), "image/png")
	if err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	if n != 1 || ocr.calls != 1 || usage.OCRIn != 300 {
		t.Fatalf("chunks=%d ocrCalls=%d usage=%+v", n, ocr.calls, usage)
	}
	if !strings.Contains(vs.upserts[0].Chunks[0].Content, "Total 17.50 EUR") {
		t.Fatalf("chunk: %+v", vs.upserts[0].Chunks[0])
	}
	if !strings.Contains(string(objs.data[ParsedObjectKey(key)]), "17.50") {
		t.Fatalf("parsed cache: %q", objs.data[ParsedObjectKey(key)])
	}
}

func TestImageAttachmentWithoutOCRFailsPermanently(t *testing.T) {
	svc := newTestService(&fakeVS{}, &fakeObjects{})
	_, _, err := svc.Ingest(context.Background(), "u1", "d1", "receipt.png", "image/png", []byte("\x89PNG fake"), "image/png")
	if err == nil || !IsPermanent(err) || !strings.Contains(err.Error(), "OCR_MODEL") {
		t.Fatalf("want permanent OCR_MODEL error, got %v", err)
	}
}
