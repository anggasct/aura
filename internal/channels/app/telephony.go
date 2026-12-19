package appchannel

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/turn"
)

const maxTelephonyWebhookBytes = 256 << 10

type TelephonySink interface {
	SendJSON(ctx context.Context, frame *turn.HubFrame) error
	SendAudio(ctx context.Context, pcm16 []byte, seq uint32, gap bool) error
}

type TelephonyService interface {
	HandleWebhook(ctx context.Context, r *http.Request, body []byte) error
	AcceptMediaStream(ctx context.Context, callID string, w http.ResponseWriter, r *http.Request) error
	AnswerOwnerCall(ctx context.Context, callID, callToken string, sink TelephonySink) error
	DeclineOwnerCall(callID string) error
	SetListenEnabled(callID string, enabled bool, sink TelephonySink) error
	Takeover(ctx context.Context, callID string, sink TelephonySink) error
	Hangup(ctx context.Context, callID string) error
	ForwardOwnerAudio(ctx context.Context, callID string, pcm16 []byte, seq uint32, gap bool) error
}

type wsTelephonySink struct {
	client *wsClient
}

func (s *wsTelephonySink) SendJSON(ctx context.Context, frame *turn.HubFrame) error {
	return s.client.writeJSON(ctx, frame)
}

func (s *wsTelephonySink) SendAudio(ctx context.Context, pcm16 []byte, seq uint32, gap bool) error {
	var flags byte
	if gap {
		flags |= AudioFlagGap
	}
	encoded := EncodeBinaryAudioFrame(AudioTagOut, flags, seq, AudioCodecPCM16_16KMono, pcm16)
	return s.client.writeBinary(ctx, encoded)
}

func (h *Handler) handleTelephonyWebhook(w http.ResponseWriter, r *http.Request) {
	if h.telephony == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "telephony is not configured")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxTelephonyWebhookBytes+1))
	if err != nil {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "failed to read webhook body")
		return
	}
	if len(body) > maxTelephonyWebhookBytes {
		writeAppError(w, http.StatusRequestEntityTooLarge, ErrorCodeInvalidArgument, "webhook body too large")
		return
	}
	if err := h.telephony.HandleWebhook(r.Context(), r, body); err != nil {
		writeAppError(w, http.StatusUnauthorized, ErrorCodeUnauthorized, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) handleTelephonyMediaStream(w http.ResponseWriter, r *http.Request) {
	if h.telephony == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "telephony is not configured")
		return
	}
	callID := strings.TrimSpace(r.URL.Query().Get("call_id"))
	if callID == "" {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "call_id query parameter is required")
		return
	}
	if err := h.telephony.AcceptMediaStream(r.Context(), callID, w, r); err != nil {
		writeAppError(w, http.StatusUnauthorized, ErrorCodeUnauthorized, err.Error())
		return
	}
}

func (h *Handler) handleInboundWSTelephony(ctx context.Context, client *wsClient, _ *appdevice.Device, frame *turn.HubFrame, audioState *wsAudioState) {
	if h.telephony == nil {
		h.writeWSError(ctx, client, turn.HubStreamAudio, string(ErrorCodeUnavailable), "telephony is unavailable")
		return
	}
	sink := &wsTelephonySink{client: client}
	switch frame.Type {
	case "telephony.answer":
		var body struct {
			CallID    string `json:"call_id"`
			CallToken string `json:"call_token"`
		}
		if err := json.Unmarshal(frame.Payload, &body); err != nil {
			h.writeWSError(ctx, client, turn.HubStreamAudio, string(ErrorCodeInvalidArgument), "invalid telephony.answer payload")
			return
		}
		if err := h.telephony.AnswerOwnerCall(ctx, body.CallID, body.CallToken, sink); err != nil {
			h.writeWSError(ctx, client, turn.HubStreamAudio, wsErrorCode(err, "telephony_error"), err.Error())
			return
		}
		audioState.setTelephonyCall(body.CallID)
	case "telephony.decline":
		var body struct {
			CallID string `json:"call_id"`
		}
		if err := json.Unmarshal(frame.Payload, &body); err != nil {
			h.writeWSError(ctx, client, turn.HubStreamAudio, string(ErrorCodeInvalidArgument), "invalid telephony.decline payload")
			return
		}
		if err := h.telephony.DeclineOwnerCall(body.CallID); err != nil {
			h.writeWSError(ctx, client, turn.HubStreamAudio, wsErrorCode(err, "telephony_error"), err.Error())
			return
		}
	case "telephony.listen":
		var body struct {
			CallID  string `json:"call_id"`
			Enabled bool   `json:"enabled"`
		}
		if err := json.Unmarshal(frame.Payload, &body); err != nil {
			h.writeWSError(ctx, client, turn.HubStreamAudio, string(ErrorCodeInvalidArgument), "invalid telephony.listen payload")
			return
		}
		if err := h.telephony.SetListenEnabled(body.CallID, body.Enabled, sink); err != nil {
			h.writeWSError(ctx, client, turn.HubStreamAudio, wsErrorCode(err, "telephony_error"), err.Error())
			return
		}
	case "telephony.takeover":
		var body struct {
			CallID string `json:"call_id"`
		}
		if err := json.Unmarshal(frame.Payload, &body); err != nil {
			h.writeWSError(ctx, client, turn.HubStreamAudio, string(ErrorCodeInvalidArgument), "invalid telephony.takeover payload")
			return
		}
		if err := h.telephony.Takeover(ctx, body.CallID, sink); err != nil {
			h.writeWSError(ctx, client, turn.HubStreamAudio, wsErrorCode(err, "telephony_error"), err.Error())
			return
		}
		audioState.setTelephonyCall(body.CallID)
	case "telephony.hangup":
		var body struct {
			CallID string `json:"call_id"`
		}
		if err := json.Unmarshal(frame.Payload, &body); err != nil {
			h.writeWSError(ctx, client, turn.HubStreamAudio, string(ErrorCodeInvalidArgument), "invalid telephony.hangup payload")
			return
		}
		if err := h.telephony.Hangup(ctx, body.CallID); err != nil {
			h.writeWSError(ctx, client, turn.HubStreamAudio, wsErrorCode(err, "telephony_error"), err.Error())
			return
		}
		audioState.clearTelephonyCall(body.CallID)
	default:
		h.writeWSError(ctx, client, turn.HubStreamAudio, string(ErrorCodeInvalidArgument), "unsupported telephony frame type")
	}
}
