package document

import (
	"archive/zip"
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
)

func TestExtractTextFormats(t *testing.T) {
	ctx := t.Context()

	t.Run("pdf", func(t *testing.T) {
		raw := buildSimpleTextPDF(t, "Quarterly Revenue Summary")
		got, ok, err := ExtractText(ctx, "report.pdf", "application/pdf", raw)
		if err != nil {
			t.Fatalf("ExtractText pdf: %v", err)
		}
		if !ok || got.Format != FormatPDF {
			t.Fatalf("got ok=%v format=%q, want pdf", ok, got.Format)
		}
		if !strings.Contains(got.Text, "Quarterly Revenue Summary") {
			t.Errorf("pdf text = %q", got.Text)
		}
	})

	t.Run("docx", func(t *testing.T) {
		raw := buildSimpleDOCX(t, "Architecture Heading", "Paragraph body text")
		got, ok, err := ExtractText(ctx, "design.docx", mediaTypeDOCX, raw)
		if err != nil {
			t.Fatalf("ExtractText docx: %v", err)
		}
		if !ok || got.Format != FormatDOCX {
			t.Fatalf("got ok=%v format=%q, want docx", ok, got.Format)
		}
		if !strings.Contains(got.Text, "# Architecture Heading") || !strings.Contains(got.Text, "Paragraph body text") {
			t.Errorf("docx text = %q", got.Text)
		}
	})

	t.Run("xlsx multi-sheet shared and inline strings", func(t *testing.T) {
		raw := buildMultiSheetXLSX(t)
		got, ok, err := ExtractText(ctx, "budget.xlsx", mediaTypeXLSX, raw)
		if err != nil {
			t.Fatalf("ExtractText xlsx: %v", err)
		}
		if !ok || got.Format != FormatXLSX {
			t.Fatalf("got ok=%v format=%q, want xlsx", ok, got.Format)
		}
		for _, want := range []string{
			"## Summary",
			"| Metric | Value | Active |",
			"| --- | --- | --- |",
			"| Revenue | 42000 | TRUE |",
			"| Inline Note | rich text | FALSE |",
			"## Details",
			"| Region | Owner |",
			"| APAC | Alice |",
		} {
			if !strings.Contains(got.Text, want) {
				t.Errorf("xlsx text missing %q:\n%s", want, got.Text)
			}
		}
	})

	t.Run("csv", func(t *testing.T) {
		raw := []byte("Name,Score\nAlice,98\nBob,91\n")
		got, ok, err := ExtractText(ctx, "scores.csv", "text/csv", raw)
		if err != nil {
			t.Fatalf("ExtractText csv: %v", err)
		}
		if !ok || got.Format != FormatCSV {
			t.Fatalf("got ok=%v format=%q, want csv", ok, got.Format)
		}
		if !strings.Contains(got.Text, "| Alice | 98 |") {
			t.Errorf("csv text = %q", got.Text)
		}
	})

	t.Run("html", func(t *testing.T) {
		raw := []byte(`<html><head><title>Ignored</title><script>evil()</script><style>.x{}</style></head><body><h1>Release Notes</h1><p>Added <strong>XLSX</strong> support with <a href="https://example.com">docs</a>.</p><div style="display:none">hidden</div></body></html>`)
		got, ok, err := ExtractText(ctx, "notes.html", "text/html", raw)
		if err != nil {
			t.Fatalf("ExtractText html: %v", err)
		}
		if !ok || got.Format != FormatHTML {
			t.Fatalf("got ok=%v format=%q, want html", ok, got.Format)
		}
		if !strings.Contains(got.Text, "# Release Notes") || !strings.Contains(got.Text, "**XLSX**") || !strings.Contains(got.Text, "[docs](https://example.com)") {
			t.Errorf("html text = %q", got.Text)
		}
		if strings.Contains(got.Text, "evil") || strings.Contains(got.Text, "hidden") {
			t.Errorf("html text leaked dropped content: %q", got.Text)
		}
	})

	t.Run("utf8 text and code files", func(t *testing.T) {
		cases := []struct {
			name string
			mime string
			body string
		}{
			{"notes.txt", "text/plain", "line 1\r\nline 2\n"},
			{"main.go", "application/octet-stream", "package main\nfunc main() {}\n"},
			{".env.example", "application/octet-stream", "PORT=8080\n"},
			{"config.json", "application/json", `{"ok":true}`},
			{"unknown.custom", "application/octet-stream", "plain utf-8 text content"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got, ok, err := ExtractText(ctx, tc.name, tc.mime, []byte(tc.body))
				if err != nil {
					t.Fatalf("ExtractText(%s): %v", tc.name, err)
				}
				if !ok || got.Format != FormatText {
					t.Fatalf("ExtractText(%s) ok=%v format=%q", tc.name, ok, got.Format)
				}
				if strings.Contains(got.Text, "\r") {
					t.Errorf("ExtractText(%s) kept CR: %q", tc.name, got.Text)
				}
			})
		}
	})

	t.Run("opaque binary formats return ok=false without error", func(t *testing.T) {
		cases := []struct {
			name string
			mime string
			raw  []byte
		}{
			{"archive.zip", "application/zip", []byte("PK\x03\x04binary")},
			{"app.apk", "application/vnd.android.package-archive", []byte("PK\x03\x04apk")},
			{"photo.png", "image/png", []byte{0x89, 'P', 'N', 'G', 0x00, 0x01}},
			{"song.mp3", "audio/mpeg", []byte{0xFF, 0xFB, 0x00, 0x10}},
			{"blob.bin", "application/octet-stream", []byte{0x01, 0x00, 0xFF, 0xFE}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got, ok, err := ExtractText(ctx, tc.name, tc.mime, tc.raw)
				if err != nil {
					t.Fatalf("ExtractText(%s) err=%v, want nil", tc.name, err)
				}
				if ok || got.Text != "" {
					t.Fatalf("ExtractText(%s) ok=%v text=%q, want false/empty", tc.name, ok, got.Text)
				}
			})
		}
	})
}

func TestExtractXLSXBoundsAndRejections(t *testing.T) {
	ctx := t.Context()

	t.Run("zip bomb rejected", func(t *testing.T) {
		bomb := buildZipBombXLSX(t)
		_, err := ExtractXLSX(ctx, bomb)
		if !fault.HasCode(err, ErrorCodeTooLarge) {
			t.Fatalf("ExtractXLSX zip bomb err = %v, want %s", err, ErrorCodeTooLarge)
		}
	})

	t.Run("too many zip entries rejected", func(t *testing.T) {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		for i := range maxXLSXEntries + 1 {
			w, err := zw.Create(fmt.Sprintf("xl/extra/%04d.xml", i))
			if err != nil {
				t.Fatalf("create entry: %v", err)
			}
			_, _ = w.Write([]byte("<x/>"))
		}
		_ = zw.Close()
		_, err := ExtractXLSX(ctx, buf.Bytes())
		if !fault.HasCode(err, ErrorCodeTooLarge) {
			t.Fatalf("ExtractXLSX many entries err = %v, want %s", err, ErrorCodeTooLarge)
		}
	})

	t.Run("ole2 legacy xls rejected", func(t *testing.T) {
		_, err := ExtractXLSX(ctx, append(slices.Clone(ole2Magic), []byte("legacy")...))
		if !fault.HasCode(err, ErrorCodeUnsupported) {
			t.Fatalf("ExtractXLSX ole2 err = %v, want %s", err, ErrorCodeUnsupported)
		}
	})

	t.Run("encrypted package rejected", func(t *testing.T) {
		raw := buildZip(t, map[string]string{
			"EncryptedPackage": "ciphertext",
			"EncryptionInfo":   "meta",
		})
		_, err := ExtractXLSX(ctx, raw)
		if !fault.HasCode(err, ErrorCodeUnsupported) {
			t.Fatalf("ExtractXLSX encrypted err = %v, want %s", err, ErrorCodeUnsupported)
		}
	})

	t.Run("fallback sheet discovery without workbook xml", func(t *testing.T) {
		raw := buildZip(t, map[string]string{
			"xl/worksheets/sheet1.xml": `<?xml version="1.0" encoding="UTF-8"?><worksheet><sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>Col</t></is></c></row><row r="2"><c r="A2" t="n"><v>7</v></c></row></sheetData></worksheet>`,
		})
		got, err := ExtractXLSX(ctx, raw)
		if err != nil {
			t.Fatalf("ExtractXLSX fallback: %v", err)
		}
		if !strings.Contains(got, "## Sheet1") || !strings.Contains(got, "| 7 |") {
			t.Errorf("fallback xlsx = %q", got)
		}
	})
}

func TestPDFInternalHardening(t *testing.T) {
	ctx := t.Context()

	t.Run("CMap bfrange uint32 wraparound terminates cleanly", func(t *testing.T) {
		cmap, ok, err := parseToUnicodeCMap(ctx, []byte("beginbfrange <FFFFF000> <FFFFFFFF> <0041> endbfrange"))
		if err != nil {
			t.Fatalf("parseToUnicodeCMap: %v", err)
		}
		if !ok || cmap == nil {
			t.Fatal("expected parsed cmap")
		}
	})

	t.Run("CMap entry cap exceeded", func(t *testing.T) {
		var b strings.Builder
		b.WriteString("beginbfrange\n")
		for base := 0; base < maxPDFCMapEntries+maxPDFCMapRangeSpan; base += maxPDFCMapRangeSpan {
			fmt.Fprintf(&b, "<%06X> <%06X> <0041>\n", base, base+maxPDFCMapRangeSpan-1)
		}
		b.WriteString("endbfrange\n")
		_, _, err := parseToUnicodeCMap(ctx, []byte(b.String()))
		if !fault.HasCode(err, ErrorCodeTooLarge) {
			t.Fatalf("err = %v, want %s", err, ErrorCodeTooLarge)
		}
	})

	t.Run("CMap decode amplification bounded", func(t *testing.T) {
		cmap, _, err := parseToUnicodeCMap(ctx, []byte("beginbfchar <01> <"+strings.Repeat("0041", 32)+"> endbfchar"))
		if err != nil {
			t.Fatalf("parseToUnicodeCMap: %v", err)
		}
		font := &pdfFont{cmap: cmap}
		var out strings.Builder
		_, err = font.decodeInto(bytes.Repeat([]byte{0x01}, (maxPDFOutputBytes/32)+16), &out, maxPDFOutputBytes)
		if !fault.HasCode(err, ErrorCodeTooLarge) {
			t.Fatalf("err = %v, want %s", err, ErrorCodeTooLarge)
		}
	})

	t.Run("empty-stream PNG predictor excessive row width rejected", func(t *testing.T) {
		_, err := applyPDFPredictor(nil, pdfDict{"Predictor": pdfInt(12), "Columns": pdfInt(1 << 20), "Colors": pdfInt(16), "BitsPerComponent": pdfInt(16)}, maxPDFDecompressedBytes)
		if !fault.HasCode(err, ErrorCodeUnsupported) {
			t.Fatalf("err = %v, want %s", err, ErrorCodeUnsupported)
		}
	})
}

func buildZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func buildSimpleTextPDF(t *testing.T, text string) []byte {
	t.Helper()
	content := fmt.Sprintf("BT /F1 12 Tf 72 720 Td (%s) Tj ET\n", text)
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	offsets := make([]int, 6)
	addObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	addObj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	addObj(2, "<< /Type /Pages /Count 1 /Kids [3 0 R] >>")
	addObj(3, "<< /Type /Page /Parent 2 0 R /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>")
	addObj(4, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	addObj(5, fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(content), content))
	xrefOff := buf.Len()
	buf.WriteString("xref\n0 6\n0000000000 65535 f \n")
	for i := 1; i <= 5; i++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[i])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", xrefOff)
	return buf.Bytes()
}

func buildSimpleDOCX(t *testing.T, heading, body string) []byte {
	t.Helper()
	docXML := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:body>
    <w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>%s</w:t></w:r></w:p>
    <w:p><w:r><w:t>%s</w:t></w:r></w:p>
  </w:body>
</w:document>`, heading, body)
	return buildZip(t, map[string]string{
		"word/document.xml": docXML,
	})
}

func buildMultiSheetXLSX(t *testing.T) []byte {
	t.Helper()
	return buildZip(t, map[string]string{
		"xl/workbook.xml": `<?xml version="1.0" encoding="UTF-8"?>
<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
  <sheets>
    <sheet name="Summary" sheetId="1" r:id="rId1"/>
    <sheet name="Details" sheetId="2" r:id="rId2"/>
  </sheets>
</workbook>`,
		"xl/_rels/workbook.xml.rels": `<?xml version="1.0" encoding="UTF-8"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Target="worksheets/sheet1.xml"/>
  <Relationship Id="rId2" Target="/xl/worksheets/sheet2.xml"/>
</Relationships>`,
		"xl/sharedStrings.xml": `<?xml version="1.0" encoding="UTF-8"?>
<sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" count="7" uniqueCount="7">
  <si><t>Metric</t></si>
  <si><t>Value</t></si>
  <si><t>Active</t></si>
  <si><t>Revenue</t></si>
  <si><t>Region</t></si>
  <si><t>Owner</t></si>
  <si><r><t>Ali</t></r><r><t>ce</t></r></si>
</sst>`,
		"xl/worksheets/sheet1.xml": `<?xml version="1.0" encoding="UTF-8"?>
<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">
  <sheetData>
    <row r="1">
      <c r="A1" t="s"><v>0</v></c>
      <c r="B1" t="s"><v>1</v></c>
      <c r="C1" t="s"><v>2</v></c>
    </row>
    <row r="2">
      <c r="A2" t="s"><v>3</v></c>
      <c r="B2" t="n"><v>42000</v></c>
      <c r="C2" t="b"><v>1</v></c>
    </row>
    <row r="3">
      <c r="A3" t="inlineStr"><is><t>Inline Note</t></is></c>
      <c r="B3" t="inlineStr"><is><r><t>rich </t></r><r><t>text</t></r></is></c>
      <c r="C3" t="b"><v>0</v></c>
    </row>
  </sheetData>
</worksheet>`,
		"xl/worksheets/sheet2.xml": `<?xml version="1.0" encoding="UTF-8"?>
<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">
  <sheetData>
    <row r="1">
      <c r="A1" t="s"><v>4</v></c>
      <c r="B1" t="s"><v>5</v></c>
    </row>
    <row r="2">
      <c r="A2" t="inlineStr"><is><t>APAC</t></is></c>
      <c r="B2" t="s"><v>6</v></c>
    </row>
  </sheetData>
</worksheet>`,
	})
}

func buildZipBombXLSX(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("xl/worksheets/sheet1.xml")
	if err != nil {
		t.Fatalf("create bomb sheet: %v", err)
	}
	_, _ = w.Write([]byte(`<worksheet><sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>`))
	chunk := bytes.Repeat([]byte("A"), 64*1024)
	for written := 0; written <= maxXLSXEntryBytes+64*1024; written += len(chunk) {
		_, _ = w.Write(chunk)
	}
	_, _ = w.Write([]byte(`</t></is></c></row></sheetData></worksheet>`))
	_ = zw.Close()
	return buf.Bytes()
}
