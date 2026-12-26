package appchannel_test

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/coder/websocket"
)

type stubMeetingService struct {
	hub            *turn.SessionHub
	objectionCalls int
	qaCalls        int
	externalCalls  int
	chunkDeviceID  string
	chunkBytes     int
	heartbeatCount int
}

func (*stubMeetingService) GetCapabilities(context.Context, string) (any, error) {
	return map[string]any{"enabled": true, "private_ready": true, "listeners": []any{}}, nil
}

func (*stubMeetingService) GetDisclosure(context.Context, bool, string) (any, error) {
	return map[string]any{
		"disclosure_text":   "I'm using Aura on my own computer to take written notes.",
		"disclosure_hash":   strings.Repeat("a", 64),
		"disclosure_locale": "en",
		"jurisdiction_mode": "all_party",
		"egress_providers":  []any{},
	}, nil
}

func (*stubMeetingService) ListUpcoming(context.Context, string, int) (any, error) {
	return map[string]any{"events": []any{}}, nil
}

func (*stubMeetingService) IgnoreUpcoming(context.Context, string, json.RawMessage) error {
	return nil
}

func (*stubMeetingService) StartMeeting(_ context.Context, ownerID string, body json.RawMessage) (any, error) {
	var in struct {
		Consent struct {
			ParticipantsNotified bool `json:"participants_notified"`
		} `json:"consent"`
	}
	_ = json.Unmarshal(body, &in)
	if !in.Consent.ParticipantsNotified {
		return nil, fault.New(appchannel.ErrorCodeInvalidArgument, "meeting_consent_required")
	}
	return map[string]any{"id": "mtg_ws_1", "owner_id": ownerID, "status": "capturing"}, nil
}

func (s *stubMeetingService) StopMeeting(_ context.Context, ownerID, meetingID, reason string) (any, error) {
	if reason == "participant_objection" {
		s.objectionCalls++
		raw, err := json.Marshal(map[string]any{"meeting_id": meetingID, "status": "stopped_objection", "stop_reason": reason})
		if err != nil {
			return nil, err
		}
		if s.hub != nil {
			s.hub.Publish(ownerID, &turn.HubFrame{
				Stream:  turn.HubStreamMeeting,
				Type:    "meeting.state",
				Payload: raw,
			})
		}
		return map[string]any{"id": meetingID, "status": "stopped_objection", "disposition_required": true}, nil
	}
	return map[string]any{"id": meetingID, "status": "synthesizing"}, nil
}

func (*stubMeetingService) ResolveObjectionDisposition(_ context.Context, _, meetingID, disposition string) (any, error) {
	return map[string]any{"meeting_id": meetingID, "disposition": disposition}, nil
}

func (*stubMeetingService) ListMeetings(context.Context, string, int, string, string) (any, error) {
	return []map[string]any{{"id": "mtg_ws_1"}}, nil
}

func (*stubMeetingService) GetMeeting(_ context.Context, _, meetingID string) (any, error) {
	return map[string]any{"id": meetingID, "status": "capturing"}, nil
}

func (*stubMeetingService) UpdateMeeting(_ context.Context, _, meetingID string, _ json.RawMessage) (any, error) {
	return map[string]any{"id": meetingID}, nil
}

func (*stubMeetingService) GetDeletePreview(_ context.Context, _, meetingID string) (any, error) {
	return map[string]any{"meeting_id": meetingID, "segment_count": 2}, nil
}

func (*stubMeetingService) EraseMeeting(_ context.Context, _, meetingID string) (any, error) {
	return map[string]any{"meeting_id": meetingID, "erased": true}, nil
}

func (s *stubMeetingService) IngestAudioChunk(_ context.Context, _, deviceID, _ string, _ json.RawMessage, audio []byte) (any, error) {
	s.chunkDeviceID = deviceID
	s.chunkBytes = len(audio)
	return map[string]any{"accepted": true, "chunk_seq": 1, "cost_micros": 0}, nil
}

func (s *stubMeetingService) Heartbeat(context.Context, string, string, string) error {
	s.heartbeatCount++
	return nil
}

func (*stubMeetingService) PauseMeeting(_ context.Context, _, meetingID, _ string) (any, error) {
	return map[string]any{"meeting": map[string]any{"id": meetingID, "status": "paused"}}, nil
}

func (*stubMeetingService) ResumeMeeting(_ context.Context, _, meetingID string, _ bool, _ string) (any, error) {
	return map[string]any{"id": meetingID, "status": "capturing"}, nil
}

func (*stubMeetingService) ExtendMeeting(_ context.Context, _, meetingID string) (any, error) {
	return map[string]any{"meeting_id": meetingID, "extension_count": 1}, nil
}

func (*stubMeetingService) GetTranscript(context.Context, string, string, int64, int) (any, error) {
	return []map[string]any{{"seq": 1, "text": "Hello team"}}, nil
}

func (*stubMeetingService) CreateNoteItem(_ context.Context, _, _ string, _ json.RawMessage) (any, error) {
	return map[string]any{"id": "mni_1", "revision": 1}, nil
}

func (*stubMeetingService) UpdateNoteItem(_ context.Context, _, _, itemID string, _ json.RawMessage) (any, error) {
	return map[string]any{"id": itemID, "revision": 2}, nil
}

func (*stubMeetingService) DeleteNoteItem(context.Context, string, string, string) error {
	return nil
}

func (*stubMeetingService) RenameSpeaker(_ context.Context, _, _, label, name string, _ *bool) (any, error) {
	return map[string]any{"speaker_label": label, "display_name": name}, nil
}

func (s *stubMeetingService) AskPrivateQuestion(_ context.Context, ownerID, meetingID, question string) (any, error) {
	s.qaCalls++
	resp := map[string]any{
		"meeting_id": meetingID,
		"question":   question,
		"answer":     "Agreed to launch Friday [00:12].",
		"citations":  []map[string]any{{"seq": 1, "timestamp": "00:12"}},
	}
	if s.hub != nil {
		raw, err := json.Marshal(resp)
		if err != nil {
			return nil, err
		}
		s.hub.Publish(ownerID, &turn.HubFrame{
			Stream:  turn.HubStreamMeeting,
			Type:    "meeting.qa.answer",
			Payload: raw,
		})
	}
	return resp, nil
}

func (*stubMeetingService) UpdateFollowUpDraft(_ context.Context, _, _, draftID string, _ json.RawMessage) (any, error) {
	return map[string]any{"id": draftID, "status": "draft"}, nil
}

func (*stubMeetingService) RequestFollowUpSend(_ context.Context, _, _, draftID string) (any, error) {
	return map[string]any{"draft_id": draftID, "approval_token_id": "appr_1"}, nil
}

func (*stubMeetingService) ApplyOwnerFollowUp(_ context.Context, _, _, draftID string) (any, error) {
	return map[string]any{"id": draftID, "status": "applied"}, nil
}

func TestAppWSHubStreamMeetingAndPrivateQA(t *testing.T) {
	meetingSvc := &stubMeetingService{}
	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		meetingSvc.hub = opts.Hub
		opts.Meetings = meetingSvc
	})

	ownerDevID, ownerTok, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityVoice, appdevice.CapabilityApprovals})
	_, chatOnlyTok, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})
	_, canvasOnlyTok, _ := rig.pairDevice(t, []string{appdevice.CapabilityCanvas})

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, rig.server.URL+"/v1/app/meetings", bytes.NewReader([]byte(`{"title":"Sync","consent":{"participants_notified":true}}`)))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+ownerTok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /v1/app/meetings: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 Created, got %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("expected Cache-Control: no-store, got %q", got)
	}

	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	if err := mw.WriteField("meta", `{"chunk_seq":1,"captured_start_ms":0,"captured_end_ms":1000,"channels":1,"codec":"pcm16_16k","idempotency_key":"k1"}`); err != nil {
		t.Fatalf("write meta: %v", err)
	}
	part, err := mw.CreateFormFile("audio", "chunk.pcm")
	if err != nil {
		t.Fatalf("create audio part: %v", err)
	}
	if _, err := part.Write(make([]byte, 3200)); err != nil {
		t.Fatalf("write audio: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}
	chunkReq, err := http.NewRequestWithContext(t.Context(), http.MethodPost, rig.server.URL+"/v1/app/meetings/mtg_ws_1/audio-chunks", &mpBuf)
	if err != nil {
		t.Fatalf("new audio chunk req: %v", err)
	}
	chunkReq.Header.Set("Authorization", "Bearer "+ownerTok)
	chunkReq.Header.Set("Content-Type", mw.FormDataContentType())
	chunkResp, err := http.DefaultClient.Do(chunkReq)
	if err != nil {
		t.Fatalf("POST audio-chunks: %v", err)
	}
	_ = chunkResp.Body.Close()
	if chunkResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on audio-chunks, got %d", chunkResp.StatusCode)
	}
	if meetingSvc.chunkDeviceID != ownerDevID || meetingSvc.chunkBytes != 3200 {
		t.Fatalf("audio chunk handler passed device=%q bytes=%d, want device=%q bytes=3200", meetingSvc.chunkDeviceID, meetingSvc.chunkBytes, ownerDevID)
	}

	var bigBuf bytes.Buffer
	bigMW := multipart.NewWriter(&bigBuf)
	_ = bigMW.WriteField("meta", `{"chunk_seq":2,"captured_start_ms":1000,"captured_end_ms":2000,"channels":1,"codec":"pcm16_16k","idempotency_key":"k2"}`)
	bigPart, _ := bigMW.CreateFormFile("audio", "big.pcm")
	_, _ = bigPart.Write(make([]byte, 645*1024))
	_ = bigMW.Close()
	bigReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, rig.server.URL+"/v1/app/meetings/mtg_ws_1/audio-chunks", &bigBuf)
	bigReq.Header.Set("Authorization", "Bearer "+ownerTok)
	bigReq.Header.Set("Content-Type", bigMW.FormDataContentType())
	bigResp, err := http.DefaultClient.Do(bigReq)
	if err != nil {
		t.Fatalf("POST oversized audio-chunks: %v", err)
	}
	_ = bigResp.Body.Close()
	if bigResp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 Payload Too Large for >640KiB audio chunk, got %d", bigResp.StatusCode)
	}

	hbReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, rig.server.URL+"/v1/app/meetings/mtg_ws_1/heartbeat", http.NoBody)
	hbReq.Header.Set("Authorization", "Bearer "+ownerTok)
	hbResp, err := http.DefaultClient.Do(hbReq)
	if err != nil {
		t.Fatalf("POST heartbeat: %v", err)
	}
	_ = hbResp.Body.Close()
	if hbResp.StatusCode != http.StatusNoContent || meetingSvc.heartbeatCount != 1 {
		t.Fatalf("expected 204 No Content on heartbeat, got status=%d count=%d", hbResp.StatusCode, meetingSvc.heartbeatCount)
	}

	stopReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, rig.server.URL+"/v1/app/meetings/mtg_ws_1/stop", bytes.NewReader([]byte(`{"reason":"normal"}`)))
	stopReq.Header.Set("Authorization", "Bearer "+ownerTok)
	stopResp, err := http.DefaultClient.Do(stopReq)
	if err != nil {
		t.Fatalf("POST stop: %v", err)
	}
	_ = stopResp.Body.Close()
	if stopResp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted on normal stop, got %d", stopResp.StatusCode)
	}

	wsURL := "ws" + strings.TrimPrefix(rig.server.URL, "http") + "/v1/app/realtime"
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	chatConn, chatResp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + chatOnlyTok}},
	})
	if err != nil {
		t.Fatalf("dial chat ws: %v", err)
	}
	if chatResp != nil && chatResp.Body != nil {
		_ = chatResp.Body.Close()
	}
	defer func() { _ = chatConn.CloseNow() }()

	canvasConn, canvasResp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + canvasOnlyTok}},
	})
	if err != nil {
		t.Fatalf("dial canvas ws: %v", err)
	}
	if canvasResp != nil && canvasResp.Body != nil {
		_ = canvasResp.Body.Close()
	}
	defer func() { _ = canvasConn.CloseNow() }()

	readFrame := func(c *websocket.Conn) turn.HubFrame {
		t.Helper()
		_, data, rErr := c.Read(ctx)
		if rErr != nil {
			t.Fatalf("ws read: %v", rErr)
		}
		var fr turn.HubFrame
		if uErr := json.Unmarshal(data, &fr); uErr != nil {
			t.Fatalf("unmarshal frame: %v", uErr)
		}
		return fr
	}

	_ = readFrame(chatConn)
	_ = readFrame(canvasConn)

	askRaw, err := json.Marshal(&turn.HubFrame{
		Stream:  turn.HubStreamMeeting,
		Type:    "meeting.qa.ask",
		Payload: json.RawMessage(`{"meeting_id":"mtg_ws_1","question":"When do we launch?"}`),
	})
	if err != nil {
		t.Fatalf("marshal ask frame: %v", err)
	}
	if err := chatConn.Write(ctx, websocket.MessageText, askRaw); err != nil {
		t.Fatalf("write meeting.qa.ask: %v", err)
	}
	qaFrame := readFrame(chatConn)
	if qaFrame.Stream != turn.HubStreamMeeting || qaFrame.Type != "meeting.qa.answer" || !strings.Contains(string(qaFrame.Payload), "[00:12]") {
		t.Fatalf("expected private meeting.qa.answer with [00:12] citation, got %+v payload=%s", qaFrame, string(qaFrame.Payload))
	}
	if meetingSvc.externalCalls != 0 {
		t.Fatalf("private Q&A must never emit to external channels")
	}

	if err := canvasConn.Write(ctx, websocket.MessageText, askRaw); err != nil {
		t.Fatalf("write canvas-only meeting.qa.ask: %v", err)
	}
	deniedFrame := readFrame(canvasConn)
	if deniedFrame.Type != "error" || !strings.Contains(string(deniedFrame.Payload), "capability_denied") {
		t.Fatalf("expected capability_denied for device without chat or voice capability, got %+v payload=%s", deniedFrame, string(deniedFrame.Payload))
	}

	objRaw, err := json.Marshal(&turn.HubFrame{
		Stream:  turn.HubStreamMeeting,
		Type:    "meeting.objection",
		Payload: json.RawMessage(`{"meeting_id":"mtg_ws_1"}`),
	})
	if err != nil {
		t.Fatalf("marshal objection frame: %v", err)
	}
	if err := chatConn.Write(ctx, websocket.MessageText, objRaw); err != nil {
		t.Fatalf("write meeting.objection: %v", err)
	}
	stateFrame := readFrame(chatConn)
	if stateFrame.Stream != turn.HubStreamMeeting || stateFrame.Type != "meeting.state" || meetingSvc.objectionCalls != 1 {
		t.Fatalf("expected meeting.state after meeting.objection, got %+v calls=%d", stateFrame, meetingSvc.objectionCalls)
	}
}
