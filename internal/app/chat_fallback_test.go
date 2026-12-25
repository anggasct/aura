package app

import (
	"context"
	"github.com/anggasct/aura/internal/platform/llm"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/model"
)

func chatTestConfig(t *testing.T, suffix, failingURL, backupURL string) (cfg *appconfig.Config, routeName string) {
	t.Helper()
	routeName = "primary-" + suffix
	return &appconfig.Config{
		Models: model.Config{
			Definitions: map[string]model.Definition{
				"failing": {
					Protocol:     model.ProtocolOpenAIChatCompat,
					Model:        "failing-model-" + suffix,
					BaseURL:      failingURL,
					Capabilities: model.Capabilities{ContextTokens: 128000, Tokenizer: "cl100k_base", Streaming: true, Tools: true},
				},
				"backup": {
					Protocol:     model.ProtocolAnthropicMessages,
					Model:        "backup-model-" + suffix,
					BaseURL:      backupURL,
					Capabilities: model.Capabilities{ContextTokens: 128000, Tokenizer: "cl100k_base", Streaming: true, Tools: true},
				},
			},
		},
		ModelRoutes: map[string]model.ModelRoute{
			routeName: {Candidates: []string{"failing", "backup"}},
		},
	}, routeName
}

func TestChatWireFailsOverThroughRoute(t *testing.T) {
	t.Parallel()
	suffix := strconv.FormatInt(time.Now().UnixNano(), 10)

	failingHits := 0
	failingSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		failingHits++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"message":"overloaded","type":"server_error","code":"overloaded"}}`))
	}))
	defer failingSrv.Close()

	backupHits := 0
	backupSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backupHits++
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(
			"event: message_start\n" +
				`data: {"type":"message_start","message":{"id":"msg_1","model":"backup-model","usage":{"input_tokens":3,"output_tokens":0}}}` + "\n\n" +
				"event: content_block_delta\n" +
				`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"recovered via backup"}}` + "\n\n" +
				"event: message_delta\n" +
				`data: {"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":4}}` + "\n\n" +
				"event: message_stop\n" +
				`data: {"type":"message_stop"}` + "\n\n",
		))
	}))
	defer backupSrv.Close()

	cfg, routeName := chatTestConfig(t, suffix, failingSrv.URL, backupSrv.URL)
	route := cfg.ModelRoutes[routeName]
	route.MaxProviderAttempts = 8
	cfg.ModelRoutes[routeName] = route

	models, err := model.NewRegistry(context.Background(), &model.RegistryOptions{Models: cfg.Models, Routes: cfg.ModelRoutes})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	routeModel, err := model.RouteModelName(cfg.Models, cfg.ModelRoutes, cfg.Models.Definitions["failing"].Model)
	if err != nil {
		t.Fatalf("RouteModelName: %v", err)
	}
	modelName, err := routeModel(routeName)
	if err != nil {
		t.Fatalf("resolve route: %v", err)
	}
	if modelName != routeName {
		t.Fatalf("route resolved to %q, want the fallback route name %q", modelName, routeName)
	}

	resolved, err := models.LLM(context.Background(), modelName)
	if err != nil {
		t.Fatalf("resolve %q through the model registry: %v", modelName, err)
	}

	req := &llm.LLMRequest{
		Contents: []*llm.Content{{
			Role:  "user",
			Parts: []*llm.Part{{Text: "hello"}},
		}},
	}
	var gotText strings.Builder
	for resp, err := range resolved.GenerateContent(context.Background(), req, false) {
		if err != nil {
			t.Fatalf("turn through route: %v", err)
		}
		if resp != nil && resp.Content != nil {
			for _, part := range resp.Content.Parts {
				if part != nil {
					gotText.WriteString(part.Text)
				}
			}
		}
	}
	if failingHits == 0 {
		t.Fatal("candidate 1 endpoint was never called; the route did not start at candidate 1")
	}
	if backupHits == 0 {
		t.Fatal("candidate 2 endpoint was never called; failover did not happen")
	}
	if gotText.String() != "recovered via backup" {
		t.Fatalf("turn completed with %q, want the candidate 2 answer", gotText.String())
	}
}

func TestChatWireUnknownRouteFailsClosed(t *testing.T) {
	t.Parallel()
	cfg, _ := chatTestConfig(t, "failclosed", "http://127.0.0.1:1", "http://127.0.0.1:2")
	routeModel, err := model.RouteModelName(cfg.Models, cfg.ModelRoutes, "fallback-model")
	if err != nil {
		t.Fatalf("RouteModelName: %v", err)
	}
	if _, err := routeModel("no-such-route"); err == nil {
		t.Fatal("unknown route resolved without error, want fail-closed")
	}
	if got, err := routeModel("failing"); err != nil || got != "failing-model-failclosed" {
		t.Errorf("definition route resolution = %q, %v; want failing-model-failclosed, nil", got, err)
	}
	if got, err := routeModel("backup"); err != nil || got != "backup-model-failclosed" {
		t.Errorf("definition route resolution = %q, %v; want backup-model-failclosed, nil", got, err)
	}
}

func TestChatWireCostBudget(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name          string
		costBudgetUSD float64
		inputTokens   int64
		outputTokens  int64
		wantErrCode   model.ErrorCode
	}{
		{
			name:          "exceeded",
			costBudgetUSD: 0.0001,
			inputTokens:   100,
			outputTokens:  200,
			wantErrCode:   model.ErrorCodeBudgetExceeded,
		},
		{
			name:          "under_budget",
			costBudgetUSD: 10.0,
			inputTokens:   100,
			outputTokens:  200,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			suffix := strconv.FormatInt(time.Now().UnixNano(), 10)
			serverHits := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				serverHits++
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte(
					"event: message_start\n" +
						`data: {"type":"message_start","message":{"id":"msg_1","model":"priced-model","usage":{"input_tokens":` + strconv.FormatInt(tc.inputTokens, 10) + `,"output_tokens":0}}}` + "\n\n" +
						"event: content_block_delta\n" +
						`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"budget verified"}}` + "\n\n" +
						"event: message_delta\n" +
						`data: {"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":` + strconv.FormatInt(tc.outputTokens, 10) + `}}` + "\n\n" +
						"event: message_stop\n" +
						`data: {"type":"message_stop"}` + "\n\n",
				))
			}))
			defer srv.Close()

			routeName := "priced-route-" + suffix
			cfg := &appconfig.Config{
				Models: model.Config{
					Definitions: map[string]model.Definition{
						"priced": {
							Protocol: model.ProtocolAnthropicMessages,
							Model:    "priced-model-" + suffix,
							BaseURL:  srv.URL,
							Capabilities: model.Capabilities{
								ContextTokens:                128000,
								Tokenizer:                    "cl100k_base",
								Streaming:                    true,
								Tools:                        true,
								MicrosPerMillionInputTokens:  1000000000,
								MicrosPerMillionOutputTokens: 2000000000,
							},
						},
					},
				},
				ModelRoutes: map[string]model.ModelRoute{
					routeName: {
						Candidates:    []string{"priced"},
						CostBudgetUSD: tc.costBudgetUSD,
					},
				},
			}

			prices, err := openPriceRegistry(t.Context(), nil, cfg, "")
			if err != nil {
				t.Fatalf("openPriceRegistry: %v", err)
			}

			models, err := model.NewRegistry(t.Context(), &model.RegistryOptions{Models: cfg.Models, Routes: cfg.ModelRoutes, Prices: prices})
			if err != nil {
				t.Fatalf("NewRegistry: %v", err)
			}

			routeModel, err := model.RouteModelName(cfg.Models, cfg.ModelRoutes, cfg.Models.Definitions["priced"].Model)
			if err != nil {
				t.Fatalf("RouteModelName: %v", err)
			}
			modelName, err := routeModel(routeName)
			if err != nil {
				t.Fatalf("resolve route: %v", err)
			}

			resolved, err := models.LLM(t.Context(), modelName)
			if err != nil {
				t.Fatalf("resolve %q through the model registry: %v", modelName, err)
			}

			req := &llm.LLMRequest{
				Contents: []*llm.Content{{
					Role:  "user",
					Parts: []*llm.Part{{Text: "hello"}},
				}},
			}

			var invocationErr error
			for _, err := range resolved.GenerateContent(t.Context(), req, false) {
				if err != nil {
					invocationErr = err
					break
				}
			}

			if tc.wantErrCode != "" {
				if invocationErr == nil {
					t.Fatalf("expected error %s, got nil", tc.wantErrCode)
				}
				if !fault.HasCode(invocationErr, tc.wantErrCode) {
					t.Fatalf("invocation error = %v, want code %s", invocationErr, tc.wantErrCode)
				}
			} else if invocationErr != nil {
				t.Fatalf("unexpected invocation error: %v", invocationErr)
			}
			if serverHits == 0 {
				t.Fatal("candidate endpoint was never called")
			}
		})
	}
}
