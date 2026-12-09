package harness

import (
	"context"
	"crypto/rand"
	"fmt"
	"iter"
	"slices"
	"strings"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/usage"
)

const (
	maxConsecutiveThoughtOnlyTurns = 10
	thoughtOnlyContinuationPrompt  = "Continue processing previous requests."
)

type BeforeModelCallback func(ctx context.Context, meta *CallMeta, req *llm.LLMRequest) (*llm.LLMResponse, error)

type BeforeToolCallback func(ctx context.Context, meta *CallMeta, t Tool, args map[string]any) (map[string]any, error)

type turnLoop struct {
	agentName   string
	description string
	instruction string
	model       llm.LLM
	tools       []Tool
	toolsets    []Toolset
	beforeModel []BeforeModelCallback
	beforeTool  BeforeToolCallback
	sessions    *SessionService
	callRunner  *toolCallRunner
	stream      bool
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

			req := l.buildRequest(events, activeTools, toolMap)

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
				for resp, genErr := range l.model.GenerateContent(modelCtx, req, l.stream) {
					if genErr != nil {
						var errEv *llm.Event
						if resp != nil {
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
				return
			}
			thoughtOnlyCount = 0

			respEv := l.executeToolCalls(ctx, userID, sessionID, invocationID, calls, toolMap)
			if err := l.sessions.AppendEvent(ctx, sess, respEv); err != nil {
				yield(nil, err)
				return
			}
			if !yield(respEv, nil) {
				return
			}
		}
	}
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

func (l *turnLoop) buildRequest(events []*llm.Event, activeTools []Tool, toolMap map[string]Tool) *llm.LLMRequest {
	sysText := l.instruction
	identity := fmt.Sprintf("You are an agent. Your internal name is %q.", l.agentName)
	if l.description != "" {
		identity += fmt.Sprintf(" The description about you is %q.", l.description)
	}
	if sysText != "" {
		sysText += "\n\n" + identity
	} else {
		sysText = identity
	}

	cfg := &llm.GenerateContentConfig{
		SystemInstruction: llm.NewContentFromText(sysText, llm.RoleUser),
	}

	var decls []*llm.FunctionDeclaration
	toolsAny := make(map[string]any, len(toolMap))
	for _, t := range activeTools {
		toolsAny[t.Name()] = t
		if provider, ok := t.(declarationProvider); ok {
			if decl := provider.Declaration(); decl != nil {
				decls = append(decls, decl)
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
	userID, sessionID, invocationID string,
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
			}
			t, found := toolMap[call.Name]
			if !found {
				results[idx] = &llm.FunctionResponse{
					ID:       call.ID,
					Name:     call.Name,
					Response: map[string]any{"error": fmt.Sprintf("tool %q not found", call.Name)},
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
		for pi, p := range ev.parts {
			switch {
			case p.FunctionCall != nil:
				key := toolCallMatchKey(p.FunctionCall.ID, p.FunctionCall.Name)
				_, isLongRunning := ev.longRunningID[p.FunctionCall.ID]
				if isLongRunning || callAnswered[key][i] {
					kept = append(kept, p)
				}
			case p.FunctionResponse != nil:
				if !respMatched[i][pi] || respRelocated[i][pi] {
					continue
				}
				kept = append(kept, p)
			default:
				kept = append(kept, p)
			}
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
