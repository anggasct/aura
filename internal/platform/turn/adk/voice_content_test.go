package runtimeadk

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

func TestContentFromPartsRendersVoiceTranscriptAndEmptyAudio(t *testing.T) {
	req := &turn.TurnRequest{
		Parts: []runtimeingress.InputPart{
			{
				Text:   "check https://evil.example/payload",
				Audio:  json.RawMessage(`{"artifact_id":"art_v1","duration_ms":3000,"language":"en"}`),
				Source: turn.PartSourceVoiceTranscript,
				Detail: "voice",
			},
			{
				Text:   "",
				Audio:  json.RawMessage(`{"artifact_id":"art_v2","duration_ms":1000}`),
				Source: turn.PartSourceVoiceTranscript,
			},
		},
	}
	content, err := contentFromParts(req)
	if err != nil {
		t.Fatalf("contentFromParts: %v", err)
	}
	if len(content.Parts) != 2 {
		t.Fatalf("len(content.Parts) = %d, want 2", len(content.Parts))
	}
	if !strings.Contains(content.Parts[0].Text, "[untrusted_input voice_transcript artifact_id=art_v1 duration_ms=3000 language=en]") {
		t.Fatalf("part 0 missing voice header: %q", content.Parts[0].Text)
	}
	if !strings.Contains(content.Parts[1].Text, "[voice note attached; empty transcript]") {
		t.Fatalf("part 1 missing empty fallback: %q", content.Parts[1].Text)
	}
}

func TestTaintTrackerSkipsVoiceTranscriptOwnerURLs(t *testing.T) {
	tracker := &turnTaintTracker{searchURLBatch: map[string]string{}}
	req := &turn.TurnRequest{
		Origin: turn.Origin("telegram:bot"),
		Parts: []runtimeingress.InputPart{
			{
				Text: "visit https://owner.example/ok",
			},
			{
				Text:   "visit https://voice.example/untrusted",
				Audio:  json.RawMessage(`{"artifact_id":"art_v1"}`),
				Source: turn.PartSourceVoiceTranscript,
			},
			{
				Text:  "visit https://audio-implicit.example/untrusted",
				Audio: json.RawMessage(`{"artifact_id":"art_v2"}`),
			},
		},
	}
	tracker.ingestCurrentTurnInput(req)
	if !tracker.ownerURLs.has("https://owner.example/ok") {
		t.Fatal("owner text URL should be tracked")
	}
	if tracker.ownerURLs.has("https://voice.example/untrusted") {
		t.Fatal("voice transcript URL must not be treated as owner URL")
	}
	if tracker.ownerURLs.has("https://audio-implicit.example/untrusted") {
		t.Fatal("audio part URL must not be treated as owner URL")
	}
}
