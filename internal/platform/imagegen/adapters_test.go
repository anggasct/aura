package imagegen_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/imagegen"
	"github.com/anggasct/aura/internal/platform/model"
)

func makeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{R: 40, G: 120, B: 200, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func TestGeminiImagenAndNanoBananaAdapters(t *testing.T) {
	t.Parallel()
	pngData := makeTestPNG(t, 16, 16)
	b64 := base64.StdEncoding.EncodeToString(pngData)

	var seenPredict, seenGenContent atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-api-key") != "gem-secret" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, ":predict"):
			seenPredict.Store(true)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"predictions": []map[string]any{
					{"bytesBase64Encoded": b64, "mimeType": "image/png"},
				},
			})
		case strings.HasSuffix(r.URL.Path, ":generateContent"):
			seenGenContent.Store(true)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []map[string]any{
					{
						"finishReason": "STOP",
						"content": map[string]any{
							"parts": []map[string]any{
								{"inlineData": map[string]any{"mimeType": "image/png", "data": b64}},
							},
						},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	imagen, err := imagegen.NewGeminiAdapter(&imagegen.GeminiAdapterOptions{
		BaseURL:      srv.URL,
		Model:        "imagen-3.0-generate-002",
		APIKey:       "gem-secret",
		SupportsEdit: false,
		HTTPClient:   srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewGeminiAdapter imagen: %v", err)
	}
	resp, err := imagen.Generate(t.Context(), &imagegen.GenerateRequest{Prompt: "a lighthouse", Size: "1024x1024", Count: 1}, nil)
	if err != nil {
		t.Fatalf("imagen Generate: %v", err)
	}
	if !seenPredict.Load() || len(resp.Images) != 1 || !bytes.Equal(resp.Images[0].Data, pngData) {
		t.Fatalf("unexpected imagen response: seenPredict=%v count=%d", seenPredict.Load(), len(resp.Images))
	}

	nano, err := imagegen.NewGeminiAdapter(&imagegen.GeminiAdapterOptions{
		BaseURL:      srv.URL,
		Model:        "gemini-2.5-flash-image",
		APIKey:       "gem-secret",
		SupportsEdit: true,
		HTTPClient:   srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewGeminiAdapter nano: %v", err)
	}
	editResp, err := nano.Edit(t.Context(), &imagegen.EditRequest{Prompt: "make it warmer", Size: "1024x1024", Count: 1}, pngData, pngData, nil)
	if err != nil {
		t.Fatalf("nano Edit: %v", err)
	}
	if !seenGenContent.Load() || len(editResp.Images) != 1 {
		t.Fatalf("unexpected nano edit response: seenGenContent=%v count=%d", seenGenContent.Load(), len(editResp.Images))
	}
}

func TestOpenAIAndCompatAdapters(t *testing.T) {
	t.Parallel()
	pngData := makeTestPNG(t, 16, 16)
	b64 := base64.StdEncoding.EncodeToString(pngData)

	var seenGen, seenEdit atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-test" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/images/generations":
			seenGen.Store(true)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"created": 123456,
				"data":    []map[string]any{{"b64_json": b64, "revised_prompt": "revised"}},
				"usage":   map[string]any{"total_tokens": 100},
			})
		case "/v1/images/edits":
			seenEdit.Store(true)
			if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
				http.Error(w, "expected multipart", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"created": 123457,
				"data":    []map[string]any{{"b64_json": b64}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	adapter, err := imagegen.NewOpenAIAdapter(&imagegen.OpenAIAdapterOptions{
		Protocol:     imagegen.ProtocolOpenAIImages,
		BaseURL:      srv.URL,
		Model:        "gpt-image-1",
		APIKey:       "sk-test",
		SupportsEdit: true,
		HTTPClient:   srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewOpenAIAdapter: %v", err)
	}
	if _, err := adapter.Generate(t.Context(), &imagegen.GenerateRequest{Prompt: "mountain sunrise", Size: "1024x1024", Quality: imagegen.QualityHigh, Count: 1}, nil); err != nil {
		t.Fatalf("OpenAI Generate: %v", err)
	}
	if _, err := adapter.Edit(t.Context(), &imagegen.EditRequest{Prompt: "add clouds", Size: "1024x1024", Count: 1}, pngData, pngData, nil); err != nil {
		t.Fatalf("OpenAI Edit: %v", err)
	}
	if !seenGen.Load() || !seenEdit.Load() {
		t.Fatalf("expected both generate and edit calls: gen=%v edit=%v", seenGen.Load(), seenEdit.Load())
	}
}

func TestComfyUIAdapterGenerateEditAndCancelInterrupt(t *testing.T) {
	t.Parallel()
	pngData := makeTestPNG(t, 16, 16)

	var interruptCalled atomic.Bool
	var pollCount atomic.Int32
	var hangMode atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/upload/image":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "uploaded.png"})
		case "/prompt":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"prompt_id": "p-123"})
		case "/history/p-123":
			w.Header().Set("Content-Type", "application/json")
			if hangMode.Load() || pollCount.Add(1) < 2 {
				_ = json.NewEncoder(w).Encode(map[string]any{})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"p-123": map[string]any{
					"outputs": map[string]any{
						"9": map[string]any{
							"images": []map[string]any{
								{"filename": "out.png", "subfolder": "", "type": "output"},
							},
						},
					},
				},
			})
		case "/view":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngData)
		case "/interrupt":
			interruptCalled.Store(true)
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	genTmpl := []byte(`{"3":{"inputs":{"text":"{{prompt}}","width":"{{width}}","height":"{{height}}","seed":"{{seed}}"}}}`)
	editTmpl := []byte(`{"3":{"inputs":{"text":"{{prompt}}","image":"{{input_image}}","mask":"{{mask_image}}"}}}`)

	adapter, err := imagegen.NewComfyUIAdapter(&imagegen.ComfyUIAdapterOptions{
		BaseURL:          srv.URL,
		Model:            "flux-local",
		GenerateTemplate: genTmpl,
		EditTemplate:     editTmpl,
		PollInterval:     10 * time.Millisecond,
		HTTPClient:       srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewComfyUIAdapter: %v", err)
	}
	res, err := adapter.Generate(t.Context(), &imagegen.GenerateRequest{Prompt: "forest", Size: "512x512", Count: 1}, nil)
	if err != nil {
		t.Fatalf("ComfyUI Generate: %v", err)
	}
	if len(res.Images) != 1 || !bytes.Equal(res.Images[0].Data, pngData) {
		t.Fatalf("unexpected comfyui generate result")
	}

	pollCount.Store(0)
	editRes, err := adapter.Edit(t.Context(), &imagegen.EditRequest{Prompt: "autumn", Size: "512x512", Count: 1}, pngData, pngData, nil)
	if err != nil || len(editRes.Images) != 1 {
		t.Fatalf("ComfyUI Edit: %v", err)
	}

	hangMode.Store(true)
	cancelCtx, cancel := context.WithTimeout(t.Context(), 35*time.Millisecond)
	defer cancel()
	_, err = adapter.Generate(cancelCtx, &imagegen.GenerateRequest{Prompt: "slow", Size: "512x512", Count: 1}, nil)
	if !fault.HasCode(err, imagegen.ErrorCodeTurnCancelled) {
		t.Fatalf("cancelled ComfyUI err = %v, want %s", err, imagegen.ErrorCodeTurnCancelled)
	}
	if !interruptCalled.Load() {
		t.Fatalf("expected /interrupt to be called on context cancellation")
	}
}

func TestRouterFallbackRetryAndCircuitBreaker(t *testing.T) {
	t.Parallel()
	pngData := makeTestPNG(t, 8, 8)
	b64 := base64.StdEncoding.EncodeToString(pngData)

	var primaryCalls atomic.Int32
	primarySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		primaryCalls.Add(1)
		w.Header().Set("Retry-After", "0")
		http.Error(w, "rate limited", http.StatusTooManyRequests)
	}))
	t.Cleanup(primarySrv.Close)

	fallbackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{{"b64_json": b64}},
		})
	}))
	t.Cleanup(fallbackSrv.Close)

	p1, err := imagegen.NewOpenAIAdapter(&imagegen.OpenAIAdapterOptions{
		BaseURL:      primarySrv.URL,
		Model:        "gpt-image-1",
		SupportsEdit: false,
		HTTPClient:   primarySrv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	p2, err := imagegen.NewOpenAIAdapter(&imagegen.OpenAIAdapterOptions{
		BaseURL:      fallbackSrv.URL,
		Model:        "gpt-image-1",
		SupportsEdit: true,
		HTTPClient:   fallbackSrv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}

	circuits := model.NewCircuitManager(nil, nil)
	router, err := imagegen.NewRouter(&imagegen.RouterOptions{
		Candidates: []imagegen.Candidate{
			{DefinitionID: "primary-img", Endpoint: primarySrv.URL, Protocol: imagegen.ProtocolOpenAIImages, SupportsEdit: false, Adapter: p1},
			{DefinitionID: "fallback-img", Endpoint: fallbackSrv.URL, Protocol: imagegen.ProtocolOpenAIImages, SupportsEdit: true, Adapter: p2},
		},
		Circuits:       circuits,
		MaxAttempts:    2,
		BaseRetryDelay: 1 * time.Millisecond,
		MaxRetryDelay:  5 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}

	cand, resp, err := router.Dispatch(t.Context(), imagegen.OpGenerate, "", false, func(ctx context.Context, c imagegen.Candidate) (*imagegen.ProviderResponse, error) {
		return c.Adapter.Generate(ctx, &imagegen.GenerateRequest{Prompt: "sky", Count: 1}, nil)
	})
	if err != nil {
		t.Fatalf("Dispatch fallback: %v", err)
	}
	if cand.DefinitionID != "fallback-img" || len(resp.Images) != 1 {
		t.Fatalf("cand = %q, want fallback-img", cand.DefinitionID)
	}
	if primaryCalls.Load() != 2 {
		t.Fatalf("primaryCalls = %d, want 2 retries before failover", primaryCalls.Load())
	}

	if editCands := router.EligibleCandidates(imagegen.OpEdit, "", false); len(editCands) != 1 || editCands[0].DefinitionID != "fallback-img" {
		t.Fatalf("edit candidates = %+v, want only fallback-img", editCands)
	}
}

func TestComfyUITemplateSinglePassNoDoubleSubstitution(t *testing.T) {
	t.Parallel()
	pngData := makeTestPNG(t, 8, 8)
	var capturedPrompt string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/prompt":
			var body struct {
				Prompt map[string]struct {
					Inputs map[string]string `json:"inputs"`
				} `json:"prompt"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			capturedPrompt = body.Prompt["3"].Inputs["text"]
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"prompt_id": "p-sp"})
		case "/history/p-sp":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"p-sp": map[string]any{
					"outputs": map[string]any{
						"9": map[string]any{
							"images": []map[string]any{{"filename": "out.png", "type": "output"}},
						},
					},
				},
			})
		case "/view":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngData)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	genTmpl := []byte(`{"3":{"inputs":{"text":"{{prompt}}","width":"{{width}}","seed":"{{seed}}"}}}`)
	adapter, err := imagegen.NewComfyUIAdapter(&imagegen.ComfyUIAdapterOptions{
		BaseURL:          srv.URL,
		Model:            "flux-local",
		GenerateTemplate: genTmpl,
		PollInterval:     5 * time.Millisecond,
		HTTPClient:       srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	seed := int64(999)
	literalPrompt := "show literal {{seed}} and {{width}} tokens"
	if _, err := adapter.Generate(t.Context(), &imagegen.GenerateRequest{
		Prompt: literalPrompt,
		Size:   "512x512",
		Seed:   &seed,
		Count:  1,
	}, nil); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if capturedPrompt != literalPrompt {
		t.Fatalf("prompt was double-substituted: got %q, want %q", capturedPrompt, literalPrompt)
	}
}
