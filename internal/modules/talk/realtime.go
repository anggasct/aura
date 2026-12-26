package talk

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/multimodal"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/usage"
	"github.com/anggasct/aura/internal/platform/vision"
)

const (
	defaultVisionRingCapacity = 3
	maxVideoDimension         = 1024
)

type activeWorker struct {
	callID       string
	generationID uint64
	toolName     string
	cancel       context.CancelFunc
	cancelled    bool
}

type visionTokenBucket struct {
	maxFPS     int
	tokens     float64
	lastRefill time.Time
}

func newVisionTokenBucket(maxFPS, ceiling int, now time.Time) *visionTokenBucket {
	if ceiling < 1 {
		ceiling = MaxCameraVisionFPS
	}
	if maxFPS < 1 {
		maxFPS = 1
	}
	if maxFPS > ceiling {
		maxFPS = ceiling
	}
	return &visionTokenBucket{
		maxFPS:     maxFPS,
		tokens:     float64(maxFPS),
		lastRefill: now,
	}
}

func (b *visionTokenBucket) allow(now time.Time) bool {
	if b == nil {
		return false
	}
	elapsed := now.Sub(b.lastRefill).Seconds()
	if elapsed > 0 {
		b.tokens = math.Min(float64(b.maxFPS), b.tokens+elapsed*float64(b.maxFPS))
		b.lastRefill = now
	}
	if b.tokens < 1.0 {
		return false
	}
	b.tokens -= 1.0
	return true
}

func (s *TalkSession) VisionActive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.visionActive
}

func (s *TalkSession) SetVisionEnabled(enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return notFoundErr("talk session is closed")
	}
	if enabled && !s.realtimeCfg.VisionEnabled {
		return errorf(ErrorCodeVisionNotEnabled, "live vision is disabled by server configuration")
	}
	s.visionActive = enabled
	return nil
}

func (s *TalkSession) VisionTainted() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.visionTainted
}

func (s *TalkSession) VisionRingLen() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.visionRing)
}

func (s *TalkSession) ActiveWorkerCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.workers)
}

func (s *TalkSession) PushVideoFrame(ctx context.Context, rawJPEG []byte, width, height uint16, seq uint32, snapshot, screenShare bool) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return notFoundErr("talk session is closed")
	}
	if !s.visionActive || !s.realtimeCfg.VisionEnabled {
		s.mu.Unlock()
		return errorf(ErrorCodeVisionNotEnabled, "live vision is not enabled for this talk session")
	}
	maxBytes := s.realtimeCfg.VisionMaxFrameBytes
	if maxBytes <= 0 {
		maxBytes = DefaultVisionMaxFrameBytes
	}
	if len(rawJPEG) == 0 || len(rawJPEG) > maxBytes {
		s.mu.Unlock()
		return errorf(ErrorCodeVideoInvalid, "video frame payload exceeds maximum byte limit")
	}
	if width < 1 || height < 1 || int(width) > maxVideoDimension || int(height) > maxVideoDimension {
		s.mu.Unlock()
		return errorf(ErrorCodeVideoInvalid, "video frame dimensions must be between 1 and 1024")
	}
	now := s.clock().UTC()
	var bucket *visionTokenBucket
	if screenShare {
		if s.screenShareBucket == nil {
			s.screenShareBucket = newVisionTokenBucket(MaxScreenShareFPS, MaxScreenShareFPS, now)
		}
		bucket = s.screenShareBucket
	} else {
		if s.cameraBucket == nil {
			s.cameraBucket = newVisionTokenBucket(s.realtimeCfg.VisionMaxFPS, MaxCameraVisionFPS, now)
		}
		bucket = s.cameraBucket
	}
	if !bucket.allow(now) {
		s.mu.Unlock()
		return errorf(ErrorCodeVisionRateLimited, "live vision frame rate limit exceeded")
	}
	s.mu.Unlock()

	sanitized, err := vision.ValidateEphemeralJPEG(ctx, rawJPEG, int64(maxBytes), maxVideoDimension)
	if err != nil {
		return wrapError(ErrorCodeVideoInvalid, "live vision frame failed validation", err)
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return notFoundErr("talk session is closed")
	}
	needPersistTaint := !s.visionTainted
	sessionID := s.sessionID
	s.mu.Unlock()

	if needPersistTaint && s.taintRecorder != nil {
		if recErr := s.taintRecorder.RecordSessionTaint(ctx, sessionID, turn.TaintMark{
			Source:    turn.TaintSourceLiveVision,
			Detail:    "live_vision_frame",
			Principal: s.ownerID,
		}); recErr != nil {
			return wrapError(ErrorCodeStorageFailed, "failed to persist live vision session taint", recErr)
		}
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return notFoundErr("talk session is closed")
	}
	if len(s.visionRing) >= defaultVisionRingCapacity {
		copy(s.visionRing, s.visionRing[1:])
		s.visionRing[len(s.visionRing)-1] = sanitized
	} else {
		s.visionRing = append(s.visionRing, sanitized)
	}
	s.visionTainted = true
	live := s.liveSession
	s.mu.Unlock()

	if live != nil {
		if sendErr := live.SendVideoFrame(ctx, multimodal.BoundedJPEGFrame{
			JPEG:        sanitized.JPEG,
			Width:       sanitized.Width,
			Height:      sanitized.Height,
			Seq:         seq,
			Snapshot:    snapshot,
			ScreenShare: screenShare,
			Sanitized:   true,
		}); sendErr != nil {
			return sendErr
		}
	} else {
		if err := s.accountUsageDelta(ctx, &multimodal.UsageDeltaEvent{VisionFrames: 1}); err != nil {
			return err
		}
	}
	return nil
}

func (s *TalkSession) HandleWorkerCancel(ctx context.Context, payload *WorkerCancelPayload) error {
	if payload == nil {
		return validationErr("worker_cancel payload is required")
	}
	callID := strings.TrimSpace(payload.CallID)
	if callID == "" {
		return validationErr("call_id is required")
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return notFoundErr("talk session is closed")
	}
	w, ok := s.workers[callID]
	if !ok {
		s.mu.Unlock()
		return notFoundErr("background worker not found")
	}
	w.cancelled = true
	cancel := w.cancel
	gen := w.generationID
	toolName := w.toolName
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	s.emitWorkerStatus(ctx, callID, gen, toolName, WorkerStateCancelled, "cancelled by owner")
	return nil
}

func (s *TalkSession) startRealtime(runCtx context.Context) {
	if s.realtimePort != nil {
		live, err := s.realtimePort.OpenSession(runCtx, &multimodal.SessionConfig{
			SessionID:       s.sessionID,
			OwnerID:         s.ownerID,
			AgentID:         s.agentID,
			Model:           strings.TrimSpace(s.realtimeCfg.OmniWS.Model),
			Voice:           s.voice,
			Language:        s.language,
			Speed:           s.speed,
			FullDuplex:      s.realtimeCfg.FullDuplex,
			VisionEnabled:   s.visionActive,
			BargeInCutoffMS: s.realtimeCfg.BargeInCutoffMS,
		})
		if err != nil {
			s.emitError(runCtx, string(ErrorCodeUnavailable), err.Error(), FallbackTextOnly)
		} else {
			s.mu.Lock()
			s.liveSession = live
			s.mu.Unlock()
			s.wg.Add(1)
			go s.runMultimodalLoop(runCtx, live)
		}
	}

	maxDur := time.Duration(s.realtimeCfg.MaxSessionDuration)
	if maxDur > 0 {
		s.wg.Add(1)
		go s.runDurationWatchdog(runCtx, maxDur)
	}
}

func (s *TalkSession) runDurationWatchdog(runCtx context.Context, maxDur time.Duration) {
	defer s.wg.Done()
	timer := time.NewTimer(maxDur)
	defer timer.Stop()
	select {
	case <-runCtx.Done():
		return
	case <-timer.C:
		s.terminateSession(runCtx, TerminateReasonDurationExceeded, "realtime talk session exceeded maximum duration")
	}
}

func (s *TalkSession) runMultimodalLoop(runCtx context.Context, live multimodal.LiveSession) {
	defer s.wg.Done()
	events := live.Events()
	for {
		select {
		case <-runCtx.Done():
			return
		case ev, ok := <-events:
			if !ok {
				return
			}
			s.handleLiveEvent(runCtx, &ev)
		}
	}
}

func (s *TalkSession) currentLiveGeneration() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.liveGenerationID
}

func (s *TalkSession) handleLiveEvent(ctx context.Context, ev *multimodal.LiveEvent) {
	if ev == nil {
		return
	}
	liveGen := s.currentLiveGeneration()
	switch ev.Kind {
	case multimodal.LiveEventTranscriptDelta:
		if ev.GenerationID > 0 && ev.GenerationID != liveGen {
			return
		}
		role := cmp.Or(strings.TrimSpace(ev.Role), "assistant")
		s.emitTranscript(ctx, role, ev.Text, ev.Final, liveGen)

	case multimodal.LiveEventAudioOut:
		if ev.Audio == nil || len(ev.Audio.PCM16) == 0 {
			return
		}
		if ev.GenerationID > 0 && ev.GenerationID != liveGen {
			return
		}
		if s.sink != nil {
			_ = s.sink.SendAudio(ctx, AudioChunk{
				PCM16: ev.Audio.PCM16,
				Seq:   ev.Audio.Seq,
				Gap:   ev.Audio.Gap,
			})
		}
		s.emitAvatarVisemeFromPCM(ctx, liveGen, ev.Audio.PCM16)

	case multimodal.LiveEventToolDispatch:
		if ev.ToolDispatch == nil {
			return
		}
		s.dispatchBackgroundWorker(ctx, ev.ToolDispatch)

	case multimodal.LiveEventUsageDelta:
		if ev.Usage == nil {
			return
		}
		if err := s.accountUsageDelta(ctx, ev.Usage); err != nil {
			s.logger.WarnContext(ctx, "talk realtime usage accounting failed", "talk_id", s.id, "error", err.Error())
		}

	case multimodal.LiveEventTurnComplete:
		if ev.GenerationID > 0 && ev.GenerationID != liveGen {
			return
		}
		s.emitAudioEnd(ctx, liveGen)
		s.mu.Lock()
		workRunning := len(s.workers) > 0 || s.workRunning
		s.state = StateListening
		s.mu.Unlock()
		s.emitState(ctx, StateListening, liveGen, "", workRunning)

	case multimodal.LiveEventError:
		s.emitError(ctx, cmp.Or(ev.ErrCode, string(ErrorCodeUnavailable)), ev.ErrMessage, FallbackTextOnly)
	}
}

func (s *TalkSession) dispatchBackgroundWorker(runCtx context.Context, dispatch *multimodal.ToolDispatchEvent) {
	if dispatch == nil {
		return
	}
	callID := cmp.Or(strings.TrimSpace(dispatch.CallID), "call_"+randomHexID(6))
	toolName := strings.TrimSpace(dispatch.ToolName)

	workerCtx, workerCancel := context.WithCancel(context.WithoutCancel(runCtx))
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		workerCancel()
		return
	}
	gen := dispatch.GenerationID
	if gen == 0 {
		gen = s.liveGenerationID
	}
	if s.workers == nil {
		s.workers = map[string]*activeWorker{}
	}
	w := &activeWorker{
		callID:       callID,
		generationID: gen,
		toolName:     toolName,
		cancel:       workerCancel,
	}
	var replacedCancel context.CancelFunc
	if prev := s.workers[callID]; prev != nil {
		prev.cancelled = true
		replacedCancel = prev.cancel
	}
	s.workers[callID] = w
	s.workRunning = true
	s.activeTool = toolName
	tainted := s.visionTainted
	sessionID := s.sessionID
	s.wg.Add(1)
	s.mu.Unlock()

	if replacedCancel != nil {
		replacedCancel()
	}
	s.emitWorkerStatus(runCtx, callID, gen, toolName, WorkerStateRunning, "")

	go func() {
		defer s.wg.Done()
		defer workerCancel()

		var reqTaintSource turn.TaintSource
		var reqTaintDetail string
		if tainted {
			reqTaintSource = turn.TaintSourceLiveVision
			reqTaintDetail = "live_vision_session"
		}

		req := &ToolCallRequest{
			SessionID:        sessionID,
			OwnerID:          s.ownerID,
			AgentID:          s.agentID,
			CallID:           callID,
			GenerationID:     gen,
			ToolName:         toolName,
			ArgumentsJSON:    append([]byte(nil), dispatch.ArgumentsJSON...),
			InputTainted:     tainted,
			InputTaintSource: reqTaintSource,
			InputTaintDetail: reqTaintDetail,
		}

		var res ToolCallResult
		var execErr error
		switch {
		case s.toolExecutor != nil:
			res, execErr = s.toolExecutor.ExecuteTool(workerCtx, req)
		case s.turns != nil:
			sub, sErr := s.turns.Submit(workerCtx, &TurnRequest{
				OwnerID:          s.ownerID,
				SessionID:        sessionID,
				AgentID:          s.agentID,
				ProjectID:        s.projectID,
				Text:             fmt.Sprintf("Execute tool %s with arguments %s", toolName, string(req.ArgumentsJSON)),
				DeliveryMode:     turn.DeliveryModeQueue,
				InputTainted:     tainted,
				InputTaintSource: reqTaintSource,
				InputTaintDetail: reqTaintDetail,
			})
			execErr = sErr
			if sErr == nil {
				outRaw, mErr := json.Marshal(struct {
					TurnID    string `json:"turn_id"`
					SessionID string `json:"session_id"`
				}{TurnID: sub.TurnID, SessionID: sub.SessionID})
				if mErr != nil {
					execErr = mErr
				} else {
					res = ToolCallResult{OutputJSON: outRaw, Summary: "queued background turn"}
				}
			}
		default:
			execErr = errorf(ErrorCodeUnavailable, "tool executor is unavailable")
		}

		s.mu.Lock()
		existing := s.workers[callID]
		cancelled := w.cancelled || (existing != nil && existing.cancelled)
		if existing == w {
			delete(s.workers, callID)
		}
		if len(s.workers) == 0 {
			s.workRunning = false
			s.activeTool = ""
		}
		closed := s.closed
		currentGen := s.liveGenerationID
		live := s.liveSession
		s.mu.Unlock()

		if cancelled || closed {
			return
		}

		if res.ApprovalRequired {
			s.emitWorkerStatus(runCtx, callID, gen, toolName, WorkerStateAwaitingApproval, cmp.Or(res.Summary, "approval card required"))
			if live != nil {
				_ = live.SendToolResult(runCtx, &multimodal.ToolResponse{
					CallID:       callID,
					GenerationID: gen,
					ToolName:     toolName,
					Error:        "approval_required",
					Stale:        gen != currentGen,
				})
			}
			return
		}

		stale := gen != currentGen
		toolResp := &multimodal.ToolResponse{
			CallID:       callID,
			GenerationID: gen,
			ToolName:     toolName,
			OutputJSON:   res.OutputJSON,
			Error:        res.Error,
			Stale:        stale,
		}
		if execErr != nil {
			toolResp.Error = execErr.Error()
			s.emitWorkerStatus(runCtx, callID, gen, toolName, WorkerStateFailed, execErr.Error())
		} else {
			s.emitWorkerStatus(runCtx, callID, gen, toolName, WorkerStateCompleted, res.Summary)
		}

		if live != nil {
			_ = live.SendToolResult(runCtx, toolResp)
		}
	}()
}

func (s *TalkSession) accountUsageDelta(ctx context.Context, delta *multimodal.UsageDeltaEvent) error {
	if delta == nil {
		return nil
	}
	inputTokens := max(delta.InputTokens, 0)
	outputTokens := max(delta.OutputTokens, 0)
	audioSeconds := max(delta.AudioSeconds, 0)
	ttsChars := max(delta.TTSCharacters, 0)
	visionFrames := max(delta.VisionFrames, 0)
	if s.adapter == multimodal.AdapterCascade {
		inputTokens = 0
		outputTokens = 0
		if audioSeconds == 0 && ttsChars == 0 && visionFrames == 0 {
			return nil
		}
	}
	maxMicros := int64(math.Round(s.realtimeCfg.MaxSessionUSD * 1_000_000))
	if s.usageLedger == nil {
		return nil
	}

	s.mu.Lock()
	s.usageSeq++
	seq := s.usageSeq
	modelDefID := cmp.Or(strings.TrimSpace(s.modelDefID), "realtime-multimodal")
	sessionID := s.sessionID
	s.mu.Unlock()

	invID := fmt.Sprintf("talk:%s:%d", s.id, seq)
	res, err := s.usageLedger.Reserve(ctx, &usage.ReserveRequest{
		InvocationID:             invID,
		Attempt:                  1,
		ModelDefinitionID:        modelDefID,
		AgentID:                  s.agentID,
		PrincipalID:              s.ownerID,
		PrincipalClass:           "owner",
		BudgetPool:               usage.PoolTalk,
		ScopeKey:                 "talk_session:" + sessionID,
		SessionID:                sessionID,
		KnownInputTokens:         inputTokens,
		RequestedMaxOutputTokens: outputTokens,
		EstimatedAudioSeconds:    audioSeconds,
		EstimatedTTSChars:        ttsChars,
		EstimatedVisionFrames:    visionFrames,
	})
	if err != nil {
		if fault.HasCode(err, usage.ErrorCodeBudgetExceeded) ||
			fault.HasCode(err, usage.ErrorCodePoolBudgetExceeded) ||
			fault.HasCode(err, usage.ErrorCodeScopeBudgetExceeded) ||
			maxMicros > 0 {
			s.terminateSession(ctx, TerminateReasonBudgetExceeded, "session usage budget exceeded or unbillable")
			return errorf(ErrorCodeBudgetExceeded, "session usage budget exceeded")
		}
		return err
	}

	settlement, err := s.usageLedger.Settle(ctx, &usage.SettleRequest{
		ReservationID:           res.ID,
		ActualModelDefinitionID: modelDefID,
		Usage: usage.Usage{
			InputTokens:   inputTokens,
			OutputTokens:  outputTokens,
			AudioSeconds:  audioSeconds,
			TTSCharacters: ttsChars,
			VisionFrames:  visionFrames,
		},
	})
	if err != nil {
		_ = s.usageLedger.Release(ctx, res.ID)
		return err
	}

	if settlement != nil && maxMicros > 0 {
		s.mu.Lock()
		s.spentMicros += settlement.CostMicros
		spent := s.spentMicros
		s.mu.Unlock()
		if spent >= maxMicros {
			s.terminateSession(ctx, TerminateReasonBudgetExceeded, "realtime session spend cap reached")
			return errorf(ErrorCodeBudgetExceeded, "realtime session spend cap reached")
		}
	}
	return nil
}

func (s *TalkSession) terminateSession(ctx context.Context, reason, message string) {
	s.mu.Lock()
	if s.terminated {
		s.mu.Unlock()
		return
	}
	s.terminated = true
	s.mu.Unlock()

	s.triggerDetach()
	emitCtx := context.WithoutCancel(ctx)
	s.emitTerminated(emitCtx, reason, message)
	go s.Close(emitCtx, true)
}

func (s *TalkSession) emitWorkerStatus(ctx context.Context, callID string, gen uint64, toolName, state, summary string) {
	s.emitJSON(ctx, FrameTypeTalkWorkerStatus, WorkerStatusPayload{
		TalkID:       s.id,
		CallID:       callID,
		GenerationID: gen,
		ToolName:     toolName,
		State:        state,
		Summary:      summary,
	})
	switch state {
	case WorkerStateAwaitingApproval:
		s.emitAvatarState(ctx, AvatarStateAwaitingApproval, gen, toolName)
	case WorkerStateRunning:
		s.emitAvatarState(ctx, AvatarStateWorkingInBackground, gen, toolName)
	case WorkerStateFailed:
		s.emitAvatarState(ctx, AvatarStateError, gen, toolName)
	}
}

func (s *TalkSession) emitTerminated(ctx context.Context, reason, message string) {
	s.emitJSON(ctx, FrameTypeTalkTerminated, TerminatedPayload{
		TalkID:  s.id,
		Reason:  reason,
		Message: message,
	})
}
