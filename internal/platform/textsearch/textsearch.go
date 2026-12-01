package textsearch

import (
	"math"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	DefaultHalfLifeDays = 30.0
	maxTokenRunes       = 64
	maxTokens           = 32
	bm25Weight          = 0.75
	recencyWeight       = 0.25
)

func isWordChar(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r > 127
}

func isStopword(token string) bool {
	switch strings.ToLower(token) {
	case "the", "and", "for", "with", "that", "this", "from", "are", "was", "were", "you", "your",
		"yang", "dan", "di", "ke", "dari", "ini", "itu", "aku", "saya", "kita", "kami",
		"ya", "kan", "eh", "dong", "nih", "loh", "ada", "atau", "untuk", "pada", "juga",
		"dengan", "sudah", "belum", "lagi", "tadi", "bisa":
		return true
	default:
		return false
	}
}

func Tokenize(raw string) []string {
	terms := strings.FieldsFunc(raw, func(r rune) bool { return !isWordChar(r) })
	tokens := make([]string, 0, min(len(terms), maxTokens))
	for _, term := range terms {
		term = strings.TrimSpace(term)
		if term == "" || utf8.RuneCountInString(term) > maxTokenRunes {
			continue
		}
		tokens = append(tokens, term)
		if len(tokens) >= maxTokens {
			break
		}
	}
	return tokens
}

func FilterStopwords(tokens []string) []string {
	if len(tokens) == 0 {
		return nil
	}
	filtered := make([]string, 0, len(tokens))
	for _, token := range tokens {
		if !isStopword(token) {
			filtered = append(filtered, token)
		}
	}
	if len(filtered) == 0 {
		return slices.Clone(tokens)
	}
	return filtered
}

func isConversationalFiller(token string) bool {
	switch strings.ToLower(token) {
	case "hi", "hey", "hello", "ok", "okay", "thanks", "thank", "thx", "please", "pls",
		"yes", "yeah", "yep", "nope", "nah", "sure", "cool", "nice", "just", "really",
		"maybe", "actually", "give", "tell", "what", "how", "why", "who", "when", "where",
		"can", "could", "would", "should",
		"does", "did", "has", "have", "had", "been", "being", "will", "shall", "might",
		"must", "may", "also", "too", "very", "quite", "pretty", "basically", "literally",
		"anyway", "well", "probably", "perhaps", "yo", "sup",
		"helo", "halo", "hai", "oke", "okey", "sip", "siap", "makasih", "terima",
		"coba", "lu", "lo", "gue", "gw", "kamu", "kau", "kasih", "minta", "tolong",
		"saran", "kok", "lama", "bantu", "gimana", "bagaimana", "kenapa", "mengapa",
		"apa", "aja", "saja", "banget", "bgt", "deh", "sih", "yah", "yuk", "iya",
		"udah", "tuh", "nya", "bro", "gan", "kak", "mas", "mbak",
		"emang", "emg", "memang", "mmg", "cuma", "cuman", "doang", "hanya", "kalo", "kalau",
		"kayak", "kaya", "kyk", "kayaknya", "sepertinya", "gitu", "gini", "begitu", "begini",
		"lah", "kah", "pun", "lho", "masa", "masak", "terus", "trus", "trs", "habis", "abis",
		"paling", "malah", "padahal", "lagian", "bener", "beneran", "serius", "kira",
		"mungkin", "barangkali", "mau", "pengen", "pingin", "ingin", "boleh", "harus", "mesti",
		"pake", "pakai", "buat", "biar", "supaya", "jadi", "sama", "dulu", "nanti",
		"sekarang", "skrg", "tahu", "tau", "ngerti", "paham", "lihat", "liat", "tanya", "nanya",
		"bilang", "ngomong", "ingat", "inget", "belom", "blm", "sdh",
		"wkwk", "wkwkwk", "haha", "hehe", "hmm", "hm", "oh", "ah":
		return true
	default:
		return false
	}
}

func MeaningfulTokens(tokens []string) []string {
	if len(tokens) == 0 {
		return nil
	}
	var meaningful []string
	for _, token := range tokens {
		if !isStopword(token) && !isConversationalFiller(token) {
			meaningful = append(meaningful, token)
		}
	}
	return meaningful
}

func isShortAcronym(token string) bool {
	if utf8.RuneCountInString(token) != 2 {
		return false
	}
	hasUpper := false
	for _, r := range token {
		if !unicode.IsLetter(r) {
			return false
		}
		if unicode.IsUpper(r) {
			hasUpper = true
		}
	}
	return hasUpper
}

func hasTechIdentifierHint(s string) bool {
	for _, r := range s {
		if (r >= '0' && r <= '9') || strings.ContainsRune("/_-.:`#", r) {
			return true
		}
	}
	return false
}

func IsNoiseQuery(query string) bool {
	raw := Tokenize(query)
	meaningful := MeaningfulTokens(raw)
	if len(meaningful) == 0 {
		return true
	}
	if len(meaningful) == 1 && utf8.RuneCountInString(meaningful[0]) < 3 && !hasTechIdentifierHint(query) && !isShortAcronym(meaningful[0]) {
		return true
	}
	return false
}

func quoteToken(token string) string {
	return `"` + strings.ReplaceAll(token, `"`, `""`) + `"`
}

func joinFTS(tokens []string, sep string) string {
	quoted := make([]string, 0, len(tokens))
	for _, token := range tokens {
		if token == "" {
			continue
		}
		quoted = append(quoted, quoteToken(token))
	}
	return strings.Join(quoted, sep)
}

func FTSAndQuery(tokens []string) string {
	return joinFTS(tokens, " ")
}

func FTSOrQuery(tokens []string) string {
	return joinFTS(tokens, " OR ")
}

func BM25Magnitude(rank float64) float64 {
	if math.IsNaN(rank) || math.IsInf(rank, 0) {
		return 0
	}
	return max(0, -rank)
}

func NormalizeBM25(rank, maxMag float64) float64 {
	if maxMag <= 0 || math.IsNaN(maxMag) || math.IsInf(maxMag, 0) {
		return 1.0
	}
	return BM25Magnitude(rank) / maxMag
}

func RecencyScore(now, ts time.Time, halfLifeDays float64) float64 {
	if halfLifeDays <= 0 || math.IsNaN(halfLifeDays) || math.IsInf(halfLifeDays, 0) {
		return 1.0
	}
	ageDays := max(0, now.Sub(ts).Hours()/24)
	return math.Exp(-math.Ln2 * ageDays / halfLifeDays)
}

func CombineScore(bm25Norm, recency float64) float64 {
	return bm25Weight*bm25Norm + recencyWeight*recency
}
