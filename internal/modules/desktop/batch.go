package desktop

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	MaxBatchSteps = 5
	maxStepText   = 1024
	maxStepCombo  = 64
)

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

func (s *Service) validateStepAgainstSnapshot(step *BatchStep, snap *AccessibilitySnapshot, screen secret.Screen) (ActionRequest, error) {
	req := ActionRequest{
		ActionKind:   strings.ToLower(strings.TrimSpace(step.ActionKind)),
		NodeRefID:    strings.TrimSpace(step.NodeRefID),
		Text:         step.Text,
		KeyCombo:     strings.TrimSpace(step.KeyCombo),
		ScrollDeltaX: step.ScrollDeltaX,
		ScrollDeltaY: step.ScrollDeltaY,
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
		if snap.FocusedRefID != "" {
			if focused, focusedOK := findA11yNode(snap.Nodes, snap.FocusedRefID); focusedOK && focused.PasswordField {
				return ActionRequest{}, Errorf(ErrorCodeSecretInPlaintext, "focused element is a password field")
			}
		}
	}
	classification := s.classifier.Classify(&req, snap)
	if classification.IsCommitStep {
		return ActionRequest{}, Errorf(ErrorCodeCommitStepRequired, "%s (%s)", classification.Summary, classification.ReasonCode)
	}
	return req, nil
}

func (s *Service) registerBatchCancel(sessionID string, cancel context.CancelFunc) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextBatchID++
	id := s.nextBatchID
	if s.batchCancels[sessionID] == nil {
		s.batchCancels[sessionID] = make(map[uint64]context.CancelFunc)
	}
	s.batchCancels[sessionID][id] = cancel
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
	if s == nil || strings.TrimSpace(sessionID) == "" {
		return 0
	}
	var cancels []context.CancelFunc
	var ownerID string
	s.mu.Lock()
	if sess := s.sessions[sessionID]; sess != nil {
		ownerID = sess.rec.OwnerID
	}
	if m := s.batchCancels[sessionID]; len(m) > 0 {
		for _, fn := range m {
			cancels = append(cancels, fn)
		}
		delete(s.batchCancels, sessionID)
	}
	s.mu.Unlock()
	for _, fn := range cancels {
		fn()
	}
	if len(cancels) > 0 && s.hub != nil && ownerID != "" {
		if payload, err := json.Marshal(struct {
			SessionID string `json:"session_id"`
			Reason    string `json:"reason"`
		}{
			SessionID: sessionID,
			Reason:    "barge_in",
		}); err == nil {
			s.hub.Publish(ownerID, &turn.HubFrame{
				Stream:    turn.HubStreamDesktop,
				Type:      "astral.barge_in.aborted",
				SessionID: sessionID,
				Payload:   payload,
			})
		}
	}
	return len(cancels)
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
		total += s.CancelActiveBatches(id)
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

func (s *Service) ActBatch(ctx context.Context, req *ActBatchRequest) (ActBatchResult, error) {
	if s == nil || req == nil {
		return ActBatchResult{}, Errorf(ErrorCodeInvalidArgument, "act-batch request must not be nil")
	}
	if strings.TrimSpace(req.SessionID) == "" || strings.TrimSpace(req.ExpectedAppID) == "" {
		return ActBatchResult{}, Errorf(ErrorCodeInvalidArgument, "session_id and expected_app_id are required")
	}
	if len(req.Steps) < 1 || len(req.Steps) > MaxBatchSteps {
		return ActBatchResult{}, Errorf(ErrorCodeInvalidArgument, "steps must contain between 1 and %d items", MaxBatchSteps)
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
	allowedApps := slices.Clone(sess.allowedApps)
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
	if expectedHash := strings.TrimSpace(req.ExpectedSnapshotHash); expectedHash != "" {
		actualHash := SnapshotHash(initialSnap)
		if actualHash != expectedHash {
			return ActBatchResult{}, Errorf(ErrorCodeInvalidArgument, "stale_state: accessibility snapshot hash mismatch")
		}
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

	batchCtx, cancel := context.WithCancel(ctx)
	cancelID := s.registerBatchCancel(req.SessionID, cancel)
	defer func() {
		s.unregisterBatchCancel(req.SessionID, cancelID)
		cancel()
	}()

	preCap, preArtID, _ := s.captureAndStore(batchCtx, sess)
	preHash := hashOf(preCap)

	executed := 0
	haltedReason := ""
	currentSnap := initialSnap
	prevStepHash := SnapshotHash(initialSnap)

	for i := range preValidated {
		if batchCtx.Err() != nil {
			haltedReason = "barge_in"
			break
		}
		s.mu.Lock()
		curSess := s.sessions[req.SessionID]
		var curState SessionState
		if curSess != nil {
			curState = curSess.rec.State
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

		stepReq := preValidated[i]
		if i > 0 {
			freshSnap, snapErr := sess.backend.Inspect(batchCtx, req.SessionID)
			if snapErr != nil {
				if batchCtx.Err() != nil {
					haltedReason = "barge_in"
				} else {
					haltedReason = "inspect_failed"
				}
				break
			}
			freshSnap = SanitizeAndBoundSnapshot(freshSnap, s.cfg.Perception.MaxA11yNodes, s.cfg.Perception.MaxA11yDepth, int(s.cfg.Perception.MaxA11yBytes))
			currentSnap = freshSnap
			if freshSnap.UnexpectedModal {
				_, _ = s.transitionPause(ctx, "", req.SessionID, StatePausedUnexpectedDialog, "unexpected_modal")
				haltedReason = "unexpected_modal"
				break
			}
			if freshSnap.FocusedAppID != req.ExpectedAppID || (target == TargetNode && freshSnap.FocusedAppID != "" && !slices.Contains(allowedApps, freshSnap.FocusedAppID)) {
				haltedReason = "stale_state"
				break
			}
			if _, reErr := s.validateStepAgainstSnapshot(&req.Steps[i], freshSnap, screen); reErr != nil {
				haltedReason = "commit_step_detected"
				break
			}
		}

		stepStart := time.Now()
		if execErr := sess.backend.PerformAction(batchCtx, &stepReq); execErr != nil {
			if batchCtx.Err() != nil {
				haltedReason = "barge_in"
			} else {
				haltedReason = faultCode(execErr)
			}
			s.recordStep(ctx, sess, OpActBatch, stepReq.ActionKind, focusedApp(currentSnap, &stepReq), redactedTargetSummary(&stepReq), commitClassForStep(stepReq.ActionKind), req.EffectIntentID, "", preArtID, "", prevStepHash, "", OutcomeAborted, haltedReason, time.Since(stepStart))
			break
		}

		executed++
		s.recordStep(ctx, sess, OpActBatch, stepReq.ActionKind, focusedApp(currentSnap, &stepReq), redactedTargetSummary(&stepReq), commitClassForStep(stepReq.ActionKind), req.EffectIntentID, "", preArtID, "", prevStepHash, "", OutcomeSucceeded, "", time.Since(stepStart))
	}

	finalSnap, snapErr := sess.backend.Inspect(context.WithoutCancel(ctx), req.SessionID)
	if snapErr == nil && finalSnap != nil {
		finalSnap = SanitizeAndBoundSnapshot(finalSnap, s.cfg.Perception.MaxA11yNodes, s.cfg.Perception.MaxA11yDepth, int(s.cfg.Perception.MaxA11yBytes))
		currentSnap = finalSnap
	}
	postCap, _, _ := s.captureAndStore(context.WithoutCancel(ctx), sess)
	postHash := hashOf(postCap)
	if executed > 0 {
		actionSig := "act_batch:" + req.ExpectedAppID
		if tripped, reason := s.doomDetector.RecordAndCheck(req.SessionID, actionSig, preHash, postHash); tripped {
			_, _ = s.transitionPause(context.WithoutCancel(ctx), "", req.SessionID, StatePausedDoomLoop, reason)
			if haltedReason == "" {
				haltedReason = "doom_loop"
			}
		}
	}

	axDiff, _, _ := ComputeAXDiff(initialSnap, currentSnap)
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
