package delegation_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/anggasct/aura/internal/platform/delegation"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
)

func runCLIWithRegistry(t *testing.T, catalog operation.Catalog, reg *operation.Registry, args ...string) string {
	t.Helper()
	open := func(_ *cobra.Command, _ *operation.Descriptor, run func(context.Context, operation.Invoker) error) error {
		return run(t.Context(), reg)
	}
	cmds, err := operation.Commands([]operation.Catalog{catalog}, open)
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

func assertRowsEnvelope(t *testing.T, data json.RawMessage) []json.RawMessage {
	t.Helper()
	var env map[string]json.RawMessage
	if err := json.Unmarshal(data, &env); err != nil {
		t.Fatalf("result is not a JSON object (%s): %v", string(data), err)
	}
	rawRows, ok := env["rows"]
	if !ok {
		t.Fatalf("result missing rows key: %s", string(data))
	}
	if string(bytes.TrimSpace(rawRows)) == "null" {
		t.Fatalf("rows must be a JSON array, got null: %s", string(data))
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(rawRows, &rows); err != nil {
		t.Fatalf("rows is not a JSON array (%s): %v", string(rawRows), err)
	}
	return rows
}

func TestDelegationListOperationsThroughRegistry(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	db := operationtest.OpenDatabase(t, delegation.Schema())
	store, err := delegation.NewStore(&delegation.StoreOptions{
		DB:     db,
		Config: delegation.Default(),
		Clock:  func() time.Time { return now },
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{delegation.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return store.Bindings() },
	})
	caller := operation.Caller{
		Surface:     operation.SurfaceChat,
		PrincipalID: principal.OwnerID,
		Class:       principal.ClassOwner,
		Direct:      true,
	}

	t.Run("empty grants and receipts return rows array and render table", func(t *testing.T) {
		for _, tc := range []struct {
			opID       string
			cliArgs    []string
			wantHeader string
		}{
			{opID: delegation.OperationGrantsList, cliArgs: []string{"delegation", "grants-list"}, wantHeader: "ID\tACTOR_ID"},
			{opID: delegation.OperationReceiptsList, cliArgs: []string{"delegation", "receipts-list"}, wantHeader: "ID\tEFFECT_INTENT_ID"},
		} {
			t.Run(tc.opID, func(t *testing.T) {
				res, invokeErr := rig.Registry.Invoke(t.Context(), tc.opID, &operation.Call{
					Caller: caller,
					Input:  json.RawMessage(`{}`),
				})
				if invokeErr != nil {
					t.Fatalf("Invoke(%s) empty failed: %v", tc.opID, invokeErr)
				}
				rows := assertRowsEnvelope(t, res.Data)
				if len(rows) != 0 {
					t.Fatalf("%s empty rows len = %d, want 0", tc.opID, len(rows))
				}
				rendered := runCLIWithRegistry(t, delegation.Catalog(), rig.Registry, tc.cliArgs...)
				if !strings.Contains(rendered, tc.wantHeader) {
					t.Fatalf("CLI %v rendered %q, want header %q", tc.cliArgs, rendered, tc.wantHeader)
				}
			})
		}
	})

	grant, err := store.IssueGrant(t.Context(), &delegation.IssueGrantRequest{
		OwnerID:  principal.OwnerID,
		ActorID:  "agent:researcher",
		Audience: "https://mcp.example.test",
		Scopes:   []string{"mcp:read"},
		TaskID:   "task-list-check",
		TTL:      15 * time.Minute,
	})
	if err != nil {
		t.Fatalf("IssueGrant: %v", err)
	}
	receipt, err := store.EmitReceiptForSettlement(t.Context(), principal.OwnerID, "intent-list-1", "sha256:abc", "ok", now)
	if err != nil {
		t.Fatalf("EmitReceiptForSettlement: %v", err)
	}

	t.Run("non-empty grants and receipts return populated rows and render table", func(t *testing.T) {
		grantsRes, invokeErr := rig.Registry.Invoke(t.Context(), delegation.OperationGrantsList, &operation.Call{
			Caller: caller,
			Input:  json.RawMessage(`{}`),
		})
		if invokeErr != nil {
			t.Fatalf("Invoke(delegation.grants-list) failed: %v", invokeErr)
		}
		grantRows := assertRowsEnvelope(t, grantsRes.Data)
		if len(grantRows) != 1 || !strings.Contains(string(grantRows[0]), grant.ID) {
			t.Fatalf("unexpected grant rows: %s", string(grantsRes.Data))
		}
		grantsCLI := runCLIWithRegistry(t, delegation.Catalog(), rig.Registry, "delegation", "grants-list")
		if !strings.Contains(grantsCLI, grant.ID) || !strings.Contains(grantsCLI, "agent:researcher") {
			t.Fatalf("CLI grants-list output missing grant %s: %q", grant.ID, grantsCLI)
		}

		receiptsRes, invokeErr := rig.Registry.Invoke(t.Context(), delegation.OperationReceiptsList, &operation.Call{
			Caller: caller,
			Input:  json.RawMessage(`{}`),
		})
		if invokeErr != nil {
			t.Fatalf("Invoke(delegation.receipts-list) failed: %v", invokeErr)
		}
		receiptRows := assertRowsEnvelope(t, receiptsRes.Data)
		if len(receiptRows) != 1 || !strings.Contains(string(receiptRows[0]), receipt.ID) {
			t.Fatalf("unexpected receipt rows: %s", string(receiptsRes.Data))
		}
		receiptsCLI := runCLIWithRegistry(t, delegation.Catalog(), rig.Registry, "delegation", "receipts-list")
		if !strings.Contains(receiptsCLI, receipt.ID) || !strings.Contains(receiptsCLI, "intent-list-1") {
			t.Fatalf("CLI receipts-list output missing receipt %s: %q", receipt.ID, receiptsCLI)
		}
	})
}

func TestDelegationGrantIssueAndRevokeThroughRegistry(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	db := operationtest.OpenDatabase(t, delegation.Schema())
	store, err := delegation.NewStore(&delegation.StoreOptions{
		DB:     db,
		Config: delegation.Default(),
		Clock:  func() time.Time { return now },
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{delegation.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return store.Bindings() },
	})
	caller := operation.Caller{
		Surface:     operation.SurfaceChat,
		PrincipalID: principal.OwnerID,
		Class:       principal.ClassOwner,
		Channel:     "app",
		Direct:      true,
	}

	t.Run("missing task_id and unknown max_uses fail validation", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			input string
		}{
			{
				name:  "missing_task_id",
				input: `{"actor_id":"agent:researcher","audience":"tool:read","scopes":["read"]}`,
			},
			{
				name:  "unknown_max_uses",
				input: `{"actor_id":"agent:researcher","audience":"tool:read","scopes":["read"],"task_id":"task-1","max_uses":5}`,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				if _, prevErr := rig.Registry.Preview(t.Context(), delegation.OperationGrantIssue, &operation.Call{
					Caller: caller,
					Input:  json.RawMessage(tc.input),
				}); !fault.HasCode(prevErr, operation.ErrorCodeInputInvalid) {
					t.Fatalf("Preview(%s) = %v, want operation input_invalid", tc.name, prevErr)
				}
			})
		}
	})

	t.Run("valid grant-issue and revoke commit through registry", func(t *testing.T) {
		input := json.RawMessage(`{
			"actor_id": "agent:researcher",
			"audience": "tool:read",
			"scopes": ["read"],
			"task_id": "task:research-1",
			"ttl": "15m"
		}`)
		preview, prevErr := rig.Registry.Preview(t.Context(), delegation.OperationGrantIssue, &operation.Call{
			Caller: caller,
			Input:  input,
		})
		if prevErr != nil {
			t.Fatalf("Preview(delegation.grant-issue): %v", prevErr)
		}
		res, invErr := rig.Registry.Invoke(t.Context(), delegation.OperationGrantIssue, &operation.Call{
			Caller:        caller,
			Input:         input,
			PreviewDigest: preview.Digest,
		})
		if invErr != nil {
			t.Fatalf("Invoke(delegation.grant-issue): %v", invErr)
		}
		var issued delegation.Grant
		if uErr := json.Unmarshal(res.Data, &issued); uErr != nil {
			t.Fatalf("unmarshal grant: %v", uErr)
		}
		if issued.ID == "" || issued.ActorID != "agent:researcher" || issued.Audience != "tool:read" || issued.TaskID != "task:research-1" {
			t.Fatalf("unexpected issued grant: %+v", issued)
		}

		revokeInput, mErr := json.Marshal(map[string]any{"grant_id": issued.ID})
		if mErr != nil {
			t.Fatalf("marshal revoke input: %v", mErr)
		}
		revRes, revErr := rig.Registry.Invoke(t.Context(), delegation.OperationRevoke, &operation.Call{
			Caller: caller,
			Input:  revokeInput,
		})
		if revErr != nil {
			t.Fatalf("Invoke(delegation.revoke): %v", revErr)
		}
		var revoked delegation.RevokeResult
		if uErr := json.Unmarshal(revRes.Data, &revoked); uErr != nil {
			t.Fatalf("unmarshal revoke result: %v", uErr)
		}
		if revoked.GrantID != issued.ID || len(revoked.RevokedGrantIDs) != 1 {
			t.Fatalf("unexpected revoke result: %+v", revoked)
		}
	})
}
