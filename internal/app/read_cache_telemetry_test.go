package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"slices"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/genai"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/telemetry"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestReadCacheProductionTelemetryWiring(t *testing.T) {
	t.Parallel()
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	if err := turnstore.NewSessionService(db).Create(t.Context(), &turn.Session{
		ID: "session-1", OwnerID: principal.OwnerID, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })

	toolRecorder, err := telemetry.NewToolRecorder(nil, mp)
	if err != nil {
		t.Fatalf("NewToolRecorder: %v", err)
	}

	cfg := appconfig.Default()
	cfg.Tools.ReadCache = &toolbroker.ReadCacheConfig{Enabled: true}
	clock := durabletest.NewManualClock(now)

	broker, _, _, err := newToolBroker(&toolExecutorInput{
		result:       &appconfig.LoadResult{Config: &cfg, CapabilityReport: capabilitytest.All(t)},
		db:           db,
		artifactRoot: t.TempDir(),
		logger:       slog.New(slog.DiscardHandler),
		events:       turn.NewEventBus(slog.New(slog.DiscardHandler)),
		clock:        clock,
		wiring: &toolWiring{
			observer:                 toolObserver(toolRecorder),
			observeTaintRelief:       toolRecorder.RecordTaintRelief,
			observeTaintedTrustGrant: toolRecorder.RecordTaintedTrustGrant,
			observeReadCache:         toolRecorder.RecordReadCacheEvent,
		},
	})
	if err != nil {
		t.Fatalf("newToolBroker: %v", err)
	}

	readDef := tools.Definition{
		Name:                 "read_file",
		Version:              tools.Version,
		Schema:               []byte(`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"],"additionalProperties":false}`),
		RequiredCapabilities: []string{"workspace-read"},
		ReadCache:            &tools.ReadCachePolicy{Cacheable: true, Domain: "workspace", DefaultTTL: 15 * time.Second},
		Validator: func(raw json.RawMessage) (json.RawMessage, error) {
			v, decErr := tools.DecodeObject(raw)
			if decErr != nil {
				return nil, decErr
			}
			return json.Marshal(v)
		},
	}
	writeDef := tools.Definition{
		Name:                    "write_file",
		Version:                 tools.Version,
		Schema:                  []byte(`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"],"additionalProperties":false}`),
		RequiredCapabilities:    []string{"workspace-write"},
		Effectful:               true,
		InvalidatesCacheDomains: []string{"workspace"},
		Validator: func(raw json.RawMessage) (json.RawMessage, error) {
			v, decErr := tools.DecodeObject(raw)
			if decErr != nil {
				return nil, decErr
			}
			return json.Marshal(v)
		},
	}

	var readCalls int
	readRule := toolbroker.DefaultRule(&readDef)
	if err := broker.RegisterTool(&readDef, func(context.Context, *toolbroker.ToolRequest, approval.Constraints) (toolbroker.ToolResult, error) {
		readCalls++
		return toolbroker.ToolResult{Output: json.RawMessage(`{"content":"cached"}`)}, nil
	}, &readRule); err != nil {
		t.Fatalf("RegisterTool read_file: %v", err)
	}
	writeRule := toolbroker.DefaultRule(&writeDef)
	writeRule.RequiresApproval = false
	if err := broker.RegisterTool(&writeDef, func(context.Context, *toolbroker.ToolRequest, approval.Constraints) (toolbroker.ToolResult, error) {
		return toolbroker.ToolResult{Output: json.RawMessage(`{"ok":true}`)}, nil
	}, &writeRule); err != nil {
		t.Fatalf("RegisterTool write_file: %v", err)
	}

	for i := range 2 {
		req := &toolbroker.ToolRequest{
			RequestID:      "req-read-" + string(rune('1'+i)),
			TurnID:         "turn-1",
			SessionID:      "session-1",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			ToolName:       "read_file",
			ToolVersion:    tools.Version,
			Arguments:      json.RawMessage(`{"path":"/tmp/a.txt"}`),
			Capabilities:   []string{"workspace-read"},
			Trust:          approval.TrustOwnerInput,
			IdempotencyKey: "idem-read-" + string(rune('1'+i)),
		}
		if _, err := broker.Execute(t.Context(), req); err != nil {
			t.Fatalf("read_file[%d]: %v", i, err)
		}
	}
	if readCalls != 1 {
		t.Fatalf("readCalls = %d, want 1", readCalls)
	}

	if _, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "req-write-1",
		TurnID:         "turn-1",
		SessionID:      "session-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		ToolName:       "write_file",
		ToolVersion:    tools.Version,
		Arguments:      json.RawMessage(`{"path":"/tmp/a.txt"}`),
		Capabilities:   []string{"workspace-write"},
		Trust:          approval.TrustOwnerInput,
		IdempotencyKey: "idem-write-1",
		EventSequence:  1,
	}); err != nil {
		t.Fatalf("write_file: %v", err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}

	allowed := telemetry.AllowedMetricLabels(telemetry.MetricToolCacheEventsTotal)
	counts := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != telemetry.MetricToolCacheEventsTotal {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("metric %s data = %T, want Sum[int64]", m.Name, m.Data)
			}
			for _, dp := range sum.DataPoints {
				var outcome, domain string
				for _, kv := range dp.Attributes.ToSlice() {
					key := string(kv.Key)
					if !slices.Contains(allowed, key) {
						t.Errorf("unexpected label %q on %s", key, m.Name)
					}
					switch key {
					case telemetry.AttrToolCacheOutcome:
						outcome = kv.Value.AsString()
					case telemetry.AttrToolCacheDomain:
						domain = kv.Value.AsString()
					}
				}
				counts[outcome+":"+domain] += dp.Value
			}
		}
	}

	for _, want := range []string{"miss:workspace", "hit:workspace", "invalidate:workspace"} {
		if counts[want] != 1 {
			t.Errorf("metric %s[%s] = %d, want 1 (all=%v)", telemetry.MetricToolCacheEventsTotal, want, counts[want], counts)
		}
	}
}

type stubTelemetryLLM struct {
	name string
	fail bool
}

func (s *stubTelemetryLLM) Name() string { return s.name }

func (s *stubTelemetryLLM) GenerateContent(_ context.Context, _ *adkmodel.LLMRequest, _ bool) iter.Seq2[*adkmodel.LLMResponse, error] {
	return func(yield func(*adkmodel.LLMResponse, error) bool) {
		if s.fail {
			yield(nil, errors.New("upstream unavailable"))
			return
		}
		yield(&adkmodel.LLMResponse{
			Content: &genai.Content{
				Role:  "model",
				Parts: []*genai.Part{genai.NewPartFromText("ok")},
			},
		}, nil)
	}
}

func TestAdaptiveRoutingProductionTelemetryWiring(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })

	recorder, err := telemetry.NewAdaptiveRecorder(mp)
	if err != nil {
		t.Fatalf("NewAdaptiveRecorder: %v", err)
	}

	fastStub := &stubTelemetryLLM{name: "fast-llm"}
	deepStub := &stubTelemetryLLM{name: "deep-llm"}
	adapter, err := model.NewAdaptiveRouteAdapter(&model.AdaptiveRouteOptions{
		Name:          "primary",
		FastRouteName: "fast",
		FastRoute:     model.SingleCandidateRoute("fast"),
		FastAdapter:   fastStub,
		DeepRouteName: "primary",
		DeepRoute:     model.SingleCandidateRoute("primary"),
		DeepAdapter:   deepStub,
		Definitions: map[string]model.Definition{
			"fast": {
				Protocol: model.ProtocolOpenAIResponses,
				Model:    "fast-1",
				BaseURL:  "https://fast.example",
				Capabilities: model.Capabilities{
					Streaming:     true,
					Tools:         true,
					ContextTokens: 32000,
					Tokenizer:     "cl100k",
				},
			},
			"primary": {
				Protocol: model.ProtocolOpenAIResponses,
				Model:    "deep-1",
				BaseURL:  "https://deep.example",
				Capabilities: model.Capabilities{
					Streaming:     true,
					Tools:         true,
					ContextTokens: 128000,
					Tokenizer:     "cl100k",
				},
			},
		},
		Policy: model.AdaptiveConfig{
			Enabled:   true,
			FastRoute: "fast",
			DeepRoute: "primary",
		},
		Observer: func(ctx context.Context, d model.AdaptiveDecision) {
			recorder.RecordDecision(ctx, string(d.Tier), d.Reason, d.Escalated)
		},
	})
	if err != nil {
		t.Fatalf("NewAdaptiveRouteAdapter: %v", err)
	}

	req := &adkmodel.LLMRequest{
		Contents: []*genai.Content{{Role: "user", Parts: []*genai.Part{genai.NewPartFromText("hi")}}},
	}
	run := func(ctx context.Context) {
		for _, genErr := range adapter.GenerateContent(ctx, req, false) {
			if genErr != nil {
				t.Fatalf("GenerateContent: %v", genErr)
			}
		}
	}

	run(t.Context())

	deepCtx := model.WithAdaptiveHints(t.Context(), model.AdaptiveHints{TierHint: model.TierHintDeep})
	run(deepCtx)

	fastStub.fail = true
	run(t.Context())

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}

	allowed := telemetry.AllowedMetricLabels(telemetry.MetricModelAdaptiveDecisionsTotal)
	counts := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != telemetry.MetricModelAdaptiveDecisionsTotal {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("metric %s data = %T, want Sum[int64]", m.Name, m.Data)
			}
			for _, dp := range sum.DataPoints {
				var tier, reason string
				var escalated bool
				for _, kv := range dp.Attributes.ToSlice() {
					key := string(kv.Key)
					if !slices.Contains(allowed, key) {
						t.Errorf("unexpected label %q on %s", key, m.Name)
					}
					switch key {
					case telemetry.AttrModelAdaptiveTier:
						tier = kv.Value.AsString()
					case telemetry.AttrModelAdaptiveReason:
						reason = kv.Value.AsString()
					case telemetry.AttrModelAdaptiveEscalated:
						escalated = kv.Value.AsBool()
					}
				}
				counts[fmt.Sprintf("%s:%s:%t", tier, reason, escalated)] += dp.Value
			}
		}
	}

	for _, want := range []string{
		"fast:simple_turn:false",
		"deep:owner_override_deep:false",
		"deep:fast_failure_escalated:true",
	} {
		if counts[want] != 1 {
			t.Errorf("metric %s[%s] = %d, want 1 (all=%v)", telemetry.MetricModelAdaptiveDecisionsTotal, want, counts[want], counts)
		}
	}
}
