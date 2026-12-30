package harness

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"iter"
	"slices"
	"strconv"
	"strings"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/llm"
	auramodel "github.com/anggasct/aura/internal/platform/model"
	auratools "github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/usage"
)

const (
	maxConsecutiveThoughtOnlyTurns = 10
	maxSteerRoundsPerTurn          = 16
	thoughtOnlyContinuationPrompt  = "Continue processing previous requests."
)

type BeforeModelCallback func(ctx context.Context, meta *CallMeta, req *llm.LLMRequest) (*llm.LLMResponse, error)

type BeforeToolCallback func(ctx context.Context, meta *CallMeta, t Tool, args map[string]any) (map[string]any, error)

type AfterToolCallback func(ctx context.Context, meta *CallMeta, t Tool, args map[string]any, out map[string]any) (map[string]any, error)

type StopVerifierOutcome struct {
	Matched  bool
	Block    bool
	Feedback string
}

type StopVerifierFunc func(ctx context.Context, meta *CallMeta, step, attempt, maxRetries int, finalText string) (StopVerifierOutcome, error)

type turnLoop struct {
	agentName               string
	description             string
	instruction             string
	suppressDefaultIdentity bool
	model                   llm.LLM
	tools                   []Tool
	toolsets                []Toolset
	beforeModel             []BeforeModelCallback
	beforeTool              BeforeToolCallback
	afterTool               AfterToolCallback
	stopVerifier            StopVerifierFunc
	maxStopRetries          int
	isAuthorizedDeferred    func(name string) bool
	searchToolName          string
	sessions                *SessionService
	callRunner              *toolCallRunner
	stream                  bool
	steerSource             turn.SteerSource
	steerLimit              int
	buildSteerContent       func(*turn.SteerInput) (*llm.Content, error)
	onSteer                 func(*turn.SteerInput)
	effortState             *directEffortState
	wakeup                  *turn.WakeupMeta
}

func resolveLoopInvocationID(ctx context.Context) string {
	turnID := turnIDFromContext(ctx)
	if scope, ok := durable.TurnScopeFrom(ctx); ok && scope.Invocation() != nil {
		runKey := scope.Invocation().Run().Key
		prefix := scope.Prefix()
		if runKey != "" || prefix != "" || turnID != "" {
			return "inv_" + runKey + "_" + prefix + turnID
		}
	}
	if turnID != "" {
		return "inv_" + turnID
	}
	return "inv_" + strings.ToLower(rand.Text())
}

func (l *turnLoop) run(ctx context.Context, userID, sessionID string, userMsg *llm.Content) iter.Seq2[*llm.Event, error] {
	return func(yield func(*llm.Event, error) bool) {
		if l == nil || l.model == nil || l.sessions == nil {
			yield(nil, invalidArgument("turn loop requires model and session service"))
			return
		}
		if ctx.Err() != nil {
			yield(nil, ctx.Err())
			return
		}
		sess, err := l.sessions.open(ctx, sessionID)
		if err != nil {
			yield(nil, err)
			return
		}
		invocationID := resolveLoopInvocationID(ctx)

		if userMsg != nil {
			userEv := llm.NewEvent(invocationID)
			userEv.Author = userAuthor
			userEv.Content = userMsg
			if l.wakeup != nil {
				if userEv.CustomMetadata == nil {
					userEv.CustomMetadata = map[string]any{}
				}
				userEv.CustomMetadata["wakeup"] = l.wakeup.Clone()
			}
			if err := l.sessions.AppendEvent(ctx, sess, userEv); err != nil {
				yield(nil, err)
				return
			}
			if !yield(userEv, nil) {
				return
			}
		}

		thoughtOnlyCount := 0
		continueThoughtOnly := false
		modelStep := 0
		steerCheckStep := 0
		steerRounds := 0
		stopCheckStep := 0
		stopRetries := 0
		for {
			if ctx.Err() != nil {
				yield(nil, ctx.Err())
				return
			}
			meta := &CallMeta{
				SessionID:    sessionID,
				UserID:       userID,
				InvocationID: invocationID,
				AgentName:    l.agentName,
			}

			events, eventsErr := sess.merged()
			if eventsErr != nil {
				l.sessions.recordEventsError(eventsErr)
			}

			activeTools, toolMap, toolsErr := l.collectTools(ctx, sessionID)
			if toolsErr != nil {
				yield(nil, toolsErr)
				return
			}

			req := l.buildRequest(sessionID, events, activeTools, toolMap)

			var shortResp *llm.LLMResponse
			for _, cb := range l.beforeModel {
				if cb == nil {
					continue
				}
				r, cbErr := cb(ctx, meta, req)
				if cbErr != nil {
					yield(nil, cbErr)
					return
				}
				if r != nil {
					shortResp = r
					break
				}
			}
			if eventsErr != nil {
				yield(nil, eventsErr)
				return
			}
			if continueThoughtOnly {
				req.Contents = append(req.Contents, llm.NewContentFromText(thoughtOnlyContinuationPrompt, llm.RoleUser))
				continueThoughtOnly = false
			}

			var lastModelEv *llm.Event
			sawPartial := false
			if shortResp != nil {
				ev := llm.NewEvent(invocationID)
				ev.Author = l.agentName
				ev.LLMResponse = *shortResp
				if ev.Partial {
					sawPartial = true
				} else {
					if appErr := l.sessions.AppendEvent(ctx, sess, ev); appErr != nil {
						yield(nil, appErr)
						return
					}
					lastModelEv = ev
				}
				if !yield(ev, nil) {
					return
				}
			} else {
				modelStep++
				modelCtx := usage.WithInvocation(ctx, invocationID, modelStep)
				var stepEffort auramodel.EffortDecision
				var hasStepEffort bool
				if l.effortState != nil {
					stepEffort, hasStepEffort = l.effortState.current()
					if hasStepEffort {
						modelCtx = auramodel.WithEffortDecision(modelCtx, stepEffort)
					}
				}
				for resp, genErr := range l.model.GenerateContent(modelCtx, req, l.stream) {
					if genErr != nil {
						var errEv *llm.Event
						if resp != nil {
							if hasStepEffort && !resp.Partial {
								resp = auramodel.StampEffortResponse(resp, stepEffort)
							}
							errEv = llm.NewEvent(invocationID)
							errEv.Author = l.agentName
							errEv.LLMResponse = *resp
						}
						yield(errEv, genErr)
						return
					}
					if resp == nil {
						continue
					}
					if hasStepEffort && !resp.Partial {
						resp = auramodel.StampEffortResponse(resp, stepEffort)
					}
					ev := llm.NewEvent(invocationID)
					ev.Author = l.agentName
					ev.LLMResponse = *resp
					if ev.Partial {
						sawPartial = true
					} else {
						if appErr := l.sessions.AppendEvent(ctx, sess, ev); appErr != nil {
							yield(nil, appErr)
							return
						}
						lastModelEv = ev
					}
					if !yield(ev, nil) {
						return
					}
				}
			}

			if lastModelEv == nil {
				if sawPartial {
					yield(nil, codedError(turn.ErrorCodeRuntimeInternal, "model stream ended after partial chunks without a final response", nil))
				}
				return
			}
			calls := lastModelEv.FunctionCalls()
			if len(calls) == 0 {
				if isThoughtOnlyContent(lastModelEv.Content) {
					thoughtOnlyCount++
					if thoughtOnlyCount < maxConsecutiveThoughtOnlyTurns {
						continueThoughtOnly = true
						continue
					}
				}
				if l.steerSource != nil && steerRounds < maxSteerRoundsPerTurn {
					steerCheckStep++
					drained, stopped, drainErr := l.drainSteers(ctx, sess, sessionID, invocationID, steerCheckStep, yield)
					if drainErr != nil {
						yield(nil, drainErr)
						return
					}
					if stopped {
						return
					}
					if drained > 0 {
						steerRounds++
						thoughtOnlyCount = 0
						continue
					}
				}
				if l.stopVerifier != nil {
					stopCheckStep++
					outcome, stopErr := l.stopVerifier(ctx, meta, stopCheckStep, stopRetries+1, l.maxStopRetries, extractTextContent(lastModelEv.Content))
					if stopErr != nil {
						yield(nil, stopErr)
						return
					}
					if outcome.Matched && outcome.Block {
						stopRetries++
						if stopRetries <= l.maxStopRetries {
							ev := llm.NewEvent(invocationID)
							ev.ID = fmt.Sprintf("%s%d", turn.StopFeedbackEventPrefix, stopCheckStep)
							ev.Author = userAuthor
							ev.Content = llm.NewContentFromText(outcome.Feedback, llm.RoleUser)
							if appErr := l.sessions.AppendEvent(ctx, sess, ev); appErr != nil {
								yield(nil, appErr)
								return
							}
							if !yield(ev, nil) {
								return
							}
							thoughtOnlyCount = 0
							continue
						}
					}
				}
				return
			}
			thoughtOnlyCount = 0

			respEv := l.executeToolCalls(ctx, userID, sessionID, invocationID, extractTextContent(lastModelEv.Content), calls, toolMap)
			if signals := auramodel.AdaptiveHintsFromContext(ctx).StepSignals; signals != nil {
				recordToolRoundSignals(signals, respEv)
			}
			if err := l.sessions.AppendEvent(ctx, sess, respEv); err != nil {
				yield(nil, err)
				return
			}
			if !yield(respEv, nil) {
				return
			}
			if l.steerSource != nil && steerRounds < maxSteerRoundsPerTurn {
				steerCheckStep++
				drained, stopped, drainErr := l.drainSteers(ctx, sess, sessionID, invocationID, steerCheckStep, yield)
				if drainErr != nil {
					yield(nil, drainErr)
					return
				}
				if stopped {
					return
				}
				if drained > 0 {
					steerRounds++
				}
			}
		}
	}
}

func (l *turnLoop) consumeSteers(ctx context.Context, sessionID string, step int) ([]turn.SteerInput, error) {
	if l.steerSource == nil {
		return nil, nil
	}
	turnID := turnIDFromContext(ctx)
	if turnID == "" {
		return nil, nil
	}
	limit := l.steerLimit
	if limit <= 0 {
		limit = turn.DefaultMaxPendingSteers
	}
	if scope, ok := durable.TurnScopeFrom(ctx); ok && scope.Invocation() != nil {
		key := scope.Prefix() + "steer-check-" + strconv.Itoa(step)
		raw, err := scope.Invocation().RunAction(ctx, key, func(actionCtx context.Context) ([]byte, error) {
			steers, cErr := l.steerSource.ConsumePending(actionCtx, sessionID, turnID, step, limit)
			if cErr != nil {
				return nil, cErr
			}
			return json.Marshal(steers)
		})
		if err != nil {
			return nil, err
		}
		var steers []turn.SteerInput
		if len(raw) > 0 && string(raw) != "null" {
			if err := json.Unmarshal(raw, &steers); err != nil {
				return nil, fmt.Errorf("decode journaled steer batch: %w", err)
			}
		}
		return steers, nil
	}
	return l.steerSource.ConsumePending(ctx, sessionID, turnID, step, limit)
}

func (l *turnLoop) drainSteers(ctx context.Context, sess *turnSession, sessionID, invocationID string, step int, yield func(*llm.Event, error) bool) (drained int, stopped bool, err error) {
	steers, err := l.consumeSteers(ctx, sessionID, step)
	if err != nil || len(steers) == 0 {
		return 0, false, err
	}
	for i := range steers {
		steer := &steers[i]
		if l.buildSteerContent == nil {
			continue
		}
		content, cErr := l.buildSteerContent(steer)
		if cErr != nil {
			return drained, false, cErr
		}
		if l.onSteer != nil {
			l.onSteer(steer)
		}
		ev := llm.NewEvent(invocationID)
		ev.ID = "steer:" + steer.SteerID
		ev.Author = userAuthor
		ev.Content = content
		if appErr := l.sessions.AppendEvent(ctx, sess, ev); appErr != nil {
			return drained, false, appErr
		}
		drained++
		if !yield(ev, nil) {
			return drained, true, nil
		}
	}
	return drained, false, nil
}

func (l *turnLoop) collectTools(ctx context.Context, sessionID string) ([]Tool, map[string]Tool, error) {
	active := slices.Clone(l.tools)
	for _, ts := range l.toolsets {
		if ts == nil {
			continue
		}
		extra, err := ts.Tools(ctx, sessionID)
		if err != nil {
			return nil, nil, err
		}
		active = append(active, extra...)
	}
	byName := make(map[string]Tool, len(active))
	deduped := make([]Tool, 0, len(active))
	for _, t := range active {
		if t == nil {
			continue
		}
		name := t.Name()
		if _, exists := byName[name]; exists {
			continue
		}
		byName[name] = t
		deduped = append(deduped, t)
	}
	return deduped, byName, nil
}

func buildPromptCacheKey(sessionID, agentName string) string {
	if sessionID == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(sessionID + "\x00" + agentName))
	return "aura-v1-" + hex.EncodeToString(sum[:])[:32]
}

func (l *turnLoop) buildRequest(sessionID string, events []*llm.Event, activeTools []Tool, toolMap map[string]Tool) *llm.LLMRequest {
	sysText := l.instruction
	var identity string
	if !l.suppressDefaultIdentity {
		identity = fmt.Sprintf("You are an agent. Your internal name is %q.", l.agentName)
	}
	if l.description != "" {
		desc := fmt.Sprintf("The description about you is %q.", l.description)
		if identity != "" {
			identity += " " + desc
		} else {
			identity = desc
		}
	}
	if identity != "" {
		if sysText != "" {
			sysText += "\n\n" + identity
		} else {
			sysText = identity
		}
	}

	cfg := &llm.GenerateContentConfig{
		SystemInstruction: llm.NewContentFromText(sysText, llm.RoleUser),
		PromptCacheKey:    buildPromptCacheKey(sessionID, l.agentName),
	}

	coreSet := make(map[string]bool, len(l.tools))
	for _, t := range l.tools {
		if t != nil {
			coreSet[t.Name()] = true
		}
	}

	var decls []*llm.FunctionDeclaration
	toolsAny := make(map[string]any, len(toolMap))
	for _, t := range activeTools {
		toolsAny[t.Name()] = t
		if provider, ok := t.(declarationProvider); ok {
			if decl := provider.Declaration(); decl != nil {
				copied := *decl
				copied.Core = coreSet[t.Name()]
				decls = append(decls, &copied)
			}
		}
	}
	if len(decls) > 0 {
		cfg.Tools = []*llm.Tool{{FunctionDeclarations: decls}}
	}

	return &llm.LLMRequest{
		Contents: eventsToContents(events),
		Config:   cfg,
		Tools:    toolsAny,
	}
}

func (l *turnLoop) executeToolCalls(
	ctx context.Context,
	userID, sessionID, invocationID, preCallText string,
	calls []*llm.FunctionCall,
	toolMap map[string]Tool,
) *llm.Event {
	results := make([]*llm.FunctionResponse, len(calls))
	tasks := make([]func(context.Context), len(calls))
	for i, fc := range calls {
		idx := i
		call := fc
		tasks[idx] = func(taskCtx context.Context) {
			meta := &CallMeta{
				SessionID:      sessionID,
				UserID:         userID,
				InvocationID:   invocationID,
				AgentName:      l.agentName,
				FunctionCallID: call.ID,
				PreCallText:    preCallText,
			}
			t, found := toolMap[call.Name]
			if !found {
				msg := fmt.Sprintf("tool %q not found", call.Name)
				if l.isAuthorizedDeferred != nil && l.isAuthorizedDeferred(call.Name) {
					if l.searchToolName == auratools.OperationSearchToolName {
						msg = fmt.Sprintf("tool_not_hydrated: call %s with hydrate=[%q] to load %s", auratools.OperationSearchToolName, call.Name, call.Name)
					} else {
						msg = fmt.Sprintf("tool_not_hydrated: call %s to load %s", auratools.ToolSearchToolName, call.Name)
					}
				}
				results[idx] = &llm.FunctionResponse{
					ID:       call.ID,
					Name:     call.Name,
					Response: map[string]any{"error": msg},
				}
				return
			}
			var (
				out map[string]any
				err error
			)
			if l.beforeTool != nil {
				out, err = l.beforeTool(taskCtx, meta, t, call.Args)
			} else if rt, ok := t.(RunnableTool); ok {
				out, err = rt.Run(taskCtx, meta, call.Args)
			}
			if err != nil {
				results[idx] = &llm.FunctionResponse{
					ID:       call.ID,
					Name:     call.Name,
					Response: map[string]any{"error": err.Error()},
				}
				return
			}
			if out == nil {
				out = map[string]any{}
			}
			if l.afterTool != nil {
				if _, blocked := out["blocked_by_hook"]; !blocked {
					updated, afterErr := l.afterTool(taskCtx, meta, t, call.Args, out)
					if afterErr != nil {
						results[idx] = &llm.FunctionResponse{
							ID:       call.ID,
							Name:     call.Name,
							Response: map[string]any{"error": afterErr.Error()},
						}
						return
					}
					if updated != nil {
						out = updated
					}
				}
			}
			results[idx] = &llm.FunctionResponse{
				ID:       call.ID,
				Name:     call.Name,
				Response: out,
			}
		}
	}

	runner := l.callRunner
	if runner == nil {
		runner = newToolCallRunner()
	}
	runner.run(ctx, tasks)

	parts := make([]*llm.Part, len(results))
	for i, fr := range results {
		parts[i] = &llm.Part{FunctionResponse: fr}
	}
	respEv := llm.NewEvent(invocationID)
	respEv.Author = l.agentName
	respEv.Content = &llm.Content{
		Role:  llm.RoleUser,
		Parts: parts,
	}
	return respEv
}

type sanitizedEvent struct {
	role          string
	parts         []*llm.Part
	longRunningID map[string]struct{}
}

func toolCallMatchKey(id, name string) string {
	if id != "" {
		return "id:" + id
	}
	return "name:" + name
}

func isNonZeroPart(p *llm.Part) bool {
	if p == nil {
		return false
	}
	return p.Text != "" ||
		p.Thought ||
		len(p.ThoughtSignature) > 0 ||
		p.FunctionCall != nil ||
		p.FunctionResponse != nil ||
		p.InlineData != nil ||
		p.FileData != nil ||
		len(p.PartMetadata) > 0
}

func hasFunctionResponsePart(parts []*llm.Part) bool {
	for _, p := range parts {
		if p != nil && p.FunctionResponse != nil {
			return true
		}
	}
	return false
}

func eventsToContents(events []*llm.Event) []*llm.Content {
	cleaned := make([]sanitizedEvent, 0, len(events))
	for _, ev := range events {
		if ev == nil || ev.Partial || ev.Content == nil || len(ev.Content.Parts) == 0 {
			continue
		}
		parts := make([]*llm.Part, 0, len(ev.Content.Parts))
		for _, p := range ev.Content.Parts {
			if isNonZeroPart(p) {
				parts = append(parts, p)
			}
		}
		if len(parts) == 0 {
			continue
		}
		role := ev.Content.Role
		if role == "" {
			if ev.Author == userAuthor || hasFunctionResponsePart(parts) {
				role = llm.RoleUser
			} else {
				role = llm.RoleModel
			}
		}
		var lr map[string]struct{}
		if len(ev.LongRunningToolIDs) > 0 {
			lr = make(map[string]struct{}, len(ev.LongRunningToolIDs))
			for _, id := range ev.LongRunningToolIDs {
				if id != "" {
					lr[id] = struct{}{}
				}
			}
		}
		cleaned = append(cleaned, sanitizedEvent{
			role:          role,
			parts:         parts,
			longRunningID: lr,
		})
	}

	callSeenIdx := make(map[string][]int)
	for i := range cleaned {
		for _, p := range cleaned[i].parts {
			if p.FunctionCall != nil {
				key := toolCallMatchKey(p.FunctionCall.ID, p.FunctionCall.Name)
				callSeenIdx[key] = append(callSeenIdx[key], i)
			}
		}
	}

	callAnswered := make(map[string]map[int]bool)
	respMatched := make(map[int]map[int]bool)
	respRelocated := make(map[int]map[int]bool)
	respForCallEvent := make(map[int][]*llm.Part)
	for i := range cleaned {
		for pi, p := range cleaned[i].parts {
			if p.FunctionResponse == nil {
				continue
			}
			key := toolCallMatchKey(p.FunctionResponse.ID, p.FunctionResponse.Name)
			candidates := callSeenIdx[key]
			matchedCallIdx := -1
			for _, cidx := range candidates {
				if cidx >= i {
					break
				}
				if !callAnswered[key][cidx] {
					matchedCallIdx = cidx
					break
				}
			}
			if matchedCallIdx < 0 {
				continue
			}
			if callAnswered[key] == nil {
				callAnswered[key] = make(map[int]bool)
			}
			callAnswered[key][matchedCallIdx] = true
			if respMatched[i] == nil {
				respMatched[i] = make(map[int]bool)
			}
			respMatched[i][pi] = true
			if i != matchedCallIdx+1 {
				if respRelocated[i] == nil {
					respRelocated[i] = make(map[int]bool)
				}
				respRelocated[i][pi] = true
				respForCallEvent[matchedCallIdx] = append(respForCallEvent[matchedCallIdx], p)
			}
		}
	}

	contents := make([]*llm.Content, 0, len(cleaned))
	for i := range cleaned {
		ev := cleaned[i]
		kept := make([]*llm.Part, 0, len(ev.parts))
		hadCalls := false
		keptCalls := 0
		hasVisibleNonThought := false
		for pi, p := range ev.parts {
			switch {
			case p.FunctionCall != nil:
				hadCalls = true
				key := toolCallMatchKey(p.FunctionCall.ID, p.FunctionCall.Name)
				_, isLongRunning := ev.longRunningID[p.FunctionCall.ID]
				if isLongRunning || callAnswered[key][i] {
					kept = append(kept, p)
					keptCalls++
				}
			case p.FunctionResponse != nil:
				if !respMatched[i][pi] || respRelocated[i][pi] {
					continue
				}
				kept = append(kept, p)
				hasVisibleNonThought = true
			default:
				kept = append(kept, p)
				if !p.Thought && (p.Text != "" || p.InlineData != nil || p.FileData != nil) {
					hasVisibleNonThought = true
				}
			}
		}
		if hadCalls && keptCalls == 0 && !hasVisibleNonThought {
			kept = nil
		}
		if len(kept) > 0 {
			contents = append(contents, &llm.Content{
				Role:  ev.role,
				Parts: kept,
			})
		}
		if relocated := respForCallEvent[i]; len(relocated) > 0 {
			contents = append(contents, &llm.Content{
				Role:  llm.RoleUser,
				Parts: relocated,
			})
		}
	}
	return contents
}

func isThoughtOnlyContent(c *llm.Content) bool {
	if c == nil || len(c.Parts) == 0 {
		return false
	}
	hasThought := false
	for _, part := range c.Parts {
		if part == nil {
			continue
		}
		if part.Thought {
			hasThought = true
			continue
		}
		if part.Text != "" || part.FunctionCall != nil || part.FunctionResponse != nil || part.InlineData != nil || part.FileData != nil {
			return false
		}
	}
	return hasThought
}
