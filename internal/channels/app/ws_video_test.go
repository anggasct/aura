package appchannel_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/coder/websocket"
)

type videoRecordingTalkService struct {
	mu    sync.Mutex
	conns []*videoRecordingTalkConn
}

type videoRecordingTalkConn struct {
	sink      appchannel.TalkSink
	mu        sync.Mutex
	active    bool
	visionOn  bool
	videoSeqs []uint32
	videoLens []int
	videoCh   chan uint32
}

func (s *videoRecordingTalkService) OpenConnection(_ *appdevice.Device, sink appchannel.TalkSink) appchannel.TalkConnection {
	c := &videoRecordingTalkConn{
		sink:    sink,
		videoCh: make(chan uint32, 16),
	}
	s.mu.Lock()
	s.conns = append(s.conns, c)
	s.mu.Unlock()
	return c
}

func (c *videoRecordingTalkConn) HasActiveTalk() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.active
}

func (c *videoRecordingTalkConn) HandleJSON(ctx context.Context, frame *turn.HubFrame) error {
	c.mu.Lock()
	switch frame.Type {
	case "talk.start":
		var body struct {
			VisionEnabled bool `json:"vision_enabled"`
		}
		_ = json.Unmarshal(frame.Payload, &body)
		c.active = true
		c.visionOn = body.VisionEnabled
	case "talk.end":
		c.active = false
		c.visionOn = false
	}
	c.mu.Unlock()
	if frame.Type == "talk.start" {
		return c.sink.SendJSON(ctx, &turn.HubFrame{
			Stream:  turn.HubStreamAudio,
			Type:    "talk.started",
			Payload: json.RawMessage(`{"talk_id":"talk_v1","session_id":"app/main/v1","mode":"two_way","generation_id":1}`),
		})
	}
	return nil
}

func (c *videoRecordingTalkConn) HandleAudio(_ context.Context, _ []byte, _ uint32, _, _ bool) error {
	return nil
}

type testVideoErrorCode string

const testCodeVisionNotEnabled testVideoErrorCode = "vision_not_enabled"

func (c *videoRecordingTalkConn) HandleVideo(_ context.Context, jpegBytes []byte, _, _ uint16, seq uint32, _, _ bool) error {
	c.mu.Lock()
	visionOn := c.visionOn
	if visionOn {
		c.videoSeqs = append(c.videoSeqs, seq)
		c.videoLens = append(c.videoLens, len(jpegBytes))
	}
	c.mu.Unlock()
	if !visionOn {
		return fault.New(testCodeVisionNotEnabled, "vision is not enabled for this talk session")
	}
	select {
	case c.videoCh <- seq:
	default:
	}
	return nil
}

func (c *videoRecordingTalkConn) Close() {}

func readNextWSErrorCode(ctx context.Context, t *testing.T, conn *websocket.Conn) string {
	t.Helper()
	readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	for {
		msgType, data, err := conn.Read(readCtx)
		if err != nil {
			t.Fatalf("ws Read waiting for error: %v", err)
		}
		if msgType != websocket.MessageText {
			continue
		}
		var fr turn.HubFrame
		if json.Unmarshal(data, &fr) == nil && fr.Type == "error" {
			var body struct {
				Code string `json:"code"`
			}
			if json.Unmarshal(fr.Payload, &body) == nil {
				return body.Code
			}
		}
	}
}

func TestAppWSVideoFrameDispatchAndReadLimit(t *testing.T) {
	svc := &videoRecordingTalkService{}
	rig := newTalkTestRig(t, svc)
	_, tok, _ := rig.pairDevice(t, []string{
		appdevice.CapabilityChat,
		appdevice.CapabilityVoice,
		appdevice.CapabilityVision,
	})

	wsURL := "ws" + strings.TrimPrefix(rig.server.URL, "http") + "/v1/app/realtime"
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	conn, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + tok}},
	})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("websocket.Dial: %v", err)
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "done") }()

	startRaw, err := json.Marshal(turn.HubFrame{
		Stream:  turn.HubStreamAudio,
		Type:    "talk.start",
		Payload: json.RawMessage(`{"session_id":"app/main/v1","vision_enabled":true}`),
	})
	if err != nil {
		t.Fatalf("marshal talk.start: %v", err)
	}
	if err := conn.Write(ctx, websocket.MessageText, startRaw); err != nil {
		t.Fatalf("write talk.start: %v", err)
	}
	for {
		msgType, data, rErr := conn.Read(ctx)
		if rErr != nil {
			t.Fatalf("read talk.started: %v", rErr)
		}
		if msgType != websocket.MessageText {
			continue
		}
		var fr turn.HubFrame
		if json.Unmarshal(data, &fr) == nil && fr.Type == "talk.started" {
			break
		}
	}

	full128KiB := bytes.Repeat([]byte{0xAB}, 128*1024)
	frame128 := appchannel.EncodeBinaryVideoFrame(
		appchannel.VideoTagIn,
		appchannel.VideoFlagSnapshot,
		7,
		appchannel.VideoCodecJPEG,
		640,
		480,
		full128KiB,
	)
	if err := conn.Write(ctx, websocket.MessageBinary, frame128); err != nil {
		t.Fatalf("write 128 KiB video frame: %v", err)
	}

	svc.mu.Lock()
	tc := svc.conns[0]
	svc.mu.Unlock()

	select {
	case seq := <-tc.videoCh:
		if seq != 7 {
			t.Fatalf("dispatched video seq = %d, want 7", seq)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for 128 KiB video frame dispatch")
	}

	unknownTag := []byte{0x99, 0x00, 0x01, 0x02}
	if err := conn.Write(ctx, websocket.MessageBinary, unknownTag); err != nil {
		t.Fatalf("write unknown binary tag: %v", err)
	}
	if code := readNextWSErrorCode(ctx, t, conn); code != "invalid_binary_frame" {
		t.Fatalf("unknown tag error code = %q, want invalid_binary_frame", code)
	}

	badCodec := appchannel.EncodeBinaryVideoFrame(appchannel.VideoTagIn, 0, 8, 99, 320, 240, []byte{0xFF, 0xD8})
	if err := conn.Write(ctx, websocket.MessageBinary, badCodec); err != nil {
		t.Fatalf("write invalid codec video frame: %v", err)
	}
	if code := readNextWSErrorCode(ctx, t, conn); code != "unsupported_video_codec" {
		t.Fatalf("invalid codec error code = %q, want unsupported_video_codec", code)
	}

	oversizedVideo := appchannel.EncodeBinaryVideoFrame(appchannel.VideoTagIn, 0, 9, appchannel.VideoCodecJPEG, 640, 480, bytes.Repeat([]byte{0xCD}, 128*1024+1))
	if err := conn.Write(ctx, websocket.MessageBinary, oversizedVideo); err != nil {
		t.Fatalf("write oversized video frame: %v", err)
	}
	if code := readNextWSErrorCode(ctx, t, conn); code != "invalid_video_frame" {
		t.Fatalf("oversized video error code = %q, want invalid_video_frame", code)
	}

	oversizedText := []byte(`{"stream":"system","type":"ping","payload":"` + strings.Repeat("a", 128*1024) + `"}`)
	if err := conn.Write(ctx, websocket.MessageText, oversizedText); err != nil {
		t.Fatalf("write oversized text frame: %v", err)
	}
	if code := readNextWSErrorCode(ctx, t, conn); code != string(appchannel.ErrorCodeInvalidArgument) {
		t.Fatalf("oversized text error code = %q, want %q", code, appchannel.ErrorCodeInvalidArgument)
	}

	pingRaw, err := json.Marshal(turn.HubFrame{Stream: turn.HubStreamSystem, Type: "ping"})
	if err != nil {
		t.Fatalf("marshal ping: %v", err)
	}
	if err := conn.Write(ctx, websocket.MessageText, pingRaw); err != nil {
		t.Fatalf("write ping after errors: %v", err)
	}
	_, pongData, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("expected multiplexed WS to remain open after invalid binary frames: %v", err)
	}
	var pong turn.HubFrame
	if json.Unmarshal(pongData, &pong) != nil || pong.Type != "pong" {
		t.Fatalf("expected pong frame, got %s", string(pongData))
	}
}

func TestAppWSVideoFrameCapabilityAndConsentGate(t *testing.T) {
	svc := &videoRecordingTalkService{}
	rig := newTalkTestRig(t, svc)

	t.Run("rejects VideoTagIn without CapabilityVision", func(t *testing.T) {
		_, tok, _ := rig.pairDevice(t, []string{
			appdevice.CapabilityChat,
			appdevice.CapabilityVoice,
		})
		wsURL := "ws" + strings.TrimPrefix(rig.server.URL, "http") + "/v1/app/realtime"
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()

		conn, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
			HTTPHeader: http.Header{"Authorization": []string{"Bearer " + tok}},
		})
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		if err != nil {
			t.Fatalf("websocket.Dial: %v", err)
		}
		defer func() { _ = conn.Close(websocket.StatusNormalClosure, "done") }()

		frame := appchannel.EncodeBinaryVideoFrame(appchannel.VideoTagIn, 0, 1, appchannel.VideoCodecJPEG, 64, 64, []byte{0xFF, 0xD8, 0xFF})
		if err := conn.Write(ctx, websocket.MessageBinary, frame); err != nil {
			t.Fatalf("write video frame: %v", err)
		}
		if code := readNextWSErrorCode(ctx, t, conn); code != "capability_denied" {
			t.Fatalf("missing capability error code = %q, want capability_denied", code)
		}
	})

	t.Run("rejects VideoTagIn without active talk session consent", func(t *testing.T) {
		_, tok, _ := rig.pairDevice(t, []string{
			appdevice.CapabilityChat,
			appdevice.CapabilityVoice,
			appdevice.CapabilityVision,
		})
		wsURL := "ws" + strings.TrimPrefix(rig.server.URL, "http") + "/v1/app/realtime"
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()

		conn, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
			HTTPHeader: http.Header{"Authorization": []string{"Bearer " + tok}},
		})
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		if err != nil {
			t.Fatalf("websocket.Dial: %v", err)
		}
		defer func() { _ = conn.Close(websocket.StatusNormalClosure, "done") }()

		frame := appchannel.EncodeBinaryVideoFrame(appchannel.VideoTagIn, 0, 1, appchannel.VideoCodecJPEG, 64, 64, []byte{0xFF, 0xD8, 0xFF})
		if err := conn.Write(ctx, websocket.MessageBinary, frame); err != nil {
			t.Fatalf("write video frame: %v", err)
		}
		if code := readNextWSErrorCode(ctx, t, conn); code != "vision_not_enabled" {
			t.Fatalf("no active talk error code = %q, want vision_not_enabled", code)
		}
	})

	t.Run("rejects VideoTagIn when active talk session has vision_enabled false", func(t *testing.T) {
		_, tok, _ := rig.pairDevice(t, []string{
			appdevice.CapabilityChat,
			appdevice.CapabilityVoice,
			appdevice.CapabilityVision,
		})
		wsURL := "ws" + strings.TrimPrefix(rig.server.URL, "http") + "/v1/app/realtime"
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()

		conn, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
			HTTPHeader: http.Header{"Authorization": []string{"Bearer " + tok}},
		})
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		if err != nil {
			t.Fatalf("websocket.Dial: %v", err)
		}
		defer func() { _ = conn.Close(websocket.StatusNormalClosure, "done") }()

		startRaw, err := json.Marshal(turn.HubFrame{
			Stream:  turn.HubStreamAudio,
			Type:    "talk.start",
			Payload: json.RawMessage(`{"session_id":"app/main/v-off","vision_enabled":false}`),
		})
		if err != nil {
			t.Fatalf("marshal talk.start: %v", err)
		}
		if err := conn.Write(ctx, websocket.MessageText, startRaw); err != nil {
			t.Fatalf("write talk.start: %v", err)
		}
		for {
			msgType, data, rErr := conn.Read(ctx)
			if rErr != nil {
				t.Fatalf("read talk.started: %v", rErr)
			}
			if msgType != websocket.MessageText {
				continue
			}
			var fr turn.HubFrame
			if json.Unmarshal(data, &fr) == nil && fr.Type == "talk.started" {
				break
			}
		}

		frame := appchannel.EncodeBinaryVideoFrame(appchannel.VideoTagIn, 0, 2, appchannel.VideoCodecJPEG, 64, 64, []byte{0xFF, 0xD8, 0xFF})
		if err := conn.Write(ctx, websocket.MessageBinary, frame); err != nil {
			t.Fatalf("write video frame: %v", err)
		}
		if code := readNextWSErrorCode(ctx, t, conn); code != "vision_not_enabled" {
			t.Fatalf("vision_enabled=false error code = %q, want vision_not_enabled", code)
		}
	})
}
