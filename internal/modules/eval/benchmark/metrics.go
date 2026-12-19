package benchmark

import (
	"encoding/json"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/usage"
)

type CostPricer interface {
	PriceUsage(modelDefinitionID string, u *usage.Usage, at time.Time) (int64, error)
}

type LoopSignalExtractor func(events []turn.Event) (interventions int)

type TrialMetrics struct {
	LoopTriggered     bool
	LoopInterventions int
	PromptTokens      int64
	CachedTokens      int64
	OutputTokens      int64
	ThinkingTokens    int64
	ToolCalls         int
	CostMicros        int64
}

type RunAggregate struct {
	TrialsCompleted       int
	TrialsPassed          int
	PassAt1               float64
	PassAtK               float64
	PassPowK              float64
	LoopRate              float64
	MeanLoopInterventions float64
	CacheHitRatio         float64
	PromptTokensTotal     int64
	CachedTokensTotal     int64
	OutputTokensTotal     int64
	ThinkingTokensTotal   int64
	MeanCostMicros        int64
	TotalCostMicros       int64
	P50DurationMS         int64
	P95DurationMS         int64
}

func PassAtK(n, c, k int) float64 {
	if n <= 0 || k <= 0 || c <= 0 {
		return 0.0
	}
	if k > n {
		k = n
	}
	if n-c < k {
		return 1.0
	}
	num := binomial(n-c, k)
	den := binomial(n, k)
	if den == 0 {
		return 0.0
	}
	return 1.0 - float64(num)/float64(den)
}

func PassPowK(n, c, k int) float64 {
	if n <= 0 || k <= 0 || c <= 0 {
		return 0.0
	}
	if c >= n {
		return 1.0
	}
	p := float64(c) / float64(n)
	return math.Pow(p, float64(k))
}

func CacheHitRatio(cached, prompt int64) float64 {
	if prompt <= 0 || cached <= 0 {
		return 0.0
	}
	if cached >= prompt {
		return 1.0
	}
	return float64(cached) / float64(prompt)
}

func PercentileMS(values []int64, p float64) int64 {
	if len(values) == 0 {
		return 0
	}
	sorted := slices.Clone(values)
	slices.Sort(sorted)
	if p <= 0 {
		return sorted[0]
	}
	if p >= 100 {
		return sorted[len(sorted)-1]
	}
	rank := int(math.Ceil((p / 100.0) * float64(len(sorted))))
	if rank < 1 {
		rank = 1
	}
	if rank > len(sorted) {
		rank = len(sorted)
	}
	return sorted[rank-1]
}

func DefaultLoopSignalExtractor(events []turn.Event) int {
	count := 0
	for i := range events {
		ev := &events[i]
		if ev.Kind == "turn.doom_loop.v1" || ev.Kind == "turn.loop_intervention.v1" {
			count++
			continue
		}
		if ev.Kind != turnstore.EventKindMessage {
			continue
		}
		llmEv, err := turnstore.RuntimeEventToLLM(ev)
		if err != nil || llmEv == nil || llmEv.Content == nil {
			continue
		}
		for _, part := range llmEv.Content.Parts {
			if part == nil {
				continue
			}
			if part.FunctionResponse != nil {
				if errText, ok := part.FunctionResponse.Response["error"].(string); ok {
					if strings.Contains(errText, "tool_budget_exhausted: loop_repeat") ||
						strings.Contains(errText, "tool_budget_exhausted: loop_oscillation") ||
						strings.Contains(errText, "repeated the same call without new results") ||
						strings.Contains(errText, "repeated the same oscillation cycle without new results") {
						count++
					}
				}
			}
		}
	}
	return count
}

func ExtractTrialMetrics(events []turn.Event, defaultModelDefID string, prices CostPricer, loopExtractor LoopSignalExtractor, at time.Time) (TrialMetrics, error) {
	if loopExtractor == nil {
		loopExtractor = DefaultLoopSignalExtractor
	}
	if at.IsZero() {
		at = time.Now().UTC()
	}
	var m TrialMetrics
	m.LoopInterventions = loopExtractor(events)
	m.LoopTriggered = m.LoopInterventions > 0

	for i := range events {
		ev := &events[i]
		if ev.Kind == turnstore.EventKindMessage {
			if llmEv, err := turnstore.RuntimeEventToLLM(ev); err == nil && llmEv != nil && llmEv.Content != nil {
				for _, part := range llmEv.Content.Parts {
					if part != nil && part.FunctionCall != nil {
						m.ToolCalls++
					}
				}
			}
		}
		if len(ev.ProviderUsage) == 0 {
			continue
		}
		var u llm.UsageMetadata
		if err := json.Unmarshal(ev.ProviderUsage, &u); err != nil {
			continue
		}
		prompt := max(int64(u.PromptTokenCount), 0)
		cached := max(int64(u.CachedContentTokenCount), 0)
		cacheWrite := max(int64(u.CacheCreationTokenCount), 0)
		output := max(int64(u.CandidatesTokenCount), 0)
		thinking := max(int64(u.ThoughtsTokenCount), 0)

		m.PromptTokens += prompt + cached + cacheWrite
		m.CachedTokens += cached
		m.OutputTokens += output
		m.ThinkingTokens += thinking

		if prices != nil {
			modelDefID := strings.TrimSpace(ev.ModelDefinitionID)
			if modelDefID == "" {
				modelDefID = defaultModelDefID
			}
			cost, err := prices.PriceUsage(modelDefID, &usage.Usage{
				InputTokens:      prompt,
				OutputTokens:     output,
				CacheTokens:      cached,
				CacheWriteTokens: cacheWrite,
				ReasoningTokens:  thinking,
			}, at)
			if err != nil {
				return TrialMetrics{}, err
			}
			m.CostMicros += cost
		}
	}
	return m, nil
}

func AggregateRunMetrics(trials []BenchmarkTrial, k int) RunAggregate {
	var agg RunAggregate
	if len(trials) == 0 {
		return agg
	}
	type fixtureCount struct {
		n int
		c int
	}
	byFixture := make(map[string]*fixtureCount)
	durations := make([]int64, 0, len(trials))
	var loopTriggeredCount int
	var totalLoopInterventions int

	for i := range trials {
		tr := &trials[i]
		agg.TrialsCompleted++
		if tr.Passed {
			agg.TrialsPassed++
		}
		if tr.LoopTriggered {
			loopTriggeredCount++
		}
		totalLoopInterventions += tr.LoopInterventions
		agg.PromptTokensTotal += tr.PromptTokens
		agg.CachedTokensTotal += tr.CachedTokens
		agg.OutputTokensTotal += tr.OutputTokens
		agg.ThinkingTokensTotal += tr.ThinkingTokens
		agg.TotalCostMicros += tr.CostMicros
		durations = append(durations, tr.DurationMS)

		fc, ok := byFixture[tr.FixtureID]
		if !ok {
			fc = &fixtureCount{}
			byFixture[tr.FixtureID] = fc
		}
		fc.n++
		if tr.Passed {
			fc.c++
		}
	}

	var sumPassAt1, sumPassAtK, sumPassPowK float64
	for _, fc := range byFixture {
		sumPassAt1 += PassAtK(fc.n, fc.c, 1)
		sumPassAtK += PassAtK(fc.n, fc.c, k)
		sumPassPowK += PassPowK(fc.n, fc.c, k)
	}
	fixtureCountFloat := float64(len(byFixture))
	if fixtureCountFloat > 0 {
		agg.PassAt1 = sumPassAt1 / fixtureCountFloat
		agg.PassAtK = sumPassAtK / fixtureCountFloat
		agg.PassPowK = sumPassPowK / fixtureCountFloat
	}
	completedFloat := float64(agg.TrialsCompleted)
	agg.LoopRate = float64(loopTriggeredCount) / completedFloat
	agg.MeanLoopInterventions = float64(totalLoopInterventions) / completedFloat
	agg.CacheHitRatio = CacheHitRatio(agg.CachedTokensTotal, agg.PromptTokensTotal)
	agg.MeanCostMicros = agg.TotalCostMicros / int64(agg.TrialsCompleted)
	agg.P50DurationMS = PercentileMS(durations, 50)
	agg.P95DurationMS = PercentileMS(durations, 95)
	return agg
}

func binomial(n, k int) int64 {
	if k < 0 || k > n {
		return 0
	}
	if k == 0 || k == n {
		return 1
	}
	if k > n-k {
		k = n - k
	}
	var res int64 = 1
	for i := 1; i <= k; i++ {
		res = res * int64(n-k+i) / int64(i)
	}
	return res
}

type PriceRegistryPricer struct {
	Registry *usage.PriceRegistry
	Currency string
}

func (p *PriceRegistryPricer) PriceUsage(modelDefinitionID string, u *usage.Usage, at time.Time) (int64, error) {
	if p == nil || p.Registry == nil {
		return 0, errorf(ErrorCodeModelUnpriced, "price registry unavailable for model %q", modelDefinitionID)
	}
	currency := strings.TrimSpace(p.Currency)
	if currency == "" {
		currency = "USD"
	}
	price, err := p.Registry.At(modelDefinitionID, currency, at)
	if err != nil || price == nil {
		return 0, errorf(ErrorCodeModelUnpriced, "model %q has no price entry for currency %q", modelDefinitionID, currency)
	}
	return price.CostMicros(u), nil
}
