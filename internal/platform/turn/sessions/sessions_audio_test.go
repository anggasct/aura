package runtimesessions

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPartValidateAudioEnvelope(t *testing.T) {
	valid := &Part{
		Text:   "hello",
		Audio:  json.RawMessage(`{"kind":"audio_ref.v1","artifact_id":"art_1"}`),
		Source: "voice_transcript",
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid audio part rejected: %v", err)
	}

	invalidJSON := &Part{Audio: json.RawMessage(`{"kind":`)}
	if err := invalidJSON.Validate(); err == nil {
		t.Fatal("invalid audio json should fail validation")
	}

	oversized := &Part{Audio: json.RawMessage(`"` + strings.Repeat("a", MaxAudioEnvelopeBytes) + `"`)}
	if err := oversized.Validate(); err == nil {
		t.Fatal("oversized audio envelope should fail validation")
	}
}
