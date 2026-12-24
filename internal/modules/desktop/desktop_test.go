package desktop

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"database/sql"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	nodedesktop "github.com/anggasct/aura/internal/nodeclient/desktop"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type memoryBackend struct {
	mu           sync.Mutex
	snap         *AccessibilitySnapshot
	capture      *MaskedCapture
	actions      []ActionRequest
	secrets      []SecretInjectRequest
	aborted      bool
	abortReason  string
	closed       bool
	performErr   error
	captureSeq   int
	captureHooks []func(int) *MaskedCapture
}

func (b *memoryBackend) Start(_ context.Context, req *StartBackendRequest) (BackendSession, error) {
	return BackendSession{
		SessionID:     req.SessionID,
		Target:        req.Target,
		DeviceID:      req.DeviceID,
		DisplayWidth:  1280,
		DisplayHeight: 800,
		StartedAt:     time.Now().UTC(),
	}, nil
}

func (b *memoryBackend) Inspect(_ context.Context, _ string) (*AccessibilitySnapshot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.snap == nil {
		return &AccessibilitySnapshot{DisplayWidth: 1280, DisplayHeight: 800}, nil
	}
	cp := *b.snap
	return &cp, nil
}

func (b *memoryBackend) CaptureMasked(_ context.Context, _ string) (*MaskedCapture, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.captureSeq++
	if len(b.captureHooks) > 0 {
		return b.captureHooks[0](b.captureSeq), nil
	}
	if b.capture != nil {
		cp := *b.capture
		return &cp, nil
	}
	img := makeSolidImage(40, 40, color.NRGBA{R: 120, G: 130, B: 140, A: 255})
	capture, err := EncodeMaskedPNG(img, nil, 1<<20)
	if err != nil {
		return nil, err
	}
	return capture, nil
}

func (b *memoryBackend) PerformAction(_ context.Context, req *ActionRequest) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.performErr != nil {
		return b.performErr
	}
	b.actions = append(b.actions, *req)
	return nil
}

func (b *memoryBackend) InjectSecret(_ context.Context, req *SecretInjectRequest) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	cp := *req
	cp.PlaintextBytes = append([]byte(nil), req.PlaintextBytes...)
	cp.SealedPayload = append([]byte(nil), req.SealedPayload...)
	b.secrets = append(b.secrets, cp)
	return nil
}

func (b *memoryBackend) SubscribePreview(_ context.Context, _ string, _ int) (<-chan PreviewFrame, error) {
	ch := make(chan PreviewFrame)
	close(ch)
	return ch, nil
}

func (b *memoryBackend) Abort(_ context.Context, _, reason string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.aborted = true
	b.abortReason = reason
	return nil
}

func (b *memoryBackend) Close(_ context.Context, _ string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	return nil
}

type staticNodeInspector struct {
	mu     sync.Mutex
	status NodeDeviceStatus
}

func (i *staticNodeInspector) InspectDesktopNode(_ context.Context, _ string) (NodeDeviceStatus, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.status, nil
}

type staticVaultResolver struct {
	values map[string]string
}

func (v *staticVaultResolver) LookupVaultSecret(_ context.Context, name string) ([]byte, error) {
	raw, ok := v.values[name]
	if !ok {
		return nil, Errorf(ErrorCodePolicyDenied, "secret not found")
	}
	return []byte(raw), nil
}

type staticSecretScreen struct {
	secrets []string
}

func (s staticSecretScreen) Contains(text string) bool {
	for _, sec := range s.secrets {
		if sec != "" && strings.Contains(text, sec) {
			return true
		}
	}
	return false
}

func (s staticSecretScreen) Snapshot(_ context.Context) (secret.Screen, error) {
	return s, nil
}

type staticResolver struct {
	ips map[string][]net.IP
}

func (r staticResolver) LookupIP(_ context.Context, host string) ([]net.IP, error) {
	if ips, ok := r.ips[host]; ok {
		return ips, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: host}
}

func makeSolidImage(w, h int, c color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetNRGBA(x, y, c)
		}
	}
	return img
}

func openTestDB(t *testing.T) (*sql.DB, storage.ArtifactStore) {
	t.Helper()
	dbPath := t.TempDir() + "/desktop.db"
	db, err := sqlite.Open(t.Context(), dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	migrations, err := sqlite.History(
		turnstore.Schema(),
		storage.Schema(),
		appdevice.Schema(),
		Schema(),
	)
	if err != nil {
		t.Fatalf("sqlite.History: %v", err)
	}
	if err := sqlite.Migrate(t.Context(), db, migrations); err != nil {
		t.Fatalf("sqlite.Migrate: %v", err)
	}

	now := time.Now().UTC().Format(utcNanoLayout)
	_, err = db.ExecContext(t.Context(), `
		INSERT INTO app_device (
			id, owner_id, principal_id, principal_class, name, platform,
			public_key_alg, public_key_b64, capabilities_json, secret_sha256,
			credential_version, paired_at, last_seen_at, idle_expires_at
		) VALUES ('dev000000001', 'owner-1', 'owner-1', 'owner', 'MacBook', 'macos',
			'ed25519', 'AAAA', '["desktop-use"]', '0000000000000000000000000000000000000000000000000000000000000000',
			1, ?, ?, ?)
	`, now, now, now)
	if err != nil {
		t.Fatalf("seed app_device: %v", err)
	}
	if err := turnstore.NewSessionService(db).Create(t.Context(), &turn.Session{
		ID:      "conv-audit",
		AgentID: "default",
		OwnerID: "owner-1",
	}); err != nil {
		t.Fatalf("seed turn session: %v", err)
	}

	artStore := storage.NewArtifactStore(db, t.TempDir()+"/artifacts", storage.DefaultArtifactQuotaBytes)
	return db, artStore
}

func TestDesktopVirtualSandboxContainmentAndEgress(t *testing.T) {
	t.Parallel()

	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	mediator := NewSOCKS5Mediator(staticResolver{
		ips: map[string][]net.IP{
			"internal.local": {net.ParseIP("127.0.0.1")},
			"metadata.local": {net.ParseIP("169.254.169.254")},
			"private.local":  {net.ParseIP("10.0.0.5")},
		},
	}, []int{443}, []string{"allowed.example"})

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _ = mediator.Serve(ctx, ln) }()
	defer func() { _ = mediator.Close() }()

	sendSOCKS5 := func(cmd byte, host string, port uint16) byte {
		t.Helper()
		var dialer net.Dialer
		c, dialErr := dialer.DialContext(t.Context(), "tcp", ln.Addr().String())
		if dialErr != nil {
			t.Fatalf("dial socks5: %v", dialErr)
		}
		defer func() { _ = c.Close() }()
		_, _ = c.Write([]byte{socks5Version, 1, socks5AuthNone})
		var authResp [2]byte
		if _, err := io.ReadFull(c, authResp[:]); err != nil {
			t.Fatalf("read auth resp: %v", err)
		}
		req := []byte{socks5Version, cmd, 0x00, socks5AtypDomain, byte(len(host))}
		req = append(req, host...)
		var pBuf [2]byte
		binary.BigEndian.PutUint16(pBuf[:], port)
		req = append(req, pBuf[:]...)
		_, _ = c.Write(req)
		var rep [10]byte
		if _, err := io.ReadFull(c, rep[:]); err != nil {
			t.Fatalf("read socks5 reply: %v", err)
		}
		return rep[1]
	}

	if rep := sendSOCKS5(0x03, "allowed.example", 443); rep != socks5RepCmdNotSupp {
		t.Fatalf("expected UDP ASSOCIATE rejected with 0x07, got %#x", rep)
	}
	if rep := sendSOCKS5(0x02, "allowed.example", 443); rep != socks5RepCmdNotSupp {
		t.Fatalf("expected BIND rejected with 0x07, got %#x", rep)
	}
	if rep := sendSOCKS5(socks5CmdConnect, "allowed.example", 22); rep != socks5RepNotAllowed {
		t.Fatalf("expected disallowed port 22 rejected, got %#x", rep)
	}
	if rep := sendSOCKS5(socks5CmdConnect, "internal.local", 443); rep != socks5RepNotAllowed {
		t.Fatalf("expected loopback host rejected, got %#x", rep)
	}
	if rep := sendSOCKS5(socks5CmdConnect, "metadata.local", 443); rep != socks5RepNotAllowed {
		t.Fatalf("expected metadata IP rejected, got %#x", rep)
	}
	if rep := sendSOCKS5(socks5CmdConnect, "private.local", 443); rep != socks5RepNotAllowed {
		t.Fatalf("expected RFC1918 IP rejected, got %#x", rep)
	}
}

func TestDesktopLiveNodeFiveGateOptInAndAllowlist(t *testing.T) {
	t.Parallel()

	db, _ := openTestDB(t)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := Default()
	cfg.Enabled = true
	cfg.LiveNode.Enabled = true

	manifestHash := strings.Repeat("a", 64)
	inspector := &staticNodeInspector{
		status: NodeDeviceStatus{
			DeviceID:                 "dev000000001",
			OwnerID:                  "owner-1",
			Active:                   true,
			HasDesktopUseCapability:  true,
			ManifestSHA256:           manifestHash,
			AccessibilityPermission:  "granted",
			ScreenRecordingPerm:      "granted",
			ScreenUnlocked:           true,
			InputMonitoringAvailable: true,
		},
	}
	nodeBackend := &memoryBackend{
		snap: &AccessibilitySnapshot{
			FocusedAppID: "org.gnucash.GnuCash",
			Nodes:        []A11yNode{{RefID: "n_1", Role: "tab", Name: "Accounts", AppID: "org.gnucash.GnuCash"}},
		},
	}

	svc, err := NewService(&ServiceDeps{
		Config:        cfg,
		Store:         store,
		NodeBackend:   nodeBackend,
		NodeInspector: inspector,
		TaintRecorder: &fakeTaintRecorder{},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	if _, err := svc.SetNodePolicy(t.Context(), &NodePolicy{
		DeviceID:       "dev000000001",
		OwnerID:        "owner-1",
		OwnerEnabled:   true,
		AllowedApps:    []string{"*"},
		ManifestSHA256: manifestHash,
	}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("wildcard allowed_apps must be rejected, got %v", err)
	}

	if _, err := svc.SetNodePolicy(t.Context(), &NodePolicy{
		DeviceID:              "dev000000001",
		OwnerID:               "owner-1",
		OwnerEnabled:          true,
		AllowedApps:           []string{"org.gnucash.GnuCash"},
		ManifestSHA256:        manifestHash,
		RequireScreenUnlocked: true,
	}); err != nil {
		t.Fatalf("SetNodePolicy: %v", err)
	}

	for _, origin := range []string{"schedule", "child", "workflow", "proactive"} {
		_, err := svc.StartSession(t.Context(), &StartSessionInput{
			OwnerID: "owner-1", ConversationSessionID: "conv-1",
			Target: TargetNode, DeviceID: "dev000000001", FreshApproved: true,
			Origin: origin, IsOwnerPersona: true,
		})
		if !fault.HasCode(err, ErrorCodePolicyDenied) {
			t.Fatalf("origin %q must be denied, got %v", origin, err)
		}
	}

	if _, err := svc.StartSession(t.Context(), &StartSessionInput{
		OwnerID: "owner-1", ConversationSessionID: "conv-1",
		Target: TargetNode, DeviceID: "dev000000001", FreshApproved: true,
		Origin: "direct", IsOwnerPersona: false,
	}); !fault.HasCode(err, ErrorCodePolicyDenied) {
		t.Fatalf("non-owner persona must be denied, got %v", err)
	}

	inspector.status.ScreenUnlocked = false
	if _, err := svc.StartSession(t.Context(), &StartSessionInput{
		OwnerID: "owner-1", ConversationSessionID: "conv-1",
		Target: TargetNode, DeviceID: "dev000000001", FreshApproved: true,
		Origin: "direct", IsOwnerPersona: true,
	}); !fault.HasCode(err, ErrorCodeDeviceLocked) {
		t.Fatalf("locked screen must fail with desktop_device_locked, got %v", err)
	}
	inspector.status.ScreenUnlocked = true

	inspector.status.ManifestSHA256 = strings.Repeat("b", 64)
	if _, err := svc.StartSession(t.Context(), &StartSessionInput{
		OwnerID: "owner-1", ConversationSessionID: "conv-1",
		Target: TargetNode, DeviceID: "dev000000001", FreshApproved: true,
		Origin: "direct", IsOwnerPersona: true,
	}); !fault.HasCode(err, ErrorCodeManifestDrift) {
		t.Fatalf("manifest drift must fail with desktop_manifest_drift, got %v", err)
	}
	inspector.status.ManifestSHA256 = manifestHash

	inspector.status.HasDesktopUseCapability = false
	if _, err := svc.StartSession(t.Context(), &StartSessionInput{
		OwnerID: "owner-1", ConversationSessionID: "conv-1",
		Target: TargetNode, DeviceID: "dev000000001", FreshApproved: true,
		Origin: "direct", IsOwnerPersona: true,
	}); !fault.HasCode(err, ErrorCodePolicyDenied) {
		t.Fatalf("missing desktop-use capability must fail with desktop_policy_denied, got %v", err)
	}
	inspector.status.HasDesktopUseCapability = true

	sess, err := svc.StartSession(t.Context(), &StartSessionInput{
		OwnerID: "owner-1", ConversationSessionID: "conv-1",
		Target: TargetNode, Mode: ModeCopilot, DeviceID: "dev000000001", FreshApproved: true,
		Origin: "direct", IsOwnerPersona: true,
	})
	if err != nil {
		t.Fatalf("StartSession with all 5 gates passing: %v", err)
	}

	if err := svc.Navigate(t.Context(), &ActionRequest{
		SessionID: sess.ID, ActionKind: "click", NodeRefID: "n_1", TargetAppID: "com.forbidden.App",
	}); !fault.HasCode(err, ErrorCodeAppNotAllowed) {
		t.Fatalf("non-allowed app must fail with desktop_app_not_allowed, got %v", err)
	}
}

func TestDesktopA11yPrimaryAndPasswordMasking(t *testing.T) {
	t.Parallel()

	snap := &AccessibilitySnapshot{
		DisplayWidth:  100,
		DisplayHeight: 100,
		FocusedAppID:  "com.allowed.App",
		Nodes: []A11yNode{
			{RefID: "n_1", Role: "text", Name: "SuperSecretValue", AppID: "com.allowed.App", PasswordField: true, Bounds: image.Rect(10, 10, 30, 20)},
			{RefID: "n_2", Role: "window", Name: "PrivateMail", AppID: "com.other.Mail", Bounds: image.Rect(50, 50, 80, 80)},
		},
	}

	sanitized := SanitizeAndBoundSnapshot(snap, 250, 12, 48<<10)
	if sanitized.Nodes[0].Name != "[redacted]" {
		t.Fatalf("password field name must be redacted, got %q", sanitized.Nodes[0].Name)
	}

	rects := CollectMaskRects(snap, []string{"com.allowed.App"}, 4)
	img := makeSolidImage(100, 100, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
	capture, err := EncodeMaskedPNG(img, rects, 1<<20)
	if err != nil {
		t.Fatalf("EncodeMaskedPNG: %v", err)
	}
	if capture.MaskedCount != 2 {
		t.Fatalf("expected 2 masked rects, got %d", capture.MaskedCount)
	}
	decoded, err := png.Decode(bytes.NewReader(capture.PNGBytes))
	if err != nil {
		t.Fatalf("png.Decode: %v", err)
	}
	r, g, b, a := decoded.At(15, 15).RGBA()
	if r != 0 || g != 0 || b != 0 || a != 65535 {
		t.Fatalf("password rect not masked opaque black: rgba=(%d,%d,%d,%d)", r, g, b, a)
	}
	r2, g2, b2, a2 := decoded.At(65, 65).RGBA()
	if r2 != 0 || g2 != 0 || b2 != 0 || a2 != 65535 {
		t.Fatalf("non-allowed window rect not masked opaque black: rgba=(%d,%d,%d,%d)", r2, g2, b2, a2)
	}
}

func TestDesktopCommitClassifierAndL0ApprovalCard(t *testing.T) {
	t.Parallel()

	cls := NewCommitClassifier()
	baseSnap := &AccessibilitySnapshot{
		FocusedAppID: "org.gnucash.GnuCash",
		Nodes: []A11yNode{
			{RefID: "n_nav", Role: "tab", Name: "Reports", AppID: "org.gnucash.GnuCash", Bounds: image.Rect(5, 5, 25, 15)},
			{RefID: "n_pay", Role: "button", Name: "Confirm Payment", AppID: "org.gnucash.GnuCash", Bounds: image.Rect(10, 10, 30, 20)},
			{RefID: "n_del", Role: "button", Name: "Delete Account", AppID: "org.gnucash.GnuCash"},
			{RefID: "n_pwd", Role: "entry", Name: "Password", PasswordField: true, AppID: "org.gnucash.GnuCash"},
			{RefID: "n_file", Role: "file_chooser", Name: "Upload CSV", AppID: "org.gnucash.GnuCash"},
		},
	}

	if res := cls.Classify(&ActionRequest{ActionKind: "click", NodeRefID: "n_nav"}, baseSnap); res.IsCommitStep {
		t.Fatalf("expected non-commit tab click to pass, got %+v", res)
	}

	commitCases := []struct {
		name string
		req  ActionRequest
		snap *AccessibilitySnapshot
	}{
		{name: "raw_coordinates", req: ActionRequest{ActionKind: "click", X: 100, Y: 200}, snap: baseSnap},
		{name: "pay_keyword", req: ActionRequest{ActionKind: "click", NodeRefID: "n_pay"}, snap: baseSnap},
		{name: "delete_keyword", req: ActionRequest{ActionKind: "click", NodeRefID: "n_del"}, snap: baseSnap},
		{name: "password_field", req: ActionRequest{ActionKind: "click", NodeRefID: "n_pwd"}, snap: baseSnap},
		{name: "file_chooser", req: ActionRequest{ActionKind: "click", NodeRefID: "n_file"}, snap: baseSnap},
		{name: "ctrl_enter", req: ActionRequest{ActionKind: "key", NodeRefID: "n_nav", KeyCombo: "Ctrl+Enter"}, snap: baseSnap},
		{name: "terminal_app", req: ActionRequest{ActionKind: "click", NodeRefID: "n_nav"}, snap: &AccessibilitySnapshot{FocusedAppID: "org.gnome.Terminal", Nodes: baseSnap.Nodes}},
		{name: "polkit_dialog", req: ActionRequest{ActionKind: "click", NodeRefID: "n_nav"}, snap: &AccessibilitySnapshot{FocusedWindow: "polkit authentication", Nodes: baseSnap.Nodes}},
	}
	for _, tc := range commitCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res := cls.Classify(&tc.req, tc.snap)
			if !res.IsCommitStep {
				t.Fatalf("expected %s to be classified as commit step", tc.name)
			}
		})
	}

	cat := Catalog()
	var commitDesc *operation.Descriptor
	for i := range cat.Descriptors {
		if cat.Descriptors[i].ID == OpCommit {
			commitDesc = &cat.Descriptors[i]
			break
		}
	}
	if commitDesc == nil {
		t.Fatal("desktop.commit descriptor missing")
	}
	if commitDesc.Risk != operation.RiskDestructive || !commitDesc.FreshApproval || !commitDesc.Preview || commitDesc.Confirmation != operation.ConfirmPreviewUntilApply {
		t.Fatalf("desktop.commit descriptor missing L0 approval guarantees: %+v", commitDesc)
	}

	ops := NewOperations(nil)
	for _, b := range ops.Bindings() {
		if b.ID == OpCommit {
			dec, err := b.DynamicPolicy(t.Context(), &operation.Call{
				Caller: operation.Caller{Class: principal.ClassOwner, Origin: "direct"},
			})
			if err != nil {
				t.Fatalf("DynamicPolicy: %v", err)
			}
			if dec.Outcome != operation.PolicyRequireApproval || !dec.FreshApproval || !dec.NoStandingGrant {
				t.Fatalf("desktop.commit dynamic policy must enforce fresh approval & no standing grant: %+v", dec)
			}
		}
	}
}

func TestDesktopVaultSecretInjectionZeroLeak(t *testing.T) {
	t.Parallel()

	db, _ := openTestDB(t)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	devPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}

	const secretVal = "TopSecretVaultPass#9942!"
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))

	cfg := Default()
	cfg.Enabled = true
	cfg.LiveNode.Enabled = true
	manifestHash := strings.Repeat("c", 64)

	nodeBackend := &memoryBackend{
		snap: &AccessibilitySnapshot{
			FocusedAppID: "org.gnucash.GnuCash",
			Nodes: []A11yNode{
				{RefID: "n_pwd", Role: "entry", Name: "Password", PasswordField: true, AppID: "org.gnucash.GnuCash"},
				{RefID: "n_txt", Role: "entry", Name: "Memo", Editable: true, AppID: "org.gnucash.GnuCash"},
			},
		},
	}
	inspector := &staticNodeInspector{
		status: NodeDeviceStatus{
			DeviceID:                 "dev000000001",
			OwnerID:                  "owner-1",
			Active:                   true,
			HasDesktopUseCapability:  true,
			ManifestSHA256:           manifestHash,
			AccessibilityPermission:  "granted",
			ScreenRecordingPerm:      "granted",
			ScreenUnlocked:           true,
			InputMonitoringAvailable: true,
			EncryptionPublicKey:      devPriv.PublicKey().Bytes(),
		},
	}

	svc, err := NewService(&ServiceDeps{
		Config:        cfg,
		Store:         store,
		NodeBackend:   nodeBackend,
		NodeInspector: inspector,
		SecretSource:  staticSecretScreen{secrets: []string{secretVal}},
		VaultResolver: &staticVaultResolver{values: map[string]string{"bank_login": secretVal}},
		TaintRecorder: &fakeTaintRecorder{},
		Logger:        logger,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	_, err = svc.SetNodePolicy(t.Context(), &NodePolicy{
		DeviceID: "dev000000001", OwnerID: "owner-1", OwnerEnabled: true,
		AllowedApps: []string{"org.gnucash.GnuCash"}, ManifestSHA256: manifestHash, RequireScreenUnlocked: true,
	})
	if err != nil {
		t.Fatalf("SetNodePolicy: %v", err)
	}

	sess, err := svc.StartSession(t.Context(), &StartSessionInput{
		OwnerID: "owner-1", ConversationSessionID: "conv-1",
		Target: TargetNode, Mode: ModeCopilot, DeviceID: "dev000000001", FreshApproved: true,
		Origin: "direct", IsOwnerPersona: true,
	})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}

	if err := svc.Type(t.Context(), &ActionRequest{
		SessionID: sess.ID, NodeRefID: "n_txt", Text: "password is " + secretVal,
	}); !fault.HasCode(err, ErrorCodeSecretInPlaintext) {
		t.Fatalf("expected desktop_secret_in_plaintext for vault secret, got %v", err)
	}

	if err := svc.Type(t.Context(), &ActionRequest{
		SessionID: sess.ID, NodeRefID: "n_txt", Text: "AKIAIOSFODNN7EXAMPLE",
	}); !fault.HasCode(err, ErrorCodeSecretInPlaintext) {
		t.Fatalf("expected desktop_secret_in_plaintext for credential pattern, got %v", err)
	}

	if err := svc.TypeSecret(t.Context(), &TypeSecretInput{
		SessionID: sess.ID, NodeRefID: "n_pwd", SecretRef: "env://MY_PASS", FreshApproved: true,
	}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("env:// ref must be rejected, got %v", err)
	}

	if err := svc.TypeSecret(t.Context(), &TypeSecretInput{
		SessionID:       sess.ID,
		EffectIntentID:  "intent_secret_1",
		ApprovalTokenID: "apv_1",
		NodeRefID:       "n_pwd",
		TargetAppID:     "org.gnucash.GnuCash",
		SecretRef:       "vault://bank_login",
		FreshApproved:   true,
	}); err != nil {
		t.Fatalf("TypeSecret: %v", err)
	}

	if len(nodeBackend.secrets) != 1 {
		t.Fatalf("expected 1 secret injection, got %d", len(nodeBackend.secrets))
	}
	injected := nodeBackend.secrets[0]
	if len(injected.PlaintextBytes) != 0 {
		t.Fatal("live node injection must never send plaintext bytes")
	}
	opened, err := nodedesktop.OpenSecretEnvelope(devPriv, "intent_secret_1", "dev000000001", injected.SealedPayload)
	if err != nil {
		t.Fatalf("OpenSecretEnvelope: %v", err)
	}
	defer clear(opened)
	if string(opened) != secretVal {
		t.Fatalf("decrypted secret mismatch")
	}

	if strings.Contains(logBuf.String(), secretVal) {
		t.Fatal("secret leaked into logs")
	}
	audits, err := svc.ListAudit(t.Context(), sess.ID, 50)
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	for _, a := range audits {
		if strings.Contains(a.TargetSummaryRedacted, secretVal) {
			t.Fatal("secret leaked into audit trail")
		}
	}
}

func TestDesktopUntrustedContentSessionTaint(t *testing.T) {
	t.Parallel()

	if !turn.IsValidTaintSource(turn.TaintSourceDesktop) || !turn.IsRequestTaintSource(turn.TaintSourceDesktop) {
		t.Fatal("TaintSourceDesktop must be registered as a valid request taint source")
	}
	mark := turn.TaintMark{Source: turn.TaintSourceDesktop, Detail: "virtual:org.gnucash.GnuCash"}
	if !strings.Contains(mark.Label(), "desktop screen content") {
		t.Fatalf("unexpected taint label: %q", mark.Label())
	}

	cat := Catalog()
	mustTaint := map[string]bool{
		OpInspect:    true,
		OpScreenshot: true,
		OpNavigate:   true,
		OpType:       true,
		OpTypeSecret: true,
		OpCommit:     true,
	}
	for _, d := range cat.Descriptors {
		if mustTaint[d.ID] && !d.UntrustedOutput {
			t.Fatalf("operation %s must set UntrustedOutput=true", d.ID)
		}
	}
}

func TestDesktopDoomLoopRateLimitAndUnexpectedDialog(t *testing.T) {
	t.Parallel()

	db, _ := openTestDB(t)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := Default()
	cfg.Enabled = true
	cfg.Safety.MaxStepsPerSession = 5
	cfg.Safety.MaxActionsPerMinute = 10
	cfg.Safety.DoomLoopWindow = 5
	cfg.Safety.DoomLoopRepeatLimit = 3

	vBackend := &memoryBackend{
		snap: &AccessibilitySnapshot{
			FocusedAppID: "org.app.Demo",
			Nodes:        []A11yNode{{RefID: "n_1", Role: "tab", Name: "Home", AppID: "org.app.Demo"}},
		},
	}

	svc, err := NewService(&ServiceDeps{
		Config:         cfg,
		Store:          store,
		VirtualBackend: vBackend,
		TaintRecorder:  &fakeTaintRecorder{},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	sess, err := svc.StartSession(t.Context(), &StartSessionInput{
		OwnerID: "owner-1", ConversationSessionID: "conv-1",
		Target: TargetVirtual, Origin: "direct", IsOwnerPersona: true,
	})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}

	for i := range 2 {
		if err := svc.Navigate(t.Context(), &ActionRequest{SessionID: sess.ID, ActionKind: "click", NodeRefID: "n_1"}); err != nil {
			t.Fatalf("step %d unexpected error: %v", i, err)
		}
	}
	if err := svc.Navigate(t.Context(), &ActionRequest{SessionID: sess.ID, ActionKind: "click", NodeRefID: "n_1"}); !fault.HasCode(err, ErrorCodeDoomLoopDetected) {
		t.Fatalf("expected desktop_doom_loop_detected on 3rd no-delta repeat, got %v", err)
	}

	rec, _, err := svc.GetSession(t.Context(), sess.ID)
	if err != nil || rec.State != StatePausedDoomLoop {
		t.Fatalf("expected state paused_doom_loop, got %s (err=%v)", rec.State, err)
	}

	if _, err := svc.ResumeSession(t.Context(), sess.ID); err != nil {
		t.Fatalf("ResumeSession: %v", err)
	}
	vBackend.mu.Lock()
	vBackend.snap.UnexpectedModal = true
	vBackend.mu.Unlock()
	if err := svc.Navigate(t.Context(), &ActionRequest{SessionID: sess.ID, ActionKind: "click", NodeRefID: "n_1"}); !fault.HasCode(err, ErrorCodeUnexpectedDialog) {
		t.Fatalf("expected desktop_unexpected_dialog, got %v", err)
	}
	rec, _, _ = svc.GetSession(t.Context(), sess.ID)
	if rec.State != StatePausedUnexpectedDialog {
		t.Fatalf("expected state paused_unexpected_dialog, got %s", rec.State)
	}

	if _, err := svc.ResumeSession(t.Context(), sess.ID); err != nil {
		t.Fatalf("ResumeSession: %v", err)
	}
	vBackend.mu.Lock()
	vBackend.snap.UnexpectedModal = false
	vBackend.mu.Unlock()
	_ = svc.Navigate(t.Context(), &ActionRequest{SessionID: sess.ID, ActionKind: "click", NodeRefID: "n_1"})
	if err := svc.Navigate(t.Context(), &ActionRequest{SessionID: sess.ID, ActionKind: "click", NodeRefID: "n_1"}); !fault.HasCode(err, ErrorCodeStepLimitExceeded) {
		t.Fatalf("expected desktop_step_limit_exceeded after max steps, got %v", err)
	}
}

func TestDesktopAuditImmutabilityAndSchemaMigration(t *testing.T) {
	t.Parallel()

	cfg := Default()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Default().Validate(): %v", err)
	}

	db, artStore := openTestDB(t)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg.Enabled = true
	vBackend := &memoryBackend{
		snap: &AccessibilitySnapshot{
			FocusedAppID: "org.app.Demo",
			Nodes:        []A11yNode{{RefID: "n_submit", Role: "button", Name: "Submit", AppID: "org.app.Demo"}},
		},
	}

	svc, err := NewService(&ServiceDeps{
		Config:         cfg,
		Store:          store,
		VirtualBackend: vBackend,
		Artifacts:      artStore,
		TaintRecorder:  &fakeTaintRecorder{},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	sess, err := svc.StartSession(t.Context(), &StartSessionInput{
		OwnerID: "owner-1", ConversationSessionID: "conv-audit",
		Target: TargetVirtual, Origin: "direct", IsOwnerPersona: true,
	})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}

	if err := svc.Commit(t.Context(), &CommitActionInput{
		Action: ActionRequest{
			SessionID:      sess.ID,
			EffectIntentID: "eff_1",
			ActionKind:     "click",
			NodeRefID:      "n_submit",
		},
		ApprovalTokenID: "apv_token_1",
		FreshApproved:   true,
	}); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	entries, err := svc.ListAudit(t.Context(), sess.ID, 50)
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected 1 audit entry, got %d", len(entries))
	}
	e := entries[0]
	if e.EffectIntentID != "eff_1" || e.ApprovalTokenID != "apv_token_1" {
		t.Fatalf("audit linkage mismatch: %+v", e)
	}
	if e.PreScreenshotArtifactID == "" || e.PostScreenshotArtifactID == "" {
		t.Fatalf("expected before/after screenshot artifact IDs, got %+v", e)
	}

	_, updateErr := db.ExecContext(t.Context(), `UPDATE desktop_action_audit SET outcome = 'denied' WHERE id = ?`, e.ID)
	if updateErr == nil {
		t.Fatal("expected UPDATE on desktop_action_audit to abort via immutability trigger")
	}
}

type memoryApprovalCardStore struct {
	mu    sync.Mutex
	cards map[string]*durable.ApprovalCard
}

func (m *memoryApprovalCardStore) CreateCard(_ context.Context, card *durable.ApprovalCard) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cards == nil {
		m.cards = make(map[string]*durable.ApprovalCard)
	}
	cp := *card
	m.cards[card.ApprovalID] = &cp
	return nil
}

func (m *memoryApprovalCardStore) Get(_ context.Context, approvalID string) (durable.ApprovalCard, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.cards[approvalID]
	if !ok {
		return durable.ApprovalCard{}, Errorf(ErrorCodeSessionNotFound, "card not found")
	}
	return *c, nil
}

func TestDesktopReviewRegressions(t *testing.T) {
	t.Parallel()

	t.Run("policy_update_requires_device_grant_settlement", func(t *testing.T) {
		t.Parallel()
		db, _ := openTestDB(t)
		store, err := NewStore(db)
		if err != nil {
			t.Fatalf("NewStore: %v", err)
		}
		cardStore := &memoryApprovalCardStore{}
		cfg := Default()
		cfg.Enabled = true
		cfg.LiveNode.Enabled = true
		svc, err := NewService(&ServiceDeps{
			Config:        cfg,
			Store:         store,
			ApprovalCards: cardStore,
		})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}

		manifestHash := strings.Repeat("d", 64)
		pending, err := svc.RequestNodePolicyUpdate(t.Context(), &NodePolicy{
			DeviceID:       "dev000000001",
			OwnerID:        "owner-1",
			AllowedApps:    []string{"org.gnucash.GnuCash"},
			ManifestSHA256: manifestHash,
		})
		if err != nil {
			t.Fatalf("RequestNodePolicyUpdate: %v", err)
		}
		if pending.OwnerEnabled || pending.State != "pending_approval" {
			t.Fatalf("policy must stay pending before approval: %+v", pending)
		}
		if _, found, _ := store.GetNodePolicy(t.Context(), "dev000000001"); found {
			t.Fatal("policy must not be persisted enabled before settlement")
		}

		card, err := cardStore.Get(t.Context(), pending.ApprovalID)
		if err != nil {
			t.Fatalf("card missing: %v", err)
		}
		if card.Kind != durable.ApprovalKindDeviceGrant || !strings.HasPrefix(card.ApprovalID, DesktopPolicyApprovalPrefix) {
			t.Fatalf("unexpected approval card: %+v", card)
		}

		card.ResolvedBy = "owner-1"
		if err := svc.OnResolved(t.Context(), &card, "approved"); err != nil {
			t.Fatalf("OnResolved: %v", err)
		}
		pol, found, err := store.GetNodePolicy(t.Context(), "dev000000001")
		if err != nil || !found || !pol.OwnerEnabled || pol.ApprovalTokenID != card.TokenID {
			t.Fatalf("expected policy enabled after approval settlement, got %+v (found=%v, err=%v)", pol, found, err)
		}
	})

	t.Run("default_target_node_escalates_fresh_approval", func(t *testing.T) {
		t.Parallel()
		db, _ := openTestDB(t)
		store, _ := NewStore(db)
		cfg := Default()
		cfg.Enabled = true
		cfg.DefaultTarget = TargetNode
		svc, err := NewService(&ServiceDeps{Config: cfg, Store: store})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		ops := NewOperations(svc)
		dec, err := ops.policySessionStart(t.Context(), &operation.Call{
			Caller: operation.Caller{Class: principal.ClassOwner, Origin: "direct", PrincipalID: "owner-1"},
			Input:  []byte(`{"device_id":"dev000000001"}`),
		})
		if err != nil {
			t.Fatalf("policySessionStart: %v", err)
		}
		if dec.Outcome != operation.PolicyRequireApproval || !dec.FreshApproval || !dec.NoStandingGrant {
			t.Fatalf("omitted target with default_target=node must require fresh approval: %+v", dec)
		}
	})

	t.Run("owner_and_conversation_scoping_enforced", func(t *testing.T) {
		t.Parallel()
		db, _ := openTestDB(t)
		store, _ := NewStore(db)
		cfg := Default()
		cfg.Enabled = true
		vBackend := &memoryBackend{}
		svc, err := NewService(&ServiceDeps{Config: cfg, Store: store, VirtualBackend: vBackend, TaintRecorder: &fakeTaintRecorder{}})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		sess, err := svc.StartSession(t.Context(), &StartSessionInput{
			OwnerID: "owner-1", ConversationSessionID: "conv-1",
			Target: TargetVirtual, Origin: "direct", IsOwnerPersona: true,
		})
		if err != nil {
			t.Fatalf("StartSession: %v", err)
		}
		if _, err := svc.PauseSessionForOwner(t.Context(), "other-owner", sess.ID); !fault.HasCode(err, ErrorCodePolicyDenied) {
			t.Fatalf("wrong owner pause must fail closed, got %v", err)
		}
		if _, err := svc.AbortSessionForOwner(t.Context(), "other-owner", sess.ID, "app_api", "panic"); !fault.HasCode(err, ErrorCodePolicyDenied) {
			t.Fatalf("wrong owner abort must fail closed, got %v", err)
		}
		if _, err := svc.StopSessionForCaller(t.Context(), "owner-1", "conv-other", sess.ID, true); !fault.HasCode(err, ErrorCodePolicyDenied) {
			t.Fatalf("agent stop from different conversation must fail closed, got %v", err)
		}
		if _, err := svc.StopSessionForCaller(t.Context(), "owner-1", "conv-1", sess.ID, true); err != nil {
			t.Fatalf("matching owner and conversation stop failed: %v", err)
		}
	})

	t.Run("type_and_type_secret_node_and_app_guards", func(t *testing.T) {
		t.Parallel()
		db, _ := openTestDB(t)
		store, _ := NewStore(db)
		cfg := Default()
		cfg.Enabled = true
		vBackend := &memoryBackend{
			snap: &AccessibilitySnapshot{
				FocusedAppID: "org.gnome.Terminal",
				FocusedRefID: "n_pwd",
				Nodes: []A11yNode{
					{RefID: "n_btn", Role: "button", Name: "OK", Editable: false, AppID: "org.app.Demo"},
					{RefID: "n_pwd", Role: "entry", Name: "Password", Editable: true, PasswordField: true, AppID: "org.app.Demo"},
					{RefID: "n_txt", Role: "entry", Name: "Notes", Editable: true, PasswordField: false, AppID: "org.app.Demo"},
				},
			},
		}
		svc, err := NewService(&ServiceDeps{
			Config:         cfg,
			Store:          store,
			VirtualBackend: vBackend,
			VaultResolver:  &staticVaultResolver{values: map[string]string{"k": "v"}},
			TaintRecorder:  &fakeTaintRecorder{},
		})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		sess, err := svc.StartSession(t.Context(), &StartSessionInput{
			OwnerID: "owner-1", ConversationSessionID: "conv-1",
			Target: TargetVirtual, Origin: "direct", IsOwnerPersona: true,
		})
		if err != nil {
			t.Fatalf("StartSession: %v", err)
		}
		if err := svc.Type(t.Context(), &ActionRequest{SessionID: sess.ID, NodeRefID: "n_txt", Text: "rm -rf /"}); !fault.HasCode(err, ErrorCodeCommitStepRequired) {
			t.Fatalf("typing into terminal must fail with desktop_commit_step_required, got %v", err)
		}
		vBackend.mu.Lock()
		vBackend.snap.FocusedAppID = "org.app.Demo"
		vBackend.mu.Unlock()
		if err := svc.Type(t.Context(), &ActionRequest{SessionID: sess.ID, NodeRefID: "n_btn", Text: "hello"}); !fault.HasCode(err, ErrorCodeCommitStepRequired) {
			t.Fatalf("typing into non-editable node must fail closed, got %v", err)
		}
		if err := svc.Type(t.Context(), &ActionRequest{SessionID: sess.ID, NodeRefID: "n_txt", Text: "hello"}); !fault.HasCode(err, ErrorCodeSecretInPlaintext) {
			t.Fatalf("typing while password field focused must fail closed, got %v", err)
		}
		if err := svc.TypeSecret(t.Context(), &TypeSecretInput{
			SessionID: sess.ID, NodeRefID: "n_txt", SecretRef: "vault://k", FreshApproved: true,
		}); !fault.HasCode(err, ErrorCodePolicyDenied) {
			t.Fatalf("type_secret targeting non-password node must fail closed, got %v", err)
		}
	})

	t.Run("commit_preview_attaches_crosshair_artifact_and_retention_prunes", func(t *testing.T) {
		t.Parallel()
		db, artStore := openTestDB(t)
		store, _ := NewStore(db)
		cfg := Default()
		cfg.Enabled = true
		now := time.Now().UTC()
		vBackend := &memoryBackend{
			snap: &AccessibilitySnapshot{
				FocusedAppID: "org.app.Demo",
				Nodes:        []A11yNode{{RefID: "n_pay", Role: "button", Name: "Pay", Bounds: image.Rect(10, 10, 30, 25)}},
			},
		}
		svc, err := NewService(&ServiceDeps{
			Config:         cfg,
			Store:          store,
			VirtualBackend: vBackend,
			Artifacts:      artStore,
			TaintRecorder:  &fakeTaintRecorder{},
			Now:            func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		sess, err := svc.StartSession(t.Context(), &StartSessionInput{
			OwnerID: "owner-1", ConversationSessionID: "conv-audit",
			Target: TargetVirtual, Origin: "direct", IsOwnerPersona: true,
		})
		if err != nil {
			t.Fatalf("StartSession: %v", err)
		}

		ops := NewOperations(svc)
		prev, err := ops.previewCommit(t.Context(), &operation.Call{
			Caller: operation.Caller{Class: principal.ClassOwner, PrincipalID: "owner-1", Origin: "direct"},
			Input:  []byte(`{"session_id":"` + sess.ID + `","action_kind":"click","node_ref_id":"n_pay"}`),
		})
		if err != nil {
			t.Fatalf("previewCommit: %v", err)
		}
		if prev.Digest == "" || len(prev.Lines) < 2 {
			t.Fatalf("expected crosshair preview artifact and digest, got %+v", prev)
		}

		if err := svc.Commit(t.Context(), &CommitActionInput{
			Action:        ActionRequest{SessionID: sess.ID, ActionKind: "click", NodeRefID: "n_pay"},
			FreshApproved: true,
		}); err != nil {
			t.Fatalf("Commit: %v", err)
		}
		now = now.Add(time.Duration(cfg.Safety.AuditArtifactRetention) + time.Hour)
		pruned, err := svc.PruneExpiredAuditArtifacts(t.Context())
		if err != nil || pruned < 1 {
			t.Fatalf("expected expired audit artifacts pruned, got pruned=%d err=%v", pruned, err)
		}
	})
}

func TestDesktopSafetyGuardsFailClosedWhenUninitialized(t *testing.T) {
	t.Parallel()

	var nilDetector *SlidingDoomLoopDetector
	if tripped, reason := nilDetector.RecordAndCheck("s1", "click", "h1", "h1"); !tripped || reason == "" {
		t.Fatalf("nil doom detector = (%v, %q), want tripped fail-closed", tripped, reason)
	}

	var nilLimiter *actionRateLimiter
	if nilLimiter.Allow("s1") {
		t.Fatal("nil actionRateLimiter.Allow = true, want false")
	}
	limiter := newActionRateLimiter(10, time.Now)
	if limiter.Allow("") {
		t.Fatal("actionRateLimiter.Allow(\"\") = true, want false")
	}
}
