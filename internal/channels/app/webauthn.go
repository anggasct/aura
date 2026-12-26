package appchannel

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/principal"
)

type WebAuthnDeleteRequest struct {
	UnlockProof *configcontrol.UnlockProof `json:"unlock_proof,omitempty"`
}

type WebAuthnService interface {
	BeginWebAuthnRegistration(ctx context.Context, dev *appdevice.Device) (*configcontrol.WebAuthnCreationOptions, error)
	FinishWebAuthnRegistration(ctx context.Context, dev *appdevice.Device, req *configcontrol.WebAuthnRegistrationFinishRequest) (*configcontrol.WebAuthnCredential, error)
	ListWebAuthnCredentials(ctx context.Context, deviceID string) ([]configcontrol.WebAuthnCredential, error)
	ListOwnerWebAuthnCredentials(ctx context.Context, ownerID string) ([]configcontrol.WebAuthnCredential, error)
	DeleteWebAuthnCredential(ctx context.Context, dev *appdevice.Device, credentialID string, proof *configcontrol.UnlockProof) error
	BuildWebAuthnAssertionOptions(ctx context.Context, deviceID, challengeB64 string) (*configcontrol.WebAuthnRequestOptions, error)
	VerifyWebAuthnLoginAssertion(ctx context.Context, expectedChallengeB64, expectedDeviceID string, assertion *configcontrol.WebAuthnAssertion) (string, error)
	VerifyApprovalWebAuthn(ctx context.Context, dev *appdevice.Device, expectedChallengeDigest []byte, assertion *durable.ApprovalWebAuthnAssertion) error
}

func requireWebOwnerConfigAdmin(w http.ResponseWriter, dev *appdevice.Device) bool {
	if dev == nil || dev.PrincipalClass != string(principal.ClassOwner) {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "owner device is required for webauthn registration")
		return false
	}
	if dev.Platform != appdevice.PlatformWeb {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "webauthn passkey registration is restricted to web platform devices")
		return false
	}
	if !dev.HasCapability(appdevice.CapabilityConfigAdmin) {
		writeAppError(w, http.StatusForbidden, ErrorCodeCapabilityDenied, "missing required capability: config_admin")
		return false
	}
	return true
}

func (h *Handler) routeWebAuthn(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, rest string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if h.webauthn == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "webauthn passkey service is unavailable")
		return
	}
	switch {
	case rest == "register/begin" && r.Method == http.MethodPost:
		opts, err := h.webauthn.BeginWebAuthnRegistration(r.Context(), dev)
		if err != nil {
			writeConfigControlError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, opts)

	case rest == "register/finish" && r.Method == http.MethodPost:
		var req configcontrol.WebAuthnRegistrationFinishRequest
		if !decodeJSONBody(w, r, &req) {
			return
		}
		cred, err := h.webauthn.FinishWebAuthnRegistration(r.Context(), dev, &req)
		if err != nil {
			writeConfigControlError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, cred)

	case rest == "credentials" && r.Method == http.MethodGet:
		creds, err := h.webauthn.ListWebAuthnCredentials(r.Context(), dev.ID)
		if err != nil {
			writeConfigControlError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"credentials": creds})

	case strings.HasPrefix(rest, "credentials/") && r.Method == http.MethodDelete:
		credID := strings.TrimPrefix(rest, "credentials/")
		if credID == "" || strings.Contains(credID, "/") {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "unknown webauthn credential")
			return
		}
		h.handleDeleteWebAuthnCredential(w, r, dev, credID)

	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "unknown webauthn endpoint")
	}
}

func (h *Handler) routeWebWebAuthn(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, rest string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if h.webauthn == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "webauthn passkey service is unavailable")
		return
	}
	switch {
	case rest == "credentials" && r.Method == http.MethodGet:
		creds, err := h.webauthn.ListOwnerWebAuthnCredentials(r.Context(), dev.OwnerID)
		if err != nil {
			writeConfigControlError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"credentials": creds})

	case strings.HasPrefix(rest, "credentials/") && r.Method == http.MethodDelete:
		credID := strings.TrimPrefix(rest, "credentials/")
		if credID == "" || strings.Contains(credID, "/") {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "unknown webauthn credential")
			return
		}
		h.handleDeleteWebAuthnCredential(w, r, dev, credID)

	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "unknown webauthn endpoint")
	}
}

func (h *Handler) handleDeleteWebAuthnCredential(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, credID string) {
	var req WebAuthnDeleteRequest
	if r.ContentLength != 0 {
		if err := json.NewDecoder(io.LimitReader(r.Body, maxJSONBodyBytes)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "invalid json body")
			return
		}
	}
	if req.UnlockProof == nil {
		writeConfigControlError(w, NewConfigUnlockRequiredError("biometric unlock_proof is required to delete a passkey", []string{"webauthn_delete"}))
		return
	}
	if err := h.webauthn.DeleteWebAuthnCredential(r.Context(), dev, credID, req.UnlockProof); err != nil {
		writeConfigControlError(w, err)
		return
	}
	h.broadcastSettingsChanged(dev.OwnerID, "webauthn", 0)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "credential_id": credID})
}
