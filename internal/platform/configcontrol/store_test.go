package configcontrol

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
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
