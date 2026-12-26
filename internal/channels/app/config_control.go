package appchannel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	wsTypeConfigUpdated         = "config.updated"
	wsTypeConfigRestartRequired = "config.restart_required"
	maxYAMLImportBytes          = 2 << 20
)

type HostCapabilityStatus struct {
	ID                string `json:"id"`
	Label             string `json:"label"`
	Description       string `json:"description"`
	Category          string `json:"category"`
	Compiled          bool   `json:"compiled"`
	Available         bool   `json:"available"`
	Enabled           bool   `json:"enabled"`
	Active            bool   `json:"active"`
	Effectful         bool   `json:"effectful"`
	MissingDependency string `json:"missing_dependency,omitempty"`
	UnavailableReason string `json:"unavailable_reason,omitempty"`
}

type ConfigDocumentResponse struct {
	ActiveRevision       int64                  `json:"active_revision"`
	GlobalRevision       int64                  `json:"global_revision"`
	NodeLocalRevision    int64                  `json:"node_local_revision"`
	ConfigMode           string                 `json:"config_mode"`
	SafeMode             bool                   `json:"safe_mode"`
	PendingRestart       bool                   `json:"pending_restart"`
	PendingRestartFields []string               `json:"pending_restart_fields"`
	ETag                 string                 `json:"etag"`
	Config               any                    `json:"config"`
	Provenance           map[string]any         `json:"provenance"`
	HostCapabilities     []HostCapabilityStatus `json:"host_capabilities,omitempty"`
}

type ConfigValidateRequest struct {
	BaseRevision int64          `json:"base_revision"`
	Patch        map[string]any `json:"patch"`
	MeshScope    string         `json:"mesh_scope,omitempty"`
}

type ConfigChallengeRequest struct {
	ActionKind    string `json:"action_kind"`
	BaseRevision  int64  `json:"base_revision"`
	PayloadSHA256 string `json:"payload_sha256"`
}

type ConfigApplyRequest struct {
	BaseRevision      int64                      `json:"base_revision"`
	Patch             map[string]any             `json:"patch"`
	MeshScope         string                     `json:"mesh_scope,omitempty"`
	Reason            string                     `json:"reason,omitempty"`
	UnlockProof       *configcontrol.UnlockProof `json:"unlock_proof,omitempty"`
	RestartAfterApply bool                       `json:"restart_after_apply,omitempty"`
}

type ConfigApplyResponse struct {
	Revision             int64    `json:"revision"`
	ActiveRevision       int64    `json:"active_revision"`
	GlobalRevision       int64    `json:"global_revision"`
	NodeLocalRevision    int64    `json:"node_local_revision"`
	TierApplied          int      `json:"tier_applied"`
	RestartRequired      bool     `json:"restart_required"`
	PendingRestart       bool     `json:"pending_restart"`
	PendingRestartFields []string `json:"pending_restart_fields"`
	BiometricVerified    bool     `json:"biometric_verified"`
	Restarting           bool     `json:"restarting,omitempty"`
	ReloadedSubsystems   []string `json:"reloaded_subsystems,omitempty"`
}

type ConfigRollbackRequest struct {
	BaseRevision   int64                      `json:"base_revision"`
	TargetRevision int64                      `json:"target_revision"`
	MeshScope      string                     `json:"mesh_scope,omitempty"`
	Reason         string                     `json:"reason,omitempty"`
	UnlockProof    *configcontrol.UnlockProof `json:"unlock_proof,omitempty"`
}

type ConfigImportRequest struct {
	BaseRevision int64                      `json:"base_revision"`
	YAML         string                     `json:"yaml"`
	MeshScope    string                     `json:"mesh_scope,omitempty"`
	Reason       string                     `json:"reason,omitempty"`
	UnlockProof  *configcontrol.UnlockProof `json:"unlock_proof,omitempty"`
}

type SecretWriteRequest struct {
	Name        string                     `json:"name"`
	Value       string                     `json:"value"`
	MeshScope   string                     `json:"mesh_scope,omitempty"`
	UnlockProof *configcontrol.UnlockProof `json:"unlock_proof,omitempty"`
}

type SecretDeleteRequest struct {
	Force       bool                       `json:"force,omitempty"`
	UnlockProof *configcontrol.UnlockProof `json:"unlock_proof,omitempty"`
}

type TestConnectionRequest struct {
	Kind                 string                     `json:"kind"`
	Provider             string                     `json:"provider,omitempty"`
	Protocol             string                     `json:"protocol,omitempty"`
	BaseURL              string                     `json:"base_url,omitempty"`
	CredentialRef        string                     `json:"credential_ref,omitempty"`
	TransientCredential  string                     `json:"transient_credential,omitempty"`
	AllowPrivateEndpoint bool                       `json:"allow_private_endpoint,omitempty"`
	UnlockProof          *configcontrol.UnlockProof `json:"unlock_proof,omitempty"`
}

type TestConnectionResponse struct {
	OK                 bool              `json:"ok"`
	Status             int               `json:"status,omitempty"`
	LatencyMS          int64             `json:"latency_ms"`
	Message            string            `json:"message,omitempty"`
	DiscoverySupported bool              `json:"discovery_supported"`
	DiscoveryNote      string            `json:"discovery_note,omitempty"`
	DiscoveredModels   []DiscoveredModel `json:"discovered_models,omitempty"`
}

type DiscoverModelsRequest struct {
	Provider             string                     `json:"provider,omitempty"`
	Protocol             string                     `json:"protocol,omitempty"`
	BaseURL              string                     `json:"base_url,omitempty"`
	CredentialRef        string                     `json:"credential_ref,omitempty"`
	TransientCredential  string                     `json:"transient_credential,omitempty"`
	AllowPrivateEndpoint bool                       `json:"allow_private_endpoint,omitempty"`
	UnlockProof          *configcontrol.UnlockProof `json:"unlock_proof,omitempty"`
}

type DiscoveredModelCapabilities struct {
	Streaming        bool   `json:"streaming"`
	Tools            bool   `json:"tools"`
	StructuredOutput bool   `json:"structured_output"`
	Vision           bool   `json:"vision"`
	Reasoning        bool   `json:"reasoning"`
	Tokenizer        string `json:"tokenizer"`
	EgressZone       string `json:"egress_zone"`
}

type DiscoveredModelPricing struct {
	MicrosPerMillionInputTokens      int64 `json:"micros_per_million_input_tokens"`
	MicrosPerMillionOutputTokens     int64 `json:"micros_per_million_output_tokens"`
	MicrosPerMillionCacheTokens      int64 `json:"micros_per_million_cache_tokens,omitempty"`
	MicrosPerMillionCacheWriteTokens int64 `json:"micros_per_million_cache_write_tokens,omitempty"`
	MicrosPerMillionReasoningTokens  int64 `json:"micros_per_million_reasoning_tokens,omitempty"`
}

type DiscoveredModel struct {
	ID                  string                      `json:"id"`
	DisplayName         string                      `json:"display_name,omitempty"`
	ContextTokens       int                         `json:"context_tokens,omitempty"`
	MaxOutputTokens     int                         `json:"max_output_tokens,omitempty"`
	OwnedBy             string                      `json:"owned_by,omitempty"`
	RecommendedProtocol string                      `json:"recommended_protocol"`
	Capabilities        DiscoveredModelCapabilities `json:"capabilities"`
	Pricing             *DiscoveredModelPricing     `json:"pricing,omitempty"`
	PriceKnown          bool                        `json:"price_known"`
}

type DiscoverModelsResponse struct {
	OK                 bool              `json:"ok"`
	DiscoverySupported bool              `json:"discovery_supported"`
	DiscoveryNote      string            `json:"discovery_note,omitempty"`
	Models             []DiscoveredModel `json:"models"`
	LatencyMS          int64             `json:"latency_ms"`
	Status             int               `json:"status,omitempty"`
	Error              string            `json:"error,omitempty"`
}

type SystemRestartRequest struct {
	Reason      string                     `json:"reason,omitempty"`
	UnlockProof *configcontrol.UnlockProof `json:"unlock_proof,omitempty"`
}

type SystemRestartResponse struct {
	Restarting  bool      `json:"restarting"`
	ScheduledAt time.Time `json:"scheduled_at"`
}

type ConfigLockedError struct {
	File    string
	Message string
	cause   error
}

func NewConfigLockedError(file, message string) *ConfigLockedError {
	if strings.TrimSpace(message) == "" {
		message = "settings are managed by a configuration file"
	}
	return &ConfigLockedError{
		File:    strings.TrimSpace(file),
		Message: message,
		cause:   fault.New(ErrorCodeConfigLocked, message),
	}
}

func (e *ConfigLockedError) Error() string {
	if e == nil {
		return string(ErrorCodeConfigLocked)
	}
	return e.Message
}

func (e *ConfigLockedError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

type ConfigControl interface {
	Schema(ctx context.Context) ([]byte, error)
	GetConfig(ctx context.Context, section string) (*ConfigDocumentResponse, error)
	Validate(ctx context.Context, req ConfigValidateRequest) (any, error)
	IssueChallenge(ctx context.Context, dev *appdevice.Device, req ConfigChallengeRequest) (*configcontrol.Challenge, error)
	Apply(ctx context.Context, dev *appdevice.Device, req ConfigApplyRequest) (*ConfigApplyResponse, error)
	ListRevisions(ctx context.Context, limit int, beforeRevision int64) ([]configcontrol.Revision, error)
	Rollback(ctx context.Context, dev *appdevice.Device, req ConfigRollbackRequest) (*ConfigApplyResponse, error)
	ExportYAML(ctx context.Context) (yamlBytes []byte, revision int64, err error)
	ImportYAML(ctx context.Context, dev *appdevice.Device, req ConfigImportRequest) (*ConfigApplyResponse, error)
	ListSecrets(ctx context.Context) ([]configcontrol.SecretMeta, error)
	PutSecret(ctx context.Context, dev *appdevice.Device, req SecretWriteRequest) (configcontrol.SecretMeta, error)
	DeleteSecret(ctx context.Context, dev *appdevice.Device, name string, req SecretDeleteRequest) error
	ListLegacySecrets(ctx context.Context) (*LegacySecretsResponse, error)
	MigrateLegacySecrets(ctx context.Context, dev *appdevice.Device, req *SecretMigrateRequest) (*SecretMigrateResponse, error)
	TestConnection(ctx context.Context, dev *appdevice.Device, req *TestConnectionRequest) (*TestConnectionResponse, error)
	DiscoverModels(ctx context.Context, dev *appdevice.Device, req *DiscoverModelsRequest) (*DiscoverModelsResponse, error)
	Restart(ctx context.Context, dev *appdevice.Device, req SystemRestartRequest) (*SystemRestartResponse, error)
	PreflightRelayPatch(ctx context.Context, dev *appdevice.Device, baseRevision int64, patch map[string]any, challengePayloadSHA string, unlockProof *configcontrol.UnlockProof) error
	CommitRelayPatch(ctx context.Context, dev *appdevice.Device, baseRevision int64, patch map[string]any, challengePayloadSHA string, unlockProof *configcontrol.UnlockProof) (*ConfigApplyResponse, error)
	SetupProgress(ctx context.Context) (*SetupProgressResponse, error)
	AILocal(ctx context.Context) (*AILocalResponse, error)
	AICheck(ctx context.Context, dev *appdevice.Device, req *AICheckRequest) (*AICheckResponse, error)
	SetupFinish(ctx context.Context, dev *appdevice.Device, req *SetupFinishRequest) (*SetupFinishResponse, error)
}

func requireOwnerConfigAdmin(w http.ResponseWriter, dev *appdevice.Device) bool {
	if dev == nil || dev.PrincipalClass != string(principal.ClassOwner) {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "owner device is required for configuration control")
		return false
	}
	if !dev.HasCapability(appdevice.CapabilityConfigAdmin) {
		writeAppError(w, http.StatusForbidden, ErrorCodeCapabilityDenied, "missing required capability: config_admin")
		return false
	}
	return true
}

func writeConfigControlError(w http.ResponseWriter, err error) {
	if err == nil {
		return
	}
	switch {
	case fault.HasCode(err, configcontrol.ErrorCodeTier3Bootstrap):
		writeAppError(w, http.StatusForbidden, ErrorCode(configcontrol.ErrorCodeTier3Bootstrap), err.Error())
	case fault.HasCode(err, configcontrol.ErrorCodeUnlockRequired):
		writeAppError(w, http.StatusForbidden, ErrorCode(configcontrol.ErrorCodeUnlockRequired), err.Error())
	case fault.HasCode(err, configcontrol.ErrorCodeUnlockInvalid):
		writeAppError(w, http.StatusForbidden, ErrorCode(configcontrol.ErrorCodeUnlockInvalid), err.Error())
	case fault.HasCode(err, configcontrol.ErrorCodeRevisionConflict):
		writeAppError(w, http.StatusConflict, ErrorCode(configcontrol.ErrorCodeRevisionConflict), err.Error())
	case fault.HasCode(err, configcontrol.ErrorCodeFieldLocked):
		writeAppError(w, http.StatusConflict, ErrorCode(configcontrol.ErrorCodeFieldLocked), err.Error())
	case fault.HasCode(err, configcontrol.ErrorCodeSecretInUse):
		writeAppError(w, http.StatusConflict, ErrorCode(configcontrol.ErrorCodeSecretInUse), err.Error())
	case fault.HasCode(err, configcontrol.ErrorCodeLegacySecretChanged):
		writeAppError(w, http.StatusConflict, ErrorCode(configcontrol.ErrorCodeLegacySecretChanged), err.Error())
	case fault.HasCode(err, configcontrol.ErrorCodeLegacySecretStillReferenced):
		writeAppError(w, http.StatusConflict, ErrorCode(configcontrol.ErrorCodeLegacySecretStillReferenced), err.Error())
	case fault.HasCode(err, configcontrol.ErrorCodeRevisionNotFound):
		writeAppError(w, http.StatusNotFound, ErrorCode(configcontrol.ErrorCodeRevisionNotFound), err.Error())
	case fault.HasCode(err, configcontrol.ErrorCodeSecretNotFound):
		writeAppError(w, http.StatusNotFound, ErrorCode(configcontrol.ErrorCodeSecretNotFound), err.Error())
	case fault.HasCode(err, configcontrol.ErrorCodeLegacySecretNotFound):
		writeAppError(w, http.StatusNotFound, ErrorCode(configcontrol.ErrorCodeLegacySecretNotFound), err.Error())
	case fault.HasCode(err, configcontrol.ErrorCodeFileSecretRefForbidden):
		writeAppError(w, http.StatusBadRequest, ErrorCode(configcontrol.ErrorCodeFileSecretRefForbidden), err.Error())
	case fault.HasCode(err, configcontrol.ErrorCodeMeshScopeViolation):
		writeAppError(w, http.StatusBadRequest, ErrorCode(configcontrol.ErrorCodeMeshScopeViolation), err.Error())
	case fault.HasCode(err, configcontrol.ErrorCodeEnvelopeInvalid):
		writeAppError(w, http.StatusForbidden, ErrorCode(configcontrol.ErrorCodeEnvelopeInvalid), err.Error())
	case fault.HasCode(err, configcontrol.ErrorCodeWebAuthnInvalid):
		writeAppError(w, http.StatusBadRequest, ErrorCode(configcontrol.ErrorCodeWebAuthnInvalid), err.Error())
	case fault.HasCode(err, configcontrol.ErrorCodeInvalidArgument):
		writeAppError(w, http.StatusBadRequest, ErrorCode(configcontrol.ErrorCodeInvalidArgument), err.Error())
	case fault.HasCode(err, configcontrol.ErrorCodePersonaToolsPolicyRequired):
		writeAppError(w, http.StatusBadRequest, ErrorCode(configcontrol.ErrorCodePersonaToolsPolicyRequired), err.Error())
	default:
		writeAppError(w, http.StatusInternalServerError, ErrorCodeUnavailable, err.Error())
	}
}

func matchesIfNoneMatchValues(headerValues []string, etag string) bool {
	for _, hv := range headerValues {
		if matchesIfNoneMatch(hv, etag) {
			return true
		}
	}
	return false
}

func matchesIfNoneMatch(headerVal, etag string) bool {
	target := normalizeWeakETag(etag)
	if target == "" {
		return false
	}
	trimmed := strings.TrimSpace(headerVal)
	if trimmed == "" {
		return false
	}
	if trimmed == "*" {
		return true
	}
	inQuotes := false
	start := 0
	for i := 0; i <= len(trimmed); i++ {
		if i < len(trimmed) {
			if trimmed[i] == '"' && (i == 0 || trimmed[i-1] != '\\') {
				inQuotes = !inQuotes
			}
			if trimmed[i] != ',' || inQuotes {
				continue
			}
		}
		candidate := strings.TrimSpace(trimmed[start:i])
		if candidate == "*" || normalizeWeakETag(candidate) == target {
			return true
		}
		start = i + 1
	}
	return false
}

func normalizeWeakETag(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "W/") || strings.HasPrefix(s, "w/") {
		s = strings.TrimSpace(s[2:])
	}
	return s
}

func (h *Handler) broadcastConfigEvents(ownerID string, res *ConfigApplyResponse) {
	if h.hub == nil || res == nil || strings.TrimSpace(ownerID) == "" {
		return
	}
	updatedPayload, err := json.Marshal(map[string]any{
		"revision":            res.Revision,
		"active_revision":     res.ActiveRevision,
		"global_revision":     res.GlobalRevision,
		"node_local_revision": res.NodeLocalRevision,
		"reloaded_subsystems": res.ReloadedSubsystems,
		"restarting":          res.Restarting,
	})
	if err == nil {
		h.hub.Publish(ownerID, &turn.HubFrame{
			Stream:  turn.HubStreamSystem,
			Type:    wsTypeConfigUpdated,
			Payload: updatedPayload,
		})
	}
	if (res.RestartRequired || res.PendingRestart) && !res.Restarting {
		restartPayload, rErr := json.Marshal(map[string]any{
			"revision":               res.Revision,
			"pending_restart":        true,
			"pending_restart_fields": res.PendingRestartFields,
		})
		if rErr == nil {
			h.hub.Publish(ownerID, &turn.HubFrame{
				Stream:  turn.HubStreamSystem,
				Type:    wsTypeConfigRestartRequired,
				Payload: restartPayload,
			})
		}
	}
}

func (h *Handler) routeConfig(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, rest string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if h.configControl == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "config control plane is unavailable")
		return
	}
	switch {
	case rest == "" && r.Method == http.MethodGet:
		res, err := h.configControl.GetConfig(r.Context(), r.URL.Query().Get("section"))
		if err != nil {
			writeConfigControlError(w, err)
			return
		}
		if res.ETag != "" {
			w.Header().Set("ETag", res.ETag)
			if matchesIfNoneMatchValues(r.Header.Values("If-None-Match"), res.ETag) {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
		writeJSON(w, http.StatusOK, res)

	case rest == "schema" && r.Method == http.MethodGet:
		raw, err := h.configControl.Schema(r.Context())
		if err != nil {
			writeConfigControlError(w, err)
			return
		}
		sum := sha256.Sum256(raw)
		etag := `"` + hex.EncodeToString(sum[:16]) + `"`
		w.Header().Set("ETag", etag)
		w.Header().Set("Content-Type", "application/schema+json")
		if matchesIfNoneMatchValues(r.Header.Values("If-None-Match"), etag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)

	case rest == "validate" && r.Method == http.MethodPost:
		var req ConfigValidateRequest
		if !decodeJSONBody(w, r, &req) {
			return
		}
		res, err := h.configControl.Validate(r.Context(), req)
		if err != nil {
			writeConfigControlError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)

	case rest == "challenge" && r.Method == http.MethodPost:
		var req ConfigChallengeRequest
		if !decodeJSONBody(w, r, &req) {
			return
		}
		ch, err := h.configControl.IssueChallenge(r.Context(), dev, req)
		if err != nil {
			writeConfigControlError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, ch)

	case rest == "apply" && r.Method == http.MethodPost:
		var req ConfigApplyRequest
		if !decodeJSONBody(w, r, &req) {
			return
		}
		res, err := h.configControl.Apply(r.Context(), dev, req)
		if err != nil {
			writeConfigControlError(w, err)
			return
		}
		h.broadcastConfigEvents(dev.OwnerID, res)
		writeJSON(w, http.StatusOK, res)

	case rest == "revisions" && r.Method == http.MethodGet:
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
		revs, err := h.configControl.ListRevisions(r.Context(), limit, before)
		if err != nil {
			writeConfigControlError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"revisions": revs})

	case rest == "rollback" && r.Method == http.MethodPost:
		var req ConfigRollbackRequest
		if !decodeJSONBody(w, r, &req) {
			return
		}
		res, err := h.configControl.Rollback(r.Context(), dev, req)
		if err != nil {
			writeConfigControlError(w, err)
			return
		}
		h.broadcastConfigEvents(dev.OwnerID, res)
		writeJSON(w, http.StatusOK, res)

	case rest == "export" && r.Method == http.MethodGet:
		yamlBytes, rev, err := h.configControl.ExportYAML(r.Context())
		if err != nil {
			writeConfigControlError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/yaml")
		w.Header().Set("X-Aura-Config-Revision", strconv.FormatInt(rev, 10))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(yamlBytes)

	case rest == "import" && r.Method == http.MethodPost:
		var req ConfigImportRequest
		ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
		if strings.HasPrefix(ct, "application/yaml") || strings.HasPrefix(ct, "text/yaml") || strings.HasPrefix(ct, "text/plain") {
			raw, readErr := io.ReadAll(io.LimitReader(r.Body, maxYAMLImportBytes+1))
			if readErr != nil {
				writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "cannot read YAML body")
				return
			}
			if len(raw) > maxYAMLImportBytes {
				writeAppError(w, http.StatusRequestEntityTooLarge, ErrorCodePayloadTooLarge, "YAML import body exceeds size limit")
				return
			}
			req.YAML = string(raw)
			if baseStr := r.URL.Query().Get("base_revision"); baseStr != "" {
				req.BaseRevision, _ = strconv.ParseInt(baseStr, 10, 64)
			}
		} else if !decodeJSONBody(w, r, &req) {
			return
		}
		res, err := h.configControl.ImportYAML(r.Context(), dev, req)
		if err != nil {
			writeConfigControlError(w, err)
			return
		}
		h.broadcastConfigEvents(dev.OwnerID, res)
		writeJSON(w, http.StatusOK, res)

	case rest == "test-connection" && r.Method == http.MethodPost:
		var req TestConnectionRequest
		if !decodeJSONBody(w, r, &req) {
			return
		}
		res, err := h.configControl.TestConnection(r.Context(), dev, &req)
		if err != nil {
			writeConfigControlError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)

	case rest == "discover-models" && r.Method == http.MethodPost:
		var req DiscoverModelsRequest
		if !decodeJSONBody(w, r, &req) {
			return
		}
		res, err := h.configControl.DiscoverModels(r.Context(), dev, &req)
		if err != nil {
			writeConfigControlError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)

	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "unknown config endpoint")
	}
}

func (h *Handler) routeSecrets(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, rest string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if h.configControl == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "config control plane is unavailable")
		return
	}
	switch {
	case rest == "" && r.Method == http.MethodGet:
		items, err := h.configControl.ListSecrets(r.Context())
		if err != nil {
			writeConfigControlError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"secrets": items})

	case rest == "" && r.Method == http.MethodPost:
		var req SecretWriteRequest
		if !decodeJSONBody(w, r, &req) {
			return
		}
		meta, err := h.configControl.PutSecret(r.Context(), dev, req)
		if err != nil {
			writeConfigControlError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, meta)

	case rest == "legacy" && r.Method == http.MethodGet:
		h.handleListLegacySecrets(w, r)

	case rest == "migrate" && r.Method == http.MethodPost:
		h.handleMigrateLegacySecrets(w, r, dev)

	case rest != "" && !strings.Contains(rest, "/") && r.Method == http.MethodDelete:
		var req SecretDeleteRequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(io.LimitReader(r.Body, maxJSONBodyBytes)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "invalid json body")
				return
			}
		}
		if r.URL.Query().Get("force") == "true" {
			req.Force = true
		}
		if err := h.configControl.DeleteSecret(r.Context(), dev, rest, req); err != nil {
			writeConfigControlError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "name": rest})

	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "unknown secrets endpoint")
	}
}

func (h *Handler) handleSystemRestart(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if h.configControl == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "config control plane is unavailable")
		return
	}
	var req SystemRestartRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	res, err := h.configControl.Restart(r.Context(), dev, req)
	if err != nil {
		writeConfigControlError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, res)
}
