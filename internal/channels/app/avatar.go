package appchannel

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
)

const (
	maxAvatarStylizeBodyBytes = 3*1024*1024 + 64*1024
	maxAvatarImageRawBytes    = 2 * 1024 * 1024
)

type AvatarSummary struct {
	PresetID     string `json:"preset_id"`
	DisplayScope string `json:"display_scope"`
	AccentToken  string `json:"accent_token"`
	Version      int64  `json:"version"`
}

type AvatarSetInput struct {
	PresetID      *string         `json:"preset_id,omitempty"`
	DisplayScope  *string         `json:"display_scope,omitempty"`
	RenderQuality *string         `json:"render_quality,omitempty"`
	AccentToken   *string         `json:"accent_token,omitempty"`
	LikenessClass *string         `json:"likeness_class,omitempty"`
	ConsentID     *string         `json:"consent_id,omitempty"`
	RigManifest   json.RawMessage `json:"rig_manifest,omitempty"`
}

type AvatarStylizeInput struct {
	ImageBytes         []byte
	DeclaredMIME       string
	LikenessClass      string
	ContainsRealPerson bool
	ConsentID          string
	AccentToken        string
	DisplayScope       string
	RenderQuality      string
}

type AvatarConsentInput struct {
	SubjectType            string `json:"subject_type"`
	SubjectLabel           string `json:"subject_label"`
	ConsentStatementSHA256 string `json:"consent_statement_sha256"`
	OwnerDeviceID          string `json:"owner_device_id"`
	OwnerSignatureAlg      string `json:"owner_signature_alg"`
	OwnerSignatureFormat   string `json:"owner_signature_format,omitempty"`
	OwnerSignatureB64      string `json:"owner_signature_b64"`
	ChallengeNonce         string `json:"challenge_nonce"`
	SignedAt               string `json:"signed_at"`
	BiometricVerified      bool   `json:"biometric_verified"`
}

type AvatarRevokeResult struct {
	Consent       json.RawMessage `json:"consent"`
	ResetAgentIDs []string        `json:"reset_agent_ids"`
}

type AvatarService interface {
	ListPresets() ([]json.RawMessage, error)
	ListProfiles(ctx context.Context, ownerID string) ([]json.RawMessage, error)
	SummariesByAgent(ctx context.Context, ownerID string) (map[string]AvatarSummary, error)
	SetProfile(ctx context.Context, ownerID, agentID string, req *AvatarSetInput) (json.RawMessage, error)
	StylizeImage(ctx context.Context, ownerID, agentID string, req *AvatarStylizeInput) (json.RawMessage, error)
	IssueConsentChallenge(ownerID, deviceID string) (json.RawMessage, error)
	RecordConsent(ctx context.Context, ownerID string, req *AvatarConsentInput) (json.RawMessage, error)
	RevokeConsent(ctx context.Context, ownerID, consentID string) (AvatarRevokeResult, error)
}

func requireAvatarOwnerAdmin(w http.ResponseWriter, dev *appdevice.Device) bool {
	if dev == nil {
		writeAppError(w, http.StatusUnauthorized, ErrorCodeUnauthorized, "authentication required")
		return false
	}
	if dev.PrincipalClass == string(principal.ClassOwner) || dev.HasCapability(appdevice.CapabilityConfigAdmin) {
		return true
	}
	writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "owner session or config_admin capability required")
	return false
}

func (h *Handler) routeAvatars(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, tail string) {
	switch {
	case tail == "presets" && r.Method == http.MethodGet:
		if !requireCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		h.handleListAvatarPresets(w)
	case tail == "profiles" && r.Method == http.MethodGet:
		if !requireCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		h.handleListAvatarProfiles(w, r, dev)
	case strings.HasPrefix(tail, "profiles/"):
		if !requireAvatarOwnerAdmin(w, dev) {
			return
		}
		sub := strings.TrimPrefix(tail, "profiles/")
		if strings.HasSuffix(sub, "/stylize-image") && r.Method == http.MethodPost {
			agentID := strings.TrimSuffix(sub, "/stylize-image")
			if agentID == "" || strings.Contains(agentID, "/") {
				writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "avatar profile endpoint not found")
				return
			}
			h.handleStylizeAvatarImage(w, r, dev, agentID)
			return
		}
		if sub != "" && !strings.Contains(sub, "/") && r.Method == http.MethodPut {
			h.handleSetAvatarProfile(w, r, dev, sub)
			return
		}
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "avatar profile endpoint not found")
	case tail == "consents/challenge" && r.Method == http.MethodPost:
		if !requireAvatarOwnerAdmin(w, dev) {
			return
		}
		h.handleAvatarConsentChallenge(w, dev)
	case tail == "consents" && r.Method == http.MethodPost:
		if !requireAvatarOwnerAdmin(w, dev) {
			return
		}
		h.handleRecordAvatarConsent(w, r, dev)
	case strings.HasPrefix(tail, "consents/") && r.Method == http.MethodDelete:
		if !requireAvatarOwnerAdmin(w, dev) {
			return
		}
		consentID := strings.TrimPrefix(tail, "consents/")
		if consentID == "" || strings.Contains(consentID, "/") {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "avatar consent not found")
			return
		}
		h.handleRevokeAvatarConsent(w, r, dev, consentID)
	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "avatar endpoint not found")
	}
}

func (h *Handler) handleListAvatarPresets(w http.ResponseWriter) {
	if h.avatar == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "avatar service is unavailable")
		return
	}
	presets, err := h.avatar.ListPresets()
	if err != nil {
		writeAvatarError(w, err)
		return
	}
	if presets == nil {
		presets = []json.RawMessage{}
	}
	writeJSON(w, http.StatusOK, struct {
		Presets []json.RawMessage `json:"presets"`
	}{Presets: presets})
}

func (h *Handler) handleListAvatarProfiles(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	if h.avatar == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "avatar service is unavailable")
		return
	}
	profiles, err := h.avatar.ListProfiles(r.Context(), dev.OwnerID)
	if err != nil {
		writeAvatarError(w, err)
		return
	}
	if profiles == nil {
		profiles = []json.RawMessage{}
	}
	writeJSON(w, http.StatusOK, struct {
		Profiles []json.RawMessage `json:"profiles"`
	}{Profiles: profiles})
}

func (h *Handler) handleSetAvatarProfile(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, agentID string) {
	if h.avatar == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "avatar service is unavailable")
		return
	}
	var body AvatarSetInput
	if !decodeJSONBody(w, r, &body) {
		return
	}
	profileRaw, err := h.avatar.SetProfile(r.Context(), dev.OwnerID, agentID, &body)
	if err != nil {
		writeAvatarError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Profile json.RawMessage `json:"profile"`
	}{Profile: profileRaw})
}

func (h *Handler) handleStylizeAvatarImage(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, agentID string) {
	if h.avatar == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "avatar service is unavailable")
		return
	}
	in, ok := parseAvatarStylizeRequest(w, r)
	if !ok {
		return
	}
	profileRaw, err := h.avatar.StylizeImage(r.Context(), dev.OwnerID, agentID, &in)
	if err != nil {
		writeAvatarError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Profile json.RawMessage `json:"profile"`
	}{Profile: profileRaw})
}

func parseAvatarStylizeRequest(w http.ResponseWriter, r *http.Request) (AvatarStylizeInput, bool) {
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if strings.HasPrefix(ct, "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, maxAvatarStylizeBodyBytes)
		mr, err := r.MultipartReader()
		if err != nil {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "invalid multipart form payload")
			return AvatarStylizeInput{}, false
		}
		var in AvatarStylizeInput
		for {
			part, partErr := mr.NextPart()
			if partErr == io.EOF {
				break
			}
			if partErr != nil {
				var maxErr *http.MaxBytesError
				if errors.As(partErr, &maxErr) {
					writeAppError(w, http.StatusRequestEntityTooLarge, ErrorCodePayloadTooLarge, "stylize image payload exceeds limit")
				} else {
					writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "malformed multipart form payload")
				}
				return AvatarStylizeInput{}, false
			}
			name := part.FormName()
			if name == "image" {
				raw, readErr := io.ReadAll(io.LimitReader(part, maxAvatarImageRawBytes+1))
				_ = part.Close()
				if readErr != nil {
					writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "failed to read uploaded image")
					return AvatarStylizeInput{}, false
				}
				if len(raw) > maxAvatarImageRawBytes {
					writeAppError(w, http.StatusRequestEntityTooLarge, ErrorCodePayloadTooLarge, "image exceeds 2 MiB limit")
					return AvatarStylizeInput{}, false
				}
				in.ImageBytes = raw
				if in.DeclaredMIME == "" {
					in.DeclaredMIME = strings.TrimSpace(part.Header.Get("Content-Type"))
				}
				continue
			}
			valBytes, readErr := io.ReadAll(io.LimitReader(part, 1024))
			_ = part.Close()
			if readErr != nil {
				continue
			}
			val := strings.TrimSpace(string(valBytes))
			switch name {
			case "declared_mime":
				in.DeclaredMIME = val
			case "likeness_class":
				in.LikenessClass = val
			case "contains_real_person":
				in.ContainsRealPerson, _ = strconv.ParseBool(val)
			case "consent_id":
				in.ConsentID = val
			case "accent_token":
				in.AccentToken = val
			case "display_scope":
				in.DisplayScope = val
			case "render_quality":
				in.RenderQuality = val
			}
		}
		if len(in.ImageBytes) == 0 {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "multipart form field image is required")
			return AvatarStylizeInput{}, false
		}
		return in, true
	}

	rawBody, err := io.ReadAll(io.LimitReader(r.Body, maxAvatarStylizeBodyBytes+1))
	if err != nil {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "failed to read stylize request")
		return AvatarStylizeInput{}, false
	}
	if len(rawBody) > maxAvatarStylizeBodyBytes {
		writeAppError(w, http.StatusRequestEntityTooLarge, ErrorCodePayloadTooLarge, "stylize image payload exceeds limit")
		return AvatarStylizeInput{}, false
	}
	var payload struct {
		ImageB64           string `json:"image_b64"`
		DeclaredMIME       string `json:"declared_mime"`
		LikenessClass      string `json:"likeness_class"`
		ContainsRealPerson bool   `json:"contains_real_person"`
		ConsentID          string `json:"consent_id"`
		AccentToken        string `json:"accent_token"`
		DisplayScope       string `json:"display_scope"`
		RenderQuality      string `json:"render_quality"`
	}
	if err := json.Unmarshal(rawBody, &payload); err != nil {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "invalid stylize JSON body")
		return AvatarStylizeInput{}, false
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(payload.ImageB64))
	if err != nil || len(decoded) == 0 {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "image_b64 must be non-empty valid base64")
		return AvatarStylizeInput{}, false
	}
	if len(decoded) > maxAvatarImageRawBytes {
		writeAppError(w, http.StatusRequestEntityTooLarge, ErrorCodePayloadTooLarge, "image exceeds 2 MiB limit")
		return AvatarStylizeInput{}, false
	}
	return AvatarStylizeInput{
		ImageBytes:         decoded,
		DeclaredMIME:       payload.DeclaredMIME,
		LikenessClass:      payload.LikenessClass,
		ContainsRealPerson: payload.ContainsRealPerson,
		ConsentID:          payload.ConsentID,
		AccentToken:        payload.AccentToken,
		DisplayScope:       payload.DisplayScope,
		RenderQuality:      payload.RenderQuality,
	}, true
}

func (h *Handler) handleAvatarConsentChallenge(w http.ResponseWriter, dev *appdevice.Device) {
	if h.avatar == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "avatar service is unavailable")
		return
	}
	raw, err := h.avatar.IssueConsentChallenge(dev.OwnerID, dev.ID)
	if err != nil {
		writeAvatarError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, raw)
}

func (h *Handler) handleRecordAvatarConsent(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	if h.avatar == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "avatar service is unavailable")
		return
	}
	var body AvatarConsentInput
	if !decodeJSONBody(w, r, &body) {
		return
	}
	if strings.TrimSpace(body.OwnerDeviceID) == "" {
		body.OwnerDeviceID = dev.ID
	}
	consentRaw, err := h.avatar.RecordConsent(r.Context(), dev.OwnerID, &body)
	if err != nil {
		writeAvatarError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, struct {
		Consent json.RawMessage `json:"consent"`
	}{Consent: consentRaw})
}

func (h *Handler) handleRevokeAvatarConsent(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, consentID string) {
	if h.avatar == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "avatar service is unavailable")
		return
	}
	res, err := h.avatar.RevokeConsent(r.Context(), dev.OwnerID, consentID)
	if err != nil {
		writeAvatarError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func writeAvatarError(w http.ResponseWriter, err error) {
	code, _ := fault.CodeString(err)
	switch code {
	case "avatar_invalid_argument", "avatar_invalid_manifest", "avatar_invalid_preset", "avatar_image_rejected":
		writeAppError(w, http.StatusBadRequest, ErrorCode(code), err.Error())
	case "avatar_likeness_consent_required", "avatar_impersonation_refused", "avatar_consent_signature_invalid", "avatar_consent_revoked", "avatar_forbidden":
		writeAppError(w, http.StatusForbidden, ErrorCode(code), err.Error())
	case "avatar_not_found":
		writeAppError(w, http.StatusNotFound, ErrorCode(code), err.Error())
	case "avatar_unavailable":
		writeAppError(w, http.StatusServiceUnavailable, ErrorCode(code), err.Error())
	default:
		writeFaultError(w, err)
	}
}
