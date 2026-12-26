package meetings

import (
	"context"
	"errors"
	"iter"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/privacy"
	"github.com/anggasct/aura/internal/platform/speech"
)

type stubSTTPort struct {
	providerID string
	text       string
	confidence float64
	err        error
	calls      int
}

func (s *stubSTTPort) Transcribe(_ context.Context, _ *speech.AudioSource, _ *speech.TranscribeOptions) (*speech.Transcript, error) {
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	conf := s.confidence
	return &speech.Transcript{
		Text:       s.text,
		Confidence: &conf,
		ProviderID: s.providerID,
	}, nil
}

type wireCapturingLLM struct {
	name         string
	capturedText string
	replyText    string
	sawTools     bool
	calls        int
}

func (w *wireCapturingLLM) Name() string { return w.name }

func (w *wireCapturingLLM) GenerateContent(_ context.Context, req *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		w.calls++
		if len(req.Tools) > 0 || (req.Config != nil && len(req.Config.Tools) > 0) {
			w.sawTools = true
		}
		var b strings.Builder
		for _, c := range req.Contents {
			if c == nil {
				continue
			}
			for _, p := range c.Parts {
				if p != nil {
					b.WriteString(p.Text)
				}
			}
		}
		w.capturedText = b.String()
		reply := w.replyText
		if reply == "" {
			reply = w.capturedText
		}
		yield(&llm.LLMResponse{
			Content:      llm.NewContentFromText(reply, llm.RoleModel),
			ModelVersion: w.name,
			TurnComplete: true,
		}, nil)
	}
}

type testSecretScreen struct {
	values []string
}

func (s testSecretScreen) Contains(text string) bool {
	for _, v := range s.values {
		if v != "" && strings.Contains(text, v) {
			return true
		}
	}
	return false
}

func TestLocalPrioritySTTAndPreEgressPII(t *testing.T) {
	localSTT := &stubSTTPort{providerID: "whisper-local", text: "Local transcript", confidence: 0.92}
	cloudSTT := &stubSTTPort{providerID: "openai-cloud", text: "Cloud transcript", confidence: 0.95}

	router := NewSTTRouter(&STTRouterOptions{
		LocalSTT:             localSTT,
		LocalProviderID:      "whisper-local",
		CloudSTT:             cloudSTT,
		CloudProviderID:      "openai-cloud",
		AllowCloudFallback:   true,
		MinSegmentConfidence: 0.45,
	})

	pcm := make([]byte, pcm16BytesPerMS*100)
	normalMeeting := &Meeting{ID: "mtg-1", OwnerID: "owner-1", AgentID: "main", Confidential: false}
	res, err := router.TranscribeChunk(t.Context(), normalMeeting, pcm, 100)
	if err != nil {
		t.Fatalf("TranscribeChunk local priority: %v", err)
	}
	if res.EgressZone != EgressZoneLocal || localSTT.calls != 1 || cloudSTT.calls != 0 {
		t.Fatalf("expected local STT priority, got zone=%s localCalls=%d cloudCalls=%d", res.EgressZone, localSTT.calls, cloudSTT.calls)
	}

	failingLocal := &stubSTTPort{providerID: "whisper-local", err: errors.New("local server offline")}
	confRouter := NewSTTRouter(&STTRouterOptions{
		LocalSTT:             failingLocal,
		LocalProviderID:      "whisper-local",
		CloudSTT:             cloudSTT,
		CloudProviderID:      "openai-cloud",
		AllowCloudFallback:   true,
		MinSegmentConfidence: 0.45,
	})
	confMeeting := &Meeting{ID: "mtg-conf", OwnerID: "owner-1", AgentID: "main", Confidential: true}
	if _, err := confRouter.TranscribeChunk(t.Context(), confMeeting, pcm, 100); !fault.HasCode(err, ErrorCodeConfidentialLocalOnly) {
		t.Fatalf("expected ErrorCodeConfidentialLocalOnly for confidential meeting cloud fallback, got %v", err)
	}
	if cloudSTT.calls != 0 {
		t.Fatalf("cloud STT must not be called for confidential meeting")
	}

	wireLLM := &wireCapturingLLM{
		name:      "cloud-gpt",
		replyText: "- Contact <<PII_ECHO>>",
	}
	synth, err := NewLLMSynthesizer(&LLMSynthesizerOptions{
		CloudLLM:      wireLLM,
		PrivacyConfig: privacy.Default(),
		SecretScreen:  testSecretScreen{values: []string{"sk-super-secret-value-1234567890"}},
	})
	if err != nil {
		t.Fatalf("NewLLMSynthesizer: %v", err)
	}

	if _, err := synth.UpdateRollingNotes(t.Context(), confMeeting, "", []TranscriptSegment{
		{Seq: 1, SpeakerLabel: "Owner", StartMS: 0, EndMS: 1000, Text: "Confidential topic"},
	}); !fault.HasCode(err, ErrorCodeConfidentialLocalOnly) {
		t.Fatalf("expected ErrorCodeConfidentialLocalOnly when cloud LLM is only option for confidential meeting, got %v", err)
	}

	rawEmail := "alice.secret@example.com"
	rawPhone := "+1-415-555-0199"
	_, err = synth.UpdateRollingNotes(t.Context(), normalMeeting, "", []TranscriptSegment{
		{Seq: 1, SpeakerLabel: "Owner", StartMS: 0, EndMS: 2000, Text: "Reach me at " + rawEmail + " or " + rawPhone},
	})
	if err != nil {
		t.Fatalf("UpdateRollingNotes cloud with PII scrub: %v", err)
	}
	if strings.Contains(wireLLM.capturedText, rawEmail) {
		t.Fatalf("raw email leaked onto cloud LLM wire: %q", wireLLM.capturedText)
	}
	if strings.Contains(wireLLM.capturedText, rawPhone) {
		t.Fatalf("raw phone leaked onto cloud LLM wire: %q", wireLLM.capturedText)
	}
	if !strings.Contains(wireLLM.capturedText, "<<PII:") {
		t.Fatalf("expected nonced PII pseudonym placeholder on cloud LLM wire, got %q", wireLLM.capturedText)
	}
}
