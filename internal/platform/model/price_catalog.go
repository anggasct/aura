package model

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

//go:embed catalog.json
var embeddedCatalogJSON []byte

const CatalogMaxAge = 90 * 24 * time.Hour

var modelDateSuffixPattern = regexp.MustCompile(`-(?:\d{8}|\d{4}-\d{2}-\d{2})$`)

type CatalogPrice struct {
	MicrosPerMillionInputTokens      int64 `json:"micros_per_million_input_tokens"`
	MicrosPerMillionOutputTokens     int64 `json:"micros_per_million_output_tokens"`
	MicrosPerMillionCacheTokens      int64 `json:"micros_per_million_cache_tokens,omitempty"`
	MicrosPerMillionCacheWriteTokens int64 `json:"micros_per_million_cache_write_tokens,omitempty"`
	MicrosPerMillionReasoningTokens  int64 `json:"micros_per_million_reasoning_tokens,omitempty"`
}

func (p CatalogPrice) HasRates() bool {
	return p.MicrosPerMillionInputTokens > 0 ||
		p.MicrosPerMillionOutputTokens > 0 ||
		p.MicrosPerMillionCacheTokens > 0 ||
		p.MicrosPerMillionCacheWriteTokens > 0 ||
		p.MicrosPerMillionReasoningTokens > 0
}

type ProviderCatalog struct {
	Recommended []string                `json:"recommended"`
	Models      map[string]CatalogPrice `json:"models"`
}

type PriceCatalog struct {
	AsOf      string                     `json:"as_of"`
	Providers map[string]ProviderCatalog `json:"providers"`
}

var loadCatalogOnce = sync.OnceValues(func() (*PriceCatalog, error) {
	var cat PriceCatalog
	if err := json.Unmarshal(embeddedCatalogJSON, &cat); err != nil {
		return nil, fmt.Errorf("model: parse embedded catalog: %w", err)
	}
	return &cat, nil
})

func LoadCatalog() (*PriceCatalog, error) {
	return loadCatalogOnce()
}

func CatalogFreshnessError(now time.Time, maxAge time.Duration) error {
	cat, err := LoadCatalog()
	if err != nil {
		return err
	}
	asOf, err := time.Parse("2006-01-02", strings.TrimSpace(cat.AsOf))
	if err != nil {
		return newError(ErrorCodeInvalidArgument, "", "", fmt.Sprintf("model: invalid catalog as_of date %q", cat.AsOf))
	}
	age := now.UTC().Sub(asOf.UTC())
	if age > maxAge {
		return newError(ErrorCodeInvalidArgument, "", "", fmt.Sprintf("model: price catalog as_of %s is %d days old (maximum %d days)", cat.AsOf, int(age/(24*time.Hour)), int(maxAge/(24*time.Hour))))
	}
	return nil
}

func CheckCatalogFreshness(now time.Time) error {
	return CatalogFreshnessError(now, CatalogMaxAge)
}

func normalizeCatalogProvider(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "google", "google-gemini":
		return "gemini"
	default:
		return strings.ToLower(strings.TrimSpace(provider))
	}
}

func CatalogProviderForTarget(provider, protocol, baseURL string) string {
	if norm := normalizeCatalogProvider(provider); norm != "" {
		if cat, err := LoadCatalog(); err == nil {
			if _, ok := cat.Providers[norm]; ok {
				return norm
			}
		}
	}
	if u, err := url.Parse(strings.TrimSpace(baseURL)); err == nil {
		switch strings.ToLower(u.Hostname()) {
		case "api.openai.com":
			return "openai"
		case "api.anthropic.com":
			return "anthropic"
		case "generativelanguage.googleapis.com":
			return "gemini"
		case "openrouter.ai":
			return "openrouter"
		}
	}
	switch strings.ToLower(strings.TrimSpace(protocol)) {
	case ProtocolAnthropicMessages:
		return "anthropic"
	case ProtocolGeminiNative:
		return "gemini"
	default:
		return ""
	}
}

func StripModelDateSuffix(modelID string) string {
	return modelDateSuffixPattern.ReplaceAllString(strings.TrimSpace(modelID), "")
}

func LookupCatalogPrice(provider, modelID string) (CatalogPrice, bool) {
	cat, err := LoadCatalog()
	if err != nil {
		return CatalogPrice{}, false
	}
	provKey := normalizeCatalogProvider(provider)
	prov, ok := cat.Providers[provKey]
	if !ok {
		return CatalogPrice{}, false
	}
	cleanID := strings.TrimSpace(modelID)
	if provKey == "gemini" {
		cleanID = strings.TrimPrefix(cleanID, "models/")
	}
	if cleanID == "" {
		return CatalogPrice{}, false
	}
	if price, found := lookupProviderModelPrice(prov.Models, cleanID); found {
		return price, true
	}
	stripped := StripModelDateSuffix(cleanID)
	if stripped != cleanID {
		if price, found := lookupProviderModelPrice(prov.Models, stripped); found {
			return price, true
		}
	}
	if provKey == "openrouter" {
		if upstream, subID, hasSlash := strings.Cut(cleanID, "/"); hasSlash {
			if price, found := LookupCatalogPrice(upstream, subID); found {
				return price, true
			}
		}
	}
	return CatalogPrice{}, false
}

func lookupProviderModelPrice(models map[string]CatalogPrice, id string) (CatalogPrice, bool) {
	if price, ok := models[id]; ok {
		return price, true
	}
	lower := strings.ToLower(id)
	if price, ok := models[lower]; ok {
		return price, true
	}
	return CatalogPrice{}, false
}

func RecommendedModels(provider string) []string {
	cat, err := LoadCatalog()
	if err != nil {
		return nil
	}
	prov, ok := cat.Providers[normalizeCatalogProvider(provider)]
	if !ok {
		return nil
	}
	return slices.Clone(prov.Recommended)
}
