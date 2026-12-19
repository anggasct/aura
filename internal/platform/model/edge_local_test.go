package model

import (
	"context"
	"iter"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/llm"
)

type edgeStubLLM struct {
	name string
	fn   func(ctx context.Context, req *llm.LLMRequest, stream bool) (*llm.LLMResponse, error)
}

func (s *edgeStubLLM) Name() string { return s.name }

func (s *edgeStubLLM) GenerateContent(ctx context.Context, req *llm.LLMRequest, stream bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		resp, err := s.fn(ctx, req, stream)
		yield(resp, err)
	}
}

type mockDNSResolver struct {
	ips []net.IP
}

func (m mockDNSResolver) LookupIP(_ context.Context, _ string) ([]net.IP, error) {
	return m.ips, nil
}

func TestLocalOnlyZeroEgressAndDialTimePinning(t *testing.T) {
	t.Parallel()

	t.Run("config validation rejects public base URL under local egress_zone", func(t *testing.T) {
		t.Parallel()
		cfg := Config{
			Definitions: map[string]Definition{
				"bad_local": {
					Protocol: ProtocolOpenAIChatCompat,
					Model:    "qwen3-8b",
					BaseURL:  "https://api.openai.com/v1",
					Capabilities: Capabilities{
						ContextTokens: 32768,
						Tokenizer:     "cl100k",
						EgressZone:    EgressZoneLocal,
					},
				},
			},
		}
		if err := cfg.Validate(); err == nil {
			t.Fatal("expected public base_url under egress_zone: local to fail validation")
		}

		validLocal := Config{
			Definitions: map[string]Definition{
				"local_slm": {
					Protocol: ProtocolOpenAIChatCompat,
					Model:    "qwen3-8b",
					BaseURL:  "http://127.0.0.1:11434/v1",
					Capabilities: Capabilities{
						ContextTokens: 32768,
						Tokenizer:     "cl100k",
						EgressZone:    EgressZoneLocal,
					},
				},
			},
		}
		if err := validLocal.Validate(); err != nil {
			t.Fatalf("expected loopback local model without api_key_ref to validate, got %v", err)
		}
	})

	t.Run("dial-time IP pinning blocks DNS rebinding to public IP", func(t *testing.T) {
		t.Parallel()
		spec := &Definition{
			Protocol: ProtocolOpenAIChatCompat,
			Model:    "qwen3-8b",
			BaseURL:  "http://ollama.local:11434/v1",
			Capabilities: Capabilities{
				ContextTokens:     32768,
				Tokenizer:         "cl100k",
				EgressZone:        EgressZoneLocal,
				AllowLANLocalHTTP: true,
			},
		}
		adapter, configured, err := newAdapter(nil, "local_slm", spec, nil, 5*time.Second, 5*time.Second)
		if err != nil || !configured {
			t.Fatalf("newAdapter: err=%v configured=%v", err, configured)
		}
		oa, ok := adapter.(*OpenAIAdapter)
		if !ok {
			t.Fatalf("expected *OpenAIAdapter, got %T", adapter)
		}
		oa.withLocalResolver(mockDNSResolver{ips: []net.IP{net.ParseIP("93.184.216.34")}})

		req := &llm.LLMRequest{
			Contents: []*llm.Content{llm.NewContentFromText("hello", llm.RoleUser)},
		}
		var gotErr error
		for _, genErr := range oa.GenerateContent(t.Context(), req, false) {
			gotErr = genErr
		}
		if !fault.HasCode(gotErr, egress.ErrorCodeEgressDenied) {
			t.Fatalf("expected egress_denied on DNS rebinding to public IP, got %v", gotErr)
		}
	})

	t.Run("HTTP 3xx redirects are blocked with privacy_local_redirect_blocked", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://evil.example.com/v1/chat/completions", http.StatusFound)
		}))
		defer srv.Close()

		spec := &Definition{
			Protocol: ProtocolOpenAIChatCompat,
			Model:    "qwen3-8b",
			BaseURL:  srv.URL + "/v1",
			Capabilities: Capabilities{
				ContextTokens: 32768,
				Tokenizer:     "cl100k",
				EgressZone:    EgressZoneLocal,
			},
		}
		adapter, configured, err := newAdapter(nil, "local_slm", spec, nil, 5*time.Second, 5*time.Second)
		if err != nil || !configured {
			t.Fatalf("newAdapter: err=%v configured=%v", err, configured)
		}
		req := &llm.LLMRequest{
			Contents: []*llm.Content{llm.NewContentFromText("hello", llm.RoleUser)},
		}
		var gotErr error
		for _, genErr := range adapter.GenerateContent(t.Context(), req, false) {
			gotErr = genErr
		}
		if !fault.HasCode(gotErr, ErrorCodePrivacyLocalRedirectBlock) {
			t.Fatalf("expected privacy_local_redirect_blocked, got %v", gotErr)
		}
	})

	t.Run("local_only routes exclusively to local adapter and fails closed when unavailable", func(t *testing.T) {
		t.Parallel()
		var edgeCalls, cloudCalls atomic.Int32
		edge := &edgeStubLLM{
			name: "local_slm",
			fn: func(_ context.Context, _ *llm.LLMRequest, _ bool) (*llm.LLMResponse, error) {
				edgeCalls.Add(1)
				return &llm.LLMResponse{Content: llm.NewContentFromText("local answer", llm.RoleModel)}, nil
			},
		}
		cloud := &edgeStubLLM{
			name: "cloud_deep",
			fn: func(_ context.Context, _ *llm.LLMRequest, _ bool) (*llm.LLMResponse, error) {
				cloudCalls.Add(1)
				return &llm.LLMResponse{Content: llm.NewContentFromText("cloud answer", llm.RoleModel)}, nil
			},
		}
		defs := map[string]Definition{
			"local_slm":  {Capabilities: Capabilities{ContextTokens: 32768, Tokenizer: "cl100k", EgressZone: EgressZoneLocal}},
			"cloud_fast": {Capabilities: Capabilities{ContextTokens: 32768, Tokenizer: "cl100k", EgressZone: EgressZoneCloud}},
			"cloud_deep": {Capabilities: Capabilities{ContextTokens: 32768, Tokenizer: "cl100k", EgressZone: EgressZoneCloud}},
		}
		adapter, err := NewAdaptiveRouteAdapter(&AdaptiveRouteOptions{
			Name:          "primary",
			EdgeRouteName: "local_slm",
			EdgeRoute:     SingleCandidateRoute("local_slm"),
			EdgeAdapter:   edge,
			FastRouteName: "cloud_fast",
			FastRoute:     SingleCandidateRoute("cloud_fast"),
			FastAdapter:   cloud,
			DeepRouteName: "cloud_deep",
			DeepRoute:     SingleCandidateRoute("cloud_deep"),
			DeepAdapter:   cloud,
			Definitions:   defs,
			PrivacyMode:   PrivacyModeLocalOnly,
		})
		if err != nil {
			t.Fatalf("NewAdaptiveRouteAdapter: %v", err)
		}

		req := &llm.LLMRequest{Contents: []*llm.Content{llm.NewContentFromText("health data", llm.RoleUser)}}
		var gotResp *llm.LLMResponse
		for resp, genErr := range adapter.GenerateContent(t.Context(), req, false) {
			if genErr != nil {
				t.Fatalf("unexpected error: %v", genErr)
			}
			gotResp = resp
		}
		if gotResp == nil || edgeCalls.Load() != 1 || cloudCalls.Load() != 0 {
			t.Fatalf("expected 1 edge call and 0 cloud calls, got edge=%d cloud=%d", edgeCalls.Load(), cloudCalls.Load())
		}

		offlineEdge := &edgeStubLLM{
			name: "local_slm",
			fn: func(_ context.Context, _ *llm.LLMRequest, _ bool) (*llm.LLMResponse, error) {
				return nil, codedError(ErrorCodeConnectionFailed, ErrConnectionFailed, "connection refused")
			},
		}
		offlineAdapter, err := NewAdaptiveRouteAdapter(&AdaptiveRouteOptions{
			Name:          "primary",
			EdgeRouteName: "local_slm",
			EdgeRoute:     SingleCandidateRoute("local_slm"),
			EdgeAdapter:   offlineEdge,
			FastRouteName: "cloud_fast",
			FastRoute:     SingleCandidateRoute("cloud_fast"),
			FastAdapter:   cloud,
			DeepRouteName: "cloud_deep",
			DeepRoute:     SingleCandidateRoute("cloud_deep"),
			DeepAdapter:   cloud,
			Definitions:   defs,
			PrivacyMode:   PrivacyModeLocalOnly,
		})
		if err != nil {
			t.Fatalf("NewAdaptiveRouteAdapter: %v", err)
		}
		var failErr error
		for _, genErr := range offlineAdapter.GenerateContent(t.Context(), req, false) {
			failErr = genErr
		}
		if !fault.HasCode(failErr, ErrorCodeLocalModelUnavailable) {
			t.Fatalf("expected local_model_unavailable, got %v", failErr)
		}
		if cloudCalls.Load() != 0 {
			t.Fatalf("local_only must never escalate to cloud, got %d cloud calls", cloudCalls.Load())
		}
	})

	t.Run("strictest-wins privacy precedence", func(t *testing.T) {
		t.Parallel()
		if got := ResolvePrivacyMode(false, PrivacyModeHybrid); got != PrivacyModeHybrid {
			t.Fatalf("got %q, want hybrid", got)
		}
		if got := ResolvePrivacyMode(true, PrivacyModeHybrid); got != PrivacyModeScrubCloud {
			t.Fatalf("got %q, want scrub_cloud", got)
		}
		if got := ResolvePrivacyMode(true, PrivacyModeLocalOnly); got != PrivacyModeLocalOnly {
			t.Fatalf("got %q, want local_only (must never downgrade)", got)
		}
		if got := ResolvePrivacyMode(false, PrivacyModeScrubCloud); got != PrivacyModeScrubCloud {
			t.Fatalf("got %q, want scrub_cloud", got)
		}
		if got := ResolvePrivacyMode(false, PrivacyModeHybrid, PrivacyModeLocalOnly); got != PrivacyModeLocalOnly {
			t.Fatalf("got %q, want local_only", got)
		}
	})
}

func TestAdaptiveRouterOfflineFailoverToEdge(t *testing.T) {
	t.Parallel()

	var edgeCalls atomic.Int32
	edge := &edgeStubLLM{
		name: "local_slm",
		fn: func(_ context.Context, _ *llm.LLMRequest, _ bool) (*llm.LLMResponse, error) {
			edgeCalls.Add(1)
			return &llm.LLMResponse{Content: llm.NewContentFromText("edge fallback ok", llm.RoleModel)}, nil
		},
	}
	failingCloud := &edgeStubLLM{
		name: "cloud",
		fn: func(_ context.Context, _ *llm.LLMRequest, _ bool) (*llm.LLMResponse, error) {
			return nil, codedError(ErrorCodeConnectionFailed, ErrConnectionFailed, "network unreachable")
		},
	}
	defs := map[string]Definition{
		"local_slm":  {Capabilities: Capabilities{ContextTokens: 32768, Tokenizer: "cl100k", EgressZone: EgressZoneLocal}},
		"fast_model": {Capabilities: Capabilities{ContextTokens: 32768, Tokenizer: "cl100k", EgressZone: EgressZoneCloud}},
		"primary":    {Capabilities: Capabilities{ContextTokens: 32768, Tokenizer: "cl100k", EgressZone: EgressZoneCloud}},
	}

	var observed AdaptiveDecision
	adapter, err := NewAdaptiveRouteAdapter(&AdaptiveRouteOptions{
		Name:          "primary",
		EdgeRouteName: "local_slm",
		EdgeRoute:     SingleCandidateRoute("local_slm"),
		EdgeAdapter:   edge,
		FastRouteName: "fast_model",
		FastRoute:     SingleCandidateRoute("fast_model"),
		FastAdapter:   failingCloud,
		DeepRouteName: "primary",
		DeepRoute:     SingleCandidateRoute("primary"),
		DeepAdapter:   failingCloud,
		Definitions:   defs,
		Policy: AdaptiveConfig{
			Enabled:               true,
			EdgeRoute:             "local_slm",
			FastRoute:             "fast_model",
			DeepRoute:             "primary",
			OfflineFallbackToEdge: true,
		},
		Observer: func(_ context.Context, decision AdaptiveDecision) {
			observed = decision
		},
	})
	if err != nil {
		t.Fatalf("NewAdaptiveRouteAdapter: %v", err)
	}

	req := &llm.LLMRequest{Contents: []*llm.Content{llm.NewContentFromText("quick triage", llm.RoleUser)}}
	var gotResp *llm.LLMResponse
	for resp, genErr := range adapter.GenerateContent(t.Context(), req, false) {
		if genErr != nil {
			t.Fatalf("expected graceful offline failover to edge, got error: %v", genErr)
		}
		gotResp = resp
	}
	if gotResp == nil || edgeCalls.Load() != 1 {
		t.Fatalf("expected 1 edge call and non-nil response, got calls=%d resp=%v", edgeCalls.Load(), gotResp)
	}
	if observed.Tier != TierHintEdge || observed.Reason != AdaptiveReasonEdgeOfflineFailover || !observed.Escalated {
		t.Fatalf("unexpected adaptive decision: %+v", observed)
	}
}

func TestLocalEgressDisablesProxyAndValidatesCustomProvider(t *testing.T) {
	t.Parallel()

	spec := &Definition{
		Protocol: ProtocolOpenAIChatCompat,
		Model:    "qwen3-8b",
		BaseURL:  "http://127.0.0.1:11434/v1",
		Capabilities: Capabilities{
			ContextTokens: 32768,
			Tokenizer:     "cl100k",
			EgressZone:    EgressZoneLocal,
		},
	}
	adapter, configured, err := newAdapter(nil, "local_slm", spec, nil, 5*time.Second, 5*time.Second)
	if err != nil || !configured {
		t.Fatalf("newAdapter: err=%v configured=%v", err, configured)
	}
	oa, ok := adapter.(*OpenAIAdapter)
	if !ok {
		t.Fatalf("expected *OpenAIAdapter, got %T", adapter)
	}
	if tr, ok := oa.core.httpClient.Transport.(*http.Transport); !ok || tr.Proxy != nil {
		t.Fatalf("expected local httpClient transport Proxy to be nil, got %+v", tr)
	}
	if tr, ok := oa.core.streamClient.Transport.(*http.Transport); !ok || tr.Proxy != nil {
		t.Fatalf("expected local streamClient transport Proxy to be nil, got %+v", tr)
	}

	badCustom := Config{
		Definitions: map[string]Definition{
			"bad_custom_local": {
				Model: "qwen3-8b",
				Custom: &CustomProvider{
					Protocol:        ProtocolOpenAIChatCompat,
					BaseURL:         "https://api.openai.com/v1",
					AuthScheme:      ProviderAuthBearer,
					SessionBehavior: ProviderSessionNone,
				},
				Capabilities: Capabilities{
					ContextTokens: 32768,
					Tokenizer:     "cl100k",
					EgressZone:    EgressZoneLocal,
				},
			},
		},
	}
	if err := badCustom.Validate(); err == nil {
		t.Fatal("expected custom provider with public base_url under egress_zone: local to fail validation")
	}
}
