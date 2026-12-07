package child

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestSpawnAndWaitToolSchemaAndValidation(t *testing.T) {
	defs := ToolDefinitions()
	if len(defs) != 3 {
		t.Fatalf("ToolDefinitions() = %d, want 3", len(defs))
	}
	spawnDef := defs[0]
	waitDef := defs[1]
	msgDef := defs[2]
	if spawnDef.Name != SpawnToolName || waitDef.Name != WaitToolName || msgDef.Name != MessageToolName {
		t.Fatalf("names = (%q, %q, %q), want (%q, %q, %q)", spawnDef.Name, waitDef.Name, msgDef.Name, SpawnToolName, WaitToolName, MessageToolName)
	}
	if !spawnDef.OptIn || !spawnDef.OwnerOptIn || !spawnDef.Orchestration || !spawnDef.ExternalSink || !spawnDef.ExactDisplay {
		t.Fatalf("spawn_child flags mismatch: %+v", spawnDef)
	}
	if !waitDef.OptIn || !waitDef.OwnerOptIn || !waitDef.Orchestration || waitDef.ExternalSink {
		t.Fatalf("wait_children flags mismatch: %+v", waitDef)
	}
	if !msgDef.OptIn || !msgDef.OwnerOptIn || !msgDef.Orchestration || !msgDef.ExternalSink || !msgDef.ExactDisplay {
		t.Fatalf("message_child flags mismatch: %+v", msgDef)
	}
	if _, err := ParseMessageArgs([]byte(`{"child_id":"c1","idempotency_key":"k1","message":"hi","extra":1}`)); !fault.HasCode(err, ErrorCodeChildInvalid) {
		t.Fatalf("message_child unknown field err = %v, want %s", err, ErrorCodeChildInvalid)
	}
	if _, err := ParseMessageArgs([]byte(`{"child_id":"c1","idempotency_key":"k1","message":"hi","additional_tokens":500001}`)); !fault.HasCode(err, ErrorCodeChildInvalid) {
		t.Fatalf("message_child over-cap tokens err = %v, want %s", err, ErrorCodeChildInvalid)
	}
	if !msgDef.OutputTaint(json.RawMessage(`not-json`)) || !msgDef.OutputTaint(json.RawMessage(`{"tainted":true}`)) || msgDef.OutputTaint(json.RawMessage(`{"tainted":false}`)) {
		t.Fatal("message_child OutputTaint failed fail-closed contract")
	}

	if _, err := ParseSpawnArgs([]byte(`{"idempotency_key":"k1","task":"hi","extra":1}`)); !fault.HasCode(err, ErrorCodeChildInvalid) {
		t.Fatalf("unknown field err = %v, want %s", err, ErrorCodeChildInvalid)
	}
	if _, err := ParseSpawnArgs([]byte(`{"idempotency_key":"` + strings.Repeat("a", 129) + `","task":"hi"}`)); !fault.HasCode(err, ErrorCodeChildInvalid) {
		t.Fatalf("long idempotency_key err = %v, want %s", err, ErrorCodeChildInvalid)
	}
	if _, err := ParseSpawnArgs([]byte(`{"idempotency_key":"k1","task":"hi","capabilities":["read_file"]}`)); !fault.HasCode(err, ErrorCodeChildInvalid) {
		t.Fatalf("legacy capabilities field err = %v, want %s", err, ErrorCodeChildInvalid)
	}
	parsedTools, err := ParseSpawnArgs([]byte(`{"idempotency_key":"k1","task":"hi","tools":["read_file"]}`))
	if err != nil {
		t.Fatalf("valid tools field err = %v", err)
	}
	if !slices.Equal(parsedTools.Tools, []string{"read_file"}) {
		t.Fatalf("parsedTools.Tools = %v, want [read_file]", parsedTools.Tools)
	}
	for _, forbidden := range []string{"spawn_child", "wait_children", "message_child", "workflow_start", "aura_cron_list"} {
		raw := `{"idempotency_key":"k1","task":"hi","tools":["` + forbidden + `"]}`
		if _, err := ParseSpawnArgs([]byte(raw)); !fault.HasCode(err, ErrorCodeChildSpawnDenied) {
			t.Fatalf("forbidden tool %q err = %v, want %s", forbidden, err, ErrorCodeChildSpawnDenied)
		}
	}
	if _, err := ParseWaitArgs([]byte(`{"child_ids":["c1","c1"]}`)); !fault.HasCode(err, ErrorCodeChildInvalid) {
		t.Fatalf("duplicate child_ids err = %v, want %s", err, ErrorCodeChildInvalid)
	}
	if _, err := ParseWaitArgs([]byte(`{"child_ids":["c1","c2","c3","c4","c5","c6","c7","c8","c9"]}`)); !fault.HasCode(err, ErrorCodeChildInvalid) {
		t.Fatalf("too many child_ids err = %v, want %s", err, ErrorCodeChildInvalid)
	}
	if _, err := ParseWaitArgs([]byte(`{"child_ids":["c1"],"timeout_seconds":0}`)); !fault.HasCode(err, ErrorCodeChildInvalid) {
		t.Fatalf("explicit timeout_seconds=0 err = %v, want %s", err, ErrorCodeChildInvalid)
	}

	if !spawnDef.OutputTaint(json.RawMessage(`not-json`)) {
		t.Fatal("spawn OutputTaint must fail closed on invalid JSON")
	}
	if !spawnDef.OutputTaint(json.RawMessage(`{}`)) {
		t.Fatal("spawn OutputTaint must fail closed when tainted field is missing")
	}
	if !spawnDef.OutputTaint(json.RawMessage(`{"tainted":true}`)) {
		t.Fatal("spawn OutputTaint must return true when tainted=true")
	}
	if spawnDef.OutputTaint(json.RawMessage(`{"tainted":false}`)) {
		t.Fatal("spawn OutputTaint must return false when tainted=false")
	}

	if !waitDef.OutputTaint(json.RawMessage(`not-json`)) {
		t.Fatal("wait OutputTaint must fail closed on invalid JSON")
	}
	if !waitDef.OutputTaint(json.RawMessage(`{"tainted":false,"children":[{"tainted":true}]}`)) {
		t.Fatal("wait OutputTaint must return true when any child is tainted")
	}
	if waitDef.OutputTaint(json.RawMessage(`{"tainted":false,"children":[{"tainted":false}]}`)) {
		t.Fatal("wait OutputTaint must return false when all children are clean")
	}
}

func TestSettlementBusNotifyAndUnsubscribe(t *testing.T) {
	bus := NewSettlementBus()
	ch, unsub := bus.Subscribe("ch-1")
	defer unsub()

	bus.Notify("ch-1")
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("expected immediate settlement notification")
	}
	unsub()
	bus.Notify("ch-1")
}

type staticTaintReader struct{}

func (staticTaintReader) SessionTaint(context.Context, string, string, string) (turn.TaintMark, bool, error) {
	return turn.TaintMark{}, false, nil
}

func TestWaitChildrenLogsWarningWhenMarkOutboxDeliveredFails(t *testing.T) {
	store, db := newTestStore(t)
	ctx := t.Context()
	now := time.Date(2026, 8, 12, 9, 0, 0, 0, time.UTC)
	nowStr := now.Format(time.RFC3339Nano)
	seedChildSessions(t, db, "sess-parent-w", "sess-child-w")
	if _, err := db.ExecContext(ctx,
		`INSERT INTO child_run (id, idempotency_key, parent_session_id, parent_turn_id, parent_invocation_id, child_session_id, durable_key, context_digest, grants_json, budget_json, state, deadline, created_at, updated_at, result_status, result_output)
		 VALUES ('ch-warn-1', 'idem-w1', 'sess-parent-w', 't-1', 'inv-1', 'sess-child-w', 'child/ch-warn-1/g1', 'dig', '[]', '{}', 'succeeded', ?, ?, ?, 'completed', 'ok')`,
		nowStr, nowStr, nowStr,
	); err != nil {
		t.Fatalf("insert child_run: %v", err)
	}
	if _, err := db.ExecContext(ctx, `DROP TABLE child_completion_outbox`); err != nil {
		t.Fatalf("drop child_completion_outbox: %v", err)
	}

	var logBuf bytes.Buffer
	prov, err := NewToolProvider(&ToolProviderDeps{
		Store:       store,
		TaintReader: staticTaintReader{},
		Logger:      slog.New(slog.NewJSONHandler(&logBuf, nil)),
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewToolProvider: %v", err)
	}
	var waitAdapter toolbroker.Adapter
	for _, reg := range prov.Tools() {
		if reg.Definition.Name == WaitToolName {
			waitAdapter = reg.Adapter
		}
	}
	if waitAdapter == nil {
		t.Fatal("wait_children adapter not found")
	}
	res, err := waitAdapter(ctx, &toolbroker.ToolRequest{
		RequestID:      "req-w1",
		TurnID:         "t-1",
		SessionID:      "sess-parent-w",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		ToolName:       WaitToolName,
		ToolVersion:    tools.Version,
		Arguments:      json.RawMessage(`{"child_ids":["ch-warn-1"]}`),
	}, approval.Constraints{})
	if err != nil {
		t.Fatalf("waitAdapter: %v", err)
	}
	if res.Class != toolbroker.ResultOK {
		t.Fatalf("res.Class = %q, want %q", res.Class, toolbroker.ResultOK)
	}
	var out waitOutput
	if err := json.Unmarshal(res.Output, &out); err != nil {
		t.Fatalf("unmarshal waitOutput: %v", err)
	}
	if len(out.Children) != 1 || out.Children[0].ChildID != "ch-warn-1" || out.Children[0].State != StatusSucceeded {
		t.Fatalf("unexpected wait output: %+v", out)
	}
	logged := logBuf.String()
	if !strings.Contains(logged, "mark child completion outbox delivered") || !strings.Contains(logged, "ch-warn-1") {
		t.Fatalf("expected warning log for MarkOutboxDelivered failure, got: %s", logged)
	}
}

type staticAgentToolResolver map[string][]string

func (r staticAgentToolResolver) EffectiveOwnerTools(agentID string) ([]string, bool) {
	toolsList, ok := r[agentID]
	return toolsList, ok
}

func (r staticAgentToolResolver) EffectiveDelegatedTools(parentAgentID, targetAgentID string) ([]string, bool) {
	parentTools, ok := r[parentAgentID]
	if !ok {
		return nil, false
	}
	targetTools, ok := r[targetAgentID]
	if !ok {
		return nil, false
	}
	return intersectSorted(parentTools, targetTools), true
}

func TestSpawnResolveAllowedGrantsListsAllowedToolsOnDenial(t *testing.T) {
	prov := &toolProvider{
		deps: &ToolProviderDeps{
			AgentTools: staticAgentToolResolver{
				"main":     {"write_file", "read_file", "grep_search", "spawn_child"},
				"reviewer": {"grep_search", "read_file", "list_dir"},
				"empty":    {"spawn_child"},
			},
		},
	}

	grants, err := prov.resolveAllowedGrants("main", "reviewer", []string{"read_file"})
	if err != nil {
		t.Fatalf("resolveAllowedGrants(read_file): %v", err)
	}
	if len(grants) != 2 || grants[0].Capability != "grep_search" || grants[1].Capability != "read_file" {
		t.Fatalf("grants = %+v, want [grep_search read_file]", grants)
	}

	_, err = prov.resolveAllowedGrants("main", "reviewer", []string{"workspace-read"})
	if !fault.HasCode(err, ErrorCodeChildSpawnDenied) {
		t.Fatalf("resolveAllowedGrants(workspace-read) err = %v, want %s", err, ErrorCodeChildSpawnDenied)
	}
	mapped := mapChildToolError(err)
	if !fault.HasCode(mapped, toolbroker.ResultPolicyDenied) {
		t.Fatalf("mapped err = %v, want %s", mapped, toolbroker.ResultPolicyDenied)
	}
	if !strings.Contains(mapped.Error(), `"workspace-read"`) || !strings.Contains(mapped.Error(), "allowed tools: grep_search, read_file") {
		t.Fatalf("mapped err = %q, want requested tool and sorted allowed tools", mapped.Error())
	}

	_, err = prov.resolveAllowedGrants("main", "empty", []string{"read_file"})
	if !fault.HasCode(err, ErrorCodeChildSpawnDenied) || !strings.Contains(err.Error(), "allowed tools: none") {
		t.Fatalf("empty intersection err = %v, want allowed tools: none", err)
	}

	many := make([]string, 0, maxListedAllowedTools+3)
	for i := range maxListedAllowedTools + 3 {
		many = append(many, fmt.Sprintf("tool_%02d", i))
	}
	prov.deps.AgentTools = staticAgentToolResolver{
		"main": many,
	}
	_, err = prov.resolveAllowedGrants("main", "main", []string{"workspace-read"})
	if !fault.HasCode(err, ErrorCodeChildSpawnDenied) || !strings.Contains(err.Error(), "... (27 total)") {
		t.Fatalf("bounded allowed list err = %v, want truncation marker", err)
	}
}
