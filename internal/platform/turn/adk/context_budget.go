package runtimeadk

import (
	"context"
	"fmt"
	"math"
	"strings"
)

const (
	defaultContextHighWaterRatio = 0.90
	maxBudgetLineBytes           = 240
	budgetMicrosPerDollar        = 1_000_000.0
	advisoryMinThresholdPct      = 70
	advisoryLeadPct              = 15
	bytesPerEstimatedToken       = 4
)

type BudgetSnapshot struct {
	DailyCapMicros         int64
	DailyRemainingMicros   int64
	MonthlyCapMicros       int64
	MonthlyRemainingMicros int64
}

type BudgetSnapshotReader interface {
	BudgetSnapshot(ctx context.Context) (BudgetSnapshot, error)
}

func WithBudgetSnapshotReader(r BudgetSnapshotReader) ExecutorOption {
	return func(e *ADKExecutor) error {
		if r == nil {
			return invalidArgument("budget snapshot reader must not be nil")
		}
		e.budgetReader = r
		return nil
	}
}

func WithContextBudgetPolicy(highWaterRatio float64, compactAvailable bool) ExecutorOption {
	return func(e *ADKExecutor) error {
		if !(highWaterRatio > 0 && highWaterRatio < 1) {
			return invalidArgument("high water ratio must be in (0,1)")
		}
		e.contextHighWaterRatio = highWaterRatio
		e.contextCompactAvailable = compactAvailable
		e.contextBudgetPolicySet = true
		return nil
	}
}

func (x *ADKExecutor) effectiveContextBudgetPolicy() (highWaterRatio float64, compactAvailable bool) {
	highWaterRatio = defaultContextHighWaterRatio
	if x.contextHighWaterRatio > 0 && x.contextHighWaterRatio < 1 {
		highWaterRatio = x.contextHighWaterRatio
	}
	if x.contextBudgetPolicySet {
		return highWaterRatio, x.contextCompactAvailable
	}
	return highWaterRatio, x.compactor != nil
}

func (x *ADKExecutor) newBudgetProvider(contextTokens int, sessionService *ADKSessionService) func(ctx context.Context, metrics contextLayerMetrics) string {
	if contextTokens <= 0 {
		return nil
	}
	highWaterRatio, compactAvailable := x.effectiveContextBudgetPolicy()
	return func(ctx context.Context, metrics contextLayerMetrics) string {
		usedTokens := estimateTokensCeil(metrics.totalBytes())
		effectiveWindow := contextTokens
		if sessionService != nil {
			if used, effective, ok := sessionService.lastBudgetStats(); ok {
				usedTokens = max(0, used)
				if effective > 0 {
					effectiveWindow = effective
				}
			}
		}
		var snap BudgetSnapshot
		if x.budgetReader != nil && ctx != nil {
			loaded, err := x.budgetReader.BudgetSnapshot(ctx)
			if err != nil {
				if x.logger != nil {
					x.logger.DebugContext(ctx, "runtime budget snapshot unavailable", "component", "turn", "error", err)
				}
			} else {
				snap = loaded
			}
		}
		return formatRuntimeBudgetLine(usedTokens, contextTokens, effectiveWindow, highWaterRatio, compactAvailable, snap)
	}
}

func estimateTokensCeil(totalBytes int) int {
	if totalBytes <= 0 {
		return 0
	}
	return (totalBytes + bytesPerEstimatedToken - 1) / bytesPerEstimatedToken
}

func formatRuntimeBudgetLine(usedTokens, windowTokens, effectiveWindow int, highWaterRatio float64, compactAvailable bool, snap BudgetSnapshot) string {
	if windowTokens <= 0 {
		return ""
	}
	if !(highWaterRatio > 0 && highWaterRatio < 1) {
		highWaterRatio = defaultContextHighWaterRatio
	}
	if effectiveWindow <= 0 {
		effectiveWindow = windowTokens
	}
	used := max(0, usedTokens)
	pct := min(100, (used*100)/windowTokens)
	threshPct := int(math.Round(highWaterRatio * 100))
	triggerTokens := int(float64(effectiveWindow) * highWaterRatio)
	headroom := max(0, triggerTokens-used)

	base := fmt.Sprintf(
		"[runtime_budget context_used=%d/%d (%d%%) compaction_threshold=%d%% headroom=%d compact_available=%t",
		used, windowTokens, pct, threshPct, headroom, compactAvailable,
	)

	var extras []string
	if snap.DailyCapMicros > 0 {
		rem := float64(max(int64(0), snap.DailyRemainingMicros)) / budgetMicrosPerDollar
		capDollars := float64(snap.DailyCapMicros) / budgetMicrosPerDollar
		extras = append(extras, fmt.Sprintf(" daily_remaining=$%.2f/$%.2f", rem, capDollars))
	}
	if snap.MonthlyCapMicros > 0 {
		rem := float64(max(int64(0), snap.MonthlyRemainingMicros)) / budgetMicrosPerDollar
		capDollars := float64(snap.MonthlyCapMicros) / budgetMicrosPerDollar
		extras = append(extras, fmt.Sprintf(" monthly_remaining=$%.2f/$%.2f", rem, capDollars))
	}
	if compactAvailable && pct >= max(threshPct-advisoryLeadPct, advisoryMinThresholdPct) {
		extras = append(extras, " advisory=approaching_threshold")
	}

	var b strings.Builder
	b.Grow(maxBudgetLineBytes)
	b.WriteString(base)
	for _, extra := range extras {
		if b.Len()+len(extra)+1 > maxBudgetLineBytes {
			break
		}
		b.WriteString(extra)
	}
	b.WriteByte(']')
	return b.String()
}
