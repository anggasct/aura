package child_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/child"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type recordedCanceller struct {
	cancelled []string
	err       error
}

func (c *recordedCanceller) CancelRun(_ context.Context, durableKey string) error {
	c.cancelled = append(c.cancelled, durableKey)
	if c.err != nil {
		return c.err
	}
	return nil
}

type childOpsRig struct {
	*operationtest.Rig
	store     *child.SQLiteStore
	canceller *recordedCanceller
	now       time.Time
}

func newChildOpsRig(t *testing.T) *childOpsRig {
	t.Helper()
	db := operationtest.OpenDatabase(t, child.Schema())
	store, err := child.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	registry, err := child.NewStoreRegistry(store, turnstore.NewSessionService(db))
	if err != nil {
		t.Fatalf("NewStoreRegistry: %v", err)
	}
	canceller := &recordedCanceller{}
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	holder := &childOpsRig{store: store, canceller: canceller, now: now}
	ops, err := child.NewOperations(&child.OperationDeps{
		Store:    store,
		Registry: registry,
		Runs:     canceller,
		Now:      func() time.Time { return holder.now },
	})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	holder.Rig = operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{child.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})
	return holder
}

func (r *childOpsRig) seedRun(t *testing.T, id, state string, deadline time.Time) {
	t.Helper()
	childSession := "sess-" + id
	for _, sessID := range []string{"sess-parent", childSession} {
		if _, err := r.DB.ExecContext(t.Context(), `INSERT OR IGNORE INTO session (id, owner_id, metadata_json, created_at, updated_at) VALUES (?, ?, '{}', '2026-11-29T12:00:00Z', '2026-11-29T12:00:00Z')`, sessID, operationtest.OwnerID); err != nil {
			t.Fatalf("seed session %s: %v", sessID, err)
		}
	}
	if err := r.store.InsertRun(t.Context(), &child.Run{
		ID:               id,
		IdempotencyKey:   "key-" + id,
		ParentSessionID:  "sess-parent",
		ParentTurnID:     "turn-1",
		ParentInvocation: "inv-1",
		ChildSessionID:   childSession,
		DurableKey:       child.DurableChildKey(id),
		ContextDigest:    "digest-1",
		GrantsJSON:       `[{"capability":"search"}]`,
		BudgetJSON:       `{"max_tokens":1000}`,
		State:            state,
		Deadline:         deadline,
		CreatedAt:        r.now,
		UpdatedAt:        r.now,
	}); err != nil {
		t.Fatalf("InsertRun: %v", err)
	}
	if err := r.store.SetResult(t.Context(), id, &child.StoredResult{
		Status:        "completed",
		Output:        "secret task output must never show",
		ArtifactsJSON: `[]`,
		TokensUsed:    12,
		CostMicros:    34,
		CompletedAt:   r.now.Add(time.Minute),
		Provenance:    "child=" + id,
		ChildID:       id,
		SessionID:     childSession,
		ContextDigest: "digest-1",
		DurableKey:    child.DurableChildKey(id),
		SourceRange:   "inv-1",
		Model:         "child-default",
		PromptVersion: "v1",
		Trust:         "derived_untrusted",
	}, r.now.Add(time.Minute)); err != nil {
		t.Fatalf("SetResult: %v", err)
	}
}

func TestChildrenOperationsParity(t *testing.T) {
	t.Run("list and show parity across CLI, chat, and agent", func(t *testing.T) {
		rig := newChildOpsRig(t)
		rig.seedRun(t, "ch-1", child.StatusQueued, rig.now.Add(time.Hour))

		cliList, err := rig.Registry.Invoke(t.Context(), "children.list", &operation.Call{
			Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner},
			Input:  json.RawMessage(`{}`),
		})
		if err != nil {
			t.Fatalf("CLI list: %v", err)
		}
		chatList, err := rig.Registry.Invoke(t.Context(), "children.list", &operation.Call{
			Caller: operation.Caller{Surface: operation.SurfaceChat, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner, Direct: true},
			Input:  json.RawMessage(`{}`),
		})
		if err != nil {
			t.Fatalf("chat list: %v", err)
		}
		agentList := rig.Execute(t.Context(), operationtest.RequestFor("aura_children_list", json.RawMessage(`{}`), "cl-1"))
		if agentList.Class != toolbroker.ResultOK {
			t.Fatalf("agent list: %+v", agentList)
		}
		if string(cliList.Data) != string(chatList.Data) || string(cliList.Data) != agentList.Output {
			t.Fatalf("list parity mismatch:\ncli=%s\nchat=%s\nagent=%s", cliList.Data, chatList.Data, agentList.Output)
		}

		cliShow, err := rig.Registry.Invoke(t.Context(), "children.show", &operation.Call{
			Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner},
			Input:  json.RawMessage(`{"id":"ch-1"}`),
		})
		if err != nil {
			t.Fatalf("CLI show: %v", err)
		}
		chatShow, err := rig.Registry.Invoke(t.Context(), "children.show", &operation.Call{
			Caller: operation.Caller{Surface: operation.SurfaceChat, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner, Direct: true},
			Input:  json.RawMessage(`{"id":"ch-1"}`),
		})
		if err != nil {
			t.Fatalf("chat show: %v", err)
		}
		agentShow := rig.Execute(t.Context(), operationtest.RequestFor("aura_children_show", json.RawMessage(`{"id":"ch-1"}`), "cs-1"))
		if agentShow.Class != toolbroker.ResultOK {
			t.Fatalf("agent show: %+v", agentShow)
		}
		if string(cliShow.Data) != string(chatShow.Data) || string(cliShow.Data) != agentShow.Output {
			t.Fatalf("show parity mismatch:\ncli=%s\nchat=%s\nagent=%s", cliShow.Data, chatShow.Data, agentShow.Output)
		}
		if strings.Contains(string(cliShow.Data), "secret task output") {
			t.Errorf("children.show leaked output text: %s", cliShow.Data)
		}
	})

	t.Run("cancel parity across CLI, chat, and agent", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			run  func(t *testing.T, rig *childOpsRig) string
		}{
			{"cli", func(t *testing.T, rig *childOpsRig) string {
				res, err := rig.Registry.Invoke(t.Context(), "children.cancel", &operation.Call{
					Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner},
					Input:  json.RawMessage(`{"id":"ch-1"}`),
				})
				if err != nil {
					t.Fatalf("CLI cancel: %v", err)
				}
				return string(res.Data)
			}},
			{"chat", func(t *testing.T, rig *childOpsRig) string {
				res, err := rig.Registry.Invoke(t.Context(), "children.cancel", &operation.Call{
					Caller: operation.Caller{Surface: operation.SurfaceChat, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner, Direct: true},
					Input:  json.RawMessage(`{"id":"ch-1"}`),
				})
				if err != nil {
					t.Fatalf("chat cancel: %v", err)
				}
				return string(res.Data)
			}},
			{"agent", func(t *testing.T, rig *childOpsRig) string {
				req := operationtest.RequestFor("aura_children_cancel", json.RawMessage(`{"id":"ch-1"}`), "cc-1")
				req.ContentTaintTracked = true
				out := rig.Execute(t.Context(), req)
				if out.Class != toolbroker.ResultOK {
					t.Fatalf("agent cancel: %+v", out)
				}
				return out.Output
			}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rig := newChildOpsRig(t)
				rig.seedRun(t, "ch-1", child.StatusQueued, rig.now.Add(time.Hour))

				got := tc.run(t, rig)
				if got != `{"id":"ch-1","state":"cancelled"}` {
					t.Fatalf("cancel result = %s, want cancelled", got)
				}
				run, found, err := rig.store.GetRun(t.Context(), "ch-1")
				if err != nil || !found || run.State != child.StatusCancelled {
					t.Fatalf("stored run = %+v, %v, %v", run, found, err)
				}
				if len(rig.canceller.cancelled) != 1 || rig.canceller.cancelled[0] != child.DurableChildKey("ch-1") {
					t.Errorf("cancelled keys = %v", rig.canceller.cancelled)
				}
			})
		}
	})

	t.Run("missing child prints error code once", func(t *testing.T) {
		rig := newChildOpsRig(t)
		for _, id := range []string{"children.show", "children.cancel"} {
			_, err := rig.Registry.Invoke(t.Context(), id, &operation.Call{
				Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner},
				Input:  json.RawMessage(`{"id":"missing"}`),
			})
			if err == nil || strings.Count(err.Error(), string(child.ErrorCodeChildNotFound)) != 1 {
				t.Errorf("%s missing err = %v, want single %s", id, err, child.ErrorCodeChildNotFound)
			}
		}
	})
}

func TestChildrenOperationsWriteOnlyInsideCommit(t *testing.T) {
	rig := newChildOpsRig(t)
	rig.seedRun(t, "ch-commit", child.StatusQueued, rig.now.Add(time.Hour))

	operationtest.RequireWritesOnlyInCommit(t, &operationtest.WriteProbe{
		Registry: rig.Registry,
		DB:       rig.DB,
		ID:       "children.cancel",
		Input:    json.RawMessage(`{"id":"ch-commit"}`),
		Outside: func() string {
			return fmt.Sprintf("cancelled=%v", rig.canceller.cancelled)
		},
	})
}

func TestChildrenCancelDurableFailureLeavesStateUnchanged(t *testing.T) {
	rig := newChildOpsRig(t)
	rig.seedRun(t, "ch-fail", child.StatusRunning, rig.now.Add(time.Hour))
	rig.canceller.err = child.Errorf(child.ErrorCodeChildUnavailable, "durable backend unreachable")

	_, err := rig.Registry.Invoke(t.Context(), "children.cancel", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner},
		Input:  json.RawMessage(`{"id":"ch-fail"}`),
	})
	if err == nil {
		t.Fatal("children.cancel succeeded when durable cancel failed")
	}
	run, found, getErr := rig.store.GetRun(t.Context(), "ch-fail")
	if getErr != nil || !found {
		t.Fatalf("GetRun: %+v, %v, %v", run, found, getErr)
	}
	if run.State != child.StatusRunning {
		t.Fatalf("state after durable cancel failure = %q, want %q", run.State, child.StatusRunning)
	}

	rig.canceller.err = nil
	res, err := rig.Registry.Invoke(t.Context(), "children.cancel", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner},
		Input:  json.RawMessage(`{"id":"ch-fail"}`),
	})
	if err != nil {
		t.Fatalf("retry children.cancel: %v", err)
	}
	if string(res.Data) != `{"id":"ch-fail","state":"cancelled"}` {
		t.Fatalf("retry result = %s, want cancelled", res.Data)
	}
	if err := rig.store.SetState(t.Context(), "ch-fail", child.StatusSucceeded, rig.now.Add(2*time.Minute)); err != nil {
		t.Fatalf("late SetState after cancel: %v", err)
	}
	after, found, getErr := rig.store.GetRun(t.Context(), "ch-fail")
	if getErr != nil || !found || after.State != child.StatusCancelled {
		t.Fatalf("state after late settle = %+v (%v, %v), want %q", after, found, getErr, child.StatusCancelled)
	}
}

func TestCancelledChildIgnoresLateSetResult(t *testing.T) {
	rig := newChildOpsRig(t)
	id := "ch-late-result"
	childSession := "sess-" + id
	for _, sessID := range []string{"sess-parent", childSession} {
		if _, err := rig.DB.ExecContext(t.Context(), `INSERT OR IGNORE INTO session (id, owner_id, metadata_json, created_at, updated_at) VALUES (?, ?, '{}', '2026-11-29T12:00:00Z', '2026-11-29T12:00:00Z')`, sessID, operationtest.OwnerID); err != nil {
			t.Fatalf("seed session %s: %v", sessID, err)
		}
	}
	if err := rig.store.InsertRun(t.Context(), &child.Run{
		ID:               id,
		IdempotencyKey:   "key-" + id,
		ParentSessionID:  "sess-parent",
		ParentTurnID:     "turn-1",
		ParentInvocation: "inv-1",
		ChildSessionID:   childSession,
		DurableKey:       child.DurableChildKey(id),
		ContextDigest:    "digest-1",
		GrantsJSON:       `[{"capability":"search"}]`,
		BudgetJSON:       `{"max_tokens":1000}`,
		State:            child.StatusRunning,
		Deadline:         rig.now.Add(time.Hour),
		CreatedAt:        rig.now,
		UpdatedAt:        rig.now,
	}); err != nil {
		t.Fatalf("InsertRun: %v", err)
	}

	cancelRes, err := rig.Registry.Invoke(t.Context(), "children.cancel", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner},
		Input:  json.RawMessage(`{"id":"` + id + `"}`),
	})
	if err != nil {
		t.Fatalf("children.cancel: %v", err)
	}
	if string(cancelRes.Data) != `{"id":"`+id+`","state":"cancelled"}` {
		t.Fatalf("cancel result = %s, want cancelled", cancelRes.Data)
	}

	if err := rig.store.SetResult(t.Context(), id, &child.StoredResult{
		Status:      "completed",
		Output:      "late output must not persist",
		TokensUsed:  50,
		CostMicros:  100,
		CompletedAt: rig.now.Add(time.Minute),
		Provenance:  "child=" + id,
		Model:       "child-default",
		Trust:       "derived_untrusted",
	}, rig.now.Add(time.Minute)); err != nil {
		t.Fatalf("late SetResult: %v", err)
	}
	if err := rig.store.SetState(t.Context(), id, child.StatusSucceeded, rig.now.Add(time.Minute)); err != nil {
		t.Fatalf("late SetState: %v", err)
	}

	stored, found, err := rig.store.GetRun(t.Context(), id)
	if err != nil || !found {
		t.Fatalf("GetRun: %+v, %v, %v", stored, found, err)
	}
	if stored.State != child.StatusCancelled || stored.ResultStatus != "" || stored.ResultOutput != "" || stored.TokensUsed != 0 {
		t.Fatalf("stored run after late settle = %+v, want cancelled with empty result", stored)
	}

	showRes, err := rig.Registry.Invoke(t.Context(), "children.show", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner},
		Input:  json.RawMessage(`{"id":"` + id + `"}`),
	})
	if err != nil {
		t.Fatalf("children.show: %v", err)
	}
	var shown struct {
		State             string `json:"state"`
		ResultStatus      string `json:"result_status"`
		ResultCompletedAt string `json:"result_completed_at"`
		ResultProvenance  string `json:"result_provenance"`
	}
	if err := json.Unmarshal(showRes.Data, &shown); err != nil {
		t.Fatalf("unmarshal show: %v", err)
	}
	if shown.State != child.StatusCancelled || shown.ResultStatus != child.StatusCancelled || shown.ResultCompletedAt != "" || shown.ResultProvenance != "" {
		t.Fatalf("children.show = %+v, want cancelled with no completed result metadata", shown)
	}
}

func TestCancelledChildClearsDanglingResultFromInterruptedSettle(t *testing.T) {
	rig := newChildOpsRig(t)
	id := "ch-dangling"
	childSession := "sess-" + id
	for _, sessID := range []string{"sess-parent", childSession} {
		if _, err := rig.DB.ExecContext(t.Context(), `INSERT OR IGNORE INTO session (id, owner_id, metadata_json, created_at, updated_at) VALUES (?, ?, '{}', '2026-11-29T12:00:00Z', '2026-11-29T12:00:00Z')`, sessID, operationtest.OwnerID); err != nil {
			t.Fatalf("seed session %s: %v", sessID, err)
		}
	}
	if err := rig.store.InsertRun(t.Context(), &child.Run{
		ID:               id,
		IdempotencyKey:   "key-" + id,
		ParentSessionID:  "sess-parent",
		ParentTurnID:     "turn-1",
		ParentInvocation: "inv-1",
		ChildSessionID:   childSession,
		DurableKey:       child.DurableChildKey(id),
		ContextDigest:    "digest-1",
		GrantsJSON:       `[{"capability":"search"}]`,
		BudgetJSON:       `{"max_tokens":1000}`,
		State:            child.StatusRunning,
		Deadline:         rig.now.Add(time.Hour),
		CreatedAt:        rig.now,
		UpdatedAt:        rig.now,
	}); err != nil {
		t.Fatalf("InsertRun: %v", err)
	}
	if err := rig.store.SetResult(t.Context(), id, &child.StoredResult{
		Status:      "completed",
		Output:      "dangling output",
		TokensUsed:  42,
		CostMicros:  99,
		CompletedAt: rig.now.Add(time.Minute),
		Provenance:  "child=" + id,
		Model:       "child-default",
		Trust:       "derived_untrusted",
	}, rig.now.Add(time.Minute)); err != nil {
		t.Fatalf("SetResult before cancel: %v", err)
	}
	if _, err := rig.Registry.Invoke(t.Context(), "children.cancel", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner},
		Input:  json.RawMessage(`{"id":"` + id + `"}`),
	}); err != nil {
		t.Fatalf("children.cancel: %v", err)
	}
	stored, found, err := rig.store.GetRun(t.Context(), id)
	if err != nil || !found {
		t.Fatalf("GetRun: %+v, %v, %v", stored, found, err)
	}
	if stored.State != child.StatusCancelled || stored.ResultStatus != "" || stored.ResultOutput != "" || stored.TokensUsed != 42 || stored.CostMicros != 99 {
		t.Fatalf("stored run after cancel = %+v, want cancelled with cleared result and preserved usage", stored)
	}
	showRes, err := rig.Registry.Invoke(t.Context(), "children.show", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner},
		Input:  json.RawMessage(`{"id":"` + id + `"}`),
	})
	if err != nil {
		t.Fatalf("children.show: %v", err)
	}
	var shown struct {
		State             string `json:"state"`
		ResultStatus      string `json:"result_status"`
		ResultCompletedAt string `json:"result_completed_at"`
		ResultProvenance  string `json:"result_provenance"`
	}
	if err := json.Unmarshal(showRes.Data, &shown); err != nil {
		t.Fatalf("unmarshal show: %v", err)
	}
	if shown.State != child.StatusCancelled || shown.ResultStatus != child.StatusCancelled || shown.ResultCompletedAt != "" || shown.ResultProvenance != "" {
		t.Fatalf("children.show = %+v, want cancelled with no completed result metadata", shown)
	}
}
