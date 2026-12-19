package multimodal_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"iter"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/multimodal"
	"github.com/anggasct/aura/internal/platform/multimodal/adapters/cascade"
	"github.com/anggasct/aura/internal/platform/multimodal/adapters/omniws"
	"github.com/anggasct/aura/internal/platform/speech"
	"github.com/coder/websocket"
)

type fakePort struct{}

func (f *fakePort) Name() string { return "fake" }

func (f *fakePort) OpenSession(_ context.Context, _ *multimodal.SessionConfig) (multimodal.LiveSession, error) {
	return &fakeSession{
		events:       make(chan multimodal.LiveEvent, 64),
		generationID: 1,
	}, nil
}

type fakeSession struct {
	mu           sync.Mutex
	closed       bool
	generationID uint64
	events       chan multimodal.LiveEvent
}

func (s *fakeSession) SendAudio(ctx context.Context, frame multimodal.PCM16Frame) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return multimodal.Errorf(multimodal.ErrorCodeSessionClosed, "closed")
	}
	gen := s.generationID
	s.mu.Unlock()
	if !frame.EndOfUtterance {
		return nil
	}
	evs := []multimodal.LiveEvent{
		{Kind: multimodal.LiveEventTranscriptDelta, GenerationID: gen, Role: "user", Text: "hello", Final: true},
		{Kind: multimodal.LiveEventTranscriptDelta, GenerationID: gen, Role: "assistant", Text: "hi there", Final: true},
		{Kind: multimodal.LiveEventAudioOut, GenerationID: gen, Audio: &multimodal.PCM16Frame{PCM16: []byte{1, 2, 3, 4}, SampleRate: 16000, Channels: 1, Seq: 1}},
		{Kind: multimodal.LiveEventAudioOut, GenerationID: gen, Audio: &multimodal.PCM16Frame{PCM16: []byte{5, 6, 7, 8}, SampleRate: 16000, Channels: 1, Seq: 2}},
		{Kind: multimodal.LiveEventTurnComplete, GenerationID: gen},
	}
	for _, ev := range evs {
		select {
		case s.events <- ev:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (s *fakeSession) SendVideoFrame(_ context.Context, _ multimodal.BoundedJPEGFrame) error {
	return nil
}

func (s *fakeSession) SendToolResult(_ context.Context, _ *multimodal.ToolResponse) error {
	return nil
}

func (s *fakeSession) Interrupt(_ context.Context) (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, multimodal.Errorf(multimodal.ErrorCodeSessionClosed, "closed")
	}
	s.generationID++
	for {
		select {
		case <-s.events:
		default:
			return s.generationID, nil
		}
	}
}

func (s *fakeSession) Events() <-chan multimodal.LiveEvent { return s.events }

func (s *fakeSession) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.closed = true
		close(s.events)
	}
	return nil
}

type stubSTT struct{}

func (stubSTT) Transcribe(_ context.Context, _ *speech.AudioSource, _ *speech.TranscribeOptions) (*speech.Transcript, error) {
	return &speech.Transcript{Text: "hello", Usage: speech.SpeechUsage{AudioSeconds: 1}}, nil
}

type stubTTS struct{}

func (stubTTS) Synthesize(_ context.Context, _ string, _ *speech.SynthesizeOptions) (*speech.SynthesisStream, error) {
	pcm := bytes.Repeat([]byte{0x11, 0x22}, 6400)
	return &speech.SynthesisStream{
		Body:     io.NopCloser(bytes.NewReader(pcm)),
		MIMEType: "audio/pcm",
		Format:   speech.FormatPCM16K,
		Usage:    speech.SpeechUsage{TTSCharacters: 8},
	}, nil
}

type stubLLM struct{}

func (stubLLM) Name() string { return "stub-llm" }

func (stubLLM) GenerateContent(_ context.Context, _ *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		yield(&llm.LLMResponse{
			Content:       llm.NewContentFromText("hi there", llm.RoleModel),
			UsageMetadata: &llm.UsageMetadata{PromptTokenCount: 10, CandidatesTokenCount: 5},
			TurnComplete:  true,
		}, nil)
	}
}

func newMockOmniWSServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer func() { _ = conn.Close(websocket.StatusNormalClosure, "done") }()
		gen := uint64(1)
		for {
			_, data, rErr := conn.Read(r.Context())
			if rErr != nil {
				return
			}
			var in struct {
				Type         string `json:"type"`
				GenerationID uint64 `json:"generation_id"`
				EndOfSpeech  bool   `json:"end_of_utterance"`
			}
			if json.Unmarshal(data, &in) != nil {
				continue
			}
			switch in.Type {
			case "interrupt":
				if in.GenerationID > gen {
					gen = in.GenerationID
				}
			case "audio_in":
				if !in.EndOfSpeech {
					continue
				}
				msgs := []map[string]any{
					{"type": "transcript_delta", "generation_id": gen, "role": "user", "text": "hello", "final": true},
					{"type": "transcript_delta", "generation_id": gen, "role": "assistant", "text": "hi there", "final": true},
					{"type": "audio_out", "generation_id": gen, "audio_b64": base64.StdEncoding.EncodeToString([]byte{1, 2, 3, 4}), "seq": 1},
					{"type": "audio_out", "generation_id": gen, "audio_b64": base64.StdEncoding.EncodeToString([]byte{5, 6, 7, 8}), "seq": 2},
					{"type": "turn_complete", "generation_id": gen},
				}
				for _, m := range msgs {
					raw, _ := json.Marshal(m)
					if wErr := conn.Write(r.Context(), websocket.MessageText, raw); wErr != nil {
						return
					}
				}
			}
		}
	}))
}

func testJPEGBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := range 16 {
		for x := range 16 {
			img.Set(x, y, color.RGBA{R: 120, G: 180, B: 220, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	return buf.Bytes()
}

func TestRealtimeMultimodalPortConformance(t *testing.T) {
	srv := newMockOmniWSServer(t)
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	omniAdapter, err := omniws.New(&omniws.Config{
		Profile:       multimodal.AdapterGenericOmniWS,
		EndpointURL:   wsURL,
		AllowLoopback: true,
	})
	if err != nil {
		t.Fatalf("omniws.New: %v", err)
	}

	cascadeAdapter, err := cascade.New(&cascade.Config{
		STT:   stubSTT{},
		TTS:   stubTTS{},
		Model: stubLLM{},
	})
	if err != nil {
		t.Fatalf("cascade.New: %v", err)
	}

	adapters := []struct {
		name string
		port multimodal.RealtimeMultimodalPort
	}{
		{name: "fake", port: &fakePort{}},
		{name: "cascade", port: cascadeAdapter},
		{name: "omni_ws", port: omniAdapter},
	}

	sampleJPEG := testJPEGBytes(t)

	for _, tc := range adapters {
		t.Run(tc.name, func(t *testing.T) {
			beforeGoroutines := runtime.NumGoroutine()
			ctx := t.Context()

			sess, err := tc.port.OpenSession(ctx, &multimodal.SessionConfig{
				SessionID:       "sess-conformance",
				OwnerID:         "owner-1",
				AgentID:         "main",
				FullDuplex:      true,
				VisionEnabled:   true,
				BargeInCutoffMS: 250,
			})
			if err != nil {
				t.Fatalf("OpenSession: %v", err)
			}

			if err := sess.SendVideoFrame(ctx, multimodal.BoundedJPEGFrame{
				JPEG:   sampleJPEG,
				Width:  16,
				Height: 16,
				Seq:    1,
			}); err != nil {
				t.Fatalf("SendVideoFrame: %v", err)
			}

			if err := sess.SendAudio(ctx, multimodal.PCM16Frame{
				PCM16:          bytes.Repeat([]byte{0x01, 0x02}, 160),
				SampleRate:     16000,
				Channels:       1,
				Seq:            1,
				EndOfUtterance: true,
			}); err != nil {
				t.Fatalf("SendAudio: %v", err)
			}

			gotAudio := false
			gotTranscript := false
			deadline := time.After(3 * time.Second)
		waitLoop:
			for {
				select {
				case ev, ok := <-sess.Events():
					if !ok {
						t.Fatal("events channel closed unexpectedly")
					}
					switch ev.Kind {
					case multimodal.LiveEventTranscriptDelta:
						gotTranscript = true
					case multimodal.LiveEventAudioOut:
						if ev.Audio != nil && len(ev.Audio.PCM16) > 0 {
							gotAudio = true
						}
					case multimodal.LiveEventTurnComplete:
						break waitLoop
					default:
					}
				case <-deadline:
					t.Fatal("timed out waiting for full-duplex turn events")
				}
			}
			if !gotTranscript || !gotAudio {
				t.Fatalf("expected transcript=%v and audio=%v", gotTranscript, gotAudio)
			}

			if err := sess.SendAudio(ctx, multimodal.PCM16Frame{
				PCM16:          bytes.Repeat([]byte{0x03, 0x04}, 160),
				SampleRate:     16000,
				Channels:       1,
				Seq:            2,
				EndOfUtterance: true,
			}); err != nil {
				t.Fatalf("SendAudio second turn: %v", err)
			}

			start := time.Now()
			newGen, err := sess.Interrupt(ctx)
			elapsed := time.Since(start)
			if err != nil {
				t.Fatalf("Interrupt: %v", err)
			}
			if newGen < 2 {
				t.Fatalf("Interrupt generation = %d, want >= 2", newGen)
			}
			if elapsed >= 250*time.Millisecond {
				t.Fatalf("Interrupt took %v, want < 250ms", elapsed)
			}

			if err := sess.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}

			if _, ok := <-sess.Events(); ok {
				for range sess.Events() {
				}
			}

			waitDeadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(waitDeadline) {
				if runtime.NumGoroutine() <= beforeGoroutines+2 {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			afterGoroutines := runtime.NumGoroutine()
			if afterGoroutines > beforeGoroutines+2 {
				t.Fatalf("goroutine leak detected: before=%d after=%d", beforeGoroutines, afterGoroutines)
			}
		})
	}
}
