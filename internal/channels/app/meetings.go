package appchannel

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	maxMeetingAudioChunkBytes  = 640 * 1024
	maxMeetingAudioRequestSize = 644 * 1024
)

type MeetingService interface {
	GetCapabilities(ctx context.Context, ownerID string) (any, error)
	GetDisclosure(ctx context.Context, private bool, locale string) (any, error)
	ListUpcoming(ctx context.Context, ownerID string, hours int) (any, error)
	IgnoreUpcoming(ctx context.Context, ownerID string, body json.RawMessage) error
	StartMeeting(ctx context.Context, ownerID string, body json.RawMessage) (any, error)
	ListMeetings(ctx context.Context, ownerID string, limit int, projectID, query string) (any, error)
	GetMeeting(ctx context.Context, ownerID, meetingID string) (any, error)
	UpdateMeeting(ctx context.Context, ownerID, meetingID string, body json.RawMessage) (any, error)
	GetDeletePreview(ctx context.Context, ownerID, meetingID string) (any, error)
	EraseMeeting(ctx context.Context, ownerID, meetingID string) (any, error)
	IngestAudioChunk(ctx context.Context, ownerID, deviceID, meetingID string, metaRaw json.RawMessage, audio []byte) (any, error)
	Heartbeat(ctx context.Context, ownerID, deviceID, meetingID string) error
	PauseMeeting(ctx context.Context, ownerID, meetingID, reason string) (any, error)
	ResumeMeeting(ctx context.Context, ownerID, meetingID string, reconfirmed bool, disclosureHash string) (any, error)
	ExtendMeeting(ctx context.Context, ownerID, meetingID string) (any, error)
	StopMeeting(ctx context.Context, ownerID, meetingID, reason string) (any, error)
	ResolveObjectionDisposition(ctx context.Context, ownerID, meetingID, disposition string) (any, error)
	GetTranscript(ctx context.Context, ownerID, meetingID string, fromSeq int64, limit int) (any, error)
	CreateNoteItem(ctx context.Context, ownerID, meetingID string, body json.RawMessage) (any, error)
	UpdateNoteItem(ctx context.Context, ownerID, meetingID, itemID string, body json.RawMessage) (any, error)
	DeleteNoteItem(ctx context.Context, ownerID, meetingID, itemID string) error
	RenameSpeaker(ctx context.Context, ownerID, meetingID, speakerLabel, displayName string, isOwner *bool) (any, error)
	AskPrivateQuestion(ctx context.Context, ownerID, meetingID, question string) (any, error)
	UpdateFollowUpDraft(ctx context.Context, ownerID, meetingID, draftID string, body json.RawMessage) (any, error)
	RequestFollowUpSend(ctx context.Context, ownerID, meetingID, draftID string) (any, error)
	ApplyOwnerFollowUp(ctx context.Context, ownerID, meetingID, draftID string) (any, error)
}

func setMeetingSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

func requireOwnerMeetingDevice(w http.ResponseWriter, dev *appdevice.Device) bool {
	setMeetingSecurityHeaders(w)
	if dev == nil || dev.PrincipalClass != string(principal.ClassOwner) {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "meetings require an owner device")
		return false
	}
	return true
}

func requireMeetingCap(w http.ResponseWriter, dev *appdevice.Device, caps ...string) bool {
	for _, capName := range caps {
		if !dev.HasCapability(capName) {
			writeAppError(w, http.StatusForbidden, ErrorCodeCapabilityDenied, "missing required capability: "+capName)
			return false
		}
	}
	return true
}

func writeMeetingErr(w http.ResponseWriter, err error) {
	setMeetingSecurityHeaders(w)
	codeStr := wsErrorCode(err, string(ErrorCodeUnavailable))
	switch codeStr {
	case "meeting_consent_required", "invalid_argument", "meeting_retain_audio_disallowed":
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"code": codeStr, "message": err.Error()}})
	case "meeting_owner_only", "meeting_device_not_permitted", "meeting_listener_mismatch", "meeting_confidential_local_only", "meeting_approval_required":
		writeJSON(w, http.StatusForbidden, map[string]any{"error": map[string]any{"code": codeStr, "message": err.Error()}})
	case "meeting_not_found":
		writeJSON(w, http.StatusNotFound, map[string]any{"error": map[string]any{"code": codeStr, "message": err.Error()}})
	case "meeting_local_stt_missing",
		"meeting_local_llm_missing",
		"meeting_stt_missing",
		"meeting_disclosure_stale",
		"meeting_bot_unsupported",
		"meeting_bot_rejected",
		"meeting_not_capturing",
		"meeting_max_duration_reached",
		"meeting_draft_payload_changed",
		"note_revision_conflict",
		"meeting_conflict",
		"meeting_duration_exceeded",
		"meeting_budget_exceeded":
		writeJSON(w, http.StatusConflict, map[string]any{"error": map[string]any{"code": codeStr, "message": err.Error()}})
	case "payload_too_large":
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"error": map[string]any{"code": codeStr, "message": err.Error()}})
	case "meeting_disabled":
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": map[string]any{"code": codeStr, "message": err.Error()}})
	default:
		status := http.StatusInternalServerError
		if fault.HasCode(err, ErrorCodeUnavailable) || codeStr == "meeting_unavailable" {
			status = http.StatusServiceUnavailable
		}
		writeJSON(w, status, map[string]any{"error": map[string]any{"code": codeStr, "message": err.Error()}})
	}
}

func (h *Handler) handleMeetingsRoot(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	if !requireOwnerMeetingDevice(w, dev) {
		return
	}
	if !requireMeetingCap(w, dev, appdevice.CapabilityChat) {
		return
	}
	if h.meetings == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "meetings service is unavailable")
		return
	}
	switch r.Method {
	case http.MethodPost:
		var raw json.RawMessage
		if !decodeJSONBody(w, r, &raw) {
			return
		}
		var peek struct {
			ListenerKind string `json:"listener_kind"`
		}
		_ = json.Unmarshal(raw, &peek)
		if strings.TrimSpace(peek.ListenerKind) == "browser" {
			if !requireMeetingCap(w, dev, appdevice.CapabilityVoice) {
				return
			}
		}
		res, err := h.meetings.StartMeeting(r.Context(), dev.OwnerID, raw)
		if err != nil {
			writeMeetingErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, res)
	case http.MethodGet:
		limit := 50
		if rawLimit := strings.TrimSpace(r.URL.Query().Get("limit")); rawLimit != "" {
			parsed, err := strconv.Atoi(rawLimit)
			if err != nil || parsed < 1 || parsed > 200 {
				writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "limit must be between 1 and 200")
				return
			}
			limit = parsed
		}
		projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
		query := strings.TrimSpace(r.URL.Query().Get("q"))
		res, err := h.meetings.ListMeetings(r.Context(), dev.OwnerID, limit, projectID, query)
		if err != nil {
			writeMeetingErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"meetings": res})
	default:
		writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "method not allowed")
	}
}

func (h *Handler) routeMeetings(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, tail string) {
	if !requireOwnerMeetingDevice(w, dev) {
		return
	}
	if h.meetings == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "meetings service is unavailable")
		return
	}
	parts := strings.Split(strings.Trim(tail, "/"), "/")
	if len(parts) == 0 || strings.TrimSpace(parts[0]) == "" {
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "meeting id is required")
		return
	}

	if len(parts) == 1 {
		switch parts[0] {
		case "capabilities":
			if !requireMeetingCap(w, dev, appdevice.CapabilityChat) {
				return
			}
			if r.Method != http.MethodGet {
				writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "method not allowed")
				return
			}
			res, err := h.meetings.GetCapabilities(r.Context(), dev.OwnerID)
			if err != nil {
				writeMeetingErr(w, err)
				return
			}
			writeJSON(w, http.StatusOK, res)
			return
		case "disclosure":
			if !requireMeetingCap(w, dev, appdevice.CapabilityChat) {
				return
			}
			if r.Method != http.MethodGet {
				writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "method not allowed")
				return
			}
			privateVal := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("private")), "true")
			locale := strings.TrimSpace(r.URL.Query().Get("locale"))
			res, err := h.meetings.GetDisclosure(r.Context(), privateVal, locale)
			if err != nil {
				writeMeetingErr(w, err)
				return
			}
			writeJSON(w, http.StatusOK, res)
			return
		case "upcoming":
			if !requireMeetingCap(w, dev, appdevice.CapabilityChat) {
				return
			}
			if r.Method != http.MethodGet {
				writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "method not allowed")
				return
			}
			hours := 12
			if rawHours := strings.TrimSpace(r.URL.Query().Get("hours")); rawHours != "" {
				parsed, err := strconv.Atoi(rawHours)
				if err != nil || parsed < 1 || parsed > 168 {
					writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "hours must be between 1 and 168")
					return
				}
				hours = parsed
			}
			res, err := h.meetings.ListUpcoming(r.Context(), dev.OwnerID, hours)
			if err != nil {
				writeMeetingErr(w, err)
				return
			}
			writeJSON(w, http.StatusOK, res)
			return
		case "ignore":
			if !requireMeetingCap(w, dev, appdevice.CapabilityChat) {
				return
			}
			if r.Method != http.MethodPost {
				writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "method not allowed")
				return
			}
			var raw json.RawMessage
			if !decodeJSONBody(w, r, &raw) {
				return
			}
			if err := h.meetings.IgnoreUpcoming(r.Context(), dev.OwnerID, raw); err != nil {
				writeMeetingErr(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ignored": true})
			return
		}
	}

	meetingID := parts[0]
	if len(parts) == 1 {
		if !requireMeetingCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		switch r.Method {
		case http.MethodGet:
			res, err := h.meetings.GetMeeting(r.Context(), dev.OwnerID, meetingID)
			if err != nil {
				writeMeetingErr(w, err)
				return
			}
			writeJSON(w, http.StatusOK, res)
		case http.MethodPatch:
			var raw json.RawMessage
			if !decodeJSONBody(w, r, &raw) {
				return
			}
			res, err := h.meetings.UpdateMeeting(r.Context(), dev.OwnerID, meetingID, raw)
			if err != nil {
				writeMeetingErr(w, err)
				return
			}
			writeJSON(w, http.StatusOK, res)
		case http.MethodDelete:
			res, err := h.meetings.EraseMeeting(r.Context(), dev.OwnerID, meetingID)
			if err != nil {
				writeMeetingErr(w, err)
				return
			}
			writeJSON(w, http.StatusOK, res)
		default:
			writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "method not allowed")
		}
		return
	}

	switch parts[1] {
	case "delete-preview":
		if !requireMeetingCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		if r.Method != http.MethodGet || len(parts) != 2 {
			writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "method not allowed")
			return
		}
		res, err := h.meetings.GetDeletePreview(r.Context(), dev.OwnerID, meetingID)
		if err != nil {
			writeMeetingErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	case "audio-chunks":
		hasBrowserAudioCap := dev.HasCapability(appdevice.CapabilityChat) && dev.HasCapability(appdevice.CapabilityVoice)
		hasNodeCap := dev.HasCapability(appdevice.CapabilityNodes)
		if !hasBrowserAudioCap && !hasNodeCap {
			writeAppError(w, http.StatusForbidden, ErrorCodeCapabilityDenied, "missing required capability for audio upload")
			return
		}
		if r.Method != http.MethodPost || len(parts) != 2 {
			writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "method not allowed")
			return
		}
		h.handleMeetingAudioChunkUpload(w, r, dev, meetingID)
	case "heartbeat":
		hasBrowserAudioCap := dev.HasCapability(appdevice.CapabilityChat) && dev.HasCapability(appdevice.CapabilityVoice)
		hasNodeCap := dev.HasCapability(appdevice.CapabilityNodes)
		if !hasBrowserAudioCap && !hasNodeCap {
			writeAppError(w, http.StatusForbidden, ErrorCodeCapabilityDenied, "missing required capability for meeting heartbeat")
			return
		}
		if r.Method != http.MethodPost || len(parts) != 2 {
			writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "method not allowed")
			return
		}
		if err := h.meetings.Heartbeat(r.Context(), dev.OwnerID, dev.ID, meetingID); err != nil {
			writeMeetingErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case "pause":
		if !requireMeetingCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		if r.Method != http.MethodPost || len(parts) != 2 {
			writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "method not allowed")
			return
		}
		var body struct {
			Reason string `json:"reason"`
		}
		if r.ContentLength != 0 {
			if !decodeJSONBody(w, r, &body) {
				return
			}
		}
		res, err := h.meetings.PauseMeeting(r.Context(), dev.OwnerID, meetingID, body.Reason)
		if err != nil {
			writeMeetingErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	case "resume":
		if !requireMeetingCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		if r.Method != http.MethodPost || len(parts) != 2 {
			writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "method not allowed")
			return
		}
		var body struct {
			Reconfirmed    bool   `json:"reconfirmed"`
			DisclosureHash string `json:"disclosure_hash"`
		}
		if r.ContentLength != 0 {
			if !decodeJSONBody(w, r, &body) {
				return
			}
		}
		res, err := h.meetings.ResumeMeeting(r.Context(), dev.OwnerID, meetingID, body.Reconfirmed, body.DisclosureHash)
		if err != nil {
			writeMeetingErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	case "extend":
		if !requireMeetingCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		if r.Method != http.MethodPost || len(parts) != 2 {
			writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "method not allowed")
			return
		}
		res, err := h.meetings.ExtendMeeting(r.Context(), dev.OwnerID, meetingID)
		if err != nil {
			writeMeetingErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	case "stop":
		if !requireMeetingCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		if r.Method != http.MethodPost || len(parts) != 2 {
			writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "method not allowed")
			return
		}
		var body struct {
			Reason string `json:"reason"`
		}
		if r.ContentLength != 0 {
			if !decodeJSONBody(w, r, &body) {
				return
			}
		}
		res, err := h.meetings.StopMeeting(r.Context(), dev.OwnerID, meetingID, body.Reason)
		if err != nil {
			writeMeetingErr(w, err)
			return
		}
		status := http.StatusAccepted
		if strings.TrimSpace(body.Reason) == "participant_objection" {
			status = http.StatusOK
		}
		writeJSON(w, status, res)
	case "objection-disposition":
		if !requireMeetingCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		if r.Method != http.MethodPost || len(parts) != 2 {
			writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "method not allowed")
			return
		}
		var body struct {
			Disposition string `json:"disposition"`
		}
		if !decodeJSONBody(w, r, &body) {
			return
		}
		res, err := h.meetings.ResolveObjectionDisposition(r.Context(), dev.OwnerID, meetingID, body.Disposition)
		if err != nil {
			writeMeetingErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	case "transcript":
		if !requireMeetingCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		if r.Method != http.MethodGet || len(parts) != 2 {
			writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "method not allowed")
			return
		}
		var fromSeq int64 = 1
		if rawFrom := strings.TrimSpace(r.URL.Query().Get("from_seq")); rawFrom != "" {
			parsed, err := strconv.ParseInt(rawFrom, 10, 64)
			if err != nil || parsed < 0 {
				writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "invalid from_seq")
				return
			}
			fromSeq = parsed
		}
		limit := 200
		if rawLimit := strings.TrimSpace(r.URL.Query().Get("limit")); rawLimit != "" {
			parsed, err := strconv.Atoi(rawLimit)
			if err != nil || parsed < 1 || parsed > 1000 {
				writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "limit must be between 1 and 1000")
				return
			}
			limit = parsed
		}
		res, err := h.meetings.GetTranscript(r.Context(), dev.OwnerID, meetingID, fromSeq, limit)
		if err != nil {
			writeMeetingErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"segments": res})
	case "notes":
		if !requireMeetingCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		h.routeMeetingNotes(w, r, dev, meetingID, parts[2:])
	case "speakers":
		if !requireMeetingCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		if r.Method != http.MethodPatch || len(parts) != 3 {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "speaker endpoint not found")
			return
		}
		label, err := url.PathUnescape(parts[2])
		if err != nil || strings.TrimSpace(label) == "" {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "invalid speaker label")
			return
		}
		var body struct {
			DisplayName string `json:"display_name"`
			IsOwner     *bool  `json:"is_owner,omitempty"`
		}
		if !decodeJSONBody(w, r, &body) {
			return
		}
		res, err := h.meetings.RenameSpeaker(r.Context(), dev.OwnerID, meetingID, label, body.DisplayName, body.IsOwner)
		if err != nil {
			writeMeetingErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	case "ask":
		if !requireMeetingCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		if r.Method != http.MethodPost || len(parts) != 2 {
			writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "method not allowed")
			return
		}
		var body struct {
			Question string `json:"question"`
		}
		if !decodeJSONBody(w, r, &body) {
			return
		}
		res, err := h.meetings.AskPrivateQuestion(r.Context(), dev.OwnerID, meetingID, body.Question)
		if err != nil {
			writeMeetingErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	case "drafts":
		h.routeMeetingDrafts(w, r, dev, meetingID, parts[2:])
	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "meeting endpoint not found")
	}
}

func (h *Handler) handleMeetingAudioChunkUpload(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, meetingID string) {
	r.Body = http.MaxBytesReader(w, r.Body, maxMeetingAudioRequestSize)
	mr, err := r.MultipartReader()
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeAppError(w, http.StatusRequestEntityTooLarge, ErrorCodePayloadTooLarge, "audio chunk request exceeds 644 KiB limit")
			return
		}
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "expected multipart/form-data request")
		return
	}
	var metaRaw json.RawMessage
	var audioBytes []byte
	defer func() {
		if len(audioBytes) > 0 {
			clear(audioBytes)
		}
	}()
	for {
		part, pErr := mr.NextPart()
		if errors.Is(pErr, io.EOF) {
			break
		}
		if pErr != nil {
			var maxErr *http.MaxBytesError
			if errors.As(pErr, &maxErr) {
				writeAppError(w, http.StatusRequestEntityTooLarge, ErrorCodePayloadTooLarge, "audio chunk request exceeds 644 KiB limit")
				return
			}
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "failed to read multipart audio chunk")
			return
		}
		name := part.FormName()
		switch name {
		case "meta":
			data, rErr := io.ReadAll(io.LimitReader(part, 8192))
			_ = part.Close()
			if rErr != nil {
				writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "failed to read meta part")
				return
			}
			metaRaw = json.RawMessage(data)
		case "audio":
			data, rErr := io.ReadAll(io.LimitReader(part, maxMeetingAudioChunkBytes+1))
			_ = part.Close()
			if rErr != nil {
				clear(data)
				var maxErr *http.MaxBytesError
				if errors.As(rErr, &maxErr) {
					writeAppError(w, http.StatusRequestEntityTooLarge, ErrorCodePayloadTooLarge, "audio chunk payload exceeds 640 KiB limit")
					return
				}
				writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "failed to read audio part")
				return
			}
			if len(data) > maxMeetingAudioChunkBytes {
				clear(data)
				writeAppError(w, http.StatusRequestEntityTooLarge, ErrorCodePayloadTooLarge, "audio chunk payload exceeds 640 KiB limit")
				return
			}
			audioBytes = data
		default:
			_ = part.Close()
		}
	}
	if len(metaRaw) == 0 || !json.Valid(metaRaw) {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "meta JSON part is required")
		return
	}
	if len(audioBytes) == 0 {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "audio binary part is required")
		return
	}
	res, err := h.meetings.IngestAudioChunk(r.Context(), dev.OwnerID, dev.ID, meetingID, metaRaw, audioBytes)
	if err != nil {
		writeMeetingErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) routeMeetingNotes(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, meetingID string, rest []string) {
	if len(rest) == 1 && rest[0] == "items" {
		if r.Method != http.MethodPost {
			writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "method not allowed")
			return
		}
		var raw json.RawMessage
		if !decodeJSONBody(w, r, &raw) {
			return
		}
		res, err := h.meetings.CreateNoteItem(r.Context(), dev.OwnerID, meetingID, raw)
		if err != nil {
			writeMeetingErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, res)
		return
	}
	if len(rest) == 2 && rest[0] == "items" && strings.TrimSpace(rest[1]) != "" {
		itemID := rest[1]
		switch r.Method {
		case http.MethodPatch:
			var raw json.RawMessage
			if !decodeJSONBody(w, r, &raw) {
				return
			}
			res, err := h.meetings.UpdateNoteItem(r.Context(), dev.OwnerID, meetingID, itemID, raw)
			if err != nil {
				writeMeetingErr(w, err)
				return
			}
			writeJSON(w, http.StatusOK, res)
		case http.MethodDelete:
			if err := h.meetings.DeleteNoteItem(r.Context(), dev.OwnerID, meetingID, itemID); err != nil {
				writeMeetingErr(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"id": itemID, "deleted": true})
		default:
			writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "method not allowed")
		}
		return
	}
	writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "meeting notes endpoint not found")
}

func (h *Handler) routeMeetingDrafts(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, meetingID string, rest []string) {
	if len(rest) == 1 && strings.TrimSpace(rest[0]) != "" {
		if !requireMeetingCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		if r.Method != http.MethodPatch {
			writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "method not allowed")
			return
		}
		var raw json.RawMessage
		if !decodeJSONBody(w, r, &raw) {
			return
		}
		res, err := h.meetings.UpdateFollowUpDraft(r.Context(), dev.OwnerID, meetingID, rest[0], raw)
		if err != nil {
			writeMeetingErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
		return
	}
	if len(rest) == 2 && strings.TrimSpace(rest[0]) != "" {
		draftID := rest[0]
		switch rest[1] {
		case "send":
			if !requireMeetingCap(w, dev, appdevice.CapabilityChat, appdevice.CapabilityApprovals) {
				return
			}
			if r.Method != http.MethodPost {
				writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "method not allowed")
				return
			}
			res, err := h.meetings.RequestFollowUpSend(r.Context(), dev.OwnerID, meetingID, draftID)
			if err != nil {
				writeMeetingErr(w, err)
				return
			}
			writeJSON(w, http.StatusAccepted, res)
			return
		case "apply":
			if !requireMeetingCap(w, dev, appdevice.CapabilityChat) {
				return
			}
			if r.Method != http.MethodPost {
				writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "method not allowed")
				return
			}
			res, err := h.meetings.ApplyOwnerFollowUp(r.Context(), dev.OwnerID, meetingID, draftID)
			if err != nil {
				writeMeetingErr(w, err)
				return
			}
			writeJSON(w, http.StatusOK, res)
			return
		}
	}
	writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "draft endpoint not found")
}

func (h *Handler) handleInboundWSMeeting(ctx context.Context, client *wsClient, dev *appdevice.Device, frame *turn.HubFrame) {
	if dev == nil || dev.PrincipalClass != string(principal.ClassOwner) {
		h.writeWSError(ctx, client, turn.HubStreamMeeting, string(ErrorCodeForbidden), "meeting stream requires owner device")
		return
	}
	if h.meetingHandler != nil {
		if err := h.meetingHandler(ctx, dev, frame); err != nil {
			h.writeWSError(ctx, client, turn.HubStreamMeeting, wsErrorCode(err, "meeting_error"), err.Error())
		}
		return
	}
	if h.meetings == nil {
		h.writeWSError(ctx, client, turn.HubStreamMeeting, string(ErrorCodeUnavailable), "meetings service is unavailable")
		return
	}
	switch frame.Type {
	case "meeting.subscribe":
		var body struct {
			MeetingID string `json:"meeting_id"`
		}
		if err := json.Unmarshal(frame.Payload, &body); err != nil || strings.TrimSpace(body.MeetingID) == "" {
			h.writeWSError(ctx, client, turn.HubStreamMeeting, string(ErrorCodeInvalidArgument), "invalid meeting.subscribe payload")
			return
		}
		detail, err := h.meetings.GetMeeting(ctx, dev.OwnerID, body.MeetingID)
		if err != nil {
			h.writeWSError(ctx, client, turn.HubStreamMeeting, wsErrorCode(err, "meeting_not_found"), err.Error())
			return
		}
		payload, err := json.Marshal(detail)
		if err != nil {
			return
		}
		_ = client.writeJSON(ctx, &turn.HubFrame{
			Stream:  turn.HubStreamMeeting,
			Type:    "meeting.state",
			Payload: payload,
		})
	case "meeting.objection":
		var body struct {
			MeetingID string `json:"meeting_id"`
		}
		if err := json.Unmarshal(frame.Payload, &body); err != nil || strings.TrimSpace(body.MeetingID) == "" {
			h.writeWSError(ctx, client, turn.HubStreamMeeting, string(ErrorCodeInvalidArgument), "invalid meeting.objection payload")
			return
		}
		if _, err := h.meetings.StopMeeting(ctx, dev.OwnerID, body.MeetingID, "participant_objection"); err != nil {
			h.writeWSError(ctx, client, turn.HubStreamMeeting, wsErrorCode(err, "meeting_error"), err.Error())
		}
	case "meeting.qa.ask":
		var body struct {
			MeetingID string `json:"meeting_id"`
			Question  string `json:"question"`
		}
		if err := json.Unmarshal(frame.Payload, &body); err != nil || strings.TrimSpace(body.MeetingID) == "" || strings.TrimSpace(body.Question) == "" {
			h.writeWSError(ctx, client, turn.HubStreamMeeting, string(ErrorCodeInvalidArgument), "invalid meeting.qa.ask payload")
			return
		}
		if _, err := h.meetings.AskPrivateQuestion(ctx, dev.OwnerID, body.MeetingID, body.Question); err != nil {
			h.writeWSError(ctx, client, turn.HubStreamMeeting, wsErrorCode(err, "meeting_error"), err.Error())
		}
	default:
		h.writeWSError(ctx, client, turn.HubStreamMeeting, string(ErrorCodeInvalidArgument), "unsupported meeting frame type")
	}
}
