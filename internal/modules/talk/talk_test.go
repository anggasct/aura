package talk_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/talk"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/speech"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
)

func openTalkTestDB(t *testing.T) *talk.SQLiteStore {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "talk.db")
	sqlitetest.Seed(t, dbPath, talk.Schema())
	db, err := sqlite.Open(t.Context(), dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store, err := talk.NewSQLiteStore(db, func() time.Time {
		return time.Date(2026, 12, 18, 7, 0, 0, 0, time.UTC)
	})
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	return store
}

type recordingSink struct {
	mu     sync.Mutex
	frames []turn.HubFrame
	audio  []talk.AudioChunk
	notify chan struct{}
}

func newRecordingSink() *recordingSink {
	return &recordingSink{notify: make(chan struct{}, 256)}
}

func (s *recordingSink) SendJSON(_ context.Context, frame *turn.HubFrame) error {
	s.mu.Lock()
	s.frames = append(s.frames, *frame)
	s.mu.Unlock()
	select {
	case s.notify <- struct{}{}:
	default:
	}
	return nil
}

func (s *recordingSink) SendAudio(_ context.Context, chunk talk.AudioChunk) error {
	cp := talk.AudioChunk{
		PCM16: append([]byte(nil), chunk.PCM16...),
		Seq:   chunk.Seq,
		Gap:   chunk.Gap,
	}
	s.mu.Lock()
	s.audio = append(s.audio, cp)
	s.mu.Unlock()
	select {
	case s.notify <- struct{}{}:
	default:
	}
	return nil
}

func (s *recordingSink) snapshot() ([]turn.HubFrame, []talk.AudioChunk) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.frames), slices.Clone(s.audio)
}

func (s *recordingSink) waitUntil(t *testing.T, timeout time.Duration, pred func([]turn.HubFrame, []talk.AudioChunk) bool) {
	t.Helper()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		frames, audio := s.snapshot()
		if pred(frames, audio) {
			return
		}
		select {
		case <-s.notify:
		case <-deadline.C:
			t.Fatalf("timed out waiting for sink condition; got %d json frames, %d audio chunks", len(frames), len(audio))
		}
	}
}

type hubAdapter struct {
	hub *turn.SessionHub
}

func (h *hubAdapter) Subscribe(ctx context.Context, ownerID string) talk.HubEventSubscription {
	return h.hub.Subscribe(ctx, ownerID, "", 0)
}

func (h *hubAdapter) Epoch() string {
	return h.hub.Epoch()
}

type testTurnSubmitter struct {
	mu          sync.Mutex
	submitted   []talk.TurnRequest
	cancelled   []string
	nextTurnID  string
	submitErr   error
	onSubmitted func(talk.TurnRequest)
}

func (s *testTurnSubmitter) Submit(_ context.Context, req *talk.TurnRequest) (talk.TurnSubmission, error) {
	s.mu.Lock()
	if s.submitErr != nil {
		err := s.submitErr
		s.mu.Unlock()
		return talk.TurnSubmission{}, err
	}
	copied := *req
	s.submitted = append(s.submitted, copied)
	turnID := s.nextTurnID
	if turnID == "" {
		turnID = "turn-1"
	}
	cb := s.onSubmitted
	s.mu.Unlock()
	if cb != nil {
		cb(copied)
	}
	return talk.TurnSubmission{TurnID: turnID, SessionID: req.SessionID}, nil
}

func (s *testTurnSubmitter) Cancel(_ context.Context, sessionID string) (bool, error) {
	s.mu.Lock()
	s.cancelled = append(s.cancelled, sessionID)
	s.mu.Unlock()
	return true, nil
}

func (s *testTurnSubmitter) cancelledSessions() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.cancelled)
}

type testSTT struct {
	mu          sync.Mutex
	text        string
	language    string
	err         error
	sawWAVBytes int
}

func (s *testSTT) Transcribe(_ context.Context, src *speech.AudioSource, _ *speech.TranscribeOptions) (*speech.Transcript, error) {
	raw, err := io.ReadAll(src.Reader)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.sawWAVBytes = len(raw)
	retErr := s.err
	text := s.text
	lang := s.language
	s.mu.Unlock()
	if retErr != nil {
		return nil, retErr
	}
	if len(raw) < 44 || !bytes.Equal(raw[:4], []byte("RIFF")) || !bytes.Equal(raw[8:12], []byte("WAVE")) {
		return nil, errors.New("expected valid RIFF/WAVE header")
	}
	return &speech.Transcript{Text: text, Language: lang, ProviderID: "stub-stt"}, nil
}

type testTTS struct {
	mu      sync.Mutex
	pcm     []byte
	err     error
	blockCh chan struct{}
	started chan string
	calls   []string
}

func (s *testTTS) Synthesize(ctx context.Context, text string, _ *speech.SynthesizeOptions) (*speech.SynthesisStream, error) {
	s.mu.Lock()
	s.calls = append(s.calls, text)
	blockCh := s.blockCh
	started := s.started
	retErr := s.err
	pcm := append([]byte(nil), s.pcm...)
	s.mu.Unlock()

	if started != nil {
		select {
		case started <- text:
		default:
		}
	}
	if blockCh != nil {
		select {
		case <-blockCh:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if retErr != nil {
		return nil, retErr
	}
	return &speech.SynthesisStream{
		Body:       io.NopCloser(bytes.NewReader(pcm)),
		MIMEType:   "audio/pcm",
		Format:     speech.FormatPCM16K,
		ProviderID: "stub-tts",
	}, nil
}

func generateTonePCM16(durationMS int, amplitude float64) []byte {
	samples := durationMS * talk.PCM16SampleRate / 1000
	out := make([]byte, samples*2)
	for i := range samples {
		v := math.Sin(2*math.Pi*440*float64(i)/float64(talk.PCM16SampleRate)) * amplitude
		s := int16(v * 32767)
		binary.LittleEndian.PutUint16(out[i*2:i*2+2], uint16(s))
	}
	return out
}

func generateSilencePCM16(durationMS int) []byte {
	return make([]byte, durationMS*talk.PCM16BytesPerMS)
}

func TestSentenceChunkerStreamingCodeBlocksURLsAndBilingual(t *testing.T) {
	t.Parallel()

	chunker := talk.NewSentenceChunker(120)
	tokens := []string{
		"Halo! ",
		"Ini hasil ",
		"cek versi 3.14 di ",
		"[dokumentasi](https://example.com/docs) ",
		"dan https://raw.example.com/path?x=1.\n",
		"```go\n",
		"fmt.Println(\"skip me\")\n",
		"```\n",
		"All checks passed, and the deploy is ready, ",
		"so you can continue working on the next step without waiting for anything else in the pipeline today.",
	}

	var got []string
	for _, tok := range tokens {
		got = append(got, chunker.Push(tok)...)
	}
	got = append(got, chunker.Flush()...)

	joined := strings.Join(got, " ")
	if len(got) < 3 {
		t.Fatalf("expected >= 3 chunks, got %d: %#v", len(got), got)
	}
	if strings.Contains(joined, "Println") || strings.Contains(joined, "skip me") {
		t.Fatalf("fenced code block leaked into spoken chunks: %q", joined)
	}
	if strings.Contains(joined, "https://") {
		t.Fatalf("raw URL leaked into spoken chunks: %q", joined)
	}
	if !strings.Contains(joined, "3.14") {
		t.Fatalf("decimal number broken or dropped: %q", joined)
	}
	if !strings.Contains(joined, "dokumentasi") {
		t.Fatalf("markdown link label missing: %q", joined)
	}
	for _, chunk := range got {
		if len([]rune(chunk)) > 125 {
			t.Fatalf("chunk exceeded soft clause bound: len=%d text=%q", len([]rune(chunk)), chunk)
		}
	}
}

func TestVADEnergyOnsetSilenceEndpointAndAudioCodecs(t *testing.T) {
	t.Parallel()

	vad := talk.NewVAD(talk.DefaultVADConfig())
	silence := generateSilencePCM16(100)
	voice := generateTonePCM16(100, 0.4)

	if rms := talk.ComputePCM16RMS(silence); rms != 0 {
		t.Fatalf("silence rms = %v, want 0", rms)
	}
	if rms := talk.ComputePCM16RMS(voice); rms < 0.2 {
		t.Fatalf("voice rms = %v, want >= 0.2", rms)
	}

	for range 3 {
		if utt, ok, _ := vad.Push(silence, false); ok || len(utt) > 0 {
			t.Fatalf("silence should not trigger utterance")
		}
	}
	for range 3 {
		if _, ok, _ := vad.Push(voice, false); ok {
			t.Fatalf("active speech should not prematurely trigger")
		}
	}
	if !vad.InSpeech() {
		t.Fatalf("expected VAD to enter inSpeech after 300ms voiced audio")
	}

	var triggered []byte
	for range 10 {
		if utt, ok, _ := vad.Push(silence, false); ok {
			triggered = utt
			break
		}
	}
	if len(triggered) == 0 {
		t.Fatalf("expected silence endpointing to trigger utterance")
	}

	if _, ok, _ := vad.Push(voice, false); ok {
		t.Fatalf("unexpected trigger before EOU")
	}
	utt, ok, _ := vad.Push(silence, true)
	if !ok || len(utt) == 0 {
		t.Fatalf("explicit EOU did not trigger utterance")
	}

	wav := talk.EncodeWAVPCM16(voice, 16000, 1)
	decoded, err := talk.DecodeAudioToPCM16_16K(wav, speech.FormatWAV, "")
	if err != nil {
		t.Fatalf("DecodeAudioToPCM16_16K(wav): %v", err)
	}
	if len(decoded) != len(voice) {
		t.Fatalf("decoded wav bytes = %d, want %d", len(decoded), len(voice))
	}

	pcm24k := make([]byte, 2400*2)
	resampled, err := talk.DecodeAudioToPCM16_16K(pcm24k, speech.FormatPCM16K, speech.ProtocolOpenAIAudioCompat)
	if err != nil {
		t.Fatalf("DecodeAudioToPCM16_16K(openai pcm): %v", err)
	}
	if len(resampled) != 1600*2 {
		t.Fatalf("resampled openai 24k->16k bytes = %d, want %d", len(resampled), 1600*2)
	}
}

func TestStorePreferenceDefaultsAndPersistence(t *testing.T) {
	t.Parallel()

	store := openTalkTestDB(t)
	ctx := t.Context()

	def, err := store.GetPreference(ctx, principal.OwnerID)
	if err != nil {
		t.Fatalf("GetPreference default: %v", err)
	}
	if def.Mode != talk.ModeAuto || def.TTSMode != talk.TTSModeAuto || def.Speed != 1.0 || def.WakePhrase != talk.DefaultWakePhrase || !def.BargeInEnabled {
		t.Fatalf("unexpected default preference: %+v", def)
	}

	saved, err := store.UpsertPreference(ctx, &talk.Preference{
		OwnerID:         principal.OwnerID,
		Mode:            talk.ModeTwoWay,
		TTSMode:         talk.TTSModeServer,
		Voice:           "alloy",
		Speed:           1.25,
		Language:        "id",
		WakeWordEnabled: true,
		WakePhrase:      "Halo Aura",
		BargeInEnabled:  false,
	})
	if err != nil {
		t.Fatalf("UpsertPreference: %v", err)
	}
	reloaded, err := store.GetPreference(ctx, principal.OwnerID)
	if err != nil {
		t.Fatalf("GetPreference reload: %v", err)
	}
	if reloaded.Mode != talk.ModeTwoWay || reloaded.TTSMode != talk.TTSModeServer || reloaded.Voice != "alloy" || reloaded.Speed != 1.25 || reloaded.Language != "id" || !reloaded.WakeWordEnabled || reloaded.WakePhrase != "Halo Aura" || reloaded.BargeInEnabled || reloaded.UpdatedAt.IsZero() {
		t.Fatalf("reloaded preference mismatch: got %+v saved %+v", reloaded, saved)
	}

	if _, err := store.UpsertPreference(ctx, &talk.Preference{
		OwnerID: principal.OwnerID,
		Mode:    "invalid_mode",
		TTSMode: talk.TTSModeAuto,
		Speed:   1.0,
	}); !errors.Is(err, talk.ErrTalkValidation) || !fault.HasCode(err, talk.ErrorCodeValidation) {
		t.Fatalf("expected talk validation error, got %v", err)
	}
}

func TestManagerAutoNegotiationDeviceAndServerModes(t *testing.T) {
	t.Parallel()

	store := openTalkTestDB(t)
	hub := turn.NewSessionHub(turn.SessionHubOptions{})

	unconfiguredMgr, err := talk.NewManager(&talk.ManagerDeps{
		Store: store,
		Hub:   &hubAdapter{hub: hub},
	})
	if err != nil {
		t.Fatalf("NewManager unconfigured: %v", err)
	}
	defer unconfiguredMgr.CloseAll()

	sink1 := newRecordingSink()
	sess1, err := unconfiguredMgr.StartSession(t.Context(), principal.OwnerID, "dev-1", &talk.StartPayload{
		SessionID: "app/main/s1",
		Mode:      talk.ModeAuto,
		TTSMode:   talk.TTSModeAuto,
	}, sink1)
	if err != nil {
		t.Fatalf("StartSession auto unconfigured: %v", err)
	}
	started1 := sess1.StartedPayload()
	if started1.Mode != talk.ModeOnDevice || started1.EffectiveSTT != talk.EffectiveDevice || started1.EffectiveTTS != talk.EffectiveDevice || started1.GenerationID != 1 {
		t.Fatalf("unconfigured auto started = %+v", started1)
	}
	sess1.Close(t.Context(), true)

	configuredMgr, err := talk.NewManager(&talk.ManagerDeps{
		Store: store,
		SpeechConfig: speech.Config{
			STTProvider: "openai",
			TTSProvider: "openai",
		},
		STT: &testSTT{text: "hello"},
		TTS: &testTTS{pcm: generateTonePCM16(100, 0.2)},
		Hub: &hubAdapter{hub: hub},
	})
	if err != nil {
		t.Fatalf("NewManager configured: %v", err)
	}
	defer configuredMgr.CloseAll()

	sink2 := newRecordingSink()
	sess2, err := configuredMgr.StartSession(t.Context(), principal.OwnerID, "dev-2", &talk.StartPayload{
		SessionID: "app/main/s2",
		Mode:      talk.ModeAuto,
		TTSMode:   talk.TTSModeAuto,
	}, sink2)
	if err != nil {
		t.Fatalf("StartSession auto configured: %v", err)
	}
	started2 := sess2.StartedPayload()
	if started2.Mode != talk.ModeTwoWay || started2.EffectiveSTT != talk.EffectiveServer || started2.EffectiveTTS != talk.EffectiveServer {
		t.Fatalf("configured auto started = %+v", started2)
	}
	sess2.Close(t.Context(), true)
}

func TestTalkSessionUtteranceStreamingSpeakTextAndToolLifecycle(t *testing.T) {
	t.Parallel()

	store := openTalkTestDB(t)
	hub := turn.NewSessionHub(turn.SessionHubOptions{})
	submitter := &testTurnSubmitter{nextTurnID: "turn-device-1"}

	mgr, err := talk.NewManager(&talk.ManagerDeps{
		Store: store,
		Turns: submitter,
		Hub:   &hubAdapter{hub: hub},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.CloseAll()

	sink := newRecordingSink()
	sess, err := mgr.StartSession(t.Context(), principal.OwnerID, "dev-phone", &talk.StartPayload{
		SessionID: "app/main/talk_device",
		Mode:      talk.ModeOnDevice,
		TTSMode:   talk.TTSModeDevice,
	}, sink)
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	defer sess.Close(t.Context(), false)

	finalTrue := true
	if err := sess.HandleUtterance(t.Context(), &talk.UtterancePayload{
		TalkID:       sess.ID(),
		Text:         "Check deployment status",
		Final:        &finalTrue,
		DeliveryMode: "steer",
	}); err != nil {
		t.Fatalf("HandleUtterance: %v", err)
	}

	hub.Publish(principal.OwnerID, &turn.HubFrame{
		Stream:    turn.HubStreamChat,
		Type:      turn.EventKindToolStarted,
		SessionID: "app/main/talk_device",
		TurnID:    "turn-device-1",
		Payload:   json.RawMessage(`{"tool_name":"code_mode_run"}`),
	})
	hub.Publish(principal.OwnerID, &turn.HubFrame{
		Stream:    turn.HubStreamChat,
		Type:      turn.EventKindToolCompleted,
		SessionID: "app/main/talk_device",
		TurnID:    "turn-device-1",
		Payload:   json.RawMessage(`{"tool_name":"code_mode_run"}`),
	})
	delta1, _ := turn.EncodeModelDelta(turn.ModelDelta{Text: "Deployment is green. ", Index: 1})
	delta2, _ := turn.EncodeModelDelta(turn.ModelDelta{Text: "No alerts active.", Index: 2})
	hub.Publish(principal.OwnerID, &turn.HubFrame{
		Stream:    turn.HubStreamChat,
		Type:      turn.EventKindModelDelta,
		SessionID: "app/main/talk_device",
		TurnID:    "turn-device-1",
		Payload:   delta1,
	})
	hub.Publish(principal.OwnerID, &turn.HubFrame{
		Stream:    turn.HubStreamChat,
		Type:      turn.EventKindModelDelta,
		SessionID: "app/main/talk_device",
		TurnID:    "turn-device-1",
		Payload:   delta2,
	})
	hub.Publish(principal.OwnerID, &turn.HubFrame{
		Stream:    turn.HubStreamChat,
		Type:      turn.EventKindTurnCompleted,
		SessionID: "app/main/talk_device",
		TurnID:    "turn-device-1",
	})

	sink.waitUntil(t, 3*time.Second, func(frames []turn.HubFrame, _ []talk.AudioChunk) bool {
		for _, f := range frames {
			if f.Type == talk.FrameTypeTalkAudioEnd {
				return true
			}
		}
		return false
	})

	frames, _ := sink.snapshot()
	var sawWorking, sawSpeak1, sawSpeak2 bool
	for _, f := range frames {
		switch f.Type {
		case talk.FrameTypeTalkState:
			var st talk.StatePayload
			if json.Unmarshal(f.Payload, &st) == nil && st.State == talk.StateWorking && st.ActiveTool == "code_mode_run" && st.WorkRunning {
				sawWorking = true
			}
		case talk.FrameTypeTalkSpeakText:
			var sp talk.SpeakTextPayload
			if json.Unmarshal(f.Payload, &sp) == nil {
				if strings.Contains(sp.Text, "Deployment is green.") {
					sawSpeak1 = true
				}
				if strings.Contains(sp.Text, "No alerts active.") {
					sawSpeak2 = true
				}
			}
		}
	}
	if !sawWorking || !sawSpeak1 || !sawSpeak2 {
		t.Fatalf("missing expected frames: working=%v speak1=%v speak2=%v", sawWorking, sawSpeak1, sawSpeak2)
	}
}

func TestTalkSessionTwoWayServerAudioAndTTSFallback(t *testing.T) {
	t.Parallel()

	store := openTalkTestDB(t)
	hub := turn.NewSessionHub(turn.SessionHubOptions{})
	stt := &testSTT{text: "Ping server", language: "en"}
	tts := &testTTS{pcm: generateTonePCM16(200, 0.25)}
	submitter := &testTurnSubmitter{
		nextTurnID: "turn-2way",
		onSubmitted: func(req talk.TurnRequest) {
			d, _ := turn.EncodeModelDelta(turn.ModelDelta{Text: "Pong from server.", Index: 1})
			hub.Publish(ownerOrDefault(req.OwnerID), &turn.HubFrame{
				Stream:    turn.HubStreamChat,
				Type:      turn.EventKindModelDelta,
				SessionID: req.SessionID,
				TurnID:    "turn-2way",
				Payload:   d,
			})
			hub.Publish(ownerOrDefault(req.OwnerID), &turn.HubFrame{
				Stream:    turn.HubStreamChat,
				Type:      turn.EventKindTurnCompleted,
				SessionID: req.SessionID,
				TurnID:    "turn-2way",
			})
		},
	}

	mgr, err := talk.NewManager(&talk.ManagerDeps{
		Store: store,
		SpeechConfig: speech.Config{
			STTProvider: "stub-stt",
			TTSProvider: "stub-tts",
		},
		STT:   stt,
		TTS:   tts,
		Turns: submitter,
		Hub:   &hubAdapter{hub: hub},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.CloseAll()

	sink := newRecordingSink()
	sess, err := mgr.StartSession(t.Context(), principal.OwnerID, "dev-2way", &talk.StartPayload{
		SessionID: "app/main/talk_2way",
		Mode:      talk.ModeTwoWay,
		TTSMode:   talk.TTSModeServer,
	}, sink)
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	defer sess.Close(t.Context(), false)

	voice := generateTonePCM16(250, 0.35)
	if err := sess.PushAudio(t.Context(), voice, 1, false, true); err != nil {
		t.Fatalf("PushAudio: %v", err)
	}

	sink.waitUntil(t, 3*time.Second, func(frames []turn.HubFrame, audio []talk.AudioChunk) bool {
		if len(audio) == 0 {
			return false
		}
		for _, f := range frames {
			if f.Type == talk.FrameTypeTalkAudioEnd {
				return true
			}
		}
		return false
	})

	_, audio := sink.snapshot()
	if len(audio) < 2 {
		t.Fatalf("expected >= 2 100ms audio chunks, got %d", len(audio))
	}

	tts.mu.Lock()
	tts.err = errors.New("provider 503")
	tts.mu.Unlock()

	finalTrue := true
	if err := sess.HandleUtterance(t.Context(), &talk.UtterancePayload{
		TalkID: sess.ID(),
		Text:   "Fallback check",
		Final:  &finalTrue,
	}); err != nil {
		t.Fatalf("HandleUtterance fallback: %v", err)
	}

	sink.waitUntil(t, 3*time.Second, func(frames []turn.HubFrame, _ []talk.AudioChunk) bool {
		var sawErr, sawFallbackSpeak bool
		for _, f := range frames {
			if f.Type == talk.FrameTypeTalkError {
				var ep talk.ErrorPayload
				if json.Unmarshal(f.Payload, &ep) == nil && ep.Fallback == talk.FallbackDeviceTTS {
					sawErr = true
				}
			}
			if f.Type == talk.FrameTypeTalkSpeakText {
				var sp talk.SpeakTextPayload
				if json.Unmarshal(f.Payload, &sp) == nil && strings.Contains(sp.Text, "Pong from server.") {
					sawFallbackSpeak = true
				}
			}
		}
		return sawErr && sawFallbackSpeak
	})
}

func TestTalkSessionBargeInInterruptSpeechAndCancelTurn(t *testing.T) {
	t.Parallel()

	store := openTalkTestDB(t)
	hub := turn.NewSessionHub(turn.SessionHubOptions{})
	submitter := &testTurnSubmitter{nextTurnID: "turn-barge"}
	tts := &testTTS{
		pcm:     generateTonePCM16(200, 0.25),
		blockCh: make(chan struct{}),
		started: make(chan string, 4),
	}

	mgr, err := talk.NewManager(&talk.ManagerDeps{
		Store: store,
		SpeechConfig: speech.Config{
			STTProvider: "stub-stt",
			TTSProvider: "stub-tts",
		},
		STT:   &testSTT{text: "ok"},
		TTS:   tts,
		Turns: submitter,
		Hub:   &hubAdapter{hub: hub},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.CloseAll()

	sink := newRecordingSink()
	sess, err := mgr.StartSession(t.Context(), principal.OwnerID, "dev-barge", &talk.StartPayload{
		SessionID: "app/main/talk_barge",
		Mode:      talk.ModeTwoWay,
		TTSMode:   talk.TTSModeServer,
	}, sink)
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	defer sess.Close(t.Context(), false)

	finalTrue := true
	if err := sess.HandleUtterance(t.Context(), &talk.UtterancePayload{
		TalkID: sess.ID(),
		Text:   "Run long analysis",
		Final:  &finalTrue,
	}); err != nil {
		t.Fatalf("HandleUtterance: %v", err)
	}
	genBefore := sess.GenerationID()

	hub.Publish(principal.OwnerID, &turn.HubFrame{
		Stream:    turn.HubStreamChat,
		Type:      turn.EventKindToolStarted,
		SessionID: "app/main/talk_barge",
		TurnID:    "turn-barge",
		Payload:   json.RawMessage(`{"tool_name":"shell_exec"}`),
	})
	d, _ := turn.EncodeModelDelta(turn.ModelDelta{Text: "Starting long analysis now. ", Index: 1})
	hub.Publish(principal.OwnerID, &turn.HubFrame{
		Stream:    turn.HubStreamChat,
		Type:      turn.EventKindModelDelta,
		SessionID: "app/main/talk_barge",
		TurnID:    "turn-barge",
		Payload:   d,
	})

	select {
	case <-tts.started:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for TTS synthesis to begin")
	}

	if err := sess.HandleBargeIn(t.Context(), &talk.BargeInPayload{
		TalkID:       sess.ID(),
		GenerationID: genBefore,
		Action:       talk.BargeInInterruptSpeech,
	}); err != nil {
		t.Fatalf("HandleBargeIn(interrupt_speech): %v", err)
	}
	genAfter := sess.GenerationID()
	if genAfter <= genBefore {
		t.Fatalf("generation_id did not bump: before=%d after=%d", genBefore, genAfter)
	}
	if got := submitter.cancelledSessions(); len(got) != 0 {
		t.Fatalf("interrupt_speech must not cancel running turn; cancelled=%v", got)
	}
	if sum := sess.Summary(); !sum.WorkRunning {
		t.Fatalf("expected work_running=true to persist after interrupt_speech")
	}

	if err := sess.HandleBargeIn(t.Context(), &talk.BargeInPayload{
		TalkID:       sess.ID(),
		GenerationID: genAfter,
		Action:       talk.BargeInCancelTurn,
	}); err != nil {
		t.Fatalf("HandleBargeIn(cancel_turn): %v", err)
	}
	if got := submitter.cancelledSessions(); len(got) != 1 || got[0] != "app/main/talk_barge" {
		t.Fatalf("cancel_turn cancelled = %v, want [app/main/talk_barge]", got)
	}
	if sum := sess.Summary(); sum.WorkRunning {
		t.Fatalf("expected work_running=false after cancel_turn")
	}
}

func TestTalkOperationsStatusConfigureAndSessions(t *testing.T) {
	t.Parallel()

	db := operationtest.OpenDatabase(t, talk.Schema())
	mod, err := talk.New(&talk.ModuleDeps{
		DB: db,
		SpeechConfig: speech.Config{
			STTProvider: "openai",
			TTSProvider: "elevenlabs",
		},
		STT: &testSTT{text: "ok"},
		TTS: &testTTS{pcm: generateTonePCM16(100, 0.2)},
	})
	if err != nil {
		t.Fatalf("talk.New: %v", err)
	}
	defer mod.Close()

	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{talk.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding {
			return mod.Bindings()
		},
	})

	ownerCaller := operation.Caller{
		Surface:     operation.SurfaceCLI,
		PrincipalID: principal.OwnerID,
		Class:       principal.ClassOwner,
	}

	cfgRes, err := rig.Registry.Invoke(t.Context(), "talk.configure", &operation.Call{
		Caller: ownerCaller,
		Input:  json.RawMessage(`{"mode":"on_device","tts_mode":"device","voice":"nova","speed":1.2,"language":"id","wake_word_enabled":true,"wake_phrase":"Hey Aura","barge_in_enabled":true}`),
	})
	if err != nil {
		t.Fatalf("talk.configure: %v", err)
	}
	if !strings.Contains(string(cfgRes.Data), `"mode":"on_device"`) || !strings.Contains(string(cfgRes.Data), `"speed":1.2`) {
		t.Fatalf("unexpected talk.configure result: %s", cfgRes.Data)
	}

	sink := newRecordingSink()
	sess, err := mod.Manager().StartSession(t.Context(), principal.OwnerID, "dev-ops", &talk.StartPayload{
		SessionID: "app/main/ops_talk",
	}, sink)
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	defer sess.Close(t.Context(), false)

	statusRes, err := rig.Registry.Invoke(t.Context(), "talk.status", &operation.Call{
		Caller: ownerCaller,
		Input:  json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("talk.status: %v", err)
	}
	var stBody map[string]any
	if err := json.Unmarshal(statusRes.Data, &stBody); err != nil {
		t.Fatalf("decode talk.status: %v", err)
	}
	if stBody["active_sessions"] != float64(1) || stBody["stt_provider"] != "openai" || stBody["tts_provider"] != "elevenlabs" || stBody["mode"] != "on_device" {
		t.Fatalf("unexpected talk.status body: %+v", stBody)
	}

	listRes, err := rig.Registry.Invoke(t.Context(), "talk.sessions", &operation.Call{
		Caller: ownerCaller,
		Input:  json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("talk.sessions: %v", err)
	}
	if !strings.Contains(string(listRes.Data), sess.ID()) || !strings.Contains(string(listRes.Data), "dev-ops") {
		t.Fatalf("unexpected talk.sessions output: %s", listRes.Data)
	}
}

func ownerOrDefault(ownerID string) string {
	if ownerID != "" {
		return ownerID
	}
	return principal.OwnerID
}
