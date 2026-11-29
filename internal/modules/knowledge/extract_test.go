package knowledge

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestExtractPDFDOCXAndCSVProducesStructuredMarkdownWithBounds(t *testing.T) {
	ctx := t.Context()

	t.Run("valid PDF with PNG predictor xref ObjStm ToUnicode contents array inherited resources form and ignored image", func(t *testing.T) {
		pdfBytes := buildRichPDF15(t)
		extracted, err := extractPDF(ctx, pdfBytes)
		if err != nil {
			t.Fatalf("extractPDF: %v", err)
		}
		for _, want := range []string{"Quarterly Report", "Revenue grew", "Form footer note", "Second page summary"} {
			if !strings.Contains(extracted, want) {
				t.Errorf("extracted PDF missing %q:\n%s", want, extracted)
			}
		}
		chunks, exceeded := SplitChunks("report.pdf", extracted, MaxChunksPerSource)
		if exceeded || len(chunks) == 0 {
			t.Fatalf("SplitChunks = %d exceeded=%v, want chunks", len(chunks), exceeded)
		}
	})

	t.Run("valid PDF with TIFF predictor 2 and WinAnsi MacRoman UTF16BE strings", func(t *testing.T) {
		pdfBytes := buildClassicPDFWithEncodingsAndTIFF(t)
		extracted, err := extractPDF(ctx, pdfBytes)
		if err != nil {
			t.Fatalf("extractPDF classic: %v", err)
		}
		for _, want := range []string{"Hello UTF16", "Euro \u20AC", "Line two", "Line three"} {
			if !strings.Contains(extracted, want) {
				t.Errorf("extracted classic PDF missing %q:\n%s", want, extracted)
			}
		}
	})

	t.Run("valid DOCX with styles basedOn heading inheritance tables and footnotes", func(t *testing.T) {
		docxBytes := buildRichDOCX(t)
		extracted, err := extractDOCX(ctx, docxBytes)
		if err != nil {
			t.Fatalf("extractDOCX: %v", err)
		}
		for _, want := range []string{
			"# Architecture Overview",
			"## Custom Inherited Section",
			"| Service | Owner |",
			"| --- | --- |",
			`| api \| core | platform team |`,
			"Footnote detail about backups.",
		} {
			if !strings.Contains(extracted, want) {
				t.Errorf("extracted DOCX missing %q:\n%s", want, extracted)
			}
		}
		if strings.Contains(extracted, "DELETED_TEXT") {
			t.Errorf("extracted DOCX kept deleted text:\n%s", extracted)
		}
		chunks, exceeded := SplitChunks("arch.docx", extracted, MaxChunksPerSource)
		if exceeded || len(chunks) == 0 {
			t.Fatalf("SplitChunks = %d exceeded=%v", len(chunks), exceeded)
		}
		foundBreadcrumb := false
		for _, c := range chunks {
			if strings.Contains(c.Heading, "Architecture Overview > Custom Inherited Section") {
				foundBreadcrumb = true
				break
			}
		}
		if !foundBreadcrumb {
			t.Errorf("DOCX chunks did not preserve hierarchical heading breadcrumb: %+v", chunks)
		}
	})

	t.Run("valid CSV with BOM ragged rows pipes quotes and repeating headers across chunks", func(t *testing.T) {
		var csvBuf bytes.Buffer
		csvBuf.Write(utf8BOM)
		csvBuf.WriteString("Name,Role,Notes\n")
		csvBuf.WriteString("\"Alice, Jr\",Engineer,\"uses a|b\non two lines\"\n")
		csvBuf.WriteString("Bob,Lead\n")
		for i := range 80 {
			fmt.Fprintf(&csvBuf, "User%02d,Member,%s\n", i, strings.Repeat("detail ", 12))
		}
		extracted, err := extractCSV(ctx, csvBuf.Bytes())
		if err != nil {
			t.Fatalf("extractCSV: %v", err)
		}
		for _, want := range []string{
			"| Name | Role | Notes |",
			"| --- | --- | --- |",
			`| Alice, Jr | Engineer | uses a\|b on two lines |`,
			"| Bob | Lead |  |",
		} {
			if !strings.Contains(extracted, want) {
				t.Errorf("extracted CSV missing %q", want)
			}
		}
		chunks, exceeded := SplitChunks("team.csv", extracted, MaxChunksPerSource)
		if exceeded || len(chunks) < 2 {
			t.Fatalf("expected multi-chunk CSV table, got %d chunks (exceeded=%v)", len(chunks), exceeded)
		}
		for i, c := range chunks {
			if !strings.Contains(c.Content, "| Name | Role | Notes |") {
				t.Errorf("chunk %d missing repeated CSV header:\n%s", i, c.Content)
			}
		}
	})

	t.Run("rejections never panic and return typed error codes", func(t *testing.T) {
		cases := []struct {
			name string
			run  func() error
			want ErrorCode
		}{
			{
				name: "encrypted PDF",
				run:  func() error { _, err := extractPDF(ctx, buildEncryptedPDF(t)); return err },
				want: ErrorCodeSourceUnsupported,
			},
			{
				name: "image-only PDF yields empty text",
				run:  func() error { _, err := extractPDF(ctx, buildImageOnlyPDF(t)); return err },
				want: ErrorCodeSourceUnsupported,
			},
			{
				name: "malformed truncated PDF",
				run:  func() error { _, err := extractPDF(ctx, []byte("%PDF-1.7\n1 0 obj\n<< /Bad")); return err },
				want: ErrorCodeSourceUnsupported,
			},
			{
				name: "PDF xref Prev cycle",
				run:  func() error { _, err := extractPDF(ctx, buildCyclicPrevPDF(t)); return err },
				want: ErrorCodeSourceUnsupported,
			},
			{
				name: "flate-bomb PDF",
				run:  func() error { _, err := extractPDF(ctx, buildFlateBombPDF(t)); return err },
				want: ErrorCodeSourceTooLarge,
			},
			{
				name: "PDF hostile max int64 Length",
				run:  func() error { _, err := extractPDF(ctx, buildMaxInt64LengthPDF(t)); return err },
				want: ErrorCodeSourceUnsupported,
			},
			{
				name: "PDF cyclic ObjStm Filter reference",
				run:  func() error { _, err := extractPDF(ctx, buildCyclicObjStmFilterPDF(t)); return err },
				want: ErrorCodeSourceUnsupported,
			},
			{
				name: "PDF CMap bfrange uint32 wraparound terminates cleanly",
				run: func() error {
					cmap, ok, err := parseToUnicodeCMap(ctx, []byte("beginbfrange <FFFFF000> <FFFFFFFF> <0041> endbfrange"))
					if err != nil {
						return err
					}
					if !ok || cmap == nil {
						return Errorf(ErrorCodeSourceUnsupported, "empty cmap")
					}
					return Errorf(ErrorCodeSourceUnsupported, "bounded ok")
				},
				want: ErrorCodeSourceUnsupported,
			},
			{
				name: "PDF CMap entry cap exceeded",
				run: func() error {
					var b strings.Builder
					b.WriteString("beginbfrange\n")
					for base := 0; base < maxPDFCMapEntries+maxPDFCMapRangeSpan; base += maxPDFCMapRangeSpan {
						fmt.Fprintf(&b, "<%06X> <%06X> <0041>\n", base, base+maxPDFCMapRangeSpan-1)
					}
					b.WriteString("endbfrange\n")
					_, _, err := parseToUnicodeCMap(ctx, []byte(b.String()))
					return err
				},
				want: ErrorCodeSourceTooLarge,
			},
			{
				name: "PDF CMap decode amplification bounded by maxPDFOutputBytes",
				run: func() error {
					cmap, _, err := parseToUnicodeCMap(ctx, []byte("beginbfchar <01> <"+strings.Repeat("0041", 32)+"> endbfchar"))
					if err != nil {
						return err
					}
					font := &pdfFont{cmap: cmap}
					var out strings.Builder
					_, err = font.decodeInto(bytes.Repeat([]byte{0x01}, (maxPDFOutputBytes/32)+16), &out, maxPDFOutputBytes)
					return err
				},
				want: ErrorCodeSourceTooLarge,
			},
			{
				name: "PDF empty-stream PNG predictor with excessive row width rejected without huge allocation",
				run: func() error {
					_, err := applyPDFPredictor(nil, pdfDict{"Predictor": pdfInt(12), "Columns": pdfInt(1 << 20), "Colors": pdfInt(16), "BitsPerComponent": pdfInt(16)}, maxPDFDecompressedBytes)
					return err
				},
				want: ErrorCodeSourceUnsupported,
			},
			{
				name: "zip-bomb DOCX over 16 MiB expanded",
				run:  func() error { _, err := extractDOCX(ctx, buildZipBombDOCX(t)); return err },
				want: ErrorCodeSourceTooLarge,
			},
			{
				name: "DOCX with too many zip entries",
				run:  func() error { _, err := extractDOCX(ctx, buildManyEntriesDOCX(t)); return err },
				want: ErrorCodeSourceTooLarge,
			},
			{
				name: "encrypted OLE2 DOCX",
				run: func() error {
					_, err := extractDOCX(ctx, append(slices.Clone(ole2Magic), []byte("encrypted")...))
					return err
				},
				want: ErrorCodeSourceUnsupported,
			},
			{
				name: "encrypted zip DOCX package",
				run:  func() error { _, err := extractDOCX(ctx, buildEncryptedZipDOCX(t)); return err },
				want: ErrorCodeSourceUnsupported,
			},
			{
				name: "CSV exceeding row limit",
				run: func() error {
					var b strings.Builder
					b.WriteString("a,b\n")
					for range maxCSVRows + 1 {
						b.WriteString("1,2\n")
					}
					_, err := extractCSV(ctx, []byte(b.String()))
					return err
				},
				want: ErrorCodeSourceTooLarge,
			},
			{
				name: "CSV exceeding column limit",
				run: func() error {
					cols := make([]string, maxCSVColumns+1)
					for i := range cols {
						cols[i] = "c"
					}
					_, err := extractCSV(ctx, []byte(strings.Join(cols, ",")+"\n"))
					return err
				},
				want: ErrorCodeSourceTooLarge,
			},
			{
				name: "CSV malformed quotes",
				run:  func() error { _, err := extractCSV(ctx, []byte("a,b\n\"unterminated,2\n")); return err },
				want: ErrorCodeSourceUnsupported,
			},
			{
				name: "CSV empty",
				run:  func() error { _, err := extractCSV(ctx, []byte(" , \n\n")); return err },
				want: ErrorCodeSourceUnsupported,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				err := tc.run()
				requireCode(t, err, tc.want)
			})
		}
	})

	t.Run("secret screening rejects secrets in PDF DOCX and CSV", func(t *testing.T) {
		const secretToken = "sk-aura-secret-canary-99887766"
		fix := newServiceFixture(t)
		fix.secrets.screen = literalScreen{secretToken}

		pdfWithSecret := buildSimpleTextPDF(t, "Do not leak "+secretToken+" ever")
		docxWithSecret := buildSingleParagraphDOCX(t, "Token is "+secretToken)
		csvWithSecret := []byte("key,value\napi," + secretToken + "\n")

		streams := []struct {
			name string
			data []byte
		}{
			{"secret.pdf", pdfWithSecret},
			{"secret.docx", docxWithSecret},
			{"secret.csv", csvWithSecret},
		}
		for _, s := range streams {
			_, err := fix.service.PrepareStream(ctx, "support", &Stream{
				URI:    "/tmp/" + s.name,
				Name:   s.name,
				Size:   int64(len(s.data)),
				Reader: bytes.NewReader(s.data),
			})
			requireCode(t, err, ErrorCodeSecretInvalid)
		}
	})
}

type literalScreen struct {
	needle string
}

func (s literalScreen) Contains(text string) bool {
	return strings.Contains(text, s.needle)
}

func newServiceFixture(t *testing.T) *serviceFixture {
	t.Helper()
	store := &fakeStore{sources: map[string][]SourceRecord{}}
	secrets := &fakeSecrets{screen: literalScreen{needle: "never-matches-xyz"}}
	actions := &recordedActions{}
	svc, err := NewService(&Deps{
		Store:   store,
		Secrets: secrets,
		Reducer: func(_ context.Context, src []byte, _ int64) (string, bool, error) { return string(src), false, nil },
		HTTP:    &fakeDoer{header: contentType("text/plain"), body: []byte("ok")},
		Actions: actions,
		Now:     func() time.Time { return time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return &serviceFixture{service: svc, store: store, secrets: secrets, actions: actions}
}

func zlibCompress(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	if _, err := zw.Write(raw); err != nil {
		t.Fatalf("zlib write: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zlib close: %v", err)
	}
	return buf.Bytes()
}

func pngUpEncode(rowWidth int, raw []byte) []byte {
	numRows := len(raw) / rowWidth
	out := make([]byte, 0, numRows*(rowWidth+1))
	prev := make([]byte, rowWidth)
	for r := range numRows {
		row := raw[r*rowWidth : (r+1)*rowWidth]
		out = append(out, 2)
		for i := range rowWidth {
			out = append(out, row[i]-prev[i])
		}
		copy(prev, row)
	}
	return out
}

func buildRichPDF15(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.5\n%\xE2\xE3\xCF\xD3\n")
	offsets := map[int]int{}

	writeObj := func(num int, body []byte) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n", num)
		buf.Write(body)
		buf.WriteString("\nendobj\n")
	}

	toUnicode := strings.Join([]string{
		"/CIDInit /ProcSet findresource begin",
		"12 dict begin",
		"begincmap",
		"2 beginbfchar",
		"<01> <0051>",
		"<02> <0075>",
		"endbfchar",
		"1 beginbfrange",
		"<03> <06> <0061>",
		"endbfrange",
		"endcmap",
		"end end",
	}, "\n")
	tuCompressed := zlibCompress(t, []byte(toUnicode))
	writeObj(5, fmt.Appendf(nil, "<< /Filter [/FlateDecode] /Length %d >>\nstream\n%s\nendstream", len(tuCompressed), tuCompressed))

	c1PartA := zlibCompress(t, []byte("BT /F2 12 Tf (<01><02>) pop <0102> Tj /F1 12 Tf (arterly Report) Tj ET"))
	c1PartB := zlibCompress(t, []byte("BT /F1 10 Tf 0 -14 Td [(Revenue) -200 (grew)] TJ ET /Im1 Do /Fm1 Do"))
	writeObj(6, fmt.Appendf(nil, "<< /Filter /FlateDecode /Length %d >>\nstream\n%s\nendstream", len(c1PartA), c1PartA))
	writeObj(7, fmt.Appendf(nil, "<< /Filter [/FlateDecode] /Length %d >>\nstream\n%s\nendstream", len(c1PartB), c1PartB))

	writeObj(8, []byte("<< /Type /XObject /Subtype /Image /Width 1 /Height 1 /Filter /DCTDecode /Length 4 >>\nstream\n\xFF\xD8\xFF\xD9\nendstream"))

	formStream := zlibCompress(t, []byte("BT /F1 10 Tf (Form footer note) Tj ET"))
	writeObj(9, fmt.Appendf(nil, "<< /Type /XObject /Subtype /Form /Filter /FlateDecode /Length %d >>\nstream\n%s\nendstream", len(formStream), formStream))

	page2Stream := zlibCompress(t, []byte("BT /F1 12 Tf (Second page summary) Tj ET"))
	writeObj(10, fmt.Appendf(nil, "<< /Filter /FlateDecode /Length %d >>\nstream\n%s\nendstream", len(page2Stream), page2Stream))

	obj1 := "<< /Type /Catalog /Pages 2 0 R >>"
	obj2 := "<< /Type /Pages /Count 2 /Kids [3 0 R 4 0 R] /Resources << /Font << /F1 << /Type /Font /Subtype /Type1 /BaseFont /Helvetica >> /F2 << /Type /Font /Subtype /Type1 /ToUnicode 5 0 R >> >> /XObject << /Im1 8 0 R /Fm1 9 0 R >> >> >>"
	obj3 := "<< /Type /Page /Parent 2 0 R /Contents [6 0 R 7 0 R] >>"
	obj4 := "<< /Type /Page /Parent 2 0 R /Contents 10 0 R >>"
	header := fmt.Sprintf("1 0 2 %d 3 %d 4 %d ", len(obj1)+1, len(obj1)+1+len(obj2)+1, len(obj1)+1+len(obj2)+1+len(obj3)+1)
	objStmRaw := []byte(header + obj1 + " " + obj2 + " " + obj3 + " " + obj4)
	objStmComp := zlibCompress(t, objStmRaw)
	writeObj(11, fmt.Appendf(nil, "<< /Type /ObjStm /N 4 /First %d /Filter /FlateDecode /Length %d >>\nstream\n%s\nendstream", len(header), len(objStmComp), objStmComp))

	xrefOffset := buf.Len()
	offsets[12] = xrefOffset
	var rawXRef bytes.Buffer
	writeEntry := func(typ byte, f1 uint32, f2 uint16) {
		var row [7]byte
		row[0] = typ
		binary.BigEndian.PutUint32(row[1:5], f1)
		binary.BigEndian.PutUint16(row[5:7], f2)
		rawXRef.Write(row[:])
	}
	writeEntry(0, 0, 65535)
	for i := range 4 {
		writeEntry(2, 11, uint16(i))
	}
	for objNum := 5; objNum <= 12; objNum++ {
		writeEntry(1, uint32(offsets[objNum]), 0)
	}
	predictedXRef := pngUpEncode(7, rawXRef.Bytes())
	xrefComp := zlibCompress(t, predictedXRef)
	fmt.Fprintf(&buf, "12 0 obj\n<< /Type /XRef /Size 13 /W [1 4 2] /Root 1 0 R /Filter /FlateDecode /DecodeParms << /Predictor 12 /Columns 7 >> /Length %d >>\nstream\n", len(xrefComp))
	buf.Write(xrefComp)
	buf.WriteString("\nendstream\nendobj\n")
	fmt.Fprintf(&buf, "startxref\n%d\n%%%%EOF\n", xrefOffset)
	return buf.Bytes()
}

func buildClassicPDFWithEncodingsAndTIFF(t *testing.T) []byte {
	t.Helper()
	rawContent := []byte("BT /F1 12 Tf <FEFF00480065006C006C006F002000550054004600310036> Tj T* (Euro \\200) Tj (Line two) ' 0 0 (Line three) \" ET")
	tiffEncoded := make([]byte, len(rawContent))
	copy(tiffEncoded, rawContent)
	for i := len(tiffEncoded) - 1; i >= 1; i-- {
		tiffEncoded[i] -= tiffEncoded[i-1]
	}
	comp := zlibCompress(t, tiffEncoded)

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	offsets := make([]int, 6)
	addObj := func(num int, body []byte) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n", num)
		buf.Write(body)
		buf.WriteString("\nendobj\n")
	}
	addObj(1, []byte("<< /Type /Catalog /Pages 2 0 R >>"))
	addObj(2, []byte("<< /Type /Pages /Count 1 /Kids [3 0 R] >>"))
	addObj(3, []byte("<< /Type /Page /Parent 2 0 R /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>"))
	addObj(4, []byte("<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding >>"))
	addObj(5, fmt.Appendf(nil, "<< /Filter /FlateDecode /DecodeParms << /Predictor 2 /Columns %d /Colors 1 /BitsPerComponent 8 >> /Length %d >>\nstream\n%s\nendstream", len(rawContent), len(comp), comp))

	xrefOff := buf.Len()
	buf.WriteString("xref\n0 6\n0000000000 65535 f \n")
	for i := 1; i <= 5; i++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[i])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", xrefOff)
	return buf.Bytes()
}

func buildSimpleTextPDF(t *testing.T, text string) []byte {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	offsets := make([]int, 5)
	addObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	addObj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	addObj(2, "<< /Type /Pages /Count 1 /Kids [3 0 R] >>")
	addObj(3, "<< /Type /Page /Parent 2 0 R /Contents 4 0 R >>")
	stream := fmt.Sprintf("BT (%s) Tj ET", text)
	addObj(4, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream))
	xrefOff := buf.Len()
	buf.WriteString("xref\n0 5\n0000000000 65535 f \n")
	for i := 1; i <= 4; i++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[i])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size 5 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", xrefOff)
	return buf.Bytes()
}

func buildEncryptedPDF(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	off1 := buf.Len()
	buf.WriteString("1 0 obj\n<< /Type /Catalog >>\nendobj\n")
	xrefOff := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 2\n0000000000 65535 f \n%010d 00000 n \ntrailer\n<< /Size 2 /Root 1 0 R /Encrypt << /Filter /Standard >> >>\nstartxref\n%d\n%%%%EOF\n", off1, xrefOff)
	return buf.Bytes()
}

func buildImageOnlyPDF(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	offsets := make([]int, 6)
	addObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	addObj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	addObj(2, "<< /Type /Pages /Count 1 /Kids [3 0 R] >>")
	addObj(3, "<< /Type /Page /Parent 2 0 R /Resources << /XObject << /Im1 5 0 R >> >> /Contents 4 0 R >>")
	addObj(4, "<< /Length 7 >>\nstream\n/Im1 Do\nendstream")
	addObj(5, "<< /Type /XObject /Subtype /Image /Filter /DCTDecode /Length 4 >>\nstream\nJPEG\nendstream")
	xrefOff := buf.Len()
	buf.WriteString("xref\n0 6\n0000000000 65535 f \n")
	for i := 1; i <= 5; i++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[i])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", xrefOff)
	return buf.Bytes()
}

func buildCyclicPrevPDF(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	xrefOff := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 1\n0000000000 65535 f \ntrailer\n<< /Size 1 /Prev %d >>\nstartxref\n%d\n%%%%EOF\n", xrefOff, xrefOff)
	return buf.Bytes()
}

func buildFlateBombPDF(t *testing.T) []byte {
	t.Helper()
	huge := bytes.Repeat([]byte("A"), maxPDFDecompressedBytes+1024)
	comp := zlibCompress(t, huge)
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	offsets := make([]int, 5)
	addObj := func(num int, body []byte) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n", num)
		buf.Write(body)
		buf.WriteString("\nendobj\n")
	}
	addObj(1, []byte("<< /Type /Catalog /Pages 2 0 R >>"))
	addObj(2, []byte("<< /Type /Pages /Count 1 /Kids [3 0 R] >>"))
	addObj(3, []byte("<< /Type /Page /Parent 2 0 R /Contents 4 0 R >>"))
	addObj(4, fmt.Appendf(nil, "<< /Filter /FlateDecode /Length %d >>\nstream\n%s\nendstream", len(comp), comp))
	xrefOff := buf.Len()
	buf.WriteString("xref\n0 5\n0000000000 65535 f \n")
	for i := 1; i <= 4; i++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[i])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size 5 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", xrefOff)
	return buf.Bytes()
}

func buildZipBytes(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func buildRichDOCX(t *testing.T) []byte {
	t.Helper()
	stylesXML := `<?xml version="1.0" encoding="UTF-8"?>
<w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:style w:type="paragraph" w:styleId="Heading1"><w:name w:val="heading 1"/></w:style>
  <w:style w:type="paragraph" w:styleId="Heading2"><w:name w:val="heading 2"/></w:style>
  <w:style w:type="paragraph" w:styleId="CustomSub"><w:name w:val="Custom Sub"/><w:basedOn w:val="Heading2"/></w:style>
</w:styles>`
	docXML := `<?xml version="1.0" encoding="UTF-8"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:body>
    <w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>Architecture Overview</w:t></w:r></w:p>
    <w:p><w:pPr><w:pStyle w:val="CustomSub"/></w:pPr><w:r><w:t>Custom Inherited Section</w:t></w:r></w:p>
    <w:p><w:r><w:t>Core systems run in Go.</w:t></w:r><w:del><w:r><w:delText>DELETED_TEXT</w:delText></w:r></w:del></w:p>
    <w:tbl>
      <w:tr>
        <w:tc><w:p><w:r><w:t>Service</w:t></w:r></w:p></w:tc>
        <w:tc><w:p><w:r><w:t>Owner</w:t></w:r></w:p></w:tc>
      </w:tr>
      <w:tr>
        <w:tc><w:p><w:r><w:t>api | core</w:t></w:r></w:p></w:tc>
        <w:tc><w:p><w:r><w:t>platform</w:t><w:br/><w:t>team</w:t></w:r></w:p></w:tc>
      </w:tr>
    </w:tbl>
  </w:body>
</w:document>`
	footnotesXML := `<?xml version="1.0" encoding="UTF-8"?>
<w:footnotes xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:footnote w:type="separator"><w:p><w:r><w:t>---</w:t></w:r></w:p></w:footnote>
  <w:footnote w:id="1"><w:p><w:r><w:t>Footnote detail about backups.</w:t></w:r></w:p></w:footnote>
</w:footnotes>`
	return buildZipBytes(t, map[string][]byte{
		"word/styles.xml":    []byte(stylesXML),
		"word/document.xml":  []byte(docXML),
		"word/footnotes.xml": []byte(footnotesXML),
	})
}

func buildSingleParagraphDOCX(t *testing.T, text string) []byte {
	t.Helper()
	docXML := `<?xml version="1.0" encoding="UTF-8"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>` + text + `</w:t></w:r></w:p></w:body></w:document>`
	return buildZipBytes(t, map[string][]byte{"word/document.xml": []byte(docXML)})
}

func buildZipBombDOCX(t *testing.T) []byte {
	t.Helper()
	huge := bytes.Repeat([]byte("A"), MaxSourceBytes+4096)
	return buildZipBytes(t, map[string][]byte{"word/document.xml": huge})
}

func buildManyEntriesDOCX(t *testing.T) []byte {
	t.Helper()
	files := make(map[string][]byte, maxDOCXEntries+2)
	files["word/document.xml"] = []byte(`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>hi</w:t></w:r></w:p></w:body></w:document>`)
	for i := range maxDOCXEntries + 1 {
		files[fmt.Sprintf("extra/f%03d.txt", i)] = []byte("x")
	}
	return buildZipBytes(t, files)
}

func buildEncryptedZipDOCX(t *testing.T) []byte {
	t.Helper()
	return buildZipBytes(t, map[string][]byte{
		"EncryptedPackage": []byte("cipher"),
		"EncryptionInfo":   []byte("info"),
	})
}

func buildMaxInt64LengthPDF(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	offsets := make([]int, 5)
	addObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	addObj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	addObj(2, "<< /Type /Pages /Count 1 /Kids [3 0 R] >>")
	addObj(3, "<< /Type /Page /Parent 2 0 R /Contents 4 0 R >>")
	addObj(4, "<< /Length 9223372036854775807 >>\nstream\nBT (x) Tj ET\n")
	xrefOff := buf.Len()
	buf.WriteString("xref\n0 5\n0000000000 65535 f \n")
	for i := 1; i <= 4; i++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[i])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size 5 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", xrefOff)
	return buf.Bytes()
}

func buildCyclicObjStmFilterPDF(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.5\n")
	offsets := map[int]int{}
	offsets[2] = buf.Len()
	buf.WriteString("2 0 obj\n<< /Type /ObjStm /N 1 /First 4 /Filter 1 0 R /Length 4 >>\nstream\n1 0 \nendstream\nendobj\n")

	xrefOff := buf.Len()
	offsets[3] = xrefOff
	var rawXRef bytes.Buffer
	writeEntry := func(typ byte, f1 uint32, f2 uint16) {
		var row [7]byte
		row[0] = typ
		binary.BigEndian.PutUint32(row[1:5], f1)
		binary.BigEndian.PutUint16(row[5:7], f2)
		rawXRef.Write(row[:])
	}
	writeEntry(0, 0, 65535)
	writeEntry(2, 2, 0)
	writeEntry(1, uint32(offsets[2]), 0)
	writeEntry(1, uint32(offsets[3]), 0)
	fmt.Fprintf(&buf, "3 0 obj\n<< /Type /XRef /Size 4 /W [1 4 2] /Root 1 0 R /Length %d >>\nstream\n", rawXRef.Len())
	buf.Write(rawXRef.Bytes())
	buf.WriteString("\nendstream\nendobj\n")
	fmt.Fprintf(&buf, "startxref\n%d\n%%%%EOF\n", xrefOff)
	return buf.Bytes()
}
