package appchannel

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/security"
)

const (
	SafetySessionSecurityOp    = "safety.session.security"
	SafetyProjectSecurityOp    = "safety.project.security"
	SafetyResumeOp             = "safety.resume"
	SafetyExceptionDeleteOp    = "safety.exception.delete"
	ReviewerRuleCreateOp       = "reviewer.rule.create"
	ReviewerRuleUpdateOp       = "reviewer.rule.update"
	ReviewerSuggestionAcceptOp = "reviewer.suggestion.accept"
	LimitsApplyOp              = "limits.apply"
	LimitsTrustPromoteOp       = "limits.trust.promote"
	PurchasesLimitsSetOp       = "purchases.limits.set"
	AgentsRightsGrantOp        = "agents.rights.grant"
	EstateSetupOp              = "estate.setup"
	EstateAwayOp               = "estate.away"
	EstateResumeOp             = "estate.resume"
)

func isCustomSafetyChallengeOp(opID string) bool {
	switch opID {
	case SafetySessionSecurityOp,
		SafetyProjectSecurityOp,
		SafetyResumeOp,
		SafetyExceptionDeleteOp,
		ReviewerRuleCreateOp,
		ReviewerRuleUpdateOp,
		ReviewerSuggestionAcceptOp,
		LimitsApplyOp,
		LimitsTrustPromoteOp,
		PurchasesLimitsSetOp,
		AgentsRightsGrantOp,
		EstateSetupOp,
		EstateAwayOp,
		EstateResumeOp:
		return true
	default:
		return false
	}
}

func requireAnyCap(w http.ResponseWriter, dev *appdevice.Device, caps ...string) bool {
	if dev == nil {
		writeAppError(w, http.StatusUnauthorized, ErrorCodeUnauthorized, "authentication required")
		return false
	}
	for _, c := range caps {
		if dev.HasCapability(c) {
			return true
		}
	}
	writeAppError(w, http.StatusForbidden, ErrorCodeCapabilityDenied, "device lacks required capability")
	return false
}

func ComputeJSONActionPayloadSHA256(action, ownerID string, payload any) (string, error) {
	return configcontrol.CanonicalSHA256(map[string]any{
		"action":   strings.TrimSpace(action),
		"owner_id": strings.TrimSpace(ownerID),
		"payload":  payload,
	})
}

func ComputeSessionSecurityPayloadSHA256(
	sessionID, projectID, approvalMode, approvalTTL, sandboxMode, sandboxTTL string,
) (string, error) {
	return configcontrol.CanonicalSHA256(map[string]any{
		"action":        SafetySessionSecurityOp,
		"session_id":    strings.TrimSpace(sessionID),
		"project_id":    strings.TrimSpace(projectID),
		"approval_mode": strings.ToLower(strings.TrimSpace(approvalMode)),
		"approval_ttl":  strings.TrimSpace(approvalTTL),
		"sandbox_mode":  strings.ToLower(strings.TrimSpace(sandboxMode)),
		"sandbox_ttl":   strings.TrimSpace(sandboxTTL),
	})
}

func ComputeProjectSecurityPayloadSHA256(
	action, projectID, approvalMode, approvalTTL, sandboxMode string,
) (string, error) {
	return configcontrol.CanonicalSHA256(map[string]any{
		"action":                SafetyProjectSecurityOp,
		"verb":                  strings.TrimSpace(action),
		"project_id":            strings.TrimSpace(projectID),
		"default_approval_mode": strings.ToLower(strings.TrimSpace(approvalMode)),
		"default_approval_ttl":  strings.TrimSpace(approvalTTL),
		"default_sandbox_mode":  strings.ToLower(strings.TrimSpace(sandboxMode)),
	})
}

func ComputeSafetyResumePayloadSHA256(ownerID string) (string, error) {
	return configcontrol.CanonicalSHA256(map[string]any{
		"action":   SafetyResumeOp,
		"owner_id": strings.TrimSpace(ownerID),
	})
}

func ComputeSafetyExceptionDeletePayloadSHA256(ownerID, exceptionID string) (string, error) {
	return configcontrol.CanonicalSHA256(map[string]any{
		"action":       SafetyExceptionDeleteOp,
		"owner_id":     strings.TrimSpace(ownerID),
		"exception_id": strings.TrimSpace(exceptionID),
	})
}

func isExpiryLoosening(before, after *time.Time) bool {
	if before == nil || before.IsZero() {
		return false
	}
	if after == nil || after.IsZero() {
		return true
	}
	return after.UTC().After(before.UTC())
}

func (h *Handler) verifySafetyUnlockProof(
	ctx context.Context,
	dev *appdevice.Device,
	opID string,
	payloadSHA string,
	reqDigestOverride string,
	prevDigestOverride string,
	proof *durable.ApprovalUnlockProof,
) (status int, code ErrorCode, msg string) {
	if proof == nil {
		return http.StatusForbidden, ErrorCodeUnlockRequired, "hardware unlock_proof is required to loosen safety settings"
	}
	if h.store == nil {
		return http.StatusServiceUnavailable, ErrorCodeUnavailable, "device store is unavailable"
	}
	if !isHexDigest(payloadSHA) {
		return http.StatusForbidden, ErrorCodeUnlockProofInvalid, "unlock proof digest is invalid"
	}
	if got := strings.TrimSpace(reqDigestOverride); got != "" && got != payloadSHA {
		return http.StatusForbidden, ErrorCodeUnlockProofInvalid, "unlock proof request digest does not match payload"
	}
	if got := strings.TrimSpace(prevDigestOverride); got != "" && got != payloadSHA {
		return http.StatusForbidden, ErrorCodeUnlockProofInvalid, "unlock proof preview digest does not match payload"
	}
	if err := h.store.VerifyAndConsumeOperationUnlock(ctx, &appdevice.OperationUnlockRequest{
		OperationID:   opID,
		DeviceID:      dev.ID,
		RequestDigest: payloadSHA,
		PreviewDigest: payloadSHA,
		Proof:         proof,
	}); err != nil {
		return http.StatusForbidden, ErrorCodeUnlockProofInvalid, "unlock proof is invalid, expired, or already used"
	}
	return 0, "", ""
}

func resolveApprovalExpiryInput(
	rawTTL string,
	mode string,
	dev *appdevice.Device,
	now time.Time,
	loc *time.Location,
) (expiresAt *time.Time, status int, code ErrorCode, msg string) {
	if !strings.EqualFold(strings.TrimSpace(mode), string(security.ApprovalModeBypass)) {
		return nil, 0, "", ""
	}
	trimmed := strings.TrimSpace(rawTTL)
	if trimmed == "" {
		exp := now.UTC().Add(security.DefaultBypassTTL)
		return &exp, 0, "", ""
	}
	parsed, permanent, err := security.ParseApprovalExpiry(trimmed, now, loc)
	if err != nil {
		return nil, http.StatusBadRequest, ErrorCodeInvalidArgument, err.Error()
	}
	isAdmin := dev != nil && dev.HasCapability(appdevice.CapabilityConfigAdmin)
	if !isAdmin {
		if permanent || parsed == nil || parsed.UTC().Sub(now.UTC()) > security.MaxNonAdminTTL {
			return nil, http.StatusForbidden, ErrorCodeForbidden, "devices without settings permission can set Don't ask for at most 1 hour"
		}
	}
	return parsed, 0, "", ""
}
