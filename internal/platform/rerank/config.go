package rerank

import (
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/secret"
)

const (
	APIStyleCohere = "cohere"
	APIStyleVoyage = "voyage"
	APIStyleTEI    = "tei"

	DefaultTimeout = 500 * time.Millisecond
	MaxDocuments   = 50
)

type Config struct {
	BaseURL  string
	Model    string
	APIStyle string
	Timeout  time.Duration
}

type Result struct {
	Index int
	Score float64
}

func ResolveCredential(ref secret.Ref) (string, bool) {
	if ref.IsZero() {
		return "", true
	}
	value, err := ref.Reference().Resolve()
	value = strings.TrimSpace(value)
	if err != nil || value == "" {
		return "", false
	}
	return value, true
}
