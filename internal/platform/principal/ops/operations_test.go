package principalops_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	principalops "github.com/anggasct/aura/internal/platform/principal/ops"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type fixedPersonas map[string]bool

func (p fixedPersonas) Exists(id string) bool { return p[id] }

func newPrincipalOpsRig(t *testing.T) (*operationtest.Rig, principal.PairingStore) {
	t.Helper()
	db := operationtest.OpenDatabase(t)
	turns := turnstore.NewTurnStore(db)
	pairings, err := principal.NewPairingStore(db, turns)
	if err != nil {
		t.Fatalf("NewPairingStore: %v", err)
	}
	owners, err := principal.NewResolver(nil)
	if err != nil {
		t.Fatalf("NewResolver: %v", err)
	}
	ops, err := principalops.NewOperations(&principalops.OperationDeps{
		DB:       db,
		Owners:   owners,
		Actions:  turnstore.NewOwnerActionRecorder(db),
		Personas: fixedPersonas{"main": true},
		Pairings: pairings,
		Erasers:  []principal.Eraser{principal.NewAccessEraser(db)},
		RekeyMoves: func(string) ([]principal.OwnerMove, error) {
			return []principal.OwnerMove{{From: "old-owner", To: principal.OwnerID}}, nil
		},
		Now: func() time.Time { return operationtest.Epoch },
	})
	if err != nil {
		t.Fatalf("principalops.NewOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: principalops.Catalogs(),
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})
	return rig, pairings
}

func TestPrincipalOpsAPIKeyGrantsPairingOwnerAndPrincipal(t *testing.T) {
	rig, pairings := newPrincipalOpsRig(t)
	cliCaller := operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: principal.OwnerID, Class: principal.ClassOwner}

	if _, err := rig.Registry.Invoke(t.Context(), "owner.whoami", &operation.Call{Caller: cliCaller, Input: json.RawMessage(`{}`)}); err != nil {
		t.Fatalf("owner.whoami: %v", err)
	}

	created, err := rig.Registry.Invoke(t.Context(), "apikey.create", &operation.Call{
		Caller: cliCaller,
		Input:  json.RawMessage(`{"persona":"main","class":"trusted","label":"dev"}`),
	})
	if err != nil {
		t.Fatalf("apikey.create: %v", err)
	}
	var keyOut struct {
		ID  string `json:"id"`
		Key string `json:"key"`
	}
	if err := json.Unmarshal(created.Data, &keyOut); err != nil {
		t.Fatalf("decode apikey.create: %v", err)
	}
	if keyOut.ID == "" || keyOut.Key == "" {
		t.Fatalf("apikey.create = %+v, want id and key", keyOut)
	}

	if _, err := rig.Registry.Invoke(t.Context(), "apikey.list", &operation.Call{Caller: cliCaller, Input: json.RawMessage(`{}`)}); err != nil {
		t.Fatalf("apikey.list: %v", err)
	}
	if _, err := rig.Registry.Invoke(t.Context(), "apikey.revoke", &operation.Call{Caller: cliCaller, Input: json.RawMessage(`{"key_id":"` + keyOut.ID + `"}`)}); err != nil {
		t.Fatalf("apikey.revoke: %v", err)
	}

	if _, err := rig.Registry.Invoke(t.Context(), "grants.list", &operation.Call{Caller: cliCaller, Input: json.RawMessage(`{}`)}); err != nil {
		t.Fatalf("grants.list: %v", err)
	}
	if _, err := rig.Registry.Invoke(t.Context(), "grants.revoke", &operation.Call{Caller: cliCaller, Input: json.RawMessage(`{"id":"missing"}`)}); !fault.HasCode(err, principal.ErrorCodeStandingGrantNotFound) {
		t.Fatalf("grants.revoke(missing) = %v, want %s", err, principal.ErrorCodeStandingGrantNotFound)
	}

	if _, err := pairings.Issue(t.Context(), &principal.PairingIssue{
		PrincipalID:   "discord:999",
		Account:       "office",
		CodeSHA256:    principal.PairingCodeDigest("ABCD1234"),
		Now:           operationtest.Epoch,
		TTL:           time.Hour,
		MaxPerAccount: 10,
	}); err != nil {
		t.Fatalf("pairings.Issue: %v", err)
	}
	if _, err := rig.Registry.Invoke(t.Context(), "pairing.list", &operation.Call{Caller: cliCaller, Input: json.RawMessage(`{}`)}); err != nil {
		t.Fatalf("pairing.list: %v", err)
	}
	if _, err := rig.Registry.Invoke(t.Context(), "pairing.approve", &operation.Call{Caller: cliCaller, Input: json.RawMessage(`{"channel":"discord","code":"ABCD1234"}`)}); err != nil {
		t.Fatalf("pairing.approve: %v", err)
	}
	if _, err := rig.Registry.Invoke(t.Context(), "principal.list", &operation.Call{Caller: cliCaller, Input: json.RawMessage(`{}`)}); err != nil {
		t.Fatalf("principal.list: %v", err)
	}
	if _, err := rig.Registry.Invoke(t.Context(), "principal.show", &operation.Call{Caller: cliCaller, Input: json.RawMessage(`{"id":"discord:999"}`)}); err != nil {
		t.Fatalf("principal.show: %v", err)
	}

	preview, err := rig.Registry.Preview(t.Context(), "principal.forget", &operation.Call{Caller: cliCaller, Input: json.RawMessage(`{"id":"discord:999"}`)})
	if err != nil {
		t.Fatalf("principal.forget preview: %v", err)
	}
	if preview.Empty || preview.Digest == "" {
		t.Fatalf("principal.forget preview = %+v, want non-empty with digest", preview)
	}
	if _, err := rig.Registry.Invoke(t.Context(), "principal.forget", &operation.Call{
		Caller:        cliCaller,
		Input:         json.RawMessage(`{"id":"discord:999"}`),
		PreviewDigest: "stale-digest",
	}); !fault.HasCode(err, operation.ErrorCodePreviewStale) {
		t.Fatalf("principal.forget(stale) = %v, want %s", err, operation.ErrorCodePreviewStale)
	}
	if _, err := rig.Registry.Invoke(t.Context(), "principal.forget", &operation.Call{
		Caller:        cliCaller,
		Input:         json.RawMessage(`{"id":"discord:999"}`),
		PreviewDigest: preview.Digest,
	}); err != nil {
		t.Fatalf("principal.forget(apply): %v", err)
	}
}

func TestPrincipalTransactionalOperationsWriteOnlyInsideCommit(t *testing.T) {
	t.Run("apikey.revoke", func(t *testing.T) {
		rig, _ := newPrincipalOpsRig(t)
		res, err := rig.Registry.Invoke(t.Context(), "apikey.create", &operation.Call{
			Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: principal.OwnerID, Class: principal.ClassOwner},
			Input:  json.RawMessage(`{"persona":"main","class":"trusted","label":"probe"}`),
		})
		if err != nil {
			t.Fatalf("apikey.create: %v", err)
		}
		var out struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(res.Data, &out); err != nil {
			t.Fatalf("decode: %v", err)
		}
		operationtest.RequireWritesOnlyInCommit(t, &operationtest.WriteProbe{
			Registry: rig.Registry,
			DB:       rig.DB,
			ID:       "apikey.revoke",
			Input:    json.RawMessage(`{"key_id":"` + out.ID + `"}`),
		})
	})

	t.Run("pairing.clear-pending", func(t *testing.T) {
		rig, _ := newPrincipalOpsRig(t)
		operationtest.RequireWritesOnlyInCommit(t, &operationtest.WriteProbe{
			Registry: rig.Registry,
			DB:       rig.DB,
			ID:       "pairing.clear-pending",
			Input:    json.RawMessage(`{}`),
		})
	})

	t.Run("principal.forget", func(t *testing.T) {
		rig, pairings := newPrincipalOpsRig(t)
		if _, err := pairings.Issue(t.Context(), &principal.PairingIssue{
			PrincipalID:   "discord:777",
			Account:       "office",
			CodeSHA256:    principal.PairingCodeDigest("WXYZ9999"),
			Now:           operationtest.Epoch,
			TTL:           time.Hour,
			MaxPerAccount: 10,
		}); err != nil {
			t.Fatalf("pairings.Issue: %v", err)
		}
		operationtest.RequireWritesOnlyInCommit(t, &operationtest.WriteProbe{
			Registry:  rig.Registry,
			DB:        rig.DB,
			ID:        "principal.forget",
			Input:     json.RawMessage(`{"id":"discord:777"}`),
			Previewed: true,
		})
	})
}
