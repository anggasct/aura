package app

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/desktop"
	"github.com/anggasct/aura/internal/modules/nodes"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/relayproto"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type noopPushSender struct{}

func (noopPushSender) Send(context.Context, *appdevice.Device, *appdevice.PushWakeupPayload) error {
	return nil
}

type staticPublicIPResolver struct {
	ip net.IP
}

func (r staticPublicIPResolver) LookupIP(context.Context, string) ([]net.IP, error) {
	return []net.IP{r.ip}, nil
}

type stubApprovalUnlockVerifier struct{}

func (stubApprovalUnlockVerifier) VerifyAndConsume(context.Context, *durable.ApprovalUnlockVerifyRequest) error {
	return nil
}

func seedPushEnabledOwnerDevice(t *testing.T, db *sql.DB, clock func() time.Time) (store *appdevice.Store, deviceID string) {
	t.Helper()
	identity, err := appdevice.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	store = appdevice.NewStore(&appdevice.StoreOptions{
		DB:       db,
		Identity: identity,
		Clock:    clock,
	})
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	dev, _, err := store.CreateBootstrapOwnerDevice(t.Context(), &appdevice.BootstrapOwnerDeviceRequest{
		OwnerID:      principal.OwnerID,
		DeviceName:   "Owner Phone",
		Platform:     appdevice.PlatformIOS,
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: base64.StdEncoding.EncodeToString(pub),
	})
	if err != nil {
		t.Fatalf("CreateBootstrapOwnerDevice: %v", err)
	}
	pushPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate p256 key: %v", err)
	}
	pushAuth := make([]byte, relayproto.PushAuthSecretBytes)
	if _, err := rand.Read(pushAuth); err != nil {
		t.Fatalf("generate auth secret: %v", err)
	}
	if _, err := store.UpsertDevicePush(
		t.Context(),
		&appdevice.UpsertDevicePushRequest{
			DeviceID: dev.ID,
			Provider: appdevice.PushProviderUnifiedPush,
			Target:   "https://push.example.com/owner",
			P256DH:   base64.RawURLEncoding.EncodeToString(pushPriv.PublicKey().Bytes()),
			Auth:     base64.RawURLEncoding.EncodeToString(pushAuth),
		},
		staticPublicIPResolver{ip: net.ParseIP("93.184.216.34")},
	); err != nil {
		t.Fatalf("UpsertDevicePush: %v", err)
	}
	return store, dev.ID
}

func countPushDeliveries(ctx context.Context, t *testing.T, db *sql.DB, tokenID, state string) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM app_push_delivery
		WHERE event_type = ? AND ref_id = ? AND state = ?`,
		appdevice.PushEventApproval, tokenID, state,
	).Scan(&n); err != nil {
		t.Fatalf("count app_push_delivery (%s, %s): %v", tokenID, state, err)
	}
	return n
}

func expectApprovalFrame(t *testing.T, sub *turn.HubSubscription, wantType, wantTokenID string) {
	t.Helper()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	for {
		select {
		case frame := <-sub.Frames():
			if frame.Stream != turn.HubStreamApproval || frame.Type != wantType {
				continue
			}
			var payload struct {
				TokenID string `json:"token_id"`
			}
			if err := json.Unmarshal(frame.Payload, &payload); err == nil && payload.TokenID == wantTokenID {
				return
			}
		case <-deadline.C:
			t.Fatalf("timed out waiting for %s frame for token %s", wantType, wantTokenID)
		}
	}
}

func TestExternalApprovalProducersEmitWSAndSupersedePush(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Date(2026, 12, 21, 17, 0, 0, 0, time.UTC)
	clock := durabletest.NewManualClock(now)

	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), durablesqlite.Schema(), appdevice.Schema(), nodes.Schema(), desktop.Schema())
	appStore, ownerDevID := seedPushEnabledOwnerDevice(t, db, clock.Now)
	push := appdevice.NewPushDispatcher(&appdevice.PushDispatcherOptions{
		DB:     db,
		Store:  appStore,
		Sender: noopPushSender{},
		Clock:  clock.Now,
		Logger: slog.New(slog.DiscardHandler),
	})
	hub := turn.NewSessionHub(turn.SessionHubOptions{})
	cardStore := durablesqlite.NewApprovalCardStore(db)
	accessCfg := principal.Default()
	bridge := newDurableApprovalBridge(cardStore, nil, nil, &accessCfg, nil, clock, slog.New(slog.DiscardHandler))
	bridge.appEnabled = true
	bridge.hub = hub
	bridge.push = push

	rt, err := durablesqlite.New(&durablesqlite.Options{
		DB:     db,
		Clock:  clock,
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("durablesqlite.New: %v", err)
	}
	resolver := durablesqlite.NewApprovalResolverWithOptions(&durablesqlite.ApprovalResolverOptions{
		DB:             db,
		Runtime:        rt,
		Clock:          clock,
		Closer:         bridge,
		UnlockVerifier: stubApprovalUnlockVerifier{},
	})

	t.Run("self_improve adapter broadcasts opened/settled and enqueues single push superseded on resolve", func(t *testing.T) {
		adapter := &selfImproveApprovalsAdapter{store: cardStore, bridge: bridge}
		card := &durable.ApprovalCard{
			TokenID:         "ext-si-tok-1",
			ApprovalID:      "self_improve:prop-1",
			Kind:            durable.ApprovalKindSelfImprove,
			RiskClass:       durable.ApprovalRiskTrustGrant,
			FreshApproval:   true,
			SessionID:       "self_improve:prop-1",
			TurnID:          "prop-1",
			ToolName:        "improve.decide",
			ToolVersion:     "v1",
			ArgumentsDigest: strings.Repeat("1", 64),
			Requester:       "self_improvement",
			RequesterClass:  string(principal.ClassOwner),
			PersonaID:       "main",
			Channel:         durable.ApprovalChannelApp,
			OwnerActor:      principal.OwnerID,
			CardText:        "Approve self-improvement proposal",
			State:           durable.ApprovalCardStatePending,
			CreatedAt:       now,
			ExpiresAt:       now.Add(time.Hour),
		}
		if err := adapter.OpenCard(ctx, card); err != nil {
			t.Fatalf("OpenCard: %v", err)
		}
		if got := countPushDeliveries(ctx, t, db, card.TokenID, appdevice.PushStatePending); got != 1 {
			t.Fatalf("pending push deliveries after self_improve open = %d, want 1", got)
		}

		sub := hub.Subscribe(ctx, principal.OwnerID, "", 0)
		defer sub.Close()
		if _, err := resolver.Resolve(ctx, &durable.ResolveApprovalCardRequest{
			TokenID:     card.TokenID,
			Action:      durable.ApprovalActionApprove,
			Channel:     durable.ApprovalChannelApp,
			Actor:       principal.OwnerID,
			DeviceID:    "dev-owner-1",
			UnlockProof: &durable.ApprovalUnlockProof{Nonce: "n1", SigFormat: appdevice.SigFormatEd25519, SignatureB64: "sig"},
		}); err != nil {
			t.Fatalf("Resolve self_improve: %v", err)
		}
		expectApprovalFrame(t, sub, "approval.settled", card.TokenID)
		if got := countPushDeliveries(ctx, t, db, card.TokenID, appdevice.PushStateSuperseded); got != 1 {
			t.Fatalf("superseded push deliveries after self_improve resolve = %d, want 1", got)
		}

		cardLive := *card
		cardLive.TokenID = "ext-si-tok-2"
		cardLive.ApprovalID = "self_improve:prop-2"
		if err := adapter.OpenCard(ctx, &cardLive); err != nil {
			t.Fatalf("OpenCard live: %v", err)
		}
		expectApprovalFrame(t, sub, "approval.opened", cardLive.TokenID)
	})

	t.Run("desktop policy grant emits approval.opened and supersedes push on expiry", func(t *testing.T) {
		desktopStore, err := desktop.NewStore(db)
		if err != nil {
			t.Fatalf("desktop.NewStore: %v", err)
		}
		desktopSvc, err := desktop.NewService(&desktop.ServiceDeps{
			Config:           desktop.Default(),
			Store:            desktopStore,
			ApprovalCards:    cardStore,
			OnApprovalOpened: bridge.NotifyExternalCardOpened,
			Hub:              hub,
			Logger:           slog.New(slog.DiscardHandler),
			Now:              clock.Now,
		})
		if err != nil {
			t.Fatalf("desktop.NewService: %v", err)
		}

		pending, err := desktopSvc.RequestNodePolicyUpdate(ctx, &desktop.NodePolicy{
			DeviceID:       "dev-desktop-1",
			OwnerID:        principal.OwnerID,
			AllowedApps:    []string{"Firefox"},
			ManifestSHA256: strings.Repeat("d", 64),
		})
		if err != nil {
			t.Fatalf("RequestNodePolicyUpdate: %v", err)
		}
		if got := countPushDeliveries(ctx, t, db, pending.TokenID, appdevice.PushStatePending); got != 1 {
			t.Fatalf("pending push deliveries after desktop open = %d, want 1", got)
		}

		sub := hub.Subscribe(ctx, principal.OwnerID, "", 0)
		defer sub.Close()
		transitioned, _, err := resolver.ExpireOrCancel(ctx, pending.TokenID, durable.ApprovalCardStateExpired, now.Add(20*time.Minute))
		if err != nil || !transitioned {
			t.Fatalf("ExpireOrCancel desktop policy = (%v, %v), want (true, nil)", transitioned, err)
		}
		expectApprovalFrame(t, sub, "approval.settled", pending.TokenID)
		if got := countPushDeliveries(ctx, t, db, pending.TokenID, appdevice.PushStateSuperseded); got != 1 {
			t.Fatalf("superseded push deliveries after desktop expiry = %d, want 1", got)
		}

		pendingLive, err := desktopSvc.RequestNodePolicyUpdate(ctx, &desktop.NodePolicy{
			DeviceID:       "dev-desktop-2",
			OwnerID:        principal.OwnerID,
			AllowedApps:    []string{"Terminal"},
			ManifestSHA256: strings.Repeat("e", 64),
		})
		if err != nil {
			t.Fatalf("RequestNodePolicyUpdate live: %v", err)
		}
		expectApprovalFrame(t, sub, "approval.opened", pendingLive.TokenID)
	})

	t.Run("nodes enable and workspace approval cards emit WS and supersede push", func(t *testing.T) {
		nodeStore, err := nodes.NewStore(db, nodes.StoreOptions{
			ApprovalCards:    cardStore,
			OnApprovalOpened: bridge.NotifyExternalCardOpened,
			Clock:            clock.Now,
		})
		if err != nil {
			t.Fatalf("nodes.NewStore: %v", err)
		}
		if _, err := nodeStore.UpsertHello(ctx, ownerDevID, principal.OwnerID, &nodes.NodeManifest{
			ProtocolVersion:   nodes.ProtocolVersionV1,
			NodeClass:         nodes.NodeClassDesktop,
			OSPlatform:        "linux",
			DeviceRole:        nodes.RoleExecutor,
			RemoteExecEnabled: true,
			Capabilities: []nodes.ManifestCapability{
				{ID: nodes.CapCameraCapture, OSSupported: true, OSPermission: nodes.OSPermGranted},
			},
			ExecutionProfile: &nodes.ExecutionProfile{
				SandboxPosture:     "host_os_core",
				MaxConcurrentTasks: 2,
				Workspaces: []nodes.ExecutionWorkspace{
					{Alias: "repo", Label: "Repo", RootPath: "/tmp/repo", ReadOnly: false},
				},
			},
		}); err != nil {
			t.Fatalf("UpsertHello: %v", err)
		}

		_, capCard, err := nodeStore.CreateEnableRequest(ctx, ownerDevID, nodes.CapCameraCapture, nodes.PolicyAskEachTime, nil, principal.OwnerID)
		if err != nil {
			t.Fatalf("CreateEnableRequest: %v", err)
		}
		if got := countPushDeliveries(ctx, t, db, capCard.TokenID, appdevice.PushStatePending); got != 1 {
			t.Fatalf("pending push deliveries after node cap open = %d, want 1", got)
		}

		sub := hub.Subscribe(ctx, principal.OwnerID, "", 0)
		defer sub.Close()
		transitioned, _, err := resolver.ExpireOrCancel(ctx, capCard.TokenID, durable.ApprovalCardStateCancelled, now.Add(time.Minute))
		if err != nil || !transitioned {
			t.Fatalf("ExpireOrCancel node cap = (%v, %v), want (true, nil)", transitioned, err)
		}
		expectApprovalFrame(t, sub, "approval.settled", capCard.TokenID)
		if got := countPushDeliveries(ctx, t, db, capCard.TokenID, appdevice.PushStateSuperseded); got != 1 {
			t.Fatalf("superseded push deliveries after node cap cancel = %d, want 1", got)
		}

		_, wsCard, err := nodeStore.CreateWorkspaceApprovalRequest(ctx, ownerDevID, "repo", principal.OwnerID)
		if err != nil {
			t.Fatalf("CreateWorkspaceApprovalRequest: %v", err)
		}
		expectApprovalFrame(t, sub, "approval.opened", wsCard.TokenID)
	})
}
