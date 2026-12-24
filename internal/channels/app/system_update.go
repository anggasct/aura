package appchannel

import (
	"cmp"
	"context"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/selfupdate"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	wsTypeSystemUpdateProgress  = "system.update.progress"
	wsTypeSystemUpdateCompleted = "system.update.completed"

	systemUpdateCheckRatePerMin = 10
	maxIdempotencyKeyLen        = 128
)

type SystemUpdateBackupItem struct {
	Version string `json:"version"`
	Commit  string `json:"commit,omitempty"`
	SHA256  string `json:"sha256"`
}

type SystemUpdateCheckResponse struct {
	UpdateMode            string                   `json:"update_mode"`
	UpdateSupported       bool                     `json:"update_supported"`
	UpdateGuidance        string                   `json:"update_guidance"`
	CurrentVersion        string                   `json:"current_version"`
	CurrentCommit         string                   `json:"current_commit"`
	LatestVersion         string                   `json:"latest_version"`
	LatestCommit          string                   `json:"latest_commit"`
	TargetTag             string                   `json:"target_tag"`
	AssetName             string                   `json:"asset_name"`
	SHA256                string                   `json:"sha256"`
	ReleaseNotes          string                   `json:"release_notes"`
	PublishedAt           string                   `json:"published_at,omitempty"`
	UpdateAvailable       bool                     `json:"update_available"`
	SignatureVerified     bool                     `json:"signature_verified"`
	RollbackAvailable     bool                     `json:"rollback_available"`
	RollbackTargetVersion string                   `json:"rollback_target_version,omitempty"`
	RollbackTargetSHA256  string                   `json:"rollback_target_sha256,omitempty"`
	AvailableBackups      []SystemUpdateBackupItem `json:"available_backups,omitempty"`
}

type SystemUpdateChallengeRequest struct {
	Action        string `json:"action"`
	TargetVersion string `json:"target_version"`
	SHA256        string `json:"sha256,omitempty"`
	TargetSHA256  string `json:"target_sha256,omitempty"`
}

type SystemUpdateApplyRequest struct {
	TargetVersion string                     `json:"target_version"`
	TargetTag     string                     `json:"target_tag,omitempty"`
	SHA256        string                     `json:"sha256,omitempty"`
	TargetSHA256  string                     `json:"target_sha256,omitempty"`
	Channel       string                     `json:"channel,omitempty"`
	UnlockProof   *configcontrol.UnlockProof `json:"unlock_proof,omitempty"`
}

type SystemUpdateRollbackRequest struct {
	TargetVersion string                     `json:"target_version"`
	SHA256        string                     `json:"sha256,omitempty"`
	TargetSHA256  string                     `json:"target_sha256,omitempty"`
	UnlockProof   *configcontrol.UnlockProof `json:"unlock_proof,omitempty"`
}

type SystemUpdateJobAcceptedResponse struct {
	JobID         string    `json:"job_id"`
	Action        string    `json:"action"`
	State         string    `json:"state"`
	TargetVersion string    `json:"target_version"`
	StartedAt     time.Time `json:"started_at"`
}

type SystemUpdateStatusResponse struct {
	JobID                 string     `json:"job_id,omitempty"`
	Action                string     `json:"action,omitempty"`
	State                 string     `json:"state"`
	PreviousVersion       string     `json:"previous_version,omitempty"`
	TargetVersion         string     `json:"target_version,omitempty"`
	TargetCommit          string     `json:"target_commit,omitempty"`
	ExpectedVersion       string     `json:"expected_version,omitempty"`
	ExpectedCommit        string     `json:"expected_commit,omitempty"`
	BackupDir             string     `json:"backup_dir,omitempty"`
	BinaryBackupPath      string     `json:"binary_backup_path,omitempty"`
	ProgressPct           int        `json:"progress_pct"`
	FailureCode           string     `json:"failure_code,omitempty"`
	FailureReason         string     `json:"failure_reason,omitempty"`
	StartedAt             *time.Time `json:"started_at,omitempty"`
	UpdatedAt             *time.Time `json:"updated_at,omitempty"`
	CompletedAt           *time.Time `json:"completed_at,omitempty"`
	NotifiedAt            *time.Time `json:"notified_at,omitempty"`
	RollbackAvailable     bool       `json:"rollback_available"`
	RollbackTargetVersion string     `json:"rollback_target_version,omitempty"`
	RollbackTargetSHA256  string     `json:"rollback_target_sha256,omitempty"`
}

type SystemUpdateProgressPayload struct {
	JobID           string `json:"job_id"`
	Action          string `json:"action"`
	State           string `json:"state"`
	PreviousVersion string `json:"previous_version"`
	TargetVersion   string `json:"target_version"`
	ProgressPct     int    `json:"progress_pct"`
	Message         string `json:"message"`
}

type SystemUpdateCompletedPayload struct {
	JobID           string `json:"job_id"`
	Action          string `json:"action"`
	State           string `json:"state"`
	PreviousVersion string `json:"previous_version"`
	CurrentVersion  string `json:"current_version"`
	FailureCode     string `json:"failure_code,omitempty"`
	FailureReason   string `json:"failure_reason,omitempty"`
}

type SystemUpdateService interface {
	HostingStatus(ctx context.Context) selfupdate.HostingStatus
	Check(ctx context.Context, req *selfupdate.CheckRequest) (selfupdate.CheckResult, error)
	AvailableBackups(ctx context.Context) []selfupdate.BackupInfo
	IssueChallenge(ctx context.Context, dev *appdevice.Device, action, targetVersion, targetSHA256 string) (*configcontrol.SystemUpdateChallenge, error)
	VerifyAndConsumeChallenge(ctx context.Context, dev *appdevice.Device, action, targetVersion, targetSHA256 string, proof *configcontrol.UnlockProof) error
	StartApply(ctx context.Context, req *selfupdate.ApplyJobRequest) (selfupdate.JobState, error)
	StartRollback(ctx context.Context, req *selfupdate.RollbackJobRequest) (selfupdate.JobState, error)
	ReadStatus(ctx context.Context) (selfupdate.JobState, error)
}

func PublishSystemUpdateProgress(hub *turn.SessionHub, ownerID string, evt *selfupdate.JobProgressEvent) {
	if hub == nil || evt == nil || strings.TrimSpace(ownerID) == "" {
		return
	}
	payload, err := json.Marshal(SystemUpdateProgressPayload{
		JobID:           evt.JobID,
		Action:          evt.Action,
		State:           string(evt.State),
		PreviousVersion: evt.PreviousVersion,
		TargetVersion:   evt.TargetVersion,
		ProgressPct:     evt.ProgressPct,
		Message:         evt.Message,
	})
	if err != nil {
		return
	}
	hub.Publish(ownerID, &turn.HubFrame{
		Stream:  turn.HubStreamSystem,
		Type:    wsTypeSystemUpdateProgress,
		Payload: payload,
	})
}

func PublishSystemUpdateCompleted(hub *turn.SessionHub, ownerID, currentVersion string, state *selfupdate.JobState) {
	if hub == nil || state == nil || strings.TrimSpace(ownerID) == "" {
		return
	}
	payload, err := json.Marshal(SystemUpdateCompletedPayload{
		JobID:           state.JobID,
		Action:          state.Action,
		State:           string(state.State),
		PreviousVersion: state.PreviousVersion,
		CurrentVersion:  cmp.Or(strings.TrimSpace(currentVersion), state.ExpectedVersion),
		FailureCode:     state.FailureCode,
		FailureReason:   state.FailureReason,
	})
	if err != nil {
		return
	}
	hub.Publish(ownerID, &turn.HubFrame{
		Stream:  turn.HubStreamSystem,
		Type:    wsTypeSystemUpdateCompleted,
		Payload: payload,
	})
}

func resolveDigestParam(sha256Val, targetSHA256Val string) (string, error) {
	a := strings.ToLower(strings.TrimSpace(sha256Val))
	b := strings.ToLower(strings.TrimSpace(targetSHA256Val))
	if a != "" && b != "" && a != b {
		return "", invalidArg("sha256 and target_sha256 must match when both are provided")
	}
	digest := cmp.Or(a, b)
	if digest == "" {
		return "", invalidArg("sha256 is required")
	}
	return digest, nil
}

func validateIdempotencyKeyValue(key string) (string, error) {
	if len(key) > maxIdempotencyKeyLen {
		return "", invalidArg("Idempotency-Key exceeds maximum length")
	}
	for i := range len(key) {
		if key[i] < 0x20 || key[i] == 0x7f {
			return "", invalidArg("Idempotency-Key contains invalid control characters")
		}
	}
	return key, nil
}

func extractRequiredIdempotencyKey(r *http.Request) (string, error) {
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if key == "" {
		return "", invalidArg("Idempotency-Key header is required")
	}
	return validateIdempotencyKeyValue(key)
}

func extractOptionalIdempotencyKey(r *http.Request) (string, error) {
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if key == "" {
		return "", nil
	}
	return validateIdempotencyKeyValue(key)
}

func toBackupItems(backups []selfupdate.BackupInfo) (items []SystemUpdateBackupItem, available bool, latestVersion, latestSHA string) {
	if len(backups) == 0 {
		return nil, false, "", ""
	}
	items = make([]SystemUpdateBackupItem, 0, len(backups))
	for i := range backups {
		if !backups[i].Available || strings.TrimSpace(backups[i].SHA256) == "" {
			continue
		}
		items = append(items, SystemUpdateBackupItem{
			Version: backups[i].Version,
			Commit:  backups[i].Commit,
			SHA256:  backups[i].SHA256,
		})
	}
	if len(items) == 0 {
		return nil, false, "", ""
	}
	return items, true, items[0].Version, items[0].SHA256
}

func writeSystemUpdateError(w http.ResponseWriter, err error) {
	if err == nil {
		return
	}
	if _, ok := fault.CodeOf[configcontrol.ErrorCode](err); ok {
		writeConfigControlError(w, err)
		return
	}
	if code, ok := fault.CodeOf[selfupdate.ErrorCode](err); ok {
		switch code {
		case selfupdate.ErrorCodeModeUnsupported,
			selfupdate.ErrorCodeUnsupportedPlatform,
			selfupdate.ErrorCodeInProgress,
			selfupdate.ErrorCodeTargetChanged,
			selfupdate.ErrorCodeRollbackUnavailable:
			writeAppError(w, http.StatusConflict, ErrorCode(code), err.Error())
		case selfupdate.ErrorCodeSignatureInvalid,
			selfupdate.ErrorCodeNetworkFailed,
			selfupdate.ErrorCodeChecksumMismatch,
			selfupdate.ErrorCodeArchiveInvalid,
			selfupdate.ErrorCodeBinaryInvalid:
			writeAppError(w, http.StatusBadGateway, ErrorCode(code), err.Error())
		case selfupdate.ErrorCodeDowngradeRejected,
			selfupdate.ErrorCodeProfileMismatch,
			selfupdate.ErrorCodeInvalidArgument:
			writeAppError(w, http.StatusBadRequest, ErrorCode(code), err.Error())
		case selfupdate.ErrorCodeReleaseNotFound:
			writeAppError(w, http.StatusNotFound, ErrorCode(code), err.Error())
		case selfupdate.ErrorCodeBackupFailed,
			selfupdate.ErrorCodeSwapFailed,
			selfupdate.ErrorCodeHealthCheckFailed:
			writeAppError(w, http.StatusInternalServerError, ErrorCode(code), err.Error())
		default:
			writeAppError(w, http.StatusInternalServerError, ErrorCodeUnavailable, err.Error())
		}
		return
	}
	writeFaultError(w, err)
}

func (h *Handler) routeSystemUpdate(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, tail string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if h.systemUpdate == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "server self-update service is unavailable")
		return
	}
	switch {
	case tail == "check" && r.Method == http.MethodGet:
		h.handleSystemUpdateCheck(w, r, dev)
	case tail == "challenge" && r.Method == http.MethodPost:
		h.handleSystemUpdateChallenge(w, r, dev)
	case tail == "apply" && r.Method == http.MethodPost:
		h.handleSystemUpdateApply(w, r, dev)
	case tail == "status" && r.Method == http.MethodGet:
		h.handleSystemUpdateStatus(w, r)
	case tail == "rollback" && r.Method == http.MethodPost:
		h.handleSystemUpdateRollback(w, r, dev)
	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "unknown system update endpoint")
	}
}

func (h *Handler) handleSystemUpdateCheck(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	if !h.systemUpdateCheckLimiter.Allow("sysupd:" + dev.ID) {
		writeAppError(w, http.StatusTooManyRequests, ErrorCodeRateLimited, "update check rate limit exceeded")
		return
	}
	refreshRaw := strings.TrimSpace(r.URL.Query().Get("refresh"))
	refresh := strings.EqualFold(refreshRaw, "true") || refreshRaw == "1"
	channel := strings.TrimSpace(r.URL.Query().Get("channel"))

	hosting := h.systemUpdate.HostingStatus(r.Context())
	checked, err := h.systemUpdate.Check(r.Context(), &selfupdate.CheckRequest{
		Channel: channel,
		Refresh: refresh,
	})
	if err != nil {
		writeSystemUpdateError(w, err)
		return
	}
	backups, rbAvail, rbVer, rbSHA := toBackupItems(h.systemUpdate.AvailableBackups(r.Context()))
	writeJSON(w, http.StatusOK, SystemUpdateCheckResponse{
		UpdateMode:            string(hosting.Mode),
		UpdateSupported:       hosting.UpdateSupported,
		UpdateGuidance:        hosting.Guidance,
		CurrentVersion:        checked.CurrentVersion,
		CurrentCommit:         checked.CurrentCommit,
		LatestVersion:         checked.LatestVersion,
		LatestCommit:          checked.LatestCommit,
		TargetTag:             checked.TargetTag,
		AssetName:             checked.AssetName,
		SHA256:                checked.SHA256,
		ReleaseNotes:          checked.ReleaseNotes,
		PublishedAt:           checked.PublishedAt,
		UpdateAvailable:       checked.UpdateAvailable,
		SignatureVerified:     checked.SignatureValid,
		RollbackAvailable:     rbAvail,
		RollbackTargetVersion: rbVer,
		RollbackTargetSHA256:  rbSHA,
		AvailableBackups:      backups,
	})
}

func (h *Handler) handleSystemUpdateChallenge(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	var req SystemUpdateChallengeRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	hosting := h.systemUpdate.HostingStatus(r.Context())
	if hosting.Mode != selfupdate.HostingModeSystemdBinary || !hosting.UpdateSupported {
		writeAppError(w, http.StatusConflict, ErrorCode(selfupdate.ErrorCodeModeUnsupported), cmp.Or(hosting.Guidance, defaultUnsupportedUpdateGuidance))
		return
	}
	digest, err := resolveDigestParam(req.SHA256, req.TargetSHA256)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	ch, err := h.systemUpdate.IssueChallenge(r.Context(), dev, strings.TrimSpace(req.Action), strings.TrimSpace(req.TargetVersion), digest)
	if err != nil {
		writeSystemUpdateError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ch)
}

func (h *Handler) verifyUpdateUnlockOrIdempotent(
	ctx context.Context,
	dev *appdevice.Device,
	action string,
	targetVersion string,
	digest string,
	idempotencyKey string,
	proof *configcontrol.UnlockProof,
) (reused selfupdate.JobState, proofDigest string, hit bool, err error) {
	proofDigest, err = configcontrol.CanonicalUnlockProofDigest(proof)
	if err != nil {
		return selfupdate.JobState{}, "", false, err
	}
	err = h.systemUpdate.VerifyAndConsumeChallenge(ctx, dev, action, targetVersion, digest, proof)
	if err == nil {
		return selfupdate.JobState{}, proofDigest, false, nil
	}
	if !fault.HasCode(err, configcontrol.ErrorCodeUnlockInvalid) || idempotencyKey == "" {
		return selfupdate.JobState{}, "", false, err
	}
	existing, statusErr := h.systemUpdate.ReadStatus(ctx)
	if statusErr != nil || existing.JobID == "" {
		return selfupdate.JobState{}, "", false, err
	}
	if existing.IdempotencyKey != idempotencyKey || existing.Action != action || !strings.EqualFold(existing.TargetSHA256, digest) {
		return selfupdate.JobState{}, "", false, err
	}
	if existing.ActorDeviceID == "" || existing.ActorDeviceID != dev.ID {
		return selfupdate.JobState{}, "", false, err
	}
	if existing.ChallengeNonce == "" || existing.ChallengeNonce != strings.TrimSpace(proof.Nonce) {
		return selfupdate.JobState{}, "", false, err
	}
	if existing.UnlockProofSHA256 == "" || subtle.ConstantTimeCompare([]byte(existing.UnlockProofSHA256), []byte(proofDigest)) != 1 {
		return selfupdate.JobState{}, "", false, err
	}
	return existing, proofDigest, true, nil
}

func (h *Handler) handleSystemUpdateApply(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	var req SystemUpdateApplyRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	hosting := h.systemUpdate.HostingStatus(r.Context())
	if hosting.Mode != selfupdate.HostingModeSystemdBinary || !hosting.UpdateSupported {
		writeAppError(w, http.StatusConflict, ErrorCode(selfupdate.ErrorCodeModeUnsupported), cmp.Or(hosting.Guidance, defaultUnsupportedUpdateGuidance))
		return
	}
	if req.UnlockProof == nil || strings.TrimSpace(req.UnlockProof.Nonce) == "" || (strings.TrimSpace(req.UnlockProof.Signature) == "" && req.UnlockProof.WebAuthn == nil) {
		writeAppError(w, http.StatusForbidden, ErrorCode(configcontrol.ErrorCodeUnlockRequired), "biometric unlock_proof is required")
		return
	}
	idempotencyKey, err := extractRequiredIdempotencyKey(r)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	digest, err := resolveDigestParam(req.SHA256, req.TargetSHA256)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	targetVersion := strings.TrimSpace(req.TargetVersion)
	if targetVersion == "" {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "target_version is required")
		return
	}

	existing, proofDigest, hit, verifyErr := h.verifyUpdateUnlockOrIdempotent(r.Context(), dev, configcontrol.SystemUpdateActionApply, targetVersion, digest, idempotencyKey, req.UnlockProof)
	if verifyErr != nil {
		writeSystemUpdateError(w, verifyErr)
		return
	}
	if hit {
		writeJSON(w, http.StatusAccepted, SystemUpdateJobAcceptedResponse{
			JobID:         existing.JobID,
			Action:        existing.Action,
			State:         string(existing.State),
			TargetVersion: existing.TargetVersion,
			StartedAt:     existing.StartedAt,
		})
		return
	}

	state, err := h.systemUpdate.StartApply(r.Context(), &selfupdate.ApplyJobRequest{
		Channel:           strings.TrimSpace(req.Channel),
		TargetVersion:     targetVersion,
		TargetTag:         strings.TrimSpace(req.TargetTag),
		ExpectedSHA256:    digest,
		IdempotencyKey:    idempotencyKey,
		ActorDeviceID:     dev.ID,
		ChallengeNonce:    strings.TrimSpace(req.UnlockProof.Nonce),
		UnlockProofSHA256: proofDigest,
	})
	if err != nil {
		writeSystemUpdateError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, SystemUpdateJobAcceptedResponse{
		JobID:         state.JobID,
		Action:        state.Action,
		State:         string(state.State),
		TargetVersion: state.TargetVersion,
		StartedAt:     state.StartedAt,
	})
}

func (h *Handler) handleSystemUpdateStatus(w http.ResponseWriter, r *http.Request) {
	state, err := h.systemUpdate.ReadStatus(r.Context())
	if err != nil {
		writeSystemUpdateError(w, err)
		return
	}
	_, rbAvail, rbVer, rbSHA := toBackupItems(h.systemUpdate.AvailableBackups(r.Context()))
	resp := SystemUpdateStatusResponse{
		JobID:                 state.JobID,
		Action:                state.Action,
		State:                 string(cmp.Or(state.State, selfupdate.JobPhaseIdle)),
		PreviousVersion:       state.PreviousVersion,
		TargetVersion:         state.TargetVersion,
		TargetCommit:          state.TargetCommit,
		ExpectedVersion:       state.ExpectedVersion,
		ExpectedCommit:        state.ExpectedCommit,
		BackupDir:             state.BackupDir,
		BinaryBackupPath:      state.BinaryBackupPath,
		ProgressPct:           state.ProgressPct,
		FailureCode:           state.FailureCode,
		FailureReason:         state.FailureReason,
		CompletedAt:           state.CompletedAt,
		NotifiedAt:            state.NotifiedAt,
		RollbackAvailable:     rbAvail,
		RollbackTargetVersion: rbVer,
		RollbackTargetSHA256:  rbSHA,
	}
	if !state.StartedAt.IsZero() {
		started := state.StartedAt
		resp.StartedAt = &started
	}
	if !state.UpdatedAt.IsZero() {
		updated := state.UpdatedAt
		resp.UpdatedAt = &updated
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) handleSystemUpdateRollback(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	var req SystemUpdateRollbackRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	hosting := h.systemUpdate.HostingStatus(r.Context())
	if hosting.Mode != selfupdate.HostingModeSystemdBinary || !hosting.UpdateSupported {
		writeAppError(w, http.StatusConflict, ErrorCode(selfupdate.ErrorCodeModeUnsupported), cmp.Or(hosting.Guidance, defaultUnsupportedUpdateGuidance))
		return
	}
	if req.UnlockProof == nil || strings.TrimSpace(req.UnlockProof.Nonce) == "" || (strings.TrimSpace(req.UnlockProof.Signature) == "" && req.UnlockProof.WebAuthn == nil) {
		writeAppError(w, http.StatusForbidden, ErrorCode(configcontrol.ErrorCodeUnlockRequired), "biometric unlock_proof is required")
		return
	}
	idempotencyKey, err := extractOptionalIdempotencyKey(r)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	digest, err := resolveDigestParam(req.SHA256, req.TargetSHA256)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	targetVersion := strings.TrimSpace(req.TargetVersion)
	if targetVersion == "" {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "target_version is required")
		return
	}

	existing, proofDigest, hit, verifyErr := h.verifyUpdateUnlockOrIdempotent(r.Context(), dev, configcontrol.SystemUpdateActionRollback, targetVersion, digest, idempotencyKey, req.UnlockProof)
	if verifyErr != nil {
		writeSystemUpdateError(w, verifyErr)
		return
	}
	if hit {
		writeJSON(w, http.StatusAccepted, SystemUpdateJobAcceptedResponse{
			JobID:         existing.JobID,
			Action:        existing.Action,
			State:         string(existing.State),
			TargetVersion: existing.TargetVersion,
			StartedAt:     existing.StartedAt,
		})
		return
	}

	state, err := h.systemUpdate.StartRollback(r.Context(), &selfupdate.RollbackJobRequest{
		TargetVersion:     targetVersion,
		TargetSHA256:      digest,
		IdempotencyKey:    idempotencyKey,
		ActorDeviceID:     dev.ID,
		ChallengeNonce:    strings.TrimSpace(req.UnlockProof.Nonce),
		UnlockProofSHA256: proofDigest,
	})
	if err != nil {
		writeSystemUpdateError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, SystemUpdateJobAcceptedResponse{
		JobID:         state.JobID,
		Action:        state.Action,
		State:         string(state.State),
		TargetVersion: state.TargetVersion,
		StartedAt:     state.StartedAt,
	})
}
