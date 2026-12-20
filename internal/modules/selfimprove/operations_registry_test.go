package selfimprove_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/anggasct/aura/internal/modules/selfimprove"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
)

func runSelfImproveCLI(t *testing.T, reg *operation.Registry, args ...string) string {
	t.Helper()
	open := func(_ *cobra.Command, _ *operation.Descriptor, run func(context.Context, operation.Invoker) error) error {
		return run(t.Context(), reg)
	}
	cmds, err := operation.Commands([]operation.Catalog{selfimprove.Catalog()}, open)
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

func TestSelfImproveListAndRunsThroughOperationRegistry(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	db := operationtest.OpenDatabase(t, selfimprove.Schema())
	mod, err := selfimprove.New(&selfimprove.Deps{
		DB:     db,
		Logger: slog.New(slog.DiscardHandler),
		Now:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("selfimprove.New: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{selfimprove.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return mod.Bindings() },
	})
	caller := operation.Caller{
		Surface:     operation.SurfaceChat,
		PrincipalID: principal.OwnerID,
		Class:       principal.ClassOwner,
		Direct:      true,
	}

	t.Run("empty list and runs return rows array and render table", func(t *testing.T) {
		for _, tc := range []struct {
			opID       string
			input      string
			cliArgs    []string
			wantHeader string
		}{
			{opID: selfimprove.OpList, input: `{"status":"all"}`, cliArgs: []string{"improve", "list", "--status", "all"}, wantHeader: "ID\tSTATUS\tZONE"},
			{opID: selfimprove.OpRuns, input: `{"limit":10}`, cliArgs: []string{"improve", "runs", "--limit", "10"}, wantHeader: "ID\tKIND\tOUTCOME"},
		} {
			t.Run(tc.opID, func(t *testing.T) {
				res, invokeErr := rig.Registry.Invoke(t.Context(), tc.opID, &operation.Call{
					Caller: caller,
					Input:  json.RawMessage(tc.input),
				})
				if invokeErr != nil {
					t.Fatalf("Invoke(%s) empty failed: %v", tc.opID, invokeErr)
				}
				var env map[string]json.RawMessage
				if err := json.Unmarshal(res.Data, &env); err != nil {
					t.Fatalf("result is not a JSON object (%s): %v", string(res.Data), err)
				}
				rawRows, ok := env["rows"]
				if !ok || string(bytes.TrimSpace(rawRows)) != "[]" {
					t.Fatalf("expected empty rows array for %s, got %s", tc.opID, string(res.Data))
				}
				rendered := runSelfImproveCLI(t, rig.Registry, tc.cliArgs...)
				if !strings.Contains(rendered, tc.wantHeader) {
					t.Fatalf("CLI %v rendered %q, want header %q", tc.cliArgs, rendered, tc.wantHeader)
				}
			})
		}
	})

	prop, err := mod.Store().CreateProposal(t.Context(), &selfimprove.Proposal{
		Kind:            selfimprove.KindSkillCreate,
		Zone:            selfimprove.ZoneSkills,
		Status:          selfimprove.StatusProposed,
		Origin:          selfimprove.OriginOwner,
		TargetKey:       "skill:check-rows",
		IdeaFingerprint: selfimprove.SHA256Hex([]byte("fp-check-rows")),
		Title:           "Verify rows envelope",
		Rationale:       "Keep table responses valid JSON objects",
	}, "owner", "cli", "seed")
	if err != nil {
		t.Fatalf("CreateProposal: %v", err)
	}
	cycle, err := mod.Store().RecordCycleLog(t.Context(), &selfimprove.CycleLog{
		Kind:                 "propose",
		Outcome:              "proposed",
		LimitationsInspected: 2,
		ProposalsCreated:     1,
		Reason:               "completed",
	})
	if err != nil {
		t.Fatalf("RecordCycleLog: %v", err)
	}

	t.Run("non-empty list and runs return populated rows and render table", func(t *testing.T) {
		listRes, invokeErr := rig.Registry.Invoke(t.Context(), selfimprove.OpList, &operation.Call{
			Caller: caller,
			Input:  json.RawMessage(`{"status":"all"}`),
		})
		if invokeErr != nil {
			t.Fatalf("Invoke(improve.list) populated failed: %v", invokeErr)
		}
		var listPayload struct {
			Rows []struct {
				ID    string `json:"id"`
				Title string `json:"title"`
			} `json:"rows"`
		}
		if err := json.Unmarshal(listRes.Data, &listPayload); err != nil {
			t.Fatalf("unmarshal improve.list rows: %v (%s)", err, string(listRes.Data))
		}
		if len(listPayload.Rows) != 1 || listPayload.Rows[0].ID != prop.ID || listPayload.Rows[0].Title != "Verify rows envelope" {
			t.Fatalf("unexpected improve.list rows: %+v", listPayload.Rows)
		}
		listCLI := runSelfImproveCLI(t, rig.Registry, "improve", "list", "--status", "all")
		if !strings.Contains(listCLI, prop.ID) || !strings.Contains(listCLI, "Verify rows envelope") {
			t.Fatalf("CLI improve list missing proposal %s: %q", prop.ID, listCLI)
		}

		runsRes, invokeErr := rig.Registry.Invoke(t.Context(), selfimprove.OpRuns, &operation.Call{
			Caller: caller,
			Input:  json.RawMessage(`{"limit":10}`),
		})
		if invokeErr != nil {
			t.Fatalf("Invoke(improve.runs) populated failed: %v", invokeErr)
		}
		var runsPayload struct {
			Rows []struct {
				ID      string `json:"id"`
				Outcome string `json:"outcome"`
			} `json:"rows"`
		}
		if err := json.Unmarshal(runsRes.Data, &runsPayload); err != nil {
			t.Fatalf("unmarshal improve.runs rows: %v (%s)", err, string(runsRes.Data))
		}
		if len(runsPayload.Rows) != 1 || runsPayload.Rows[0].ID != cycle.ID || runsPayload.Rows[0].Outcome != "proposed" {
			t.Fatalf("unexpected improve.runs rows: %+v", runsPayload.Rows)
		}
		runsCLI := runSelfImproveCLI(t, rig.Registry, "improve", "runs", "--limit", "10")
		if !strings.Contains(runsCLI, cycle.ID) || !strings.Contains(runsCLI, "propose") {
			t.Fatalf("CLI improve runs missing cycle %s: %q", cycle.ID, runsCLI)
		}
	})
}
