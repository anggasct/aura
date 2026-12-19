package appchannel

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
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
	DeclineOwnerCall(ownerID, callID string) error
	SetListenEnabled(ownerID, callID string, enabled bool, sink TelephonySink) error
	Takeover(ctx context.Context, ownerID, callID string, sink TelephonySink) error
	Hangup(ctx context.Context, ownerID, callID string) error
	ForwardOwnerAudio(ctx context.Context, ownerID, callID string, pcm16 []byte, seq uint32, gap bool) error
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

type hijackAwareWriter struct {
	http.ResponseWriter
	wroteHeader bool
	hijacked    bool
}

func (w *hijackAwareWriter) WriteHeader(code int) {
	w.wroteHeader = true
	w.ResponseWriter.WriteHeader(code)
}

func (w *hijackAwareWriter) Write(p []byte) (int, error) {
	w.wroteHeader = true
	return w.ResponseWriter.Write(p)
}

func (w *hijackAwareWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hj, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, http.ErrNotSupported
	}
	conn, rw, err := hj.Hijack()
	if err == nil {
		w.hijacked = true
	}
	return conn, rw, err
}

func (w *hijackAwareWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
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
		writeAppError(w, http.StatusUnauthorized, ErrorCodeUnauthorized, "webhook verification failed")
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
	aw := &hijackAwareWriter{ResponseWriter: w}
	if err := h.telephony.AcceptMediaStream(r.Context(), callID, aw, r); err != nil {
		if !aw.hijacked && !aw.wroteHeader {
			writeAppError(w, http.StatusUnauthorized, ErrorCodeUnauthorized, "media stream rejected")
		}
		return
	}
}

func deviceOwnerID(dev *appdevice.Device) string {
	if dev != nil && strings.TrimSpace(dev.OwnerID) != "" {
		return strings.TrimSpace(dev.OwnerID)
	}
	return "owner"
}

func (h *Handler) handleInboundWSTelephony(ctx context.Context, client *wsClient, dev *appdevice.Device, frame *turn.HubFrame, audioState *wsAudioState) {
	if h.telephony == nil {
		h.writeWSError(ctx, client, turn.HubStreamAudio, string(ErrorCodeUnavailable), "telephony is unavailable")
		return
	}
	ownerID := deviceOwnerID(dev)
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
		if err := h.telephony.DeclineOwnerCall(ownerID, body.CallID); err != nil {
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
		if err := h.telephony.SetListenEnabled(ownerID, body.CallID, body.Enabled, sink); err != nil {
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
		if err := h.telephony.Takeover(ctx, ownerID, body.CallID, sink); err != nil {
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
		if err := h.telephony.Hangup(ctx, ownerID, body.CallID); err != nil {
			h.writeWSError(ctx, client, turn.HubStreamAudio, wsErrorCode(err, "telephony_error"), err.Error())
			return
		}
		audioState.clearTelephonyCall(body.CallID)
	default:
		h.writeWSError(ctx, client, turn.HubStreamAudio, string(ErrorCodeInvalidArgument), "unsupported telephony frame type")
	}
}
