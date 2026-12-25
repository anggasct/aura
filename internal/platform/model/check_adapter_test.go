package model

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/llm"
)

func TestRetryHTTPDoesNotRetryQuotaErrorAndParsesProviderError(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"You exceeded your current quota.","type":"insufficient_quota","code":"insufficient_quota"}}`))
	}))
	defer srv.Close()

	adapter := newOpenAIAdapter(nil, "gpt-5-mini", srv.URL+"/v1", "sk-test", 5*time.Second, 5*time.Second)
	var gotErr error
	for _, err := range adapter.GenerateContent(t.Context(), &llm.LLMRequest{
		Model:    "gpt-5-mini",
		Contents: []*llm.Content{{Role: "user", Parts: []*llm.Part{{Text: "hello"}}}},
	}, false) {
		gotErr = err
	}
	if gotErr == nil {
		t.Fatal("expected error for 429 insufficient_quota")
	}
	if attempts.Load() != 1 {
		t.Fatalf("attempts = %d, want 1 (quota errors must not be retried)", attempts.Load())
	}
	var pe *ProviderError
	if !errors.As(gotErr, &pe) {
		t.Fatalf("expected ProviderError in chain, got %T: %v", gotErr, gotErr)
	}
	if pe.Status != http.StatusTooManyRequests || pe.Code != "insufficient_quota" || !pe.IsQuotaError() {
		t.Fatalf("unexpected ProviderError: %+v", pe)
	}
}

func TestProviderErrorParsesGeminiAnthropicAndOllamaBodies(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		body     string
		wantCode string
		wantType string
		wantMsg  string
	}{
		{
			name:     "gemini api key invalid",
			status:   http.StatusBadRequest,
			body:     `{"error":{"code":400,"message":"API key not valid.","status":"INVALID_ARGUMENT","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"API_KEY_INVALID"}]}}`,
			wantCode: "API_KEY_INVALID",
			wantType: "INVALID_ARGUMENT",
			wantMsg:  "API key not valid.",
		},
		{
			name:     "anthropic credit balance",
			status:   http.StatusBadRequest,
			body:     `{"type":"error","error":{"type":"invalid_request_error","message":"Your credit balance is too low to access the Anthropic API."}}`,
			wantType: "invalid_request_error",
			wantMsg:  "Your credit balance is too low to access the Anthropic API.",
		},
		{
			name:     "openrouter 402 payment required",
			status:   http.StatusPaymentRequired,
			body:     `{"error":{"code":402,"message":"Insufficient credits"}}`,
			wantCode: "402",
			wantMsg:  "Insufficient credits",
		},
		{
			name:    "ollama string error",
			status:  http.StatusNotFound,
			body:    `{"error":"model 'missing:latest' not found"}`,
			wantMsg: "model 'missing:latest' not found",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pe := parseProviderErrorBody(tc.status, []byte(tc.body))
			if pe.Status != tc.status || pe.Code != tc.wantCode || pe.Type != tc.wantType || pe.Message != tc.wantMsg {
				t.Fatalf("got %+v, want status=%d code=%q type=%q msg=%q", pe, tc.status, tc.wantCode, tc.wantType, tc.wantMsg)
			}
		})
	}
}

func TestNewCheckAdapterZeroRetriesAndOpencodeSession(t *testing.T) {
	var attempts atomic.Int32
	var gotSession string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		gotSession = r.Header.Get(SessionHeaderName)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"type":"overloaded_error","message":"try again"}}`))
	}))
	defer srv.Close()

	adapter, err := NewCheckAdapter(&CheckAdapterOptions{
		Protocol:        ProtocolOpenAIResponses,
		Model:           "gpt-5-mini",
		BaseURL:         srv.URL + "/v1",
		APIKey:          "sk-check-key",
		ProviderName:    "opencode-go",
		SessionBehavior: ProviderSessionOpencode,
		Capabilities:    Capabilities{Streaming: true, Tools: true},
		HTTPClient:      srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewCheckAdapter: %v", err)
	}

	ctx := WithSessionID(t.Context(), "setup-check")
	var gotErr error
	for _, iterErr := range adapter.GenerateContent(ctx, &llm.LLMRequest{
		Model:    "gpt-5-mini",
		Contents: []*llm.Content{{Role: "user", Parts: []*llm.Part{{Text: "hello"}}}},
	}, true) {
		gotErr = iterErr
	}
	if gotErr == nil {
		t.Fatal("expected 503 error")
	}
	if attempts.Load() != 1 {
		t.Fatalf("check adapter attempts = %d, want 1 (zero retries)", attempts.Load())
	}
	if gotSession != "setup-check" {
		t.Fatalf("x-opencode-session = %q, want setup-check", gotSession)
	}
}
