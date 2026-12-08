package speech

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/usage"
)

func TestServiceOpenAIFallbackAndUsageMetering(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)

	var primaryHits atomic.Int32
	primarySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryHits.Add(1)
		if r.URL.Path == "/v1/audio/transcriptions" {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":"secret-upstream-body-never-leak"}`))
			return
		}
		if r.URL.Path == "/v1/audio/speech" {
			w.Header().Set("Content-Type", "audio/ogg")
			_, _ = w.Write(buildValidOggOpus(t, 1, 48000*2+312))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer primarySrv.Close()

	var backupHits atomic.Int32
	backupSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backupHits.Add(1)
		if r.URL.Path != "/v1/audio/transcriptions" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if err := r.ParseMultipartForm(4 << 20); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.FormValue("model") != "whisper-local" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"text":     "Halo Aura\x00, cek jadwal hari ini.",
			"language": "id",
			"duration": 4.2,
		})
	}))
	defer backupSrv.Close()

	t.Setenv("AURA_TEST_SPEECH_KEY", "sk-test-speech-secret-9999")
	keyRef, err := secret.ParseRef("env://AURA_TEST_SPEECH_KEY")
	if err != nil {
		t.Fatal(err)
	}
	cfg := Default()
	cfg.STTProvider = "primary"
	cfg.STTFallback = []string{"local"}
	cfg.TTSProvider = "primary"
	cfg.VoiceNotes.Enabled = true
	cfg.TTS.Enabled = true
	cfg.Providers = map[string]ProviderConfig{
		"primary": {
			Protocol:                  ProtocolOpenAIAudioCompat,
			BaseURL:                   primarySrv.URL + "/v1",
			STTModel:                  "whisper-1",
			TTSModel:                  "tts-1",
			Auth:                      AuthBearer,
			CredentialRef:             keyRef,
			AllowPrivateEndpoint:      true,
			DataRegion:                "us",
			RetentionPolicy:           "zero_retention",
			PriceMicrosPerAudioSecond: 100,
			PriceMicrosPerTTSChar:     15,
		},
		"local": {
			Protocol:                  ProtocolOpenAIAudioCompat,
			BaseURL:                   backupSrv.URL + "/v1",
			STTModel:                  "whisper-local",
			Auth:                      AuthNone,
			AllowPrivateEndpoint:      true,
			DataRegion:                "local",
			RetentionPolicy:           "local_only",
			PriceMicrosPerAudioSecond: 0,
		},
	}

	db := sqlitetest.OpenMigrated(t, usage.Schema())
	prices := usage.NewPriceRegistry()
	if err := RegisterPrices(&cfg, prices, now.Add(-time.Hour)); err != nil {
		t.Fatalf("RegisterPrices: %v", err)
	}
	ledger, err := usage.NewLedger(db, &usage.LedgerOptions{
		Prices:           prices,
		Currency:         "USD",
		DailyCapMicros:   10000,
		MonthlyCapMicros: 100000,
		Now:              func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewLedger: %v", err)
	}

	svc, err := NewService(&ServiceOptions{
		Config: cfg,
		Ledger: ledger,
		Now:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	ogg := buildValidOggOpus(t, 1, 48000*4+312)
	tr, err := svc.Transcribe(ctx, &AudioSource{
		Reader:       io.NopCloser(bytes.NewReader(ogg)),
		FileName:     "note.ogg",
		MIMEType:     "audio/ogg",
		SourceDigest: "sha256:abc",
		SizeBytes:    int64(len(ogg)),
		DurationMS:   4000,
	}, &TranscribeOptions{
		Language: "id",
		Budget:   BudgetContext{InvocationBaseID: "turn-1", PrincipalID: "owner", PrincipalClass: "owner"},
	})
	if err != nil {
		t.Fatalf("Transcribe with fallback: %v", err)
	}
	if primaryHits.Load() != 1 || backupHits.Load() != 1 {
		t.Fatalf("hits primary=%d backup=%d, want 1 and 1", primaryHits.Load(), backupHits.Load())
	}
	if tr.ProviderID != "local" || tr.Text != "Halo Aura, cek jadwal hari ini." || tr.Usage.CostMicros != 0 {
		t.Fatalf("transcript = %+v", tr)
	}

	stream, err := svc.Synthesize(ctx, "Halo, jadwal hari ini kosong.", &SynthesizeOptions{
		Budget: BudgetContext{InvocationBaseID: "turn-1", PrincipalID: "owner", PrincipalClass: "owner"},
	})
	if err != nil {
		t.Fatalf("Synthesize: %v", err)
	}
	defer func() { _ = stream.Body.Close() }()
	outBytes, err := io.ReadAll(stream.Body)
	if err != nil || len(outBytes) == 0 {
		t.Fatalf("read tts stream: len=%d err=%v", len(outBytes), err)
	}
	if stream.Usage.TTSCharacters != 29 || stream.Usage.CostMicros != 29*15 {
		t.Fatalf("tts usage = %+v, want chars=29 cost=%d", stream.Usage, 29*15)
	}
}

func TestServiceNoFallbackOnAuthOrClientErrorAndElevenLabsGemini(t *testing.T) {
	ctx := t.Context()

	var elHits atomic.Int32
	elSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		elHits.Add(1)
		if r.Header.Get("xi-api-key") != "el-key-123" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/v1/text-to-speech/") {
			_, _ = w.Write(buildValidOggOpus(t, 1, 48000+312))
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"detail":"bad audio raw provider body"}`))
	}))
	defer elSrv.Close()

	var gemHits atomic.Int32
	gemSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gemHits.Add(1)
		if r.Header.Get("x-goog-api-key") != "gem-key-123" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []map[string]any{
				{"content": map[string]any{
					"parts": []map[string]any{{"text": `{"text":"Gemini heard you","language":"en"}`}},
				}},
			},
		})
	}))
	defer gemSrv.Close()

	t.Setenv("AURA_EL_KEY", "el-key-123")
	t.Setenv("AURA_GEM_KEY", "gem-key-123")

	elRef, _ := secret.ParseRef("env://AURA_EL_KEY")
	gemRef, _ := secret.ParseRef("env://AURA_GEM_KEY")
	cfg := Default()
	cfg.STTProvider = "el"
	cfg.STTFallback = []string{"gem"}
	cfg.TTSProvider = "el"
	cfg.VoiceNotes.Enabled = true
	cfg.TTS.Enabled = true
	cfg.Providers = map[string]ProviderConfig{
		"el": {
			Protocol:             ProtocolElevenLabs,
			BaseURL:              elSrv.URL,
			STTModel:             "scribe_v1",
			TTSModel:             "eleven_turbo_v2_5",
			Auth:                 AuthXIAPIKey,
			CredentialRef:        elRef,
			AllowPrivateEndpoint: true,
		},
		"gem": {
			Protocol:             ProtocolGeminiAudio,
			BaseURL:              gemSrv.URL,
			STTModel:             "gemini-2.5-flash",
			Auth:                 AuthGoogHeader,
			CredentialRef:        gemRef,
			AllowPrivateEndpoint: true,
		},
	}

	svc, err := NewService(&ServiceOptions{Config: cfg})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	ogg := buildValidOggOpus(t, 1, 48000+312)
	_, err = svc.Transcribe(ctx, &AudioSource{Reader: bytes.NewReader(ogg), MIMEType: "audio/ogg"}, &TranscribeOptions{})
	if !fault.HasCode(err, ErrorCodeInvalidAudio) {
		t.Fatalf("400 err = %v, want %s", err, ErrorCodeInvalidAudio)
	}
	if strings.Contains(err.Error(), "bad audio raw provider body") {
		t.Fatalf("provider raw error body leaked: %v", err)
	}
	if gemHits.Load() != 0 {
		t.Fatalf("fallback ran on 400 invalid audio (gemHits=%d)", gemHits.Load())
	}

	gemTr, err := svc.Transcribe(ctx, &AudioSource{Reader: bytes.NewReader(ogg), MIMEType: "audio/ogg"}, &TranscribeOptions{ProviderID: "gem"})
	if err != nil || gemTr.Text != "Gemini heard you" || gemTr.Language != "en" {
		t.Fatalf("gemini stt = (%+v, %v)", gemTr, err)
	}

	if _, err := svc.Transcribe(ctx, &AudioSource{
		Reader:    bytes.NewReader(ogg),
		MIMEType:  "audio/ogg",
		SizeBytes: maxGeminiInlineAudioBytes + 1,
	}, &TranscribeOptions{ProviderID: "gem"}); !fault.HasCode(err, ErrorCodeAudioTooLarge) {
		t.Fatalf("gemini oversize err = %v, want %s", err, ErrorCodeAudioTooLarge)
	}

	ttsStream, err := svc.Synthesize(ctx, "Hello from ElevenLabs", &SynthesizeOptions{Voice: "Rachel"})
	if err != nil {
		t.Fatalf("elevenlabs tts: %v", err)
	}
	_ = ttsStream.Body.Close()
}

func TestLoopbackClientRefusesRedirects(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1:9999/other", http.StatusFound)
	}))
	defer srv.Close()

	cfg := Default()
	cfg.STTProvider = "local"
	cfg.VoiceNotes.Enabled = true
	cfg.Providers = map[string]ProviderConfig{
		"local": {
			Protocol:             ProtocolOpenAIAudioCompat,
			BaseURL:              srv.URL + "/v1",
			STTModel:             "whisper-tiny",
			Auth:                 AuthNone,
			AllowPrivateEndpoint: true,
		},
	}
	svc, err := NewService(&ServiceOptions{Config: cfg})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	ogg := buildValidOggOpus(t, 1, 48000+312)
	if _, err := svc.Transcribe(t.Context(), &AudioSource{Reader: bytes.NewReader(ogg), MIMEType: "audio/ogg"}, &TranscribeOptions{}); err == nil {
		t.Fatal("expected redirect refusal error")
	}
}
