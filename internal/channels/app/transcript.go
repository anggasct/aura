package appchannel

import (
	"context"
	"net/http"
	"strings"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/turn"
)

// SessionExport is a chat as a file the owner can keep. HasPrivateWork tells
// the client to warn before it saves.
type SessionExport struct {
	SessionID      string `json:"session_id"`
	Title          string `json:"title"`
	Markdown       string `json:"markdown"`
	HasPrivateWork bool   `json:"has_private_work"`
	Truncated      bool   `json:"truncated"`
}

type SessionExporter interface {
	ExportSession(ctx context.Context, ownerID, sessionID string) (SessionExport, error)
}

func (h *Handler) handleSessionTranscript(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, sessionID string) {
	if h.sessionExporter == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "saving a chat is unavailable")
		return
	}
	if sessionID == "" {
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "session endpoint not found")
		return
	}
	if turn.IsReservedSessionID(sessionID) {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "internal session events cannot be accessed directly")
		return
	}
	if format := strings.TrimSpace(r.URL.Query().Get("format")); format != "" && format != "markdown" {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "format must be markdown")
		return
	}
	export, err := h.sessionExporter.ExportSession(r.Context(), dev.OwnerID, sessionID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	writeJSON(w, http.StatusOK, export)
}
