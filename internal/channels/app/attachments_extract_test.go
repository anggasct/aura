package appchannel_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/appdevice"
)

func TestAttachmentUploadAutoExtractsDocumentsAndSkipsBinaries(t *testing.T) {
	ctx := t.Context()
	rig := newTestRig(t)
	_, cred, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})
	sessionID := "main/app/abcdefghijklmnopqrstuvwxyz"

	decodePartText := func(t *testing.T, raw json.RawMessage) string {
		t.Helper()
		var p struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatalf("decode part json: %v", err)
		}
		return p.Text
	}

	upload := func(key, filename, contentType string, body []byte) appdevice.AttachmentUpload {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, rig.server.URL+"/v1/app/attachments", bytes.NewReader(body))
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+cred)
		req.Header.Set("X-Aura-Session", sessionID)
		req.Header.Set("X-Aura-Upload-Key", key)
		req.Header.Set("X-Aura-Filename", filename)
		req.Header.Set("Content-Type", contentType)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("upload %s: %v", filename, err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("upload %s status=%d body=%s", filename, resp.StatusCode, string(raw))
		}
		var out appdevice.AttachmentUpload
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("decode upload %s: %v", filename, err)
		}
		return out
	}

	t.Run("txt", func(t *testing.T) {
		body := []byte("hello from plain text file")
		rec := upload("att-txt", "notes.txt", "text/plain", body)
		text := decodePartText(t, rec.PartJSON)
		wantHeader := fmt.Sprintf("[attached file: notes.txt (text/plain, %d bytes) artifact_id=%s]", len(body), rec.PrimaryArtifactID)
		if !strings.HasPrefix(text, wantHeader+"\n\n--- extracted_content ---\n") {
			t.Fatalf("txt part.Text = %q", text)
		}
		if !strings.Contains(text, "hello from plain text file") || !strings.HasSuffix(text, "\n--- end_extracted_content ---") {
			t.Fatalf("txt part.Text missing body/footer: %q", text)
		}
	})

	t.Run("csv", func(t *testing.T) {
		body := []byte("Item,Qty\nApples,12\n")
		rec := upload("att-csv", "order.csv", "text/csv", body)
		text := decodePartText(t, rec.PartJSON)
		if !strings.Contains(text, "| Apples | 12 |") {
			t.Fatalf("csv part.Text = %q", text)
		}
	})

	t.Run("pdf", func(t *testing.T) {
		body := buildTestPDF(t, "Invoice Total 9900")
		rec := upload("att-pdf", "invoice.pdf", "application/pdf", body)
		text := decodePartText(t, rec.PartJSON)
		if !strings.Contains(text, "Invoice Total 9900") {
			t.Fatalf("pdf part.Text = %q", text)
		}
	})

	t.Run("docx", func(t *testing.T) {
		body := buildTestDOCX(t, "Contract Summary", "Effective immediately.")
		rec := upload("att-docx", "contract.docx", "application/vnd.openxmlformats-officedocument.wordprocessingml.document", body)
		text := decodePartText(t, rec.PartJSON)
		if !strings.Contains(text, "# Contract Summary") || !strings.Contains(text, "Effective immediately.") {
			t.Fatalf("docx part.Text = %q", text)
		}
	})

	t.Run("xlsx", func(t *testing.T) {
		body := buildTestXLSX(t)
		rec := upload("att-xlsx", "q4.xlsx", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", body)
		text := decodePartText(t, rec.PartJSON)
		if !strings.Contains(text, "## Forecast") || !strings.Contains(text, "| Revenue | 500 |") {
			t.Fatalf("xlsx part.Text = %q", text)
		}
	})

	t.Run("large utf8 text truncated without splitting rune", func(t *testing.T) {
		body := []byte(strings.Repeat("é", 12000))
		rec := upload("att-large", "big.txt", "text/plain", body)
		text := decodePartText(t, rec.PartJSON)
		if !utf8.ValidString(text) {
			t.Fatalf("truncated preview split a UTF-8 rune")
		}
		wantNotice := fmt.Sprintf("[truncated: showing 20000 of %d bytes; use aura_attachments_read with artifact_id=%s to read more]", len(body), rec.PrimaryArtifactID)
		if !strings.Contains(text, wantNotice) {
			t.Fatalf("missing truncation notice %q in:\n%s", wantNotice, text[len(text)-200:])
		}
	})

	t.Run("opaque binary succeeds with header only", func(t *testing.T) {
		body := []byte{'P', 'K', 0x03, 0x04, 0x00, 0x01, 0x02, 0xFF}
		rec := upload("att-bin", "bundle.zip", "application/zip", body)
		text := decodePartText(t, rec.PartJSON)
		want := fmt.Sprintf("[attached file: bundle.zip (application/zip, %d bytes) artifact_id=%s]", len(body), rec.PrimaryArtifactID)
		if text != want {
			t.Fatalf("binary part.Text = %q, want %q", text, want)
		}
	})
}

func buildTestPDF(t *testing.T, text string) []byte {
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

func buildTestZip(t *testing.T, files map[string]string) []byte {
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

func buildTestDOCX(t *testing.T, heading, body string) []byte {
	t.Helper()
	docXML := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:body>
    <w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>%s</w:t></w:r></w:p>
    <w:p><w:r><w:t>%s</w:t></w:r></w:p>
  </w:body>
</w:document>`, heading, body)
	return buildTestZip(t, map[string]string{"word/document.xml": docXML})
}

func buildTestXLSX(t *testing.T) []byte {
	t.Helper()
	return buildTestZip(t, map[string]string{
		"xl/workbook.xml": `<?xml version="1.0" encoding="UTF-8"?>
<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
  <sheets><sheet name="Forecast" sheetId="1" r:id="rId1"/></sheets>
</workbook>`,
		"xl/_rels/workbook.xml.rels": `<?xml version="1.0" encoding="UTF-8"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Target="worksheets/sheet1.xml"/>
</Relationships>`,
		"xl/worksheets/sheet1.xml": `<?xml version="1.0" encoding="UTF-8"?>
<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">
  <sheetData>
    <row r="1"><c r="A1" t="inlineStr"><is><t>Metric</t></is></c><c r="B1" t="inlineStr"><is><t>Amount</t></is></c></row>
    <row r="2"><c r="A2" t="inlineStr"><is><t>Revenue</t></is></c><c r="B2" t="n"><v>500</v></c></row>
  </sheetData>
</worksheet>`,
	})
}
