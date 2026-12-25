package usage

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	pricesFileVersion  = 2
	maxPricesFileBytes = 1 << 20
)

func renamedPriceFileField(key string) (string, bool) {
	switch key {
	case "micros_per_input_token":
		return "micros_per_million_input_tokens", true
	case "micros_per_output_token":
		return "micros_per_million_output_tokens", true
	case "micros_per_cache_token":
		return "micros_per_million_cache_tokens", true
	case "micros_per_cache_write_token":
		return "micros_per_million_cache_write_tokens", true
	case "micros_per_reasoning_token":
		return "micros_per_million_reasoning_tokens", true
	default:
		return "", false
	}
}

type pricesFile struct {
	Version int          `yaml:"version"`
	Prices  []priceEntry `yaml:"prices"`
}

type priceEntry struct {
	ModelDefinitionID                string `yaml:"model_definition_id"`
	Capability                       string `yaml:"capability"`
	Currency                         string `yaml:"currency"`
	MicrosPerMillionInputTokens      int64  `yaml:"micros_per_million_input_tokens"`
	MicrosPerMillionOutputTokens     int64  `yaml:"micros_per_million_output_tokens"`
	MicrosPerMillionCacheTokens      int64  `yaml:"micros_per_million_cache_tokens"`
	MicrosPerMillionCacheWriteTokens int64  `yaml:"micros_per_million_cache_write_tokens"`
	MicrosPerMillionReasoningTokens  int64  `yaml:"micros_per_million_reasoning_tokens"`
	EffectiveFrom                    string `yaml:"effective_from"`
	EffectiveTo                      string `yaml:"effective_to"`
	Source                           string `yaml:"source"`
	MaxReservationRate               int64  `yaml:"max_reservation_rate"`
}

func LoadPricesFile(path string, reg *PriceRegistry) error {
	if reg == nil {
		return codedError(ErrorCodeInvalidArgument, "usage: price registry must not be nil", nil)
	}
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("usage: open price file: %w", err)
	}
	defer func() { _ = file.Close() }()
	return LoadPricesReader(file, reg)
}

func LoadPricesReader(r io.Reader, reg *PriceRegistry) error {
	if reg == nil {
		return codedError(ErrorCodeInvalidArgument, "usage: price registry must not be nil", nil)
	}
	if r == nil {
		return codedError(ErrorCodeInvalidArgument, "usage: price reader must not be nil", nil)
	}
	data, err := io.ReadAll(io.LimitReader(r, maxPricesFileBytes+1))
	if err != nil {
		return fmt.Errorf("usage: read price file: %w", err)
	}
	if len(data) > maxPricesFileBytes {
		return errors.New("usage: price file exceeds the size limit")
	}
	if err := checkLegacyPriceFields(data); err != nil {
		return err
	}
	var doc pricesFile
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&doc); err != nil && !errors.Is(err, io.EOF) {
		return codedError(ErrorCodePriceVersionInvalid, fmt.Sprintf("usage: parse price file: %v", err), err)
	}
	if doc.Version != pricesFileVersion {
		return codedError(ErrorCodePriceVersionInvalid,
			fmt.Sprintf("usage: unsupported price file version %d (supported: %d)", doc.Version, pricesFileVersion), nil)
	}
	for i := range doc.Prices {
		p, err := parsePriceEntry(&doc.Prices[i])
		if err != nil {
			return fmt.Errorf("usage: price entry %d: %w", i, err)
		}
		if err := reg.Put(&p); err != nil {
			return fmt.Errorf("usage: price entry %d: %w", i, err)
		}
	}
	return nil
}

func checkLegacyPriceFields(data []byte) error {
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return codedError(ErrorCodePriceVersionInvalid, fmt.Sprintf("usage: parse price file: %v", err), err)
	}
	var walk func(n *yaml.Node) error
	walk = func(n *yaml.Node) error {
		if n == nil {
			return nil
		}
		if n.Kind == yaml.MappingNode {
			for i := 0; i+1 < len(n.Content); i += 2 {
				k := n.Content[i]
				v := n.Content[i+1]
				if replacement, legacy := renamedPriceFileField(k.Value); legacy {
					return codedError(
						ErrorCodePriceVersionInvalid,
						fmt.Sprintf("usage: price field %q was replaced by %q (prices file version %d uses micro-dollars per million tokens)", k.Value, replacement, pricesFileVersion),
						nil,
					)
				}
				if err := walk(v); err != nil {
					return err
				}
			}
			return nil
		}
		for _, child := range n.Content {
			if err := walk(child); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(&root)
}

func parsePriceEntry(e *priceEntry) (Price, error) {
	from, err := time.Parse(time.RFC3339, e.EffectiveFrom)
	if err != nil {
		return Price{}, errors.New("effective_from must be RFC3339")
	}
	var to time.Time
	if e.EffectiveTo != "" {
		to, err = time.Parse(time.RFC3339, e.EffectiveTo)
		if err != nil {
			return Price{}, errors.New("effective_to must be RFC3339")
		}
		if !to.After(from) {
			return Price{}, errors.New("effective_to must be after effective_from")
		}
	}
	p := Price{
		ModelDefinitionID:                e.ModelDefinitionID,
		Capability:                       e.Capability,
		Currency:                         e.Currency,
		MicrosPerMillionInputTokens:      e.MicrosPerMillionInputTokens,
		MicrosPerMillionOutputTokens:     e.MicrosPerMillionOutputTokens,
		MicrosPerMillionCacheTokens:      e.MicrosPerMillionCacheTokens,
		MicrosPerMillionCacheWriteTokens: e.MicrosPerMillionCacheWriteTokens,
		MicrosPerMillionReasoningTokens:  e.MicrosPerMillionReasoningTokens,
		EffectiveFrom:                    from,
		EffectiveTo:                      to,
		Source:                           e.Source,
		MaxReservationRate:               e.MaxReservationRate,
	}
	if !p.valid() {
		return Price{}, errors.New("invalid price record")
	}
	return p, nil
}
