package appchannel

import (
	"net/http"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
)

type LegacyFileSecretItem struct {
	SourceID           string   `json:"source_id"`
	DisplayPath        string   `json:"display_path"`
	Basename           string   `json:"basename"`
	ConfigPaths        []string `json:"config_paths"`
	SuggestedVaultName string   `json:"suggested_vault_name"`
	AlreadyInVault     bool     `json:"already_in_vault"`
	Status             string   `json:"status"`
	FileFingerprint    string   `json:"file_fingerprint,omitempty"`
	ContentSHA256      string   `json:"content_sha256,omitempty"`
	SourceLayer        string   `json:"source_layer"`
	Locked             bool     `json:"locked"`
	TestKind           string   `json:"test_kind,omitempty"`
	TestProvider       string   `json:"test_provider,omitempty"`
}

type LegacySecretsResponse struct {
	Count int                    `json:"count"`
	Items []LegacyFileSecretItem `json:"items"`
}

type SecretMigrateItemRequest struct {
	SourceID              string `json:"source_id"`
	TargetVaultName       string `json:"target_vault_name"`
	MeshScope             string `json:"mesh_scope"`
	ExpectedContentSHA256 string `json:"expected_content_sha256"`
}

type SecretMigrateRequest struct {
	BaseRevision       int64                      `json:"base_revision"`
	Items              []SecretMigrateItemRequest `json:"items"`
	VerifyConnectivity *bool                      `json:"verify_connectivity,omitempty"`
	UnlockProof        *configcontrol.UnlockProof `json:"unlock_proof,omitempty"`
}

type SecretMigrateConnectivity struct {
	Tested    bool   `json:"tested"`
	OK        bool   `json:"ok"`
	Status    int    `json:"status,omitempty"`
	LatencyMS int64  `json:"latency_ms,omitempty"`
	Message   string `json:"message,omitempty"`
}

type SecretShredGuidance struct {
	DisplayPath         string `json:"display_path"`
	LinuxCmd            string `json:"linux_cmd"`
	MacOSCmd            string `json:"macos_cmd"`
	CLICmd              string `json:"cli_cmd"`
	YAMLCleanupRequired bool   `json:"yaml_cleanup_required"`
}

type SecretMigrateItemResult struct {
	SourceID        string                     `json:"source_id"`
	TargetVaultName string                     `json:"target_vault_name"`
	Fingerprint     string                     `json:"fingerprint"`
	MeshScope       string                     `json:"mesh_scope"`
	ConfigPaths     []string                   `json:"config_paths"`
	Connectivity    *SecretMigrateConnectivity `json:"connectivity,omitempty"`
	ShredGuidance   SecretShredGuidance        `json:"shred_guidance"`
}

type SecretMigrateResponse struct {
	Revision           int64                     `json:"revision"`
	ActiveRevision     int64                     `json:"active_revision"`
	GlobalRevision     int64                     `json:"global_revision"`
	NodeLocalRevision  int64                     `json:"node_local_revision"`
	ReloadedSubsystems []string                  `json:"reloaded_subsystems,omitempty"`
	Migrated           []SecretMigrateItemResult `json:"migrated"`
}

func (h *Handler) handleListLegacySecrets(w http.ResponseWriter, r *http.Request) {
	res, err := h.configControl.ListLegacySecrets(r.Context())
	if err != nil {
		writeConfigControlError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleMigrateLegacySecrets(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	var req SecretMigrateRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	res, err := h.configControl.MigrateLegacySecrets(r.Context(), dev, &req)
	if err != nil {
		writeConfigControlError(w, err)
		return
	}
	h.broadcastConfigEvents(dev.OwnerID, &ConfigApplyResponse{
		Revision:           res.Revision,
		ActiveRevision:     res.ActiveRevision,
		GlobalRevision:     res.GlobalRevision,
		NodeLocalRevision:  res.NodeLocalRevision,
		ReloadedSubsystems: res.ReloadedSubsystems,
	})
	writeJSON(w, http.StatusOK, res)
}
