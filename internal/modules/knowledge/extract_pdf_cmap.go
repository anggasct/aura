package knowledge

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

const (
	maxPDFCMapEntries     = 65536
	maxPDFCMapTargetBytes = 64
	maxPDFCMapRangeSpan   = 4096
)

type pdfCMap struct {
	single  map[uint64]string
	two     map[uint64]string
	hasTwo  bool
	entries int
}

type pdfFont struct {
	cmap     *pdfCMap
	encoding [256]rune
}

var winAnsiHigh = [128]rune{
	0x20AC, 0x0081, 0x201A, 0x0192, 0x201E, 0x2026, 0x2020, 0x2021,
	0x02C6, 0x2030, 0x0160, 0x2039, 0x0152, 0x008D, 0x017D, 0x008F,
	0x0090, 0x2018, 0x2019, 0x201C, 0x201D, 0x2022, 0x2013, 0x2014,
	0x02DC, 0x2122, 0x0161, 0x203A, 0x0153, 0x009D, 0x017E, 0x0178,
	0x00A0, 0x00A1, 0x00A2, 0x00A3, 0x00A4, 0x00A5, 0x00A6, 0x00A7,
	0x00A8, 0x00A9, 0x00AA, 0x00AB, 0x00AC, 0x00AD, 0x00AE, 0x00AF,
	0x00B0, 0x00B1, 0x00B2, 0x00B3, 0x00B4, 0x00B5, 0x00B6, 0x00B7,
	0x00B8, 0x00B9, 0x00BA, 0x00BB, 0x00BC, 0x00BD, 0x00BE, 0x00BF,
	0x00C0, 0x00C1, 0x00C2, 0x00C3, 0x00C4, 0x00C5, 0x00C6, 0x00C7,
	0x00C8, 0x00C9, 0x00CA, 0x00CB, 0x00CC, 0x00CD, 0x00CE, 0x00CF,
	0x00D0, 0x00D1, 0x00D2, 0x00D3, 0x00D4, 0x00D5, 0x00D6, 0x00D7,
	0x00D8, 0x00D9, 0x00DA, 0x00DB, 0x00DC, 0x00DD, 0x00DE, 0x00DF,
	0x00E0, 0x00E1, 0x00E2, 0x00E3, 0x00E4, 0x00E5, 0x00E6, 0x00E7,
	0x00E8, 0x00E9, 0x00EA, 0x00EB, 0x00EC, 0x00ED, 0x00EE, 0x00EF,
	0x00F0, 0x00F1, 0x00F2, 0x00F3, 0x00F4, 0x00F5, 0x00F6, 0x00F7,
	0x00F8, 0x00F9, 0x00FA, 0x00FB, 0x00FC, 0x00FD, 0x00FE, 0x00FF,
}

var macRomanHigh = [128]rune{
	0x00C4, 0x00C5, 0x00C7, 0x00C9, 0x00D1, 0x00D6, 0x00DC, 0x00E1,
	0x00E0, 0x00E2, 0x00E4, 0x00E3, 0x00E5, 0x00E7, 0x00E9, 0x00E8,
	0x00EA, 0x00EB, 0x00ED, 0x00EC, 0x00EE, 0x00EF, 0x00F1, 0x00F3,
	0x00F2, 0x00F4, 0x00F6, 0x00F5, 0x00FA, 0x00F9, 0x00FB, 0x00FC,
	0x2020, 0x00B0, 0x00A2, 0x00A3, 0x00A7, 0x2022, 0x00B6, 0x00DF,
	0x00AE, 0x00A9, 0x2122, 0x00B4, 0x00A8, 0x2260, 0x00C6, 0x00D8,
	0x221E, 0x00B1, 0x2264, 0x2265, 0x00A5, 0x00B5, 0x2202, 0x2211,
	0x220F, 0x03C0, 0x222B, 0x00AA, 0x00BA, 0x03A9, 0x00E6, 0x00F8,
	0x00BF, 0x00A1, 0x00AC, 0x221A, 0x0192, 0x2248, 0x2206, 0x00AB,
	0x00BB, 0x2026, 0x00A0, 0x00C0, 0x00C3, 0x00D5, 0x0152, 0x0153,
	0x2013, 0x2014, 0x201C, 0x201D, 0x2018, 0x2019, 0x00F7, 0x25CA,
	0x00FF, 0x0178, 0x2044, 0x20AC, 0x2039, 0x203A, 0xFB01, 0xFB02,
	0x2021, 0x00B7, 0x201A, 0x201E, 0x2030, 0x00C2, 0x00CA, 0x00C1,
	0x00CB, 0x00C8, 0x00CD, 0x00CE, 0x00CF, 0x00CC, 0x00D3, 0x00D4,
	0xF8FF, 0x00D2, 0x00DA, 0x00DB, 0x00D9, 0x0131, 0x02C6, 0x02DC,
	0x00AF, 0x02D8, 0x02D9, 0x02DA, 0x00B8, 0x02DD, 0x02DB, 0x02C7,
}

var pdfDocHigh = [128]rune{
	0x2022, 0x2020, 0x2021, 0x2026, 0x2014, 0x2013, 0x0192, 0x2044,
	0x2039, 0x203A, 0x2212, 0x2030, 0x201E, 0x201C, 0x201D, 0x2018,
	0x2019, 0x201A, 0x2122, 0xFB01, 0xFB02, 0x0141, 0x0152, 0x0160,
	0x0178, 0x017D, 0x0131, 0x0142, 0x0153, 0x0161, 0x017E, 0xFFFD,
	0x20AC, 0x00A1, 0x00A2, 0x00A3, 0x00A4, 0x00A5, 0x00A6, 0x00A7,
	0x00A8, 0x00A9, 0x00AA, 0x00AB, 0x00AC, 0x00AD, 0x00AE, 0x00AF,
	0x00B0, 0x00B1, 0x00B2, 0x00B3, 0x00B4, 0x00B5, 0x00B6, 0x00B7,
	0x00B8, 0x00B9, 0x00BA, 0x00BB, 0x00BC, 0x00BD, 0x00BE, 0x00BF,
	0x00C0, 0x00C1, 0x00C2, 0x00C3, 0x00C4, 0x00C5, 0x00C6, 0x00C7,
	0x00C8, 0x00C9, 0x00CA, 0x00CB, 0x00CC, 0x00CD, 0x00CE, 0x00CF,
	0x00D0, 0x00D1, 0x00D2, 0x00D3, 0x00D4, 0x00D5, 0x00D6, 0x00D7,
	0x00D8, 0x00D9, 0x00DA, 0x00DB, 0x00DC, 0x00DD, 0x00DE, 0x00DF,
	0x00E0, 0x00E1, 0x00E2, 0x00E3, 0x00E4, 0x00E5, 0x00E6, 0x00E7,
	0x00E8, 0x00E9, 0x00EA, 0x00EB, 0x00EC, 0x00ED, 0x00EE, 0x00EF,
	0x00F0, 0x00F1, 0x00F2, 0x00F3, 0x00F4, 0x00F5, 0x00F6, 0x00F7,
	0x00F8, 0x00F9, 0x00FA, 0x00FB, 0x00FC, 0x00FD, 0x00FE, 0x00FF,
}

var pdfGlyphRunes = map[string]rune{
	"space": ' ', "exclam": '!', "quotedbl": '"', "numbersign": '#', "dollar": '$',
	"percent": '%', "ampersand": '&', "quotesingle": '\'', "parenleft": '(', "parenright": ')',
	"asterisk": '*', "plus": '+', "comma": ',', "hyphen": '-', "period": '.', "slash": '/',
	"zero": '0', "one": '1', "two": '2', "three": '3', "four": '4', "five": '5',
	"six": '6', "seven": '7', "eight": '8', "nine": '9', "colon": ':', "semicolon": ';',
	"less": '<', "equal": '=', "greater": '>', "question": '?', "at": '@',
	"bracketleft": '[', "backslash": '\\', "bracketright": ']', "asciicircum": '^',
	"underscore": '_', "grave": '`', "braceleft": '{', "bar": '|', "braceright": '}',
	"asciitilde": '~', "bullet": 0x2022, "endash": 0x2013, "emdash": 0x2014,
	"quoteleft": 0x2018, "quoteright": 0x2019, "quotedblleft": 0x201C, "quotedblright": 0x201D,
	"ellipsis": 0x2026, "Euro": 0x20AC, "trademark": 0x2122, "copyright": 0x00A9,
	"registered": 0x00AE, "degree": 0x00B0, "plusminus": 0x00B1, "minus": 0x2212,
	"multiply": 0x00D7, "divide": 0x00F7, "section": 0x00A7, "paragraph": 0x00B6,
	"fi": 0xFB01, "fl": 0xFB02, "nbspace": ' ', "nonbreakingspace": ' ',
}

func pdfEncodingTable(name string) [256]rune {
	var table [256]rune
	for i := range 128 {
		table[i] = rune(i)
	}
	var high *[128]rune
	switch name {
	case "MacRomanEncoding":
		high = &macRomanHigh
	case "PDFDocEncoding":
		high = &pdfDocHigh
	default:
		high = &winAnsiHigh
	}
	for i := range 128 {
		table[128+i] = high[i]
	}
	return table
}

func glyphNameToRune(name string) (rune, bool) {
	if len(name) == 1 {
		return rune(name[0]), true
	}
	if r, ok := pdfGlyphRunes[name]; ok {
		return r, true
	}
	if strings.HasPrefix(name, "uni") && len(name) == 7 {
		if b, err := hex.DecodeString(name[3:]); err == nil && len(b) == 2 {
			return rune(binary.BigEndian.Uint16(b)), true
		}
	}
	return 0, false
}

func defaultPDFFont() *pdfFont {
	return &pdfFont{encoding: pdfEncodingTable("WinAnsiEncoding")}
}

func (f *pdfFont) decodeInto(raw []byte, out *strings.Builder, maxOut int) (bool, error) {
	if len(raw) == 0 {
		return false, nil
	}
	startLen := out.Len()
	if len(raw) >= 2 && raw[0] == 0xFE && raw[1] == 0xFF {
		if err := decodeUTF16BEInto(raw[2:], out, maxOut); err != nil {
			return false, err
		}
		return out.Len() > startLen, nil
	}
	if bytes.HasPrefix(raw, utf8BOM) && utf8.Valid(raw[len(utf8BOM):]) {
		body := raw[len(utf8BOM):]
		if len(body) > maxOut-out.Len() {
			return false, Errorf(ErrorCodeSourceTooLarge, "extracted PDF exceeds %d bytes", maxOut)
		}
		out.Write(body)
		return out.Len() > startLen, nil
	}
	if f != nil && f.cmap != nil {
		return f.cmap.decodeInto(raw, out, maxOut)
	}
	enc := &pdfFont{encoding: pdfEncodingTable("WinAnsiEncoding")}
	if f != nil {
		enc = f
	}
	for _, b := range raw {
		r := enc.encoding[b]
		if r == 0 {
			continue
		}
		if utf8.RuneLen(r) > maxOut-out.Len() {
			return false, Errorf(ErrorCodeSourceTooLarge, "extracted PDF exceeds %d bytes", maxOut)
		}
		out.WriteRune(r)
	}
	return out.Len() > startLen, nil
}

func decodeUTF16BE(data []byte) string {
	pairs := len(data) / 2
	if pairs == 0 {
		return ""
	}
	units := make([]uint16, pairs)
	for i := range pairs {
		units[i] = binary.BigEndian.Uint16(data[2*i : 2*i+2])
	}
	return string(utf16.Decode(units))
}

func decodeUTF16BEInto(data []byte, out *strings.Builder, maxOut int) error {
	pairs := len(data) / 2
	if pairs == 0 {
		return nil
	}
	for i := 0; i < pairs; i++ {
		u1 := binary.BigEndian.Uint16(data[2*i : 2*i+2])
		var r rune
		if utf16.IsSurrogate(rune(u1)) && i+1 < pairs {
			u2 := binary.BigEndian.Uint16(data[2*(i+1) : 2*(i+1)+2])
			r = utf16.DecodeRune(rune(u1), rune(u2))
			if r != utf8.RuneError {
				i++
			}
		} else {
			r = rune(u1)
		}
		if utf8.RuneLen(r) > maxOut-out.Len() {
			return Errorf(ErrorCodeSourceTooLarge, "extracted PDF exceeds %d bytes", maxOut)
		}
		out.WriteRune(r)
	}
	return nil
}

func (c *pdfCMap) decodeInto(raw []byte, out *strings.Builder, maxOut int) (bool, error) {
	startLen := out.Len()
	for i := 0; i < len(raw); {
		if c.hasTwo && i+1 < len(raw) {
			code2 := uint64(raw[i])<<8 | uint64(raw[i+1])
			if mapped, ok := c.two[code2]; ok {
				if len(mapped) > maxOut-out.Len() {
					return false, Errorf(ErrorCodeSourceTooLarge, "extracted PDF exceeds %d bytes", maxOut)
				}
				out.WriteString(mapped)
				i += 2
				continue
			}
		}
		if mapped, ok := c.single[uint64(raw[i])]; ok {
			if len(mapped) > maxOut-out.Len() {
				return false, Errorf(ErrorCodeSourceTooLarge, "extracted PDF exceeds %d bytes", maxOut)
			}
			out.WriteString(mapped)
			i++
			continue
		}
		if c.hasTwo && i+1 < len(raw) {
			r := rune(uint16(raw[i])<<8 | uint16(raw[i+1]))
			if utf8.RuneLen(r) > maxOut-out.Len() {
				return false, Errorf(ErrorCodeSourceTooLarge, "extracted PDF exceeds %d bytes", maxOut)
			}
			out.WriteRune(r)
			i += 2
			continue
		}
		r := winAnsiHighOrASCII(raw[i])
		if utf8.RuneLen(r) > maxOut-out.Len() {
			return false, Errorf(ErrorCodeSourceTooLarge, "extracted PDF exceeds %d bytes", maxOut)
		}
		out.WriteRune(r)
		i++
	}
	return out.Len() > startLen, nil
}

func winAnsiHighOrASCII(b byte) rune {
	if b < 128 {
		return rune(b)
	}
	return winAnsiHigh[b-128]
}

func parseToUnicodeCMap(ctx context.Context, data []byte) (*pdfCMap, bool, error) {
	cmap := &pdfCMap{
		single: make(map[uint64]string),
		two:    make(map[uint64]string),
	}
	lex := &pdfLexer{data: data}
	tokens := 0
	for {
		tokens++
		if tokens%512 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, false, err
			}
		}
		tok, ok := lex.next()
		if !ok {
			break
		}
		if tok.kind != pdfTokWord {
			continue
		}
		switch tok.str {
		case "beginbfchar":
			if err := parseCMapBFChar(ctx, lex, cmap); err != nil {
				return nil, false, err
			}
		case "beginbfrange":
			if err := parseCMapBFRange(ctx, lex, cmap); err != nil {
				return nil, false, err
			}
		}
	}
	if len(cmap.single) == 0 && len(cmap.two) == 0 {
		return nil, false, nil
	}
	return cmap, true, nil
}

func parseCMapBFChar(ctx context.Context, lex *pdfLexer, cmap *pdfCMap) error {
	steps := 0
	for {
		steps++
		if steps%256 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		src, ok := lex.next()
		if !ok || (src.kind == pdfTokWord && src.str == "endbfchar") {
			return nil
		}
		if src.kind != pdfTokHex {
			continue
		}
		dst, ok := lex.next()
		if !ok || (dst.kind == pdfTokWord && dst.str == "endbfchar") {
			return nil
		}
		if dst.kind != pdfTokHex {
			continue
		}
		target, err := decodeCMapTarget(dst.raw)
		if err != nil {
			return err
		}
		if err := cmap.put(src.raw, target); err != nil {
			return err
		}
	}
}

func parseCMapBFRange(ctx context.Context, lex *pdfLexer, cmap *pdfCMap) error {
	steps := 0
	for {
		steps++
		if steps%256 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		lo, ok := lex.next()
		if !ok || (lo.kind == pdfTokWord && lo.str == "endbfrange") {
			return nil
		}
		if lo.kind != pdfTokHex {
			continue
		}
		hi, ok := lex.next()
		if !ok || (hi.kind == pdfTokWord && hi.str == "endbfrange") {
			return nil
		}
		if hi.kind != pdfTokHex {
			continue
		}
		loVal, okLo := hexBytesToUint32(lo.raw)
		hiVal, okHi := hexBytesToUint32(hi.raw)
		if !okLo || !okHi || hiVal < loVal || hiVal-loVal > maxPDFCMapRangeSpan {
			continue
		}
		dst, ok := lex.next()
		if !ok || (dst.kind == pdfTokWord && dst.str == "endbfrange") {
			return nil
		}
		switch dst.kind {
		case pdfTokHex:
			if len(dst.raw) > maxPDFCMapTargetBytes*2 {
				return Errorf(ErrorCodeSourceTooLarge, "PDF ToUnicode CMap target exceeds limit")
			}
			base := append([]byte(nil), dst.raw...)
			for code := uint64(loVal); code <= uint64(hiVal); code++ {
				if (code-uint64(loVal))%256 == 0 {
					if err := ctx.Err(); err != nil {
						return err
					}
				}
				target, err := decodeCMapTarget(base)
				if err != nil {
					return err
				}
				if err := cmap.putCode(code, len(lo.raw), target); err != nil {
					return err
				}
				incrementBigEndian(base)
			}
		case pdfTokArrayStart:
			for code := uint64(loVal); code <= uint64(hiVal); code++ {
				if (code-uint64(loVal))%256 == 0 {
					if err := ctx.Err(); err != nil {
						return err
					}
				}
				elem, ok := lex.next()
				if !ok || elem.kind == pdfTokArrayEnd {
					break
				}
				if elem.kind == pdfTokHex {
					target, err := decodeCMapTarget(elem.raw)
					if err != nil {
						return err
					}
					if err := cmap.putCode(code, len(lo.raw), target); err != nil {
						return err
					}
				}
			}
		default:
		}
	}
}

func (c *pdfCMap) put(src []byte, dst string) error {
	code, ok := hexBytesToUint32(src)
	if !ok {
		return nil
	}
	return c.putCode(uint64(code), len(src), dst)
}

func (c *pdfCMap) putCode(code uint64, width int, dst string) error {
	if len(dst) > maxPDFCMapTargetBytes {
		return Errorf(ErrorCodeSourceTooLarge, "PDF ToUnicode CMap target exceeds limit")
	}
	if width >= 2 {
		if _, exists := c.two[code]; !exists {
			if c.entries >= maxPDFCMapEntries {
				return Errorf(ErrorCodeSourceTooLarge, "PDF ToUnicode CMap exceeds entry limit")
			}
			c.entries++
		}
		c.two[code] = dst
		c.hasTwo = true
		return nil
	}
	if _, exists := c.single[code]; !exists {
		if c.entries >= maxPDFCMapEntries {
			return Errorf(ErrorCodeSourceTooLarge, "PDF ToUnicode CMap exceeds entry limit")
		}
		c.entries++
	}
	c.single[code] = dst
	return nil
}

func hexBytesToUint32(raw []byte) (uint32, bool) {
	if len(raw) == 0 || len(raw) > 4 {
		return 0, false
	}
	var v uint32
	for _, b := range raw {
		v = v<<8 | uint32(b)
	}
	return v, true
}

func decodeCMapTarget(raw []byte) (string, error) {
	if len(raw) > maxPDFCMapTargetBytes*2 {
		return "", Errorf(ErrorCodeSourceTooLarge, "PDF ToUnicode CMap target exceeds limit")
	}
	if len(raw) == 0 {
		return "", nil
	}
	if len(raw) == 1 {
		return string(rune(raw[0])), nil
	}
	var decoded string
	if len(raw)%2 == 1 {
		padded := make([]byte, len(raw)+1)
		copy(padded[1:], raw)
		decoded = decodeUTF16BE(padded)
	} else {
		decoded = decodeUTF16BE(raw)
	}
	if len(decoded) > maxPDFCMapTargetBytes {
		return "", Errorf(ErrorCodeSourceTooLarge, "PDF ToUnicode CMap target exceeds limit")
	}
	return decoded, nil
}

func incrementBigEndian(b []byte) {
	for i := len(b) - 1; i >= 0; i-- {
		b[i]++
		if b[i] != 0 {
			return
		}
	}
}
