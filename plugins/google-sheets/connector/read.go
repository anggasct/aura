package connector

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
	"github.com/anggasct/aura/plugins/internal/googleapi"
)

const (
	maxSheetsReturned     = 100
	defaultReadMaxRows    = 100
	maxReadRows           = 500
	defaultReadMaxCols    = 50
	maxReadCols           = 100
	maxReadCellRunes      = 1024
	maxReadPayloadBytes   = 64 * 1024
	readBudgetHeadroom    = 32
	maxMetaRangeRunes     = 256
	maxMetaURLRunes       = 2048
	maxMetaShortRunes     = 64
	spreadsheetMetaFields = "spreadsheetId,spreadsheetUrl,properties(title,locale,timeZone),sheets(properties(sheetId,title,index,sheetType,gridProperties(rowCount,columnCount,frozenRowCount,frozenColumnCount)))"
)

func sanitizeBounded(s string, maxRunes int) string {
	out, _ := googleapi.TruncateRunes(googleapi.SanitizeText(s), maxRunes)
	return out
}

type getSpreadsheetArgs struct {
	SpreadsheetID string `json:"spreadsheet_id"`
}

type apiSpreadsheet struct {
	SpreadsheetID  string `json:"spreadsheetId"`
	SpreadsheetURL string `json:"spreadsheetUrl"`
	Properties     struct {
		Title    string `json:"title"`
		Locale   string `json:"locale"`
		TimeZone string `json:"timeZone"`
	} `json:"properties"`
	Sheets []struct {
		Properties struct {
			SheetID        int    `json:"sheetId"`
			Title          string `json:"title"`
			Index          int    `json:"index"`
			SheetType      string `json:"sheetType"`
			GridProperties struct {
				RowCount          int `json:"rowCount"`
				ColumnCount       int `json:"columnCount"`
				FrozenRowCount    int `json:"frozenRowCount"`
				FrozenColumnCount int `json:"frozenColumnCount"`
			} `json:"gridProperties"`
		} `json:"properties"`
	} `json:"sheets"`
}

type sheetInfo struct {
	SheetID           int    `json:"sheet_id"`
	Title             string `json:"title"`
	Index             int    `json:"index"`
	SheetType         string `json:"sheet_type"`
	RowCount          int    `json:"row_count"`
	ColumnCount       int    `json:"column_count"`
	FrozenRowCount    int    `json:"frozen_row_count"`
	FrozenColumnCount int    `json:"frozen_column_count"`
}

type getSpreadsheetOutput struct {
	SpreadsheetID   string      `json:"spreadsheet_id"`
	Title           string      `json:"title"`
	Locale          string      `json:"locale"`
	TimeZone        string      `json:"time_zone"`
	URL             string      `json:"url"`
	Sheets          []sheetInfo `json:"sheets"`
	SheetsTruncated bool        `json:"sheets_truncated"`
}

func (s *Service) getSpreadsheet(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args getSpreadsheetArgs
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	if err := validateSpreadsheetID(args.SpreadsheetID); err != nil {
		return nil, err
	}

	params := url.Values{}
	params.Set("includeGridData", "false")
	params.Set("fields", spreadsheetMetaFields)
	endpoint := apiBase + "/" + url.PathEscape(args.SpreadsheetID) + "?" + params.Encode()

	var resp apiSpreadsheet
	if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
		Call:   call,
		Method: http.MethodGet,
		URL:    endpoint,
	}, &resp); err != nil {
		return nil, err
	}

	sheetsTruncated := len(resp.Sheets) > maxSheetsReturned
	limit := min(len(resp.Sheets), maxSheetsReturned)
	sheets := make([]sheetInfo, 0, limit)
	for i := range limit {
		p := resp.Sheets[i].Properties
		sheets = append(sheets, sheetInfo{
			SheetID:           p.SheetID,
			Title:             sanitizeBounded(p.Title, maxSheetTitleRunes),
			Index:             p.Index,
			SheetType:         sanitizeBounded(p.SheetType, maxMetaShortRunes),
			RowCount:          p.GridProperties.RowCount,
			ColumnCount:       p.GridProperties.ColumnCount,
			FrozenRowCount:    p.GridProperties.FrozenRowCount,
			FrozenColumnCount: p.GridProperties.FrozenColumnCount,
		})
	}

	spreadsheetID := resp.SpreadsheetID
	if spreadsheetID == "" {
		spreadsheetID = args.SpreadsheetID
	}
	return googleapi.MarshalOutput(getSpreadsheetOutput{
		SpreadsheetID:   spreadsheetID,
		Title:           sanitizeBounded(resp.Properties.Title, maxTitleRunes),
		Locale:          sanitizeBounded(resp.Properties.Locale, maxMetaShortRunes),
		TimeZone:        sanitizeBounded(resp.Properties.TimeZone, maxMetaShortRunes),
		URL:             sanitizeBounded(resp.SpreadsheetURL, maxMetaURLRunes),
		Sheets:          sheets,
		SheetsTruncated: sheetsTruncated,
	})
}

type readRangeArgs struct {
	SpreadsheetID     string `json:"spreadsheet_id"`
	Range             string `json:"range"`
	MajorDimension    string `json:"major_dimension"`
	ValueRenderOption string `json:"value_render_option"`
	MaxRows           *int   `json:"max_rows"`
	MaxCols           *int   `json:"max_cols"`
}

type apiValueRange struct {
	Range          string  `json:"range"`
	MajorDimension string  `json:"majorDimension"`
	Values         [][]any `json:"values"`
}

type readRangeOutput struct {
	SpreadsheetID  string  `json:"spreadsheet_id"`
	Range          string  `json:"range"`
	MajorDimension string  `json:"major_dimension"`
	Values         [][]any `json:"values"`
	RowCount       int     `json:"row_count"`
	RowsTruncated  bool    `json:"rows_truncated"`
	ColsTruncated  bool    `json:"cols_truncated"`
	CellsTruncated bool    `json:"cells_truncated"`
	Truncated      bool    `json:"truncated"`
}

func (s *Service) readRange(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args readRangeArgs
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

	majorDim := args.MajorDimension
	if majorDim == "" {
		majorDim = "ROWS"
	}
	if majorDim != "ROWS" && majorDim != "COLUMNS" {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}

	vro := args.ValueRenderOption
	if vro == "" {
		vro = "FORMATTED_VALUE"
	}
	if vro != "FORMATTED_VALUE" && vro != "UNFORMATTED_VALUE" && vro != "FORMULA" {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}

	maxRows := defaultReadMaxRows
	if args.MaxRows != nil {
		if *args.MaxRows < 1 || *args.MaxRows > maxReadRows {
			return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
		}
		maxRows = *args.MaxRows
	}
	maxCols := defaultReadMaxCols
	if args.MaxCols != nil {
		if *args.MaxCols < 1 || *args.MaxCols > maxReadCols {
			return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
		}
		maxCols = *args.MaxCols
	}

	params := url.Values{}
	params.Set("majorDimension", majorDim)
	params.Set("valueRenderOption", vro)
	params.Set("dateTimeRenderOption", "FORMATTED_STRING")
	endpoint := apiBase + "/" + url.PathEscape(args.SpreadsheetID) + "/values/" + url.PathEscape(rangeStr) + "?" + params.Encode()

	var resp apiValueRange
	if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
		Call:   call,
		Method: http.MethodGet,
		URL:    endpoint,
	}, &resp); err != nil {
		var apiErr *googleapi.Error
		if errors.As(err, &apiErr) && apiErr.ErrorCode() == googleapi.CodeResponseTooLarge {
			return nil, googleapi.Fail(googleapi.CodeRangeTooLarge)
		}
		return nil, err
	}

	outRange := sanitizeBounded(resp.Range, maxMetaRangeRunes)
	if outRange == "" {
		outRange = rangeStr
	}
	outMajor := sanitizeBounded(resp.MajorDimension, maxMetaShortRunes)
	if outMajor == "" {
		outMajor = majorDim
	}

	rowsTruncated := len(resp.Values) > maxRows
	rowLimit := min(len(resp.Values), maxRows)
	colsTruncated := false
	cellsTruncated := false

	out := readRangeOutput{
		SpreadsheetID:  args.SpreadsheetID,
		Range:          outRange,
		MajorDimension: outMajor,
		Values:         make([][]any, 0, rowLimit),
	}
	baseBytes, err := googleapi.MarshalOutput(out)
	if err != nil {
		return nil, err
	}
	usedBytes := len(baseBytes) + readBudgetHeadroom

	for i := range rowLimit {
		rawRow := resp.Values[i]
		if len(rawRow) > maxCols {
			colsTruncated = true
		}
		colLimit := min(len(rawRow), maxCols)
		cleanRow := make([]any, colLimit)
		for j := range colLimit {
			switch v := rawRow[j].(type) {
			case string:
				sanitized := googleapi.SanitizeText(v)
				trunc, wasTrunc := googleapi.TruncateRunes(sanitized, maxReadCellRunes)
				if wasTrunc {
					cellsTruncated = true
				}
				cleanRow[j] = trunc
			case float64, bool, nil:
				cleanRow[j] = v
			default:
				encoded, err := json.Marshal(v)
				if err != nil {
					cleanRow[j] = ""
				} else {
					trunc, wasTrunc := googleapi.TruncateRunes(googleapi.SanitizeText(string(encoded)), maxReadCellRunes)
					if wasTrunc {
						cellsTruncated = true
					}
					cleanRow[j] = trunc
				}
			}
		}
		rowBytes, err := googleapi.MarshalOutput(cleanRow)
		if err != nil {
			return nil, err
		}
		if usedBytes+len(rowBytes)+1 > maxReadPayloadBytes {
			rowsTruncated = true
			break
		}
		usedBytes += len(rowBytes) + 1
		out.Values = append(out.Values, cleanRow)
	}

	out.RowCount = len(out.Values)
	out.RowsTruncated = rowsTruncated
	out.ColsTruncated = colsTruncated
	out.CellsTruncated = cellsTruncated
	out.Truncated = rowsTruncated || colsTruncated || cellsTruncated
	encoded, err := googleapi.MarshalOutput(out)
	if err != nil {
		return nil, err
	}
	for len(encoded) > maxReadPayloadBytes && len(out.Values) > 0 {
		out.Values = out.Values[:len(out.Values)-1]
		out.RowCount = len(out.Values)
		out.RowsTruncated = true
		out.Truncated = true
		encoded, err = googleapi.MarshalOutput(out)
		if err != nil {
			return nil, err
		}
	}
	return encoded, nil
}
