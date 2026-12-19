package appchannel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

type MeetingService interface {
	StartMeeting(ctx context.Context, ownerID string, body json.RawMessage) (any, error)
	StopMeeting(ctx context.Context, ownerID, meetingID, reason string) (any, error)
	ResolveObjectionDisposition(ctx context.Context, ownerID, meetingID, disposition string) error
	ListMeetings(ctx context.Context, ownerID string, limit int) (any, error)
	GetMeeting(ctx context.Context, ownerID, meetingID string) (any, error)
	GetTranscript(ctx context.Context, ownerID, meetingID string, fromSeq int64, limit int) (any, error)
	RenameSpeaker(ctx context.Context, ownerID, meetingID, speakerLabel, displayName string) (any, error)
	AskPrivateQuestion(ctx context.Context, ownerID, meetingID, question string) (any, error)
	RequestFollowUpSend(ctx context.Context, ownerID, meetingID, draftID string) (any, error)
	EraseMeeting(ctx context.Context, ownerID, meetingID string) error
}

func requireOwnerMeetingDevice(w http.ResponseWriter, dev *appdevice.Device) bool {
	if dev == nil || dev.PrincipalClass != string(principal.ClassOwner) {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "meetings require an owner device")
		return false
	}
	return true
}

func writeMeetingErr(w http.ResponseWriter, err error) {
	codeStr := wsErrorCode(err, string(ErrorCodeUnavailable))
	switch codeStr {
	case "meeting_consent_required", "invalid_argument", "meeting_retain_audio_disallowed":
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"code": codeStr, "message": err.Error()}})
	case "meeting_owner_only", "meeting_device_not_permitted", "meeting_confidential_local_only", "meeting_approval_required":
		writeJSON(w, http.StatusForbidden, map[string]any{"error": map[string]any{"code": codeStr, "message": err.Error()}})
	case "meeting_not_found":
		writeJSON(w, http.StatusNotFound, map[string]any{"error": map[string]any{"code": codeStr, "message": err.Error()}})
	case "meeting_conflict", "meeting_bot_rejected":
		writeJSON(w, http.StatusConflict, map[string]any{"error": map[string]any{"code": codeStr, "message": err.Error()}})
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
		res, err := h.meetings.ListMeetings(r.Context(), dev.OwnerID, limit)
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
	meetingID := parts[0]

	if len(parts) == 1 {
		switch r.Method {
		case http.MethodGet:
			res, err := h.meetings.GetMeeting(r.Context(), dev.OwnerID, meetingID)
			if err != nil {
				writeMeetingErr(w, err)
				return
			}
			writeJSON(w, http.StatusOK, res)
		case http.MethodDelete:
			if err := h.meetings.EraseMeeting(r.Context(), dev.OwnerID, meetingID); err != nil {
				writeMeetingErr(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"meeting_id": meetingID, "erased": true})
		default:
			writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "method not allowed")
		}
		return
	}

	switch parts[1] {
	case "stop":
		if r.Method != http.MethodPost {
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
		writeJSON(w, http.StatusOK, res)
	case "objection-disposition":
		if r.Method != http.MethodPost {
			writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "method not allowed")
			return
		}
		var body struct {
			Disposition string `json:"disposition"`
		}
		if !decodeJSONBody(w, r, &body) {
			return
		}
		if err := h.meetings.ResolveObjectionDisposition(r.Context(), dev.OwnerID, meetingID, body.Disposition); err != nil {
			writeMeetingErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"meeting_id": meetingID, "disposition": body.Disposition})
	case "transcript":
		if r.Method != http.MethodGet {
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
	case "speakers":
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
		}
		if !decodeJSONBody(w, r, &body) {
			return
		}
		res, err := h.meetings.RenameSpeaker(r.Context(), dev.OwnerID, meetingID, label, body.DisplayName)
		if err != nil {
			writeMeetingErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	case "ask":
		if r.Method != http.MethodPost {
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
		if r.Method != http.MethodPost || len(parts) != 4 || parts[3] != "send" {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "draft endpoint not found")
			return
		}
		draftID := parts[2]
		res, err := h.meetings.RequestFollowUpSend(r.Context(), dev.OwnerID, meetingID, draftID)
		if err != nil {
			writeMeetingErr(w, err)
			return
		}
		writeJSON(w, http.StatusAccepted, res)
	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "meeting endpoint not found")
	}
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
