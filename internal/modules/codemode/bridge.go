package codemode

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/toolcall"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

type toolTraceEntry struct {
	Seq       int       `json:"seq"`
	Tool      string    `json:"tool"`
	OK        bool      `json:"ok"`
	ErrorCode ErrorCode `json:"error_code,omitempty"`
	Tainted   bool      `json:"tainted,omitempty"`
	Truncated bool      `json:"truncated,omitempty"`
}

type taintDelta struct {
	tainted             bool
	workspaceTainted    bool
	readModePrivateRead bool
	source              string
	mark                turn.TaintMark
}

type rpcSession struct {
	cfg      *Config
	broker   Broker
	resolver ToolResolver
	caps     []string
	observer Observer
	outerReq *toolbroker.ToolRequest
	deadline time.Time

	isReadModeChild bool

	mu                  sync.Mutex
	callsMade           int
	callsFailed         int
	runTainted          bool
	runWorkspaceTainted bool
	readModePrivateRead bool
	runTaintSource      string
	runTaintMark        turn.TaintMark
	toolTrace           []toolTraceEntry
}

func isReadModeChildOuter(req *toolbroker.ToolRequest) bool {
	return req != nil &&
		req.Origin == turn.OriginChild &&
		req.Delegation != nil &&
		!strings.EqualFold(strings.TrimSpace(req.Delegation.Access), "write")
}

func newRPCSession(cfg *Config, broker Broker, resolver ToolResolver, caps []string, observer Observer, outerReq *toolbroker.ToolRequest, deadline time.Time) *rpcSession {
	isReadMode := isReadModeChildOuter(outerReq)
	privateRead := outerReq != nil && (outerReq.ReadModeExfilGuard || (isReadMode && outerReq.Delegation.HasPrivateContext))
	return &rpcSession{
		cfg:                 cfg,
		broker:              broker,
		resolver:            resolver,
		caps:                caps,
		observer:            observer,
		outerReq:            outerReq,
		deadline:            deadline,
		isReadModeChild:     isReadMode,
		runTainted:          outerReq.Tainted,
		readModePrivateRead: privateRead,
		runTaintSource:      outerReq.TaintSource,
		runTaintMark:        outerReq.TaintMark,
	}
}

func (s *rpcSession) snapshotTaint() (tainted bool, source string, mark turn.TaintMark) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runTainted, s.runTaintSource, s.runTaintMark
}

func (s *rpcSession) snapshotReadModePrivateRead() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readModePrivateRead
}

func (s *rpcSession) applyTaint(delta *taintDelta) {
	if !delta.tainted && !delta.workspaceTainted && !delta.readModePrivateRead {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if delta.tainted {
		s.runTainted = true
	}
	if delta.workspaceTainted {
		s.runWorkspaceTainted = true
	}
	if delta.readModePrivateRead {
		s.readModePrivateRead = true
	}
	if s.runTaintSource == "" && delta.source != "" {
		s.runTaintSource = delta.source
	}
	if s.runTaintMark.Source == "" && delta.mark.Source != "" {
		s.runTaintMark = delta.mark
	}
}

func (s *rpcSession) budget() budgetResult {
	s.mu.Lock()
	made := s.callsMade
	s.mu.Unlock()
	maxCalls := s.cfg.MaxToolCalls
	remaining := max(0, maxCalls-made)
	remainingMS := int64(0)
	if !s.deadline.IsZero() {
		remainingMS = max(int64(0), time.Until(s.deadline).Milliseconds())
	}
	return budgetResult{
		CallsMade:      made,
		MaxCalls:       maxCalls,
		CallsRemaining: remaining,
		RemainingMS:    remainingMS,
	}
}

func (s *rpcSession) reserveCall() (seq int, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.callsMade >= s.cfg.MaxToolCalls {
		return 0, false
	}
	s.callsMade++
	return s.callsMade, true
}

func (s *rpcSession) recordTrace(entry toolTraceEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !entry.OK {
		s.callsFailed++
	}
	s.toolTrace = append(s.toolTrace, entry)
}

func (s *rpcSession) recordObserverInner(outcome string) {
	if s.observer != nil {
		s.observer.RecordInnerCall(outcome)
	}
}

func (s *rpcSession) executeInner(ctx context.Context, call toolCallParams, effectiveTainted bool, effectiveSource string, effectiveMark turn.TaintMark, effectivePrivateRead bool) (innerCallOutcome, taintDelta) {
	seq, ok := s.reserveCall()
	if !ok {
		s.recordObserverInner(string(ErrorCodeBudgetExceeded))
		return innerCallOutcome{
			Tool:      call.Tool,
			OK:        false,
			ErrorCode: ErrorCodeBudgetExceeded,
			Error:     "inner tool call budget exceeded",
		}, taintDelta{}
	}
	if s.broker == nil {
		s.recordObserverInner(string(ErrorCodeUnavailable))
		s.recordTrace(toolTraceEntry{Seq: seq, Tool: call.Tool, OK: false, ErrorCode: ErrorCodeUnavailable})
		return innerCallOutcome{Tool: call.Tool, OK: false, ErrorCode: ErrorCodeUnavailable, Error: "tool broker is unavailable"}, taintDelta{}
	}
	def, found := s.broker.Definition(call.Tool, tools.Version)
	if !found {
		s.recordObserverInner(string(ErrorCodeToolNotFound))
		s.recordTrace(toolTraceEntry{Seq: seq, Tool: call.Tool, OK: false, ErrorCode: ErrorCodeToolNotFound})
		msg := "tool not found in broker catalog (call aura.list_tools() to list permitted read-only tools; host-only and inactive tools are excluded)"
		if strings.Contains(call.Tool, ".") {
			msg = "tool not found: code_mode_run uses broker tool names from aura.list_tools() (e.g. aura_<group>_<op>), not dotted operation ids; host-only and mutating tools are excluded"
		}
		return innerCallOutcome{Tool: call.Tool, OK: false, ErrorCode: ErrorCodeToolNotFound, Error: msg}, taintDelta{}
	}
	ceiling, enforceCeiling := childAllowedToolsSet(s.outerReq)
	if err := checkInnerToolEligibilityWithCeiling(&def, s.outerReq.AgentID, s.outerReq.PrincipalClass, s.caps, s.resolver, ceiling, enforceCeiling); err != nil {
		code := ErrorCodeToolNotAllowed
		if c, has := fault.CodeOf[ErrorCode](err); has {
			code = c
		}
		s.recordObserverInner(string(code))
		s.recordTrace(toolTraceEntry{Seq: seq, Tool: call.Tool, OK: false, ErrorCode: code})
		return innerCallOutcome{Tool: call.Tool, OK: false, ErrorCode: code, Error: err.Error()}, taintDelta{}
	}
	if effectiveTainted && def.RequiresTaintedApproval() {
		s.recordObserverInner(string(ErrorCodeApprovalRequired))
		s.recordTrace(toolTraceEntry{Seq: seq, Tool: call.Tool, OK: false, ErrorCode: ErrorCodeApprovalRequired})
		return innerCallOutcome{
			Tool:      call.Tool,
			OK:        false,
			ErrorCode: ErrorCodeApprovalRequired,
			Error:     "tainted tool requires approval and cannot run in code_mode_run",
		}, taintDelta{}
	}
	if effectivePrivateRead && def.IsExternalSink() {
		s.recordObserverInner(string(ErrorCodeApprovalRequired))
		s.recordTrace(toolTraceEntry{Seq: seq, Tool: call.Tool, OK: false, ErrorCode: ErrorCodeApprovalRequired})
		return innerCallOutcome{
			Tool:      call.Tool,
			OK:        false,
			ErrorCode: ErrorCodeApprovalRequired,
			Error:     "external network tool after local or private read requires owner approval and cannot run in code_mode_run",
		}, taintDelta{}
	}

	if call.TimeoutSeconds != nil {
		if math.IsNaN(*call.TimeoutSeconds) || math.IsInf(*call.TimeoutSeconds, 0) || *call.TimeoutSeconds <= 0 {
			s.recordObserverInner(string(ErrorCodeInvalidArgument))
			s.recordTrace(toolTraceEntry{Seq: seq, Tool: call.Tool, OK: false, ErrorCode: ErrorCodeInvalidArgument})
			return innerCallOutcome{Tool: call.Tool, OK: false, ErrorCode: ErrorCodeInvalidArgument, Error: "timeout_seconds must be a positive finite number"}, taintDelta{}
		}
	}

	effectiveDeadline := s.deadline
	callCtx := ctx
	callCancel := func() {}
	if call.TimeoutSeconds != nil {
		dur := time.Duration(*call.TimeoutSeconds * float64(time.Second))
		if dur < time.Millisecond {
			dur = time.Millisecond
		}
		candidate := time.Now().Add(dur)
		if effectiveDeadline.IsZero() || candidate.Before(effectiveDeadline) {
			effectiveDeadline = candidate
		}
		callCtx, callCancel = context.WithDeadline(ctx, effectiveDeadline)
	}
	defer callCancel()

	rawArgs := bytes.TrimSpace(call.Arguments)
	if len(rawArgs) == 0 {
		rawArgs = json.RawMessage(`{}`)
	}
	innerReq := &toolbroker.ToolRequest{
		RequestID:           s.outerReq.RequestID + ":cm-" + strconv.Itoa(seq),
		TurnID:              s.outerReq.TurnID,
		SessionID:           s.outerReq.SessionID,
		PrincipalID:         s.outerReq.PrincipalID,
		PrincipalClass:      s.outerReq.PrincipalClass,
		AgentID:             s.outerReq.AgentID,
		Origin:              s.outerReq.Origin,
		ReplyContext:        s.outerReq.ReplyContext,
		WakeupDepth:         s.outerReq.WakeupDepth,
		Delegation:          s.outerReq.Delegation.Clone(),
		ExecutionTarget:     s.outerReq.ExecutionTarget.Clone(),
		Knowledge:           slices.Clone(s.outerReq.Knowledge),
		EventInvocation:     s.outerReq.EventInvocation,
		EventBranch:         s.outerReq.EventBranch,
		EventAuthor:         s.outerReq.EventAuthor,
		ContentTaintTracked: s.outerReq.ContentTaintTracked,
		ToolName:            call.Tool,
		ToolVersion:         tools.Version,
		Arguments:           rawArgs,
		IdempotencyKey:      s.outerReq.IdempotencyKey + ":cm-" + strconv.Itoa(seq),
		Capabilities:        slices.Clone(def.RequiredCapabilities),
		Trust:               approval.TrustDerivedUntrusted,
		Deadline:            effectiveDeadline,
		Unattended:          true,
		Tainted:             effectiveTainted,
		TaintSource:         effectiveSource,
		TaintMark:           effectiveMark,
		ReadModeExfilGuard:  effectivePrivateRead,
		FetchCount:          -1,
		QueryCount:          -1,
		LinkProvenance:      tools.LinkProvenanceNone,
		ResultBatch:         nil,
		WebOnlyRelief:       false,
		SessionRecord:       nil,
	}

	innerCtx := withInCodeMode(toolcall.WithoutSlot(durable.WithoutTurnScope(callCtx)))
	res, err := s.broker.Execute(innerCtx, innerReq)

	var delta taintDelta
	if err == nil && (res.Untrusted || res.WorkspaceTainted) {
		delta.tainted = true
		delta.workspaceTainted = res.WorkspaceTainted
		src := turn.TaintSourceToolResult
		if res.WorkspaceTainted {
			src = turn.TaintSourceWorkspace
		}
		delta.source = call.Tool
		delta.mark = turn.TaintMark{Source: src, Detail: call.Tool}
	} else if ((err != nil && fault.HasCode(err, toolbroker.ResultExecutionFailed)) || (err == nil && res.Class == toolbroker.ResultExecutionFailed)) && def.ResultMayTaint() {
		delta.tainted = true
		delta.source = call.Tool
		delta.mark = turn.TaintMark{Source: turn.TaintSourceToolResult, Detail: call.Tool}
	}

	if err != nil {
		code := mapInnerBrokerError(err)
		s.recordObserverInner(string(code))
		s.recordTrace(toolTraceEntry{Seq: seq, Tool: call.Tool, OK: false, ErrorCode: code, Tainted: delta.tainted})
		return innerCallOutcome{Tool: call.Tool, OK: false, ErrorCode: code, Error: err.Error()}, delta
	}

	if res.Class != "" && res.Class != toolbroker.ResultOK {
		code := mapInnerResultClass(res.Class)
		msg := boundUTF8Bytes(string(res.Output), s.cfg.MaxInnerResultBytes)
		if msg == "" {
			msg = string(res.Class)
		}
		s.recordObserverInner(string(code))
		s.recordTrace(toolTraceEntry{Seq: seq, Tool: call.Tool, OK: false, ErrorCode: code, Tainted: delta.tainted})
		return innerCallOutcome{Tool: call.Tool, OK: false, ErrorCode: code, Error: msg}, delta
	}

	rawOut := string(res.Output)
	bounded := boundUTF8Bytes(rawOut, s.cfg.MaxInnerResultBytes)
	truncated := res.Truncated || len(bounded) < len(rawOut)
	var decoded any = bounded
	if len(bounded) < len(rawOut) {
		decoded = map[string]any{"truncated": true, "output": bounded}
	} else if bounded != "" {
		var parsed any
		if json.Unmarshal([]byte(bounded), &parsed) == nil {
			decoded = parsed
		}
	}
	if s.isReadModeChild && tools.IsLocalOrPrivateReadTool(call.Tool) {
		delta.readModePrivateRead = true
	}
	s.recordObserverInner("ok")
	s.recordTrace(toolTraceEntry{Seq: seq, Tool: call.Tool, OK: true, Tainted: delta.tainted, Truncated: truncated})
	return innerCallOutcome{Tool: call.Tool, OK: true, Output: decoded, Truncated: truncated}, delta
}

func mapInnerResultClass(class toolbroker.ResultClass) ErrorCode {
	switch class {
	case toolbroker.ResultApprovalRequired, toolbroker.ResultUntrustedInputNoApprover:
		return ErrorCodeApprovalRequired
	case toolbroker.ResultPolicyDenied, toolbroker.ResultToolTierDenied:
		return ErrorCodePolicyDenied
	case toolbroker.ResultInvalidArgument:
		return ErrorCodeInvalidArgument
	case toolbroker.ResultCapabilityUnavailable:
		return ErrorCodeUnavailable
	case toolbroker.ResultDeadlineExceeded:
		return ErrorCodeTimeout
	default:
		return ErrorCodeScriptError
	}
}

func mapInnerBrokerError(err error) ErrorCode {
	if code, ok := fault.CodeOf[ErrorCode](err); ok {
		return code
	}
	switch {
	case fault.HasCode(err, toolbroker.ResultApprovalRequired), fault.HasCode(err, toolbroker.ResultUntrustedInputNoApprover):
		return ErrorCodeApprovalRequired
	case fault.HasCode(err, toolbroker.ResultPolicyDenied), fault.HasCode(err, toolbroker.ResultToolTierDenied):
		return ErrorCodePolicyDenied
	case fault.HasCode(err, toolbroker.ResultInvalidArgument):
		return ErrorCodeInvalidArgument
	case fault.HasCode(err, toolbroker.ResultCapabilityUnavailable):
		return ErrorCodeUnavailable
	case fault.HasCode(err, toolbroker.ResultDeadlineExceeded), errors.Is(err, context.DeadlineExceeded):
		return ErrorCodeTimeout
	default:
		return ErrorCodeScriptError
	}
}

func boundUTF8Bytes(text string, limit int64) string {
	if limit <= 0 || int64(len(text)) <= limit {
		return text
	}
	cut := int(limit)
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut]
}

func (s *rpcSession) serve(ctx context.Context, stdout io.Reader, stdin io.Writer) (finish runFinishParams, finished bool, err error) {
	reader := bufio.NewReaderSize(stdout, 16<<10)
	seenIDs := make(map[int64]struct{})
	maxFrameBytes := max(s.cfg.MaxInnerRequestBytes, s.cfg.MaxOutputBytes+8192)
	for {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return runFinishParams{}, false, ctxErr
		}
		line, readErr := readBoundedLine(reader, maxFrameBytes)
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return runFinishParams{}, false, nil
			}
			return runFinishParams{}, false, readErr
		}
		req, decErr := decodeRPCRequest(line)
		if decErr != nil {
			return runFinishParams{}, false, decErr
		}
		if req.Method != "run.finish" && int64(len(line)) > s.cfg.MaxInnerRequestBytes {
			return runFinishParams{}, false, Errorf(ErrorCodeProtocolError, "rpc frame exceeds maximum request size")
		}
		reqID := *req.ID
		if _, dup := seenIDs[reqID]; dup {
			return runFinishParams{}, false, Errorf(ErrorCodeProtocolError, "duplicate rpc request id")
		}
		seenIDs[reqID] = struct{}{}

		switch req.Method {
		case "tool.list":
			ceiling, enforceCeiling := childAllowedToolsSet(s.outerReq)
			list := eligibleToolsWithCeiling(s.broker, s.outerReq.AgentID, s.outerReq.PrincipalClass, s.caps, s.resolver, ceiling, enforceCeiling)
			if wErr := writeRPCResponse(stdin, &rpcResponse{JSONRPC: "2.0", ID: reqID, Result: list}); wErr != nil {
				return runFinishParams{}, false, wErr
			}
		case "tool.search":
			var params toolSearchParams
			if pErr := decodeStrictJSON(req.Params, &params); pErr != nil {
				return runFinishParams{}, false, pErr
			}
			ceiling, enforceCeiling := childAllowedToolsSet(s.outerReq)
			list, sErr := searchEligibleToolsWithCeiling(s.broker, s.outerReq.AgentID, s.outerReq.PrincipalClass, s.caps, s.resolver, ceiling, enforceCeiling, &params)
			if sErr != nil {
				if wErr := writeRPCResponse(stdin, &rpcResponse{
					JSONRPC: "2.0",
					ID:      reqID,
					Error: &rpcError{
						Code:    -32602,
						Message: sErr.Error(),
						Data:    &rpcErrorData{Code: ErrorCodeInvalidArgument},
					},
				}); wErr != nil {
					return runFinishParams{}, false, wErr
				}
				continue
			}
			if wErr := writeRPCResponse(stdin, &rpcResponse{JSONRPC: "2.0", ID: reqID, Result: list}); wErr != nil {
				return runFinishParams{}, false, wErr
			}
		case "run.budget":
			if len(bytes.TrimSpace(req.Params)) > 0 {
				var empty struct{}
				if pErr := decodeStrictJSON(req.Params, &empty); pErr != nil {
					return runFinishParams{}, false, pErr
				}
			}
			if wErr := writeRPCResponse(stdin, &rpcResponse{JSONRPC: "2.0", ID: reqID, Result: s.budget()}); wErr != nil {
				return runFinishParams{}, false, wErr
			}
		case "tool.call":
			var params toolCallParams
			if pErr := decodeStrictJSON(req.Params, &params); pErr != nil {
				return runFinishParams{}, false, pErr
			}
			tainted, src, mark := s.snapshotTaint()
			privateRead := s.snapshotReadModePrivateRead()
			outcome, delta := s.executeInner(ctx, params, tainted, src, mark, privateRead)
			s.applyTaint(&delta)
			if wErr := writeRPCResponse(stdin, &rpcResponse{JSONRPC: "2.0", ID: reqID, Result: outcome}); wErr != nil {
				return runFinishParams{}, false, wErr
			}
		case "tool.batch":
			var params toolBatchParams
			if pErr := decodeStrictJSON(req.Params, &params); pErr != nil {
				return runFinishParams{}, false, pErr
			}
			if len(params.Calls) == 0 || len(params.Calls) > s.cfg.MaxBatchSize {
				if wErr := writeRPCResponse(stdin, &rpcResponse{
					JSONRPC: "2.0",
					ID:      reqID,
					Error: &rpcError{
						Code:    -32602,
						Message: fmt.Sprintf("batch size out of bounds: got %d, allowed 1..%d", len(params.Calls), s.cfg.MaxBatchSize),
						Data:    &rpcErrorData{Code: ErrorCodeInvalidArgument},
					},
				}); wErr != nil {
					return runFinishParams{}, false, wErr
				}
				continue
			}
			outcomes := s.executeBatch(ctx, params.Calls)
			if wErr := writeRPCResponse(stdin, &rpcResponse{JSONRPC: "2.0", ID: reqID, Result: map[string]any{"results": outcomes}}); wErr != nil {
				return runFinishParams{}, false, wErr
			}
		case "run.finish":
			var params runFinishParams
			if pErr := decodeStrictJSON(req.Params, &params); pErr != nil {
				return runFinishParams{}, false, pErr
			}
			return params, true, nil
		default:
			return runFinishParams{}, false, Errorf(ErrorCodeProtocolError, "unknown rpc method %q", req.Method)
		}
	}
}

func (s *rpcSession) executeBatch(ctx context.Context, calls []toolCallParams) []innerCallOutcome {
	tainted, src, mark := s.snapshotTaint()
	batchPrivateRead := s.snapshotReadModePrivateRead()
	if s.isReadModeChild && !batchPrivateRead {
		for i := range calls {
			if tools.IsLocalOrPrivateReadTool(calls[i].Tool) {
				batchPrivateRead = true
				break
			}
		}
	}
	outcomes := make([]innerCallOutcome, len(calls))
	deltas := make([]taintDelta, len(calls))
	sem := make(chan struct{}, max(s.cfg.MaxParallelCalls, 1))
	var wg sync.WaitGroup
	for i := range calls {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				outcomes[idx] = innerCallOutcome{Tool: calls[idx].Tool, OK: false, ErrorCode: ErrorCodeTimeout, Error: "batch cancelled"}
				return
			}
			outcomes[idx], deltas[idx] = s.executeInner(ctx, calls[idx], tainted, src, mark, batchPrivateRead)
		}(i)
	}
	wg.Wait()
	for i := range deltas {
		s.applyTaint(&deltas[i])
	}
	return outcomes
}
