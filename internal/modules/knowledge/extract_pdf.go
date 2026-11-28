package knowledge

import (
	"bytes"
	"compress/zlib"
	"context"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	maxPDFPages             = 500
	maxPDFObjects           = 50000
	maxPDFRecursion         = 32
	maxPDFDecompressedBytes = 2 * MaxSourceBytes
	maxPDFOutputBytes       = MaxSourceBytes
	maxPDFHeaderScanBytes   = 1024
	maxPDFXRefChainSteps    = 64
	maxPDFPredictorRowBytes = 1 << 20
	pdfTJWordGapThreshold   = -120.0
)

type pdfTokKind int

const (
	pdfTokEOF pdfTokKind = iota
	pdfTokWord
	pdfTokName
	pdfTokString
	pdfTokHex
	pdfTokNumber
	pdfTokArrayStart
	pdfTokArrayEnd
	pdfTokDictStart
	pdfTokDictEnd
)

type pdfToken struct {
	kind pdfTokKind
	str  string
	raw  []byte
	num  float64
	i64  int64
	isI  bool
}

type pdfLexer struct {
	data []byte
	pos  int
}

func isPDFSpace(b byte) bool {
	return b == 0 || b == '\t' || b == '\n' || b == '\f' || b == '\r' || b == ' '
}

func isPDFDelimiter(b byte) bool {
	switch b {
	case '(', ')', '<', '>', '[', ']', '{', '}', '/', '%':
		return true
	}
	return false
}

func (l *pdfLexer) skipWhitespaceAndComments() {
	for l.pos < len(l.data) {
		b := l.data[l.pos]
		if isPDFSpace(b) {
			l.pos++
			continue
		}
		if b == '%' {
			for l.pos < len(l.data) && l.data[l.pos] != '\n' && l.data[l.pos] != '\r' {
				l.pos++
			}
			continue
		}
		break
	}
}

func (l *pdfLexer) next() (pdfToken, bool) {
	l.skipWhitespaceAndComments()
	if l.pos >= len(l.data) {
		return pdfToken{kind: pdfTokEOF}, false
	}
	b := l.data[l.pos]
	switch b {
	case '[':
		l.pos++
		return pdfToken{kind: pdfTokArrayStart}, true
	case ']':
		l.pos++
		return pdfToken{kind: pdfTokArrayEnd}, true
	case '(':
		return l.readLiteralString(), true
	case '<':
		if l.pos+1 < len(l.data) && l.data[l.pos+1] == '<' {
			l.pos += 2
			return pdfToken{kind: pdfTokDictStart}, true
		}
		return l.readHexString(), true
	case '>':
		if l.pos+1 < len(l.data) && l.data[l.pos+1] == '>' {
			l.pos += 2
			return pdfToken{kind: pdfTokDictEnd}, true
		}
		l.pos++
		return pdfToken{kind: pdfTokWord, str: ">"}, true
	case '/':
		return l.readName(), true
	case '{', '}', ')':
		l.pos++
		return pdfToken{kind: pdfTokWord, str: string(b)}, true
	}
	return l.readWordOrNumber(), true
}

func (l *pdfLexer) readName() pdfToken {
	l.pos++
	var out bytes.Buffer
	for l.pos < len(l.data) {
		b := l.data[l.pos]
		if isPDFSpace(b) || isPDFDelimiter(b) {
			break
		}
		if b == '#' && l.pos+2 < len(l.data) {
			if hi, ok1 := hexNibble(l.data[l.pos+1]); ok1 {
				if lo, ok2 := hexNibble(l.data[l.pos+2]); ok2 {
					out.WriteByte(hi<<4 | lo)
					l.pos += 3
					continue
				}
			}
		}
		out.WriteByte(b)
		l.pos++
	}
	return pdfToken{kind: pdfTokName, str: out.String()}
}

func (l *pdfLexer) readLiteralString() pdfToken {
	l.pos++
	var out bytes.Buffer
	depth := 1
	for l.pos < len(l.data) && depth > 0 {
		b := l.data[l.pos]
		l.pos++
		switch b {
		case '(':
			depth++
			out.WriteByte(b)
		case ')':
			depth--
			if depth > 0 {
				out.WriteByte(b)
			}
		case '\\':
			if l.pos >= len(l.data) {
				break
			}
			esc := l.data[l.pos]
			l.pos++
			switch esc {
			case 'n':
				out.WriteByte('\n')
			case 'r':
				out.WriteByte('\r')
			case 't':
				out.WriteByte('\t')
			case 'b':
				out.WriteByte('\b')
			case 'f':
				out.WriteByte('\f')
			case '(', ')', '\\':
				out.WriteByte(esc)
			case '\r':
				if l.pos < len(l.data) && l.data[l.pos] == '\n' {
					l.pos++
				}
			case '\n':
			default:
				if esc >= '0' && esc <= '7' {
					val := int(esc - '0')
					for range 2 {
						if l.pos < len(l.data) && l.data[l.pos] >= '0' && l.data[l.pos] <= '7' {
							val = val*8 + int(l.data[l.pos]-'0')
							l.pos++
						} else {
							break
						}
					}
					out.WriteByte(byte(val & 0xFF))
				} else {
					out.WriteByte(esc)
				}
			}
		case '\r':
			if l.pos < len(l.data) && l.data[l.pos] == '\n' {
				l.pos++
			}
			out.WriteByte('\n')
		default:
			out.WriteByte(b)
		}
	}
	return pdfToken{kind: pdfTokString, raw: out.Bytes()}
}

func (l *pdfLexer) readHexString() pdfToken {
	l.pos++
	var nibbles []byte
	for l.pos < len(l.data) {
		b := l.data[l.pos]
		l.pos++
		if b == '>' {
			break
		}
		if n, ok := hexNibble(b); ok {
			nibbles = append(nibbles, n)
		}
	}
	if len(nibbles)%2 == 1 {
		nibbles = append(nibbles, 0)
	}
	out := make([]byte, len(nibbles)/2)
	for i := range out {
		out[i] = nibbles[2*i]<<4 | nibbles[2*i+1]
	}
	return pdfToken{kind: pdfTokHex, raw: out}
}

func (l *pdfLexer) readWordOrNumber() pdfToken {
	start := l.pos
	for l.pos < len(l.data) && !isPDFSpace(l.data[l.pos]) && !isPDFDelimiter(l.data[l.pos]) {
		l.pos++
	}
	word := string(l.data[start:l.pos])
	if i64, err := strconv.ParseInt(word, 10, 64); err == nil {
		return pdfToken{kind: pdfTokNumber, str: word, i64: i64, num: float64(i64), isI: true}
	}
	if f64, err := strconv.ParseFloat(word, 64); err == nil && !math.IsNaN(f64) && !math.IsInf(f64, 0) {
		return pdfToken{kind: pdfTokNumber, str: word, num: f64}
	}
	return pdfToken{kind: pdfTokWord, str: word}
}

func hexNibble(b byte) (byte, bool) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', true
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10, true
	case b >= 'A' && b <= 'F':
		return b - 'A' + 10, true
	}
	return 0, false
}

type (
	pdfNull   struct{}
	pdfBool   bool
	pdfInt    int64
	pdfFloat  float64
	pdfName   string
	pdfString []byte
	pdfArray  []any
	pdfDict   map[string]any
	pdfRef    struct {
		num int
		gen int
	}
	pdfStream struct {
		dict pdfDict
		raw  []byte
	}
)

type pdfXRefEntry struct {
	kind   int
	offset int64
	gen    int
	objStm int
	index  int
}

type pdfParser struct {
	data              []byte
	xref              map[int]pdfXRefEntry
	trailer           pdfDict
	objects           map[int]any
	objStms           map[int]map[int][]byte
	resolving         map[int]bool
	loadingObjStm     map[int]bool
	decompressedBytes int64
}

func extractPDF(ctx context.Context, data []byte) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	headerScan := min(len(data), maxPDFHeaderScanBytes)
	if !bytes.Contains(data[:headerScan], []byte("%PDF-")) {
		return "", Errorf(ErrorCodeSourceUnsupported, "PDF header is missing")
	}
	parser := &pdfParser{
		data:          data,
		xref:          make(map[int]pdfXRefEntry),
		objects:       make(map[int]any),
		objStms:       make(map[int]map[int][]byte),
		resolving:     make(map[int]bool),
		loadingObjStm: make(map[int]bool),
	}
	if err := parser.loadXRefChain(ctx); err != nil {
		return "", err
	}
	if enc, ok := parser.trailer["Encrypt"]; ok && enc != nil {
		if _, isNull := enc.(pdfNull); !isNull {
			return "", Errorf(ErrorCodeSourceUnsupported, "encrypted PDF documents are not supported")
		}
	}
	rootObj, err := parser.resolve(ctx, parser.trailer["Root"], 0)
	if err != nil {
		return "", err
	}
	rootDict, ok := rootObj.(pdfDict)
	if !ok {
		return "", Errorf(ErrorCodeSourceUnsupported, "PDF root catalog is missing")
	}
	pagesObj, err := parser.resolve(ctx, rootDict["Pages"], 0)
	if err != nil {
		return "", err
	}
	pagesDict, ok := pagesObj.(pdfDict)
	if !ok {
		return "", Errorf(ErrorCodeSourceUnsupported, "PDF page tree is missing")
	}

	var pages []pdfPageNode
	visited := make(map[int]bool)
	if err := parser.collectPages(ctx, pagesDict, nil, visited, &pages, 0); err != nil {
		return "", err
	}
	if len(pages) == 0 {
		return "", Errorf(ErrorCodeSourceUnsupported, "source has no readable text")
	}

	var out strings.Builder
	for i := range pages {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		pageText, err := parser.extractPageText(ctx, &pages[i])
		if err != nil {
			return "", err
		}
		trimmed := strings.TrimSpace(pageText)
		if trimmed == "" {
			continue
		}
		if out.Len() > 0 {
			out.WriteString("\n\n")
		}
		out.WriteString(trimmed)
		if out.Len() > maxPDFOutputBytes {
			return "", Errorf(ErrorCodeSourceTooLarge, "extracted PDF exceeds %d bytes", maxPDFOutputBytes)
		}
	}
	result := strings.TrimSpace(out.String())
	if result == "" {
		return "", Errorf(ErrorCodeSourceUnsupported, "source has no readable text")
	}
	if !utf8.ValidString(result) {
		result = strings.ToValidUTF8(result, "")
	}
	if strings.TrimSpace(result) == "" {
		return "", Errorf(ErrorCodeSourceUnsupported, "source has no readable text")
	}
	return result, nil
}

type pdfPageNode struct {
	dict      pdfDict
	resources pdfDict
}

func (p *pdfParser) loadXRefChain(ctx context.Context) error {
	startOffset, ok := findLastStartXRef(p.data)
	if !ok {
		return Errorf(ErrorCodeSourceUnsupported, "PDF startxref is missing or invalid")
	}
	visited := make(map[int64]bool)
	offset := startOffset
	for step := range maxPDFXRefChainSteps {
		if err := ctx.Err(); err != nil {
			return err
		}
		if offset < 0 || offset >= int64(len(p.data)) {
			return Errorf(ErrorCodeSourceUnsupported, "PDF xref offset is out of range")
		}
		if visited[offset] {
			return Errorf(ErrorCodeSourceUnsupported, "PDF xref chain contains a cycle")
		}
		visited[offset] = true

		trailer, err := p.parseXRefAt(ctx, int(offset))
		if err != nil {
			return err
		}
		if step == 0 {
			p.trailer = trailer
		} else {
			for k, v := range trailer {
				if _, exists := p.trailer[k]; !exists {
					p.trailer[k] = v
				}
			}
		}
		prev, hasPrev := asInt64(trailer["Prev"])
		if !hasPrev {
			return nil
		}
		offset = prev
	}
	return Errorf(ErrorCodeSourceUnsupported, "PDF xref chain exceeds maximum depth")
}

func findLastStartXRef(data []byte) (int64, bool) {
	needle := []byte("startxref")
	pos := len(data)
	for pos > 0 {
		idx := bytes.LastIndex(data[:pos], needle)
		if idx < 0 {
			return 0, false
		}
		lex := &pdfLexer{data: data, pos: idx + len(needle)}
		tok, ok := lex.next()
		if ok && tok.kind == pdfTokNumber && tok.isI && tok.i64 >= 0 {
			return tok.i64, true
		}
		pos = idx
	}
	return 0, false
}

func (p *pdfParser) parseXRefAt(ctx context.Context, offset int) (pdfDict, error) {
	lex := &pdfLexer{data: p.data, pos: offset}
	tok, ok := lex.next()
	if !ok {
		return nil, Errorf(ErrorCodeSourceUnsupported, "PDF xref section is truncated")
	}
	if tok.kind == pdfTokWord && tok.str == "xref" {
		return p.parseClassicXRef(lex)
	}
	if tok.kind == pdfTokNumber && tok.isI {
		return p.parseXRefStream(ctx, offset)
	}
	return nil, Errorf(ErrorCodeSourceUnsupported, "PDF xref section is malformed")
}

func (p *pdfParser) parseClassicXRef(lex *pdfLexer) (pdfDict, error) {
	for {
		tok, ok := lex.next()
		if !ok {
			return nil, Errorf(ErrorCodeSourceUnsupported, "PDF trailer is missing")
		}
		if tok.kind == pdfTokWord && tok.str == "trailer" {
			val, err := parsePDFValue(lex, 0)
			if err != nil {
				return nil, err
			}
			dict, ok := val.(pdfDict)
			if !ok {
				return nil, Errorf(ErrorCodeSourceUnsupported, "PDF trailer dictionary is malformed")
			}
			return dict, nil
		}
		if tok.kind != pdfTokNumber || !tok.isI || tok.i64 < 0 {
			return nil, Errorf(ErrorCodeSourceUnsupported, "PDF xref subsection header is malformed")
		}
		countTok, ok := lex.next()
		if !ok || countTok.kind != pdfTokNumber || !countTok.isI || countTok.i64 < 0 || countTok.i64 > maxPDFObjects {
			return nil, Errorf(ErrorCodeSourceUnsupported, "PDF xref subsection count is invalid")
		}
		first := tok.i64
		count := countTok.i64
		for i := range count {
			offTok, ok1 := lex.next()
			genTok, ok2 := lex.next()
			flagTok, ok3 := lex.next()
			if !ok1 || !ok2 || !ok3 || offTok.kind != pdfTokNumber || !offTok.isI || genTok.kind != pdfTokNumber || !genTok.isI || flagTok.kind != pdfTokWord {
				return nil, Errorf(ErrorCodeSourceUnsupported, "PDF xref entry is malformed")
			}
			if first > maxPDFObjects*10 || i > maxPDFObjects*10-first {
				return nil, Errorf(ErrorCodeSourceTooLarge, "PDF object number exceeds limit")
			}
			objNum := int(first + i)
			if flagTok.str == "n" {
				if _, exists := p.xref[objNum]; !exists {
					if len(p.xref) >= maxPDFObjects {
						return nil, Errorf(ErrorCodeSourceTooLarge, "PDF object count exceeds %d", maxPDFObjects)
					}
					p.xref[objNum] = pdfXRefEntry{kind: 1, offset: offTok.i64, gen: int(genTok.i64)}
				}
			}
		}
	}
}

func (p *pdfParser) parseXRefStream(ctx context.Context, offset int) (pdfDict, error) {
	obj, err := p.parseIndirectObjectAt(offset)
	if err != nil {
		return nil, err
	}
	stream, ok := obj.(pdfStream)
	if !ok {
		return nil, Errorf(ErrorCodeSourceUnsupported, "PDF xref stream is malformed")
	}
	decoded, err := p.decodeStream(ctx, &stream, 0)
	if err != nil {
		return nil, err
	}
	wArr, ok := stream.dict["W"].(pdfArray)
	if !ok || len(wArr) != 3 {
		return nil, Errorf(ErrorCodeSourceUnsupported, "PDF xref stream /W array is invalid")
	}
	var w [3]int
	for i := range 3 {
		v, ok := asInt64(wArr[i])
		if !ok || v < 0 || v > 8 {
			return nil, Errorf(ErrorCodeSourceUnsupported, "PDF xref stream /W entry is invalid")
		}
		w[i] = int(v)
	}
	rowSize := w[0] + w[1] + w[2]
	if rowSize <= 0 {
		return nil, Errorf(ErrorCodeSourceUnsupported, "PDF xref stream row width is zero")
	}
	sizeVal, ok := asInt64(stream.dict["Size"])
	if !ok || sizeVal < 0 {
		return nil, Errorf(ErrorCodeSourceUnsupported, "PDF xref stream /Size is invalid")
	}
	var indexPairs []int64
	if idxArr, hasIdx := stream.dict["Index"].(pdfArray); hasIdx {
		if len(idxArr)%2 != 0 {
			return nil, Errorf(ErrorCodeSourceUnsupported, "PDF xref stream /Index is invalid")
		}
		indexPairs = make([]int64, 0, len(idxArr))
		for _, elem := range idxArr {
			v, ok := asInt64(elem)
			if !ok || v < 0 {
				return nil, Errorf(ErrorCodeSourceUnsupported, "PDF xref stream /Index entry is invalid")
			}
			indexPairs = append(indexPairs, v)
		}
	} else {
		indexPairs = []int64{0, sizeVal}
	}

	pos := 0
	for pair := 0; pair < len(indexPairs); pair += 2 {
		first := indexPairs[pair]
		count := indexPairs[pair+1]
		if count > maxPDFObjects {
			return nil, Errorf(ErrorCodeSourceTooLarge, "PDF object count exceeds %d", maxPDFObjects)
		}
		for i := range count {
			if pos+rowSize > len(decoded) {
				return nil, Errorf(ErrorCodeSourceUnsupported, "PDF xref stream is truncated")
			}
			f0 := readBigEndianField(decoded[pos:pos+w[0]], 1)
			pos += w[0]
			f1 := readBigEndianField(decoded[pos:pos+w[1]], 0)
			pos += w[1]
			f2 := readBigEndianField(decoded[pos:pos+w[2]], 0)
			pos += w[2]

			if first > maxPDFObjects*10 || i > maxPDFObjects*10-first {
				return nil, Errorf(ErrorCodeSourceTooLarge, "PDF object number exceeds limit")
			}
			objNum := int(first + i)
			if _, exists := p.xref[objNum]; exists {
				continue
			}
			switch f0 {
			case 1:
				if len(p.xref) >= maxPDFObjects {
					return nil, Errorf(ErrorCodeSourceTooLarge, "PDF object count exceeds %d", maxPDFObjects)
				}
				p.xref[objNum] = pdfXRefEntry{kind: 1, offset: f1, gen: int(f2)}
			case 2:
				if len(p.xref) >= maxPDFObjects {
					return nil, Errorf(ErrorCodeSourceTooLarge, "PDF object count exceeds %d", maxPDFObjects)
				}
				p.xref[objNum] = pdfXRefEntry{kind: 2, objStm: int(f1), index: int(f2)}
			}
		}
	}
	return stream.dict, nil
}

func readBigEndianField(b []byte, defaultVal int64) int64 {
	if len(b) == 0 {
		return defaultVal
	}
	var v int64
	for _, x := range b {
		v = v<<8 | int64(x)
	}
	return v
}

func (p *pdfParser) parseIndirectObjectAt(offset int) (any, error) {
	if offset < 0 || offset >= len(p.data) {
		return nil, Errorf(ErrorCodeSourceUnsupported, "PDF object offset is out of range")
	}
	lex := &pdfLexer{data: p.data, pos: offset}
	t1, ok1 := lex.next()
	t2, ok2 := lex.next()
	t3, ok3 := lex.next()
	if !ok1 || !ok2 || !ok3 || t1.kind != pdfTokNumber || t2.kind != pdfTokNumber || t3.kind != pdfTokWord || t3.str != "obj" {
		return nil, Errorf(ErrorCodeSourceUnsupported, "PDF indirect object header is malformed")
	}
	val, err := parsePDFValue(lex, 0)
	if err != nil {
		return nil, err
	}
	dict, isDict := val.(pdfDict)
	if !isDict {
		return val, nil
	}
	savedPos := lex.pos
	nextTok, ok := lex.next()
	if !ok || nextTok.kind != pdfTokWord || nextTok.str != "stream" {
		lex.pos = savedPos
		return dict, nil
	}
	streamStart := lex.pos
	if streamStart < len(p.data) && p.data[streamStart] == '\r' {
		streamStart++
	}
	if streamStart < len(p.data) && p.data[streamStart] == '\n' {
		streamStart++
	}
	var raw []byte
	if length, hasLen := asInt64(dict["Length"]); hasLen && length >= 0 && length <= int64(len(p.data)-streamStart) {
		raw = p.data[streamStart : streamStart+int(length)]
	} else {
		endIdx := bytes.Index(p.data[streamStart:], []byte("endstream"))
		if endIdx < 0 {
			return nil, Errorf(ErrorCodeSourceUnsupported, "PDF stream is missing endstream")
		}
		raw = bytes.TrimRight(p.data[streamStart:streamStart+endIdx], "\r\n")
	}
	return pdfStream{dict: dict, raw: raw}, nil
}

func parsePDFValue(lex *pdfLexer, depth int) (any, error) {
	if depth > maxPDFRecursion {
		return nil, Errorf(ErrorCodeSourceUnsupported, "PDF structure exceeds maximum nesting depth")
	}
	tok, ok := lex.next()
	if !ok {
		return nil, Errorf(ErrorCodeSourceUnsupported, "unexpected end of PDF object")
	}
	return parsePDFValueFromToken(lex, tok, depth)
}

func parsePDFValueFromToken(lex *pdfLexer, tok pdfToken, depth int) (any, error) {
	switch tok.kind {
	case pdfTokName:
		return pdfName(tok.str), nil
	case pdfTokString, pdfTokHex:
		return pdfString(tok.raw), nil
	case pdfTokNumber:
		if tok.isI {
			saved := lex.pos
			t2, ok2 := lex.next()
			if ok2 && t2.kind == pdfTokNumber && t2.isI {
				t3, ok3 := lex.next()
				if ok3 && t3.kind == pdfTokWord && t3.str == "R" {
					return pdfRef{num: int(tok.i64), gen: int(t2.i64)}, nil
				}
			}
			lex.pos = saved
			return pdfInt(tok.i64), nil
		}
		return pdfFloat(tok.num), nil
	case pdfTokWord:
		switch tok.str {
		case "true":
			return pdfBool(true), nil
		case "false":
			return pdfBool(false), nil
		case "null":
			return pdfNull{}, nil
		}
		return pdfName(tok.str), nil
	case pdfTokArrayStart:
		var arr pdfArray
		for {
			saved := lex.pos
			nextTok, ok := lex.next()
			if !ok {
				return nil, Errorf(ErrorCodeSourceUnsupported, "unterminated PDF array")
			}
			if nextTok.kind == pdfTokArrayEnd {
				return arr, nil
			}
			lex.pos = saved
			elem, err := parsePDFValue(lex, depth+1)
			if err != nil {
				return nil, err
			}
			arr = append(arr, elem)
		}
	case pdfTokDictStart:
		dict := make(pdfDict)
		for {
			keyTok, ok := lex.next()
			if !ok {
				return nil, Errorf(ErrorCodeSourceUnsupported, "unterminated PDF dictionary")
			}
			if keyTok.kind == pdfTokDictEnd {
				return dict, nil
			}
			if keyTok.kind != pdfTokName {
				return nil, Errorf(ErrorCodeSourceUnsupported, "PDF dictionary key must be a name")
			}
			val, err := parsePDFValue(lex, depth+1)
			if err != nil {
				return nil, err
			}
			dict[keyTok.str] = val
		}
	default:
		return nil, Errorf(ErrorCodeSourceUnsupported, "unexpected PDF token")
	}
}

func (p *pdfParser) resolve(ctx context.Context, v any, depth int) (any, error) {
	if depth > maxPDFRecursion {
		return nil, Errorf(ErrorCodeSourceUnsupported, "PDF reference depth exceeds limit")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ref, isRef := v.(pdfRef)
	if !isRef {
		return v, nil
	}
	if cached, ok := p.objects[ref.num]; ok {
		return cached, nil
	}
	if p.resolving[ref.num] {
		return nil, Errorf(ErrorCodeSourceUnsupported, "PDF indirect object reference cycle")
	}
	entry, ok := p.xref[ref.num]
	if !ok {
		return pdfNull{}, nil
	}
	p.resolving[ref.num] = true
	defer delete(p.resolving, ref.num)
	var obj any
	var err error
	switch entry.kind {
	case 1:
		obj, err = p.parseIndirectObjectAt(int(entry.offset))
		if err != nil {
			return nil, err
		}
		if stream, isStream := obj.(pdfStream); isStream {
			if _, isLenRef := stream.dict["Length"].(pdfRef); isLenRef {
				if resolvedLen, rErr := p.resolve(ctx, stream.dict["Length"], depth+1); rErr == nil {
					if l, ok := asInt64(resolvedLen); ok && l >= 0 {
						stream.dict["Length"] = pdfInt(l)
						if obj2, rErr2 := p.reparseStreamWithLength(int(entry.offset), l); rErr2 == nil {
							obj = obj2
						}
					}
				}
			}
		}
	case 2:
		obj, err = p.loadFromObjStm(ctx, entry.objStm, ref.num, depth+1)
		if err != nil {
			return nil, err
		}
	default:
		return pdfNull{}, nil
	}
	p.objects[ref.num] = obj
	if innerRef, isInner := obj.(pdfRef); isInner {
		return p.resolve(ctx, innerRef, depth+1)
	}
	return obj, nil
}

func (p *pdfParser) reparseStreamWithLength(offset int, length int64) (pdfStream, error) {
	obj, err := p.parseIndirectObjectAt(offset)
	if err != nil {
		return pdfStream{}, err
	}
	stream, ok := obj.(pdfStream)
	if !ok {
		return pdfStream{}, Errorf(ErrorCodeSourceUnsupported, "expected PDF stream")
	}
	lex := &pdfLexer{data: p.data, pos: offset}
	for range 3 {
		_, _ = lex.next()
	}
	_, _ = parsePDFValue(lex, 0)
	tok, ok := lex.next()
	if !ok || tok.kind != pdfTokWord || tok.str != "stream" {
		return stream, nil
	}
	start := lex.pos
	if start < len(p.data) && p.data[start] == '\r' {
		start++
	}
	if start < len(p.data) && p.data[start] == '\n' {
		start++
	}
	if length >= 0 && length <= int64(len(p.data)-start) {
		stream.raw = p.data[start : start+int(length)]
	}
	return stream, nil
}

func (p *pdfParser) loadFromObjStm(ctx context.Context, stmNum, targetNum, depth int) (any, error) {
	if depth > maxPDFRecursion {
		return nil, Errorf(ErrorCodeSourceUnsupported, "PDF object stream recursion exceeds limit")
	}
	entries, ok := p.objStms[stmNum]
	if !ok {
		if p.loadingObjStm[stmNum] {
			return nil, Errorf(ErrorCodeSourceUnsupported, "PDF object stream reference cycle")
		}
		p.loadingObjStm[stmNum] = true
		defer delete(p.loadingObjStm, stmNum)

		stmObj, err := p.resolve(ctx, pdfRef{num: stmNum}, depth+1)
		if err != nil {
			return nil, err
		}
		stream, isStream := stmObj.(pdfStream)
		if !isStream {
			return nil, Errorf(ErrorCodeSourceUnsupported, "PDF object stream is malformed")
		}
		decoded, err := p.decodeStream(ctx, &stream, depth+1)
		if err != nil {
			return nil, err
		}
		n, okN := asInt64(stream.dict["N"])
		first, okFirst := asInt64(stream.dict["First"])
		if !okN || !okFirst || n < 0 || n > maxPDFObjects || first < 0 || first > int64(len(decoded)) {
			return nil, Errorf(ErrorCodeSourceUnsupported, "PDF object stream header is invalid")
		}
		lex := &pdfLexer{data: decoded[:first]}
		type stmSlot struct {
			num int
			off int
		}
		slots := make([]stmSlot, 0, n)
		for range n {
			numTok, ok1 := lex.next()
			offTok, ok2 := lex.next()
			if !ok1 || !ok2 || numTok.kind != pdfTokNumber || !numTok.isI || offTok.kind != pdfTokNumber || !offTok.isI {
				return nil, Errorf(ErrorCodeSourceUnsupported, "PDF object stream index is malformed")
			}
			if offTok.i64 < 0 || offTok.i64 > int64(len(decoded))-first {
				return nil, Errorf(ErrorCodeSourceUnsupported, "PDF object stream offset is out of range")
			}
			absOff := first + offTok.i64
			slots = append(slots, stmSlot{num: int(numTok.i64), off: int(absOff)})
		}
		entries = make(map[int][]byte, len(slots))
		for i, slot := range slots {
			end := len(decoded)
			if i+1 < len(slots) && slots[i+1].off >= slot.off {
				end = slots[i+1].off
			}
			entries[slot.num] = decoded[slot.off:end]
		}
		p.objStms[stmNum] = entries
	}
	raw, ok := entries[targetNum]
	if !ok {
		return pdfNull{}, nil
	}
	lex := &pdfLexer{data: raw}
	return parsePDFValue(lex, depth+1)
}

func (p *pdfParser) decodeStream(ctx context.Context, stream *pdfStream, depth int) ([]byte, error) {
	if depth > maxPDFRecursion {
		return nil, Errorf(ErrorCodeSourceUnsupported, "PDF stream recursion exceeds limit")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	filterName, err := p.resolveFilterName(ctx, stream.dict["Filter"], depth+1)
	if err != nil {
		return nil, err
	}
	var decoded []byte
	switch filterName {
	case "":
		if p.decompressedBytes+int64(len(stream.raw)) > maxPDFDecompressedBytes {
			return nil, Errorf(ErrorCodeSourceTooLarge, "PDF decompressed content exceeds limit")
		}
		p.decompressedBytes += int64(len(stream.raw))
		decoded = stream.raw
	case "FlateDecode":
		remaining := int64(maxPDFDecompressedBytes) - p.decompressedBytes
		if remaining < 0 {
			return nil, Errorf(ErrorCodeSourceTooLarge, "PDF decompressed content exceeds limit")
		}
		zr, err := zlib.NewReader(bytes.NewReader(stream.raw))
		if err != nil {
			return nil, Errorf(ErrorCodeSourceUnsupported, "PDF FlateDecode stream is malformed")
		}
		out, err := io.ReadAll(io.LimitReader(zr, remaining+1))
		_ = zr.Close()
		if err != nil {
			return nil, Errorf(ErrorCodeSourceUnsupported, "PDF FlateDecode stream could not be decompressed")
		}
		if int64(len(out)) > remaining {
			return nil, Errorf(ErrorCodeSourceTooLarge, "PDF decompressed content exceeds limit")
		}
		p.decompressedBytes += int64(len(out))
		decoded = out
	default:
		return nil, Errorf(ErrorCodeSourceUnsupported, "unsupported PDF stream filter")
	}

	parms, hasParms, err := p.resolveDecodeParms(ctx, stream.dict["DecodeParms"], depth+1)
	if err != nil {
		return nil, err
	}
	if hasParms {
		decoded, err = applyPDFPredictor(decoded, parms, maxPDFDecompressedBytes-p.decompressedBytes+int64(len(decoded)))
		if err != nil {
			return nil, err
		}
	}
	return decoded, nil
}

func (p *pdfParser) resolveFilterName(ctx context.Context, raw any, depth int) (string, error) {
	if raw == nil {
		return "", nil
	}
	resolved, err := p.resolve(ctx, raw, depth+1)
	if err != nil {
		return "", err
	}
	switch v := resolved.(type) {
	case pdfNull:
		return "", nil
	case pdfName:
		return string(v), nil
	case pdfArray:
		if len(v) == 0 {
			return "", nil
		}
		if len(v) > 1 {
			return "", Errorf(ErrorCodeSourceUnsupported, "unsupported PDF multi-filter stream")
		}
		first, err := p.resolve(ctx, v[0], depth+1)
		if err != nil {
			return "", err
		}
		name, ok := first.(pdfName)
		if !ok {
			return "", Errorf(ErrorCodeSourceUnsupported, "invalid PDF filter entry")
		}
		return string(name), nil
	}
	return "", Errorf(ErrorCodeSourceUnsupported, "invalid PDF filter entry")
}

func (p *pdfParser) resolveDecodeParms(ctx context.Context, raw any, depth int) (pdfDict, bool, error) {
	if raw == nil {
		return nil, false, nil
	}
	resolved, err := p.resolve(ctx, raw, depth+1)
	if err != nil {
		return nil, false, err
	}
	switch v := resolved.(type) {
	case pdfNull:
		return nil, false, nil
	case pdfDict:
		return v, true, nil
	case pdfArray:
		if len(v) == 0 {
			return nil, false, nil
		}
		first, err := p.resolve(ctx, v[0], depth+1)
		if err != nil {
			return nil, false, err
		}
		if d, ok := first.(pdfDict); ok {
			return d, true, nil
		}
	}
	return nil, false, nil
}

func applyPDFPredictor(data []byte, parms pdfDict, maxBytes int64) ([]byte, error) {
	predictor, ok := asInt64(parms["Predictor"])
	if !ok || predictor <= 1 {
		return data, nil
	}
	columns, ok := asInt64(parms["Columns"])
	if !ok || columns <= 0 {
		columns = 1
	}
	colors, ok := asInt64(parms["Colors"])
	if !ok || colors <= 0 {
		colors = 1
	}
	bpc, ok := asInt64(parms["BitsPerComponent"])
	if !ok || bpc <= 0 {
		bpc = 8
	}
	if columns > 1<<20 || colors > 16 || bpc > 16 {
		return nil, Errorf(ErrorCodeSourceUnsupported, "PDF predictor parameters are out of bounds")
	}
	rowBytes := int((columns*colors*bpc + 7) / 8)
	bpp := int((colors*bpc + 7) / 8)
	if rowBytes <= 0 || bpp <= 0 || rowBytes > maxPDFPredictorRowBytes || int64(rowBytes) > maxBytes {
		return nil, Errorf(ErrorCodeSourceUnsupported, "PDF predictor row width is invalid")
	}
	if len(data) == 0 {
		return data, nil
	}

	if predictor == 2 {
		if bpc != 8 {
			return nil, Errorf(ErrorCodeSourceUnsupported, "unsupported TIFF predictor bit depth")
		}
		out := append([]byte(nil), data...)
		for rowStart := 0; rowStart < len(out); rowStart += rowBytes {
			rowEnd := min(rowStart+rowBytes, len(out))
			for i := rowStart + bpp; i < rowEnd; i++ {
				out[i] += out[i-bpp]
			}
		}
		return out, nil
	}

	if predictor >= 10 && predictor <= 15 {
		stride := rowBytes + 1
		if stride <= 1 || len(data)%stride != 0 {
			return nil, Errorf(ErrorCodeSourceUnsupported, "PDF PNG predictor stream length is invalid")
		}
		numRows := len(data) / stride
		if int64(numRows)*int64(rowBytes) > maxBytes {
			return nil, Errorf(ErrorCodeSourceTooLarge, "PDF decompressed content exceeds limit")
		}
		out := make([]byte, numRows*rowBytes)
		prev := make([]byte, rowBytes)
		for r := range numRows {
			inRow := data[r*stride : (r+1)*stride]
			filter := inRow[0]
			src := inRow[1:]
			dst := out[r*rowBytes : (r+1)*rowBytes]
			switch filter {
			case 0:
				copy(dst, src)
			case 1:
				for i := range rowBytes {
					var left byte
					if i >= bpp {
						left = dst[i-bpp]
					}
					dst[i] = src[i] + left
				}
			case 2:
				for i := range rowBytes {
					dst[i] = src[i] + prev[i]
				}
			case 3:
				for i := range rowBytes {
					var left byte
					if i >= bpp {
						left = dst[i-bpp]
					}
					up := prev[i]
					avg := (left >> 1) + (up >> 1) + (left & up & 1)
					dst[i] = src[i] + avg
				}
			case 4:
				for i := range rowBytes {
					var left, upLeft byte
					if i >= bpp {
						left = dst[i-bpp]
						upLeft = prev[i-bpp]
					}
					dst[i] = src[i] + paethPredictor(left, prev[i], upLeft)
				}
			default:
				return nil, Errorf(ErrorCodeSourceUnsupported, "unknown PNG predictor filter")
			}
			copy(prev, dst)
		}
		return out, nil
	}

	return nil, Errorf(ErrorCodeSourceUnsupported, "unsupported PDF stream predictor")
}

func paethPredictor(a, b, c byte) byte {
	ia, ib, ic := int(a), int(b), int(c)
	p := ia + ib - ic
	pa := p - ia
	if pa < 0 {
		pa = -pa
	}
	pb := p - ib
	if pb < 0 {
		pb = -pb
	}
	pc := p - ic
	if pc < 0 {
		pc = -pc
	}
	if pa <= pb && pa <= pc {
		return a
	}
	if pb <= pc {
		return b
	}
	return c
}

func (p *pdfParser) collectPages(ctx context.Context, node, inheritedRes pdfDict, visited map[int]bool, out *[]pdfPageNode, depth int) error {
	if depth > maxPDFRecursion {
		return Errorf(ErrorCodeSourceUnsupported, "PDF page tree exceeds maximum depth")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	resources := inheritedRes
	if rawRes, ok := node["Resources"]; ok {
		resolvedRes, err := p.resolve(ctx, rawRes, depth+1)
		if err != nil {
			return err
		}
		if resDict, ok := resolvedRes.(pdfDict); ok {
			resources = mergePDFResources(inheritedRes, resDict)
		}
	}
	nodeType, _ := node["Type"].(pdfName)
	if nodeType == "Page" {
		if len(*out) >= maxPDFPages {
			return Errorf(ErrorCodeSourceTooLarge, "PDF exceeds %d pages", maxPDFPages)
		}
		*out = append(*out, pdfPageNode{dict: node, resources: resources})
		return nil
	}
	kidsObj, err := p.resolve(ctx, node["Kids"], depth+1)
	if err != nil {
		return err
	}
	kids, ok := kidsObj.(pdfArray)
	if !ok {
		return nil
	}
	for _, kid := range kids {
		if ref, isRef := kid.(pdfRef); isRef {
			if visited[ref.num] {
				return Errorf(ErrorCodeSourceUnsupported, "PDF page tree contains a cycle")
			}
			visited[ref.num] = true
		}
		kidObj, err := p.resolve(ctx, kid, depth+1)
		if err != nil {
			return err
		}
		if kidDict, ok := kidObj.(pdfDict); ok {
			if err := p.collectPages(ctx, kidDict, resources, visited, out, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

func mergePDFResources(parent, child pdfDict) pdfDict {
	if len(parent) == 0 {
		return child
	}
	if len(child) == 0 {
		return parent
	}
	merged := make(pdfDict, len(parent)+len(child))
	for k, v := range parent {
		merged[k] = v
	}
	for k, v := range child {
		merged[k] = v
	}
	return merged
}

func (p *pdfParser) extractPageText(ctx context.Context, page *pdfPageNode) (string, error) {
	contentsVal, hasContents := page.dict["Contents"]
	if !hasContents {
		return "", nil
	}
	streamBytes, err := p.readPageContents(ctx, contentsVal, 0)
	if err != nil {
		return "", err
	}
	if len(streamBytes) == 0 {
		return "", nil
	}
	var out strings.Builder
	visitedForms := make(map[int]bool)
	if err := p.interpretContentStream(ctx, streamBytes, page.resources, &out, visitedForms, 0); err != nil {
		return "", err
	}
	return out.String(), nil
}

func (p *pdfParser) readPageContents(ctx context.Context, contentsVal any, depth int) ([]byte, error) {
	resolved, err := p.resolve(ctx, contentsVal, depth+1)
	if err != nil {
		return nil, err
	}
	switch v := resolved.(type) {
	case pdfStream:
		return p.decodeStream(ctx, &v, depth+1)
	case pdfArray:
		var combined bytes.Buffer
		for _, elem := range v {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			obj, err := p.resolve(ctx, elem, depth+1)
			if err != nil {
				return nil, err
			}
			stream, ok := obj.(pdfStream)
			if !ok {
				continue
			}
			decoded, err := p.decodeStream(ctx, &stream, depth+1)
			if err != nil {
				return nil, err
			}
			if combined.Len() > 0 {
				combined.WriteByte('\n')
			}
			combined.Write(decoded)
			if combined.Len() > maxPDFDecompressedBytes {
				return nil, Errorf(ErrorCodeSourceTooLarge, "PDF decompressed content exceeds limit")
			}
		}
		return combined.Bytes(), nil
	}
	return nil, nil
}

func (p *pdfParser) loadFonts(ctx context.Context, resources pdfDict, depth int) (map[string]*pdfFont, error) {
	fonts := make(map[string]*pdfFont)
	if resources == nil {
		return fonts, nil
	}
	rawFontDict, ok := resources["Font"]
	if !ok {
		return fonts, nil
	}
	resolved, err := p.resolve(ctx, rawFontDict, depth+1)
	if err != nil {
		return nil, err
	}
	fontDict, ok := resolved.(pdfDict)
	if !ok {
		return fonts, nil
	}
	for name, val := range fontDict {
		f, err := p.loadFont(ctx, val, depth+1)
		if err != nil {
			return nil, err
		}
		fonts[name] = f
	}
	return fonts, nil
}

func (p *pdfParser) loadFont(ctx context.Context, raw any, depth int) (*pdfFont, error) {
	font := defaultPDFFont()
	resolved, err := p.resolve(ctx, raw, depth+1)
	if err != nil {
		return nil, err
	}
	dict, ok := resolved.(pdfDict)
	if !ok {
		return font, nil
	}
	if rawTU, ok := dict["ToUnicode"]; ok {
		tuObj, err := p.resolve(ctx, rawTU, depth+1)
		if err != nil {
			return nil, err
		}
		if stream, ok := tuObj.(pdfStream); ok {
			decoded, err := p.decodeStream(ctx, &stream, depth+1)
			if err != nil {
				return nil, err
			}
			cmap, hasCMap, err := parseToUnicodeCMap(ctx, decoded)
			if err != nil {
				return nil, err
			}
			if hasCMap {
				font.cmap = cmap
			}
		}
	}
	if rawEnc, ok := dict["Encoding"]; ok {
		encObj, err := p.resolve(ctx, rawEnc, depth+1)
		if err != nil {
			return nil, err
		}
		switch enc := encObj.(type) {
		case pdfName:
			font.encoding = pdfEncodingTable(string(enc))
		case pdfDict:
			if base, ok := enc["BaseEncoding"].(pdfName); ok {
				font.encoding = pdfEncodingTable(string(base))
			}
			if diffsObj, ok := enc["Differences"]; ok {
				resolvedDiffs, err := p.resolve(ctx, diffsObj, depth+1)
				if err == nil {
					if diffs, ok := resolvedDiffs.(pdfArray); ok {
						code := 0
						for _, item := range diffs {
							switch d := item.(type) {
							case pdfInt:
								code = int(d)
							case pdfName:
								if code >= 0 && code < 256 {
									if r, found := glyphNameToRune(string(d)); found {
										font.encoding[code] = r
									}
								}
								code++
							}
						}
					}
				}
			}
		}
	}
	return font, nil
}

type pdfTextState struct {
	inText  bool
	font    *pdfFont
	lastY   float64
	hasPos  bool
	lineHas bool
}

func (p *pdfParser) interpretContentStream(ctx context.Context, content []byte, resources pdfDict, out *strings.Builder, visitedForms map[int]bool, depth int) error {
	if depth > maxPDFRecursion {
		return Errorf(ErrorCodeSourceUnsupported, "PDF form recursion exceeds limit")
	}
	fonts, err := p.loadFonts(ctx, resources, depth+1)
	if err != nil {
		return err
	}
	lex := &pdfLexer{data: content}
	var operands []any
	state := pdfTextState{font: defaultPDFFont()}
	ops := 0
	for {
		ops++
		if ops%1024 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		tok, ok := lex.next()
		if !ok {
			return nil
		}
		if tok.kind == pdfTokWord && tok.str != "true" && tok.str != "false" && tok.str != "null" {
			if err := p.execContentOp(ctx, tok.str, operands, &state, fonts, resources, out, visitedForms, depth); err != nil {
				return err
			}
			operands = operands[:0]
			if out.Len() > maxPDFOutputBytes {
				return Errorf(ErrorCodeSourceTooLarge, "extracted PDF exceeds %d bytes", maxPDFOutputBytes)
			}
			continue
		}
		val, err := parsePDFValueFromToken(lex, tok, 0)
		if err != nil {
			operands = operands[:0]
			continue
		}
		operands = append(operands, val)
	}
}

func (p *pdfParser) execContentOp(ctx context.Context, op string, operands []any, state *pdfTextState, fonts map[string]*pdfFont, resources pdfDict, out *strings.Builder, visitedForms map[int]bool, depth int) error {
	switch op {
	case "BT":
		state.inText = true
		state.hasPos = false
		if out.Len() > 0 && state.lineHas {
			out.WriteByte('\n')
			state.lineHas = false
		}
	case "ET":
		state.inText = false
		if state.lineHas {
			out.WriteByte('\n')
			state.lineHas = false
		}
	case "Tf":
		if len(operands) >= 2 {
			if name, ok := operands[len(operands)-2].(pdfName); ok {
				if f, found := fonts[string(name)]; found {
					state.font = f
				} else {
					state.font = defaultPDFFont()
				}
			}
		}
	case "Td", "TD":
		if len(operands) >= 2 {
			tx := asFloat64(operands[len(operands)-2])
			ty := asFloat64(operands[len(operands)-1])
			if math.Abs(ty) > 0.5 {
				if state.lineHas {
					out.WriteByte('\n')
					state.lineHas = false
				}
			} else if tx > 0.5 && state.lineHas {
				out.WriteByte(' ')
			}
			state.lastY += ty
			state.hasPos = true
		}
	case "Tm":
		if len(operands) >= 6 {
			ty := asFloat64(operands[len(operands)-1])
			if state.hasPos && math.Abs(ty-state.lastY) > 0.5 && state.lineHas {
				out.WriteByte('\n')
				state.lineHas = false
			}
			state.lastY = ty
			state.hasPos = true
		}
	case "T*":
		if state.lineHas {
			out.WriteByte('\n')
			state.lineHas = false
		}
	case "Tj":
		if len(operands) >= 1 {
			if s, ok := operands[len(operands)-1].(pdfString); ok {
				return emitPDFRaw(out, state, s)
			}
		}
	case "'":
		if state.lineHas {
			out.WriteByte('\n')
			state.lineHas = false
		}
		if len(operands) >= 1 {
			if s, ok := operands[len(operands)-1].(pdfString); ok {
				return emitPDFRaw(out, state, s)
			}
		}
	case `"`:
		if state.lineHas {
			out.WriteByte('\n')
			state.lineHas = false
		}
		if len(operands) >= 3 {
			if s, ok := operands[len(operands)-1].(pdfString); ok {
				return emitPDFRaw(out, state, s)
			}
		}
	case "TJ":
		if len(operands) >= 1 {
			if arr, ok := operands[len(operands)-1].(pdfArray); ok {
				for _, elem := range arr {
					switch item := elem.(type) {
					case pdfString:
						if err := emitPDFRaw(out, state, item); err != nil {
							return err
						}
					case pdfInt:
						if float64(item) < pdfTJWordGapThreshold && state.lineHas {
							out.WriteByte(' ')
						}
					case pdfFloat:
						if float64(item) < pdfTJWordGapThreshold && state.lineHas {
							out.WriteByte(' ')
						}
					}
				}
			}
		}
	case "Do":
		if len(operands) >= 1 {
			if name, ok := operands[len(operands)-1].(pdfName); ok {
				return p.execFormXObject(ctx, string(name), resources, out, visitedForms, depth)
			}
		}
	}
	return nil
}

func emitPDFRaw(out *strings.Builder, state *pdfTextState, raw []byte) error {
	wrote, err := state.font.decodeInto(raw, out, maxPDFOutputBytes)
	if err != nil {
		return err
	}
	if wrote {
		state.lineHas = true
	}
	return nil
}

func (p *pdfParser) execFormXObject(ctx context.Context, name string, resources pdfDict, out *strings.Builder, visitedForms map[int]bool, depth int) error {
	if resources == nil {
		return nil
	}
	rawXObj, ok := resources["XObject"]
	if !ok {
		return nil
	}
	resolvedXObj, err := p.resolve(ctx, rawXObj, depth+1)
	if err != nil {
		return err
	}
	xobjDict, ok := resolvedXObj.(pdfDict)
	if !ok {
		return nil
	}
	entry, ok := xobjDict[name]
	if !ok {
		return nil
	}
	var refNum int
	if ref, isRef := entry.(pdfRef); isRef {
		refNum = ref.num
		if visitedForms[refNum] {
			return nil
		}
	}
	resolved, err := p.resolve(ctx, entry, depth+1)
	if err != nil {
		return err
	}
	stream, ok := resolved.(pdfStream)
	if !ok {
		return nil
	}
	subtype, _ := stream.dict["Subtype"].(pdfName)
	if subtype == "Image" || subtype != "Form" {
		return nil
	}
	if refNum != 0 {
		visitedForms[refNum] = true
		defer delete(visitedForms, refNum)
	}
	decoded, err := p.decodeStream(ctx, &stream, depth+1)
	if err != nil {
		return err
	}
	formRes := resources
	if rawFormRes, ok := stream.dict["Resources"]; ok {
		resolvedFormRes, err := p.resolve(ctx, rawFormRes, depth+1)
		if err != nil {
			return err
		}
		if resDict, ok := resolvedFormRes.(pdfDict); ok {
			formRes = mergePDFResources(resources, resDict)
		}
	}
	return p.interpretContentStream(ctx, decoded, formRes, out, visitedForms, depth+1)
}

func asInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case pdfInt:
		return int64(n), true
	case pdfFloat:
		return int64(n), true
	}
	return 0, false
}

func asFloat64(v any) float64 {
	switch n := v.(type) {
	case pdfInt:
		return float64(n)
	case pdfFloat:
		return float64(n)
	}
	return 0
}
