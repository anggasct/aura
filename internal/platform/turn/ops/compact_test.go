package turnops

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type recordingCompactor struct {
	lastReq CompactRequest
	report  *CompactReport
	err     error
}

func (r *recordingCompactor) CompactSession(_ context.Context, req CompactRequest) (*CompactReport, error) {
	r.lastReq = req
	if r.err != nil {
		return nil, r.err
	}
	rep := *r.report
	if rep.SessionID == "" {
		rep.SessionID = req.SessionID
	}
	return &rep, nil
}

func TestCompactOperationCLIChatAgentAndOwnership(t *testing.T) {
	db := openOpsTestDB(t)
	seedOpsSession(t, db, "sess-owned", principal.OwnerID)
	seedOpsSession(t, db, "sess-owned-2", principal.OwnerID)
	seedOpsSession(t, db, "sess-other", "other-owner")

	compactor := &recordingCompactor{
		report: &CompactReport{
			Compacted:              true,
			BeforeTokens:           2400,
			AfterTokens:            650,
			SummariesWritten:       1,
			CoveredThroughSequence: 10,
			Degraded:               false,
			Reason:                 "compacted",
		},
	}
	ops := NewOperations(&OperationDeps{
		DB:        db,
		Compactor: compactor,
	})
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding {
			return ops.Bindings()
		},
	})
	reg := rig.Registry

	t.Run("CLI explicit session and keep_recent_turns", func(t *testing.T) {
		res, err := reg.Invoke(t.Context(), OperationCompact, &operation.Call{
			Caller: operation.Caller{
				Surface:     operation.SurfaceCLI,
				PrincipalID: principal.OwnerID,
				Class:       principal.ClassOwner,
			},
			Input: json.RawMessage(`{"session":"sess-owned","keep_recent_turns":3}`),
		})
		if err != nil {
			t.Fatalf("Invoke CLI: %v", err)
		}
		var out CompactReport
		if err := json.Unmarshal(res.Data, &out); err != nil {
			t.Fatalf("unmarshal report: %v", err)
		}
		if out.SessionID != "sess-owned" || !out.Compacted || out.SummariesWritten != 1 || out.CoveredThroughSequence != 10 {
			t.Fatalf("unexpected report: %+v", out)
		}
		if compactor.lastReq.SessionID != "sess-owned" || compactor.lastReq.KeepRecentTurns != 3 || compactor.lastReq.ExcludeTurnID != "" {
			t.Fatalf("unexpected compactor request: %+v", compactor.lastReq)
		}
	})

	t.Run("chat defaults to active session", func(t *testing.T) {
		res, err := reg.Invoke(t.Context(), OperationCompact, &operation.Call{
			Caller: operation.Caller{
				Surface:     operation.SurfaceChat,
				PrincipalID: principal.OwnerID,
				Class:       principal.ClassOwner,
				SessionID:   "sess-owned",
				Direct:      true,
			},
			Input: json.RawMessage(`{}`),
		})
		if err != nil {
			t.Fatalf("Invoke chat: %v", err)
		}
		var out CompactReport
		if err := json.Unmarshal(res.Data, &out); err != nil {
			t.Fatalf("unmarshal report: %v", err)
		}
		if out.SessionID != "sess-owned" || !out.Compacted {
			t.Fatalf("unexpected report: %+v", out)
		}
	})

	t.Run("chat explicit same-owner different session", func(t *testing.T) {
		res, err := reg.Invoke(t.Context(), OperationCompact, &operation.Call{
			Caller: operation.Caller{
				Surface:     operation.SurfaceChat,
				PrincipalID: principal.OwnerID,
				Class:       principal.ClassOwner,
				SessionID:   "sess-owned",
				Direct:      true,
			},
			Input: json.RawMessage(`{"session":"sess-owned-2","keep_recent_turns":2}`),
		})
		if err != nil {
			t.Fatalf("Invoke chat explicit session: %v", err)
		}
		var out CompactReport
		if err := json.Unmarshal(res.Data, &out); err != nil {
			t.Fatalf("unmarshal report: %v", err)
		}
		if out.SessionID != "sess-owned-2" || !out.Compacted {
			t.Fatalf("unexpected report: %+v", out)
		}
		if compactor.lastReq.SessionID != "sess-owned-2" || compactor.lastReq.KeepRecentTurns != 2 {
			t.Fatalf("unexpected compactor request: %+v", compactor.lastReq)
		}
	})

	t.Run("agent excludes active turn id", func(t *testing.T) {
		req := operationtest.RequestFor(operation.ToolName(OperationCompact), json.RawMessage(`{}`), "agent-compact-1")
		req.SessionID = "sess-owned"
		req.TurnID = "turn-active-99"
		req.PrincipalID = principal.OwnerID
		out := rig.Execute(t.Context(), req)
		if out.Err != nil || out.Class != toolbroker.ResultOK {
			t.Fatalf("broker execute agent: class=%s err=%v output=%s", out.Class, out.Err, out.Output)
		}
		if compactor.lastReq.ExcludeTurnID != "turn-active-99" {
			t.Fatalf("ExcludeTurnID = %q, want turn-active-99", compactor.lastReq.ExcludeTurnID)
		}
	})

	t.Run("agent same-owner cross-session compact denied", func(t *testing.T) {
		req := operationtest.RequestFor(operation.ToolName(OperationCompact), json.RawMessage(`{"session":"sess-owned-2"}`), "agent-compact-cross-session")
		req.SessionID = "sess-owned"
		req.TurnID = "turn-active-99"
		req.PrincipalID = principal.OwnerID
		out := rig.Execute(t.Context(), req)
		if out.Class != toolbroker.ResultPolicyDenied && !fault.HasCode(out.Err, operation.ErrorCodePolicyDenied) {
			t.Fatalf("cross-session agent compact: class=%s err=%v output=%s, want policy_denied", out.Class, out.Err, out.Output)
		}
	})

	t.Run("nil db fails closed", func(t *testing.T) {
		noDBOps := NewOperations(&OperationDeps{Compactor: compactor})
		noDBRig := operationtest.NewRig(t, &operationtest.Options{
			DB:       db,
			Catalogs: []operation.Catalog{Catalog()},
			Bindings: func(*operationtest.Stubs) []operation.Binding {
				return noDBOps.Bindings()
			},
		})
		_, err := noDBRig.Registry.Invoke(t.Context(), OperationCompact, &operation.Call{
			Caller: operation.Caller{
				Surface:     operation.SurfaceCLI,
				PrincipalID: principal.OwnerID,
				Class:       principal.ClassOwner,
			},
			Input: json.RawMessage(`{"session":"sess-owned"}`),
		})
		if !fault.HasCode(err, operation.ErrorCodePolicyDenied) {
			t.Fatalf("nil db err = %v, want %s", err, operation.ErrorCodePolicyDenied)
		}
	})

	t.Run("CLI without session returns input_invalid", func(t *testing.T) {
		_, err := reg.Invoke(t.Context(), OperationCompact, &operation.Call{
			Caller: operation.Caller{
				Surface:     operation.SurfaceCLI,
				PrincipalID: principal.OwnerID,
				Class:       principal.ClassOwner,
			},
			Input: json.RawMessage(`{}`),
		})
		if !fault.HasCode(err, operation.ErrorCodeInputInvalid) {
			t.Fatalf("err = %v, want %s", err, operation.ErrorCodeInputInvalid)
		}
	})

	t.Run("cross-owner compact denied", func(t *testing.T) {
		_, err := reg.Invoke(t.Context(), OperationCompact, &operation.Call{
			Caller: operation.Caller{
				Surface:     operation.SurfaceChat,
				PrincipalID: principal.OwnerID,
				Class:       principal.ClassOwner,
				SessionID:   "sess-owned",
				Direct:      true,
			},
			Input: json.RawMessage(`{"session":"sess-other"}`),
		})
		if !fault.HasCode(err, operation.ErrorCodePolicyDenied) {
			t.Fatalf("err = %v, want %s", err, operation.ErrorCodePolicyDenied)
		}
	})

	t.Run("missing session returns session_not_found", func(t *testing.T) {
		_, err := reg.Invoke(t.Context(), OperationCompact, &operation.Call{
			Caller: operation.Caller{
				Surface:     operation.SurfaceCLI,
				PrincipalID: principal.OwnerID,
				Class:       principal.ClassOwner,
			},
			Input: json.RawMessage(`{"session":"sess-missing"}`),
		})
		if !fault.HasCode(err, turnstore.ErrorCodeSessionNotFound) {
			t.Fatalf("err = %v, want %s", err, turnstore.ErrorCodeSessionNotFound)
		}
	})

	t.Run("nil compactor returns compaction_disabled cleanly", func(t *testing.T) {
		disabledOps := NewOperations(&OperationDeps{DB: db})
		disabledRig := operationtest.NewRig(t, &operationtest.Options{
			DB:       db,
			Catalogs: []operation.Catalog{Catalog()},
			Bindings: func(*operationtest.Stubs) []operation.Binding {
				return disabledOps.Bindings()
			},
		})
		res, err := disabledRig.Registry.Invoke(t.Context(), OperationCompact, &operation.Call{
			Caller: operation.Caller{
				Surface:     operation.SurfaceCLI,
				PrincipalID: principal.OwnerID,
				Class:       principal.ClassOwner,
			},
			Input: json.RawMessage(`{"session":"sess-owned"}`),
		})
		if err != nil {
			t.Fatalf("Invoke disabled: %v", err)
		}
		var out CompactReport
		if err := json.Unmarshal(res.Data, &out); err != nil {
			t.Fatalf("unmarshal report: %v", err)
		}
		if out.Compacted || out.Reason != "compaction_disabled" || out.SessionID != "sess-owned" {
			t.Fatalf("unexpected disabled report: %+v", out)
		}
	})
}
