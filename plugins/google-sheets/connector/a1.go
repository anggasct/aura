package connector

import (
	"math"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/anggasct/aura/plugins/internal/googleapi"
)

const (
	maxRangeRunes      = 200
	maxSheetTitleRunes = 100
	maxTitleRunes      = 200
	maxWriteRows       = 50
	maxWriteCols       = 50
	maxWriteCells      = 500
	maxWriteCellRunes  = 1000
	maxSheetTitles     = 20
)

var (
	spreadsheetIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{8,128}$`)
	localePattern        = regexp.MustCompile(`^[a-z]{2}(_[A-Z]{2})?$`)
)

func validateSpreadsheetID(id string) error {
	if !spreadsheetIDPattern.MatchString(id) {
		return googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	return nil
}

func validateA1Range(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || utf8.RuneCountInString(trimmed) > maxRangeRunes {
		return "", googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if googleapi.HasControlChars(trimmed, false) {
		return "", googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if strings.ContainsAny(trimmed, "?#\\") || strings.Contains(trimmed, "..") {
		return "", googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	return trimmed, nil
}

func validateTitle(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || utf8.RuneCountInString(trimmed) > maxTitleRunes || googleapi.HasControlChars(trimmed, false) {
		return "", googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	return trimmed, nil
}

func validateSheetTitle(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || utf8.RuneCountInString(trimmed) > maxSheetTitleRunes || googleapi.HasControlChars(trimmed, false) {
		return "", googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if strings.ContainsAny(trimmed, `*?:/\[]`) {
		return "", googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	return trimmed, nil
}

func validateLocaleOrEmpty(locale string) error {
	if locale == "" {
		return nil
	}
	if !localePattern.MatchString(locale) {
		return googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	return nil
}

func validateWriteRows(rows [][]any) ([][]any, error) {
	if len(rows) == 0 || len(rows) > maxWriteRows {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	totalCells := 0
	out := make([][]any, len(rows))
	for i, row := range rows {
		if row == nil || len(row) > maxWriteCols {
			return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
		}
		totalCells += len(row)
		if totalCells > maxWriteCells {
			return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
		}
		cleanRow := make([]any, len(row))
		for j, cell := range row {
			switch v := cell.(type) {
			case nil, bool:
				cleanRow[j] = v
			case float64:
				if math.IsNaN(v) || math.IsInf(v, 0) {
					return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
				}
				cleanRow[j] = v
			case string:
				if utf8.RuneCountInString(v) > maxWriteCellRunes || googleapi.HasControlChars(v, true) {
					return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
				}
				cleanRow[j] = v
			default:
				return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
			}
		}
		out[i] = cleanRow
	}
	return out, nil
}
