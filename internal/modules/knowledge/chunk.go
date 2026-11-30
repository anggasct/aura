package knowledge

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	MaxChunkRunes     = 1500
	ChunkOverlapRunes = 150
	MaxHeadingRunes   = 200

	chunkBreakWindow   = 300
	maxHeadingLevel    = 6
	maxHeadingIndent   = 3
	minFenceRunes      = 3
	headingSeparator   = " > "
	chunkDigestVersion = "v4"
)

type Chunk struct {
	Ordinal int
	Heading string
	Content string
	SHA256  string
}

type codeFence struct {
	char   byte
	length int
	header string
}

type bodyBlockKind int

const (
	blockProse bodyBlockKind = iota
	blockCode
	blockTable
)

type bodyBlock struct {
	kind     bodyBlockKind
	lines    []string
	fence    codeFence
	hasClose bool
}

func SplitChunks(label, text string, limit int) (chunks []Chunk, exceeded bool) {
	var stack [maxHeadingLevel]string
	heading := ""
	var body []string
	flush := func() bool {
		for _, piece := range splitBody(strings.Join(body, "\n")) {
			if len(chunks) >= limit {
				return false
			}
			chunks = append(chunks, Chunk{
				Ordinal: len(chunks),
				Heading: heading,
				Content: piece,
				SHA256:  chunkDigest(label, heading, piece),
			})
		}
		body = body[:0]
		return true
	}
	var activeFence codeFence
	inFence := false
	for _, line := range strings.Split(text, "\n") {
		if inFence {
			if isClosingFence(line, activeFence) {
				inFence = false
				activeFence = codeFence{}
			}
			body = append(body, line)
			continue
		}
		if fence, ok := parseOpeningFence(line); ok {
			activeFence = fence
			inFence = true
			body = append(body, line)
			continue
		}
		if level, title, ok := headingTitle(line); ok {
			if !flush() {
				return chunks, true
			}
			for i := level - 1; i < maxHeadingLevel; i++ {
				stack[i] = ""
			}
			stack[level-1] = title
			heading = formatBreadcrumb(&stack)
			continue
		}
		body = append(body, line)
	}
	if !flush() {
		return chunks, true
	}
	return chunks, false
}

func chunkDigest(label, heading, content string) string {
	sum := sha256.Sum256([]byte(chunkDigestVersion + "\x00" + label + "\x00" + heading + "\x00" + content))
	return hex.EncodeToString(sum[:])
}

func formatBreadcrumb(stack *[maxHeadingLevel]string) string {
	parts := make([]string, 0, maxHeadingLevel)
	for _, segment := range stack {
		if segment != "" {
			parts = append(parts, segment)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	for len(parts) > 1 && utf8.RuneCountInString(strings.Join(parts, headingSeparator)) > MaxHeadingRunes {
		parts = parts[1:]
	}
	joined := strings.Join(parts, headingSeparator)
	if utf8.RuneCountInString(joined) > MaxHeadingRunes {
		return truncateRunes(joined, MaxHeadingRunes)
	}
	return joined
}

func parseOpeningFence(line string) (codeFence, bool) {
	trimmed := strings.TrimLeft(line, " ")
	if len(line)-len(trimmed) > maxHeadingIndent || len(trimmed) < minFenceRunes {
		return codeFence{}, false
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return codeFence{}, false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < minFenceRunes {
		return codeFence{}, false
	}
	if ch == '`' && strings.ContainsRune(trimmed[n:], '`') {
		return codeFence{}, false
	}
	return codeFence{char: ch, length: n, header: strings.TrimRight(line, " \t")}, true
}

func isClosingFence(line string, open codeFence) bool {
	trimmed := strings.TrimLeft(line, " ")
	if len(line)-len(trimmed) > maxHeadingIndent {
		return false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == open.char {
		n++
	}
	if n < open.length {
		return false
	}
	return strings.Trim(trimmed[n:], " \t") == ""
}

func headingTitle(line string) (level int, title string, ok bool) {
	trimmed := strings.TrimLeft(line, " ")
	if len(line)-len(trimmed) > maxHeadingIndent {
		return 0, "", false
	}
	for level < len(trimmed) && trimmed[level] == '#' {
		level++
	}
	if level == 0 || level > maxHeadingLevel {
		return 0, "", false
	}
	rest := trimmed[level:]
	if rest != "" && rest[0] != ' ' && rest[0] != '\t' {
		return 0, "", false
	}
	title = strings.TrimRight(strings.TrimSpace(rest), "#")
	title = strings.Join(strings.Fields(title), " ")
	return level, title, true
}

func truncateRunes(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	floor := max(limit-32, limit/2)
	if unicode.IsSpace(runes[limit]) {
		return strings.TrimSpace(string(runes[:limit]))
	}
	for i := limit - 1; i >= floor; i-- {
		if unicode.IsSpace(runes[i]) {
			return strings.TrimSpace(string(runes[:i]))
		}
	}
	return strings.TrimSpace(string(runes[:limit]))
}

func isTableHeader(line string) bool {
	trimmed := strings.TrimSpace(line)
	return trimmed != "" && strings.Contains(trimmed, "|")
}

func isTableSeparator(line string) bool {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || !strings.Contains(trimmed, "|") || !strings.Contains(trimmed, "-") {
		return false
	}
	inner := strings.TrimSuffix(strings.TrimPrefix(trimmed, "|"), "|")
	cells := strings.Split(inner, "|")
	if len(cells) == 0 {
		return false
	}
	for _, cell := range cells {
		c := strings.TrimSpace(cell)
		if c == "" {
			return false
		}
		c = strings.TrimSuffix(strings.TrimPrefix(c, ":"), ":")
		if c == "" {
			return false
		}
		for i := range len(c) {
			if c[i] != '-' {
				return false
			}
		}
	}
	return true
}

func parseBodyBlocks(lines []string) []bodyBlock {
	var blocks []bodyBlock
	var prose []string
	flushProse := func() {
		if len(prose) == 0 {
			return
		}
		blocks = append(blocks, bodyBlock{kind: blockProse, lines: prose})
		prose = nil
	}
	for i := 0; i < len(lines); {
		if fence, ok := parseOpeningFence(lines[i]); ok {
			flushProse()
			j := i + 1
			hasClose := false
			for j < len(lines) {
				if isClosingFence(lines[j], fence) {
					hasClose = true
					j++
					break
				}
				j++
			}
			blocks = append(blocks, bodyBlock{
				kind:     blockCode,
				lines:    lines[i:j],
				fence:    fence,
				hasClose: hasClose,
			})
			i = j
			continue
		}
		if i+1 < len(lines) && isTableHeader(lines[i]) && isTableSeparator(lines[i+1]) {
			flushProse()
			j := i + 2
			for j < len(lines) {
				if strings.TrimSpace(lines[j]) == "" || !strings.Contains(lines[j], "|") {
					break
				}
				if _, isFence := parseOpeningFence(lines[j]); isFence {
					break
				}
				j++
			}
			blocks = append(blocks, bodyBlock{
				kind:  blockTable,
				lines: lines[i:j],
			})
			i = j
			continue
		}
		prose = append(prose, lines[i])
		i++
	}
	flushProse()
	return blocks
}

func splitBody(body string) []string {
	if strings.TrimSpace(body) == "" {
		return nil
	}
	blocks := parseBodyBlocks(strings.Split(body, "\n"))
	var pieces []string
	buf := ""
	flushBuf := func() {
		if trimmed := strings.TrimSpace(buf); trimmed != "" {
			pieces = append(pieces, trimmed)
		}
		buf = ""
	}
	for i := range blocks {
		blk := &blocks[i]
		raw := strings.Join(blk.lines, "\n")
		if blk.kind == blockProse && strings.TrimSpace(raw) == "" {
			if buf != "" && utf8.RuneCountInString(buf)+1+utf8.RuneCountInString(raw) <= MaxChunkRunes {
				buf += "\n" + raw
			}
			continue
		}
		if buf != "" {
			candidate := buf + "\n" + raw
			if utf8.RuneCountInString(strings.TrimSpace(candidate)) <= MaxChunkRunes {
				buf = candidate
				continue
			}
			flushBuf()
		}
		trimmed := strings.TrimSpace(raw)
		if utf8.RuneCountInString(trimmed) <= MaxChunkRunes {
			if trimmed != "" {
				buf = raw
			}
			continue
		}
		switch blk.kind {
		case blockCode:
			pieces = append(pieces, splitCodeBlock(blk)...)
		case blockTable:
			pieces = append(pieces, splitTableBlock(blk)...)
		default:
			pieces = append(pieces, splitProse(raw)...)
		}
	}
	flushBuf()
	return pieces
}

func splitCodeBlock(blk *bodyBlock) []string {
	openLine := blk.fence.header
	closeLine := strings.Repeat(string(blk.fence.char), blk.fence.length)
	maxContent := MaxChunkRunes - utf8.RuneCountInString(openLine) - utf8.RuneCountInString(closeLine) - 2
	if maxContent < 1 {
		return splitProse(strings.Join(blk.lines, "\n"))
	}
	bodyLines := blk.lines[1:]
	if blk.hasClose && len(bodyLines) > 0 {
		bodyLines = bodyLines[:len(bodyLines)-1]
	}
	if len(bodyLines) == 0 {
		return []string{openLine + "\n" + closeLine}
	}
	var pieces []string
	var cur []string
	curRunes := 0
	flush := func() {
		if len(cur) == 0 {
			return
		}
		pieces = append(pieces, openLine+"\n"+strings.Join(cur, "\n")+"\n"+closeLine)
		cur = nil
		curRunes = 0
	}
	for _, line := range bodyLines {
		lineRunes := utf8.RuneCountInString(line)
		if lineRunes > maxContent {
			flush()
			for _, segment := range splitRunesFixed(line, maxContent) {
				pieces = append(pieces, openLine+"\n"+segment+"\n"+closeLine)
			}
			continue
		}
		needed := lineRunes
		if len(cur) > 0 {
			needed += curRunes + 1
		}
		if len(cur) > 0 && needed > maxContent {
			flush()
		}
		if len(cur) > 0 {
			curRunes += 1 + lineRunes
		} else {
			curRunes = lineRunes
		}
		cur = append(cur, line)
	}
	flush()
	return pieces
}

func splitTableBlock(blk *bodyBlock) []string {
	if len(blk.lines) < 2 {
		return splitProse(strings.Join(blk.lines, "\n"))
	}
	prefix := blk.lines[0] + "\n" + blk.lines[1]
	maxRows := MaxChunkRunes - utf8.RuneCountInString(prefix) - 1
	if maxRows < 1 {
		return splitProse(strings.Join(blk.lines, "\n"))
	}
	rows := blk.lines[2:]
	if len(rows) == 0 {
		return []string{prefix}
	}
	var pieces []string
	var cur []string
	curRunes := 0
	flush := func() {
		if len(cur) == 0 {
			return
		}
		pieces = append(pieces, prefix+"\n"+strings.Join(cur, "\n"))
		cur = nil
		curRunes = 0
	}
	for _, row := range rows {
		rowRunes := utf8.RuneCountInString(row)
		if rowRunes > maxRows {
			flush()
			for _, segment := range splitRunesFixed(row, maxRows) {
				pieces = append(pieces, prefix+"\n"+segment)
			}
			continue
		}
		needed := rowRunes
		if len(cur) > 0 {
			needed += curRunes + 1
		}
		if len(cur) > 0 && needed > maxRows {
			flush()
		}
		if len(cur) > 0 {
			curRunes += 1 + rowRunes
		} else {
			curRunes = rowRunes
		}
		cur = append(cur, row)
	}
	flush()
	return pieces
}

func splitRunesFixed(text string, maxRunes int) []string {
	runes := []rune(text)
	parts := make([]string, 0, (len(runes)+maxRunes-1)/maxRunes)
	for start := 0; start < len(runes); start += maxRunes {
		end := min(start+maxRunes, len(runes))
		parts = append(parts, string(runes[start:end]))
	}
	return parts
}

func splitProse(body string) []string {
	runes := []rune(strings.TrimSpace(body))
	var pieces []string
	for start := 0; start < len(runes); {
		end := min(start+MaxChunkRunes, len(runes))
		if end < len(runes) {
			end = breakPoint(runes, start, end)
		}
		rawPiece := string(runes[start:end])
		if start > 0 {
			rawPiece = trimOverlapLeadingArtifacts(rawPiece)
		}
		if piece := strings.TrimSpace(rawPiece); piece != "" {
			pieces = append(pieces, piece)
		}
		if end >= len(runes) {
			break
		}
		target := max(end-ChunkOverlapRunes, start+1)
		nextStart := snapOverlapStart(runes, start, target, end)
		start = skipSpaces(runes, nextStart, len(runes))
	}
	return pieces
}

func breakPoint(runes []rune, start, end int) int {
	floor := max(end-chunkBreakWindow, start+1)
	if end < len(runes) && runes[end] == '\n' && ((end > start && runes[end-1] == '\n') || (end+1 < len(runes) && runes[end+1] == '\n')) {
		return end
	}
	for i := end - 1; i >= floor; i-- {
		if runes[i] == '\n' && i > start && runes[i-1] == '\n' {
			return i + 1
		}
	}
	if end < len(runes) && runes[end] == '\n' {
		return end
	}
	for i := end - 1; i >= floor; i-- {
		if runes[i] == '\n' {
			return i + 1
		}
	}
	if isSentenceBoundarySpace(runes, start, end) {
		return end
	}
	for i := end - 1; i >= floor; i-- {
		if isSentenceBoundarySpace(runes, start, i) {
			return i + 1
		}
	}
	if end < len(runes) && isWordSpace(runes[end]) {
		return end
	}
	for i := end - 1; i >= floor; i-- {
		if isWordSpace(runes[i]) {
			return i + 1
		}
	}
	return end
}

func trimOverlapLeadingArtifacts(piece string) string {
	for piece != "" {
		nl := strings.IndexByte(piece, '\n')
		var line, rest string
		if nl < 0 {
			line = piece
			rest = ""
		} else {
			line = piece[:nl]
			rest = piece[nl+1:]
		}
		if !isOverlapArtifactLine(line) {
			return piece
		}
		piece = rest
	}
	return ""
}

func isOverlapArtifactLine(line string) bool {
	trimmed := strings.Trim(line, " \t\r")
	if trimmed == "" {
		return true
	}
	if len(trimmed) >= 3 && (trimmed[0] == '-' || trimmed[0] == '*' || trimmed[0] == '_' || trimmed[0] == '=') {
		delim := trimmed[0]
		allDelim := true
		for i := 1; i < len(trimmed); i++ {
			if trimmed[i] != delim {
				allDelim = false
				break
			}
		}
		if allDelim {
			return true
		}
	}
	leftTrimmed := strings.TrimLeft(line, " \t")
	hashes := 0
	for hashes < len(leftTrimmed) && leftTrimmed[hashes] == '#' {
		hashes++
	}
	if hashes >= 1 && hashes <= maxHeadingLevel && hashes < len(leftTrimmed) {
		after := leftTrimmed[hashes:]
		if (after[0] == ' ' || after[0] == '\t') && strings.Trim(after, " \t\r") == "" {
			return true
		}
	}
	return false
}

func snapOverlapStart(runes []rune, prevStart, target, end int) int {
	if target <= prevStart {
		target = prevStart + 1
	}
	if target >= end {
		return max(end, prevStart+1)
	}
	if target == 0 || runes[target-1] == '\n' || isSentenceBoundarySpace(runes, prevStart, target-1) {
		if next := skipSpaces(runes, target, end); next < end {
			return next
		}
		return end
	}
	for i := target; i+1 < end; i++ {
		if runes[i] == '\n' && runes[i+1] == '\n' {
			if next := skipSpaces(runes, i+2, end); next < end {
				return next
			}
		}
	}
	for i := target; i < end; i++ {
		if runes[i] == '\n' {
			if next := skipSpaces(runes, i+1, end); next < end {
				return next
			}
		}
	}
	for i := target; i < end; i++ {
		if isSentenceBoundarySpace(runes, prevStart, i) {
			if next := skipSpaces(runes, i+1, end); next < end {
				return next
			}
		}
	}
	for i := target; i < end; i++ {
		if unicode.IsSpace(runes[i]) {
			if next := skipSpaces(runes, i+1, end); next < end {
				return next
			}
			break
		}
	}
	return end
}

func skipSpaces(runes []rune, start, end int) int {
	for start < end && unicode.IsSpace(runes[start]) {
		start++
	}
	return start
}

func isSentenceBoundarySpace(runes []rune, minIdx, spaceIdx int) bool {
	if spaceIdx <= minIdx || spaceIdx >= len(runes) || !isBreakWhitespace(runes[spaceIdx]) {
		return false
	}
	j := spaceIdx - 1
	for j >= minIdx && isClosingPunctuation(runes[j]) {
		j--
	}
	return j >= minIdx && isSentenceTerminator(runes[j])
}

func isSentenceTerminator(r rune) bool {
	return r == '.' || r == '?' || r == '!'
}

func isClosingPunctuation(r rune) bool {
	return r == '"' || r == '\'' || r == ')' || r == ']'
}

func isBreakWhitespace(r rune) bool {
	return r == ' ' || r == '\t' || r == '\n'
}

func isWordSpace(r rune) bool {
	return r == ' ' || r == '\t'
}
