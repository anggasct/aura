package appchannel_test

import (
	"bytes"
	"context"
	"encoding/json"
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
}

func (s *stubMeetingService) StartMeeting(_ context.Context, ownerID string, body json.RawMessage) (any, error) {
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
	}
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
	return map[string]any{"id": meetingID, "status": "stopped_objection"}, nil
}

func (*stubMeetingService) ResolveObjectionDisposition(context.Context, string, string, string) error {
	return nil
}

func (*stubMeetingService) ListMeetings(context.Context, string, int) (any, error) {
	return []map[string]any{{"id": "mtg_ws_1"}}, nil
}

func (*stubMeetingService) GetMeeting(_ context.Context, _, meetingID string) (any, error) {
	return map[string]any{"id": meetingID, "status": "capturing"}, nil
}

func (*stubMeetingService) GetTranscript(context.Context, string, string, int64, int) (any, error) {
	return []map[string]any{{"seq": 1, "text": "Hello team"}}, nil
}

func (*stubMeetingService) RenameSpeaker(_ context.Context, _, _, label, name string) (any, error) {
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

func (*stubMeetingService) RequestFollowUpSend(_ context.Context, _, _, draftID string) (any, error) {
	return map[string]any{"draft_id": draftID, "approval_token_id": "appr_1"}, nil
}

func (*stubMeetingService) EraseMeeting(context.Context, string, string) error {
	return nil
}

func TestAppWSHubStreamMeetingAndPrivateQA(t *testing.T) {
	meetingSvc := &stubMeetingService{}
	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		meetingSvc.hub = opts.Hub
		opts.Meetings = meetingSvc
	})

	_, ownerTok, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityVoice})
	_, noVoiceTok, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})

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

	wsURL := "ws" + strings.TrimPrefix(rig.server.URL, "http") + "/v1/app/realtime"
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	ownerConn, ownerResp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + ownerTok}},
	})
	if err != nil {
		t.Fatalf("dial owner ws: %v", err)
	}
	if ownerResp != nil && ownerResp.Body != nil {
		_ = ownerResp.Body.Close()
	}
	defer func() { _ = ownerConn.CloseNow() }()

	noVoiceConn, noVoiceResp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + noVoiceTok}},
	})
	if err != nil {
		t.Fatalf("dial no-voice ws: %v", err)
	}
	if noVoiceResp != nil && noVoiceResp.Body != nil {
		_ = noVoiceResp.Body.Close()
	}
	defer func() { _ = noVoiceConn.CloseNow() }()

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

	_ = readFrame(ownerConn)
	_ = readFrame(noVoiceConn)

	askRaw, err := json.Marshal(&turn.HubFrame{
		Stream:  turn.HubStreamMeeting,
		Type:    "meeting.qa.ask",
		Payload: json.RawMessage(`{"meeting_id":"mtg_ws_1","question":"When do we launch?"}`),
	})
	if err != nil {
		t.Fatalf("marshal ask frame: %v", err)
	}
	if err := ownerConn.Write(ctx, websocket.MessageText, askRaw); err != nil {
		t.Fatalf("write meeting.qa.ask: %v", err)
	}
	qaFrame := readFrame(ownerConn)
	if qaFrame.Stream != turn.HubStreamMeeting || qaFrame.Type != "meeting.qa.answer" || !strings.Contains(string(qaFrame.Payload), "[00:12]") {
		t.Fatalf("expected private meeting.qa.answer with [00:12] citation, got %+v payload=%s", qaFrame, string(qaFrame.Payload))
	}
	if meetingSvc.externalCalls != 0 {
		t.Fatalf("private Q&A must never emit to external channels")
	}

	if err := noVoiceConn.Write(ctx, websocket.MessageText, askRaw); err != nil {
		t.Fatalf("write no-voice meeting.qa.ask: %v", err)
	}
	deniedFrame := readFrame(noVoiceConn)
	if deniedFrame.Type != "error" || !strings.Contains(string(deniedFrame.Payload), "capability_denied") {
		t.Fatalf("expected capability_denied for device without CapabilityVoice, got %+v payload=%s", deniedFrame, string(deniedFrame.Payload))
	}

	objRaw, err := json.Marshal(&turn.HubFrame{
		Stream:  turn.HubStreamMeeting,
		Type:    "meeting.objection",
		Payload: json.RawMessage(`{"meeting_id":"mtg_ws_1"}`),
	})
	if err != nil {
		t.Fatalf("marshal objection frame: %v", err)
	}
	if err := ownerConn.Write(ctx, websocket.MessageText, objRaw); err != nil {
		t.Fatalf("write meeting.objection: %v", err)
	}
	stateFrame := readFrame(ownerConn)
	if stateFrame.Stream != turn.HubStreamMeeting || stateFrame.Type != "meeting.state" || meetingSvc.objectionCalls != 1 {
		t.Fatalf("expected meeting.state after meeting.objection, got %+v calls=%d", stateFrame, meetingSvc.objectionCalls)
	}
}
