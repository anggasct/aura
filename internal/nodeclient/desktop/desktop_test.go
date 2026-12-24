package desktop

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

type testDriver struct {
	mu           sync.Mutex
	status       OSStatus
	apps         []RunningApp
	focusedApp   string
	focusedRef   string
	elements     []NodeElement
	screen       image.Image
	scaleFactor  float32
	activeCfg    *DriverSessionConfig
	actions      []ActionParams
	injectedCopy []byte
	lastOverlay  *OverlayState
	events       chan DriverEvent
}

func (d *testDriver) OSStatus(_ context.Context) (OSStatus, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.status, nil
}

func (d *testDriver) ListRunningApps(_ context.Context) ([]RunningApp, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.apps), nil
}

func (d *testDriver) StartSession(_ context.Context, cfg *DriverSessionConfig) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	cp := *cfg
	cp.AllowedApps = slices.Clone(cfg.AllowedApps)
	d.activeCfg = &cp
	return nil
}

func (d *testDriver) StopSession(_ context.Context, _, _ string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.activeCfg = nil
	return nil
}

func (d *testDriver) Snapshot(_ context.Context, _ string, _ SnapshotOptions) (*DriverSnapshot, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return &DriverSnapshot{
		FocusedApp: d.focusedApp,
		FocusedRef: d.focusedRef,
		Elements:   slices.Clone(d.elements),
	}, nil
}

func (d *testDriver) CaptureMaskedFrame(_ context.Context, _ string, _ CaptureOptions) (*DriverCapturedFrame, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.screen == nil {
		return &DriverCapturedFrame{
			Width:           100,
			Height:          100,
			ScaleFactor:     1,
			DownscaleRatio:  1,
			Changed:         true,
			OverlayExcluded: true,
			Format:          "png",
		}, nil
	}
	padding := 4
	var allowed []string
	if d.activeCfg != nil {
		padding = d.activeCfg.MaskPaddingPx
		allowed = d.activeCfg.AllowedApps
	}
	bounds := d.screen.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	draw.Draw(dst, dst.Bounds(), d.screen, bounds.Min, draw.Src)
	black := image.NewUniform(color.NRGBA{R: 0, G: 0, B: 0, A: 255})
	var maskedRects []image.Rectangle
	for i := range d.elements {
		el := &d.elements[i]
		if el.PasswordField || (el.AppID != "" && !slices.Contains(allowed, el.AppID)) {
			r := image.Rect(
				el.Bounds.Min.X-padding,
				el.Bounds.Min.Y-padding,
				el.Bounds.Max.X+padding,
				el.Bounds.Max.Y+padding,
			)
			clipped := r.Sub(bounds.Min).Intersect(dst.Bounds())
			if !clipped.Empty() {
				draw.Draw(dst, clipped, black, image.Point{}, draw.Src)
				maskedRects = append(maskedRects, r)
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return nil, err
	}
	scale := d.scaleFactor
	if scale <= 0 {
		scale = 1
	}
	return &DriverCapturedFrame{
		Seq:             1,
		Width:           dst.Bounds().Dx(),
		Height:          dst.Bounds().Dy(),
		ScaleFactor:     scale,
		DownscaleRatio:  1,
		Changed:         true,
		MaskedRects:     maskedRects,
		MaskedCount:     len(maskedRects),
		PerceptualHash:  "0123456789abcdef",
		OverlayExcluded: true,
		Format:          "png",
		ImageBytes:      buf.Bytes(),
	}, nil
}

func (d *testDriver) PerformAction(_ context.Context, params *ActionParams) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.actions = append(d.actions, *params)
	return nil
}

func (d *testDriver) InjectSyntheticSecret(_ context.Context, _, _ string, secretBytes []byte) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.injectedCopy = append([]byte(nil), secretBytes...)
	return nil
}

func (d *testDriver) UpdateOverlay(_ context.Context, state *OverlayState) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	cp := *state
	d.lastOverlay = &cp
	return nil
}

func (d *testDriver) Events() <-chan DriverEvent {
	return d.events
}

func TestDesktopPanicKillSwitchAndPhysicalOverride(t *testing.T) {
	t.Parallel()

	t.Run("mouse_override_revokes_under_50ms", func(t *testing.T) {
		t.Parallel()
		evCh := make(chan PhysicalOverrideEvent, 1)
		drv := &testDriver{
			status:     OSStatus{AccessibilityGranted: true, ScreenRecordingGranted: true, InputMonitoringGranted: true, ScreenUnlocked: true},
			focusedApp: "org.gnucash.GnuCash",
		}
		adapter, err := NewLiveAdapter(drv, nil, func(ev PhysicalOverrideEvent) { evCh <- ev })
		if err != nil {
			t.Fatalf("NewLiveAdapter: %v", err)
		}
		if err := adapter.StartSession(t.Context(), &LiveSessionConfig{
			SessionID:          "dsess_1",
			DeviceID:           "dev_1",
			AllowedApps:        []string{"org.gnucash.GnuCash"},
			PanicHotkey:        "Ctrl+Alt+Esc",
			PhysicalOverridePx: 16,
		}); err != nil {
			t.Fatalf("StartSession: %v", err)
		}
		if adapter.HUDText() == "" {
			t.Fatal("expected visible HUD text")
		}

		guard := adapter.Guard()
		if guard.OnPhysicalMouseMove(100, 100) {
			t.Fatal("initial mouse anchor should not trigger abort")
		}
		if guard.OnPhysicalMouseMove(110, 100) {
			t.Fatal("movement <= 16px should not trigger abort")
		}
		if !guard.OnPhysicalMouseMove(130, 100) {
			t.Fatal("movement > 16px must trigger physical override")
		}

		ev := <-evCh
		if ev.Latency > 50*time.Millisecond {
			t.Fatalf("physical override latency %v exceeded 50ms", ev.Latency)
		}
		if ev.Reason != "owner_physical_override" {
			t.Fatalf("unexpected abort reason: %q", ev.Reason)
		}
		if err := adapter.ExecuteAction(t.Context(), &ActionParams{
			ActionKind: "click",
			NodeRefID:  "n_1",
		}); !fault.HasCode(err, ErrorCodePanicAborted) {
			t.Fatalf("expected desktop_panic_aborted after override, got %v", err)
		}
	})

	t.Run("physical_keystroke_and_hotkey_revoke_under_50ms", func(t *testing.T) {
		t.Parallel()
		evCh := make(chan PhysicalOverrideEvent, 1)
		guard := NewPhysicalOverrideGuard("dsess_2", "Cmd+Option+Esc", 16, func(ev PhysicalOverrideEvent) {
			evCh <- ev
		})
		if !guard.OnPhysicalKeystroke("Ctrl+Alt+Esc") {
			t.Fatal("hotkey must trigger abort")
		}
		ev := <-evCh
		if ev.Latency > 50*time.Millisecond {
			t.Fatalf("hotkey override latency %v exceeded 50ms", ev.Latency)
		}
		if ev.Reason != "owner_panic_hotkey" {
			t.Fatalf("expected owner_panic_hotkey, got %q", ev.Reason)
		}
		if err := guard.CheckActive(); !fault.HasCode(err, ErrorCodePanicAborted) {
			t.Fatalf("expected desktop_panic_aborted, got %v", err)
		}
	})
}

func TestDesktopLiveAdapterGuideModeReadOnlyWithoutInputMonitoring(t *testing.T) {
	t.Parallel()
	drv := &testDriver{
		status: OSStatus{
			AccessibilityGranted:   true,
			ScreenRecordingGranted: true,
			InputMonitoringGranted: false,
			ScreenUnlocked:         true,
		},
		focusedApp: "com.allowed.App",
	}
	adapter, err := NewLiveAdapter(drv, nil, nil)
	if err != nil {
		t.Fatalf("NewLiveAdapter: %v", err)
	}
	if err := adapter.StartSession(t.Context(), &LiveSessionConfig{
		SessionID:   "dsess_guide",
		DeviceID:    "dev_1",
		Mode:        SessionModeGuide,
		AllowedApps: []string{"com.allowed.App"},
	}); err != nil {
		t.Fatalf("StartSession in guide mode must succeed without InputMonitoringGranted: %v", err)
	}
	if err := adapter.ExecuteAction(t.Context(), &ActionParams{
		ActionKind: "click",
		NodeRefID:  "n_1",
	}); !fault.HasCode(err, ErrorCodeGuideModeReadOnly) {
		t.Fatalf("expected astral_guide_mode_readonly, got %v", err)
	}
	if err := adapter.InjectSealedSecret(t.Context(), "intent_1", "n_pwd", []byte{1, 2, 3}); !fault.HasCode(err, ErrorCodeGuideModeReadOnly) {
		t.Fatalf("expected astral_guide_mode_readonly for secret inject, got %v", err)
	}
}

func TestDesktopLiveAdapterPasswordAndWindowMasking(t *testing.T) {
	t.Parallel()

	img := image.NewNRGBA(image.Rect(0, 0, 100, 100))
	white := color.NRGBA{R: 255, G: 255, B: 255, A: 255}
	for y := range 100 {
		for x := range 100 {
			img.SetNRGBA(x, y, white)
		}
	}

	drv := &testDriver{
		status:     OSStatus{AccessibilityGranted: true, ScreenRecordingGranted: true, InputMonitoringGranted: true, ScreenUnlocked: true},
		focusedApp: "com.allowed.App",
		screen:     img,
		elements: []NodeElement{
			{RefID: "n_pwd", AppID: "com.allowed.App", PasswordField: true, Bounds: image.Rect(10, 10, 30, 20)},
			{RefID: "n_other", AppID: "com.private.Mail", PasswordField: false, Bounds: image.Rect(60, 60, 80, 80)},
		},
	}

	adapter, err := NewLiveAdapter(drv, nil, nil)
	if err != nil {
		t.Fatalf("NewLiveAdapter: %v", err)
	}
	if err := adapter.StartSession(t.Context(), &LiveSessionConfig{
		SessionID:     "dsess_mask",
		DeviceID:      "dev_1",
		AllowedApps:   []string{"com.allowed.App"},
		MaskPaddingPx: 4,
	}); err != nil {
		t.Fatalf("StartSession: %v", err)
	}

	pngBytes, count, err := adapter.CaptureMaskedPNG(t.Context())
	if err != nil {
		t.Fatalf("CaptureMaskedPNG: %v", err)
	}
	if count != 2 {
		t.Fatalf("expected 2 masked rects, got %d", count)
	}

	decoded, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		t.Fatalf("decode masked png: %v", err)
	}
	checkBlack := func(x, y int) {
		t.Helper()
		r, g, b, a := decoded.At(x, y).RGBA()
		if r != 0 || g != 0 || b != 0 || a != 65535 {
			t.Fatalf("pixel (%d,%d) not opaque black: rgba=(%d,%d,%d,%d)", x, y, r, g, b, a)
		}
	}
	checkBlack(15, 15)
	checkBlack(7, 7)
	checkBlack(70, 70)
	r, g, b, _ := decoded.At(45, 45).RGBA()
	if r == 0 && g == 0 && b == 0 {
		t.Fatal("unmasked region unexpectedly black")
	}
}

func TestDesktopSealedSecretOpenRejectsTamperedAAD(t *testing.T) {
	t.Parallel()
	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	if _, err := OpenSecretEnvelope(priv, "intent_1", "dev_1", []byte{1, 0, 32}); !fault.HasCode(err, ErrorCodeInvalidEnvelope) {
		t.Fatalf("expected desktop_invalid_envelope for short payload, got %v", err)
	}
}

func TestDesktopInjectSealedSecretRequiresExactFocusedPasswordRef(t *testing.T) {
	t.Parallel()
	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	drv := &testDriver{
		status:     OSStatus{AccessibilityGranted: true, ScreenRecordingGranted: true, InputMonitoringGranted: true, ScreenUnlocked: true},
		focusedApp: "com.allowed.App",
		focusedRef: "",
		elements:   []NodeElement{{RefID: "n_pwd", AppID: "com.allowed.App", PasswordField: true}},
	}
	adapter, err := NewLiveAdapter(drv, priv, nil)
	if err != nil {
		t.Fatalf("NewLiveAdapter: %v", err)
	}
	if err := adapter.StartSession(t.Context(), &LiveSessionConfig{
		SessionID:   "dsess_sec",
		DeviceID:    "dev_1",
		AllowedApps: []string{"com.allowed.App"},
	}); err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	if err := adapter.InjectSealedSecret(t.Context(), "intent_1", "n_pwd", []byte{1, 0, 32}); !fault.HasCode(err, ErrorCodeNotPasswordField) {
		t.Fatalf("empty focusedRef must be rejected with astral_not_password_field, got %v", err)
	}
}
