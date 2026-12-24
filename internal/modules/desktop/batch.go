package desktop

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync/atomic"
	"time"

	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	MaxBatchSteps      = 5
	maxStepText        = 1024
	maxStepCombo       = 64
	postBatchIOTimeout = 2 * time.Second
)

type batchCancelEntry struct {
	cancel context.CancelFunc
	reason *atomic.Value
}

type BatchStep struct {
	ActionKind   string `json:"action_kind"`
	NodeRefID    string `json:"node_ref_id,omitempty"`
	Text         string `json:"text,omitempty"`
	KeyCombo     string `json:"key_combo,omitempty"`
	ScrollDeltaX int    `json:"scroll_delta_x,omitempty"`
	ScrollDeltaY int    `json:"scroll_delta_y,omitempty"`
}

type ActBatchRequest struct {
	SessionID            string
	EffectIntentID       string
	ExpectedAppID        string
	ExpectedSnapshotHash string
	Steps                []BatchStep
}

type ActBatchResult struct {
	SessionID        string `json:"session_id"`
	ExecutedCount    int    `json:"executed_count"`
	HaltedReason     string `json:"halted_reason"`
	AXDiff           AXDiff `json:"ax_diff"`
	PostSnapshotHash string `json:"post_snapshot_hash"`
}

func validateBatchStep(step *BatchStep) error {
	if step == nil {
		return Errorf(ErrorCodeInvalidArgument, "batch step must not be nil")
	}
	kind := strings.ToLower(strings.TrimSpace(step.ActionKind))
	switch kind {
	case "focus", "click", "type", "scroll", "key":
	default:
		return Errorf(ErrorCodeInvalidArgument, "unsupported batch action_kind %q", step.ActionKind)
	}
	if len(step.Text) > maxStepText {
		return Errorf(ErrorCodeInvalidArgument, "batch step text exceeds max length")
	}
	if len(step.KeyCombo) > maxStepCombo {
		return Errorf(ErrorCodeInvalidArgument, "batch step key_combo exceeds max length")
	}
	if step.ScrollDeltaX < -2000 || step.ScrollDeltaX > 2000 || step.ScrollDeltaY < -2000 || step.ScrollDeltaY > 2000 {
		return Errorf(ErrorCodeInvalidArgument, "batch step scroll delta out of bounds")
	}
	return nil
}

func isValidSnapshotHash(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) != 16 {
		return false
	}
	_, err := hex.DecodeString(trimmed)
	return err == nil
}

func (s *Service) validateStepAgainstSnapshot(step *BatchStep, snap *AccessibilitySnapshot, screen secret.Screen) (ActionRequest, error) {
	req := ActionRequest{
		ActionKind:   strings.ToLower(strings.TrimSpace(step.ActionKind)),
		NodeRefID:    strings.TrimSpace(step.NodeRefID),
		Text:         step.Text,
		KeyCombo:     strings.TrimSpace(step.KeyCombo),
		ScrollDeltaX: step.ScrollDeltaX,
		ScrollDeltaY: step.ScrollDeltaY,
	}
	if req.ActionKind == "type" || req.ActionKind == "key" {
		if snap.FocusedRefID != "" {
			if focused, focusedOK := findA11yNode(snap.Nodes, snap.FocusedRefID); focusedOK && focused.PasswordField {
				return ActionRequest{}, Errorf(ErrorCodeSecretInPlaintext, "focused element is a password field")
			}
		}
	}
	if req.ActionKind == "type" {
		if _, matched := secret.MatchSensitive(req.Text, screen); matched {
			return ActionRequest{}, Errorf(ErrorCodeSecretInPlaintext, "plaintext secret detected in batch type step; use desktop.type-secret")
		}
		if matchesSensitiveApp(snap.FocusedAppID) || matchesSensitiveApp(snap.FocusedWindow) {
			return ActionRequest{}, Errorf(ErrorCodeCommitStepRequired, "typing into sensitive application requires desktop.commit")
		}
		if req.NodeRefID == "" {
			return ActionRequest{}, Errorf(ErrorCodeCommitStepRequired, "batch type step requires verified non-password node_ref_id")
		}
		node, ok := findA11yNode(snap.Nodes, req.NodeRefID)
		if !ok {
			return ActionRequest{}, Errorf(ErrorCodeCommitStepRequired, "batch type target node_ref_id unresolved")
		}
		if node.PasswordField {
			return ActionRequest{}, Errorf(ErrorCodeSecretInPlaintext, "batch type step cannot target password field")
		}
		if !node.Editable {
			return ActionRequest{}, Errorf(ErrorCodeCommitStepRequired, "batch type target node is not editable")
		}
		if matchesSensitiveApp(node.AppID) || matchesSensitiveApp(node.WindowTitle) {
			return ActionRequest{}, Errorf(ErrorCodeCommitStepRequired, "typing into sensitive application requires desktop.commit")
		}
	}
	classification := s.classifier.Classify(&req, snap)
	if classification.IsCommitStep {
		return ActionRequest{}, Errorf(ErrorCodeCommitStepRequired, "%s (%s)", classification.Summary, classification.ReasonCode)
	}
	return req, nil
}

func (s *Service) registerBatchCancel(sessionID string, cancel context.CancelFunc, reason *atomic.Value) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextBatchID++
	id := s.nextBatchID
	if s.batchCancels[sessionID] == nil {
		s.batchCancels[sessionID] = make(map[uint64]batchCancelEntry)
	}
	s.batchCancels[sessionID][id] = batchCancelEntry{cancel: cancel, reason: reason}
	return id
}

func (s *Service) unregisterBatchCancel(sessionID string, id uint64) {
	s.mu.Lock()
	if m := s.batchCancels[sessionID]; m != nil {
		delete(m, id)
		if len(m) == 0 {
			delete(s.batchCancels, sessionID)
		}
	}
	s.mu.Unlock()
}

func (s *Service) CancelActiveBatches(sessionID string) int {
	return s.cancelActiveBatches(sessionID, "barge_in")
}

func (s *Service) cancelActiveBatches(sessionID, reason string) int {
	if s == nil || strings.TrimSpace(sessionID) == "" {
		return 0
	}
	var entries []batchCancelEntry
	var ownerID string
	s.mu.Lock()
	if sess := s.sessions[sessionID]; sess != nil {
		ownerID = sess.rec.OwnerID
	}
	if m := s.batchCancels[sessionID]; len(m) > 0 {
		for _, entry := range m {
			entries = append(entries, entry)
		}
		delete(s.batchCancels, sessionID)
	}
	s.mu.Unlock()
	for _, entry := range entries {
		if entry.reason != nil {
			entry.reason.CompareAndSwap("", reason)
		}
		if entry.cancel != nil {
			entry.cancel()
		}
	}
	if len(entries) > 0 && reason == "barge_in" && s.hub != nil && ownerID != "" {
		if payload, err := json.Marshal(struct {
			SessionID string `json:"session_id"`
			Reason    string `json:"reason"`
		}{
			SessionID: sessionID,
			Reason:    reason,
		}); err == nil {
			s.hub.Publish(ownerID, &turn.HubFrame{
				Stream:    turn.HubStreamDesktop,
				Type:      "astral.barge_in.aborted",
				SessionID: sessionID,
				Payload:   payload,
			})
		}
	}
	return len(entries)
}

func (s *Service) CancelActiveBatchesForTalk(talkSessionID, convSessionID string) int {
	if s == nil {
		return 0
	}
	talkID := strings.TrimSpace(talkSessionID)
	convID := strings.TrimSpace(convSessionID)
	var sessionIDs []string
	s.mu.Lock()
	for id, sess := range s.sessions {
		if (talkID != "" && sess.rec.TalkSessionID == talkID) ||
			(convID != "" && sess.rec.ConversationSessionID == convID) {
			sessionIDs = append(sessionIDs, id)
		}
	}
	s.mu.Unlock()
	total := 0
	for _, id := range sessionIDs {
		total += s.cancelActiveBatches(id, "barge_in")
	}
	return total
}

func (s *Service) effectiveActionsPerMinute(mode SessionMode) int {
	configured := s.cfg.Safety.MaxActionsPerMinute
	if configured < MinActionsPerMinute {
		configured = 20
	}
	if mode != ModeCopilot && configured > MaxNonCopilotActionsPerMinute {
		return MaxNonCopilotActionsPerMinute
	}
	return configured
}

func batchSignature(appID string, steps []BatchStep, diffHash string) string {
	var b strings.Builder
	b.WriteString("act_batch:")
	b.WriteString(appID)
	for i := range steps {
		b.WriteByte('|')
		b.WriteString(strings.ToLower(strings.TrimSpace(steps[i].ActionKind)))
		b.WriteByte(':')
		b.WriteString(strings.TrimSpace(steps[i].NodeRefID))
	}
	if diffHash != "" {
		b.WriteByte('|')
		b.WriteString(diffHash)
	}
	return b.String()
}

func (s *Service) ActBatch(ctx context.Context, req *ActBatchRequest) (ActBatchResult, error) {
	if s == nil || req == nil {
		return ActBatchResult{}, Errorf(ErrorCodeInvalidArgument, "act-batch request must not be nil")
	}
	if strings.TrimSpace(req.SessionID) == "" || strings.TrimSpace(req.ExpectedAppID) == "" {
		return ActBatchResult{}, Errorf(ErrorCodeInvalidArgument, "session_id and expected_app_id are required")
	}
	expectedHash := strings.TrimSpace(req.ExpectedSnapshotHash)
	if !isValidSnapshotHash(expectedHash) {
		return ActBatchResult{}, Errorf(ErrorCodeInvalidArgument, "expected_snapshot_hash must be a 16-character hex digest")
	}
	maxStepsAllowed := s.cfg.Astral.MaxBatchSteps
	if maxStepsAllowed < 1 || maxStepsAllowed > MaxBatchSteps {
		maxStepsAllowed = MaxBatchSteps
	}
	if len(req.Steps) < 1 || len(req.Steps) > maxStepsAllowed {
		return ActBatchResult{}, Errorf(ErrorCodeInvalidArgument, "steps must contain between 1 and %d items", maxStepsAllowed)
	}
	for i := range req.Steps {
		if err := validateBatchStep(&req.Steps[i]); err != nil {
			return ActBatchResult{}, err
		}
	}

	var screen secret.Screen
	if s.secretSource != nil {
		snap, err := s.secretSource.Snapshot(ctx)
		if err != nil {
			return ActBatchResult{}, Wrapf(ErrorCodeBackendFailed, err, "load secret screen")
		}
		screen = snap
	}

	s.mu.Lock()
	sess := s.sessions[req.SessionID]
	s.mu.Unlock()
	if sess == nil {
		return ActBatchResult{}, Errorf(ErrorCodeSessionNotFound, "desktop session not found")
	}

	sess.batchMu.Lock()
	defer sess.batchMu.Unlock()

	s.mu.Lock()
	sess = s.sessions[req.SessionID]
	if sess == nil {
		s.mu.Unlock()
		return ActBatchResult{}, Errorf(ErrorCodeSessionNotFound, "desktop session not found")
	}
	state := sess.rec.State
	target := sess.rec.TargetKind
	mode := sess.rec.Mode
	ownerID := sess.rec.OwnerID
	deviceID := sess.rec.DeviceID
	stepCount := sess.rec.StepCount
	maxSteps := sess.rec.MaxSteps
	s.mu.Unlock()

	switch state {
	case StateActive:
	case StateAbortedPanic:
		return ActBatchResult{}, Errorf(ErrorCodePanicAborted, "desktop session was panic aborted")
	case StatePausedOwner, StatePausedDoomLoop, StatePausedUnexpectedDialog:
		return ActBatchResult{}, Errorf(ErrorCodeSessionPaused, "desktop session is paused (%s)", state)
	default:
		return ActBatchResult{}, Errorf(ErrorCodeSessionNotFound, "desktop session is not active (%s)", state)
	}
	if mode == ModeGuide {
		return ActBatchResult{}, Errorf(ErrorCodeGuideModeReadOnly, "guide mode is read-only; switch to copilot mode to perform input actions")
	}
	if stepCount+len(req.Steps) > maxSteps {
		return ActBatchResult{}, Errorf(ErrorCodeStepLimitExceeded, "desktop batch exceeds remaining step budget (%d/%d)", stepCount, maxSteps)
	}
	if target == TargetNode {
		if _, _, err := s.verifyLiveNodeGates(ctx, ownerID, deviceID, req.ExpectedAppID, true); err != nil {
			return ActBatchResult{}, err
		}
	}

	initialSnap, err := sess.backend.Inspect(ctx, req.SessionID)
	if err != nil {
		return ActBatchResult{}, err
	}
	initialSnap = SanitizeAndBoundSnapshot(initialSnap, s.cfg.Perception.MaxA11yNodes, s.cfg.Perception.MaxA11yDepth, int(s.cfg.Perception.MaxA11yBytes))
	if err := s.checkUnexpectedDialogAndAllowlist(ctx, sess, initialSnap); err != nil {
		return ActBatchResult{}, err
	}
	if initialSnap.FocusedAppID != req.ExpectedAppID {
		return ActBatchResult{}, Errorf(ErrorCodeInvalidArgument, "focused app %q does not match expected_app_id %q", initialSnap.FocusedAppID, req.ExpectedAppID)
	}
	if SnapshotHash(initialSnap) != expectedHash {
		return ActBatchResult{}, Errorf(ErrorCodeInvalidArgument, "stale_state: accessibility snapshot hash mismatch")
	}

	preValidated := make([]ActionRequest, len(req.Steps))
	for i := range req.Steps {
		stepReq, vErr := s.validateStepAgainstSnapshot(&req.Steps[i], initialSnap, screen)
		if vErr != nil {
			return ActBatchResult{}, vErr
		}
		stepReq.SessionID = req.SessionID
		stepReq.EffectIntentID = req.EffectIntentID
		stepReq.TargetAppID = req.ExpectedAppID
		preValidated[i] = stepReq
	}

	if !s.rateLimiter.Reserve(req.SessionID, len(req.Steps), s.effectiveActionsPerMinute(mode)) {
		return ActBatchResult{}, Errorf(ErrorCodeRateLimited, "desktop action rate limit exceeded")
	}

	var cancelReason atomic.Value
	cancelReason.Store("")
	batchCtx, cancel := context.WithCancel(ctx)
	cancelID := s.registerBatchCancel(req.SessionID, cancel, &cancelReason)
	defer func() {
		s.unregisterBatchCancel(req.SessionID, cancelID)
		cancel()
	}()

	preCap, preArtID, capErr := s.captureAndStore(batchCtx, sess)
	if capErr != nil {
		return ActBatchResult{}, capErr
	}
	preHash := hashOf(preCap)

	executed := 0
	haltedReason := ""
	currentSnap := initialSnap
	prevStepHash := SnapshotHash(initialSnap)

	resolveCancelReason := func() string {
		if r, _ := cancelReason.Load().(string); r != "" {
			return r
		}
		return "barge_in"
	}

	auditCtx, auditCancel := context.WithTimeout(context.WithoutCancel(ctx), postBatchIOTimeout)
	defer auditCancel()

	for i := range preValidated {
		s.mu.Lock()
		curSess := s.sessions[req.SessionID]
		var curState SessionState
		var curMode SessionMode
		if curSess != nil {
			curState = curSess.rec.State
			curMode = curSess.rec.Mode
		}
		s.mu.Unlock()
		if curSess == nil || curState == StateAbortedPanic {
			haltedReason = "physical_override"
			break
		}
		if curState != StateActive {
			haltedReason = "paused"
			break
		}
		if curMode == ModeGuide {
			haltedReason = "mode_deescalated"
			break
		}
		if batchCtx.Err() != nil {
			haltedReason = resolveCancelReason()
			break
		}

		stepReq := preValidated[i]
		if i > 0 {
			freshSnap, snapErr := sess.backend.Inspect(batchCtx, req.SessionID)
			if snapErr != nil {
				if batchCtx.Err() != nil {
					haltedReason = resolveCancelReason()
				} else {
					haltedReason = "inspect_failed"
				}
				break
			}
			freshSnap = SanitizeAndBoundSnapshot(freshSnap, s.cfg.Perception.MaxA11yNodes, s.cfg.Perception.MaxA11yDepth, int(s.cfg.Perception.MaxA11yBytes))
			currentSnap = freshSnap
			prevStepHash = SnapshotHash(freshSnap)
			if freshSnap.UnexpectedModal {
				_, _ = s.transitionPause(auditCtx, "", req.SessionID, StatePausedUnexpectedDialog, "unexpected_modal")
				haltedReason = "unexpected_modal"
				break
			}
			if freshSnap.FocusedAppID != req.ExpectedAppID || s.checkFocusedAppPolicy(sess, freshSnap) != nil {
				haltedReason = "stale_state"
				break
			}
			if _, reErr := s.validateStepAgainstSnapshot(&req.Steps[i], freshSnap, screen); reErr != nil {
				haltedReason = "commit_step_detected"
				break
			}
		}

		stepStart := time.Now()
		stepSnap := currentSnap
		stepLoc := BuildStepLocator(stepReq.ActionKind, &stepReq, stepSnap, false, "")
		stepLocator := marshalStepLocator(&stepLoc)
		if execErr := sess.backend.PerformAction(batchCtx, &stepReq); execErr != nil {
			if batchCtx.Err() != nil {
				haltedReason = resolveCancelReason()
			} else {
				haltedReason = faultCode(execErr)
			}
			s.recordStepWithLocator(auditCtx, sess, OpActBatch, stepReq.ActionKind, focusedApp(stepSnap, &stepReq), redactedTargetSummary(&stepReq), stepLocator, commitClassForStep(stepReq.ActionKind), req.EffectIntentID, "", preArtID, "", prevStepHash, "", OutcomeAborted, haltedReason, time.Since(stepStart))
			break
		}

		executed++
		postStepHash := prevStepHash
		if i == len(preValidated)-1 {
			if afterSnap, afterErr := sess.backend.Inspect(auditCtx, req.SessionID); afterErr == nil && afterSnap != nil {
				afterSnap = SanitizeAndBoundSnapshot(afterSnap, s.cfg.Perception.MaxA11yNodes, s.cfg.Perception.MaxA11yDepth, int(s.cfg.Perception.MaxA11yBytes))
				currentSnap = afterSnap
				postStepHash = SnapshotHash(afterSnap)
			}
		}
		s.recordStepWithLocator(auditCtx, sess, OpActBatch, stepReq.ActionKind, focusedApp(stepSnap, &stepReq), redactedTargetSummary(&stepReq), stepLocator, commitClassForStep(stepReq.ActionKind), req.EffectIntentID, "", preArtID, "", prevStepHash, postStepHash, OutcomeSucceeded, "", time.Since(stepStart))
		prevStepHash = postStepHash
	}

	skipPostIO := haltedReason == "physical_override" || haltedReason == "stopped"
	if !skipPostIO && executed < len(preValidated) {
		if finalSnap, snapErr := sess.backend.Inspect(auditCtx, req.SessionID); snapErr == nil && finalSnap != nil {
			finalSnap = SanitizeAndBoundSnapshot(finalSnap, s.cfg.Perception.MaxA11yNodes, s.cfg.Perception.MaxA11yDepth, int(s.cfg.Perception.MaxA11yBytes))
			currentSnap = finalSnap
		}
	}

	axDiff, _, diffErr := ComputeAXDiff(initialSnap, currentSnap)
	if diffErr != nil {
		axDiff = AXDiff{
			FocusedAppID: currentSnap.FocusedAppID,
			CurrHash:     SnapshotHash(currentSnap),
		}
	}

	if !skipPostIO && executed > 0 {
		postCap, _, postCapErr := s.captureAndStore(auditCtx, sess)
		postHash := ""
		if postCapErr == nil {
			postHash = hashOf(postCap)
		}
		actionSig := batchSignature(req.ExpectedAppID, req.Steps[:executed], axDiff.CurrHash)
		if tripped, reason := s.doomDetector.RecordAndCheck(req.SessionID, actionSig, preHash, postHash); tripped {
			s.telemetry.recordDoomLoop(auditCtx)
			_, _ = s.transitionPause(auditCtx, "", req.SessionID, StatePausedDoomLoop, reason)
			if haltedReason == "" {
				haltedReason = "doom_loop"
			}
		}
	}

	return ActBatchResult{
		SessionID:        req.SessionID,
		ExecutedCount:    executed,
		HaltedReason:     haltedReason,
		AXDiff:           axDiff,
		PostSnapshotHash: SnapshotHash(currentSnap),
	}, nil
}

func commitClassForStep(actionKind string) CommitClass {
	if actionKind == "type" {
		return CommitClassType
	}
	return CommitClassNavigate
}
