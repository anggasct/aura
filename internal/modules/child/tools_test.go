package child

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

func TestSpawnAndWaitToolSchemaAndValidation(t *testing.T) {
	defs := ToolDefinitions()
	if len(defs) != 2 {
		t.Fatalf("ToolDefinitions() = %d, want 2", len(defs))
	}
	spawnDef := defs[0]
	waitDef := defs[1]
	if spawnDef.Name != SpawnToolName || waitDef.Name != WaitToolName {
		t.Fatalf("names = (%q, %q), want (%q, %q)", spawnDef.Name, waitDef.Name, SpawnToolName, WaitToolName)
	}
	if !spawnDef.OptIn || !spawnDef.OwnerOptIn || !spawnDef.Orchestration || !spawnDef.ExternalSink || !spawnDef.ExactDisplay {
		t.Fatalf("spawn_child flags mismatch: %+v", spawnDef)
	}
	if !waitDef.OptIn || !waitDef.OwnerOptIn || !waitDef.Orchestration || waitDef.ExternalSink {
		t.Fatalf("wait_children flags mismatch: %+v", waitDef)
	}

	if _, err := ParseSpawnArgs([]byte(`{"idempotency_key":"k1","task":"hi","extra":1}`)); !fault.HasCode(err, ErrorCodeChildInvalid) {
		t.Fatalf("unknown field err = %v, want %s", err, ErrorCodeChildInvalid)
	}
	if _, err := ParseSpawnArgs([]byte(`{"idempotency_key":"` + strings.Repeat("a", 129) + `","task":"hi"}`)); !fault.HasCode(err, ErrorCodeChildInvalid) {
		t.Fatalf("long idempotency_key err = %v, want %s", err, ErrorCodeChildInvalid)
	}
	for _, forbidden := range []string{"spawn_child", "wait_children", "message_child", "workflow_start", "aura_cron_list"} {
		raw := `{"idempotency_key":"k1","task":"hi","capabilities":["` + forbidden + `"]}`
		if _, err := ParseSpawnArgs([]byte(raw)); !fault.HasCode(err, ErrorCodeChildSpawnDenied) {
			t.Fatalf("forbidden capability %q err = %v, want %s", forbidden, err, ErrorCodeChildSpawnDenied)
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
