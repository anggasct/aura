package privacy

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

const (
	markerPrefix       = "<<PII:"
	escapedMarker      = "<<PII_LIT:"
	markerSuffix       = ">>"
	maxHoldbackBytes   = 64
	nonceByteLength    = 4
	maxCustomTermRunes = 256
)

var (
	emailRegex = regexp.MustCompile(`(?i)\b[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,24}\b`)
	phoneRegex = regexp.MustCompile(`(?:\+\d{1,3}[\s.\-\x{2010}-\x{2015}\x{00A0}]?)?(?:\(\d{2,4}\)[\s.\-\x{2010}-\x{2015}\x{00A0}]?|\d{2,4}[\s.\-\x{2010}-\x{2015}\x{00A0}])\d{2,4}[\s.\-\x{2010}-\x{2015}\x{00A0}]?\d{3,4}\b`)
	cardRegex  = regexp.MustCompile(`(?:\d[\s.\-\x{2010}-\x{2015}\x{00A0}]?){13,19}`)
	ibanRegex  = regexp.MustCompile(`(?i)\b[A-Z]{2}\d{2}(?:[\s\-]?[A-Z0-9]){11,30}\b`)
	ssnRegex   = regexp.MustCompile(`\b\d{3}[\s\-]\d{2}[\s\-]\d{4}\b`)
)

type ScrubMap struct {
	mu          sync.RWMutex
	nonce       string
	forward     map[string]string
	reverse     map[string]string
	counters    map[string]int
	classCounts map[string]int
}

func NewScrubMap() (*ScrubMap, error) {
	var raw [nonceByteLength]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, fmt.Errorf("privacy: generate scrub nonce: %w", err)
	}
	return NewScrubMapWithNonce(hex.EncodeToString(raw[:]))
}

func NewScrubMapWithNonce(nonce string) (*ScrubMap, error) {
	if !isValidScrubNonce(nonce) {
		return nil, newError(ErrorCodeInvalidArgument, "scrub nonce must be a non-empty lowercase hex string")
	}
	return &ScrubMap{
		nonce:       nonce,
		forward:     make(map[string]string),
		reverse:     make(map[string]string),
		counters:    make(map[string]int),
		classCounts: make(map[string]int),
	}, nil
}

func isValidScrubNonce(nonce string) bool {
	if nonce == "" || len(nonce) > nonceByteLength*4 {
		return false
	}
	for i := range len(nonce) {
		c := nonce[i]
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') {
			continue
		}
		return false
	}
	return true
}

func (m *ScrubMap) Nonce() string {
	if m == nil {
		return ""
	}
	return m.nonce
}

func (m *ScrubMap) PlaceholderFor(class, original string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	clsUpper := strings.ToUpper(class)
	key := clsUpper + "\x00" + original
	if existing, ok := m.forward[key]; ok {
		m.classCounts[class]++
		return existing
	}
	m.counters[clsUpper]++
	token := fmt.Sprintf("%s%s:%s:%d%s", markerPrefix, m.nonce, clsUpper, m.counters[clsUpper], markerSuffix)
	m.forward[key] = token
	m.reverse[token] = original
	m.classCounts[class]++
	return token
}

func (m *ScrubMap) Lookup(placeholder string) (string, bool) {
	if m == nil {
		return "", false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, ok := m.reverse[placeholder]
	return v, ok
}

func (m *ScrubMap) HasPlaceholders() bool {
	if m == nil {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.reverse) > 0
}

func (m *ScrubMap) ContainsKnownPlaceholder(text string) bool {
	if m == nil || !strings.Contains(text, markerPrefix+m.nonce+":") {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for token := range m.reverse {
		if strings.Contains(text, token) {
			return true
		}
	}
	return false
}

func (m *ScrubMap) ClassCounts() map[string]int {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[string]int, len(m.classCounts))
	for k, v := range m.classCounts {
		out[k] = v
	}
	return out
}

func (m *ScrubMap) TotalReplacements() int {
	if m == nil {
		return 0
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	total := 0
	for _, v := range m.classCounts {
		total += v
	}
	return total
}

type span struct {
	start int
	end   int
	class string
}

type Scrubber struct {
	classes     map[string]bool
	customTerms []string
}

func NewScrubber(cfg *Config) *Scrubber {
	if cfg == nil {
		def := Default()
		cfg = &def
	}
	cls := make(map[string]bool)
	for _, c := range cfg.EffectiveClasses() {
		cls[c] = true
	}
	terms := make([]string, 0, len(cfg.CustomTerms))
	for _, t := range cfg.CustomTerms {
		trimmed := strings.TrimSpace(t)
		if trimmed != "" && utf8.RuneCountInString(trimmed) <= maxCustomTermRunes {
			terms = append(terms, trimmed)
		}
	}
	return &Scrubber{
		classes:     cls,
		customTerms: terms,
	}
}

func EscapeLiteralMarkers(text string) string {
	if !strings.Contains(text, "<<PII") {
		return text
	}
	var b strings.Builder
	b.Grow(len(text))
	i := 0
	for i < len(text) {
		if strings.HasPrefix(text[i:], "<<PII_LIT") {
			j := i + len("<<PII_LIT")
			for j < len(text) && text[j] == '_' {
				j++
			}
			if j < len(text) && text[j] == ':' {
				b.WriteString(text[i:j])
				b.WriteString("_:")
				i = j + 1
				continue
			}
		}
		if strings.HasPrefix(text[i:], markerPrefix) {
			b.WriteString(escapedMarker)
			i += len(markerPrefix)
			continue
		}
		b.WriteByte(text[i])
		i++
	}
	return b.String()
}

func UnescapeLiteralMarkers(text string) string {
	if !strings.Contains(text, "<<PII_LIT") {
		return text
	}
	var b strings.Builder
	b.Grow(len(text))
	i := 0
	for i < len(text) {
		if strings.HasPrefix(text[i:], "<<PII_LIT") {
			j := i + len("<<PII_LIT")
			for j < len(text) && text[j] == '_' {
				j++
			}
			if j < len(text) && text[j] == ':' {
				underscores := j - (i + len("<<PII_LIT"))
				if underscores == 0 {
					b.WriteString(markerPrefix)
				} else {
					b.WriteString(text[i : j-1])
					b.WriteByte(':')
				}
				i = j + 1
				continue
			}
		}
		b.WriteByte(text[i])
		i++
	}
	return b.String()
}

func (s *Scrubber) ScrubText(text string, m *ScrubMap, extraTerms ...string) string {
	if text == "" || m == nil {
		return text
	}
	escaped := EscapeLiteralMarkers(text)
	normalized, origStart, origEnd := normalizeWithMapping(escaped)

	var spans []span
	if s.classes[ClassEmail] {
		for _, loc := range emailRegex.FindAllStringIndex(normalized, -1) {
			spans = append(spans, span{start: loc[0], end: loc[1], class: ClassEmail})
		}
	}
	if s.classes[ClassIBAN] {
		for _, loc := range ibanRegex.FindAllStringIndex(normalized, -1) {
			candidate := normalized[loc[0]:loc[1]]
			if isValidIBAN(candidate) {
				spans = append(spans, span{start: loc[0], end: loc[1], class: ClassIBAN})
			}
		}
	}
	if s.classes[ClassCard] {
		for _, loc := range cardRegex.FindAllStringIndex(normalized, -1) {
			candidate := strings.TrimRightFunc(normalized[loc[0]:loc[1]], func(r rune) bool {
				return !unicode.IsDigit(r)
			})
			end := loc[0] + len(candidate)
			if end > loc[0] && isValidLuhnCard(candidate) {
				spans = append(spans, span{start: loc[0], end: end, class: ClassCard})
			}
		}
	}
	if s.classes[ClassNationalID] {
		for _, loc := range ssnRegex.FindAllStringIndex(normalized, -1) {
			if isValidSSN(normalized[loc[0]:loc[1]]) {
				spans = append(spans, span{start: loc[0], end: loc[1], class: ClassNationalID})
			}
		}
	}
	if s.classes[ClassPhone] {
		for _, loc := range phoneRegex.FindAllStringIndex(normalized, -1) {
			candidate := normalized[loc[0]:loc[1]]
			if isValidPhone(candidate) {
				spans = append(spans, span{start: loc[0], end: loc[1], class: ClassPhone})
			}
		}
	}
	for _, term := range s.customTerms {
		spans = append(spans, findCaseInsensitiveSpans(normalized, norm.NFKC.String(term), ClassCustom)...)
	}
	for _, term := range extraTerms {
		trimmed := strings.TrimSpace(term)
		if trimmed != "" {
			spans = append(spans, findCaseInsensitiveSpans(normalized, norm.NFKC.String(trimmed), ClassNER)...)
		}
	}

	if len(spans) == 0 {
		return escaped
	}

	mapped := make([]span, 0, len(spans))
	for _, sp := range spans {
		if sp.start < 0 || sp.end <= sp.start || sp.end > len(normalized) {
			continue
		}
		oStart := origStart[sp.start]
		oEnd := origEnd[sp.end-1]
		if oEnd > oStart && oEnd <= len(escaped) {
			mapped = append(mapped, span{start: oStart, end: oEnd, class: sp.class})
		}
	}
	selected := selectLongestNonOverlapping(mapped)
	if len(selected) == 0 {
		return escaped
	}

	var b strings.Builder
	b.Grow(len(escaped))
	cursor := 0
	for _, sp := range selected {
		if sp.start < cursor {
			continue
		}
		b.WriteString(escaped[cursor:sp.start])
		original := escaped[sp.start:sp.end]
		b.WriteString(m.PlaceholderFor(sp.class, original))
		cursor = sp.end
	}
	b.WriteString(escaped[cursor:])
	return b.String()
}

func RehydrateText(text string, m *ScrubMap) string {
	if text == "" {
		return text
	}
	out := text
	if m != nil && strings.Contains(out, markerPrefix+m.nonce+":") {
		m.mu.RLock()
		tokens := make([]string, 0, len(m.reverse))
		for token := range m.reverse {
			tokens = append(tokens, token)
		}
		sort.Slice(tokens, func(i, j int) bool { return len(tokens[i]) > len(tokens[j]) })
		for _, token := range tokens {
			out = strings.ReplaceAll(out, token, m.reverse[token])
		}
		m.mu.RUnlock()
	}
	return UnescapeLiteralMarkers(out)
}

type StreamRehydrator struct {
	scrubMap *ScrubMap
	buf      string
}

func NewStreamRehydrator(m *ScrubMap) *StreamRehydrator {
	return &StreamRehydrator{scrubMap: m}
}

func (r *StreamRehydrator) WriteChunk(chunk string) string {
	if chunk == "" {
		return ""
	}
	data := r.buf + chunk
	r.buf = ""
	var out strings.Builder
	out.Grow(len(data))

	i := 0
	for i < len(data) {
		idx := strings.IndexByte(data[i:], '<')
		if idx < 0 {
			out.WriteString(data[i:])
			break
		}
		out.WriteString(data[i : i+idx])
		i += idx

		rem := data[i:]
		if strings.HasPrefix(rem, "<<PII_LIT") {
			j := len("<<PII_LIT")
			for j < len(rem) && rem[j] == '_' && j < maxHoldbackBytes {
				j++
			}
			if j < len(rem) && rem[j] == ':' {
				underscores := j - len("<<PII_LIT")
				if underscores == 0 {
					out.WriteString(markerPrefix)
				} else {
					out.WriteString(rem[:j-1])
					out.WriteByte(':')
				}
				i += j + 1
				continue
			}
			if j == len(rem) && len(rem) < maxHoldbackBytes {
				r.buf = rem
				break
			}
			out.WriteByte('<')
			i++
			continue
		}
		if r.scrubMap != nil && strings.HasPrefix(rem, markerPrefix) {
			endIdx := strings.Index(rem, markerSuffix)
			if endIdx >= 0 && endIdx+len(markerSuffix) <= maxHoldbackBytes {
				candidate := rem[:endIdx+len(markerSuffix)]
				if orig, ok := r.scrubMap.Lookup(candidate); ok {
					out.WriteString(orig)
					i += len(candidate)
					continue
				}
				out.WriteByte('<')
				i++
				continue
			}
			if len(rem) < maxHoldbackBytes && isPotentialPlaceholderPrefix(rem, r.scrubMap.Nonce()) {
				r.buf = rem
				break
			}
			out.WriteByte('<')
			i++
			continue
		}
		if len(rem) < len(escapedMarker) && (strings.HasPrefix(escapedMarker, rem) || strings.HasPrefix(markerPrefix, rem)) {
			r.buf = rem
			break
		}
		out.WriteByte('<')
		i++
	}
	return out.String()
}

func (r *StreamRehydrator) Flush() string {
	if r.buf == "" {
		return ""
	}
	rem := r.buf
	r.buf = ""
	return RehydrateText(rem, r.scrubMap)
}

func isPotentialPlaceholderPrefix(rem, nonce string) bool {
	if !strings.HasPrefix(rem, markerPrefix) {
		return false
	}
	expectedPrefix := markerPrefix + nonce + ":"
	if len(rem) <= len(expectedPrefix) {
		return strings.HasPrefix(expectedPrefix, rem)
	}
	if !strings.HasPrefix(rem, expectedPrefix) {
		return false
	}
	for i := len(expectedPrefix); i < len(rem); i++ {
		c := rem[i]
		if (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == ':' || c == '>' {
			continue
		}
		return false
	}
	return true
}

// normalizeWithMapping applies Unicode NFKC per rune while preserving byte
// offsets back into the original string so replacements never drift.
func normalizeWithMapping(src string) (normalized string, origStart, origEnd []int) {
	var b strings.Builder
	b.Grow(len(src))
	origStart = make([]int, 0, len(src))
	origEnd = make([]int, 0, len(src))
	for idx, r := range src {
		rLen := utf8.RuneLen(r)
		nfkc := norm.NFKC.String(string(r))
		for j := range len(nfkc) {
			b.WriteByte(nfkc[j])
			origStart = append(origStart, idx)
			origEnd = append(origEnd, idx+rLen)
		}
	}
	return b.String(), origStart, origEnd
}

func selectLongestNonOverlapping(spans []span) []span {
	sort.Slice(spans, func(i, j int) bool {
		if spans[i].start != spans[j].start {
			return spans[i].start < spans[j].start
		}
		return (spans[i].end - spans[i].start) > (spans[j].end - spans[j].start)
	})
	selected := make([]span, 0, len(spans))
	lastEnd := 0
	for _, sp := range spans {
		if sp.start >= lastEnd {
			selected = append(selected, sp)
			lastEnd = sp.end
		}
	}
	return selected
}

func findCaseInsensitiveSpans(text, term, class string) []span {
	if term == "" {
		return nil
	}
	lowerText := strings.ToLower(text)
	lowerTerm := strings.ToLower(term)
	if len(lowerText) != len(text) {
		var out []span
		offset := 0
		for {
			idx := strings.Index(text[offset:], term)
			if idx < 0 {
				break
			}
			start := offset + idx
			out = append(out, span{start: start, end: start + len(term), class: class})
			offset = start + len(term)
		}
		return out
	}
	var out []span
	offset := 0
	for {
		idx := strings.Index(lowerText[offset:], lowerTerm)
		if idx < 0 {
			break
		}
		start := offset + idx
		out = append(out, span{start: start, end: start + len(lowerTerm), class: class})
		offset = start + len(lowerTerm)
	}
	return out
}

func isValidLuhnCard(raw string) bool {
	digits := make([]int, 0, 19)
	for _, r := range raw {
		if r >= '0' && r <= '9' {
			digits = append(digits, int(r-'0'))
		}
	}
	if len(digits) < 13 || len(digits) > 19 {
		return false
	}
	sum := 0
	double := false
	for i := len(digits) - 1; i >= 0; i-- {
		d := digits[i]
		if double {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		double = !double
	}
	return sum%10 == 0
}

func isValidIBAN(raw string) bool {
	var cleaned strings.Builder
	cleaned.Grow(len(raw))
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			cleaned.WriteRune(unicode.ToUpper(r))
		}
	}
	s := cleaned.String()
	if len(s) < 15 || len(s) > 34 {
		return false
	}
	rearranged := s[4:] + s[:4]
	rem := 0
	for i := range len(rearranged) {
		ch := rearranged[i]
		switch {
		case ch >= '0' && ch <= '9':
			rem = (rem*10 + int(ch-'0')) % 97
		case ch >= 'A' && ch <= 'Z':
			val := int(ch-'A') + 10
			rem = (rem*10 + val/10) % 97
			rem = (rem*10 + val%10) % 97
		default:
			return false
		}
	}
	return rem == 1
}

func isValidSSN(raw string) bool {
	var digits strings.Builder
	for _, r := range raw {
		if r >= '0' && r <= '9' {
			digits.WriteRune(r)
		}
	}
	s := digits.String()
	if len(s) != 9 {
		return false
	}
	area, _ := strconv.Atoi(s[:3])
	group, _ := strconv.Atoi(s[3:5])
	serial, _ := strconv.Atoi(s[5:])
	if area == 0 || area == 666 || area >= 900 || group == 0 || serial == 0 {
		return false
	}
	return true
}

func isValidPhone(raw string) bool {
	digits := 0
	for _, r := range raw {
		if r >= '0' && r <= '9' {
			digits++
		}
	}
	if digits < 7 || digits > 15 {
		return false
	}
	if len(raw) == 10 && raw[4] == '-' && raw[7] == '-' {
		return false
	}
	return !slices.Contains([]string{"0000000", "1234567"}, raw)
}
