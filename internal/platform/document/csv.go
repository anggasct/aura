package document

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"io"
	"strings"
)

const (
	MaxCSVRows        = 10000
	MaxCSVColumns     = 64
	maxCSVOutputBytes = MaxSourceBytes
)

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

func ExtractCSV(ctx context.Context, raw []byte) (string, error) {
	trimmed := bytes.TrimPrefix(raw, utf8BOM)
	reader := csv.NewReader(bytes.NewReader(trimmed))
	reader.FieldsPerRecord = -1

	var rows [][]string
	maxCols := 0
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", errorf(ErrorCodeUnsupported, "CSV source is malformed")
		}
		if len(record) > MaxCSVColumns {
			return "", errorf(ErrorCodeTooLarge, "CSV source exceeds %d columns", MaxCSVColumns)
		}
		if rowEmpty(record) {
			continue
		}
		if len(rows) >= MaxCSVRows {
			return "", errorf(ErrorCodeTooLarge, "CSV source exceeds %d rows", MaxCSVRows)
		}
		if len(record) > maxCols {
			maxCols = len(record)
		}
		rows = append(rows, record)
	}
	if len(rows) == 0 || maxCols == 0 {
		return "", errorf(ErrorCodeUnsupported, "source has no readable text")
	}
	return formatMarkdownTable(ctx, rows, maxCols, maxCSVOutputBytes)
}

func rowEmpty(cells []string) bool {
	for _, cell := range cells {
		if strings.TrimSpace(cell) != "" {
			return false
		}
	}
	return true
}

func escapeTableCell(raw string) string {
	cleaned := strings.ReplaceAll(raw, "\r\n", "\n")
	cleaned = strings.ReplaceAll(cleaned, "\r", "\n")
	cleaned = strings.ReplaceAll(cleaned, "\n", " ")
	cleaned = strings.TrimSpace(cleaned)
	cleaned = strings.ReplaceAll(cleaned, "|", `\|`)
	return cleaned
}

func formatMarkdownTable(ctx context.Context, rows [][]string, cols, maxBytes int) (string, error) {
	if len(rows) == 0 || cols == 0 {
		return "", nil
	}
	var out strings.Builder
	writeRow := func(cells []string) error {
		out.WriteByte('|')
		for i := range cols {
			out.WriteByte(' ')
			if i < len(cells) {
				out.WriteString(escapeTableCell(cells[i]))
			}
			out.WriteString(" |")
		}
		out.WriteByte('\n')
		if out.Len() > maxBytes {
			return errorf(ErrorCodeTooLarge, "extracted source exceeds %d bytes", maxBytes)
		}
		return nil
	}
	if err := writeRow(rows[0]); err != nil {
		return "", err
	}
	out.WriteByte('|')
	for range cols {
		out.WriteString(" --- |")
	}
	out.WriteByte('\n')
	if out.Len() > maxBytes {
		return "", errorf(ErrorCodeTooLarge, "extracted source exceeds %d bytes", maxBytes)
	}
	for i := 1; i < len(rows); i++ {
		if i%256 == 0 {
			if err := ctx.Err(); err != nil {
				return "", err
			}
		}
		if err := writeRow(rows[i]); err != nil {
			return "", err
		}
	}
	return strings.TrimRight(out.String(), "\n"), nil
}
