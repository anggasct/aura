package appdevice_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/relayproto"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
)

func TestEveryCapabilityHasPlainWordAbility(t *testing.T) {
	t.Parallel()

	caps := appdevice.AllCapabilities()
	if len(caps) == 0 {
		t.Fatal("AllCapabilities returned empty slice")
	}
	for _, capName := range caps {
		text, ok := appdevice.CapabilityPlainAbility(capName)
		if !ok || strings.TrimSpace(text) == "" {
			t.Errorf("capability %q is missing plain-word ability text", capName)
		}
	}

	got := appdevice.DescribeCapabilities(caps)
	want := []string{
		"Chat and see your history",
		"Answer questions and permissions",
		"Change settings. Asks for your fingerprint or face for sensitive ones",
		"Use Screen control and phone sensors, only after you turn them on",
	}
	if len(got) != len(want) {
		t.Fatalf("DescribeCapabilities len = %d, want %d: %v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("DescribeCapabilities[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestPairingApprovalCardsForPhoneBrowserAndMeshNode(t *testing.T) {
	t.Parallel()

	db, err := dbsqlite.Open(t.Context(), t.TempDir()+"/appdevice.db", dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	migrations, err := dbsqlite.History(durablesqlite.Schema(), appdevice.Schema())
	if err != nil {
		t.Fatalf("migrations history: %v", err)
	}
	if err := dbsqlite.Migrate(t.Context(), db, migrations); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	identity, err := appdevice.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	cards := durablesqlite.NewApprovalCardStore(db)
	store := appdevice.NewStore(&appdevice.StoreOptions{
		DB:            db,
		Identity:      identity,
		ApprovalCards: cards,
		MeshEnabled:   func() bool { return true },
		MeshEnrollValidator: func(_ context.Context, _ *appdevice.MeshEnrollRequest) error {
			return nil
		},
		Clock: func() time.Time { return time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC) },
	})

	t.Run("phone_card", func(t *testing.T) {
		code, codeRec, cErr := store.CreatePairingCode(t.Context(), principal.OwnerID, "cli:owner")
		if cErr != nil {
			t.Fatalf("CreatePairingCode: %v", cErr)
		}
		pub, _, _ := ed25519.GenerateKey(rand.Reader)
		res, rErr := store.RedeemPairingCode(t.Context(), &appdevice.RedeemPairingRequest{
			SetupCode:             code,
			DeviceName:            "Pixel 9",
			Platform:              appdevice.PlatformAndroid,
			PublicKeyAlg:          appdevice.KeyAlgEd25519,
			PublicKeyB64:          base64.StdEncoding.EncodeToString(pub),
			RequestedCapabilities: []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals},
			Via:                   appdevice.PairingViaRelay,
		})
		if rErr != nil {
			t.Fatalf("RedeemPairingCode: %v", rErr)
		}
		wantNum, mnErr := relayproto.PairMatchNumber(res.Request.ID, appdevice.KeyAlgEd25519, pub, identity.Fingerprint())
		if mnErr != nil {
			t.Fatalf("PairMatchNumber: %v", mnErr)
		}
		persisted, found, gErr := cards.GetCardByToken(t.Context(), res.ApprovalCard.TokenID)
		if gErr != nil || !found {
			t.Fatalf("GetCardByToken: found=%v err=%v", found, gErr)
		}
		var payload appdevice.PairingApprovalPayload
		if uErr := json.Unmarshal([]byte(persisted.PairingPayloadJSON), &payload); uErr != nil {
			t.Fatalf("unmarshal PairingPayloadJSON: %v", uErr)
		}
		if payload.CodeID != codeRec.ID || payload.DeviceName != "Pixel 9" || payload.Platform != "android" || payload.MatchNumber != wantNum || payload.Via != "relay" {
			t.Fatalf("unexpected phone payload: %+v", payload)
		}
		if len(payload.Abilities) != 2 || payload.Mesh != nil {
			t.Fatalf("unexpected phone abilities/mesh: %+v", payload)
		}
		for _, want := range []string{"Is this your phone?", "Pixel 9", "Match number: " + wantNum, "Chat and see your history", "Answer questions and permissions"} {
			if !strings.Contains(persisted.CardText, want) {
				t.Errorf("phone CardText missing %q:\n%s", want, persisted.CardText)
			}
		}
	})

	t.Run("browser_card", func(t *testing.T) {
		code, _, cErr := store.CreatePairingCode(t.Context(), principal.OwnerID, "cli:owner")
		if cErr != nil {
			t.Fatalf("CreatePairingCode: %v", cErr)
		}
		pub, _, _ := ed25519.GenerateKey(rand.Reader)
		res, rErr := store.RedeemPairingCode(t.Context(), &appdevice.RedeemPairingRequest{
			SetupCode:             code,
			DeviceName:            "Firefox Laptop",
			Platform:              appdevice.PlatformWeb,
			PublicKeyAlg:          appdevice.KeyAlgEd25519,
			PublicKeyB64:          base64.StdEncoding.EncodeToString(pub),
			RequestedCapabilities: []string{appdevice.CapabilityChat, appdevice.CapabilityConfigAdmin},
			Via:                   appdevice.PairingViaAddress,
		})
		if rErr != nil {
			t.Fatalf("RedeemPairingCode: %v", rErr)
		}
		for _, want := range []string{"Connect this browser to your Aura?", "Role: Web browser", "The other device must show the same number.", "Change settings. Asks for your fingerprint or face for sensitive ones"} {
			if !strings.Contains(res.ApprovalCard.CardText, want) {
				t.Errorf("browser CardText missing %q:\n%s", want, res.ApprovalCard.CardText)
			}
		}
	})

	t.Run("mesh_node_card", func(t *testing.T) {
		code, _, cErr := store.CreatePairingCodeWithOptions(t.Context(), principal.OwnerID, "cli:owner", appdevice.RoleStandalone, true)
		if cErr != nil {
			t.Fatalf("CreatePairingCodeWithOptions: %v", cErr)
		}
		pub, _, _ := ed25519.GenerateKey(rand.Reader)
		res, rErr := store.RedeemPairingCode(t.Context(), &appdevice.RedeemPairingRequest{
			SetupCode:             code,
			DeviceName:            "Workstation",
			Platform:              appdevice.PlatformLinux,
			PublicKeyAlg:          appdevice.KeyAlgEd25519,
			PublicKeyB64:          base64.StdEncoding.EncodeToString(pub),
			RequestedCapabilities: []string{appdevice.CapabilityNodes},
			RequestedRole:         appdevice.RoleStandalone,
			MeshEnroll: &appdevice.MeshEnrollRequest{
				NodeID:       "node-workstation-1",
				NodeName:     "Workstation",
				MeshRole:     appdevice.MeshRoleStandby,
				SigAlg:       "ed25519",
				PubKeySigB64: base64.StdEncoding.EncodeToString(pub),
				KEMAlg:       "x25519",
				PubKeyKEMB64: base64.StdEncoding.EncodeToString(pub),
			},
			Via: appdevice.PairingViaLocal,
		})
		if rErr != nil {
			t.Fatalf("RedeemPairingCode: %v", rErr)
		}
		var payload appdevice.PairingApprovalPayload
		if uErr := json.Unmarshal([]byte(res.ApprovalCard.PairingPayloadJSON), &payload); uErr != nil {
			t.Fatalf("unmarshal PairingPayloadJSON: %v", uErr)
		}
		if payload.Mesh == nil || payload.Mesh.NodeID != "node-workstation-1" || payload.Mesh.LeaderNotice == "" {
			t.Fatalf("expected mesh details in payload: %+v", payload)
		}
		for _, want := range []string{
			"Connect this computer to your Aura?",
			"Standalone Aura computer (standby sync)",
			"The other device must show the same number.",
			"Use Screen control and phone sensors, only after you turn them on",
			"Technical details:",
			"node-workstation-1",
			"Single-leader fencing remains active for cron and bots.",
		} {
			if !strings.Contains(res.ApprovalCard.CardText, want) {
				t.Errorf("mesh node CardText missing %q:\n%s", want, res.ApprovalCard.CardText)
			}
		}
	})
}
