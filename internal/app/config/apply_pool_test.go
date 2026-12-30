package config

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/secret"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

// A save that holds a connection while it reads a vault secret deadlocks once
// every other connection waits for the write lock, so one connection is enough
// to show it.
func TestApplyReadsVaultSecretsWithoutHoldingAConnection(t *testing.T) {
	ctx := t.Context()
	var (
		lookups   int
		lookupErr error
	)
	svc, _ := newVaultControlService(t, func(db *sql.DB) {
		lookups++
		lookupCtx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		var one int
		if err := db.QueryRowContext(lookupCtx, "SELECT 1").Scan(&one); err != nil {
			lookupErr = errors.Join(lookupErr, err)
		}
	})

	res, err := svc.Apply(ctx, nil, appchannel.ConfigApplyRequest{
		Patch:  map[string]any{"logging": map[string]any{"level": "debug"}},
		Reason: "one connection",
	})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if res.ActiveRevision != 1 {
		t.Fatalf("ActiveRevision = %d, want 1", res.ActiveRevision)
	}
	if lookups == 0 {
		t.Fatal("the save read no vault secret, so this test shows nothing")
	}
	if lookupErr != nil {
		t.Fatalf("vault lookup while saving: %v", lookupErr)
	}
}

func TestApplyRebasesOnARevisionCommittedWhileItPlanned(t *testing.T) {
	ctx := t.Context()
	var (
		store     *configcontrol.Store
		svc       *ControlService
		other     sync.Once
		commitErr error
	)
	svc, store = newVaultControlService(t, func(*sql.DB) {
		other.Do(func() {
			_, _, commitErr = store.CommitRevision(ctx, &configcontrol.CommitRequest{
				MeshScope:        configcontrol.MeshScopeGlobal,
				PatchJSON:        `{"logging":{"format":"json"}}`,
				SnapshotJSON:     `{"logging":{"format":"json"}}`,
				TierApplied:      1,
				Reason:           "another writer",
				ActorPrincipalID: "owner",
			})
		})
	})

	res, err := svc.Apply(ctx, nil, appchannel.ConfigApplyRequest{
		Patch:  map[string]any{"logging": map[string]any{"level": "debug"}},
		Reason: "planned twice",
	})
	if commitErr != nil {
		t.Fatalf("the other writer: %v", commitErr)
	}
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if res.ActiveRevision != 2 || !res.AutoRebased {
		t.Fatalf("ActiveRevision = %d, AutoRebased = %t; want 2, true", res.ActiveRevision, res.AutoRebased)
	}
}

// newVaultControlService serves a configuration whose saves read a vault secret,
// over a pool of one connection. onLookup runs at each read.
func newVaultControlService(t *testing.T, onLookup func(*sql.DB)) (*ControlService, *configcontrol.Store) {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	baseYAML := `version: 1
models:
  providers:
    p1:
      protocol: openai_chat_compat
      base_url: https://p1.example/v1
      auth_scheme: bearer
      api_key_ref: vault://provider_key
      session_behavior: none
agents:
  definitions:
    - id: kuma
      description: Casual assistant
      soul_file: kuma.md
`
	if err := os.WriteFile(cfgPath, []byte(baseYAML), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "kuma.md"), []byte("You are Kuma.\n"), 0o600); err != nil {
		t.Fatalf("write soul file: %v", err)
	}
	dbPath := filepath.Join(dir, "aura.db")
	sqlitetest.Seed(t, dbPath, durablesqlite.Schema(), appdevice.Schema(), configcontrol.Schema())
	db, err := dbsqlite.Open(ctx, dbPath, dbsqlite.Options{MaxOpenConnections: 1})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	t.Cleanup(secret.RegisterVaultResolver(func(string) (string, error) {
		onLookup(db)
		return "provider-key-value", nil
	}))

	store, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
	if err != nil {
		t.Fatalf("configcontrol.NewStore: %v", err)
	}
	svc, err := NewControlService(&ControlServiceOptions{BaseYAMLPath: cfgPath, Store: store})
	if err != nil {
		t.Fatalf("NewControlService: %v", err)
	}
	return svc, store
}
