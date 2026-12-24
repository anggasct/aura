package desktop

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type captureApprovalCards struct {
	cards []*durable.ApprovalCard
}

func (c *captureApprovalCards) CreateCard(_ context.Context, card *durable.ApprovalCard) error {
	cp := *card
	c.cards = append(c.cards, &cp)
	return nil
}

func TestVirtualBackendMaskingParityBuiltinsIncognitoCustomSensitiveAndFailClosed(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		app   string
		title string
	}{
		{"Keychain Access", ""},
		{"Passwords", ""},
		{"Apple Passwords", ""},
		{"explorer.exe", "Credential Manager"},
		{"com.1password.1password", ""},
		{"com.bitwarden.desktop", ""},
		{"org.keepassxc.KeePassXC", ""},
		{"gnome-keyring", ""},
	} {
		if !IsBuiltinSensitiveApp(tc.app, tc.title) {
			t.Fatalf("expected IsBuiltinSensitiveApp(%q, %q) == true", tc.app, tc.title)
		}
	}

	snap := &AccessibilitySnapshot{
		DisplayWidth:  200,
		DisplayHeight: 120,
		FocusedAppID:  "com.example.browser",
		FocusedWindow: "Docs",
		Nodes: []A11yNode{
			{RefID: "n_ok", AppID: "com.example.browser", WindowTitle: "Docs", Bounds: image.Rect(0, 0, 40, 20)},
			{RefID: "n_pw", AppID: "com.example.browser", WindowTitle: "Login", PasswordField: true, Bounds: image.Rect(10, 30, 50, 50)},
			{RefID: "n_1pw", AppID: "com.1password.1password", WindowTitle: "1Password", Bounds: image.Rect(60, 0, 100, 40)},
			{RefID: "n_bw", AppID: "com.bitwarden.desktop", WindowTitle: "Bitwarden", Bounds: image.Rect(110, 0, 150, 40)},
			{RefID: "n_kp", AppID: "org.keepassxc.KeePassXC", WindowTitle: "KeePassXC", Bounds: image.Rect(155, 0, 195, 40)},
			{RefID: "n_incog", AppID: "com.example.browser", WindowTitle: "Bank - Incognito", Bounds: image.Rect(60, 50, 100, 90)},
			{RefID: "n_bank", AppID: "com.mybank.app", WindowTitle: "Checking", Bounds: image.Rect(110, 50, 150, 90)},
			{RefID: "n_other", AppID: "com.unlisted.chat", WindowTitle: "Chat", Bounds: image.Rect(155, 50, 195, 90)},
			{RefID: "n_empty_app", AppID: "", WindowTitle: "", Bounds: image.Rect(0, 95, 30, 115)},
		},
	}

	allowed := []string{
		"com.example.browser",
		"com.1password.1password",
		"com.bitwarden.desktop",
		"org.keepassxc.KeePassXC",
		"com.mybank.app",
	}
	sensitive := []string{"com.mybank.app"}

	rects := CollectMaskRectsWithPolicy(snap, allowed, sensitive, true, 0)
	if len(rects) != 8 {
		t.Fatalf("expected 8 masked rects (all except n_ok, including empty-AppID node), got %d: %+v", len(rects), rects)
	}

	src := image.NewNRGBA(image.Rect(0, 0, 200, 120))
	for y := range 120 {
		for x := range 200 {
			src.SetNRGBA(x, y, color.NRGBA{R: 220, G: 180, B: 140, A: 255})
		}
	}
	capRes, err := EncodeMaskedPNG(src, rects, 0)
	if err != nil {
		t.Fatalf("EncodeMaskedPNG: %v", err)
	}
	decoded, err := png.Decode(bytes.NewReader(capRes.PNGBytes))
	if err != nil {
		t.Fatalf("png.Decode: %v", err)
	}
	black := color.NRGBA{R: 0, G: 0, B: 0, A: 255}
	for _, pt := range []image.Point{
		{20, 40},
		{80, 20},
		{130, 20},
		{175, 20},
		{80, 70},
		{130, 70},
		{175, 70},
		{15, 105},
	} {
		got, ok := color.NRGBAModel.Convert(decoded.At(pt.X, pt.Y)).(color.NRGBA)
		if !ok || got != black {
			t.Fatalf("pixel at %v = %+v (ok=%v), want pure black", pt, got, ok)
		}
	}
	okPx, ok := color.NRGBAModel.Convert(decoded.At(10, 10)).(color.NRGBA)
	if !ok || okPx == black {
		t.Fatalf("allowed non-sensitive region should not be masked")
	}

	vb := NewVirtualDesktopBackend(&VirtualConfig{}, nil, "", time.Now)
	handle := &virtualSessionHandle{
		sessionID:              "vsess_1",
		allowedApps:            allowed,
		sensitiveApps:          sensitive,
		builtinDenylistEnabled: true,
	}
	if _, err := vb.applyVirtualPrivacyMask(handle, capRes.PNGBytes, 200, 120, "", 0, nil); !fault.HasCode(err, ErrorCodePrivacyMaskFailed) {
		t.Fatalf("virtual masking with nil snapshot must fail closed with astral_privacy_mask_failed, got %v", err)
	}

	var rawPNG bytes.Buffer
	if err := png.Encode(&rawPNG, src); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	sparseIncognito := &AccessibilitySnapshot{
		FocusedAppID:  "com.example.browser",
		FocusedWindow: "Secret - Private Window",
	}
	maskedVirt, err := vb.applyVirtualPrivacyMask(handle, rawPNG.Bytes(), 0, 0, "", 0, sparseIncognito)
	if err != nil {
		t.Fatalf("applyVirtualPrivacyMask sparse incognito: %v", err)
	}
	decVirt, err := png.Decode(bytes.NewReader(maskedVirt.PNGBytes))
	if err != nil {
		t.Fatalf("png.Decode virtual: %v", err)
	}
	gotVirt, ok := color.NRGBAModel.Convert(decVirt.At(100, 60)).(color.NRGBA)
	if !ok || gotVirt != black {
		t.Fatalf("virtual backend sparse incognito must backfill bounds and mask full display, got %+v", gotVirt)
	}
}

func TestPrivacyShieldPolicyMigrationV134ToV135RestartAndTrustGrantDigestBinding(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "desktop_v135.db")

	db1, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open #1: %v", err)
	}
	preV135Desktop := sqlite.StaticSchema{
		Name: "desktop",
		Steps: []sqlite.Step{
			{Version: desktopSchemaStepVersion, SQL: schemaStep122SQL},
			{Version: desktopSchemaStep134Version, SQL: schemaStep134SQL},
		},
	}
	migsV134, err := sqlite.History(appdevice.Schema(), preV135Desktop)
	if err != nil {
		t.Fatalf("sqlite.History v134: %v", err)
	}
	if err := sqlite.Migrate(ctx, db1, migsV134); err != nil {
		t.Fatalf("Migrate v134: %v", err)
	}
	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := db1.ExecContext(ctx, `
		INSERT INTO app_device (
			id, owner_id, principal_id, principal_class, name, platform,
			public_key_alg, public_key_b64, capabilities_json, secret_sha256,
			credential_version, paired_at, last_seen_at, idle_expires_at
		) VALUES ('dev000000001', 'owner-1', 'owner-1', 'owner', 'Workstation', 'macos',
			'ed25519', 'AAAA', '["desktop-use"]', '0000000000000000000000000000000000000000000000000000000000000000',
			1, ?, ?, ?)
	`, nowStr, nowStr, nowStr); err != nil {
		t.Fatalf("seed app_device: %v", err)
	}
	if _, err := db1.ExecContext(ctx, `
		INSERT INTO desktop_node_policy (
			device_id, owner_id, owner_enabled, allowed_apps_json, manifest_sha256,
			require_screen_unlocked, panic_hotkey, updated_at
		) VALUES ('dev000000001', 'owner-1', 1, '["com.example.browser"]', ?, 1, 'Ctrl+Alt+Esc', ?)
	`, strings.Repeat("b", 64), nowStr); err != nil {
		t.Fatalf("seed v134 desktop_node_policy: %v", err)
	}

	migsV135, err := sqlite.History(appdevice.Schema(), Schema())
	if err != nil {
		t.Fatalf("sqlite.History v135: %v", err)
	}
	if err := sqlite.Migrate(ctx, db1, migsV135); err != nil {
		t.Fatalf("Migrate v134 -> v135: %v", err)
	}
	store1, err := NewStore(db1)
	if err != nil {
		t.Fatalf("NewStore #1: %v", err)
	}
	upgradedPol, found, err := store1.GetNodePolicy(ctx, "dev000000001")
	if err != nil || !found {
		t.Fatalf("GetNodePolicy upgraded: found=%v err=%v", found, err)
	}
	if !upgradedPol.EffectiveBuiltinDenylistEnabled() || len(upgradedPol.SensitiveApps) != 0 {
		t.Fatalf("upgraded v134 row must default to builtin_denylist_enabled=true & sensitive_apps=[], got %+v", upgradedPol)
	}

	if _, err := NormalizeSensitiveApps([]string{"com.bank.*"}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("wildcard sensitive_apps must fail invalid_argument, got %v", err)
	}
	if _, err := NormalizeSensitiveApps([]string{"   "}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("empty sensitive_apps entry must fail invalid_argument, got %v", err)
	}

	cards := &captureApprovalCards{}
	cfg := Default()
	cfg.Enabled = true
	cfg.LiveNode.Enabled = true
	inspector := &staticNodeInspector{
		status: NodeDeviceStatus{
			DeviceID:                 "dev000000001",
			OwnerID:                  "owner-1",
			Active:                   true,
			HasDesktopUseCapability:  true,
			ManifestSHA256:           strings.Repeat("b", 64),
			AccessibilityPermission:  "granted",
			ScreenRecordingPerm:      "granted",
			ScreenUnlocked:           true,
			InputMonitoringAvailable: true,
		},
	}
	svc, err := NewService(&ServiceDeps{
		Config:        cfg,
		Store:         store1,
		NodeInspector: inspector,
		ApprovalCards: cards,
		TaintRecorder: &fakeTaintRecorder{},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	if _, err := svc.RequestNodePolicyUpdate(ctx, &NodePolicy{
		DeviceID:      "dev000000001",
		OwnerID:       "owner-1",
		AllowedApps:   []string{"com.example.browser"},
		SensitiveApps: []string{"com.mybank.app"},
	}); err != nil {
		t.Fatalf("RequestNodePolicyUpdate #1 (omitted BuiltinDenylistEnabled must default true): %v", err)
	}
	if _, err := svc.RequestNodePolicyUpdate(ctx, &NodePolicy{
		DeviceID:               "dev000000001",
		OwnerID:                "owner-1",
		AllowedApps:            []string{"com.example.browser"},
		SensitiveApps:          []string{},
		BuiltinDenylistEnabled: BoolPtr(true),
	}); err != nil {
		t.Fatalf("RequestNodePolicyUpdate #2: %v", err)
	}
	if _, err := svc.RequestNodePolicyUpdate(ctx, &NodePolicy{
		DeviceID:               "dev000000001",
		OwnerID:                "owner-1",
		AllowedApps:            []string{"com.example.browser"},
		SensitiveApps:          []string{"com.mybank.app"},
		BuiltinDenylistEnabled: BoolPtr(false),
	}); err != nil {
		t.Fatalf("RequestNodePolicyUpdate #3: %v", err)
	}

	if len(cards.cards) != 3 {
		t.Fatalf("expected 3 approval cards, got %d", len(cards.cards))
	}
	d1, d2, d3 := cards.cards[0].ArgumentsDigest, cards.cards[1].ArgumentsDigest, cards.cards[2].ArgumentsDigest
	if d1 == d2 || d1 == d3 || d2 == d3 {
		t.Fatalf("ArgumentsDigest must bind sensitive_apps and builtin_denylist_enabled uniquely: d1=%s d2=%s d3=%s", d1, d2, d3)
	}
	if strings.Contains(cards.cards[0].CardText, "WARNING") {
		t.Fatalf("omitted BuiltinDenylistEnabled must default true without warning, got %q", cards.cards[0].CardText)
	}
	if !strings.Contains(cards.cards[2].CardText, "WARNING") {
		t.Fatalf("disabling builtin_denylist_enabled must warn in CardText, got %q", cards.cards[2].CardText)
	}

	if err := svc.OnResolved(ctx, cards.cards[0], "approved"); err != nil {
		t.Fatalf("OnResolved: %v", err)
	}
	if err := db1.Close(); err != nil {
		t.Fatalf("close db1: %v", err)
	}

	db2, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open #2 (restart): %v", err)
	}
	defer func() { _ = db2.Close() }()
	store2, err := NewStore(db2)
	if err != nil {
		t.Fatalf("NewStore #2: %v", err)
	}
	pol, found, err := store2.GetNodePolicy(ctx, "dev000000001")
	if err != nil || !found {
		t.Fatalf("GetNodePolicy after restart: found=%v err=%v", found, err)
	}
	if !pol.EffectiveBuiltinDenylistEnabled() || len(pol.SensitiveApps) != 1 || pol.SensitiveApps[0] != "com.mybank.app" {
		t.Fatalf("persisted policy after restart mismatch: %+v", pol)
	}
}
