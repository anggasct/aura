package llm

import (
	"context"
	"iter"
)

type LLM interface {
	Name() string
	GenerateContent(ctx context.Context, req *LLMRequest, stream bool) iter.Seq2[*LLMResponse, error]
}

type LLMRequest struct {
	Model    string                 `json:"model,omitempty"`
	Contents []*Content             `json:"contents,omitempty"`
	Config   *GenerateContentConfig `json:"config,omitempty"`
	Tools    map[string]any         `json:"-"`
}

type LLMResponse struct {
	Content        *Content       `json:"content,omitempty"`
	UsageMetadata  *UsageMetadata `json:"usageMetadata,omitempty"`
	CustomMetadata map[string]any `json:"customMetadata,omitempty"`
	ModelVersion   string         `json:"modelVersion,omitempty"`
	Partial        bool           `json:"partial,omitempty"`
	TurnComplete   bool           `json:"turnComplete,omitempty"`
	Interrupted    bool           `json:"interrupted,omitempty"`
	ErrorCode      string         `json:"errorCode,omitempty"`
	ErrorMessage   string         `json:"errorMessage,omitempty"`
	FinishReason   FinishReason   `json:"finishReason,omitempty"`
}
