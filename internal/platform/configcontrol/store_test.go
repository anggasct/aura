package configcontrol

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := dbsqlite.Open(t.Context(), ":memory:", dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(t.Context(), `CREATE TABLE app_device (id TEXT PRIMARY KEY)`); err != nil {
		t.Fatalf("create stub app_device: %v", err)
	}
	if _, err := db.ExecContext(t.Context(), schemaStep106SQL); err != nil {
		t.Fatalf("apply v94 schema: %v", err)
	}
	return db
}

func TestStoreRevisionConcurrencyChallengeAndSecrets(t *testing.T) {
	db := openTestDB(t)
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	store, err := NewStore(db, StoreOptions{Clock: clock})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	dev := &appdevice.Device{
		ID:           "dev123456789",
		OwnerID:      "owner-1",
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: base64.StdEncoding.EncodeToString(pub),
	}

	patch := map[string]any{"logging": map[string]any{"level": "debug"}}
	patchSHA, err := CanonicalSHA256(patch)
	if err != nil {
		t.Fatalf("CanonicalSHA256: %v", err)
	}
	ch, err := store.IssueChallenge(t.Context(), dev.ID, dev.OwnerID, ActionConfigApply, 0, patchSHA)
	if err != nil {
		t.Fatalf("IssueChallenge: %v", err)
	}
	msg, err := BuildConfigApplyMessage(dev.ID, ch.Nonce, 0, patchSHA)
	if err != nil {
		t.Fatalf("BuildConfigApplyMessage: %v", err)
	}
	sig := ed25519.Sign(priv, msg)
	proof := &UnlockProof{
		Nonce:     ch.Nonce,
		SigFormat: appdevice.SigFormatEd25519,
		Signature: base64.StdEncoding.EncodeToString(sig),
	}

	rev1, active, err := store.CommitRevision(t.Context(), &CommitRequest{
		BaseRevision:        0,
		MeshScope:           MeshScopeGlobal,
		PatchJSON:           `{"logging":{"level":"debug"}}`,
		SnapshotJSON:        `{"logging":{"level":"debug"}}`,
		TierApplied:         1,
		ActorPrincipalID:    "owner-1",
		ActorDeviceID:       dev.ID,
		UnlockDevice:        dev,
		UnlockActionKind:    ActionConfigApply,
		UnlockPayloadSHA256: patchSHA,
		UnlockProof:         proof,
	})
	if err != nil {
		t.Fatalf("CommitRevision 1: %v", err)
	}
	if rev1.Revision != 1 || !rev1.BiometricVerified || active.ActiveRevision != 1 {
		t.Fatalf("unexpected rev1=%+v active=%+v", rev1, active)
	}

	if _, _, err := store.CommitRevision(t.Context(), &CommitRequest{
		BaseRevision:     0,
		PatchJSON:        `{}`,
		SnapshotJSON:     `{}`,
		TierApplied:      1,
		ActorPrincipalID: "owner-1",
	}); !fault.HasCode(err, ErrorCodeRevisionConflict) {
		t.Fatalf("stale base_revision err = %v, want config_revision_conflict", err)
	}

	if err := store.VerifyAndConsumeChallenge(t.Context(), dev, ActionConfigApply, 0, patchSHA, proof); !fault.HasCode(err, ErrorCodeUnlockInvalid) {
		t.Fatalf("replayed challenge err = %v, want config_unlock_invalid", err)
	}

	chExp, err := store.IssueChallenge(t.Context(), dev.ID, dev.OwnerID, ActionSecretWrite, 1, patchSHA)
	if err != nil {
		t.Fatalf("IssueChallenge expired: %v", err)
	}
	msgExp, err := BuildConfigApplyMessage(dev.ID, chExp.Nonce, 1, patchSHA)
	if err != nil {
		t.Fatalf("BuildConfigApplyMessage exp: %v", err)
	}
	now = now.Add(61 * time.Second)
	if err := store.VerifyAndConsumeChallenge(t.Context(), dev, ActionSecretWrite, 1, patchSHA, &UnlockProof{
		Nonce:     chExp.Nonce,
		SigFormat: appdevice.SigFormatEd25519,
		Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, msgExp)),
	}); !fault.HasCode(err, ErrorCodeUnlockInvalid) {
		t.Fatalf("expired challenge err = %v, want config_unlock_invalid", err)
	}

	kek1 := make([]byte, secret.VaultKeySize)
	kek2 := make([]byte, secret.VaultKeySize)
	_, _ = rand.Read(kek1)
	_, _ = rand.Read(kek2)
	memVault := secret.New()
	secretStore, err := NewSecretStore(db, SecretStoreOptions{KEK: kek1, Vault: memVault, Clock: clock})
	if err != nil {
		t.Fatalf("NewSecretStore: %v", err)
	}

	meta, err := secretStore.Put(context.Background(), "openai_key", "sk-secret-canary-123", MeshScopeGlobal, "owner-1")
	if err != nil {
		t.Fatalf("Put secret: %v", err)
	}
	if !meta.Configured || meta.KeyVersion != 1 {
		t.Fatalf("unexpected meta: %+v", meta)
	}
	if !memVault.Contains("sk-secret-canary-123") {
		t.Fatal("in-memory vault not updated on Put")
	}
	got, err := secretStore.Get(context.Background(), "openai_key")
	if err != nil || got != "sk-secret-canary-123" {
		t.Fatalf("Get = %q, %v", got, err)
	}

	rotated, err := secretStore.RotateKEK(context.Background(), kek2, "host")
	if err != nil || rotated != 1 {
		t.Fatalf("RotateKEK = %d, %v", rotated, err)
	}
	gotAfter, err := secretStore.Get(context.Background(), "openai_key")
	if err != nil || gotAfter != "sk-secret-canary-123" {
		t.Fatalf("Get after rotate = %q, %v", gotAfter, err)
	}

	if err := secretStore.Delete(context.Background(), "openai_key"); err != nil {
		t.Fatalf("Delete secret: %v", err)
	}
	if memVault.Contains("sk-secret-canary-123") {
		t.Fatal("in-memory vault still contains deleted secret")
	}
}

func TestClaimSetupOwnerPersistsAppChannelEnabledInConfigActive(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	dbPath := filepath.Join(t.TempDir(), "aura.db")
	sqlitetest.Seed(t, dbPath, durablesqlite.Schema(), appdevice.Schema(), Schema())
	db, err := dbsqlite.Open(ctx, dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	identity, err := appdevice.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	deviceStore := appdevice.NewStore(&appdevice.StoreOptions{
		DB:       db,
		Identity: identity,
		Clock:    clock,
	})
	store, err := NewStore(db, StoreOptions{Clock: clock})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	if _, _, err := store.CommitRevision(ctx, &CommitRequest{
		BaseRevision:     0,
		MeshScope:        MeshScopeGlobal,
		PatchJSON:        `{"logging":{"level":"debug"}}`,
		SnapshotJSON:     `{"logging":{"level":"debug"}}`,
		TierApplied:      1,
		ActorPrincipalID: "owner",
	}); err != nil {
		t.Fatalf("seed prior revision: %v", err)
	}

	token, _, err := store.IssueSetupToken(ctx)
	if err != nil {
		t.Fatalf("IssueSetupToken: %v", err)
	}
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	res, err := store.ClaimSetupOwner(ctx, deviceStore, &SetupClaimInput{
		SetupToken:   token,
		DeviceName:   "Owner Phone",
		Platform:     appdevice.PlatformIOS,
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: base64.StdEncoding.EncodeToString(pub),
	})
	if err != nil {
		t.Fatalf("ClaimSetupOwner: %v", err)
	}
	if res.Device == nil || res.Device.ID == "" {
		t.Fatalf("unexpected claim result: %+v", res)
	}

	active, rev, err := store.Active(ctx)
	if err != nil {
		t.Fatalf("Active: %v", err)
	}
	if active.ActiveRevision != 2 || rev == nil {
		t.Fatalf("ActiveRevision = %d rev=%v, want 2", active.ActiveRevision, rev)
	}
	if rev.MeshScope != MeshScopeNodeLocal || rev.RestartRequired {
		t.Fatalf("rev = %+v, want node_local and restart_required=false", rev)
	}
	var snap map[string]any
	if err := json.Unmarshal([]byte(rev.SnapshotJSON), &snap); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	loggingMap, _ := snap["logging"].(map[string]any)
	if loggingMap["level"] != "debug" {
		t.Fatalf("prior logging.level lost: %+v", snap)
	}
	channelsMap, _ := snap["channels"].(map[string]any)
	appMap, _ := channelsMap["app"].(map[string]any)
	if enabled, _ := appMap["enabled"].(bool); !enabled {
		t.Fatalf("channels.app.enabled = %v, want true in snapshot %s", appMap["enabled"], rev.SnapshotJSON)
	}
	if baseURL, _ := appMap["public_base_url"].(string); baseURL != "http://localhost:8285" {
		t.Fatalf("channels.app.public_base_url = %q, want http://localhost:8285 in snapshot %s", baseURL, rev.SnapshotJSON)
	}
}

func TestResolveSetupBaseURLAndWebAuthnOriginLoopback(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name          string
		publicBaseURL string
		listenAddr    string
		wantBaseURL   string
		wantRPID      string
		wantOrigin    string
	}{
		{
			name:        "ipv4 loopback uses localhost",
			listenAddr:  "127.0.0.1:8285",
			wantBaseURL: "http://localhost:8285",
			wantRPID:    "localhost",
			wantOrigin:  "http://localhost:8285",
		},
		{
			name:        "non-default ipv4 loopback subnet uses localhost",
			listenAddr:  "127.0.0.2:9000",
			wantBaseURL: "http://localhost:9000",
			wantRPID:    "localhost",
			wantOrigin:  "http://localhost:9000",
		},
		{
			name:        "ipv6 loopback uses localhost",
			listenAddr:  "[::1]:8285",
			wantBaseURL: "http://localhost:8285",
			wantRPID:    "localhost",
			wantOrigin:  "http://localhost:8285",
		},
		{
			name:        "wildcard bind uses localhost",
			listenAddr:  "0.0.0.0:8285",
			wantBaseURL: "http://localhost:8285",
			wantRPID:    "localhost",
			wantOrigin:  "http://localhost:8285",
		},
		{
			name:          "explicit public base url preserved",
			publicBaseURL: "https://aura.example.com/",
			listenAddr:    "127.0.0.1:8285",
			wantBaseURL:   "https://aura.example.com",
			wantRPID:      "aura.example.com",
			wantOrigin:    "https://aura.example.com",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ResolveSetupBaseURL(tc.publicBaseURL, tc.listenAddr); got != tc.wantBaseURL {
				t.Fatalf("ResolveSetupBaseURL(%q, %q) = %q, want %q", tc.publicBaseURL, tc.listenAddr, got, tc.wantBaseURL)
			}
			rpID, origins := ResolveWebAuthnOrigin(tc.publicBaseURL, tc.listenAddr)
			if rpID != tc.wantRPID || len(origins) != 1 || origins[0] != tc.wantOrigin {
				t.Fatalf("ResolveWebAuthnOrigin(%q, %q) = (%q, %v), want (%q, [%q])", tc.publicBaseURL, tc.listenAddr, rpID, origins, tc.wantRPID, tc.wantOrigin)
			}
		})
	}
}

func TestListRevisionsUpToFollowsParentRevisionLineage(t *testing.T) {
	ctx := t.Context()
	db := openTestDB(t)
	store, err := NewStore(db, StoreOptions{})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	rev1, active1, err := store.CommitRevision(ctx, &CommitRequest{
		BaseRevision:     0,
		MeshScope:        MeshScopeGlobal,
		PatchJSON:        `{"logging":{"level":"info"}}`,
		SnapshotJSON:     `{"logging":{"level":"info"}}`,
		TierApplied:      1,
		ActorPrincipalID: "owner-1",
	})
	if err != nil {
		t.Fatalf("CommitRevision 1: %v", err)
	}

	rev2, _, err := store.CommitRevision(ctx, &CommitRequest{
		BaseRevision:     rev1.Revision,
		MeshScope:        MeshScopeNodeLocal,
		PatchJSON:        `{"logging":{"level":"debug"}}`,
		SnapshotJSON:     `{"logging":{"level":"debug"}}`,
		TierApplied:      1,
		ActorPrincipalID: "owner-1",
	})
	if err != nil {
		t.Fatalf("CommitRevision 2: %v", err)
	}
	if rev2.Revision != 2 || rev2.ParentRevision != 1 {
		t.Fatalf("unexpected rev2: %+v", rev2)
	}

	if err := store.RevertActive(ctx, &active1); err != nil {
		t.Fatalf("RevertActive: %v", err)
	}

	rev3, _, err := store.CommitRevision(ctx, &CommitRequest{
		BaseRevision:     rev1.Revision,
		MeshScope:        MeshScopeGlobal,
		PatchJSON:        `{"logging":{"format":"json"}}`,
		SnapshotJSON:     `{"logging":{"level":"info","format":"json"}}`,
		TierApplied:      1,
		ActorPrincipalID: "owner-1",
	})
	if err != nil {
		t.Fatalf("CommitRevision 3: %v", err)
	}
	if rev3.Revision != 3 || rev3.ParentRevision != 1 {
		t.Fatalf("unexpected rev3: %+v", rev3)
	}

	lineage, err := store.ListRevisionsUpTo(ctx, rev3.Revision)
	if err != nil {
		t.Fatalf("ListRevisionsUpTo: %v", err)
	}
	if len(lineage) != 2 {
		t.Fatalf("lineage length = %d (%+v), want 2", len(lineage), lineage)
	}
	if lineage[0].Revision != 1 || lineage[1].Revision != 3 {
		t.Fatalf("lineage revisions = [%d, %d], want [1, 3]", lineage[0].Revision, lineage[1].Revision)
	}
}

func TestSecretStoreRollbackAndConcurrentPutWithRotateKEK(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "vault-race.db")
	sqlitetest.Seed(t, dbPath, durablesqlite.Schema(), appdevice.Schema(), Schema())
	db, err := dbsqlite.Open(t.Context(), dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	kek1 := make([]byte, secret.VaultKeySize)
	kek2 := make([]byte, secret.VaultKeySize)
	kek3 := make([]byte, secret.VaultKeySize)
	_, _ = rand.Read(kek1)
	_, _ = rand.Read(kek2)
	_, _ = rand.Read(kek3)
	memVault := secret.New()
	ss, err := NewSecretStore(db, SecretStoreOptions{KEK: kek1, Vault: memVault})
	if err != nil {
		t.Fatalf("NewSecretStore: %v", err)
	}

	if _, err := ss.Put(t.Context(), "openai_api_key", "sk-initial-value", MeshScopeGlobal, "owner"); err != nil {
		t.Fatalf("seed Put: %v", err)
	}

	rollbackSentinel := errors.New("force rollback")
	if err := dbsqlite.RunInTx(t.Context(), db, func(txCtx context.Context) error {
		if _, err := ss.PutTx(txCtx, "openai_api_key", "sk-rolled-back-puttx", MeshScopeGlobal, "owner"); err != nil {
			return err
		}
		if memVault.Raw("vault:openai_api_key") != "sk-initial-value" {
			return fmt.Errorf("vault mutated before commit: got %q", memVault.Raw("vault:openai_api_key"))
		}
		return rollbackSentinel
	}); !errors.Is(err, rollbackSentinel) {
		t.Fatalf("PutTx rollback err = %v", err)
	}
	if got := memVault.Raw("vault:openai_api_key"); got != "sk-initial-value" {
		t.Fatalf("RAM after PutTx rollback = %q, want sk-initial-value", got)
	}
	if gotDB, err := ss.Get(t.Context(), "openai_api_key"); err != nil || gotDB != "sk-initial-value" {
		t.Fatalf("DB after PutTx rollback = %q, %v", gotDB, err)
	}

	if err := dbsqlite.RunInTx(t.Context(), db, func(txCtx context.Context) error {
		if _, err := ss.Put(txCtx, "openai_api_key", "sk-rolled-back-nested-put", MeshScopeGlobal, "owner"); err != nil {
			return err
		}
		if memVault.Raw("vault:openai_api_key") != "sk-initial-value" {
			return fmt.Errorf("nested Put mutated RAM before outer commit: got %q", memVault.Raw("vault:openai_api_key"))
		}
		return rollbackSentinel
	}); !errors.Is(err, rollbackSentinel) {
		t.Fatalf("nested Put rollback err = %v", err)
	}
	if got := memVault.Raw("vault:openai_api_key"); got != "sk-initial-value" {
		t.Fatalf("RAM after nested Put rollback = %q, want sk-initial-value", got)
	}
	if gotDB, err := ss.Get(t.Context(), "openai_api_key"); err != nil || gotDB != "sk-initial-value" {
		t.Fatalf("DB after nested Put rollback = %q, %v", gotDB, err)
	}

	var wg sync.WaitGroup
	errCh := make(chan error, 16)

	for w := range 3 {
		workerID := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 10 {
				val := fmt.Sprintf("sk-worker-%d-iter-%d", workerID, i)
				if i%2 == 0 {
					if _, err := ss.Put(t.Context(), "openai_api_key", val, MeshScopeGlobal, "owner"); err != nil {
						errCh <- fmt.Errorf("Put: %w", err)
						return
					}
				} else {
					if err := dbsqlite.RunInTx(t.Context(), db, func(txCtx context.Context) error {
						_, txErr := ss.PutTx(txCtx, "openai_api_key", val, MeshScopeGlobal, "owner")
						return txErr
					}); err != nil {
						errCh <- fmt.Errorf("PutTx: %w", err)
						return
					}
				}
			}
		}()
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		if _, err := ss.RotateKEK(t.Context(), kek2, "host"); err != nil {
			errCh <- fmt.Errorf("RotateKEK(kek2): %w", err)
			return
		}
		if _, err := ss.RotateKEK(t.Context(), kek3, "host"); err != nil {
			errCh <- fmt.Errorf("RotateKEK(kek3): %w", err)
			return
		}
	}()

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent secret operation failed: %v", err)
	}

	finalDB, err := ss.Get(t.Context(), "openai_api_key")
	if err != nil {
		t.Fatalf("final Get after concurrent Put/PutTx/RotateKEK: %v", err)
	}
	finalRAM := memVault.Raw("vault:openai_api_key")
	if finalRAM != finalDB {
		t.Fatalf("final RAM (%q) != final SQLite (%q)", finalRAM, finalDB)
	}
}
