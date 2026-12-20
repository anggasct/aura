package nodes

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
)

func runNodesCLI(t *testing.T, reg *operation.Registry, args ...string) string {
	t.Helper()
	open := func(_ *cobra.Command, _ *operation.Descriptor, run func(context.Context, operation.Invoker) error) error {
		return run(t.Context(), reg)
	}
	cmds, err := operation.Commands([]operation.Catalog{Catalog()}, open)
	if err != nil {
		t.Fatalf("operation.Commands: %v", err)
	}
	root := &cobra.Command{Use: "aura", SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(cmds...)
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs(args)
	if err := root.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("CLI %v failed: %v", args, err)
	}
	return out.String()
}

func TestNodesAuditThroughOperationRegistry(t *testing.T) {
	t.Parallel()
	rig := newNodesTestRig(t, nil)
	caller := operation.Caller{
		Surface:     operation.SurfaceChat,
		PrincipalID: principal.OwnerID,
		Class:       principal.ClassOwner,
		Direct:      true,
	}

	t.Run("empty audit logs return rows array and render table", func(t *testing.T) {
		res, err := rig.registry.Invoke(t.Context(), opAudit, &operation.Call{
			Caller: caller,
			Input:  json.RawMessage(`{}`),
		})
		if err != nil {
			t.Fatalf("Invoke(nodes.audit) empty failed: %v", err)
		}
		var env map[string]json.RawMessage
		if err := json.Unmarshal(res.Data, &env); err != nil {
			t.Fatalf("result is not a JSON object (%s): %v", string(res.Data), err)
		}
		rawRows, ok := env["rows"]
		if !ok || string(bytes.TrimSpace(rawRows)) != "[]" {
			t.Fatalf("expected empty rows array, got %s", string(res.Data))
		}
		rendered := runNodesCLI(t, rig.registry, "nodes", "audit")
		if !strings.Contains(rendered, "ID\tDEVICE_ID\tCAPABILITY_ID") {
			t.Fatalf("CLI nodes audit rendered %q, want header", rendered)
		}
	})

	rig.seedDevice(t, "devaudit0001", "android", &NodeManifest{
		ProtocolVersion: ProtocolVersionV1,
		NodeClass:       NodeClassMobile,
		OSPlatform:      "android",
		OSVersion:       "15",
		AppVersion:      "1.0.0",
		AppForeground:   true,
	})
	logID, err := rig.store.RecordUsageLog(t.Context(), &UsageLogRecord{
		OwnerID:          principal.OwnerID,
		DeviceID:         "devaudit0001",
		CapabilityID:     CapLocationCurrent,
		Action:           "location",
		Status:           UsageStatusSucceeded,
		VisibleIndicator: true,
		SummaryRedacted:  "ok",
	})
	if err != nil {
		t.Fatalf("RecordUsageLog: %v", err)
	}

	t.Run("non-empty audit logs return populated rows and render table", func(t *testing.T) {
		res, err := rig.registry.Invoke(t.Context(), opAudit, &operation.Call{
			Caller: caller,
			Input:  json.RawMessage(`{"device_id":"devaudit0001"}`),
		})
		if err != nil {
			t.Fatalf("Invoke(nodes.audit) populated failed: %v", err)
		}
		var payload struct {
			Rows []UsageLogRecord `json:"rows"`
		}
		if err := json.Unmarshal(res.Data, &payload); err != nil {
			t.Fatalf("unmarshal audit rows: %v (%s)", err, string(res.Data))
		}
		if len(payload.Rows) != 1 || payload.Rows[0].ID != logID || payload.Rows[0].DeviceID != "devaudit0001" {
			t.Fatalf("unexpected audit rows: %+v", payload.Rows)
		}
		rendered := runNodesCLI(t, rig.registry, "nodes", "audit", "--device-id", "devaudit0001")
		if !strings.Contains(rendered, logID) || !strings.Contains(rendered, "devaudit0001") {
			t.Fatalf("CLI nodes audit missing log %s: %q", logID, rendered)
		}
	})
}
