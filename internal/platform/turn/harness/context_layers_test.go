package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/anggasct/aura/internal/platform/llm"
	"log/slog"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/anggasct/aura/internal/platform/telemetry"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestEphemeralContextPreservesHistoryPrefixAndToolLoopStability(t *testing.T) {
	blocks := []turn.ContextBlock{
		{Order: turn.ContextOrderRecall, Placement: turn.ContextPlacementEphemeral, Content: "RECALL-BLOCK"},
		{Order: turn.ContextOrderProfile, Placement: turn.ContextPlacementEphemeral, Content: "PROFILE-BLOCK"},
		{Order: turn.ContextOrderKnowledge, Placement: turn.ContextPlacementEphemeral, Content: "KB-BLOCK"},
	}
	cb := withUntrustedContextAndTelemetry(blocks, nil, "turn-1", "sess-1")

	call1 := &llm.LLMRequest{
		Contents: []*llm.Content{
			llm.NewContentFromText("Prior user", llm.RoleUser),
			llm.NewContentFromText("Prior model", llm.RoleModel),
			llm.NewContentFromText("Current user question", llm.RoleUser),
		},
	}
	if _, err := cb(t.Context(), &CallMeta{}, call1); err != nil {
		t.Fatalf("call1 callback: %v", err)
	}
	wantCall1 := []string{
		"Prior user",
		"Prior model",
		"RECALL-BLOCK",
		"PROFILE-BLOCK",
		"KB-BLOCK",
		"Current user question",
	}
	if len(call1.Contents) != len(wantCall1) {
		t.Fatalf("call1 contents len = %d, want %d", len(call1.Contents), len(wantCall1))
	}
	for i, want := range wantCall1 {
		if got := call1.Contents[i].Parts[0].Text; got != want {
			t.Errorf("call1 contents[%d] = %q, want %q", i, got, want)
		}
	}

	call2 := &llm.LLMRequest{
		Contents: []*llm.Content{
			llm.NewContentFromText("Prior user", llm.RoleUser),
			llm.NewContentFromText("Prior model", llm.RoleModel),
			llm.NewContentFromText("Current user question", llm.RoleUser),
			{Role: llm.RoleModel, Parts: []*llm.Part{{FunctionCall: &llm.FunctionCall{ID: "fc-1", Name: "read_file"}}}},
			{Role: llm.RoleUser, Parts: []*llm.Part{{FunctionResponse: &llm.FunctionResponse{ID: "fc-1", Name: "read_file", Response: map[string]any{"ok": true}}}}},
		},
	}
	if _, err := cb(t.Context(), &CallMeta{}, call2); err != nil {
		t.Fatalf("call2 callback: %v", err)
	}
	if len(call2.Contents) != 8 {
		t.Fatalf("call2 contents len = %d, want 8", len(call2.Contents))
	}
	if call2.Contents[0].Parts[0].Text != "Prior user" || call2.Contents[1].Parts[0].Text != "Prior model" {
		t.Fatalf("call2 history prefix mutated: %q, %q", call2.Contents[0].Parts[0].Text, call2.Contents[1].Parts[0].Text)
	}
	if call2.Contents[2].Parts[0].Text != "RECALL-BLOCK" || call2.Contents[4].Parts[0].Text != "KB-BLOCK" {
		t.Fatalf("call2 ephemeral blocks out of position: [2]=%q [4]=%q", call2.Contents[2].Parts[0].Text, call2.Contents[4].Parts[0].Text)
	}
	if call2.Contents[5].Parts[0].Text != "Current user question" {
		t.Fatalf("call2 contents[5] = %q, want initiating user question", call2.Contents[5].Parts[0].Text)
	}
	if call2.Contents[6].Parts[0].FunctionCall == nil || call2.Contents[7].Parts[0].FunctionResponse == nil {
		t.Fatalf("call2 tool call/response pair split: [6]=%+v [7]=%+v", call2.Contents[6], call2.Contents[7])
	}
}

func TestContextLayerTelemetryRecordsSpanAndLogOnce(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	ctx, span := tp.Tracer("test").Start(t.Context(), telemetry.SpanTurn)

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	blocks := []turn.ContextBlock{
		{Order: turn.ContextOrderRecall, Placement: turn.ContextPlacementEphemeral, Content: "recall-data"},
		{Order: turn.ContextOrderProfile, Placement: turn.ContextPlacementEphemeral, Content: "profile-data"},
		{Order: turn.ContextOrderSkills, Placement: turn.ContextPlacementEphemeral, Content: "skills-data"},
		{Order: turn.ContextOrderKnowledge, Placement: turn.ContextPlacementEphemeral, Content: "kb-data"},
	}
	req := &llm.LLMRequest{
		Config: &llm.GenerateContentConfig{
			SystemInstruction: llm.NewContentFromText("system-instruction", llm.RoleUser),
			Tools: []*llm.Tool{{
				FunctionDeclarations: []*llm.FunctionDeclaration{{
					Name:        "read_file",
					Description: "Read a file",
					Parameters:  &llm.Schema{Type: llm.TypeObject},
				}},
			}},
		},
		Contents: []*llm.Content{
			llm.NewContentFromText("old-history", llm.RoleUser),
			llm.NewContentFromText("old-reply", llm.RoleModel),
			llm.NewContentFromText("new-question", llm.RoleUser),
		},
	}

	toolsCount, toolsBytes := measureTools(req.Config)
	recallBytes, profileBytes, skillsBytes, knowledgeBytes := measureContextBlocks(blocks)
	metrics := contextLayerMetrics{
		systemBytes:    measureSystemBytes(req.Config),
		toolsCount:     toolsCount,
		toolsBytes:     toolsBytes,
		historyBytes:   measureContentsBytes(req.Contents[:2]),
		recallBytes:    recallBytes,
		profileBytes:   profileBytes,
		skillsBytes:    skillsBytes,
		knowledgeBytes: knowledgeBytes,
		userBytes:      measureContentsBytes(req.Contents[2:]),
	}
	recordContextLayerMetrics(ctx, logger, "turn-42", "sess-9", metrics)
	span.End()

	spans := exporter.GetSpans()
	if len(spans) != 1 {
		t.Fatalf("spans = %d, want 1", len(spans))
	}
	attrs := make(map[attribute.Key]int64, len(spans[0].Attributes))
	for _, kv := range spans[0].Attributes {
		attrs[kv.Key] = kv.Value.AsInt64()
	}
	wantAttrs := map[attribute.Key]int64{
		attribute.Key(telemetry.AttrTurnSystemBytes):    int64(len("system-instruction")),
		attribute.Key(telemetry.AttrTurnToolsCount):     1,
		attribute.Key(telemetry.AttrTurnHistoryBytes):   int64(len("old-history") + len("old-reply")),
		attribute.Key(telemetry.AttrTurnRecallBytes):    int64(len("recall-data")),
		attribute.Key(telemetry.AttrTurnFactsBytes):     int64(len("profile-data")),
		attribute.Key(telemetry.AttrTurnSkillsBytes):    int64(len("skills-data")),
		attribute.Key(telemetry.AttrTurnKnowledgeBytes): int64(len("kb-data")),
		attribute.Key(telemetry.AttrTurnUserBytes):      int64(len("new-question")),
	}
	for key, want := range wantAttrs {
		if got := attrs[key]; got != want {
			t.Errorf("span attr %s = %d, want %d", key, got, want)
		}
	}
	if attrs[attribute.Key(telemetry.AttrTurnToolsBytes)] <= 0 {
		t.Errorf("span attr %s = %d, want > 0", telemetry.AttrTurnToolsBytes, attrs[attribute.Key(telemetry.AttrTurnToolsBytes)])
	}

	lines := strings.Split(strings.TrimSpace(logBuf.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("log lines = %d, want 1: %s", len(lines), logBuf.String())
	}
	var entry map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &entry); err != nil {
		t.Fatalf("unmarshal log: %v", err)
	}
	if entry["msg"] != "turn context layers" || entry["turn_id"] != "turn-42" || entry["session_id"] != "sess-9" {
		t.Fatalf("unexpected log entry: %+v", entry)
	}
}

func TestWithUntrustedContextAndBudgetAnchorsOnStepOneAcrossMidTurnSteers(t *testing.T) {
	t.Parallel()
	blocks := []turn.ContextBlock{
		{Order: turn.ContextOrderProfile, Placement: turn.ContextPlacementEphemeral, Content: "PROFILE-BLOCK"},
	}
	cb := withUntrustedContextAndBudget(blocks, nil, "turn-1", "sess-1", func(context.Context, contextLayerMetrics) string {
		return "[runtime_budget context_used=100/1000 (10%)]"
	})

	histUserPart := &llm.Part{Text: "prior question"}
	histModelPart := &llm.Part{Text: "prior answer"}
	turnStartPart := &llm.Part{Text: "current user prompt"}
	toolCallPart := &llm.Part{FunctionCall: &llm.FunctionCall{ID: "c1", Name: "read_file"}}
	toolRespPart := &llm.Part{FunctionResponse: &llm.FunctionResponse{ID: "c1", Name: "read_file", Response: map[string]any{"ok": true}}}
	steerPart := &llm.Part{Text: "mid-turn steer from user"}

	step1 := &llm.LLMRequest{
		Contents: []*llm.Content{
			{Role: llm.RoleUser, Parts: []*llm.Part{histUserPart}},
			{Role: llm.RoleModel, Parts: []*llm.Part{histModelPart}},
			{Role: llm.RoleUser, Parts: []*llm.Part{turnStartPart}},
		},
	}
	if _, err := cb(t.Context(), &CallMeta{}, step1); err != nil {
		t.Fatalf("step 1 beforeModel: %v", err)
	}
	if len(step1.Contents) != 5 {
		t.Fatalf("step 1 contents len = %d, want 5", len(step1.Contents))
	}
	if step1.Contents[2].Parts[0].Text != "PROFILE-BLOCK" || step1.Contents[3].Parts[0].Text != "[runtime_budget context_used=100/1000 (10%)]" || step1.Contents[4].Parts[0] != turnStartPart {
		t.Fatalf("step 1 ephemeral placement unexpected: %+v", step1.Contents)
	}

	step2 := &llm.LLMRequest{
		Contents: []*llm.Content{
			{Role: llm.RoleUser, Parts: []*llm.Part{histUserPart}},
			{Role: llm.RoleModel, Parts: []*llm.Part{histModelPart}},
			{Role: llm.RoleUser, Parts: []*llm.Part{turnStartPart}},
			{Role: llm.RoleModel, Parts: []*llm.Part{toolCallPart}},
			{Role: llm.RoleUser, Parts: []*llm.Part{toolRespPart}},
			{Role: llm.RoleUser, Parts: []*llm.Part{steerPart}},
		},
	}
	if _, err := cb(t.Context(), &CallMeta{}, step2); err != nil {
		t.Fatalf("step 2 beforeModel: %v", err)
	}
	if len(step2.Contents) != 8 {
		t.Fatalf("step 2 contents len = %d, want 8", len(step2.Contents))
	}
	if step2.Contents[2].Parts[0].Text != "PROFILE-BLOCK" || step2.Contents[3].Parts[0].Text != "[runtime_budget context_used=100/1000 (10%)]" || step2.Contents[4].Parts[0] != turnStartPart {
		t.Fatalf("ephemeral blocks relocated after mid-turn steer: got indices 2..4 = (%q, %q, %q)", step2.Contents[2].Parts[0].Text, step2.Contents[3].Parts[0].Text, step2.Contents[4].Parts[0].Text)
	}
	if step2.Contents[7].Parts[0] != steerPart {
		t.Fatalf("steer message not kept at tail: %+v", step2.Contents[7])
	}
}
