package knowledge

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"io"
	"strings"
)

const (
	maxCSVRows        = 10000
	maxCSVColumns     = 64
	maxCSVOutputBytes = MaxSourceBytes
)

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

func extractCSV(ctx context.Context, data []byte) (string, error) {
	trimmed := bytes.TrimPrefix(data, utf8BOM)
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
			return "", Errorf(ErrorCodeSourceUnsupported, "CSV source is malformed")
		}
		if len(record) > maxCSVColumns {
			return "", Errorf(ErrorCodeSourceTooLarge, "CSV source exceeds %d columns", maxCSVColumns)
		}
		if rowEmpty(record) {
			continue
		}
		if len(rows) >= maxCSVRows {
			return "", Errorf(ErrorCodeSourceTooLarge, "CSV source exceeds %d rows", maxCSVRows)
		}
		if len(record) > maxCols {
			maxCols = len(record)
		}
		rows = append(rows, record)
	}
	if len(rows) == 0 || maxCols == 0 {
		return "", Errorf(ErrorCodeSourceUnsupported, "source has no readable text")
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
			return Errorf(ErrorCodeSourceTooLarge, "extracted source exceeds %d bytes", maxBytes)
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
		return "", Errorf(ErrorCodeSourceTooLarge, "extracted source exceeds %d bytes", maxBytes)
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
