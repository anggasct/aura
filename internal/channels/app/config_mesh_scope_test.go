package appchannel_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
)

func TestConfigRevisionMeshScopePartitionAndOwnerSignatureVerification(t *testing.T) {
	db, devStore, _ := openWebAdminTestDB(t)
	webDev, _ := registerTestWebDevice(t, devStore, appdevice.PlatformWeb, []string{appdevice.CapabilityConfigAdmin})

	ownerPub, ownerPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate owner ed25519 key: %v", err)
	}
	ownerPubB64 := base64.StdEncoding.EncodeToString(ownerPub)

	now := time.Date(2026, 12, 19, 18, 0, 0, 0, time.UTC)
	ccStore, err := configcontrol.NewStore(db, configcontrol.StoreOptions{
		Clock:          func() time.Time { return now },
		NodeID:         "node-primary",
		EnvelopeSigner: configcontrol.Ed25519EnvelopeSigner{Priv: ownerPriv},
	})
	if err != nil {
		t.Fatalf("configcontrol.NewStore: %v", err)
	}

	kek := make([]byte, secret.VaultKeySize)
	if _, err := rand.Read(kek); err != nil {
		t.Fatalf("rand kek: %v", err)
	}
	memVault := secret.New()
	secretStore, err := configcontrol.NewSecretStore(db, configcontrol.SecretStoreOptions{
		KEK:   kek,
		Vault: memVault,
		Clock: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewSecretStore: %v", err)
	}
	if _, err := secretStore.Put(context.Background(), "local_only_key", "super-local-secret", configcontrol.MeshScopeNodeLocal, "owner"); err != nil {
		t.Fatalf("Put node_local secret: %v", err)
	}
	if _, err := secretStore.Put(context.Background(), "global_api_key", "super-global-secret", configcontrol.MeshScopeGlobal, "owner"); err != nil {
		t.Fatalf("Put global secret: %v", err)
	}

	secretLookup := func(name string) (string, bool) {
		items, listErr := secretStore.List(context.Background())
		if listErr != nil {
			return "", false
		}
		for i := range items {
			if items[i].Name == name {
				return items[i].MeshScope, true
			}
		}
		return "", false
	}

	nodeLocalCases := []struct {
		name  string
		patch map[string]any
	}{
		{
			name:  "unknown_section_fails_closed",
			patch: map[string]any{"unknown_host_section": map[string]any{"flag": true}},
		},
		{
			name:  "logging.level",
			patch: map[string]any{"logging": map[string]any{"level": "debug"}},
		},
		{
			name:  "storage.busy_timeout",
			patch: map[string]any{"storage": map[string]any{"busy_timeout": "10s"}},
		},
		{
			name:  "project_folder.root_path",
			patch: map[string]any{"project_folder": map[string]any{"root_path": "/tmp/work"}},
		},
		{
			name:  "capabilities.host",
			patch: map[string]any{"capabilities": map[string]any{"exec": true}},
		},
		{
			name:  "channels.app.listen_address",
			patch: map[string]any{"channels": map[string]any{"app": map[string]any{"listen_address": "127.0.0.1:9999"}}},
		},
		{
			name: "env_ref_in_global",
			patch: map[string]any{
				"models": map[string]any{
					"definitions": map[string]any{
						"primary": map[string]any{"api_key_ref": "env://OPENAI_API_KEY"},
					},
				},
			},
		},
		{
			name: "file_ref_in_global",
			patch: map[string]any{
				"models": map[string]any{
					"definitions": map[string]any{
						"primary": map[string]any{"api_key_ref": "file:///etc/aura/key"},
					},
				},
			},
		},
		{
			name: "node_local_vault_secret_in_global",
			patch: map[string]any{
				"models": map[string]any{
					"definitions": map[string]any{
						"primary": map[string]any{"api_key_ref": "vault://local_only_key"},
					},
				},
			},
		},
	}

	for _, tc := range nodeLocalCases {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			err := appchannel.ValidateGlobalConfigPatch(tc.patch, secretLookup)
			if !fault.HasCode(err, configcontrol.ErrorCodeMeshScopeViolation) {
				t.Fatalf("ValidateGlobalConfigPatch(%s) = %v, want %s", tc.name, err, configcontrol.ErrorCodeMeshScopeViolation)
			}
		})
	}

	validGlobalPatch := map[string]any{
		"broadcast": map[string]any{"timezone": "Asia/Jakarta"},
		"models": map[string]any{
			"definitions": map[string]any{
				"primary": map[string]any{"api_key_ref": "vault://global_api_key"},
			},
		},
	}
	if err := appchannel.ValidateGlobalConfigPatch(validGlobalPatch, secretLookup); err != nil {
		t.Fatalf("valid global patch rejected: %v", err)
	}
	patchBytes, err := configcontrol.CanonicalJSON(validGlobalPatch)
	if err != nil {
		t.Fatalf("CanonicalJSON: %v", err)
	}
	rev, activeState, err := ccStore.CommitRevision(context.Background(), &configcontrol.CommitRequest{
		BaseRevision:     0,
		MeshScope:        configcontrol.MeshScopeGlobal,
		PatchJSON:        string(patchBytes),
		SnapshotJSON:     string(patchBytes),
		TierApplied:      1,
		Reason:           "set global timezone and global vault secret",
		ActorPrincipalID: webDev.PrincipalID,
		ActorDeviceID:    webDev.ID,
	})
	if err != nil {
		t.Fatalf("CommitRevision global: %v", err)
	}
	if activeState.GlobalRevision != 1 || activeState.NodeLocalRevision != 0 {
		t.Fatalf("unexpected revision counters: %+v", activeState)
	}

	env, err := ccStore.GetGlobalEnvelope(context.Background(), rev.Revision)
	if err != nil {
		t.Fatalf("GetGlobalEnvelope: %v", err)
	}
	if env.StreamKind != configcontrol.StreamKindConfigGlobal {
		t.Fatalf("stream_kind = %q, want %q", env.StreamKind, configcontrol.StreamKindConfigGlobal)
	}
	if err := configcontrol.ValidateHLCTS(env.HLCTS); err != nil {
		t.Fatalf("invalid hlc_ts %q: %v", env.HLCTS, err)
	}
	if env.OwnerSigAlg != appdevice.KeyAlgEd25519 || env.OwnerSigB64 == "" {
		t.Fatalf("expected signed global envelope, got alg=%q sig=%q", env.OwnerSigAlg, env.OwnerSigB64)
	}
	if err := appchannel.VerifyGlobalRevisionEnvelope(env, appdevice.KeyAlgEd25519, ownerPubB64, secretLookup); err != nil {
		t.Fatalf("VerifyGlobalRevisionEnvelope valid failed: %v", err)
	}

	unsigned := *env
	unsigned.OwnerSigB64 = ""
	if err := appchannel.VerifyGlobalRevisionEnvelope(&unsigned, appdevice.KeyAlgEd25519, ownerPubB64, secretLookup); err == nil {
		t.Fatalf("expected unsigned global envelope to fail closed")
	}
	if err := appchannel.VerifyGlobalRevisionEnvelope(env, "", ownerPubB64, secretLookup); err == nil {
		t.Fatalf("expected empty ownerPubAlg to fail closed")
	}
	if err := appchannel.VerifyGlobalRevisionEnvelope(env, appdevice.KeyAlgEd25519, "", secretLookup); err == nil {
		t.Fatalf("expected empty ownerPubB64 to fail closed")
	}
	badRev := *env
	badRev.Revision = 0
	if err := appchannel.VerifyGlobalRevisionEnvelope(&badRev, appdevice.KeyAlgEd25519, ownerPubB64, secretLookup); err == nil {
		t.Fatalf("expected non-positive revision to fail closed")
	}
	badSnap := *env
	badSnap.SnapshotSHA256 = "not-a-sha256"
	if err := appchannel.VerifyGlobalRevisionEnvelope(&badSnap, appdevice.KeyAlgEd25519, ownerPubB64, secretLookup); err == nil {
		t.Fatalf("expected invalid snapshot_sha256 to fail closed")
	}

	tamperedPatch := *env
	tamperedPatch.PatchJSON = `{"broadcast":{"timezone":"UTC"}}`
	if err := appchannel.VerifyGlobalRevisionEnvelope(&tamperedPatch, appdevice.KeyAlgEd25519, ownerPubB64, secretLookup); err == nil {
		t.Fatalf("expected tampered patch_json global envelope to fail closed")
	}

	tamperedHLC := *env
	tamperedHLC.HLCTS = "0000000000000001-0000-node-primary"
	if err := appchannel.VerifyGlobalRevisionEnvelope(&tamperedHLC, appdevice.KeyAlgEd25519, ownerPubB64, secretLookup); err == nil {
		t.Fatalf("expected tampered hlc_ts global envelope to fail closed")
	}

	otherPub, _, _ := ed25519.GenerateKey(rand.Reader)
	if err := appchannel.VerifyGlobalRevisionEnvelope(env, appdevice.KeyAlgEd25519, base64.StdEncoding.EncodeToString(otherPub), secretLookup); err == nil {
		t.Fatalf("expected wrong owner key to fail closed")
	}

	contaminated := *env
	contaminated.PatchJSON = `{"logging":{"level":"debug"}}`
	if err := configcontrol.SignGlobalEnvelope(&contaminated, configcontrol.Ed25519EnvelopeSigner{Priv: ownerPriv}); err != nil {
		t.Fatalf("SignGlobalEnvelope contaminated: %v", err)
	}
	if err := appchannel.VerifyGlobalRevisionEnvelope(&contaminated, appdevice.KeyAlgEd25519, ownerPubB64, secretLookup); !fault.HasCode(err, configcontrol.ErrorCodeMeshScopeViolation) {
		t.Fatalf("expected mesh scope violation for contaminated global envelope, got %v", err)
	}

	nodeRev, nodeState, err := ccStore.CommitRevision(context.Background(), &configcontrol.CommitRequest{
		BaseRevision:     activeState.ActiveRevision,
		MeshScope:        configcontrol.MeshScopeNodeLocal,
		PatchJSON:        `{"logging":{"level":"debug"}}`,
		SnapshotJSON:     `{"logging":{"level":"debug"}}`,
		TierApplied:      1,
		Reason:           "local debug override",
		ActorPrincipalID: webDev.PrincipalID,
		ActorDeviceID:    webDev.ID,
	})
	if err != nil {
		t.Fatalf("CommitRevision node_local: %v", err)
	}
	if nodeState.NodeLocalRevision != 2 {
		t.Fatalf("node_local_revision = %d, want 2", nodeState.NodeLocalRevision)
	}
	if _, err := ccStore.GetGlobalEnvelope(context.Background(), nodeRev.Revision); !fault.HasCode(err, configcontrol.ErrorCodeMeshScopeViolation) {
		t.Fatalf("GetGlobalEnvelope(node_local) = %v, want %s", err, configcontrol.ErrorCodeMeshScopeViolation)
	}
}
