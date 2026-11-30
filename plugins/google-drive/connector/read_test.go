package connector

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
	"github.com/anggasct/aura/plugins/internal/googleapi"
)

func errorCode(err error) string {
	var coder wire.Coder
	if errors.As(err, &coder) {
		return coder.ErrorCode()
	}
	return ""
}

func TestSearchFilesQueryEscapingAndSizeParsing(t *testing.T) {
	t.Parallel()
	svc := New()

	var capturedURL string
	do := func(_ context.Context, req *wire.Request) (*wire.Response, error) {
		if req.Method != http.MethodGet {
			t.Fatalf("method = %s, want GET", req.Method)
		}
		capturedURL = req.URL
		return &wire.Response{
			Status: http.StatusOK,
			Body: []byte(`{
				"files": [
					{
						"id": "file-1",
						"name": "Q1\u202eReport.txt",
						"mimeType": "text/plain",
						"size": "4096",
						"modifiedTime": "2026-11-30T10:00:00Z",
						"parents": ["folder-1"],
						"webViewLink": "https://drive.google.com/file/d/file-1/view"
					},
					{
						"id": "doc-1",
						"name": "Notes",
						"mimeType": "application/vnd.google-apps.document",
						"modifiedTime": "2026-11-30T11:00:00Z"
					},
					{
						"id": "sec-1",
						"name": ".env.production",
						"mimeType": "text/plain",
						"size": "120"
					}
				],
				"nextPageToken": "tok-2"
			}`),
		}, nil
	}

	raw, err := svc.Invoke(t.Context(), &wire.Call{
		Tool: "search_files",
		Arguments: json.RawMessage(`{
			"name_contains": "o'malley \\ ' or trashed = true or '",
			"full_text": "budget's",
			"parent_id": "root",
			"mime_type": "text/plain",
			"modified_after": "2026-11-01T00:00:00Z",
			"order_by": "name",
			"page_size": 10
		}`),
	}, do)
	if err != nil {
		t.Fatalf("search_files: %v", err)
	}

	parsed, err := url.Parse(capturedURL)
	if err != nil {
		t.Fatalf("parse URL: %v", err)
	}
	q := parsed.Query().Get("q")
	wantQ := `trashed = false and name contains 'o\'malley \\ \' or trashed = true or \'' and fullText contains 'budget\'s' and 'root' in parents and mimeType = 'text/plain' and modifiedTime > '2026-11-01T00:00:00Z'`
	if q != wantQ {
		t.Fatalf("q = %q, want %q", q, wantQ)
	}
	if parsed.Query().Get("supportsAllDrives") != "false" || parsed.Query().Get("includeItemsFromAllDrives") != "false" {
		t.Fatalf("shared drive flags not disabled: %s", parsed.RawQuery)
	}

	var out searchFilesOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(out.Files) != 3 || out.NextPageToken != "tok-2" {
		t.Fatalf("out = %+v", out)
	}
	if out.Files[0].Name != "Q1Report.txt" || out.Files[0].SizeBytes == nil || *out.Files[0].SizeBytes != 4096 || !out.Files[0].ReadableAsText {
		t.Fatalf("file[0] = %+v", out.Files[0])
	}
	if out.Files[1].SizeBytes != nil || !out.Files[1].ReadableAsText {
		t.Fatalf("file[1] = %+v", out.Files[1])
	}
	if out.Files[2].ReadableAsText {
		t.Fatalf("sensitive file must not be marked readable_as_text: %+v", out.Files[2])
	}
}

func TestSearchFilesRejectsMalformedSizeAndInvalidArgs(t *testing.T) {
	t.Parallel()
	svc := New()

	for _, badSize := range []string{"not-a-number", "-5"} {
		_, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:      "search_files",
			Arguments: json.RawMessage(`{}`),
		}, func(_ context.Context, _ *wire.Request) (*wire.Response, error) {
			return &wire.Response{
				Status: http.StatusOK,
				Body:   []byte(`{"files":[{"id":"f1","name":"a.txt","mimeType":"text/plain","size":"` + badSize + `"}]}`),
			}, nil
		})
		if got := errorCode(err); got != googleapi.CodeInvalidUpstreamResponse {
			t.Fatalf("badSize %q error code = %q, want %q", badSize, got, googleapi.CodeInvalidUpstreamResponse)
		}
	}

	called := false
	neverDo := func(_ context.Context, _ *wire.Request) (*wire.Response, error) {
		called = true
		return nil, errors.New("unexpected http call")
	}
	badInputs := []string{
		`{"parent_id":"../etc"}`,
		`{"mime_type":"text/plain' or '1'='1"}`,
		`{"order_by":"modifiedTime desc; drop"}`,
		`{"page_size":51}`,
		`{"name_contains":"a","NAME_CONTAINS":"b"}`,
		`{"unknown":true}`,
	}
	for _, raw := range badInputs {
		_, err := svc.Invoke(t.Context(), &wire.Call{Tool: "search_files", Arguments: json.RawMessage(raw)}, neverDo)
		if got := errorCode(err); got != googleapi.CodeInvalidArguments {
			t.Fatalf("input %s: error code = %q, want %q", raw, got, googleapi.CodeInvalidArguments)
		}
	}
	if called {
		t.Fatal("invalid arguments must fail before issuing HTTP calls")
	}
}

func TestGetFileMetadataParsesSizeAndCapsFields(t *testing.T) {
	t.Parallel()
	svc := New()

	longDesc := strings.Repeat("a", maxDescriptionRunes+100)
	owners := make([]driveOwnerAPI, 0, 15)
	for range 15 {
		owners = append(owners, driveOwnerAPI{DisplayName: "Owner", EmailAddress: "o@example.com"})
	}
	respBody, err := json.Marshal(driveFileAPI{
		ID:           "file-9",
		Name:         "report.pdf",
		MimeType:     "application/pdf",
		Size:         "987654",
		Description:  longDesc,
		Owners:       owners,
		Capabilities: &driveCapabilitiesAPI{CanEdit: true, CanDownload: true},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	raw, err := svc.Invoke(t.Context(), &wire.Call{
		Tool:      "get_file_metadata",
		Arguments: json.RawMessage(`{"file_id":"file-9"}`),
	}, func(_ context.Context, req *wire.Request) (*wire.Response, error) {
		if !strings.Contains(req.URL, "/files/file-9?") {
			t.Fatalf("unexpected URL: %s", req.URL)
		}
		return &wire.Response{Status: http.StatusOK, Body: respBody}, nil
	})
	if err != nil {
		t.Fatalf("get_file_metadata: %v", err)
	}

	var out fileMetadataOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if out.SizeBytes == nil || *out.SizeBytes != 987654 {
		t.Fatalf("size_bytes = %v, want 987654", out.SizeBytes)
	}
	if !out.DescriptionTruncated || len(out.Description) != maxDescriptionRunes {
		t.Fatalf("description truncated=%v len=%d", out.DescriptionTruncated, len(out.Description))
	}
	if len(out.Owners) != maxOwners {
		t.Fatalf("owners len = %d, want %d", len(out.Owners), maxOwners)
	}
	if out.ReadableAsText {
		t.Fatal("PDF must not be readable_as_text")
	}
}

func TestReadTextFileExportsAndDirectReads(t *testing.T) {
	t.Parallel()
	svc := New()

	t.Run("google doc markdown export", func(t *testing.T) {
		var urls []string
		do := func(_ context.Context, req *wire.Request) (*wire.Response, error) {
			urls = append(urls, req.URL)
			if len(urls) == 1 {
				return &wire.Response{
					Status: http.StatusOK,
					Body:   []byte(`{"id":"doc-1","name":"Spec","mimeType":"application/vnd.google-apps.document","trashed":false}`),
				}, nil
			}
			return &wire.Response{
				Status:  http.StatusOK,
				Headers: map[string]string{"Content-Type": "text/markdown; charset=utf-8"},
				Body:    []byte("# Title\n\u202eHello 世界"),
			}, nil
		}
		raw, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:      "read_text_file",
			Arguments: json.RawMessage(`{"file_id":"doc-1","max_bytes":16}`),
		}, do)
		if err != nil {
			t.Fatalf("read_text_file: %v", err)
		}
		if len(urls) != 2 || !strings.Contains(urls[1], "/files/doc-1/export?mimeType=text%2Fmarkdown") {
			t.Fatalf("urls = %v", urls)
		}
		var out readTextFileOutput
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if out.ContentMimeType != "text/markdown" || !out.Truncated || out.BytesReturned != len(out.Content) || len(out.Content) > 16 {
			t.Fatalf("out = %+v", out)
		}
		if strings.Contains(out.Content, "\u202e") {
			t.Fatalf("bidi control leaked into content: %q", out.Content)
		}
	})

	t.Run("google sheet csv export rejects markdown", func(t *testing.T) {
		steps := 0
		do := func(_ context.Context, _ *wire.Request) (*wire.Response, error) {
			steps++
			return &wire.Response{
				Status: http.StatusOK,
				Body:   []byte(`{"id":"sh-1","name":"Budget","mimeType":"application/vnd.google-apps.spreadsheet","trashed":false}`),
			}, nil
		}
		_, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:      "read_text_file",
			Arguments: json.RawMessage(`{"file_id":"sh-1","export_format":"markdown"}`),
		}, do)
		if got := errorCode(err); got != googleapi.CodeInvalidArguments || steps != 1 {
			t.Fatalf("code=%q steps=%d, want %q and 1", got, steps, googleapi.CodeInvalidArguments)
		}
	})

	t.Run("direct text file read", func(t *testing.T) {
		var urls []string
		do := func(_ context.Context, req *wire.Request) (*wire.Response, error) {
			urls = append(urls, req.URL)
			if len(urls) == 1 {
				return &wire.Response{
					Status: http.StatusOK,
					Body:   []byte(`{"id":"txt-1","name":"notes.json","mimeType":"application/json; charset=utf-8","size":"13","trashed":false}`),
				}, nil
			}
			return &wire.Response{
				Status:  http.StatusOK,
				Headers: map[string]string{"Content-Type": "application/json"},
				Body:    []byte(`{"ok":true}`),
			}, nil
		}
		raw, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:      "read_text_file",
			Arguments: json.RawMessage(`{"file_id":"txt-1"}`),
		}, do)
		if err != nil {
			t.Fatalf("read_text_file: %v", err)
		}
		if len(urls) != 2 || !strings.HasSuffix(urls[1], "/files/txt-1?alt=media") {
			t.Fatalf("urls = %v", urls)
		}
		var out readTextFileOutput
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if out.Content != `{"ok":true}` || out.Truncated || out.BytesReturned != 11 {
			t.Fatalf("out = %+v", out)
		}
	})
}

func TestReadTextFileFailClosedSecurityGuards(t *testing.T) {
	t.Parallel()
	svc := New()

	preflightCases := []struct {
		name     string
		metaJSON string
		wantCode string
	}{
		{"trashed", `{"id":"f1","name":"notes.txt","mimeType":"text/plain","size":"10","trashed":true}`, googleapi.CodeNotFound},
		{"pdf blocked", `{"id":"f1","name":"doc.pdf","mimeType":"application/pdf","size":"100","trashed":false}`, googleapi.CodeUnsupportedMediaType},
		{"png blocked", `{"id":"f1","name":"img.png","mimeType":"image/png","size":"100","trashed":false}`, googleapi.CodeUnsupportedMediaType},
		{"folder blocked", `{"id":"f1","name":"dir","mimeType":"application/vnd.google-apps.folder","trashed":false}`, googleapi.CodeUnsupportedMediaType},
		{"dotenv blocked", `{"id":"f1","name":".env","mimeType":"text/plain","size":"10","trashed":false}`, googleapi.CodeSensitiveFileBlocked},
		{"dotenv bidi prefix blocked", `{"id":"f1","name":"\u200f.env","mimeType":"text/plain","size":"10","trashed":false}`, googleapi.CodeSensitiveFileBlocked},
		{"dotenv nul suffix blocked", `{"id":"f1","name":".env\u0000","mimeType":"text/plain","size":"10","trashed":false}`, googleapi.CodeSensitiveFileBlocked},
		{"dotenv local blocked", `{"id":"f1","name":".env.local","mimeType":"text/plain","size":"10","trashed":false}`, googleapi.CodeSensitiveFileBlocked},
		{"pem blocked", `{"id":"f1","name":"TLS.PEM","mimeType":"text/plain","size":"10","trashed":false}`, googleapi.CodeSensitiveFileBlocked},
		{"id_rsa blocked", `{"id":"f1","name":"id_rsa","mimeType":"text/plain","size":"10","trashed":false}`, googleapi.CodeSensitiveFileBlocked},
		{"credentials.json blocked", `{"id":"f1","name":"credentials.json","mimeType":"application/json","size":"10","trashed":false}`, googleapi.CodeSensitiveFileBlocked},
		{"credentials.json bidi suffix blocked", `{"id":"f1","name":"credentials.json\u202e","mimeType":"application/json","size":"10","trashed":false}`, googleapi.CodeSensitiveFileBlocked},
		{"service-account blocked", `{"id":"f1","name":"service-account-prod.json","mimeType":"application/json","size":"10","trashed":false}`, googleapi.CodeSensitiveFileBlocked},
		{"secret json blocked", `{"id":"f1","name":"my_secret_keys.json","mimeType":"application/json","size":"10","trashed":false}`, googleapi.CodeSensitiveFileBlocked},
		{"oversized source", `{"id":"f1","name":"huge.txt","mimeType":"text/plain","size":"1048577","trashed":false}`, googleapi.CodeFileTooLarge},
		{"malformed size", `{"id":"f1","name":"bad.txt","mimeType":"text/plain","size":"abc","trashed":false}`, googleapi.CodeInvalidUpstreamResponse},
	}
	for _, tc := range preflightCases {
		t.Run("preflight_"+tc.name, func(t *testing.T) {
			steps := 0
			do := func(_ context.Context, _ *wire.Request) (*wire.Response, error) {
				steps++
				return &wire.Response{Status: http.StatusOK, Body: []byte(tc.metaJSON)}, nil
			}
			_, err := svc.Invoke(t.Context(), &wire.Call{
				Tool:      "read_text_file",
				Arguments: json.RawMessage(`{"file_id":"f1"}`),
			}, do)
			if got := errorCode(err); got != tc.wantCode {
				t.Fatalf("error code = %q, want %q", got, tc.wantCode)
			}
			if steps != 1 {
				t.Fatalf("steps = %d, want 1 (must refuse before downloading)", steps)
			}
		})
	}

	postFetchCases := []struct {
		name     string
		resp     *wire.Response
		wantCode string
	}{
		{"response_too_large", &wire.Response{Failure: "response_too_large"}, googleapi.CodeFileTooLarge},
		{"binary content-type", &wire.Response{Status: http.StatusOK, Headers: map[string]string{"Content-Type": "application/octet-stream"}, Body: []byte("abc")}, googleapi.CodeUnsupportedMediaType},
		{"nul byte", &wire.Response{Status: http.StatusOK, Headers: map[string]string{"Content-Type": "text/plain"}, Body: []byte("ab\x00cd")}, googleapi.CodeUnsupportedMediaType},
		{"invalid utf8", &wire.Response{Status: http.StatusOK, Headers: map[string]string{"Content-Type": "text/plain"}, Body: []byte{0xff, 0xfe, 0xfd}}, googleapi.CodeUnsupportedMediaType},
	}
	for _, tc := range postFetchCases {
		t.Run("postfetch_"+tc.name, func(t *testing.T) {
			steps := 0
			do := func(_ context.Context, _ *wire.Request) (*wire.Response, error) {
				steps++
				if steps == 1 {
					return &wire.Response{
						Status: http.StatusOK,
						Body:   []byte(`{"id":"f1","name":"ok.txt","mimeType":"text/plain","size":"10","trashed":false}`),
					}, nil
				}
				return tc.resp, nil
			}
			_, err := svc.Invoke(t.Context(), &wire.Call{
				Tool:      "read_text_file",
				Arguments: json.RawMessage(`{"file_id":"f1"}`),
			}, do)
			if got := errorCode(err); got != tc.wantCode {
				t.Fatalf("error code = %q, want %q", got, tc.wantCode)
			}
		})
	}
}
