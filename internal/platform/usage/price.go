package usage

import (
	"math"
	"slices"
	"sync"
	"time"
)

const tokensPerMillion = 1_000_000

type Price struct {
	ModelDefinitionID                string
	Capability                       string
	Currency                         string
	MicrosPerMillionInputTokens      int64
	MicrosPerMillionOutputTokens     int64
	MicrosPerMillionCacheTokens      int64
	MicrosPerMillionCacheWriteTokens int64
	MicrosPerMillionReasoningTokens  int64
	MicrosPerAudioSecond             int64
	MicrosPerTTSChar                 int64
	MicrosPerVisionFrame             int64
	MicrosPerTelephonySecond         int64
	MicrosPerImage                   int64
	EffectiveFrom                    time.Time
	EffectiveTo                      time.Time
	Source                           string
	MaxReservationRate               int64
}

func (p *Price) valid() bool {
	return p.ModelDefinitionID != "" &&
		p.Currency != "" &&
		p.MicrosPerMillionInputTokens >= 0 &&
		p.MicrosPerMillionOutputTokens >= 0 &&
		p.MicrosPerMillionCacheTokens >= 0 &&
		p.MicrosPerMillionCacheWriteTokens >= 0 &&
		p.MicrosPerMillionReasoningTokens >= 0 &&
		p.MicrosPerAudioSecond >= 0 &&
		p.MicrosPerTTSChar >= 0 &&
		p.MicrosPerVisionFrame >= 0 &&
		p.MicrosPerTelephonySecond >= 0 &&
		p.MicrosPerImage >= 0 &&
		p.MaxReservationRate >= 100
}

func (p *Price) IsZeroRate() bool {
	if p == nil {
		return false
	}
	if p.Source == "operator_local" || p.Source == "operator_unmetered" {
		return true
	}
	return p.MicrosPerMillionInputTokens == 0 &&
		p.MicrosPerMillionOutputTokens == 0 &&
		p.MicrosPerMillionCacheTokens == 0 &&
		p.MicrosPerMillionCacheWriteTokens == 0 &&
		p.MicrosPerMillionReasoningTokens == 0 &&
		p.MicrosPerAudioSecond == 0 &&
		p.MicrosPerTTSChar == 0 &&
		p.MicrosPerVisionFrame == 0 &&
		p.MicrosPerTelephonySecond == 0 &&
		p.MicrosPerImage == 0
}

func tokenMicrosFromScaled(sum int64) int64 {
	if sum <= 0 {
		return 0
	}
	if sum == math.MaxInt64 {
		return math.MaxInt64
	}
	return (sum-1)/tokensPerMillion + 1
}

func (p *Price) appliesAt(modelDefinitionID, currency string, at time.Time) bool {
	if p.ModelDefinitionID != modelDefinitionID || p.Currency != currency {
		return false
	}
	if at.Before(p.EffectiveFrom) {
		return false
	}
	return p.EffectiveTo.IsZero() || !at.After(p.EffectiveTo)
}

func (p *Price) ReserveCostMicros(inputTokens, requestedMaxOutputTokens int64) int64 {
	if p.IsZeroRate() {
		return 0
	}
	in := mulChecked(inputTokens, p.MicrosPerMillionInputTokens)
	out := mulChecked(requestedMaxOutputTokens, p.MicrosPerMillionOutputTokens)
	estimate := tokenMicrosFromScaled(addChecked(in, out))
	reserved := mulChecked(estimate, p.MaxReservationRate) / 100
	if reserved < 1 {
		return 1
	}
	return reserved
}

func (p *Price) ReserveRequestCostMicros(req *ReserveRequest) int64 {
	if p.IsZeroRate() {
		return 0
	}
	if req == nil {
		return 1
	}
	if req.EstimatedAudioSeconds == 0 && req.EstimatedTTSChars == 0 && req.EstimatedVisionFrames == 0 && req.EstimatedTelephonySeconds == 0 && req.EstimatedImages == 0 {
		return p.ReserveCostMicros(req.KnownInputTokens, req.RequestedMaxOutputTokens)
	}
	in := mulChecked(req.KnownInputTokens, p.MicrosPerMillionInputTokens)
	out := mulChecked(req.RequestedMaxOutputTokens, p.MicrosPerMillionOutputTokens)
	tokens := tokenMicrosFromScaled(addChecked(in, out))
	audio := mulChecked(req.EstimatedAudioSeconds, p.MicrosPerAudioSecond)
	tts := mulChecked(req.EstimatedTTSChars, p.MicrosPerTTSChar)
	vision := mulChecked(req.EstimatedVisionFrames, p.MicrosPerVisionFrame)
	telephony := mulChecked(req.EstimatedTelephonySeconds, p.MicrosPerTelephonySecond)
	images := mulChecked(int64(req.EstimatedImages), p.MicrosPerImage)
	estimate := addChecked(addChecked(addChecked(addChecked(addChecked(tokens, audio), tts), vision), telephony), images)
	if estimate == 0 && req.KnownInputTokens == 0 && req.RequestedMaxOutputTokens == 0 {
		return 0
	}
	reserved := mulChecked(estimate, p.MaxReservationRate) / 100
	if reserved < 1 {
		return 1
	}
	return reserved
}

func (p *Price) CostMicros(usage *Usage) int64 {
	if usage == nil || p.IsZeroRate() {
		return 0
	}
	cacheRate := p.MicrosPerMillionCacheTokens
	if cacheRate == 0 {
		cacheRate = p.MicrosPerMillionInputTokens
	}
	cacheWriteRate := p.MicrosPerMillionCacheWriteTokens
	if cacheWriteRate == 0 {
		cacheWriteRate = p.MicrosPerMillionInputTokens
	}
	reasoningRate := p.MicrosPerMillionReasoningTokens
	if reasoningRate == 0 {
		reasoningRate = p.MicrosPerMillionOutputTokens
	}
	tokenSum := mulChecked(usage.InputTokens, p.MicrosPerMillionInputTokens)
	tokenSum = addChecked(tokenSum, mulChecked(usage.OutputTokens, p.MicrosPerMillionOutputTokens))
	tokenSum = addChecked(tokenSum, mulChecked(usage.CacheTokens, cacheRate))
	tokenSum = addChecked(tokenSum, mulChecked(usage.CacheWriteTokens, cacheWriteRate))
	tokenSum = addChecked(tokenSum, mulChecked(usage.ReasoningTokens, reasoningRate))
	total := tokenMicrosFromScaled(tokenSum)
	total = addChecked(total, mulChecked(usage.AudioSeconds, p.MicrosPerAudioSecond))
	total = addChecked(total, mulChecked(usage.TTSCharacters, p.MicrosPerTTSChar))
	total = addChecked(total, mulChecked(usage.VisionFrames, p.MicrosPerVisionFrame))
	total = addChecked(total, mulChecked(usage.TelephonySeconds, p.MicrosPerTelephonySecond))
	total = addChecked(total, mulChecked(usage.GeneratedImages, p.MicrosPerImage))
	return total
}

type Usage struct {
	InputTokens      int64
	OutputTokens     int64
	CacheTokens      int64
	CacheWriteTokens int64
	ReasoningTokens  int64
	AudioSeconds     int64
	TTSCharacters    int64
	VisionFrames     int64
	TelephonySeconds int64
	GeneratedImages  int64
}

func (u *Usage) valid() bool {
	if u == nil {
		return false
	}
	return u.InputTokens >= 0 && u.OutputTokens >= 0 && u.CacheTokens >= 0 && u.CacheWriteTokens >= 0 && u.ReasoningTokens >= 0 && u.AudioSeconds >= 0 && u.TTSCharacters >= 0 && u.VisionFrames >= 0 && u.TelephonySeconds >= 0 && u.GeneratedImages >= 0
}

type PriceRegistry struct {
	mu     sync.RWMutex
	prices []Price
}

func NewPriceRegistry() *PriceRegistry {
	return &PriceRegistry{}
}

func (r *PriceRegistry) Put(p *Price) error {
	if !p.valid() {
		return codedError(ErrorCodePriceVersionInvalid, "invalid price record", nil)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.prices = append(r.prices, *p)
	return nil
}

func isDefinitionPriceSource(source string) bool {
	switch source {
	case "config", "operator_local", "operator_unmetered":
		return true
	default:
		return false
	}
}

func (r *PriceRegistry) ReplaceDefinitionPrices(next []Price) error {
	for i := range next {
		if !next[i].valid() {
			return codedError(ErrorCodePriceVersionInvalid, "invalid price record", nil)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	kept := make([]Price, 0, len(r.prices)+len(next))
	for i := range r.prices {
		if !isDefinitionPriceSource(r.prices[i].Source) {
			kept = append(kept, r.prices[i])
		}
	}
	kept = append(kept, next...)
	r.prices = kept
	return nil
}

func (r *PriceRegistry) At(modelDefinitionID, currency string, at time.Time) (*Price, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.atLocked(modelDefinitionID, currency, at), nil
}

func (r *PriceRegistry) ResolveImagePrice(modelDefinitionID, quality, size, currency string, at time.Time) *Price {
	r.mu.RLock()
	defer r.mu.RUnlock()
	candidates := make([]string, 0, 4)
	if quality != "" && size != "" {
		candidates = append(candidates, "image_gen:"+modelDefinitionID+":"+quality+":"+size)
	}
	if quality != "" {
		candidates = append(candidates, "image_gen:"+modelDefinitionID+":"+quality)
	}
	candidates = append(candidates, "image_gen:"+modelDefinitionID, modelDefinitionID)
	for _, key := range candidates {
		if p := r.atLocked(key, currency, at); p != nil {
			return p
		}
	}
	return nil
}

func (r *PriceRegistry) atLocked(modelDefinitionID, currency string, at time.Time) *Price {
	var best *Price
	for i := range r.prices {
		p := &r.prices[i]
		if !p.appliesAt(modelDefinitionID, currency, at) {
			continue
		}
		if best == nil || p.EffectiveFrom.After(best.EffectiveFrom) {
			best = p
		}
	}
	return best
}

func (r *PriceRegistry) All() []Price {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := slices.Clone(r.prices)
	slices.SortFunc(out, func(a, b Price) int {
		if a.ModelDefinitionID != b.ModelDefinitionID {
			if a.ModelDefinitionID < b.ModelDefinitionID {
				return -1
			}
			return 1
		}
		return a.EffectiveFrom.Compare(b.EffectiveFrom)
	})
	return out
}

func mulChecked(a, b int64) int64 {
	if a <= 0 || b <= 0 {
		return 0
	}
	if a > math.MaxInt64/b {
		return math.MaxInt64
	}
	return a * b
}

func addChecked(a, b int64) int64 {
	if a <= 0 {
		return max(0, b)
	}
	if b <= 0 {
		return a
	}
	if a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}
