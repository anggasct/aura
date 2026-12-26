package appchannel

import (
	"context"
	"net/http"
	"strings"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/storage"
)

type BackupPlan struct {
	BackupAt        string `json:"backup_at"`
	BackupEvery     string `json:"backup_every"`
	BackupRetention int    `json:"backup_retention"`
}

type BackupListResponse struct {
	Backups   []storage.BackupSetSummary `json:"backups"`
	Plan      BackupPlan                 `json:"plan"`
	DataEpoch int64                      `json:"data_epoch"`
}

type BackupCreateResponse struct {
	Backup storage.BackupSetSummary `json:"backup"`
}

type BackupPlanRequest struct {
	BackupAt        string `json:"backup_at"`
	BackupEvery     string `json:"backup_every"`
	BackupRetention int    `json:"backup_retention"`
}

type BackupPlanResponse struct {
	Plan BackupPlan `json:"plan"`
}

type BackupGoBackRequest struct {
	ManifestSHA256 string                     `json:"manifest_sha256"`
	UnlockProof    *configcontrol.UnlockProof `json:"unlock_proof"`
}

type BackupUndoGoBackRequest struct {
	BackupID       string                     `json:"backup_id,omitempty"`
	ManifestSHA256 string                     `json:"manifest_sha256"`
	UnlockProof    *configcontrol.UnlockProof `json:"unlock_proof"`
}

type BackupGoBackAcceptedResponse struct {
	Accepted       bool                `json:"accepted"`
	BackupID       string              `json:"backup_id"`
	BeforeBackupID string              `json:"before_backup_id,omitempty"`
	Mode           storage.RestoreMode `json:"mode"`
	Restarting     bool                `json:"restarting"`
}

type BackupGoingBackStatusResponse struct {
	Active bool                  `json:"active"`
	State  *storage.RestoreState `json:"state,omitempty"`
}

type BackupService interface {
	ListBackups(ctx context.Context) (BackupListResponse, error)
	CreateBackup(ctx context.Context) (BackupCreateResponse, error)
	UpdateBackupPlan(ctx context.Context, dev *appdevice.Device, req BackupPlanRequest) (BackupPlanResponse, error)
	PreviewBackup(ctx context.Context, backupID string) (storage.RestorePreview, error)
	StartGoBack(ctx context.Context, dev *appdevice.Device, backupID string, req BackupGoBackRequest) (BackupGoBackAcceptedResponse, error)
	StartUndoGoBack(ctx context.Context, dev *appdevice.Device, req BackupUndoGoBackRequest) (BackupGoBackAcceptedResponse, error)
	GoingBackStatus(ctx context.Context) (BackupGoingBackStatusResponse, error)
	IsGoingBack() bool
	CurrentDataEpoch(ctx context.Context) int64
}

func (h *Handler) currentDataEpoch(ctx context.Context) int64 {
	if h.backups != nil {
		if ep := h.backups.CurrentDataEpoch(ctx); ep > 0 {
			return ep
		}
	}
	if h.hub != nil {
		if ep := h.hub.DataEpoch(); ep > 0 {
			return ep
		}
	}
	return 1
}

func (h *Handler) routeBackups(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, tail string) {
	if h.backups == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "backup service is unavailable")
		return
	}
	trimmed := strings.TrimPrefix(tail, "/")
	switch {
	case trimmed == "" && r.Method == http.MethodGet:
		if !dev.HasCapability(appdevice.CapabilityChat) && !dev.HasCapability(appdevice.CapabilityConfigAdmin) {
			writeAppError(w, http.StatusForbidden, ErrorCodeCapabilityDenied, "device lacks chat or config_admin capability")
			return
		}
		resp, err := h.backups.ListBackups(r.Context())
		if err != nil {
			writeBackupError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, resp)
		return

	case trimmed == "" && r.Method == http.MethodPost:
		if !dev.HasCapability(appdevice.CapabilityChat) && !dev.HasCapability(appdevice.CapabilityConfigAdmin) {
			writeAppError(w, http.StatusForbidden, ErrorCodeCapabilityDenied, "device lacks chat or config_admin capability")
			return
		}
		resp, err := h.backups.CreateBackup(r.Context())
		if err != nil {
			writeBackupError(w, err)
			return
		}
		writeJSON(w, http.StatusAccepted, resp)
		return

	case trimmed == "plan" && r.Method == http.MethodPut:
		if !requireOwnerConfigAdmin(w, dev) {
			return
		}
		var req BackupPlanRequest
		if !decodeJSONBody(w, r, &req) {
			return
		}
		resp, err := h.backups.UpdateBackupPlan(r.Context(), dev, req)
		if err != nil {
			writeBackupError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, resp)
		return

	case trimmed == "going-back" && r.Method == http.MethodGet:
		if !dev.HasCapability(appdevice.CapabilityChat) && !dev.HasCapability(appdevice.CapabilityConfigAdmin) {
			writeAppError(w, http.StatusForbidden, ErrorCodeCapabilityDenied, "device lacks chat or config_admin capability")
			return
		}
		resp, err := h.backups.GoingBackStatus(r.Context())
		if err != nil {
			writeBackupError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, resp)
		return

	case trimmed == "undo-going-back" && r.Method == http.MethodPost:
		if !requireOwnerConfigAdmin(w, dev) {
			return
		}
		var req BackupUndoGoBackRequest
		if !decodeJSONBody(w, r, &req) {
			return
		}
		resp, err := h.backups.StartUndoGoBack(r.Context(), dev, req)
		if err != nil {
			writeBackupError(w, err)
			return
		}
		writeJSON(w, http.StatusAccepted, resp)
		return
	}

	parts := strings.Split(trimmed, "/")
	if len(parts) == 2 && parts[0] != "" && !strings.Contains(parts[0], "..") {
		backupID := parts[0]
		action := parts[1]
		switch {
		case action == "look" && r.Method == http.MethodPost:
			if !requireOwnerConfigAdmin(w, dev) {
				return
			}
			preview, err := h.backups.PreviewBackup(r.Context(), backupID)
			if err != nil {
				writeBackupError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, preview)
			return

		case action == "go-back" && r.Method == http.MethodPost:
			if !requireOwnerConfigAdmin(w, dev) {
				return
			}
			var req BackupGoBackRequest
			if !decodeJSONBody(w, r, &req) {
				return
			}
			resp, err := h.backups.StartGoBack(r.Context(), dev, backupID, req)
			if err != nil {
				writeBackupError(w, err)
				return
			}
			writeJSON(w, http.StatusAccepted, resp)
			return
		}
	}

	writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "unknown backup route")
}

func writeBackupError(w http.ResponseWriter, err error) {
	switch {
	case fault.HasCode(err, storage.ErrorCodeInsufficientSpace):
		writeAppError(w, http.StatusInsufficientStorage, ErrorCodeInsufficientSpace, err.Error())
	case fault.HasCode(err, storage.ErrorCodeBackupDamaged), fault.HasCode(err, storage.ErrorCodeBackupInvalid):
		writeAppError(w, http.StatusUnprocessableEntity, ErrorCodeBackupDamaged, err.Error())
	case fault.HasCode(err, storage.ErrorCodeSchemaNewer):
		writeAppError(w, http.StatusConflict, ErrorCodeSchemaNewer, err.Error())
	case fault.HasCode(err, storage.ErrorCodeRestoreBusy):
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeGoingBack, err.Error())
	case fault.HasCode(err, configcontrol.ErrorCodeUnlockRequired):
		writeAppError(w, http.StatusForbidden, ErrorCodeUnlockRequired, err.Error())
	case fault.HasCode(err, configcontrol.ErrorCodeUnlockInvalid):
		writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofInvalid, err.Error())
	case fault.HasCode(err, storage.ErrorCodeInvalidArgument):
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, err.Error())
	default:
		writeFaultError(w, err)
	}
}
