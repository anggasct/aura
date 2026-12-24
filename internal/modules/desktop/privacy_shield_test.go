package desktop

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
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
	if len(rects) != 7 {
		t.Fatalf("expected 7 masked rects (all except n_ok), got %d: %+v", len(rects), rects)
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

	sparseIncognito := &AccessibilitySnapshot{
		DisplayWidth:  200,
		DisplayHeight: 120,
		FocusedAppID:  "com.example.browser",
		FocusedWindow: "Secret - Private Window",
	}
	fullRects := CollectMaskRectsWithPolicy(sparseIncognito, allowed, sensitive, true, 0)
	if len(fullRects) != 1 || fullRects[0] != image.Rect(0, 0, 200, 120) {
		t.Fatalf("sparse incognito window must mask full display fail-closed, got %+v", fullRects)
	}
}

func TestPrivacyShieldPolicyMigrationV135AndTrustGrantDigestBinding(t *testing.T) {
	t.Parallel()
	db, _ := openTestDB(t)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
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
		Store:         store,
		NodeInspector: inspector,
		ApprovalCards: cards,
		TaintRecorder: &fakeTaintRecorder{},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	if _, err := svc.RequestNodePolicyUpdate(t.Context(), &NodePolicy{
		DeviceID:               "dev000000001",
		OwnerID:                "owner-1",
		AllowedApps:            []string{"com.example.browser"},
		SensitiveApps:          []string{"com.mybank.app"},
		BuiltinDenylistEnabled: true,
	}); err != nil {
		t.Fatalf("RequestNodePolicyUpdate #1: %v", err)
	}
	if _, err := svc.RequestNodePolicyUpdate(t.Context(), &NodePolicy{
		DeviceID:               "dev000000001",
		OwnerID:                "owner-1",
		AllowedApps:            []string{"com.example.browser"},
		SensitiveApps:          []string{},
		BuiltinDenylistEnabled: true,
	}); err != nil {
		t.Fatalf("RequestNodePolicyUpdate #2: %v", err)
	}
	if _, err := svc.RequestNodePolicyUpdate(t.Context(), &NodePolicy{
		DeviceID:               "dev000000001",
		OwnerID:                "owner-1",
		AllowedApps:            []string{"com.example.browser"},
		SensitiveApps:          []string{"com.mybank.app"},
		BuiltinDenylistEnabled: false,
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
	if !strings.Contains(cards.cards[2].CardText, "WARNING") {
		t.Fatalf("disabling builtin_denylist_enabled must warn in CardText, got %q", cards.cards[2].CardText)
	}

	if err := svc.OnResolved(t.Context(), cards.cards[0], "approved"); err != nil {
		t.Fatalf("OnResolved: %v", err)
	}
	pol, found, err := store.GetNodePolicy(t.Context(), "dev000000001")
	if err != nil || !found {
		t.Fatalf("GetNodePolicy: found=%v err=%v", found, err)
	}
	if !pol.BuiltinDenylistEnabled || len(pol.SensitiveApps) != 1 || pol.SensitiveApps[0] != "com.mybank.app" {
		t.Fatalf("persisted policy mismatch: %+v", pol)
	}

	if _, _, err := svc.verifyLiveNodeGates(t.Context(), "owner-1", "dev000000001", "com.mybank.app", false); !fault.HasCode(err, ErrorCodeAppNotAllowed) {
		t.Fatalf("sensitive app must be blocked by verifyLiveNodeGates, got %v", err)
	}
}
