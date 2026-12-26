package backupcrypto

import (
	"crypto/rand"
	_ "embed"
	"math/big"
	"slices"
	"strings"
	"sync"

	"golang.org/x/text/unicode/norm"
)

const (
	WordListSize     = 2048
	RecoveryWordLen  = 8
	UniquePrefixSize = 4
)

//go:embed bip39_english.txt
var rawEnglishWordList string

type wordIndex struct {
	words  []string
	byWord map[string]int
}

var loadWordList = sync.OnceValue(func() wordIndex {
	lines := strings.Split(strings.TrimSpace(rawEnglishWordList), "\n")
	words := make([]string, 0, len(lines))
	byWord := make(map[string]int, len(lines))
	for _, line := range lines {
		w := strings.TrimSpace(line)
		if w == "" {
			continue
		}
		byWord[w] = len(words)
		words = append(words, w)
	}
	return wordIndex{words: words, byWord: byWord}
})

func WordList() []string {
	idx := loadWordList()
	return slices.Clone(idx.words)
}

func NormalizeWord(raw string) string {
	return strings.ToLower(strings.TrimSpace(norm.NFKD.String(raw)))
}

func LookupWord(raw string) (int, bool) {
	idx := loadWordList()
	pos, ok := idx.byWord[NormalizeWord(raw)]
	return pos, ok
}

func NormalizeWords(words []string) ([]string, error) {
	if len(words) != RecoveryWordLen {
		return nil, errorf(ErrorCodeInvalidWord, "recovery phrase must contain exactly %d words", RecoveryWordLen)
	}
	idx := loadWordList()
	out := make([]string, RecoveryWordLen)
	for i, raw := range words {
		w := NormalizeWord(raw)
		if _, ok := idx.byWord[w]; !ok {
			clear(out)
			return nil, errorf(ErrorCodeInvalidWord, "word %d is not in the recovery dictionary", i+1)
		}
		out[i] = w
	}
	return out, nil
}

func CanonicalWords(words []string) (string, error) {
	normalized, err := NormalizeWords(words)
	if err != nil {
		return "", err
	}
	return strings.Join(normalized, " "), nil
}

func ParseWordsString(raw string) ([]string, error) {
	fields := strings.Fields(norm.NFKD.String(raw))
	return NormalizeWords(fields)
}

func AutocompletePrefix(prefix string) []string {
	normPrefix := NormalizeWord(prefix)
	if normPrefix == "" {
		return nil
	}
	idx := loadWordList()
	pos, _ := slices.BinarySearch(idx.words, normPrefix)
	var matches []string
	for i := pos; i < len(idx.words); i++ {
		if !strings.HasPrefix(idx.words[i], normPrefix) {
			break
		}
		matches = append(matches, idx.words[i])
	}
	return matches
}

func ResolveUniquePrefix(prefix string) (string, bool) {
	normPrefix := NormalizeWord(prefix)
	if normPrefix == "" {
		return "", false
	}
	if _, ok := LookupWord(normPrefix); ok {
		return normPrefix, true
	}
	if len(normPrefix) < UniquePrefixSize {
		return "", false
	}
	matches := AutocompletePrefix(normPrefix)
	if len(matches) == 1 {
		return matches[0], true
	}
	return "", false
}

func GenerateWords() ([]string, error) {
	idx := loadWordList()
	if len(idx.words) != WordListSize {
		return nil, errorf(ErrorCodeInvalidArgument, "embedded dictionary size %d does not equal %d", len(idx.words), WordListSize)
	}
	limit := big.NewInt(int64(len(idx.words)))
	words := make([]string, RecoveryWordLen)
	for i := range RecoveryWordLen {
		n, err := rand.Int(rand.Reader, limit)
		if err != nil {
			clear(words)
			return nil, wrapError(ErrorCodeInvalidArgument, "generate random recovery word", err)
		}
		words[i] = idx.words[n.Int64()]
	}
	return words, nil
}
