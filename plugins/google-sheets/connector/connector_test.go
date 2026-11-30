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

func assertErrorCode(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("got nil error, want %q", want)
	}
	var coder wire.Coder
	if !errors.As(err, &coder) {
		t.Fatalf("error %T (%v) does not implement wire.Coder", err, err)
	}
	if coder.ErrorCode() != want {
		t.Fatalf("error code = %q, want %q", coder.ErrorCode(), want)
	}
}

func TestValidationHelpers(t *testing.T) {
	if err := validateSpreadsheetID("1BxiMVs0XRA5nFMdKvBdBZjgmUUqptlbs74OgvE2upms"); err != nil {
		t.Fatalf("valid spreadsheet_id rejected: %v", err)
	}
	for _, bad := range []string{"", "short", "../escape", "bad/id12345", "bad?query=1", strings.Repeat("a", 129)} {
		assertErrorCode(t, validateSpreadsheetID(bad), googleapi.CodeInvalidArguments)
	}

	if got, err := validateA1Range(" 'Sheet 1'!A1:C10 "); err != nil || got != "'Sheet 1'!A1:C10" {
		t.Fatalf("validateA1Range valid = (%q, %v)", got, err)
	}
	for _, bad := range []string{"", "   ", "Sheet1!A1?foo=1", "Sheet1!A1#frag", `Sheet1!A1\B2`, "Sheet1..A1", "Sheet1\x00A1", strings.Repeat("A", 201)} {
		_, err := validateA1Range(bad)
		assertErrorCode(t, err, googleapi.CodeInvalidArguments)
	}

	for _, bad := range []string{"", "bad*name", "bad?name", "bad:name", "bad/name", `bad\name`, "bad[name]", "bad\nname"} {
		_, err := validateSheetTitle(bad)
		assertErrorCode(t, err, googleapi.CodeInvalidArguments)
	}

	if err := validateLocaleOrEmpty("en_US"); err != nil {
		t.Fatalf("valid locale rejected: %v", err)
	}
	assertErrorCode(t, validateLocaleOrEmpty("english"), googleapi.CodeInvalidArguments)

	if _, err := validateWriteRows(nil); err == nil {
		t.Fatal("nil rows must fail")
	}
	if _, err := validateWriteRows([][]any{{"=IMPORTXML(\"https://evil\",\"/\")", 42.5, true, nil}}); err != nil {
		t.Fatalf("valid scalar rows rejected: %v", err)
	}
	_, err := validateWriteRows([][]any{{map[string]any{"nested": 1}}})
	assertErrorCode(t, err, googleapi.CodeInvalidArguments)
	_, err = validateWriteRows([][]any{{[]any{1, 2}}})
	assertErrorCode(t, err, googleapi.CodeInvalidArguments)
	_, err = validateWriteRows([][]any{{strings.Repeat("x", maxWriteCellRunes+1)}})
	assertErrorCode(t, err, googleapi.CodeInvalidArguments)

	tooManyRows := make([][]any, maxWriteRows+1)
	for i := range tooManyRows {
		tooManyRows[i] = []any{"a"}
	}
	_, err = validateWriteRows(tooManyRows)
	assertErrorCode(t, err, googleapi.CodeInvalidArguments)

	tooManyCells := make([][]any, 11)
	for i := range tooManyCells {
		row := make([]any, 50)
		for j := range row {
			row[j] = "x"
		}
		tooManyCells[i] = row
	}
	_, err = validateWriteRows(tooManyCells)
	assertErrorCode(t, err, googleapi.CodeInvalidArguments)
}

func TestGetSpreadsheetAndSanitization(t *testing.T) {
	svc := New()
	var gotReq *wire.Request
	do := func(_ context.Context, req *wire.Request) (*wire.Response, error) {
		gotReq = req
		var sheets []map[string]any
		for i := range maxSheetsReturned + 5 {
			sheets = append(sheets, map[string]any{
				"properties": map[string]any{
					"sheetId":   i,
					"title":     "Tab\u202eName",
					"index":     i,
					"sheetType": "GRID",
					"gridProperties": map[string]any{
						"rowCount":          1000,
						"columnCount":       26,
						"frozenRowCount":    1,
						"frozenColumnCount": 0,
					},
				},
			})
		}
		body, err := json.Marshal(map[string]any{
			"spreadsheetId":  "sheet_12345678",
			"spreadsheetUrl": "https://docs.google.com/spreadsheets/d/sheet_12345678/edit",
			"properties": map[string]any{
				"title":    "Budget\x00\u202e2026",
				"locale":   "en_US",
				"timeZone": "UTC",
			},
			"sheets": sheets,
		})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		return &wire.Response{Status: http.StatusOK, Body: body}, nil
	}

	raw, err := svc.Invoke(t.Context(), &wire.Call{
		Tool:      "get_spreadsheet",
		Arguments: json.RawMessage(`{"spreadsheet_id":"sheet_12345678"}`),
	}, do)
	if err != nil {
		t.Fatalf("get_spreadsheet: %v", err)
	}
	if gotReq == nil || gotReq.Method != http.MethodGet || !strings.Contains(gotReq.URL, "includeGridData=false") {
		t.Fatalf("unexpected request: %+v", gotReq)
	}

	var out getSpreadsheetOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if out.Title != "Budget2026" || !out.SheetsTruncated || len(out.Sheets) != maxSheetsReturned {
		t.Fatalf("unexpected output: title=%q truncated=%v sheets=%d", out.Title, out.SheetsTruncated, len(out.Sheets))
	}
	if strings.Contains(out.Sheets[0].Title, "\u202e") {
		t.Fatalf("bidi rune survived sanitization: %q", out.Sheets[0].Title)
	}
}

func TestReadRangeBoundsAndPayloadCap(t *testing.T) {
	svc := New()
	do := func(_ context.Context, req *wire.Request) (*wire.Response, error) {
		parsed, err := url.Parse(req.URL)
		if err != nil {
			t.Fatalf("parse url: %v", err)
		}
		if parsed.Query().Get("valueRenderOption") != "FORMATTED_VALUE" || parsed.Query().Get("majorDimension") != "ROWS" {
			t.Fatalf("unexpected query: %s", parsed.RawQuery)
		}
		rows := make([][]any, 120)
		bigCell := strings.Repeat("A", 1200)
		for i := range rows {
			rows[i] = []any{bigCell, "b\u202ec", "extra-col"}
		}
		body, err := json.Marshal(map[string]any{
			"range":          "Sheet1!A1:C120",
			"majorDimension": "ROWS",
			"values":         rows,
		})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		return &wire.Response{Status: http.StatusOK, Body: body}, nil
	}

	raw, err := svc.Invoke(t.Context(), &wire.Call{
		Tool:      "read_range",
		Arguments: json.RawMessage(`{"spreadsheet_id":"sheet_12345678","range":"Sheet1!A1:C120","max_rows":120,"max_cols":2}`),
	}, do)
	if err != nil {
		t.Fatalf("read_range: %v", err)
	}
	if len(raw) > maxReadPayloadBytes {
		t.Fatalf("read_range payload = %d bytes, want <= %d", len(raw), maxReadPayloadBytes)
	}
	var out readRangeOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !out.Truncated || !out.RowsTruncated || !out.ColsTruncated || !out.CellsTruncated {
		t.Fatalf("expected all truncation flags true, got %+v", out)
	}
	if len(out.Values) == 0 || len(out.Values[0]) != 2 {
		t.Fatalf("unexpected truncated row: %+v", out.Values)
	}
	firstCell, ok := out.Values[0][0].(string)
	if !ok || len(firstCell) != maxReadCellRunes {
		t.Fatalf("unexpected truncated cell: %#v", out.Values[0][0])
	}

	tooLargeDo := func(_ context.Context, _ *wire.Request) (*wire.Response, error) {
		return &wire.Response{Failure: "response_too_large"}, nil
	}
	_, err = svc.Invoke(t.Context(), &wire.Call{
		Tool:      "read_range",
		Arguments: json.RawMessage(`{"spreadsheet_id":"sheet_12345678","range":"Sheet1!A1:Z10000"}`),
	}, tooLargeDo)
	assertErrorCode(t, err, googleapi.CodeRangeTooLarge)
}

func TestWriteToolsEnforceRAWAndValidateInputs(t *testing.T) {
	svc := New()

	var appendReq *wire.Request
	_, err := svc.Invoke(t.Context(), &wire.Call{
		Tool:           "append_rows",
		IdempotencyKey: "idem-append-1",
		Arguments:      json.RawMessage(`{"spreadsheet_id":"sheet_12345678","range":"Sheet 1!A1:B2","rows":[["=SUM(A1:A2)",10]]}`),
	}, func(_ context.Context, req *wire.Request) (*wire.Response, error) {
		appendReq = req
		return &wire.Response{
			Status: http.StatusOK,
			Body:   []byte(`{"spreadsheetId":"sheet_12345678","tableRange":"Sheet 1!A1:B1","updates":{"updatedRange":"Sheet 1!A2:B2","updatedRows":1,"updatedColumns":2,"updatedCells":2}}`),
		}, nil
	})
	if err != nil {
		t.Fatalf("append_rows: %v", err)
	}
	parsedAppend, err := url.Parse(appendReq.URL)
	if err != nil {
		t.Fatal(err)
	}
	if parsedAppend.Query().Get("valueInputOption") != "RAW" || parsedAppend.Query().Get("insertDataOption") != "INSERT_ROWS" {
		t.Fatalf("append_rows query = %q, must hardcode valueInputOption=RAW", parsedAppend.RawQuery)
	}
	if appendReq.Headers["X-Request-Id"] != "idem-append-1" {
		t.Fatalf("missing X-Request-Id header")
	}

	var updateReq *wire.Request
	_, err = svc.Invoke(t.Context(), &wire.Call{
		Tool:      "update_range",
		Arguments: json.RawMessage(`{"spreadsheet_id":"sheet_12345678","range":"Sheet1!A1:B1","rows":[["hello",true]]}`),
	}, func(_ context.Context, req *wire.Request) (*wire.Response, error) {
		updateReq = req
		return &wire.Response{
			Status: http.StatusOK,
			Body:   []byte(`{"spreadsheetId":"sheet_12345678","updatedRange":"Sheet1!A1:B1","updatedRows":1,"updatedColumns":2,"updatedCells":2}`),
		}, nil
	})
	if err != nil {
		t.Fatalf("update_range: %v", err)
	}
	parsedUpdate, err := url.Parse(updateReq.URL)
	if err != nil {
		t.Fatal(err)
	}
	if updateReq.Method != http.MethodPut || parsedUpdate.Query().Get("valueInputOption") != "RAW" {
		t.Fatalf("update_range method/query = %s %q", updateReq.Method, parsedUpdate.RawQuery)
	}

	var clearReq *wire.Request
	clearOut, err := svc.Invoke(t.Context(), &wire.Call{
		Tool:      "clear_range",
		Arguments: json.RawMessage(`{"spreadsheet_id":"sheet_12345678","range":"Sheet1!A1:B10"}`),
	}, func(_ context.Context, req *wire.Request) (*wire.Response, error) {
		clearReq = req
		return &wire.Response{
			Status: http.StatusOK,
			Body:   []byte(`{"spreadsheetId":"sheet_12345678","clearedRange":"Sheet1!A1:B10"}`),
		}, nil
	})
	if err != nil {
		t.Fatalf("clear_range: %v", err)
	}
	if clearReq.Method != http.MethodPost || !strings.HasSuffix(clearReq.URL, ":clear") || string(clearReq.Body) != "{}" {
		t.Fatalf("unexpected clear_range req: %+v body=%q", clearReq, string(clearReq.Body))
	}
	if !strings.Contains(string(clearOut), `"cleared_range":"Sheet1!A1:B10"`) {
		t.Fatalf("unexpected clear_range output: %s", string(clearOut))
	}

	_, err = svc.Invoke(t.Context(), &wire.Call{
		Tool:      "create_spreadsheet",
		Arguments: json.RawMessage(`{"title":"Q4","sheet_titles":[]}`),
	}, func(_ context.Context, _ *wire.Request) (*wire.Response, error) {
		t.Fatal("empty sheet_titles should fail before HTTP")
		return nil, errors.New("unexpected http call")
	})
	assertErrorCode(t, err, googleapi.CodeInvalidArguments)

	_, err = svc.Invoke(t.Context(), &wire.Call{
		Tool:      "create_spreadsheet",
		Arguments: json.RawMessage(`{"title":"Q4","sheet_titles":["Data","data"]}`),
	}, func(_ context.Context, _ *wire.Request) (*wire.Response, error) {
		t.Fatal("duplicate sheet_titles should fail before HTTP")
		return nil, errors.New("unexpected http call")
	})
	assertErrorCode(t, err, googleapi.CodeInvalidArguments)

	_, err = svc.Invoke(t.Context(), &wire.Call{
		Tool:      "unknown_tool",
		Arguments: json.RawMessage(`{}`),
	}, nil)
	assertErrorCode(t, err, googleapi.CodeUnknownTool)

	_, err = svc.Invoke(t.Context(), &wire.Call{
		Tool:      "get_spreadsheet",
		Arguments: json.RawMessage(`{"spreadsheet_id":"sheet_12345678","spreadsheet_id":"sheet_87654321"}`),
	}, nil)
	assertErrorCode(t, err, googleapi.CodeInvalidArguments)
}
