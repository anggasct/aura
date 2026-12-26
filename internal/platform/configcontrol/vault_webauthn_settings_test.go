package configcontrol

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

func TestSecretVaultLastUsedDayDebouncedAndNeverLeaksPlaintext(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	db := sqlitetest.OpenMigrated(t, durablesqlite.Schema(), appdevice.Schema(), Schema())
	if _, err := db.ExecContext(ctx, `
		CREATE TABLE vault_update_counter (cnt INTEGER NOT NULL);
		INSERT INTO vault_update_counter (cnt) VALUES (0);
		CREATE TRIGGER trg_count_last_used_update
		AFTER UPDATE OF last_used_day ON secret_vault
		BEGIN
			UPDATE vault_update_counter SET cnt = cnt + 1;
		END;`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}

	now := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	kek := make([]byte, secret.VaultKeySize)
	for i := range kek {
		kek[i] = byte(i + 1)
	}
	vault := secret.New()
	ss, err := NewSecretStore(db, SecretStoreOptions{
		KEK:   kek,
		Vault: vault,
		Clock: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewSecretStore: %v", err)
	}

	const canary = "sk-ant-never-leak-plaintext-998877"
	meta, err := ss.Put(ctx, "anthropic_key", canary, MeshScopeGlobal, "owner")
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if meta.LastUsedDay != "" {
		t.Fatalf("initial LastUsedDay = %q, want empty", meta.LastUsedDay)
	}

	for range 10 {
		val, getErr := ss.Get(ctx, "anthropic_key")
		if getErr != nil || val != canary {
			t.Fatalf("Get = (%q, %v), want %q", val, getErr, canary)
		}
	}

	var updateCount int
	if err := db.QueryRowContext(ctx, `SELECT cnt FROM vault_update_counter`).Scan(&updateCount); err != nil {
		t.Fatalf("query update counter: %v", err)
	}
	if updateCount != 1 {
		t.Fatalf("same-day last_used_day writes = %d, want 1", updateCount)
	}

	metas, err := ss.List(ctx)
	if err != nil || len(metas) != 1 {
		t.Fatalf("List = (%+v, %v), want 1 entry", metas, err)
	}
	if metas[0].LastUsedDay != "2026-12-20" {
		t.Fatalf("LastUsedDay = %q, want 2026-12-20", metas[0].LastUsedDay)
	}
	if strings.Contains(metas[0].Fingerprint, canary) || strings.Contains(metas[0].Name, canary) {
		t.Fatalf("secret metadata leaked plaintext: %+v", metas[0])
	}

	now = now.Add(24 * time.Hour)
	for range 5 {
		if _, err := ss.Get(ctx, "anthropic_key"); err != nil {
			t.Fatalf("next-day Get: %v", err)
		}
	}
	if err := db.QueryRowContext(ctx, `SELECT cnt FROM vault_update_counter`).Scan(&updateCount); err != nil {
		t.Fatalf("query update counter day 2: %v", err)
	}
	if updateCount != 2 {
		t.Fatalf("two-day last_used_day writes = %d, want 2", updateCount)
	}
	metas, err = ss.List(ctx)
	if err != nil || metas[0].LastUsedDay != "2026-12-21" {
		t.Fatalf("day 2 LastUsedDay = %q, want 2026-12-21 (err=%v)", metas[0].LastUsedDay, err)
	}
}

func TestChallengeActionKindsExtendedV164(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	db := sqlitetest.OpenMigrated(t, durablesqlite.Schema(), appdevice.Schema(), Schema())
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	store, err := NewStore(db, StoreOptions{Clock: func() time.Time { return now }})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	dev := &appdevice.Device{
		ID:           "dev-v164-01",
		OwnerID:      "owner-1",
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: base64.StdEncoding.EncodeToString(pub),
		Capabilities: []string{appdevice.CapabilityConfigAdmin},
	}

	actions := []string{
		ActionConfigUndo,
		ActionAPIKeyManage,
		ActionDataCopy,
		ActionDataImport,
		ActionDataErase,
		ActionWebAuthnDelete,
		ActionConfigApply,
		ActionSecretWrite,
		ActionImproveLevel,
	}
	for _, action := range actions {
		sha, shaErr := CanonicalSHA256(map[string]any{"action": action})
		if shaErr != nil {
			t.Fatalf("CanonicalSHA256(%s): %v", action, shaErr)
		}
		ch, chErr := store.IssueChallenge(ctx, dev.ID, dev.OwnerID, action, 0, sha)
		if chErr != nil {
			t.Fatalf("IssueChallenge(%s): %v", action, chErr)
		}
		msg, mErr := BuildConfigApplyMessage(dev.ID, ch.Nonce, 0, sha)
		if mErr != nil {
			t.Fatalf("BuildConfigApplyMessage(%s): %v", action, mErr)
		}
		proof := &UnlockProof{
			Nonce:     ch.Nonce,
			SigFormat: appdevice.SigFormatEd25519,
			Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, msg)),
		}
		if err := store.VerifyAndConsumeChallenge(ctx, dev, action, 0, sha, proof); err != nil {
			t.Fatalf("VerifyAndConsumeChallenge(%s): %v", action, err)
		}
	}
}

func TestDeleteWebAuthnCredentialSymmetricLockoutGuard(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	db := sqlitetest.OpenMigrated(t, durablesqlite.Schema(), appdevice.Schema(), Schema())
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	mobileCount := 0
	store, err := NewStore(db, StoreOptions{
		Clock: func() time.Time { return now },
		CountActiveMobileDevices: func(context.Context, string) (int, error) {
			return mobileCount, nil
		},
	})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	dev := &appdevice.Device{
		ID:           "devwebadm001",
		OwnerID:      "owner-1",
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: base64.StdEncoding.EncodeToString(pub),
		Capabilities: []string{appdevice.CapabilityConfigAdmin},
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO app_device (
			id, owner_id, principal_id, principal_class, name, platform,
			public_key_alg, public_key_b64, capabilities_json, secret_sha256,
			paired_at, last_seen_at, idle_expires_at
		) VALUES (?, ?, ?, 'owner', 'Web Admin', 'web', 'ed25519', ?, '["config_admin"]', ?, ?, ?, ?)`,
		dev.ID, dev.OwnerID, dev.OwnerID, dev.PublicKeyB64,
		strings.Repeat("a", 64), now.Format(utcNanoLayout), now.Format(utcNanoLayout), now.Add(time.Hour).Format(utcNanoLayout),
	); err != nil {
		t.Fatalf("insert app_device: %v", err)
	}

	insertCred := func(credID string) {
		t.Helper()
		_, iErr := db.ExecContext(ctx, `
			INSERT INTO app_webauthn_credential (
				credential_id_b64, device_id, owner_id, public_key_cose, aaguid, sign_count, transports_json, created_at, last_used_at
			) VALUES (?, ?, ?, X'010203', '', 0, '["internal"]', ?, '')`,
			credID, dev.ID, dev.OwnerID, now.Format(utcNanoLayout))
		if iErr != nil {
			t.Fatalf("insert credential %s: %v", credID, iErr)
		}
	}
	signDelete := func(credID string) *UnlockProof {
		t.Helper()
		sha, sErr := BuildWebAuthnDeletePayloadSHA256(credID)
		if sErr != nil {
			t.Fatalf("BuildWebAuthnDeletePayloadSHA256: %v", sErr)
		}
		ch, cErr := store.IssueChallenge(ctx, dev.ID, dev.OwnerID, ActionWebAuthnDelete, 0, sha)
		if cErr != nil {
			t.Fatalf("IssueChallenge: %v", cErr)
		}
		msg, mErr := BuildConfigApplyMessage(dev.ID, ch.Nonce, 0, sha)
		if mErr != nil {
			t.Fatalf("BuildConfigApplyMessage: %v", mErr)
		}
		return &UnlockProof{
			Nonce:     ch.Nonce,
			SigFormat: appdevice.SigFormatEd25519,
			Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, msg)),
		}
	}

	insertCred("passkey-1")

	if err := store.DeleteWebAuthnCredential(ctx, dev, "passkey-1", nil); !fault.HasCode(err, ErrorCodeUnlockRequired) {
		t.Fatalf("delete without proof = %v, want %s", err, ErrorCodeUnlockRequired)
	}

	proof1 := signDelete("passkey-1")
	if err := store.DeleteWebAuthnCredential(ctx, dev, "passkey-1", proof1); !fault.HasCode(err, ErrorCodeLastSignInMethod) {
		t.Fatalf("delete sole passkey with 0 mobile devices = %v, want %s", err, ErrorCodeLastSignInMethod)
	}
	count, err := store.CountOwnerWebAuthnCredentials(ctx, dev.OwnerID)
	if err != nil || count != 1 {
		t.Fatalf("passkey count after lockout refusal = (%d, %v), want 1", count, err)
	}

	insertCred("passkey-2")
	if err := store.DeleteWebAuthnCredential(ctx, dev, "passkey-2", signDelete("passkey-2")); err != nil {
		t.Fatalf("delete second passkey with passkey-1 remaining: %v", err)
	}

	mobileCount = 1
	if err := store.DeleteWebAuthnCredential(ctx, dev, "passkey-1", signDelete("passkey-1")); err != nil {
		t.Fatalf("delete last passkey with 1 active mobile device: %v", err)
	}
	count, err = store.CountOwnerWebAuthnCredentials(ctx, dev.OwnerID)
	if err != nil || count != 0 {
		t.Fatalf("passkey count after deletion = (%d, %v), want 0", count, err)
	}
}
