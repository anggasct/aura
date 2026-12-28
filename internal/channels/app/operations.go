package appchannel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/security"
	turnops "github.com/anggasct/aura/internal/platform/turn/ops"
)

type operationPreviewPayload struct {
	Input     json.RawMessage `json:"input,omitempty"`
	SessionID string          `json:"session_id,omitempty"`
}

type operationChallengePayload struct {
	RequestDigest string `json:"request_digest"`
	PreviewDigest string `json:"preview_digest"`
	PayloadSHA256 string `json:"payload_sha256,omitempty"`
}

type operationExecutePayload struct {
	Input         json.RawMessage              `json:"input,omitempty"`
	SessionID     string                       `json:"session_id,omitempty"`
	PreviewDigest string                       `json:"preview_digest,omitempty"`
	UnlockProof   *durable.ApprovalUnlockProof `json:"unlock_proof,omitempty"`
}

type operationChallengeResponse struct {
	*appdevice.OperationChallenge
	WebAuthnOptions *configcontrol.WebAuthnRequestOptions `json:"webauthn_options,omitempty"`
}

type operationPreviewView struct {
	OperationID     string                                `json:"operation_id"`
	RequestDigest   string                                `json:"request_digest"`
	PreviewDigest   string                                `json:"preview_digest"`
	Lines           []string                              `json:"lines"`
	Empty           bool                                  `json:"empty"`
	UnlockRequired  bool                                  `json:"unlock_required"`
	Risk            operation.Risk                        `json:"risk"`
	Summary         string                                `json:"summary"`
	Input           json.RawMessage                       `json:"input"`
	UnlockChallenge *operationChallengeResponse           `json:"unlock_challenge,omitempty"`
	WebAuthnOptions *configcontrol.WebAuthnRequestOptions `json:"webauthn_options,omitempty"`
}

type operationResultView struct {
	Kind            string          `json:"kind"`
	OperationID     string          `json:"operation_id"`
	Data            json.RawMessage `json:"data"`
	Lines           []string        `json:"lines"`
	UntrustedOutput bool            `json:"untrusted_output"`
	RequestDigest   string          `json:"request_digest"`
	Performed       bool            `json:"performed"`
}

func (h *Handler) routeOperations(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, tail string) {
	if strings.HasSuffix(tail, "/challenge") {
		opID := strings.TrimSuffix(tail, "/challenge")
		if opID == projectApproveStationFolderOp || isCustomSafetyChallengeOp(opID) {
			if !requireCap(w, dev, appdevice.CapabilityApprovals) {
				return
			}
			h.handleOperationChallenge(w, r, dev, opID)
			return
		}
	}
	if opID, ok := strings.CutSuffix(tail, "/challenge"); ok && isAppsDirectChallengeOp(opID) {
		if !requireOwnerConfigAdmin(w, dev) || !requireCap(w, dev, appdevice.CapabilityApprovals) {
			return
		}
		h.handleOperationChallenge(w, r, dev, opID)
		return
	}
	switch tail {
	case homeUIActuateOp + "/challenge":
		if !requireOwnerSmartHome(w, dev, appdevice.CapabilityApprovals) {
			return
		}
		h.handleOperationChallenge(w, r, dev, homeUIActuateOp)
		return
	case homeDevicesAllowOp + "/challenge":
		if !requireOwnerSmartHome(w, dev, appdevice.CapabilityConfigAdmin) {
			return
		}
		h.handleOperationChallenge(w, r, dev, homeDevicesAllowOp)
		return
	case homeConnectOp + "/challenge":
		if !requireOwnerSmartHome(w, dev, appdevice.CapabilityConfigAdmin) {
			return
		}
		h.handleOperationChallenge(w, r, dev, homeConnectOp)
		return
	case homeDisconnectOp + "/challenge":
		if !requireOwnerSmartHome(w, dev, appdevice.CapabilityConfigAdmin) {
			return
		}
		h.handleOperationChallenge(w, r, dev, homeDisconnectOp)
		return
	}
	if h.operations == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "operations are unavailable")
		return
	}
	switch {
	case strings.HasSuffix(tail, "/preview"):
		h.handleOperationPreview(w, r, dev, strings.TrimSuffix(tail, "/preview"))
	case strings.HasSuffix(tail, "/challenge"):
		if !requireCap(w, dev, appdevice.CapabilityApprovals) {
			return
		}
		h.handleOperationChallenge(w, r, dev, strings.TrimSuffix(tail, "/challenge"))
	case tail != "" && !strings.Contains(tail, "/"):
		h.handleOperationExecute(w, r, dev, tail)
	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "operation endpoint not found")
	}
}

func (h *Handler) operationCallerFor(ctx context.Context, dev *appdevice.Device, sessionID string) (*operation.Caller, error) {
	caller := &operation.Caller{
		Surface:     operation.SurfaceChat,
		PrincipalID: dev.OwnerID,
		Class:       principal.ClassOwner,
		Channel:     CommandChannel,
		DeviceName:  dev.Name,
		Direct:      true,
	}
	if h.personas != nil {
		caller.AgentID = h.personas.DefaultAgentID()
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return caller, nil
	}
	if h.sessions == nil {
		return nil, fault.New(ErrorCodeUnavailable, "session store is unavailable")
	}
	sess, err := h.sessions.Get(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if sess.OwnerID != dev.OwnerID {
		return nil, fault.New(ErrorCodeForbidden, "session access denied")
	}
	caller.SessionID, caller.AgentID = sess.ID, sess.AgentID
	return caller, nil
}

func (h *Handler) handleOperationPreview(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, operationID string) {
	var body operationPreviewPayload
	if !decodeJSONBody(w, r, &body) {
		return
	}
	ctx := r.Context()
	descriptor, err := h.operations.Operation(operationID)
	if err != nil {
		writeOperationError(w, err)
		return
	}
	caller, err := h.operationCallerFor(ctx, dev, body.SessionID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	preview, err := h.operations.Preview(ctx, caller, operationID, body.Input)
	if err != nil {
		if h.tryWriteScheduleChanged(w, r, dev, operationID, body.Input, err) {
			return
		}
		writeOperationError(w, err)
		return
	}
	view, err := h.previewView(ctx, dev, descriptor, &preview)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (h *Handler) previewView(ctx context.Context, dev *appdevice.Device, descriptor *operation.Descriptor, preview *operation.ChatPreview) (operationPreviewView, error) {
	view := operationPreviewView{
		OperationID:    preview.OperationID,
		RequestDigest:  preview.RequestDigest,
		PreviewDigest:  preview.PreviewDigest,
		Lines:          preview.Lines,
		Empty:          preview.Empty && !preview.Direct,
		UnlockRequired: preview.UnlockRequired,
		Risk:           descriptor.Risk,
		Summary:        descriptor.Summary,
		Input:          preview.Input,
	}
	if view.Lines == nil {
		view.Lines = []string{}
	}
	if !preview.UnlockRequired || !dev.HasCapability(appdevice.CapabilityApprovals) || h.store == nil || !isHexDigest(preview.PreviewDigest) {
		return view, nil
	}
	challenge, err := h.store.IssueOperationChallenge(ctx, preview.OperationID, dev.ID, preview.RequestDigest, preview.PreviewDigest)
	if err != nil {
		return operationPreviewView{}, err
	}
	var webAuthnOpts *configcontrol.WebAuthnRequestOptions
	if msg, msgErr := appdevice.BuildOperationUnlockMessage(preview.OperationID, dev.ID, preview.RequestDigest, preview.PreviewDigest, challenge.Nonce); msgErr == nil {
		webAuthnOpts = h.buildUnlockWebAuthnOptions(ctx, dev, msg)
	}
	view.UnlockChallenge = &operationChallengeResponse{
		OperationChallenge: challenge,
		WebAuthnOptions:    webAuthnOpts,
	}
	view.WebAuthnOptions = webAuthnOpts
	return view, nil
}

func isHexDigest(value string) bool {
	if len(value) != 64 {
		return false
	}
	for i := range len(value) {
		c := value[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func (h *Handler) handleOperationChallenge(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, operationID string) {
	var body operationChallengePayload
	if !decodeJSONBody(w, r, &body) {
		return
	}
	switch {
	case operationID == projectApproveStationFolderOp || isCustomSafetyChallengeOp(operationID):
		if !requireOwnerProjectAccess(w, dev, appdevice.CapabilityApprovals) {
			return
		}
	case isAppsDirectChallengeOp(operationID):
		if !requireOwnerConfigAdmin(w, dev) || !requireCap(w, dev, appdevice.CapabilityApprovals) {
			return
		}
	case operationID == homeUIActuateOp || operationID == homeDevicesAllowOp || operationID == homeConnectOp || operationID == homeDisconnectOp:
	default:
		descriptor, err := h.operations.Operation(operationID)
		if err != nil {
			writeOperationError(w, err)
			return
		}
		if !descriptor.RequiresOwnerUnlock() {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "operation does not need a hardware unlock")
			return
		}
	}
	if h.store == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "device store is unavailable")
		return
	}
	if sha := strings.TrimSpace(body.PayloadSHA256); sha != "" {
		if strings.TrimSpace(body.RequestDigest) == "" {
			body.RequestDigest = sha
		}
		if strings.TrimSpace(body.PreviewDigest) == "" {
			body.PreviewDigest = sha
		}
	}
	if !isHexDigest(body.RequestDigest) || !isHexDigest(body.PreviewDigest) {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "request_digest and preview_digest must be 64 hex chars")
		return
	}
	challenge, err := h.store.IssueOperationChallenge(r.Context(), operationID, dev.ID, body.RequestDigest, body.PreviewDigest)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	resp := operationChallengeResponse{OperationChallenge: challenge}
	if msg, msgErr := appdevice.BuildOperationUnlockMessage(operationID, dev.ID, body.RequestDigest, body.PreviewDigest, challenge.Nonce); msgErr == nil {
		resp.WebAuthnOptions = h.buildUnlockWebAuthnOptions(r.Context(), dev, msg)
	}
	writeJSON(w, http.StatusOK, resp)
}

func isReadOnlyRewindInvocation(operationID string, rawInput json.RawMessage) bool {
	if operationID != "sessions.rewind" {
		return false
	}
	trimmed := bytes.TrimSpace(rawInput)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return true
	}
	var in struct {
		Target string `json:"target"`
		DryRun bool   `json:"dry_run"`
	}
	if err := json.Unmarshal(trimmed, &in); err != nil {
		return false
	}
	return strings.TrimSpace(in.Target) == "" || in.DryRun
}

func validateSecurityOperationPolicy(w http.ResponseWriter, dev *appdevice.Device, operationID string, rawInput json.RawMessage, now time.Time, loc *time.Location) bool {
	if operationID == "security.approval" {
		var in struct {
			Mode string `json:"mode"`
			TTL  string `json:"ttl"`
		}
		if err := json.Unmarshal(rawInput, &in); err != nil {
			return true
		}
		if !strings.EqualFold(strings.TrimSpace(in.Mode), string(security.ApprovalModeBypass)) {
			return true
		}
		if dev == nil || !dev.HasCapability(appdevice.CapabilityConfigAdmin) {
			rawTTL := strings.TrimSpace(in.TTL)
			if rawTTL != "" {
				parsed, permanent, err := security.ParseApprovalExpiry(rawTTL, now, loc)
				if err != nil {
					writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, err.Error())
					return false
				}
				if permanent || parsed == nil || parsed.UTC().Sub(now.UTC()) > security.MaxNonAdminTTL {
					writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "devices without settings permission can set Don't ask for at most 1 hour")
					return false
				}
			}
		}
		return true
	}
	if operationID != "security.sandbox" {
		return true
	}
	var in struct {
		Mode string `json:"mode"`
		TTL  string `json:"ttl"`
	}
	if err := json.Unmarshal(rawInput, &in); err != nil {
		return true
	}
	if !strings.EqualFold(strings.TrimSpace(in.Mode), string(security.SandboxModeNone)) {
		return true
	}
	rawTTL := strings.TrimSpace(in.TTL)
	if rawTTL == "" {
		if dev != nil && dev.HasCapability(appdevice.CapabilityConfigAdmin) {
			return true
		}
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "permanent sandbox_mode=none requires config_admin capability or a bounded ttl")
		return false
	}
	parsed, err := time.ParseDuration(rawTTL)
	if err != nil {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "sandbox ttl must be a valid duration such as 15m, 30m, or 1h")
		return false
	}
	if err := security.ValidateBoundedSandboxTTL(parsed); err != nil {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, err.Error())
		return false
	}
	if (dev == nil || !dev.HasCapability(appdevice.CapabilityConfigAdmin)) && parsed > security.MaxNonAdminTTL {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "devices without settings permission can set full access for at most 1 hour")
		return false
	}
	return true
}

func (h *Handler) handleOperationExecute(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, operationID string) {
	var body operationExecutePayload
	if !decodeJSONBody(w, r, &body) {
		return
	}
	ctx := r.Context()
	descriptor, err := h.operations.Operation(operationID)
	if err != nil {
		writeOperationError(w, err)
		return
	}
	readOnlyRewind := isReadOnlyRewindInvocation(operationID, body.Input)
	unlock := descriptor.RequiresOwnerUnlock() && !readOnlyRewind
	if unlock {
		if !requireCap(w, dev, appdevice.CapabilityApprovals) {
			return
		}
		if body.UnlockProof == nil || strings.TrimSpace(body.PreviewDigest) == "" {
			writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofRequired, "this operation needs a hardware unlock proof")
			return
		}
	}
	caller, err := h.operationCallerFor(ctx, dev, body.SessionID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	previewDigest := strings.TrimSpace(body.PreviewDigest)
	if readOnlyRewind && previewDigest == "" {
		preview, prevErr := h.operations.Preview(ctx, caller, operationID, body.Input)
		if prevErr != nil {
			writeOperationError(w, prevErr)
			return
		}
		previewDigest = preview.PreviewDigest
	}
	confirmed, err := h.operations.Confirm(ctx, caller, operationID, body.Input, previewDigest)
	if err != nil {
		if fault.HasCode(err, operation.ErrorCodePreviewStale) {
			h.writePreviewStale(w, r, dev, descriptor, &confirmed)
			return
		}
		if h.tryWriteScheduleChanged(w, r, dev, operationID, body.Input, err) {
			return
		}
		writeOperationError(w, err)
		return
	}
	if !validateSecurityOperationPolicy(w, dev, operationID, confirmed.Input, h.clock().UTC(), h.ownerLocation()) {
		return
	}
	exec := &operation.ChatExecution{
		Caller:         *caller,
		OperationID:    operationID,
		Input:          confirmed.Input,
		IdempotencyKey: strings.TrimSpace(r.Header.Get("Idempotency-Key")),
	}
	if descriptor.RequiresOwnerUnlock() || descriptor.AppliesAfterPreview() {
		exec.Confirmed = &confirmed
	}
	if unlock {
		if h.store == nil {
			writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "device store is unavailable")
			return
		}
		if err := h.store.VerifyAndConsumeOperationUnlock(ctx, &appdevice.OperationUnlockRequest{
			OperationID:   operationID,
			DeviceID:      dev.ID,
			RequestDigest: confirmed.RequestDigest,
			PreviewDigest: confirmed.PreviewDigest,
			Proof:         body.UnlockProof,
		}); err != nil {
			h.logger.WarnContext(ctx, "app operation unlock refused", "component", "app", "operation", operationID, "device_id", dev.ID, "code", string(ErrorCodeUnlockProofInvalid))
			writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofInvalid, "unlock proof is invalid, expired, or already used")
			return
		}
	}
	if descriptor.LongRunning {
		h.startAsyncOperation(w, r, dev, exec, confirmed.RequestDigest)
		return
	}
	result, err := h.operations.Execute(ctx, exec)
	if err != nil {
		if h.tryWriteScheduleChanged(w, r, dev, operationID, body.Input, err) {
			return
		}
		writeOperationError(w, err)
		return
	}
	h.broadcastInboxChanged(ctx, dev.OwnerID)
	writeJSON(w, http.StatusOK, resultView(&result))
}

func resultView(result *operation.ChatResult) operationResultView {
	view := operationResultView{
		Kind:            "operation",
		OperationID:     result.OperationID,
		Data:            result.Data,
		Lines:           result.Lines,
		UntrustedOutput: result.UntrustedOutput,
		RequestDigest:   result.RequestDigest,
		Performed:       result.Performed,
	}
	if len(view.Data) == 0 {
		view.Data = json.RawMessage(`{}`)
	}
	if view.Lines == nil {
		view.Lines = []string{}
	}
	return view
}

func (h *Handler) writePreviewStale(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, descriptor *operation.Descriptor, fresh *operation.ChatPreview) {
	view, err := h.previewView(r.Context(), dev, descriptor, fresh)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	writeJSON(w, http.StatusConflict, struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		Preview operationPreviewView `json:"preview"`
	}{
		Error: struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}{Code: string(ErrorCodePreviewStale), Message: "the preview changed; review it again"},
		Preview: view,
	})
}

func (h *Handler) startAsyncOperation(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, exec *operation.ChatExecution, requestDigest string) {
	id, err := commandID(r.Header.Get("Idempotency-Key"), dev.ID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	ownerID, sessionID := dev.OwnerID, exec.Caller.SessionID
	execCopy := *exec
	accepted := commandResponse{
		Kind:          responseKindOperationAsync,
		CommandID:     id,
		SessionID:     sessionID,
		OperationID:   exec.OperationID,
		RequestDigest: requestDigest,
		Lines:         []string{},
	}
	progress := commandProgress{CommandID: accepted.CommandID, SessionID: accepted.SessionID, OperationID: accepted.OperationID}
	started := h.async.spawn(r.Context(), func(ctx context.Context) {
		final := accepted
		final.Kind = responseKindCommand
		progressCtx := operation.WithProgress(ctx, func(upd operation.ProgressUpdate) {
			update := progress
			update.Message = upd.Message
			h.publishCommandFrame(ownerID, sessionID, frameCommandProgress, update)
		})
		result, err := h.operations.Execute(progressCtx, &execCopy)
		if err != nil {
			final.Diagnostic = true
			final.Code = operationErrorCode(err)
			final.Lines = []string{operationErrorText(err)}
		} else {
			final.Lines = result.Lines
			final.Data = result.Data
			final.UntrustedOutput = result.UntrustedOutput
			final.RequestDigest = result.RequestDigest
		}
		h.publishCommandFrame(ownerID, sessionID, frameCommandResult, final)
	})
	if !started {
		writeAppError(w, http.StatusTooManyRequests, ErrorCodeRateLimited, "too many commands are running")
		return
	}
	writeJSON(w, http.StatusAccepted, accepted)
}

func hasErrorCodeInChain(err error, want string) bool {
	for cur := err; cur != nil; cur = errors.Unwrap(cur) {
		if code, ok := fault.CodeString(cur); ok && code == want {
			return true
		}
	}
	return false
}

func (h *Handler) tryWriteScheduleChanged(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, operationID string, rawInput json.RawMessage, err error) bool {
	if (operationID != "cron.update" && operationID != "automation.starts.set") || !hasErrorCodeInChain(err, string(ErrorCodeScheduleChanged)) {
		return false
	}
	var entry *AutomationDetailResponse
	if h.automations != nil && dev != nil && len(rawInput) > 0 {
		var in struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(rawInput, &in) == nil && strings.TrimSpace(in.ID) != "" {
			if current, getErr := h.automations.Get(r.Context(), dev.OwnerID, strings.TrimSpace(in.ID)); getErr == nil {
				entry = current
			}
		}
	}
	writeJSON(w, http.StatusConflict, struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		Entry *AutomationDetailResponse `json:"entry,omitempty"`
	}{
		Error: struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}{Code: string(ErrorCodeScheduleChanged), Message: operation.SafeText(err)},
		Entry: entry,
	})
	return true
}

func writeOperationError(w http.ResponseWriter, err error) {
	code, coded := fault.CodeOf[operation.ErrorCode](err)
	if !coded {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "the operation was interrupted")
			return
		}
		writeFaultError(w, err)
		return
	}
	text := operation.SafeText(err)
	switch code {
	case operation.ErrorCodeUnknown:
		writeAppError(w, http.StatusNotFound, ErrorCodeOperationNotFound, "operation not found")
	case operation.ErrorCodeNotExposed:
		writeAppError(w, http.StatusForbidden, ErrorCodeOperationNotExposed, "operation is not available on the app")
	case operation.ErrorCodePreviewStale:
		writeAppError(w, http.StatusConflict, ErrorCodePreviewStale, text)
	case operation.ErrorCodeConfirmation:
		writeAppError(w, http.StatusBadRequest, ErrorCodeConfirmationRequired, text)
	case operation.ErrorCodeInputInvalid, operation.ErrorCodeInvalidArgument:
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, text)
	case operation.ErrorCodeDenied, operation.ErrorCodePolicyDenied:
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, text)
	case operation.ErrorCodeRateLimited:
		writeAppError(w, http.StatusTooManyRequests, ErrorCodeRateLimited, text)
	case operation.ErrorCodeKeyReused:
		writeAppError(w, http.StatusConflict, ErrorCodeConflict, text)
	case operation.ErrorCodeSourceUnavailable:
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, text)
	case operation.ErrorCodeFailed:
		if fault.HasCode(err, turnops.ErrorCodeRewindConflict) {
			writeAppError(w, http.StatusConflict, ErrorCodeRewindConflict, text)
			return
		}
		if fault.HasCode(err, appdevice.ErrorCodeLastSignInMethod) {
			writeAppError(w, http.StatusConflict, ErrorCodeLastSignInMethod, text)
			return
		}
		for _, conflictCode := range []ErrorCode{
			ErrorCodeScheduleChanged,
			ErrorCodeAutomationNeedsCheck,
			ErrorCodeAutomationTestRunning,
			ErrorCodeReminderAlreadyFired,
			ErrorCodeReminderAnswered,
			ErrorCodeSnoozeLimitReached,
			ErrorCodeReminderExpired,
			ErrorCodeLimitReached,
			ErrorCodeStepAlreadyActed,
			ErrorCodeRedoLimit,
			ErrorCodeGoalQuestionAnswered,
		} {
			if hasErrorCodeInChain(err, string(conflictCode)) {
				writeAppError(w, http.StatusConflict, conflictCode, text)
				return
			}
		}
		writeAppError(w, http.StatusUnprocessableEntity, ErrorCodeOperationFailed, text)
	default:
		writeAppError(w, http.StatusUnprocessableEntity, ErrorCodeOperationFailed, text)
	}
}
