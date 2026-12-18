package document

import (
	"archive/zip"
	"bytes"
	"cmp"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	maxXLSXEntries       = 512
	maxXLSXEntryBytes    = MaxSourceBytes
	maxXLSXOutputBytes   = MaxSourceBytes
	maxXLSXSheets        = 64
	maxXLSXRowsPerSheet  = 10000
	maxXLSXColumns       = 64
	maxXLSXSharedStrings = 200000
)

type xlsxSheetRef struct {
	name string
	path string
}

func ExtractXLSX(ctx context.Context, raw []byte) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if bytes.HasPrefix(raw, ole2Magic) {
		return "", errorf(ErrorCodeUnsupported, "encrypted or legacy Office documents are not supported")
	}
	if !bytes.HasPrefix(raw, zipMagic) {
		return "", errorf(ErrorCodeUnsupported, "XLSX source is not a valid archive")
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return "", errorf(ErrorCodeUnsupported, "XLSX archive is malformed")
	}
	if len(zr.File) > maxXLSXEntries {
		return "", errorf(ErrorCodeTooLarge, "XLSX archive exceeds %d entries", maxXLSXEntries)
	}

	entries := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		cleaned := normalizeZipPath(f.Name)
		lower := strings.ToLower(cleaned)
		if lower == "encryptedpackage" || lower == "encryptioninfo" {
			return "", errorf(ErrorCodeUnsupported, "encrypted XLSX documents are not supported")
		}
		entries[lower] = f
	}

	var expanded int64
	var sharedStrings []string
	if ssFile := entries["xl/sharedstrings.xml"]; ssFile != nil {
		rawSS, err := readZipEntryBounded(ctx, ssFile, &expanded, "XLSX")
		if err != nil {
			return "", err
		}
		sharedStrings, err = parseXLSXSharedStrings(ctx, rawSS)
		if err != nil {
			return "", err
		}
	}

	sheets, err := resolveXLSXSheets(ctx, entries, &expanded)
	if err != nil {
		return "", err
	}
	if len(sheets) == 0 {
		return "", errorf(ErrorCodeUnsupported, "XLSX archive contains no worksheets")
	}
	if len(sheets) > maxXLSXSheets {
		return "", errorf(ErrorCodeTooLarge, "XLSX workbook exceeds %d sheets", maxXLSXSheets)
	}

	var sections []string
	totalBytes := 0
	for _, sheet := range sheets {
		f := entries[strings.ToLower(sheet.path)]
		if f == nil {
			continue
		}
		rawSheet, err := readZipEntryBounded(ctx, f, &expanded, "XLSX")
		if err != nil {
			return "", err
		}
		rows, maxCols, err := parseXLSXWorksheet(ctx, rawSheet, sharedStrings)
		if err != nil {
			return "", err
		}
		if len(rows) == 0 || maxCols == 0 {
			continue
		}
		remaining := maxXLSXOutputBytes - totalBytes
		if remaining <= 0 {
			return "", errorf(ErrorCodeTooLarge, "extracted XLSX exceeds %d bytes", maxXLSXOutputBytes)
		}
		table, err := formatMarkdownTable(ctx, rows, maxCols, remaining)
		if err != nil {
			return "", err
		}
		heading := "## " + sanitizeSheetHeading(sheet.name)
		section := heading + "\n\n" + table
		totalBytes += len(section) + 2
		if totalBytes > maxXLSXOutputBytes {
			return "", errorf(ErrorCodeTooLarge, "extracted XLSX exceeds %d bytes", maxXLSXOutputBytes)
		}
		sections = append(sections, section)
	}

	joined := strings.Join(sections, "\n\n")
	if len(joined) > maxXLSXOutputBytes {
		return "", errorf(ErrorCodeTooLarge, "extracted XLSX exceeds %d bytes", maxXLSXOutputBytes)
	}
	if !utf8.ValidString(joined) {
		return "", errorf(ErrorCodeNotUTF8, "extracted XLSX is not valid UTF-8")
	}
	if strings.TrimSpace(joined) == "" {
		return "", errorf(ErrorCodeUnsupported, "source has no readable text")
	}
	return joined, nil
}

func normalizeZipPath(raw string) string {
	cleaned := path.Clean(strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/"))
	return strings.TrimPrefix(cleaned, "/")
}

func sanitizeSheetHeading(name string) string {
	cleaned := strings.Join(strings.Fields(name), " ")
	if cleaned == "" {
		return "Sheet"
	}
	return cleaned
}

func resolveXLSXSheets(ctx context.Context, entries map[string]*zip.File, expanded *int64) ([]xlsxSheetRef, error) {
	rels := map[string]string{}
	if relsFile := entries["xl/_rels/workbook.xml.rels"]; relsFile != nil {
		rawRels, err := readZipEntryBounded(ctx, relsFile, expanded, "XLSX")
		if err != nil {
			return nil, err
		}
		rels, err = parseXLSXWorkbookRels(ctx, rawRels)
		if err != nil {
			return nil, err
		}
	}

	if wbFile := entries["xl/workbook.xml"]; wbFile != nil {
		rawWB, err := readZipEntryBounded(ctx, wbFile, expanded, "XLSX")
		if err != nil {
			return nil, err
		}
		sheets, err := parseXLSXWorkbook(ctx, rawWB, rels)
		if err != nil {
			return nil, err
		}
		if len(sheets) > 0 {
			return sheets, nil
		}
	}

	return fallbackXLSXSheets(entries), nil
}

func parseXLSXWorkbookRels(ctx context.Context, raw []byte) (map[string]string, error) {
	decoder := xml.NewDecoder(bytes.NewReader(raw))
	rels := map[string]string{}
	tokens := 0
	for {
		tokens++
		if tokens%512 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		tok, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, errorf(ErrorCodeUnsupported, "XLSX workbook relationships XML is malformed")
		}
		start, ok := tok.(xml.StartElement)
		if !ok || start.Name.Local != "Relationship" {
			continue
		}
		id := xmlAttr(start.Attr, "Id")
		target := xmlAttr(start.Attr, "Target")
		if id == "" || target == "" {
			continue
		}
		rels[id] = resolveXLSXTarget(target)
	}
	return rels, nil
}

func resolveXLSXTarget(target string) string {
	cleaned := strings.ReplaceAll(strings.TrimSpace(target), "\\", "/")
	if strings.HasPrefix(cleaned, "/") {
		return normalizeZipPath(cleaned)
	}
	return normalizeZipPath(path.Join("xl", cleaned))
}

func parseXLSXWorkbook(ctx context.Context, raw []byte, rels map[string]string) ([]xlsxSheetRef, error) {
	decoder := xml.NewDecoder(bytes.NewReader(raw))
	var sheets []xlsxSheetRef
	tokens := 0
	for {
		tokens++
		if tokens%512 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		tok, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, errorf(ErrorCodeUnsupported, "XLSX workbook XML is malformed")
		}
		start, ok := tok.(xml.StartElement)
		if !ok || start.Name.Local != "sheet" {
			continue
		}
		name := strings.TrimSpace(xmlAttr(start.Attr, "name"))
		relID := xmlAttr(start.Attr, "id")
		target := rels[relID]
		if target == "" {
			idx := len(sheets) + 1
			target = "xl/worksheets/sheet" + strconv.Itoa(idx) + ".xml"
		}
		if name == "" {
			name = "Sheet" + strconv.Itoa(len(sheets)+1)
		}
		sheets = append(sheets, xlsxSheetRef{name: name, path: target})
	}
	return sheets, nil
}

func fallbackXLSXSheets(entries map[string]*zip.File) []xlsxSheetRef {
	type candidate struct {
		num  int
		path string
	}
	var found []candidate
	for key := range entries {
		if !strings.HasPrefix(key, "xl/worksheets/sheet") || !strings.HasSuffix(key, ".xml") {
			continue
		}
		mid := strings.TrimSuffix(strings.TrimPrefix(key, "xl/worksheets/sheet"), ".xml")
		n, err := strconv.Atoi(mid)
		if err != nil {
			n = 1 << 30
		}
		found = append(found, candidate{num: n, path: key})
	}
	slices.SortFunc(found, func(a, b candidate) int {
		if c := cmp.Compare(a.num, b.num); c != 0 {
			return c
		}
		return cmp.Compare(a.path, b.path)
	})
	sheets := make([]xlsxSheetRef, 0, len(found))
	for i, c := range found {
		sheets = append(sheets, xlsxSheetRef{
			name: "Sheet" + strconv.Itoa(i+1),
			path: c.path,
		})
	}
	return sheets
}

func parseXLSXSharedStrings(ctx context.Context, raw []byte) ([]string, error) {
	decoder := xml.NewDecoder(bytes.NewReader(raw))
	var result []string
	var buf strings.Builder
	inSI := false
	inText := false
	totalBytes := 0
	tokens := 0
	for {
		tokens++
		if tokens%512 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		tok, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, errorf(ErrorCodeUnsupported, "XLSX shared strings XML is malformed")
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "si":
				inSI = true
				buf.Reset()
			case "t":
				if inSI {
					inText = true
				}
			}
		case xml.CharData:
			if inSI && inText {
				totalBytes += len(t)
				if totalBytes > maxXLSXEntryBytes {
					return nil, errorf(ErrorCodeTooLarge, "XLSX shared strings exceed %d bytes", maxXLSXEntryBytes)
				}
				buf.Write(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inText = false
			case "si":
				if inSI {
					if len(result) >= maxXLSXSharedStrings {
						return nil, errorf(ErrorCodeTooLarge, "XLSX shared strings exceed %d entries", maxXLSXSharedStrings)
					}
					result = append(result, buf.String())
					inSI = false
					inText = false
				}
			}
		}
	}
	return result, nil
}

func parseXLSXWorksheet(ctx context.Context, raw []byte, sharedStrings []string) (rows [][]string, maxCols int, err error) {
	decoder := xml.NewDecoder(bytes.NewReader(raw))
	tokens := 0
	for {
		tokens++
		if tokens%512 == 0 {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, 0, ctxErr
			}
		}
		tok, tokErr := decoder.Token()
		if errors.Is(tokErr, io.EOF) {
			break
		}
		if tokErr != nil {
			return nil, 0, errorf(ErrorCodeUnsupported, "XLSX worksheet XML is malformed")
		}
		start, ok := tok.(xml.StartElement)
		if !ok || start.Name.Local != "row" {
			continue
		}
		row, rowErr := readXLSXRow(ctx, decoder, sharedStrings)
		if rowErr != nil {
			return nil, 0, rowErr
		}
		if rowEmpty(row) {
			continue
		}
		if len(rows) >= maxXLSXRowsPerSheet {
			return nil, 0, errorf(ErrorCodeTooLarge, "XLSX worksheet exceeds %d rows", maxXLSXRowsPerSheet)
		}
		if len(row) > maxCols {
			maxCols = len(row)
		}
		rows = append(rows, row)
	}
	return rows, maxCols, nil
}

func readXLSXRow(ctx context.Context, decoder *xml.Decoder, sharedStrings []string) ([]string, error) {
	var cells []string
	nextCol := 0
	depth := 1
	for depth > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		tok, err := decoder.Token()
		if err != nil {
			return nil, errorf(ErrorCodeUnsupported, "XLSX row XML is malformed")
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if t.Name.Local == "c" && depth == 2 {
				colIdx := nextCol
				if ref := xmlAttr(t.Attr, "r"); ref != "" {
					if parsed, ok := xlsxColIndex(ref); ok {
						colIdx = parsed
					}
				}
				if colIdx < 0 || colIdx >= maxXLSXColumns {
					return nil, errorf(ErrorCodeTooLarge, "XLSX worksheet exceeds %d columns", maxXLSXColumns)
				}
				cellType := xmlAttr(t.Attr, "t")
				val, err := readXLSXCell(ctx, decoder, cellType, sharedStrings)
				if err != nil {
					return nil, err
				}
				depth--
				if colIdx >= len(cells) {
					grown := make([]string, colIdx+1)
					copy(grown, cells)
					cells = grown
				}
				cells[colIdx] = val
				nextCol = colIdx + 1
			}
		case xml.EndElement:
			depth--
		}
	}
	return cells, nil
}

func readXLSXCell(ctx context.Context, decoder *xml.Decoder, cellType string, sharedStrings []string) (string, error) {
	var valBuf strings.Builder
	var inlineBuf strings.Builder
	inV := false
	inIS := false
	inT := false
	depth := 1
	for depth > 0 {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		tok, err := decoder.Token()
		if err != nil {
			return "", errorf(ErrorCodeUnsupported, "XLSX cell XML is malformed")
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			switch t.Name.Local {
			case "v":
				inV = true
			case "is":
				inIS = true
			case "t":
				if inIS {
					inT = true
				}
			}
		case xml.CharData:
			if inV {
				valBuf.Write(t)
			} else if inIS && inT {
				inlineBuf.Write(t)
			}
		case xml.EndElement:
			depth--
			switch t.Name.Local {
			case "v":
				inV = false
			case "is":
				inIS = false
				inT = false
			case "t":
				inT = false
			}
		}
	}
	switch cellType {
	case "s":
		return lookupXLSXSharedString(valBuf.String(), sharedStrings), nil
	case "inlineStr":
		return inlineBuf.String(), nil
	case "b":
		if strings.TrimSpace(valBuf.String()) == "1" {
			return "TRUE", nil
		}
		if strings.TrimSpace(valBuf.String()) == "0" {
			return "FALSE", nil
		}
		return valBuf.String(), nil
	default:
		return valBuf.String(), nil
	}
}

func lookupXLSXSharedString(rawIndex string, sharedStrings []string) string {
	idx, err := strconv.Atoi(strings.TrimSpace(rawIndex))
	if err != nil || idx < 0 || idx >= len(sharedStrings) {
		return ""
	}
	return sharedStrings[idx]
}

func xlsxColIndex(ref string) (int, bool) {
	col := 0
	letters := 0
	for i := range len(ref) {
		c := ref[i]
		if c >= 'a' && c <= 'z' {
			c -= 'a' - 'A'
		}
		if c < 'A' || c > 'Z' {
			break
		}
		letters++
		if letters > 3 {
			return 0, false
		}
		col = col*26 + int(c-'A'+1)
	}
	if letters == 0 {
		return 0, false
	}
	return col - 1, true
}
