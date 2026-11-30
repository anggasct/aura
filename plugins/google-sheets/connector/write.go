package connector

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
	"github.com/anggasct/aura/plugins/internal/googleapi"
)

type createSpreadsheetArgs struct {
	Title       string   `json:"title"`
	SheetTitles []string `json:"sheet_titles"`
	Locale      string   `json:"locale"`
	TimeZone    string   `json:"time_zone"`
}

type createdSheetInfo struct {
	SheetID int    `json:"sheet_id"`
	Title   string `json:"title"`
}

type createSpreadsheetOutput struct {
	SpreadsheetID string             `json:"spreadsheet_id"`
	Title         string             `json:"title"`
	URL           string             `json:"url"`
	Sheets        []createdSheetInfo `json:"sheets"`
}

func (s *Service) createSpreadsheet(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args createSpreadsheetArgs
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	title, err := validateTitle(args.Title)
	if err != nil {
		return nil, err
	}
	if err := validateLocaleOrEmpty(args.Locale); err != nil {
		return nil, err
	}
	if err := googleapi.ValidateIANAOrEmpty(args.TimeZone); err != nil {
		return nil, err
	}
	if args.SheetTitles != nil && (len(args.SheetTitles) == 0 || len(args.SheetTitles) > maxSheetTitles) {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}

	seen := make(map[string]struct{}, len(args.SheetTitles))
	sheetBodies := make([]map[string]any, 0, len(args.SheetTitles))
	for _, rawTitle := range args.SheetTitles {
		cleanTitle, err := validateSheetTitle(rawTitle)
		if err != nil {
			return nil, err
		}
		key := strings.ToLower(cleanTitle)
		if _, dup := seen[key]; dup {
			return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
		}
		seen[key] = struct{}{}
		sheetBodies = append(sheetBodies, map[string]any{
			"properties": map[string]any{"title": cleanTitle},
		})
	}

	props := map[string]any{"title": title}
	if args.Locale != "" {
		props["locale"] = args.Locale
	}
	if args.TimeZone != "" {
		props["timeZone"] = args.TimeZone
	}
	body := map[string]any{"properties": props}
	if len(sheetBodies) > 0 {
		body["sheets"] = sheetBodies
	}

	var resp apiSpreadsheet
	if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
		Call:   call,
		Method: http.MethodPost,
		URL:    apiBase,
		Body:   body,
	}, &resp); err != nil {
		return nil, err
	}

	sheets := make([]createdSheetInfo, 0, len(resp.Sheets))
	for i := range resp.Sheets {
		p := resp.Sheets[i].Properties
		sheets = append(sheets, createdSheetInfo{
			SheetID: p.SheetID,
			Title:   sanitizeBounded(p.Title, maxSheetTitleRunes),
		})
	}
	return googleapi.MarshalOutput(createSpreadsheetOutput{
		SpreadsheetID: resp.SpreadsheetID,
		Title:         sanitizeBounded(resp.Properties.Title, maxTitleRunes),
		URL:           sanitizeBounded(resp.SpreadsheetURL, maxMetaURLRunes),
		Sheets:        sheets,
	})
}

type writeRowsArgs struct {
	SpreadsheetID string  `json:"spreadsheet_id"`
	Range         string  `json:"range"`
	Rows          [][]any `json:"rows"`
}

type apiAppendResponse struct {
	SpreadsheetID string `json:"spreadsheetId"`
	TableRange    string `json:"tableRange"`
	Updates       struct {
		SpreadsheetID  string `json:"spreadsheetId"`
		UpdatedRange   string `json:"updatedRange"`
		UpdatedRows    int    `json:"updatedRows"`
		UpdatedColumns int    `json:"updatedColumns"`
		UpdatedCells   int    `json:"updatedCells"`
	} `json:"updates"`
}

type appendRowsOutput struct {
	SpreadsheetID  string `json:"spreadsheet_id"`
	TableRange     string `json:"table_range"`
	UpdatedRange   string `json:"updated_range"`
	UpdatedRows    int    `json:"updated_rows"`
	UpdatedColumns int    `json:"updated_columns"`
	UpdatedCells   int    `json:"updated_cells"`
}

func (s *Service) appendRows(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args writeRowsArgs
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	if err := validateSpreadsheetID(args.SpreadsheetID); err != nil {
		return nil, err
	}
	rangeStr, err := validateA1Range(args.Range)
	if err != nil {
		return nil, err
	}
	rows, err := validateWriteRows(args.Rows)
	if err != nil {
		return nil, err
	}

	params := url.Values{}
	params.Set("valueInputOption", "RAW")
	params.Set("insertDataOption", "INSERT_ROWS")
	params.Set("includeValuesInResponse", "false")
	endpoint := apiBase + "/" + url.PathEscape(args.SpreadsheetID) + "/values/" + url.PathEscape(rangeStr) + ":append?" + params.Encode()

	var resp apiAppendResponse
	if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
		Call:   call,
		Method: http.MethodPost,
		URL:    endpoint,
		Body: map[string]any{
			"majorDimension": "ROWS",
			"values":         rows,
		},
	}, &resp); err != nil {
		return nil, err
	}

	spreadsheetID := resp.SpreadsheetID
	if spreadsheetID == "" {
		spreadsheetID = args.SpreadsheetID
	}
	return googleapi.MarshalOutput(appendRowsOutput{
		SpreadsheetID:  spreadsheetID,
		TableRange:     sanitizeBounded(resp.TableRange, maxMetaRangeRunes),
		UpdatedRange:   sanitizeBounded(resp.Updates.UpdatedRange, maxMetaRangeRunes),
		UpdatedRows:    resp.Updates.UpdatedRows,
		UpdatedColumns: resp.Updates.UpdatedColumns,
		UpdatedCells:   resp.Updates.UpdatedCells,
	})
}

type apiUpdateResponse struct {
	SpreadsheetID  string `json:"spreadsheetId"`
	UpdatedRange   string `json:"updatedRange"`
	UpdatedRows    int    `json:"updatedRows"`
	UpdatedColumns int    `json:"updatedColumns"`
	UpdatedCells   int    `json:"updatedCells"`
}

type updateRangeOutput struct {
	SpreadsheetID  string `json:"spreadsheet_id"`
	UpdatedRange   string `json:"updated_range"`
	UpdatedRows    int    `json:"updated_rows"`
	UpdatedColumns int    `json:"updated_columns"`
	UpdatedCells   int    `json:"updated_cells"`
}

func (s *Service) updateRange(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args writeRowsArgs
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	if err := validateSpreadsheetID(args.SpreadsheetID); err != nil {
		return nil, err
	}
	rangeStr, err := validateA1Range(args.Range)
	if err != nil {
		return nil, err
	}
	rows, err := validateWriteRows(args.Rows)
	if err != nil {
		return nil, err
	}

	params := url.Values{}
	params.Set("valueInputOption", "RAW")
	params.Set("includeValuesInResponse", "false")
	endpoint := apiBase + "/" + url.PathEscape(args.SpreadsheetID) + "/values/" + url.PathEscape(rangeStr) + "?" + params.Encode()

	var resp apiUpdateResponse
	if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
		Call:   call,
		Method: http.MethodPut,
		URL:    endpoint,
		Body: map[string]any{
			"majorDimension": "ROWS",
			"values":         rows,
		},
	}, &resp); err != nil {
		return nil, err
	}

	spreadsheetID := resp.SpreadsheetID
	if spreadsheetID == "" {
		spreadsheetID = args.SpreadsheetID
	}
	return googleapi.MarshalOutput(updateRangeOutput{
		SpreadsheetID:  spreadsheetID,
		UpdatedRange:   sanitizeBounded(resp.UpdatedRange, maxMetaRangeRunes),
		UpdatedRows:    resp.UpdatedRows,
		UpdatedColumns: resp.UpdatedColumns,
		UpdatedCells:   resp.UpdatedCells,
	})
}

type clearRangeArgs struct {
	SpreadsheetID string `json:"spreadsheet_id"`
	Range         string `json:"range"`
}

type apiClearResponse struct {
	SpreadsheetID string `json:"spreadsheetId"`
	ClearedRange  string `json:"clearedRange"`
}

type clearRangeOutput struct {
	SpreadsheetID string `json:"spreadsheet_id"`
	ClearedRange  string `json:"cleared_range"`
}

func (s *Service) clearRange(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args clearRangeArgs
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	if err := validateSpreadsheetID(args.SpreadsheetID); err != nil {
		return nil, err
	}
	rangeStr, err := validateA1Range(args.Range)
	if err != nil {
		return nil, err
	}

	endpoint := apiBase + "/" + url.PathEscape(args.SpreadsheetID) + "/values/" + url.PathEscape(rangeStr) + ":clear"

	var resp apiClearResponse
	if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
		Call:   call,
		Method: http.MethodPost,
		URL:    endpoint,
		Body:   map[string]any{},
	}, &resp); err != nil {
		return nil, err
	}

	spreadsheetID := resp.SpreadsheetID
	if spreadsheetID == "" {
		spreadsheetID = args.SpreadsheetID
	}
	return googleapi.MarshalOutput(clearRangeOutput{
		SpreadsheetID: spreadsheetID,
		ClearedRange:  sanitizeBounded(resp.ClearedRange, maxMetaRangeRunes),
	})
}
