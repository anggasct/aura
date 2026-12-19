package telemetry

import (
	"context"
	"iter"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/anggasct/aura/internal/platform/turn"
)

func TestSemconvVersionPinned(t *testing.T) {
	if SemconvVersion != "1.30.0" {
		t.Errorf("SemconvVersion = %q, want pinned 1.30.0; upgrading requires golden attribute/cardinality review", SemconvVersion)
	}
}

func TestSpanNamesPinned(t *testing.T) {
	spans := map[string]string{
		"SpanTurn":         SpanTurn,
		"SpanModel":        SpanModel,
		"SpanTool":         SpanTool,
		"SpanMemoryRecall": SpanMemoryRecall,
	}
	want := map[string]string{
		"SpanTurn":         "turn",
		"SpanModel":        "model",
		"SpanTool":         "tool",
		"SpanMemoryRecall": "memory_recall",
	}
	for name, got := range spans {
		if got != want[name] {
			t.Errorf("%s = %q, want %q; renaming is a breaking change for dashboards", name, got, want[name])
		}
	}
}

func TestMetricNamesPinned(t *testing.T) {
	metrics := map[string]string{
		"MetricTurnsTotal":            MetricTurnsTotal,
		"MetricTurnDuration":          MetricTurnDuration,
		"MetricModelDuration":         MetricModelDuration,
		"MetricToolCallsTotal":        MetricToolCallsTotal,
		"MetricToolCallDuration":      MetricToolCallDuration,
		"MetricChildSpawnsTotal":      MetricChildSpawnsTotal,
		"MetricChildSettlesTotal":     MetricChildSettlesTotal,
		"MetricChildActive":           MetricChildActive,
		"MetricChildBudgetTokens":     MetricChildBudgetTokens,
		"MetricChildBudgetCost":       MetricChildBudgetCost,
		"MetricMemoryRecallsTotal":    MetricMemoryRecallsTotal,
		"MetricMemoryRecallDuration":  MetricMemoryRecallDuration,
		"MetricMemoryRecallDocuments": MetricMemoryRecallDocuments,

		"MetricProfileExtractionsTotal":     MetricProfileExtractionsTotal,
		"MetricProfileExtractionQueueAge":   MetricProfileExtractionQueueAge,
		"MetricProfileExtractionQueueDepth": MetricProfileExtractionQueueDepth,
		"MetricProfileFactsCount":           MetricProfileFactsCount,
		"MetricProfileExpiryLag":            MetricProfileExpiryLag,
		"MetricProfileContextFacts":         MetricProfileContextFacts,
		"MetricProfileContextTokens":        MetricProfileContextTokens,

		"MetricAccessDeniedTotal":      MetricAccessDeniedTotal,
		"MetricApprovalRoutedTotal":    MetricApprovalRoutedTotal,
		"MetricStandingGrantUsedTotal": MetricStandingGrantUsedTotal,
		"MetricPairingRequestsTotal":   MetricPairingRequestsTotal,
		"MetricBudgetExhaustedTotal":   MetricBudgetExhaustedTotal,
		"MetricIngressDroppedTotal":    MetricIngressDroppedTotal,

		"MetricCodeModeRunsTotal":       MetricCodeModeRunsTotal,
		"MetricCodeModeInnerCallsTotal": MetricCodeModeInnerCallsTotal,
		"MetricCodeModeRunDuration":     MetricCodeModeRunDuration,
		"MetricCodeModeCallsPerRun":     MetricCodeModeCallsPerRun,

		"MetricResilienceToolRetriesTotal":        MetricResilienceToolRetriesTotal,
		"MetricResilienceCircuitTransitionsTotal": MetricResilienceCircuitTransitionsTotal,
		"MetricResilienceCircuitRejectionsTotal":  MetricResilienceCircuitRejectionsTotal,
		"MetricResilienceQuarantineAlertsTotal":   MetricResilienceQuarantineAlertsTotal,

		"MetricToolCacheEventsTotal":        MetricToolCacheEventsTotal,
		"MetricModelAdaptiveDecisionsTotal": MetricModelAdaptiveDecisionsTotal,
		"MetricTurnDoomLoopEventsTotal":     MetricTurnDoomLoopEventsTotal,
		"MetricBenchmarkRuns":               MetricBenchmarkRuns,
		"MetricBenchmarkTrials":             MetricBenchmarkTrials,
		"MetricBenchmarkABVerdicts":         MetricBenchmarkABVerdicts,
		"MetricBenchmarkCostMicros":         MetricBenchmarkCostMicros,
		"MetricBenchmarkCacheHitRatio":      MetricBenchmarkCacheHitRatio,

		"MetricPluginReloadEventsTotal":   MetricPluginReloadEventsTotal,
		"MetricPluginReloadDrainDuration": MetricPluginReloadDrainDuration,

		"MetricScheduleTriggersTotal": MetricScheduleTriggersTotal,
		"MetricWebhookTriggersTotal":  MetricWebhookTriggersTotal,

		"MetricSearchRequestsTotal":         MetricSearchRequestsTotal,
		"MetricSearchProviderAttemptsTotal": MetricSearchProviderAttemptsTotal,
		"MetricSearchProviderDuration":      MetricSearchProviderDuration,
	}
	want := map[string]string{
		"MetricTurnsTotal":            "runtime.turns.total",
		"MetricTurnDuration":          "runtime.turn.duration",
		"MetricModelDuration":         "gen_ai.client.operation.duration",
		"MetricToolCallsTotal":        "tools.calls.total",
		"MetricToolCallDuration":      "tools.call.duration",
		"MetricChildSpawnsTotal":      "child.spawns.total",
		"MetricChildSettlesTotal":     "child.settles.total",
		"MetricChildActive":           "child.active",
		"MetricChildBudgetTokens":     "child.budget.tokens",
		"MetricChildBudgetCost":       "child.budget.cost",
		"MetricMemoryRecallsTotal":    "memory.recalls.total",
		"MetricMemoryRecallDuration":  "memory.recall.duration",
		"MetricMemoryRecallDocuments": "memory.recall.documents",
		"MetricMCPCallsTotal":         "mcp.calls.total",
		"MetricMCPCallDuration":       "mcp.call.duration",
		"MetricMCPResponseSize":       "mcp.response.size",

		"MetricProfileExtractionsTotal":     "profile.extractions.total",
		"MetricProfileExtractionQueueAge":   "profile.extraction.queue_age",
		"MetricProfileExtractionQueueDepth": "profile.extraction.queue_depth",
		"MetricProfileFactsCount":           "profile.facts.count",
		"MetricProfileExpiryLag":            "profile.expiry.lag",
		"MetricProfileContextFacts":         "profile.context.facts",
		"MetricProfileContextTokens":        "profile.context.tokens",

		"MetricAccessDeniedTotal":      "access.denied.total",
		"MetricApprovalRoutedTotal":    "approval.routed.total",
		"MetricStandingGrantUsedTotal": "standing_grant.used.total",
		"MetricPairingRequestsTotal":   "pairing.requests.total",
		"MetricBudgetExhaustedTotal":   "budget.exhausted.total",
		"MetricIngressDroppedTotal":    "channel.ingress.dropped.total",

		"MetricCodeModeRunsTotal":       "aura_code_mode_runs_total",
		"MetricCodeModeInnerCallsTotal": "aura_code_mode_inner_calls_total",
		"MetricCodeModeRunDuration":     "aura_code_mode_run_duration_seconds",
		"MetricCodeModeCallsPerRun":     "aura_code_mode_calls_per_run",

		"MetricResilienceToolRetriesTotal":        "resilience.tool_retries.total",
		"MetricResilienceCircuitTransitionsTotal": "resilience.circuit.transitions.total",
		"MetricResilienceCircuitRejectionsTotal":  "resilience.circuit.rejections.total",
		"MetricResilienceQuarantineAlertsTotal":   "resilience.quarantine.alerts.total",

		"MetricToolCacheEventsTotal":        "aura.tool.cache.events_total",
		"MetricModelAdaptiveDecisionsTotal": "aura.model.adaptive_decisions_total",
		"MetricTurnDoomLoopEventsTotal":     "aura.turn.doom_loop.events_total",
		"MetricBenchmarkRuns":               "aura.benchmark.runs",
		"MetricBenchmarkTrials":             "aura.benchmark.trials",
		"MetricBenchmarkABVerdicts":         "aura.benchmark.ab_verdicts",
		"MetricBenchmarkCostMicros":         "aura.benchmark.cost_micros",
		"MetricBenchmarkCacheHitRatio":      "aura.benchmark.cache_hit_ratio",

		"MetricPluginReloadEventsTotal":   "plugin.reload.events.total",
		"MetricPluginReloadDrainDuration": "plugin.reload.drain.duration",

		"MetricScheduleTriggersTotal": "schedule.triggers.total",
		"MetricWebhookTriggersTotal":  "webhook.triggers.total",

		"MetricSearchRequestsTotal":         "search.requests.total",
		"MetricSearchProviderAttemptsTotal": "search.provider.attempts.total",
		"MetricSearchProviderDuration":      "search.provider.duration",
	}
	for name, got := range metrics {
		if got != want[name] {
			t.Errorf("%s = %q, want %q; renaming is a breaking change for dashboards", name, got, want[name])
		}
	}
}

func TestMetricUnitsPinned(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	reader := newTestManualReader()
	mp := newTestMeterProvider(reader)
	fr := &fakeRuntime{events: []turn.Event{{Kind: turn.EventKindTurnCompleted}}}
	inst, err := InstrumentRuntime(fr, tp, mp, nil)
	if err != nil {
		t.Fatalf("InstrumentRuntime: %v", err)
	}

	ctx := context.Background()
	for _, err := range inst.Run(ctx, sampleTurnRequest()) {
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	}
	_, mspan, mstart := inst.StartModelSpan(ctx, ModelSpanParams{System: "openai", RequestModel: "gpt-4o", Operation: "chat"})
	inst.EndModelSpan(ctx, mspan, mstart, "openai", "chat", "gpt-4o", 10, 5, nil)

	rm := collectMetrics(t, reader)
	units := map[string]string{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			units[m.Name] = m.Unit
		}
	}
	wantUnits := map[string]string{
		MetricTurnDuration:  "s",
		MetricModelDuration: "s",
	}
	for name, wantUnit := range wantUnits {
		got, ok := units[name]
		if !ok {
			t.Errorf("metric %q not found in collected metrics", name)
			continue
		}
		if got != wantUnit {
			t.Errorf("metric %q unit = %q, want %q", name, got, wantUnit)
		}
	}
}

func TestTurnSpanAllowedAttrs(t *testing.T) {
	allowed := AllowedSpanAttrs(SpanTurn)
	want := []string{
		AttrSessionID,
		AttrTurnID,
		AttrOrigin,
		AttrTerminalKind,
		AttrAgentID,
		AttrSemconvVersion,
		AttrTurnTainted,
		AttrTaintSource,
		AttrTurnSystemBytes,
		AttrTurnToolsCount,
		AttrTurnToolsBytes,
		AttrTurnHistoryBytes,
		AttrTurnRecallBytes,
		AttrTurnFactsBytes,
		AttrTurnSkillsBytes,
		AttrTurnKnowledgeBytes,
		AttrTurnUserBytes,
	}
	assertAttrSet(t, "turn span", allowed, want)
}

func TestModelSpanAllowedAttrs(t *testing.T) {
	allowed := AllowedSpanAttrs(SpanModel)
	want := []string{
		AttrGenAISystem,
		AttrGenAIRequestModel,
		AttrGenAIResponseModel,
		AttrGenAIOperationName,
		AttrGenAIUsageInputCount,
		AttrGenAIUsageOutputCount,
		AttrGenAIUsageCachedInputCount,
		AttrGenAIUsageCacheCreationCount,
		AttrGenAIUsageReasoningCount,
	}
	assertAttrSet(t, "model span", allowed, want)
}

func TestToolSpanAllowedAttrs(t *testing.T) {
	allowed := AllowedSpanAttrs(SpanTool)
	want := []string{
		AttrToolName,
		AttrToolStatus,
		AttrToolPolicyOutcome,
		AttrToolApproval,
		AttrToolExecutor,
		AttrToolOutputBytes,
		AttrOperationID,
		AttrWorkflowRunID,
		AttrWorkflowStepID,
		AttrSemconvVersion,
	}
	assertAttrSet(t, "tool span", allowed, want)
}

func TestMetricLabelsBounded(t *testing.T) {
	cases := []struct {
		metric string
		want   []string
	}{
		{MetricTurnsTotal, []string{AttrOrigin, AttrTerminalKind}},
		{MetricTurnDuration, []string{AttrOrigin, AttrTerminalKind}},
		{MetricModelDuration, []string{AttrGenAISystem, AttrGenAIOperationName}},
		{MetricToolCallsTotal, []string{AttrToolName, AttrToolStatus, AttrToolPolicyOutcome, AttrToolApproval, AttrToolExecutor, AttrToolOutputBucket}},
		{MetricToolCallDuration, []string{AttrToolName, AttrToolStatus, AttrToolPolicyOutcome, AttrToolApproval, AttrToolExecutor, AttrToolOutputBucket}},
		{MetricMemoryRecallsTotal, []string{AttrRecallOutcome, AttrRecallMode, AttrRecallModelSystem}},
		{MetricMemoryRecallDuration, []string{AttrRecallOutcome}},
		{MetricMemoryRecallDocuments, []string{AttrRecallOutcome}},
		{MetricMCPCallsTotal, []string{AttrMCPServer, AttrMCPTransport, AttrMCPProtocol, AttrMCPTool, AttrMCPOutcome, AttrMCPCode}},
		{MetricMCPCallDuration, []string{AttrMCPServer, AttrMCPProtocol, AttrMCPOutcome}},
		{MetricMCPResponseSize, []string{AttrMCPServer, AttrMCPProtocol, AttrMCPOutcome}},
		{MetricPluginReloadEventsTotal, []string{AttrPluginReloadAction, AttrPluginReloadOutcome}},
		{MetricPluginReloadDrainDuration, []string{AttrPluginReloadAction}},
		{MetricSearchRequestsTotal, []string{AttrSearchProvider, AttrOutcome, AttrSearchFallbackCount}},
		{MetricSearchProviderAttemptsTotal, []string{AttrSearchProvider, AttrOutcome}},
		{MetricSearchProviderDuration, []string{AttrSearchProvider, AttrOutcome}},
		{MetricTurnDoomLoopEventsTotal, []string{AttrTurnDoomLoopStage, AttrTurnDoomLoopKind}},
	}
	for _, tc := range cases {
		got := AllowedMetricLabels(tc.metric)
		if len(got) != len(tc.want) {
			t.Errorf("%s labels = %v, want %v", tc.metric, got, tc.want)
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("%s label[%d] = %q, want %q", tc.metric, i, got[i], tc.want[i])
			}
		}
	}
}

func TestMetricLabelsExcludeHighCardinality(t *testing.T) {
	highCardinality := []string{AttrSessionID, AttrTurnID}
	for metric, labels := range map[string][]string{
		MetricTurnsTotal:                  AllowedMetricLabels(MetricTurnsTotal),
		MetricTurnDuration:                AllowedMetricLabels(MetricTurnDuration),
		MetricModelDuration:               AllowedMetricLabels(MetricModelDuration),
		MetricToolCallsTotal:              AllowedMetricLabels(MetricToolCallsTotal),
		MetricToolCallDuration:            AllowedMetricLabels(MetricToolCallDuration),
		MetricMemoryRecallsTotal:          AllowedMetricLabels(MetricMemoryRecallsTotal),
		MetricMemoryRecallDuration:        AllowedMetricLabels(MetricMemoryRecallDuration),
		MetricMemoryRecallDocuments:       AllowedMetricLabels(MetricMemoryRecallDocuments),
		MetricMCPCallsTotal:               AllowedMetricLabels(MetricMCPCallsTotal),
		MetricMCPCallDuration:             AllowedMetricLabels(MetricMCPCallDuration),
		MetricMCPResponseSize:             AllowedMetricLabels(MetricMCPResponseSize),
		MetricPluginReloadEventsTotal:     AllowedMetricLabels(MetricPluginReloadEventsTotal),
		MetricPluginReloadDrainDuration:   AllowedMetricLabels(MetricPluginReloadDrainDuration),
		MetricSearchRequestsTotal:         AllowedMetricLabels(MetricSearchRequestsTotal),
		MetricSearchProviderAttemptsTotal: AllowedMetricLabels(MetricSearchProviderAttemptsTotal),
		MetricSearchProviderDuration:      AllowedMetricLabels(MetricSearchProviderDuration),
		MetricTurnDoomLoopEventsTotal:     AllowedMetricLabels(MetricTurnDoomLoopEventsTotal),
	} {
		for _, label := range labels {
			for _, hc := range highCardinality {
				if label == hc {
					t.Errorf("%s has high-cardinality label %q; session/turn IDs belong in traces, not metrics", metric, hc)
				}
			}
		}
	}
}

func TestUnknownSpanHasNoAllowedAttrs(t *testing.T) {
	if got := AllowedSpanAttrs("nonexistent"); got != nil {
		t.Errorf("AllowedSpanAttrs(nonexistent) = %v, want nil", got)
	}
}

func TestSpanParentageUnderTurn(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	fr := &fakeRuntime{events: []turn.Event{{Kind: turn.EventKindTurnCompleted}}}
	inner := &contextCapturingRuntime{inner: fr, ch: make(chan context.Context, 1)}
	inst, err := InstrumentRuntime(inner, tp, nil, nil)
	if err != nil {
		t.Fatalf("InstrumentRuntime: %v", err)
	}
	for _, err := range inst.Run(context.Background(), sampleTurnRequest()) {
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	}

	turnCtx := <-inner.ch
	if turnCtx == nil {
		t.Fatal("turn context was not captured")
	}

	_, mspan, mstart := inst.StartModelSpan(turnCtx, ModelSpanParams{System: "openai", RequestModel: "gpt-4o", Operation: "chat"})
	inst.EndModelSpan(turnCtx, mspan, mstart, "openai", "chat", "gpt-4o", 10, 5, nil)

	_, tspan := inst.StartToolSpan(turnCtx, ToolSpanParams{Name: "search"})
	inst.EndToolSpan(tspan, "completed", nil)

	spans := exporter.GetSpans()
	if len(spans) < 3 {
		t.Fatalf("spans = %d, want >= 3 (turn + model + tool)", len(spans))
	}

	spanByName := make(map[string]tracetest.SpanStub, len(spans))
	for _, s := range spans {
		spanByName[s.Name] = s
	}

	turnSpan, ok := spanByName[SpanTurn]
	if !ok {
		t.Fatalf("no span named %q", SpanTurn)
	}

	for _, childName := range []string{SpanModel, SpanTool} {
		child, ok := spanByName[childName]
		if !ok {
			t.Errorf("no span named %q", childName)
			continue
		}
		if child.Parent.SpanID() != turnSpan.SpanContext.SpanID() {
			t.Errorf("%s parent = %s, want turn span %s", childName, child.Parent.SpanID(), turnSpan.SpanContext.SpanID())
		}
		if child.Parent.TraceID() != turnSpan.SpanContext.TraceID() {
			t.Errorf("%s trace = %s, want turn trace %s", childName, child.Parent.TraceID(), turnSpan.SpanContext.TraceID())
		}
	}
}

type contextCapturingRuntime struct {
	inner *fakeRuntime
	ch    chan context.Context
}

func (c *contextCapturingRuntime) Run(ctx context.Context, req *turn.TurnRequest) iter.Seq2[turn.Event, error] {
	c.ch <- ctx
	return c.inner.Run(ctx, req)
}

func newTestManualReader() *sdkmetric.ManualReader {
	return sdkmetric.NewManualReader()
}

func newTestMeterProvider(reader *sdkmetric.ManualReader) *sdkmetric.MeterProvider {
	return sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
}

func collectMetrics(t *testing.T, reader *sdkmetric.ManualReader) metricdata.ResourceMetrics {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	return rm
}

func assertAttrSet(t *testing.T, name string, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s allowed attrs = %v, want %v", name, got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Errorf("%s attr[%d] = %q, want %q", name, i, got[i], want[i])
		}
	}
}
