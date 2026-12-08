package config

import (
	"slices"
	"testing"

	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/speech"
)

func TestSpeechConfigSecretsAndValidation(t *testing.T) {
	t.Setenv("AURA_SPEECH_SECRET_VAL", "super-secret-speech-token-99")

	groqRef, err := secret.ParseRef("env://AURA_SPEECH_SECRET_VAL")
	if err != nil {
		t.Fatal(err)
	}
	cfg := Default()
	cfg.Speech.Providers["groq"] = speech.ProviderConfig{
		Protocol:      speech.ProtocolOpenAIAudioCompat,
		BaseURL:       "https://api.groq.com/openai/v1",
		STTModel:      "whisper-large-v3-turbo",
		Auth:          speech.AuthBearer,
		CredentialRef: groqRef,
	}
	if err := cfg.Speech.Validate(); err != nil {
		t.Fatalf("Speech.Validate() disabled = %v", err)
	}

	secrets := ConfiguredSecrets(&cfg)
	found := false
	for _, s := range secrets {
		if s.Name == "speech_provider_groq" {
			found = true
			if !s.Optional {
				t.Fatalf("unused speech secret should be optional when voice_notes disabled")
			}
		}
	}
	if !found {
		t.Fatalf("ConfiguredSecrets missing speech_provider_groq")
	}

	vals := configuredSecretValues(&cfg)
	if !slices.Contains(vals, "super-secret-speech-token-99") {
		t.Fatalf("configuredSecretValues missing speech credential for redaction")
	}

	cfg.Speech.VoiceNotes.Enabled = true
	cfg.Speech.STTProvider = "groq"
	if err := cfg.Speech.Validate(); err != nil {
		t.Fatalf("Speech.Validate() enabled = %v", err)
	}
	for _, s := range ConfiguredSecrets(&cfg) {
		if s.Name == "speech_provider_groq" && s.Optional {
			t.Fatalf("active speech secret must be required (Optional=false)")
		}
	}
}
