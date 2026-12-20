package telephony_test

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/anggasct/aura/internal/modules/telephony"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	platformtelephony "github.com/anggasct/aura/internal/platform/telephony"
	"github.com/anggasct/aura/internal/platform/usage"
)

func runTelephonyCLI(t *testing.T, reg *operation.Registry, args ...string) string {
	t.Helper()
	open := func(_ *cobra.Command, _ *operation.Descriptor, run func(context.Context, operation.Invoker) error) error {
		return run(t.Context(), reg)
	}
	cmds, err := operation.Commands([]operation.Catalog{telephony.Catalog()}, open)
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

func TestTelephonyCallsAndTranscriptThroughOperationRegistry(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 19, 18, 0, 0, 0, time.UTC)
	db := operationtest.OpenDatabase(t, usage.Schema(), telephony.Schema())
	store, err := telephony.NewSQLiteStore(db, func() time.Time { return now })
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	cfg := telephony.Default()
	cfg.Enabled = true
	svc, err := telephony.NewService(&telephony.ServiceDeps{
		Store:  store,
		Config: cfg,
		Now:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	ops, err := telephony.NewOperations(svc)
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{telephony.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})
	caller := operation.Caller{
		Surface:     operation.SurfaceChat,
		PrincipalID: principal.OwnerID,
		Class:       principal.ClassOwner,
		Direct:      true,
	}

	t.Run("empty calls return rows array and render table", func(t *testing.T) {
		res, invokeErr := rig.Registry.Invoke(t.Context(), "telephony.calls", &operation.Call{
			Caller: caller,
			Input:  json.RawMessage(`{}`),
		})
		if invokeErr != nil {
			t.Fatalf("Invoke(telephony.calls) empty failed: %v", invokeErr)
		}
		var env map[string]json.RawMessage
		if err := json.Unmarshal(res.Data, &env); err != nil {
			t.Fatalf("result is not a JSON object (%s): %v", string(res.Data), err)
		}
		rawRows, ok := env["rows"]
		if !ok || string(bytes.TrimSpace(rawRows)) != "[]" {
			t.Fatalf("expected empty rows array, got %s", string(res.Data))
		}
		rendered := runTelephonyCLI(t, rig.Registry, "telephony", "calls")
		if !strings.Contains(rendered, "ID\tDIRECTION\tTRANSPORT") {
			t.Fatalf("CLI telephony calls rendered %q, want header", rendered)
		}
	})

	callRec := telephony.CallRecord{
		ID:               "call-reg-1",
		OwnerID:          principal.OwnerID,
		Direction:        platformtelephony.DirectionOutboundThirdParty,
		Transport:        telephony.TransportPSTN,
		ProviderID:       "twilio",
		ProviderCallSID:  "CA222",
		CalleeName:       "Clinic",
		CalleeNumberE164: "+14155550199",
		State:            telephony.StateCompleted,
		RecordingMode:    telephony.RecordingOff,
	}
	if err := store.CreateCall(t.Context(), &callRec); err != nil {
		t.Fatalf("CreateCall: %v", err)
	}

	t.Run("empty transcript for existing call returns rows array and renders table", func(t *testing.T) {
		res, invokeErr := rig.Registry.Invoke(t.Context(), "telephony.transcript", &operation.Call{
			Caller: caller,
			Input:  json.RawMessage(`{"call_id":"call-reg-1"}`),
		})
		if invokeErr != nil {
			t.Fatalf("Invoke(telephony.transcript) empty failed: %v", invokeErr)
		}
		var env map[string]json.RawMessage
		if err := json.Unmarshal(res.Data, &env); err != nil {
			t.Fatalf("result is not a JSON object (%s): %v", string(res.Data), err)
		}
		rawRows, ok := env["rows"]
		if !ok || string(bytes.TrimSpace(rawRows)) != "[]" {
			t.Fatalf("expected empty rows array, got %s", string(res.Data))
		}
		rendered := runTelephonyCLI(t, rig.Registry, "telephony", "transcript", "--call-id", "call-reg-1")
		if !strings.Contains(rendered, "SEQ\tSPEAKER\tTEXT") {
			t.Fatalf("CLI telephony transcript rendered %q, want header", rendered)
		}
	})

	if err := store.AppendTranscriptTurn(t.Context(), &telephony.TranscriptTurn{
		ID:      "turn-reg-1",
		CallID:  "call-reg-1",
		Seq:     1,
		Speaker: telephony.SpeakerCallee,
		Text:    "Appointment confirmed for Tuesday.",
		Tainted: true,
	}); err != nil {
		t.Fatalf("AppendTranscriptTurn: %v", err)
	}

	t.Run("non-empty calls and transcript return populated rows and render table", func(t *testing.T) {
		callsRes, invokeErr := rig.Registry.Invoke(t.Context(), "telephony.calls", &operation.Call{
			Caller: caller,
			Input:  json.RawMessage(`{}`),
		})
		if invokeErr != nil {
			t.Fatalf("Invoke(telephony.calls) populated failed: %v", invokeErr)
		}
		var callsPayload struct {
			Rows []telephony.CallRecord `json:"rows"`
		}
		if err := json.Unmarshal(callsRes.Data, &callsPayload); err != nil {
			t.Fatalf("unmarshal telephony.calls rows: %v (%s)", err, string(callsRes.Data))
		}
		if len(callsPayload.Rows) != 1 || callsPayload.Rows[0].ID != "call-reg-1" {
			t.Fatalf("unexpected telephony.calls rows: %+v", callsPayload.Rows)
		}
		callsCLI := runTelephonyCLI(t, rig.Registry, "telephony", "calls")
		if !strings.Contains(callsCLI, "call-reg-1") || !strings.Contains(callsCLI, "Clinic") {
			t.Fatalf("CLI telephony calls missing call: %q", callsCLI)
		}

		txRes, invokeErr := rig.Registry.Invoke(t.Context(), "telephony.transcript", &operation.Call{
			Caller: caller,
			Input:  json.RawMessage(`{"call_id":"call-reg-1"}`),
		})
		if invokeErr != nil {
			t.Fatalf("Invoke(telephony.transcript) populated failed: %v", invokeErr)
		}
		var txPayload struct {
			Rows []telephony.TranscriptTurn `json:"rows"`
		}
		if err := json.Unmarshal(txRes.Data, &txPayload); err != nil {
			t.Fatalf("unmarshal telephony.transcript rows: %v (%s)", err, string(txRes.Data))
		}
		if len(txPayload.Rows) != 1 || txPayload.Rows[0].ID != "turn-reg-1" {
			t.Fatalf("unexpected telephony.transcript rows: %+v", txPayload.Rows)
		}
		txCLI := runTelephonyCLI(t, rig.Registry, "telephony", "transcript", "--call-id", "call-reg-1")
		if !strings.Contains(txCLI, "Appointment confirmed for Tuesday.") {
			t.Fatalf("CLI telephony transcript missing turn: %q", txCLI)
		}
	})
}
