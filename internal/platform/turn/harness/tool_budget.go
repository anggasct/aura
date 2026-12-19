package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/anggasct/aura/internal/platform/llm"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	auramodel "github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/toolcall"
	auratools "github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

type ToolBudget struct {
	AnswerReserve            time.Duration
	MaxConsecutiveToolErrors int
	MaxToolErrorsPerTurn     int
	MaxTools                 int
	MaxRepeatedToolCalls     int
	LoopOscillationCycles    int
	MaxLoopNudges            int
}

func WithToolBudget(budget ToolBudget) ExecutorOption {
	return func(e *Executor) error {
		if budget.AnswerReserve < 0 {
			return invalidArgument("answer reserve must not be negative")
		}
		if budget.MaxConsecutiveToolErrors < 0 {
			return invalidArgument("max consecutive tool errors must not be negative")
		}
		if budget.MaxToolErrorsPerTurn < 0 {
			return invalidArgument("max tool errors per turn must not be negative")
		}
		if budget.MaxTools < 0 {
			return invalidArgument("max tools must not be negative")
		}
		if budget.MaxToolErrorsPerTurn > 0 && budget.MaxConsecutiveToolErrors > budget.MaxToolErrorsPerTurn {
			return invalidArgument("max tool errors per turn must be at least max consecutive tool errors")
		}
		if budget.MaxRepeatedToolCalls < 0 || budget.MaxRepeatedToolCalls == 1 {
			return invalidArgument("max repeated tool calls must be 0 or at least 2")
		}
		if budget.LoopOscillationCycles < 0 || budget.LoopOscillationCycles == 1 {
			return invalidArgument("loop oscillation cycles must be 0 or at least 2")
		}
		if budget.MaxLoopNudges < 0 || budget.MaxLoopNudges > 3 {
			return invalidArgument("max loop nudges must be between 0 and 3")
		}
		e.toolBudget = budget
		return nil
	}
}

func WithClock(clock func() time.Time) ExecutorOption {
	return func(e *Executor) error {
		if clock == nil {
			return invalidArgument("clock must not be nil")
		}
		e.clock = clock
		return nil
	}
}

const (
	budgetActionName            = "budget"
	budgetReasonTime            = "time"
	budgetReasonStreak          = "streak"
	budgetReasonTotal           = "total"
	budgetReasonMaxTools        = "max_tools"
	budgetReasonLoopRepeat      = "loop_repeat"
	budgetReasonLoopOscillation = "loop_oscillation"
	budgetErrorPrefix           = "tool_budget_exhausted: "
	budgetRefusalSuffix         = ". Do not call any more tools in this turn. Reply to the user now, in their language: what you tried, why it did not succeed, and what they can do next."
)

type budgetDecisionRecord struct {
	Allowed      bool       `json:"allowed"`
	SoftDeadline *time.Time `json:"soft_deadline,omitempty"`
	Reason       string     `json:"reason,omitempty"`
}

type budgetDecision struct {
	allowed      bool
	softDeadline time.Time
	refusal      map[string]any
}

type turnToolBudgetKey struct{}

func withTurnToolBudget(ctx context.Context, budget *turnToolBudget) context.Context {
	return context.WithValue(ctx, turnToolBudgetKey{}, budget)
}

func turnToolBudgetFromContext(ctx context.Context) *turnToolBudget {
	budget, _ := ctx.Value(turnToolBudgetKey{}).(*turnToolBudget)
	return budget
}

type turnToolBudget struct {
	cfg              ToolBudget
	turnID           string
	hasHardDeadline  bool
	hardDeadline     time.Time
	hasSoftDeadline  bool
	softDeadline     time.Time
	explicitCap      time.Time
	now              func() time.Time
	logger           *slog.Logger
	doomLoopObserver func(ctx context.Context, stage, kind string)
	loopBreaker      *semanticLoopBreaker
	effortSignals    *auramodel.EffortStepSignals

	mu              sync.Mutex
	streaks         map[string]int
	lastStreakTool  string
	totalErrors     int
	toolCalls       int
	exhausted       bool
	reason          string
	streakTool      string
	streakCount     int
	totalCount      int
	refusedCallIDs  map[string]bool
	sawRefusedBatch bool
	logOnce         sync.Once
}

func newTurnToolBudget(ctx context.Context, cfg ToolBudget, turnID string, now func() time.Time, logger *slog.Logger) *turnToolBudget {
	b := &turnToolBudget{
		cfg:            cfg,
		turnID:         turnID,
		now:            now,
		logger:         logger,
		loopBreaker:    newSemanticLoopBreaker(cfg),
		streaks:        map[string]int{},
		refusedCallIDs: map[string]bool{},
	}
	if ctrl := turn.DeadlineControllerFrom(ctx); ctrl != nil {
		b.hasHardDeadline = true
		b.hardDeadline = ctrl.CurrentHardDeadline()
		b.hasSoftDeadline = true
		b.softDeadline = ctrl.CurrentSoftDeadline()
		b.explicitCap = ctrl.ExplicitDeadline()
		ctrl.OnCredit(b.CreditWait)
		return b
	}
	if deadline, ok := ctx.Deadline(); ok {
		deadline = deadline.UTC()
		start, hasStart := turn.StartedAtFrom(ctx)
		if !hasStart {
			start = now().UTC()
		}
		b.hasHardDeadline = true
		b.hardDeadline = deadline
		b.hasSoftDeadline = true
		b.softDeadline = turn.ComputeSoftDeadline(start, deadline, cfg.AnswerReserve)
	}
	return b
}

func (b *turnToolBudget) CreditWait(delta time.Duration) {
	if b == nil || delta <= 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.hasHardDeadline {
		return
	}
	oldHard := b.hardDeadline
	newHard := oldHard.Add(delta)
	if !b.explicitCap.IsZero() && newHard.After(b.explicitCap) {
		newHard = b.explicitCap
	}
	shift := newHard.Sub(oldHard)
	if shift <= 0 {
		return
	}
	b.hardDeadline = newHard
	if b.hasSoftDeadline {
		b.softDeadline = b.softDeadline.Add(shift)
	}
}

func isBudgetExempt(toolName string) bool {
	return toolName == auratools.HandoffToolName
}

func (b *turnToolBudget) isRecordedRefusal(response *llm.FunctionResponse) bool {
	if response == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.exhausted {
		return false
	}
	if response.ID != "" {
		return b.refusedCallIDs[response.ID]
	}
	msg, ok := response.Response["error"].(string)
	return ok && msg == b.refusalMessageLocked()
}

func decodeBudgetDecision(raw []byte) (budgetDecisionRecord, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var record budgetDecisionRecord
	if err := decoder.Decode(&record); err != nil {
		return budgetDecisionRecord{}, false
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return budgetDecisionRecord{}, false
	}
	if record.Allowed {
		if record.Reason != "" {
			return budgetDecisionRecord{}, false
		}
		return record, true
	}
	if record.SoftDeadline != nil {
		return budgetDecisionRecord{}, false
	}
	switch record.Reason {
	case budgetReasonTime, budgetReasonStreak, budgetReasonTotal, budgetReasonMaxTools, budgetReasonLoopRepeat, budgetReasonLoopOscillation:
		return record, true
	default:
		return budgetDecisionRecord{}, false
	}
}

func (b *turnToolBudget) recordAllowedCall() {
	b.mu.Lock()
	b.toolCalls++
	b.mu.Unlock()
}

func (b *turnToolBudget) consumePendingNudge() (string, bool) {
	if b == nil || b.loopBreaker == nil {
		return "", false
	}
	return b.loopBreaker.consumePendingNudge()
}

func (b *turnToolBudget) Nudged() bool {
	if b == nil || b.loopBreaker == nil {
		return false
	}
	return b.loopBreaker.Nudged()
}

func (b *turnToolBudget) emitDoomLoop(ctx context.Context, stage, kind string) {
	if b != nil && b.doomLoopObserver != nil {
		b.doomLoopObserver(ctx, stage, kind)
	}
}

func (b *turnToolBudget) check(ctx context.Context, slot *toolcall.Slot, toolName, callID string, args map[string]any) (budgetDecision, error) {
	scope, scoped := durable.TurnScopeFrom(ctx)
	if scoped && slot == nil {
		return budgetDecision{}, invalidArgument(fmt.Sprintf("tool %q has no call key", toolName))
	}
	var record budgetDecisionRecord
	if scoped {
		evaluated := false
		raw, err := scope.Invocation().RunAction(ctx, slot.Action(budgetActionName), func(actionCtx context.Context) ([]byte, error) {
			evaluated = true
			return json.Marshal(b.evaluate(actionCtx, toolName, args))
		})
		if err != nil {
			return budgetDecision{}, err
		}
		decoded, ok := decodeBudgetDecision(raw)
		if !ok {
			return budgetDecision{}, codedError(turn.ErrorCodeRuntimeInternal, "recorded tool budget decision is invalid", nil)
		}
		record = decoded
		if !evaluated && record.Allowed && !isBudgetExempt(toolName) {
			b.recordAllowedCall()
		}
	} else {
		record = b.evaluate(ctx, toolName, args)
	}
	if record.Allowed {
		var sd time.Time
		if record.SoftDeadline != nil {
			sd = record.SoftDeadline.UTC()
		}
		return budgetDecision{allowed: true, softDeadline: sd}, nil
	}
	msg := b.applyRefusal(ctx, record.Reason, toolName, callID)
	return budgetDecision{
		allowed: false,
		refusal: map[string]any{"error": msg},
	}, nil
}

func (b *turnToolBudget) evaluate(ctx context.Context, toolName string, args map[string]any) budgetDecisionRecord {
	var emitKillKind string
	record := b.evaluateLocked(toolName, args, &emitKillKind)
	if emitKillKind != "" {
		b.emitDoomLoop(ctx, loopStageKill, emitKillKind)
	}
	return record
}

func (b *turnToolBudget) evaluateLocked(toolName string, args map[string]any, emitKillKind *string) budgetDecisionRecord {
	b.mu.Lock()
	defer b.mu.Unlock()
	if isBudgetExempt(toolName) {
		record := budgetDecisionRecord{Allowed: true}
		if b.hasHardDeadline {
			hd := b.hardDeadline.UTC()
			record.SoftDeadline = &hd
		}
		return record
	}
	if b.exhausted {
		return budgetDecisionRecord{Allowed: false, Reason: b.reason}
	}
	if b.hasSoftDeadline && b.cfg.AnswerReserve > 0 {
		now := b.now().UTC()
		if !now.Before(b.softDeadline) {
			b.latchLocked(budgetReasonTime, "", 0, 0)
			return budgetDecisionRecord{Allowed: false, Reason: budgetReasonTime}
		}
	}
	if b.cfg.MaxConsecutiveToolErrors > 0 {
		if name, count, hit := b.streakHitLocked(); hit {
			b.latchLocked(budgetReasonStreak, name, count, 0)
			return budgetDecisionRecord{Allowed: false, Reason: budgetReasonStreak}
		}
	}
	if b.cfg.MaxToolErrorsPerTurn > 0 && b.totalErrors >= b.cfg.MaxToolErrorsPerTurn {
		b.latchLocked(budgetReasonTotal, "", 0, b.totalErrors)
		return budgetDecisionRecord{Allowed: false, Reason: budgetReasonTotal}
	}
	if b.cfg.MaxTools > 0 && b.toolCalls >= b.cfg.MaxTools {
		b.latchLocked(budgetReasonMaxTools, "", 0, b.toolCalls)
		return budgetDecisionRecord{Allowed: false, Reason: budgetReasonMaxTools}
	}
	if reason, blocked := b.loopBreaker.isNudgedRepeatCall(toolName, args); blocked {
		loopTool := ""
		if reason == budgetReasonLoopRepeat {
			loopTool = toolName
		}
		b.latchLocked(reason, loopTool, 0, 0)
		*emitKillKind = loopKindForReason(reason)
		return budgetDecisionRecord{Allowed: false, Reason: reason}
	}
	b.toolCalls++
	record := budgetDecisionRecord{Allowed: true}
	if b.hasSoftDeadline {
		sd := b.softDeadline.UTC()
		record.SoftDeadline = &sd
	}
	return record
}

func (b *turnToolBudget) streakHitLocked() (toolName string, count int, hit bool) {
	if b.lastStreakTool != "" {
		if count := b.streaks[b.lastStreakTool]; count >= b.cfg.MaxConsecutiveToolErrors {
			return b.lastStreakTool, count, true
		}
	}
	names := slices.Sorted(maps.Keys(b.streaks))
	for _, name := range names {
		if count := b.streaks[name]; count >= b.cfg.MaxConsecutiveToolErrors {
			return name, count, true
		}
	}
	return "", 0, false
}

func (b *turnToolBudget) latchLocked(reason, streakTool string, streakCount, totalCount int) {
	if b.exhausted {
		return
	}
	b.exhausted = true
	b.reason = reason
	b.streakTool = streakTool
	b.streakCount = streakCount
	b.totalCount = totalCount
}

func (b *turnToolBudget) applyRefusal(ctx context.Context, reason, fallbackTool, callID string) string {
	b.mu.Lock()
	if !b.exhausted {
		switch reason {
		case budgetReasonStreak:
			name, count, ok := b.streakHitLocked()
			if !ok {
				name = fallbackTool
				count = max(b.cfg.MaxConsecutiveToolErrors, 1)
			}
			b.latchLocked(budgetReasonStreak, name, count, 0)
		case budgetReasonTotal:
			count := b.totalErrors
			if count == 0 {
				count = max(b.cfg.MaxToolErrorsPerTurn, 1)
			}
			b.latchLocked(budgetReasonTotal, "", 0, count)
		case budgetReasonMaxTools:
			count := b.toolCalls
			if count == 0 {
				count = max(b.cfg.MaxTools, 1)
			}
			b.latchLocked(budgetReasonMaxTools, "", 0, count)
		case budgetReasonLoopRepeat:
			name := ""
			if b.loopBreaker != nil {
				name = b.loopBreaker.lastTool()
			}
			if name == "" {
				name = fallbackTool
			}
			b.latchLocked(budgetReasonLoopRepeat, name, 0, 0)
		case budgetReasonLoopOscillation:
			b.latchLocked(budgetReasonLoopOscillation, "", 0, 0)
		default:
			b.latchLocked(budgetReasonTime, "", 0, 0)
		}
	}
	if callID != "" {
		b.refusedCallIDs[callID] = true
	}
	loggedReason := b.reason
	msg := b.refusalMessageLocked()
	b.mu.Unlock()
	b.logOnce.Do(func() {
		if b.logger != nil {
			b.logger.InfoContext(ctx, "tool budget exhausted", "component", "turn", "turn_id", b.turnID, "reason", loggedReason)
		}
	})
	return msg
}

func (b *turnToolBudget) reasonTextLocked() string {
	switch b.reason {
	case budgetReasonStreak:
		return "the tool " + b.streakTool + " did not succeed " + strconv.Itoa(b.streakCount) + " times in a row"
	case budgetReasonTotal:
		return strconv.Itoa(b.totalCount) + " tool calls did not succeed in this turn"
	case budgetReasonMaxTools:
		return strconv.Itoa(b.totalCount) + " tool calls were already used in this turn"
	case budgetReasonLoopRepeat:
		return "the tool " + b.streakTool + " repeated the same call without new results"
	case budgetReasonLoopOscillation:
		return "tool calls repeated the same oscillation cycle without new results"
	default:
		return "time for this turn is almost up"
	}
}

func (b *turnToolBudget) refusalMessageLocked() string {
	return budgetErrorPrefix + b.reasonTextLocked() + budgetRefusalSuffix
}

func (b *turnToolBudget) exhaustedDetail() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.reasonTextLocked()
}

func (b *turnToolBudget) recordToolResponse(toolName string, isErr bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !isErr {
		b.streaks[toolName] = 0
		if b.lastStreakTool == toolName {
			b.lastStreakTool = ""
		}
		return
	}
	b.totalErrors++
	b.streaks[toolName]++
	if b.cfg.MaxConsecutiveToolErrors > 0 && b.streaks[toolName] >= b.cfg.MaxConsecutiveToolErrors && b.lastStreakTool == "" {
		b.lastStreakTool = toolName
	}
}

func (b *turnToolBudget) hardLimitReachedLocked() bool {
	if b.exhausted {
		return true
	}
	if b.cfg.MaxConsecutiveToolErrors > 0 {
		if _, _, hit := b.streakHitLocked(); hit {
			return true
		}
	}
	if b.cfg.MaxToolErrorsPerTurn > 0 && b.totalErrors >= b.cfg.MaxToolErrorsPerTurn {
		return true
	}
	if b.cfg.MaxTools > 0 && b.toolCalls >= b.cfg.MaxTools {
		return true
	}
	return false
}

func (b *turnToolBudget) hardLimitReached() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.hardLimitReachedLocked()
}

func (b *turnToolBudget) observeEvent(ctx context.Context, ev *llm.Event, origin turn.Origin) error {
	if ev == nil || ev.Partial || ev.Content == nil {
		return nil
	}
	hasNonExemptCall := false
	refusedInEvent := false
	var calls []*llm.FunctionCall
	for _, part := range ev.Content.Parts {
		if part == nil {
			continue
		}
		if part.FunctionCall != nil {
			calls = append(calls, part.FunctionCall)
			if !isBudgetExempt(part.FunctionCall.Name) {
				hasNonExemptCall = true
			}
		}
		if part.FunctionResponse != nil {
			if b.isRecordedRefusal(part.FunctionResponse) {
				refusedInEvent = true
				continue
			}
			b.recordToolResponse(part.FunctionResponse.Name, turn.IsToolError(part.FunctionResponse.Response))
			if b.hardLimitReached() {
				continue
			}
			trip := b.loopBreaker.recordResponse(part.FunctionResponse)
			if trip.tripped {
				b.handleLoopTrip(ctx, &trip)
			}
		}
	}
	if len(calls) > 0 {
		b.loopBreaker.recordCalls(calls)
	}
	if hasNonExemptCall {
		b.mu.Lock()
		refused := b.sawRefusedBatch
		b.mu.Unlock()
		if refused {
			return codedError(turn.ErrorCodeToolBudgetExhausted, b.exhaustedDetail(), nil)
		}
	}
	if refusedInEvent {
		b.mu.Lock()
		b.sawRefusedBatch = true
		b.mu.Unlock()
		if origin == turn.OriginWorkflow {
			return codedError(turn.ErrorCodeToolBudgetExhausted, b.exhaustedDetail(), nil)
		}
	}
	return nil
}

func (b *turnToolBudget) handleLoopTrip(ctx context.Context, trip *loopTrip) {
	if trip == nil || !trip.tripped {
		return
	}
	switch trip.stage {
	case loopStageNudge:
		if b.logger != nil {
			b.logger.InfoContext(ctx, "semantic doom loop nudge injected",
				"component", "turn",
				"turn_id", b.turnID,
				"kind", trip.kind,
				"tool", trip.toolName,
				"occurrences", trip.occurrences,
			)
		}
		b.emitDoomLoop(ctx, loopStageNudge, trip.kind)
		if b.effortSignals != nil {
			b.effortSignals.RecordLoopNudge()
		}
	case loopStageKill:
		b.mu.Lock()
		wasExhausted := b.exhausted
		loopTool := ""
		if trip.reason == budgetReasonLoopRepeat {
			loopTool = trip.toolName
		}
		b.latchLocked(trip.reason, loopTool, 0, 0)
		b.mu.Unlock()
		if !wasExhausted {
			b.emitDoomLoop(ctx, loopStageKill, trip.kind)
		}
	}
}
