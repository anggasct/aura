package model

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"iter"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/vision"
	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

func TestRegistrySupportsVisionAndCoreClientDefenseInDepth(t *testing.T) {
	t.Parallel()
	var textHits atomic.Int32
	textSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		textHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-1","model":"text-only","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer textSrv.Close()

	var visionHits atomic.Int32
	visionSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		visionHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-2","model":"vision-model","choices":[{"message":{"role":"assistant","content":"saw image"},"finish_reason":"stop"}]}`))
	}))
	defer visionSrv.Close()

	cfg := Config{
		Definitions: map[string]Definition{
			"text": {
				Protocol: ProtocolOpenAIChatCompat,
				BaseURL:  textSrv.URL,
				Model:    "text-only",
				Capabilities: Capabilities{
					ContextTokens: 8192,
					Tokenizer:     "cl100k_base",
					Vision:        false,
				},
			},
			"vision": {
				Protocol: ProtocolOpenAIChatCompat,
				BaseURL:  visionSrv.URL,
				Model:    "vision-model",
				Capabilities: Capabilities{
					ContextTokens: 8192,
					Tokenizer:     "cl100k_base",
					Vision:        true,
				},
			},
		},
	}
	routes := map[string]ModelRoute{
		"mixed-route": {Candidates: []string{"text", "vision"}},
		"text-route":  {Candidates: []string{"text"}},
	}

	var pngBuf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(0, 0, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	pngBytes := pngBuf.Bytes()
	digest := sha256.Sum256(pngBytes)
	digestStr := "sha256:" + hex.EncodeToString(digest[:])
	env, err := vision.MarshalPart(&vision.ImagePart{
		Kind:             vision.PartKindImageRef,
		ArtifactID:       "art-mixed-1",
		SourceDigest:     digestStr,
		DerivedDigest:    digestStr,
		MIME:             "image/png",
		Width:            4,
		Height:           4,
		EncodedBytes:     int64(len(pngBytes)),
		TransformVersion: vision.CurrentTransformVersion,
		Transform:        vision.TransformGeometry{Width: 4, Height: 4, Kernel: "lanczos3"},
		Provenance: vision.Provenance{
			Source:     "tool:inspect_image",
			ExternalID: "shot.png",
			SessionID:  "sess-1",
			TurnID:     "turn-1",
			IngestedAt: "2026-12-01T00:00:00Z",
		},
		Trust: vision.TrustUntrustedExternal,
	})
	if err != nil {
		t.Fatalf("MarshalPart: %v", err)
	}

	visionCfg := vision.Default()
	reg, err := NewRegistry(t.Context(), &RegistryOptions{
		Models: cfg,
		Routes: routes,
		Vision: VisionWiring{
			Policy: NewVisionPolicy(&visionCfg),
			Blobs: vision.NewBlobReader(func(context.Context, string) (io.ReadCloser, error) {
				return io.NopCloser(bytes.NewReader(pngBytes)), nil
			}),
		},
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	if reg.SupportsVision("text-only") {
		t.Fatal("expected text-only SupportsVision == false")
	}
	if !reg.SupportsVision("vision-model") {
		t.Fatal("expected vision-model SupportsVision == true")
	}
	if !reg.SupportsVision("mixed-route") {
		t.Fatal("expected mixed-route SupportsVision == true")
	}
	if reg.SupportsVision("text-route") {
		t.Fatal("expected text-route SupportsVision == false")
	}
	if reg.SupportsVision("unknown") {
		t.Fatal("expected unknown SupportsVision == false")
	}
	if (*Registry)(nil).SupportsVision("vision-model") {
		t.Fatal("expected nil registry SupportsVision == false")
	}

	imgReq := &adkmodel.LLMRequest{
		Contents: []*genai.Content{{
			Role: genai.RoleUser,
			Parts: []*genai.Part{
				{Text: "describe"},
				{
					FileData:     &genai.FileData{FileURI: "artifact://art-mixed-1", MIMEType: "image/png"},
					PartMetadata: map[string]any{vision.PartMetadataKey: string(env)},
				},
			},
		}},
	}

	textLLM, err := reg.LLM(t.Context(), "text-only")
	if err != nil {
		t.Fatalf("reg.LLM(text-only): %v", err)
	}
	var gotErr error
	for _, iterErr := range textLLM.GenerateContent(t.Context(), imgReq, false) {
		if iterErr != nil {
			gotErr = iterErr
		}
	}
	if !fault.HasCode(gotErr, ErrorCodeCapabilityUnsupported) {
		t.Fatalf("text-only error = %v, want model_capability_unsupported", gotErr)
	}
	if textHits.Load() != 0 {
		t.Fatalf("text-only server received %d requests, want 0", textHits.Load())
	}

	mixedLLM, err := reg.LLM(t.Context(), "mixed-route")
	if err != nil {
		t.Fatalf("reg.LLM(mixed-route): %v", err)
	}
	var mixedResp *adkmodel.LLMResponse
	for resp, iterErr := range mixedLLM.GenerateContent(t.Context(), imgReq, false) {
		if iterErr != nil {
			t.Fatalf("mixed-route GenerateContent: %v", iterErr)
		}
		mixedResp = resp
	}
	if mixedResp == nil {
		t.Fatal("expected response from vision candidate on mixed-route")
	}
	if textHits.Load() != 0 {
		t.Fatalf("text-only candidate received %d requests, want 0", textHits.Load())
	}
	if visionHits.Load() != 1 {
		t.Fatalf("vision candidate received %d requests, want 1", visionHits.Load())
	}
}

func TestFourProtocolToolResponseWithAttachedImageParity(t *testing.T) {
	t.Parallel()
	pngData := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}
	req := &adkmodel.LLMRequest{
		Model: "test-model",
		Contents: []*genai.Content{
			{
				Role:  genai.RoleUser,
				Parts: []*genai.Part{{Text: "inspect the screenshot"}},
			},
			{
				Role: genai.RoleModel,
				Parts: []*genai.Part{{
					FunctionCall: &genai.FunctionCall{
						ID:   "call_img_1",
						Name: "inspect_image",
						Args: map[string]any{"path": "shot.png"},
					},
				}},
			},
			{
				Role: genai.RoleUser,
				Parts: []*genai.Part{
					{
						FunctionResponse: &genai.FunctionResponse{
							ID:       "call_img_1",
							Name:     "inspect_image",
							Response: map[string]any{"attached": true, "source": "workspace"},
						},
					},
					{
						InlineData: &genai.Blob{MIMEType: "image/png", Data: pngData},
					},
				},
			},
		},
	}

	t.Run("openai_responses places function_call_output before user input_image", func(t *testing.T) {
		codec := openAIResponsesCodec{detail: "auto"}
		raw, err := codec.buildRequest(t.Context(), req, false)
		if err != nil {
			t.Fatalf("responses buildRequest: %v", err)
		}
		var payload struct {
			Input []openAIResponsesInput `json:"input"`
		}
		if err := json.Unmarshal(raw, &payload); err != nil {
			t.Fatalf("unmarshal responses payload: %v", err)
		}
		callIdx, outIdx, imgIdx := -1, -1, -1
		for i, item := range payload.Input {
			if item.Type == "function_call" && item.CallID == "call_img_1" {
				callIdx = i
			}
			if item.Type == "function_call_output" && item.CallID == "call_img_1" {
				outIdx = i
			}
			if item.Role == "user" {
				for _, part := range item.Content {
					if part.Type == "input_image" {
						imgIdx = i
					}
				}
			}
		}
		if callIdx < 0 || outIdx < 0 || imgIdx < 0 {
			t.Fatalf("missing items in responses input: call=%d out=%d img=%d payload=%s", callIdx, outIdx, imgIdx, string(raw))
		}
		if outIdx != callIdx+1 {
			t.Fatalf("function_call_output (%d) must immediately follow function_call (%d)", outIdx, callIdx)
		}
		if imgIdx <= outIdx {
			t.Fatalf("user input_image (%d) must appear after function_call_output (%d)", imgIdx, outIdx)
		}
	})

	t.Run("openai_chat", func(t *testing.T) {
		codec := openaiCodec{detail: "auto"}
		raw, err := codec.buildRequest(t.Context(), req, false)
		if err != nil {
			t.Fatalf("openai buildRequest: %v", err)
		}
		var payload struct {
			Messages []struct {
				Role       string          `json:"role"`
				ToolCallID string          `json:"tool_call_id"`
				Content    json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(raw, &payload); err != nil {
			t.Fatalf("unmarshal openai payload: %v", err)
		}
		toolIdx, imgIdx := -1, -1
		for i, msg := range payload.Messages {
			if msg.Role == "tool" && msg.ToolCallID == "call_img_1" {
				toolIdx = i
			}
			if msg.Role == "user" {
				var parts []struct {
					Type     string `json:"type"`
					ImageURL *struct {
						URL string `json:"url"`
					} `json:"image_url"`
				}
				if json.Unmarshal(msg.Content, &parts) == nil {
					for _, p := range parts {
						if p.Type == "image_url" && p.ImageURL != nil && p.ImageURL.URL != "" {
							imgIdx = i
						}
					}
				}
			}
		}
		if toolIdx < 0 || imgIdx < 0 || imgIdx <= toolIdx {
			t.Fatalf("openai_chat expected tool (%d) before user image_url (%d): %s", toolIdx, imgIdx, string(raw))
		}
	})

	t.Run("anthropic_messages", func(t *testing.T) {
		codec := anthropicCodec{detail: "auto"}
		raw, err := codec.buildRequest(t.Context(), req, false)
		if err != nil {
			t.Fatalf("anthropic buildRequest: %v", err)
		}
		var payload struct {
			Messages []struct {
				Role    string `json:"role"`
				Content []struct {
					Type      string `json:"type"`
					ToolUseID string `json:"tool_use_id"`
					Source    *struct {
						Type      string `json:"type"`
						MediaType string `json:"media_type"`
						Data      string `json:"data"`
					} `json:"source"`
				} `json:"content"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(raw, &payload); err != nil {
			t.Fatalf("unmarshal anthropic payload: %v", err)
		}
		toolIdx, imgIdx := -1, -1
		for _, msg := range payload.Messages {
			if msg.Role != "user" {
				continue
			}
			for i, block := range msg.Content {
				if block.Type == "tool_result" && block.ToolUseID == "call_img_1" {
					toolIdx = i
				}
				if block.Type == "image" && block.Source != nil && block.Source.Type == "base64" && block.Source.MediaType == "image/png" && block.Source.Data != "" {
					imgIdx = i
				}
			}
		}
		if toolIdx < 0 || imgIdx < 0 || imgIdx <= toolIdx {
			t.Fatalf("anthropic_messages expected tool_result (%d) before image block (%d): %s", toolIdx, imgIdx, string(raw))
		}
	})

	t.Run("gemini_native", func(t *testing.T) {
		codec := geminiCodec{detail: "auto"}
		raw, err := codec.buildRequest(t.Context(), req, false)
		if err != nil {
			t.Fatalf("gemini buildRequest: %v", err)
		}
		var payload struct {
			Contents []struct {
				Role  string `json:"role"`
				Parts []struct {
					FunctionResponse *struct {
						Name string `json:"name"`
					} `json:"functionResponse"`
					InlineData *struct {
						MIMEType string `json:"mimeType"`
						Data     string `json:"data"`
					} `json:"inlineData"`
				} `json:"parts"`
			} `json:"contents"`
		}
		if err := json.Unmarshal(raw, &payload); err != nil {
			t.Fatalf("unmarshal gemini payload: %v", err)
		}
		hasFuncResp, hasInlineImg := false, false
		for _, c := range payload.Contents {
			for _, p := range c.Parts {
				if p.FunctionResponse != nil && p.FunctionResponse.Name == "inspect_image" {
					hasFuncResp = true
				}
				if p.InlineData != nil && p.InlineData.MIMEType == "image/png" && p.InlineData.Data != "" {
					hasInlineImg = true
				}
			}
		}
		if !hasFuncResp || !hasInlineImg {
			t.Fatalf("gemini_native expected functionResponse (%v) and inlineData (%v): %s", hasFuncResp, hasInlineImg, string(raw))
		}
	})
}

type visionCapStubLLM struct {
	name            string
	visionSupported bool
}

func (s *visionCapStubLLM) Name() string         { return s.name }
func (s *visionCapStubLLM) SupportsVision() bool { return s.visionSupported }
func (s *visionCapStubLLM) GenerateContent(_ context.Context, _ *adkmodel.LLMRequest, _ bool) iter.Seq2[*adkmodel.LLMResponse, error] {
	return func(func(*adkmodel.LLMResponse, error) bool) {}
}

func TestAdaptiveRouteAdapterSupportsVision(t *testing.T) {
	t.Parallel()
	defs := map[string]Definition{
		"fast_text":   {Capabilities: Capabilities{ContextTokens: 8192, Tokenizer: "cl100k_base", Vision: false}},
		"deep_vision": {Capabilities: Capabilities{ContextTokens: 8192, Tokenizer: "cl100k_base", Vision: true}},
		"deep_text":   {Capabilities: Capabilities{ContextTokens: 8192, Tokenizer: "cl100k_base", Vision: false}},
	}

	t.Run("nil adapter returns false", func(t *testing.T) {
		if (*AdaptiveRouteAdapter)(nil).SupportsVision() {
			t.Fatal("expected nil AdaptiveRouteAdapter.SupportsVision() == false")
		}
	})

	t.Run("deep vision with fast text returns true", func(t *testing.T) {
		a, err := NewAdaptiveRouteAdapter(&AdaptiveRouteOptions{
			Name:        "adaptive",
			FastRoute:   ModelRoute{Candidates: []string{"fast_text"}},
			FastAdapter: &visionCapStubLLM{name: "fast", visionSupported: false},
			DeepRoute:   ModelRoute{Candidates: []string{"deep_vision"}},
			DeepAdapter: &visionCapStubLLM{name: "deep", visionSupported: true},
			Definitions: defs,
		})
		if err != nil {
			t.Fatalf("NewAdaptiveRouteAdapter: %v", err)
		}
		if !a.SupportsVision() {
			t.Fatal("expected SupportsVision == true when deep supports vision")
		}
	})

	t.Run("fast vision with deep text returns true", func(t *testing.T) {
		a, err := NewAdaptiveRouteAdapter(&AdaptiveRouteOptions{
			Name:        "adaptive",
			FastRoute:   ModelRoute{Candidates: []string{"deep_vision"}},
			FastAdapter: &visionCapStubLLM{name: "fast", visionSupported: true},
			DeepRoute:   ModelRoute{Candidates: []string{"deep_text"}},
			DeepAdapter: &visionCapStubLLM{name: "deep", visionSupported: false},
			Definitions: defs,
		})
		if err != nil {
			t.Fatalf("NewAdaptiveRouteAdapter: %v", err)
		}
		if !a.SupportsVision() {
			t.Fatal("expected SupportsVision == true when fast supports vision")
		}
	})

	t.Run("neither fast nor deep supports vision returns false", func(t *testing.T) {
		a, err := NewAdaptiveRouteAdapter(&AdaptiveRouteOptions{
			Name:        "adaptive",
			FastRoute:   ModelRoute{Candidates: []string{"fast_text"}},
			FastAdapter: &visionCapStubLLM{name: "fast", visionSupported: false},
			DeepRoute:   ModelRoute{Candidates: []string{"deep_text"}},
			DeepAdapter: &visionCapStubLLM{name: "deep", visionSupported: false},
			Definitions: defs,
		})
		if err != nil {
			t.Fatalf("NewAdaptiveRouteAdapter: %v", err)
		}
		if a.SupportsVision() {
			t.Fatal("expected SupportsVision == false when neither fast nor deep supports vision")
		}
	})
}
