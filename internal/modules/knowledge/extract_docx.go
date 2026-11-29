package knowledge

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	maxDOCXEntries            = 256
	maxDOCXEntryBytes         = MaxSourceBytes
	maxDOCXTotalExpandedBytes = 2 * MaxSourceBytes
	maxDOCXOutputBytes        = MaxSourceBytes
	maxDOCXStyleDepth         = 32
	maxDOCXTableColumns       = 64
)

var (
	zipMagic  = []byte{'P', 'K', 0x03, 0x04}
	ole2Magic = []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}
)

func extractDOCX(ctx context.Context, data []byte) (string, error) {
	if bytes.HasPrefix(data, ole2Magic) {
		return "", Errorf(ErrorCodeSourceUnsupported, "encrypted or legacy Office documents are not supported")
	}
	if !bytes.HasPrefix(data, zipMagic) {
		return "", Errorf(ErrorCodeSourceUnsupported, "DOCX source is not a valid archive")
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", Errorf(ErrorCodeSourceUnsupported, "DOCX archive is malformed")
	}
	if len(zr.File) > maxDOCXEntries {
		return "", Errorf(ErrorCodeSourceTooLarge, "DOCX archive exceeds %d entries", maxDOCXEntries)
	}

	var docFile, stylesFile, footnotesFile *zip.File
	for _, f := range zr.File {
		lower := strings.ToLower(f.Name)
		if lower == "encryptedpackage" || lower == "encryptioninfo" {
			return "", Errorf(ErrorCodeSourceUnsupported, "encrypted DOCX documents are not supported")
		}
		switch f.Name {
		case "word/document.xml":
			docFile = f
		case "word/styles.xml":
			stylesFile = f
		case "word/footnotes.xml":
			footnotesFile = f
		}
	}
	if docFile == nil {
		return "", Errorf(ErrorCodeSourceUnsupported, "DOCX archive is missing word/document.xml")
	}

	var expanded int64
	headings := map[string]int{}
	if stylesFile != nil {
		rawStyles, err := readDOCXEntry(ctx, stylesFile, &expanded)
		if err != nil {
			return "", err
		}
		headings, err = parseDOCXStyles(ctx, rawStyles)
		if err != nil {
			return "", err
		}
	}

	rawDoc, err := readDOCXEntry(ctx, docFile, &expanded)
	if err != nil {
		return "", err
	}
	blocks, err := parseDOCXBody(ctx, rawDoc, headings)
	if err != nil {
		return "", err
	}

	if footnotesFile != nil {
		rawFootnotes, err := readDOCXEntry(ctx, footnotesFile, &expanded)
		if err != nil {
			return "", err
		}
		notes, err := parseDOCXFootnotes(ctx, rawFootnotes, headings)
		if err != nil {
			return "", err
		}
		blocks = append(blocks, notes...)
	}

	joined := strings.Join(blocks, "\n\n")
	if len(joined) > maxDOCXOutputBytes {
		return "", Errorf(ErrorCodeSourceTooLarge, "extracted DOCX exceeds %d bytes", maxDOCXOutputBytes)
	}
	if !utf8.ValidString(joined) {
		return "", Errorf(ErrorCodeSourceNotUTF8, "extracted DOCX is not valid UTF-8")
	}
	if strings.TrimSpace(joined) == "" {
		return "", Errorf(ErrorCodeSourceUnsupported, "source has no readable text")
	}
	return joined, nil
}

func readDOCXEntry(ctx context.Context, file *zip.File, totalExpanded *int64) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	remaining := int64(maxDOCXTotalExpandedBytes) - *totalExpanded
	if remaining < 0 {
		return nil, Errorf(ErrorCodeSourceTooLarge, "DOCX decompressed size exceeds limit")
	}
	capBytes := min(int64(maxDOCXEntryBytes), remaining)
	rc, err := file.Open()
	if err != nil {
		return nil, Errorf(ErrorCodeSourceUnsupported, "DOCX archive entry could not be read")
	}
	defer func() { _ = rc.Close() }()
	data, err := io.ReadAll(io.LimitReader(rc, capBytes+1))
	if err != nil {
		return nil, Errorf(ErrorCodeSourceUnsupported, "DOCX archive entry is malformed")
	}
	if int64(len(data)) > capBytes {
		return nil, Errorf(ErrorCodeSourceTooLarge, "DOCX decompressed size exceeds limit")
	}
	*totalExpanded += int64(len(data))
	return data, nil
}

type docxStyleInfo struct {
	name       string
	basedOn    string
	outlineLvl int
}

func parseDOCXStyles(ctx context.Context, raw []byte) (map[string]int, error) {
	decoder := xml.NewDecoder(bytes.NewReader(raw))
	styles := map[string]docxStyleInfo{}
	var inStyle bool
	var curID string
	var cur docxStyleInfo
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
			return nil, Errorf(ErrorCodeSourceUnsupported, "DOCX styles XML is malformed")
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "style":
				if xmlAttr(t.Attr, "type") == "paragraph" {
					curID = xmlAttr(t.Attr, "styleId")
					if curID != "" {
						inStyle = true
						cur = docxStyleInfo{outlineLvl: -1}
					}
				}
			case "name":
				if inStyle {
					cur.name = xmlAttr(t.Attr, "val")
				}
			case "basedOn":
				if inStyle {
					cur.basedOn = xmlAttr(t.Attr, "val")
				}
			case "outlineLvl":
				if inStyle {
					if lvl, err := strconv.Atoi(xmlAttr(t.Attr, "val")); err == nil && lvl >= 0 && lvl < maxHeadingLevel {
						cur.outlineLvl = lvl
					}
				}
			}
		case xml.EndElement:
			if t.Name.Local == "style" && inStyle {
				styles[curID] = cur
				inStyle = false
				curID = ""
			}
		}
	}

	resolved := make(map[string]int, len(styles))
	for id := range styles {
		if level := resolveDOCXStyleHeading(id, styles, 0); level > 0 {
			resolved[id] = level
		}
	}
	return resolved, nil
}

func resolveDOCXStyleHeading(id string, styles map[string]docxStyleInfo, depth int) int {
	if depth > maxDOCXStyleDepth {
		return 0
	}
	if level := builtinDOCXHeadingLevel(id); level > 0 {
		return level
	}
	info, ok := styles[id]
	if !ok {
		return 0
	}
	if info.outlineLvl >= 0 && info.outlineLvl < maxHeadingLevel {
		return info.outlineLvl + 1
	}
	if level := builtinDOCXHeadingLevel(info.name); level > 0 {
		return level
	}
	if info.basedOn != "" && info.basedOn != id {
		return resolveDOCXStyleHeading(info.basedOn, styles, depth+1)
	}
	return 0
}

func builtinDOCXHeadingLevel(name string) int {
	trimmed := strings.ToLower(strings.TrimSpace(name))
	if trimmed == "title" {
		return 1
	}
	trimmed = strings.ReplaceAll(trimmed, " ", "")
	if strings.HasPrefix(trimmed, "heading") && len(trimmed) == len("heading")+1 {
		digit := trimmed[len(trimmed)-1]
		if digit >= '1' && digit <= '6' {
			return int(digit - '0')
		}
	}
	return 0
}

func xmlAttr(attrs []xml.Attr, local string) string {
	for _, a := range attrs {
		if a.Name.Local == local {
			return a.Value
		}
	}
	return ""
}

func parseDOCXBody(ctx context.Context, raw []byte, headings map[string]int) ([]string, error) {
	decoder := xml.NewDecoder(bytes.NewReader(raw))
	var blocks []string
	outBytes := 0
	inBody := false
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
			return nil, Errorf(ErrorCodeSourceUnsupported, "DOCX document XML is malformed")
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch {
			case t.Name.Local == "body":
				inBody = true
			case inBody && t.Name.Local == "p":
				block, err := readDOCXParagraph(ctx, decoder, headings, false)
				if err != nil {
					return nil, err
				}
				if block != "" {
					outBytes += len(block) + 2
					if outBytes > maxDOCXOutputBytes {
						return nil, Errorf(ErrorCodeSourceTooLarge, "extracted DOCX exceeds %d bytes", maxDOCXOutputBytes)
					}
					blocks = append(blocks, block)
				}
			case inBody && t.Name.Local == "tbl":
				table, err := readDOCXTable(ctx, decoder, headings)
				if err != nil {
					return nil, err
				}
				if table != "" {
					outBytes += len(table) + 2
					if outBytes > maxDOCXOutputBytes {
						return nil, Errorf(ErrorCodeSourceTooLarge, "extracted DOCX exceeds %d bytes", maxDOCXOutputBytes)
					}
					blocks = append(blocks, table)
				}
			}
		case xml.EndElement:
			if t.Name.Local == "body" {
				inBody = false
			}
		}
	}
	return blocks, nil
}

func parseDOCXFootnotes(ctx context.Context, raw []byte, headings map[string]int) ([]string, error) {
	decoder := xml.NewDecoder(bytes.NewReader(raw))
	var blocks []string
	outBytes := 0
	inNote := false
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
			return nil, Errorf(ErrorCodeSourceUnsupported, "DOCX footnotes XML is malformed")
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch {
			case t.Name.Local == "footnote":
				noteType := xmlAttr(t.Attr, "type")
				inNote = noteType != "separator" && noteType != "continuationSeparator"
			case inNote && t.Name.Local == "p":
				block, err := readDOCXParagraph(ctx, decoder, headings, false)
				if err != nil {
					return nil, err
				}
				if block != "" {
					outBytes += len(block) + 2
					if outBytes > maxDOCXOutputBytes {
						return nil, Errorf(ErrorCodeSourceTooLarge, "extracted DOCX exceeds %d bytes", maxDOCXOutputBytes)
					}
					blocks = append(blocks, block)
				}
			}
		case xml.EndElement:
			if t.Name.Local == "footnote" {
				inNote = false
			}
		}
	}
	return blocks, nil
}

func readDOCXParagraph(ctx context.Context, decoder *xml.Decoder, headings map[string]int, inCell bool) (string, error) {
	var text strings.Builder
	headingLevel := 0
	inText := false
	skipDepth := 0
	depth := 1
	for depth > 0 {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		tok, err := decoder.Token()
		if err != nil {
			return "", Errorf(ErrorCodeSourceUnsupported, "DOCX paragraph XML is malformed")
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if skipDepth > 0 {
				skipDepth++
				continue
			}
			switch t.Name.Local {
			case "del", "delText", "instrText":
				skipDepth = 1
			case "pStyle":
				if !inCell && headingLevel == 0 {
					styleID := xmlAttr(t.Attr, "val")
					if lvl := headings[styleID]; lvl > 0 {
						headingLevel = lvl
					} else if lvl := builtinDOCXHeadingLevel(styleID); lvl > 0 {
						headingLevel = lvl
					}
				}
			case "outlineLvl":
				if !inCell && headingLevel == 0 {
					if lvl, err := strconv.Atoi(xmlAttr(t.Attr, "val")); err == nil && lvl >= 0 && lvl < maxHeadingLevel {
						headingLevel = lvl + 1
					}
				}
			case "t":
				inText = true
			case "tab":
				if inCell {
					text.WriteByte(' ')
				} else {
					text.WriteByte('\t')
				}
			case "br", "cr":
				if inCell {
					text.WriteByte(' ')
				} else {
					text.WriteByte('\n')
				}
			}
		case xml.CharData:
			if inText && skipDepth == 0 {
				text.Write(t)
				if text.Len() > maxDOCXOutputBytes {
					return "", Errorf(ErrorCodeSourceTooLarge, "extracted DOCX exceeds %d bytes", maxDOCXOutputBytes)
				}
			}
		case xml.EndElement:
			depth--
			if skipDepth > 0 {
				skipDepth--
			}
			if t.Name.Local == "t" {
				inText = false
			}
		}
	}
	content := strings.TrimSpace(text.String())
	if content == "" {
		return "", nil
	}
	if !inCell && headingLevel > 0 {
		cleanHeading := strings.Join(strings.Fields(content), " ")
		return strings.Repeat("#", headingLevel) + " " + cleanHeading, nil
	}
	return content, nil
}

func readDOCXTable(ctx context.Context, decoder *xml.Decoder, headings map[string]int) (string, error) {
	var rows [][]string
	maxCols := 0
	depth := 1
	for depth > 0 {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		tok, err := decoder.Token()
		if err != nil {
			return "", Errorf(ErrorCodeSourceUnsupported, "DOCX table XML is malformed")
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if t.Name.Local == "tr" && depth == 2 {
				row, err := readDOCXTableRow(ctx, decoder, headings)
				if err != nil {
					return "", err
				}
				depth--
				if len(row) > maxDOCXTableColumns {
					return "", Errorf(ErrorCodeSourceTooLarge, "DOCX table exceeds %d columns", maxDOCXTableColumns)
				}
				if !rowEmpty(row) {
					if len(row) > maxCols {
						maxCols = len(row)
					}
					rows = append(rows, row)
				}
			}
		case xml.EndElement:
			depth--
		}
	}
	if len(rows) == 0 || maxCols == 0 {
		return "", nil
	}
	return formatMarkdownTable(ctx, rows, maxCols, maxDOCXOutputBytes)
}

func readDOCXTableRow(ctx context.Context, decoder *xml.Decoder, headings map[string]int) ([]string, error) {
	var cells []string
	depth := 1
	for depth > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		tok, err := decoder.Token()
		if err != nil {
			return nil, Errorf(ErrorCodeSourceUnsupported, "DOCX table row XML is malformed")
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if t.Name.Local == "tc" && depth == 2 {
				cell, err := readDOCXTableCell(ctx, decoder, headings)
				if err != nil {
					return nil, err
				}
				depth--
				cells = append(cells, cell)
			}
		case xml.EndElement:
			depth--
		}
	}
	return cells, nil
}

func readDOCXTableCell(ctx context.Context, decoder *xml.Decoder, headings map[string]int) (string, error) {
	var parts []string
	depth := 1
	for depth > 0 {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		tok, err := decoder.Token()
		if err != nil {
			return "", Errorf(ErrorCodeSourceUnsupported, "DOCX table cell XML is malformed")
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if t.Name.Local == "p" && depth == 2 {
				p, err := readDOCXParagraph(ctx, decoder, headings, true)
				if err != nil {
					return "", err
				}
				depth--
				if p != "" {
					parts = append(parts, p)
				}
			}
		case xml.EndElement:
			depth--
		}
	}
	return strings.Join(parts, " "), nil
}
