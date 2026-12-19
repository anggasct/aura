package harness

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"sync"

	"github.com/anggasct/aura/internal/platform/llm"
)

const (
	loopKindRepeat               = "repeat"
	loopKindOscillation          = "oscillation"
	loopStageNudge               = "nudge"
	loopStageKill                = "kill"
	defaultLoopWindowSize        = 12
	defaultMaxRepeatedToolCalls  = 3
	defaultLoopOscillationCycles = 2
	defaultMaxLoopNudges         = 1
)

type pendingLoopCall struct {
	id       string
	toolName string
	callSig  string
}

type loopTraceEntry struct {
	callSig   string
	resultSig string
	toolName  string
}

type loopTrip struct {
	tripped     bool
	stage       string
	kind        string
	reason      string
	toolName    string
	occurrences int
}

type semanticLoopBreaker struct {
	mu                    sync.Mutex
	maxRepeatedToolCalls  int
	loopOscillationCycles int
	maxLoopNudges         int
	windowSize            int
	pendingByID           map[string]pendingLoopCall
	pendingOrder          []pendingLoopCall
	window                []loopTraceEntry
	nudgesIssued          int
	nudged                bool
	pendingNudge          string
	nudgedCallSigs        map[string]string
	lastLoopTool          string
}

func newSemanticLoopBreaker(cfg ToolBudget) *semanticLoopBreaker {
	windowSize := max(defaultLoopWindowSize, cfg.MaxRepeatedToolCalls, 3*cfg.LoopOscillationCycles)
	return &semanticLoopBreaker{
		maxRepeatedToolCalls:  cfg.MaxRepeatedToolCalls,
		loopOscillationCycles: cfg.LoopOscillationCycles,
		maxLoopNudges:         cfg.MaxLoopNudges,
		windowSize:            windowSize,
		pendingByID:           make(map[string]pendingLoopCall),
		nudgedCallSigs:        make(map[string]string),
	}
}

func isVolatileResultKey(key string) bool {
	switch key {
	case "duration_ms", "elapsed_ms", "timestamp", "request_id", "checked_at":
		return true
	default:
		return false
	}
}

func normalizeCanonicalMap(m map[string]any, stripVolatile bool) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		if stripVolatile && isVolatileResultKey(k) {
			continue
		}
		out[k] = normalizeCanonicalValue(v)
	}
	return out
}

func normalizeCanonicalValue(v any) any {
	switch val := v.(type) {
	case map[string]any:
		return normalizeCanonicalMap(val, false)
	case []any:
		out := make([]any, len(val))
		for i := range val {
			out[i] = normalizeCanonicalValue(val[i])
		}
		return out
	case json.RawMessage:
		var decoded any
		if err := json.Unmarshal(val, &decoded); err == nil {
			return normalizeCanonicalValue(decoded)
		}
		return string(val)
	default:
		return v
	}
}

func canonicalJSONBytes(v any) []byte {
	encoded, err := json.Marshal(v)
	if err != nil {
		return []byte(fmt.Sprint(v))
	}
	return encoded
}

func canonicalCallSignature(toolName string, args map[string]any) string {
	h := sha256.New()
	h.Write([]byte(toolName))
	h.Write([]byte{0})
	h.Write(canonicalJSONBytes(normalizeCanonicalMap(args, false)))
	return hex.EncodeToString(h.Sum(nil))
}

func canonicalResultFingerprint(resp map[string]any) string {
	h := sha256.New()
	h.Write(canonicalJSONBytes(normalizeCanonicalMap(resp, true)))
	return hex.EncodeToString(h.Sum(nil))
}

func formatLoopNudge(kind, toolName string, occurrences int) string {
	return "[runtime_loop_nudge kind=" + kind + " tool=" + toolName + " occurrences=" + strconv.Itoa(occurrences) + "] You repeated the same tool call pattern without new results. Do not repeat this call. Change your approach or arguments, inspect different information, or reply to the user now explaining what you found and what is blocked."
}

func loopKindForReason(reason string) string {
	if reason == budgetReasonLoopOscillation {
		return loopKindOscillation
	}
	return loopKindRepeat
}

func (b *semanticLoopBreaker) enabled() bool {
	return b != nil && (b.maxRepeatedToolCalls >= 2 || b.loopOscillationCycles >= 2)
}

func (b *semanticLoopBreaker) recordCalls(calls []*llm.FunctionCall) {
	if !b.enabled() || len(calls) == 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, call := range calls {
		if call == nil || isBudgetExempt(call.Name) {
			continue
		}
		entry := pendingLoopCall{
			id:       call.ID,
			toolName: call.Name,
			callSig:  canonicalCallSignature(call.Name, call.Args),
		}
		if call.ID != "" {
			b.pendingByID[call.ID] = entry
		} else {
			b.pendingOrder = append(b.pendingOrder, entry)
		}
	}
}

func (b *semanticLoopBreaker) resolvePendingCallLocked(resp *llm.FunctionResponse) pendingLoopCall {
	if resp.ID != "" {
		if entry, ok := b.pendingByID[resp.ID]; ok {
			delete(b.pendingByID, resp.ID)
			return entry
		}
	}
	for i, entry := range b.pendingOrder {
		if entry.toolName == resp.Name {
			b.pendingOrder = append(b.pendingOrder[:i], b.pendingOrder[i+1:]...)
			return entry
		}
	}
	if len(b.pendingOrder) > 0 {
		entry := b.pendingOrder[0]
		b.pendingOrder = b.pendingOrder[1:]
		return entry
	}
	return pendingLoopCall{
		id:       resp.ID,
		toolName: resp.Name,
		callSig:  canonicalCallSignature(resp.Name, nil),
	}
}

func (b *semanticLoopBreaker) recordResponse(resp *llm.FunctionResponse) loopTrip {
	if !b.enabled() || resp == nil || isBudgetExempt(resp.Name) {
		return loopTrip{}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	call := b.resolvePendingCallLocked(resp)
	toolName := call.toolName
	if toolName == "" {
		toolName = resp.Name
	}
	resultSig := canonicalResultFingerprint(resp.Response)
	b.window = append(b.window, loopTraceEntry{
		callSig:   call.callSig,
		resultSig: resultSig,
		toolName:  toolName,
	})
	if len(b.window) > b.windowSize {
		b.window = b.window[len(b.window)-b.windowSize:]
	}
	if b.pendingNudge != "" {
		return loopTrip{}
	}
	if count, hit := b.detectRepeatLocked(); hit {
		return b.tripLocked(loopKindRepeat, toolName, count, []string{call.callSig})
	}
	if sigs, hit := b.detectOscillationLocked(); hit {
		return b.tripLocked(loopKindOscillation, toolName, b.loopOscillationCycles, sigs)
	}
	return loopTrip{}
}

func (b *semanticLoopBreaker) detectRepeatLocked() (int, bool) {
	if b.maxRepeatedToolCalls < 2 || len(b.window) < b.maxRepeatedToolCalls {
		return 0, false
	}
	cur := b.window[len(b.window)-1]
	count := 0
	for i := len(b.window) - 1; i >= 0; i-- {
		entry := b.window[i]
		if entry.callSig != cur.callSig {
			continue
		}
		if entry.resultSig != cur.resultSig {
			break
		}
		count++
	}
	if count >= b.maxRepeatedToolCalls {
		return count, true
	}
	return 0, false
}

func (b *semanticLoopBreaker) detectOscillationLocked() ([]string, bool) {
	if b.loopOscillationCycles < 2 {
		return nil, false
	}
	for _, period := range []int{2, 3} {
		total := period * b.loopOscillationCycles
		if len(b.window) < total {
			continue
		}
		tail := b.window[len(b.window)-total:]
		distinct := make([]string, 0, period)
		seen := make(map[string]struct{}, period)
		for i := range period {
			sig := tail[i].callSig
			if _, ok := seen[sig]; !ok {
				seen[sig] = struct{}{}
				distinct = append(distinct, sig)
			}
		}
		if len(distinct) < 2 {
			continue
		}
		matched := true
		for i := period; i < total; i++ {
			if tail[i].callSig != tail[i%period].callSig || tail[i].resultSig != tail[i%period].resultSig {
				matched = false
				break
			}
		}
		if matched {
			return distinct, true
		}
	}
	return nil, false
}

func (b *semanticLoopBreaker) tripLocked(kind, toolName string, occurrences int, sigs []string) loopTrip {
	reason := budgetReasonLoopRepeat
	if kind == loopKindOscillation {
		reason = budgetReasonLoopOscillation
	}
	b.lastLoopTool = toolName
	if b.nudgesIssued < b.maxLoopNudges {
		b.nudgesIssued++
		b.nudged = true
		b.pendingNudge = formatLoopNudge(kind, toolName, occurrences)
		for _, sig := range sigs {
			b.nudgedCallSigs[sig] = reason
		}
		return loopTrip{
			tripped:     true,
			stage:       loopStageNudge,
			kind:        kind,
			reason:      reason,
			toolName:    toolName,
			occurrences: occurrences,
		}
	}
	return loopTrip{
		tripped:     true,
		stage:       loopStageKill,
		kind:        kind,
		reason:      reason,
		toolName:    toolName,
		occurrences: occurrences,
	}
}

func (b *semanticLoopBreaker) consumePendingNudge() (string, bool) {
	if b == nil {
		return "", false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pendingNudge == "" {
		return "", false
	}
	nudge := b.pendingNudge
	b.pendingNudge = ""
	return nudge, true
}

func (b *semanticLoopBreaker) isNudgedRepeatCall(toolName string, args map[string]any) (string, bool) {
	if !b.enabled() || isBudgetExempt(toolName) {
		return "", false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.nudged || len(b.nudgedCallSigs) == 0 || b.pendingNudge != "" {
		return "", false
	}
	sig := canonicalCallSignature(toolName, args)
	reason, ok := b.nudgedCallSigs[sig]
	return reason, ok
}

func (b *semanticLoopBreaker) Nudged() bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.nudged
}

func (b *semanticLoopBreaker) lastTool() string {
	if b == nil {
		return ""
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.lastLoopTool
}

func withLoopReflectionNudge(budget *turnToolBudget) BeforeModelCallback {
	return func(_ context.Context, _ *CallMeta, req *llm.LLMRequest) (resp *llm.LLMResponse, err error) {
		if budget == nil || req == nil {
			return resp, err
		}
		nudge, ok := budget.consumePendingNudge()
		if !ok {
			return resp, err
		}
		req.Contents = append(req.Contents, &llm.Content{
			Role:  llm.RoleUser,
			Parts: []*llm.Part{{Text: nudge}},
		})
		return resp, err
	}
}
