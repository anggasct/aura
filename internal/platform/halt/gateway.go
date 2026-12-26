package halt

import (
	"context"
	"iter"

	"github.com/anggasct/aura/internal/platform/embedding"
	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/speech"
)

type gatedLLM struct {
	inner   llm.LLM
	gate    Gate
	ownerID string
}

func WrapLLM(inner llm.LLM, gate Gate, ownerID string) llm.LLM {
	if inner == nil || gate == nil {
		return inner
	}
	return &gatedLLM{
		inner:   inner,
		gate:    gate,
		ownerID: normalizeOwnerID(ownerID),
	}
}

func (g *gatedLLM) Name() string {
	return g.inner.Name()
}

func (g *gatedLLM) GenerateContent(ctx context.Context, req *llm.LLMRequest, stream bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		if err := Check(ctx, g.gate, g.ownerID); err != nil {
			yield(nil, err)
			return
		}
		for resp, err := range g.inner.GenerateContent(ctx, req, stream) {
			if !yield(resp, err) {
				return
			}
		}
	}
}

type gatedEmbedder struct {
	inner   embedding.Provider
	gate    Gate
	ownerID string
}

func WrapEmbedder(inner embedding.Provider, gate Gate, ownerID string) embedding.Provider {
	if inner == nil || gate == nil {
		return inner
	}
	return &gatedEmbedder{
		inner:   inner,
		gate:    gate,
		ownerID: normalizeOwnerID(ownerID),
	}
}

func (g *gatedEmbedder) Embed(ctx context.Context, role embedding.Role, texts []string) ([][]float32, error) {
	if err := Check(ctx, g.gate, g.ownerID); err != nil {
		return nil, err
	}
	return g.inner.Embed(ctx, role, texts)
}

func (g *gatedEmbedder) ModelID() string {
	return g.inner.ModelID()
}

func (g *gatedEmbedder) Dimensions() int {
	return g.inner.Dimensions()
}

type gatedSTT struct {
	inner   speech.SpeechToTextPort
	gate    Gate
	ownerID string
}

func WrapSpeechToText(inner speech.SpeechToTextPort, gate Gate, ownerID string) speech.SpeechToTextPort {
	if inner == nil || gate == nil {
		return inner
	}
	return &gatedSTT{inner: inner, gate: gate, ownerID: normalizeOwnerID(ownerID)}
}

func (g *gatedSTT) Transcribe(ctx context.Context, src *speech.AudioSource, opts *speech.TranscribeOptions) (*speech.Transcript, error) {
	if err := Check(ctx, g.gate, g.ownerID); err != nil {
		return nil, err
	}
	return g.inner.Transcribe(ctx, src, opts)
}

type gatedTTS struct {
	inner   speech.TextToSpeechPort
	gate    Gate
	ownerID string
}

func WrapTextToSpeech(inner speech.TextToSpeechPort, gate Gate, ownerID string) speech.TextToSpeechPort {
	if inner == nil || gate == nil {
		return inner
	}
	return &gatedTTS{inner: inner, gate: gate, ownerID: normalizeOwnerID(ownerID)}
}

func (g *gatedTTS) Synthesize(ctx context.Context, text string, opts *speech.SynthesizeOptions) (*speech.SynthesisStream, error) {
	if err := Check(ctx, g.gate, g.ownerID); err != nil {
		return nil, err
	}
	return g.inner.Synthesize(ctx, text, opts)
}

type gatedRealtimeSpeech struct {
	inner   speech.RealtimeSpeechPort
	gate    Gate
	ownerID string
}

func WrapRealtimeSpeech(inner speech.RealtimeSpeechPort, gate Gate, ownerID string) speech.RealtimeSpeechPort {
	if inner == nil || gate == nil {
		return inner
	}
	return &gatedRealtimeSpeech{inner: inner, gate: gate, ownerID: normalizeOwnerID(ownerID)}
}

func (g *gatedRealtimeSpeech) OpenStream(ctx context.Context, opts *speech.StreamOptions) (speech.SpeechStream, error) {
	if err := Check(ctx, g.gate, g.ownerID); err != nil {
		return nil, err
	}
	return g.inner.OpenStream(ctx, opts)
}
