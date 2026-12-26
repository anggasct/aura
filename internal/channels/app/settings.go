package appchannel

import (
	"context"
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
	"github.com/anggasct/aura/internal/platform/usage"
)

type UsageSummaryService interface {
	Summary(ctx context.Context, month string) (*usage.CostSummary, error)
	SummaryTop(ctx context.Context, group, month string, limit int) ([]usage.CostTopItem, error)
}

type APIKeyView struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	Prefix         string    `json:"prefix"`
	PrincipalClass string    `json:"principal_class"`
	AgentID        string    `json:"agent_id,omitempty"`
	Scopes         []string  `json:"scopes"`
	CreatedAt      time.Time `json:"created_at"`
	ExpiresAt      string    `json:"expires_at,omitempty"`
	RevokedAt      string    `json:"revoked_at,omitempty"`
	LastUsedAt     string    `json:"last_used_at,omitempty"`
	Status         string    `json:"status"`
}

type APIKeyCreateRequest struct {
	Name           string                     `json:"name"`
	PrincipalClass string                     `json:"principal_class,omitempty"`
	AgentID        string                     `json:"agent_id,omitempty"`
	Scopes         []string                   `json:"scopes,omitempty"`
	ExpiresAt      string                     `json:"expires_at,omitempty"`
	UnlockProof    *configcontrol.UnlockProof `json:"unlock_proof,omitempty"`
}

type APIKeyCreateResponse struct {
	Key   APIKeyView `json:"key"`
	Token string     `json:"token"`
}

type APIKeyDeleteRequest struct {
	UnlockProof *configcontrol.UnlockProof `json:"unlock_proof,omitempty"`
}

type APIKeyManager interface {
	ListAPIKeys(ctx context.Context) ([]APIKeyView, error)
	CreateAPIKey(ctx context.Context, dev *appdevice.Device, req *APIKeyCreateRequest) (*APIKeyCreateResponse, error)
	DeleteAPIKey(ctx context.Context, dev *appdevice.Device, id string, proof *configcontrol.UnlockProof) error
}

func (h *Handler) handleGetSettings(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if h.configControl == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "config control plane is unavailable")
		return
	}
	canEdit := dev != nil && dev.HasCapability(appdevice.CapabilityConfigAdmin)
	res, err := h.configControl.GetSettings(r.Context(), canEdit)
	if err != nil {
		writeConfigControlError(w, err)
		return
	}
	if dev != nil {
		tier := strings.TrimSpace(dev.NotificationTier)
		if tier == "" {
			tier = appdevice.NotificationTierNeedsMe
		}
		relaySt := h.RelayStatus()
		res.Device = &SettingsDeviceState{
			DeviceID:         dev.ID,
			Name:             dev.Name,
			Platform:         dev.Platform,
			NotificationTier: tier,
			PushRegistered:   dev.PushProvider != "" && dev.PushTarget != "",
			PushProvider:     dev.PushProvider,
			RelayEnabled:     relaySt.Enabled,
			RelayConnected:   relaySt.State == "connected",
		}
	}
	if !canEdit {
		res.SettingsPages = filterSettingsPagesForViewOnly(res.SettingsPages)
	}
	res.CanEdit = canEdit
	writeJSON(w, http.StatusOK, res)
}

func filterSettingsPagesForViewOnly(pages []SettingsPage) []SettingsPage {
	if len(pages) == 0 {
		return pages
	}
	out := make([]SettingsPage, 0, len(pages))
	for i := range pages {
		p := pages[i]
		groups := make([]SettingsPageGroup, 0, len(p.Groups))
		for j := range p.Groups {
			g := p.Groups[j]
			rows := make([]SettingsPageRow, 0, len(g.Rows))
			for k := range g.Rows {
				row := g.Rows[k]
				switch row.AdvancedSubpage {
				case "keys", "developers", "all":
					continue
				}
				rows = append(rows, row)
			}
			if len(rows) > 0 {
				g.Rows = rows
				groups = append(groups, g)
			}
		}
		p.Groups = groups
		out = append(out, p)
	}
	return out
}

func (h *Handler) handleGetSurfaceIA(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if h.configControl == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "config control plane is unavailable")
		return
	}
	ia, err := h.configControl.SurfaceIA(r.Context())
	if err != nil {
		writeConfigControlError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ia)
}

func (h *Handler) routeUsage(w http.ResponseWriter, r *http.Request, rest string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if h.usageSummary == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "usage summary service is unavailable")
		return
	}
	switch {
	case rest == "summary" && r.Method == http.MethodGet:
		month := strings.TrimSpace(r.URL.Query().Get("month"))
		summary, err := h.usageSummary.Summary(r.Context(), month)
		if err != nil {
			if fault.HasCode(err, usage.ErrorCodeInvalidArgument) {
				writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, err.Error())
				return
			}
			writeFaultError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, summary)

	case strings.HasPrefix(rest, "summary/") && strings.HasSuffix(rest, "/top") && r.Method == http.MethodGet:
		group := strings.TrimSuffix(strings.TrimPrefix(rest, "summary/"), "/top")
		if group == "" || strings.Contains(group, "/") {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "unknown usage group")
			return
		}
		month := strings.TrimSpace(r.URL.Query().Get("month"))
		limit := 10
		if rawLimit := strings.TrimSpace(r.URL.Query().Get("limit")); rawLimit != "" {
			parsed, parseErr := strconv.Atoi(rawLimit)
			if parseErr != nil || parsed <= 0 {
				writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "limit must be a positive integer")
				return
			}
			limit = parsed
		}
		items, err := h.usageSummary.SummaryTop(r.Context(), group, month, limit)
		if err != nil {
			if fault.HasCode(err, usage.ErrorCodeInvalidArgument) {
				writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, err.Error())
				return
			}
			writeFaultError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			Group string              `json:"group"`
			Month string              `json:"month,omitempty"`
			Items []usage.CostTopItem `json:"items"`
		}{
			Group: group,
			Month: month,
			Items: items,
		})

	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "unknown usage endpoint")
	}
}

func (h *Handler) routeAPIKeys(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, rest string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if h.apiKeys == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "api key management is unavailable")
		return
	}
	switch {
	case rest == "" && r.Method == http.MethodGet:
		keys, err := h.apiKeys.ListAPIKeys(r.Context())
		if err != nil {
			writeConfigControlError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"api_keys": keys})

	case rest == "" && r.Method == http.MethodPost:
		var req APIKeyCreateRequest
		if !decodeJSONBody(w, r, &req) {
			return
		}
		res, err := h.apiKeys.CreateAPIKey(r.Context(), dev, &req)
		if err != nil {
			writeConfigControlError(w, err)
			return
		}
		h.broadcastSettingsChanged(dev.OwnerID, "api_keys", 0)
		writeJSON(w, http.StatusCreated, res)

	case rest != "" && !strings.Contains(rest, "/") && r.Method == http.MethodDelete:
		var req APIKeyDeleteRequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(io.LimitReader(r.Body, maxJSONBodyBytes)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "invalid json body")
				return
			}
		}
		if err := h.apiKeys.DeleteAPIKey(r.Context(), dev, rest, req.UnlockProof); err != nil {
			writeConfigControlError(w, err)
			return
		}
		h.broadcastSettingsChanged(dev.OwnerID, "api_keys", 0)
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": rest})

	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "unknown api-keys endpoint")
	}
}
