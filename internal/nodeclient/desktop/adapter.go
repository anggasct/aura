package desktop

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"slices"
	"sync"
)

type OSStatus struct {
	AccessibilityGranted   bool
	ScreenRecordingGranted bool
	InputMonitoringGranted bool
	ScreenUnlocked         bool
}

type NodeElement struct {
	RefID         string
	Role          string
	Name          string
	AppID         string
	WindowTitle   string
	Bounds        image.Rectangle
	Editable      bool
	PasswordField bool
}

type NativeDriver interface {
	OSStatus(ctx context.Context) (OSStatus, error)
	Snapshot(ctx context.Context) (focusedApp string, focusedRef string, elements []NodeElement, err error)
	CaptureScreen(ctx context.Context) (image.Image, error)
	PerformSyntheticAction(ctx context.Context, actionKind, nodeRefID string, x, y int, text, keyCombo string) error
	InjectSyntheticSecret(ctx context.Context, nodeRefID string, secretBytes []byte) error
	SetHUDBanner(ctx context.Context, visible bool, text string) error
}

type LiveSessionConfig struct {
	SessionID          string
	DeviceID           string
	AllowedApps        []string
	PanicHotkey        string
	PhysicalOverridePx int
	MaskPaddingPx      int
}

type LiveAdapter struct {
	driver        NativeDriver
	devicePrivKey *ecdh.PrivateKey
	onAbort       func(PhysicalOverrideEvent)

	mu      sync.Mutex
	active  *LiveSessionConfig
	guard   *PhysicalOverrideGuard
	hudText string
}

func NewLiveAdapter(driver NativeDriver, devicePrivKey *ecdh.PrivateKey, onAbort func(PhysicalOverrideEvent)) (*LiveAdapter, error) {
	if driver == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "native driver must not be nil")
	}
	return &LiveAdapter{
		driver:        driver,
		devicePrivKey: devicePrivKey,
		onAbort:       onAbort,
	}, nil
}

func (a *LiveAdapter) StartSession(ctx context.Context, cfg *LiveSessionConfig) error {
	if cfg == nil || cfg.SessionID == "" || cfg.DeviceID == "" {
		return Errorf(ErrorCodeInvalidArgument, "session_id and device_id are required")
	}
	if len(cfg.AllowedApps) == 0 {
		return Errorf(ErrorCodeAppNotAllowed, "allowed_apps must not be empty")
	}
	status, err := a.driver.OSStatus(ctx)
	if err != nil {
		return Wrapf(ErrorCodeBackendFailed, err, "query OS permissions")
	}
	if !status.AccessibilityGranted || !status.ScreenRecordingGranted || !status.InputMonitoringGranted {
		return Errorf(ErrorCodePermissionDenied, "required OS permissions (accessibility, screen recording, input monitoring) are not granted")
	}
	if !status.ScreenUnlocked {
		return Errorf(ErrorCodeDeviceLocked, "desktop screen is locked")
	}

	if cfg.PanicHotkey == "" {
		cfg.PanicHotkey = "Ctrl+Alt+Esc"
	}
	if cfg.MaskPaddingPx <= 0 {
		cfg.MaskPaddingPx = 4
	}
	abortCtx := context.WithoutCancel(ctx)
	guard := NewPhysicalOverrideGuard(cfg.SessionID, cfg.PanicHotkey, cfg.PhysicalOverridePx, func(ev PhysicalOverrideEvent) {
		_ = a.driver.SetHUDBanner(abortCtx, false, "")
		if a.onAbort != nil {
			a.onAbort(ev)
		}
	})

	hud := fmt.Sprintf("Aura controlling %s — Move mouse or press %s to stop", cfg.AllowedApps[0], cfg.PanicHotkey)
	if err := a.driver.SetHUDBanner(ctx, true, hud); err != nil {
		return Wrapf(ErrorCodeBackendFailed, err, "enable HUD banner")
	}

	cp := *cfg
	cp.AllowedApps = slices.Clone(cfg.AllowedApps)
	a.mu.Lock()
	a.active = &cp
	a.guard = guard
	a.hudText = hud
	a.mu.Unlock()
	return nil
}

func (a *LiveAdapter) Guard() *PhysicalOverrideGuard {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.guard
}

func (a *LiveAdapter) HUDText() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.hudText
}

func (a *LiveAdapter) CaptureMaskedPNG(ctx context.Context) (pngBytes []byte, maskedCount int, err error) {
	a.mu.Lock()
	cfg := a.active
	guard := a.guard
	a.mu.Unlock()
	if cfg == nil || guard == nil {
		return nil, 0, Errorf(ErrorCodePanicAborted, "no active live desktop session")
	}
	if err := guard.CheckActive(); err != nil {
		return nil, 0, err
	}
	_, _, elements, err := a.driver.Snapshot(ctx)
	if err != nil {
		return nil, 0, Wrapf(ErrorCodeBackendFailed, err, "snapshot elements for masking")
	}
	img, err := a.driver.CaptureScreen(ctx)
	if err != nil {
		return nil, 0, Wrapf(ErrorCodeBackendFailed, err, "capture screen")
	}

	var rects []image.Rectangle
	for i := range elements {
		el := &elements[i]
		if el.PasswordField || (el.AppID != "" && !slices.Contains(cfg.AllowedApps, el.AppID)) {
			r := image.Rect(
				el.Bounds.Min.X-cfg.MaskPaddingPx,
				el.Bounds.Min.Y-cfg.MaskPaddingPx,
				el.Bounds.Max.X+cfg.MaskPaddingPx,
				el.Bounds.Max.Y+cfg.MaskPaddingPx,
			)
			rects = append(rects, r)
		}
	}

	bounds := img.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	draw.Draw(dst, dst.Bounds(), img, bounds.Min, draw.Src)
	black := image.NewUniform(color.NRGBA{R: 0, G: 0, B: 0, A: 255})
	masked := 0
	for _, r := range rects {
		clipped := r.Sub(bounds.Min).Intersect(dst.Bounds())
		if !clipped.Empty() {
			draw.Draw(dst, clipped, black, image.Point{}, draw.Src)
			masked++
		}
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return nil, 0, Wrapf(ErrorCodeBackendFailed, err, "encode masked png")
	}
	return buf.Bytes(), masked, nil
}

func (a *LiveAdapter) ExecuteAction(ctx context.Context, actionKind, nodeRefID string, x, y int, text, keyCombo string) error {
	a.mu.Lock()
	cfg := a.active
	guard := a.guard
	a.mu.Unlock()
	if cfg == nil || guard == nil {
		return Errorf(ErrorCodePanicAborted, "no active live desktop session")
	}
	if err := guard.CheckActive(); err != nil {
		return err
	}
	focusedApp, _, _, err := a.driver.Snapshot(ctx)
	if err != nil {
		return Wrapf(ErrorCodeBackendFailed, err, "verify focused app")
	}
	if !slices.Contains(cfg.AllowedApps, focusedApp) {
		return Errorf(ErrorCodeAppNotAllowed, "focused application %q is not in allowlist", focusedApp)
	}
	if err := guard.CheckActive(); err != nil {
		return err
	}
	return a.driver.PerformSyntheticAction(ctx, actionKind, nodeRefID, x, y, text, keyCombo)
}

func (a *LiveAdapter) InjectSealedSecret(ctx context.Context, intentID, nodeRefID string, sealedEnvelope []byte) error {
	a.mu.Lock()
	cfg := a.active
	guard := a.guard
	a.mu.Unlock()
	if cfg == nil || guard == nil {
		return Errorf(ErrorCodePanicAborted, "no active live desktop session")
	}
	if err := guard.CheckActive(); err != nil {
		return err
	}
	focusedApp, focusedRef, elements, err := a.driver.Snapshot(ctx)
	if err != nil {
		return Wrapf(ErrorCodeBackendFailed, err, "verify focused password element")
	}
	if !slices.Contains(cfg.AllowedApps, focusedApp) {
		return Errorf(ErrorCodeAppNotAllowed, "focused application %q is not in allowlist", focusedApp)
	}
	verified := false
	for i := range elements {
		if elements[i].RefID == nodeRefID && elements[i].PasswordField {
			if focusedRef != "" && focusedRef == nodeRefID {
				verified = true
			}
			break
		}
	}
	if !verified {
		return Errorf(ErrorCodePermissionDenied, "target element is not a verified focused password field")
	}

	plaintext, err := OpenSecretEnvelope(a.devicePrivKey, intentID, cfg.DeviceID, sealedEnvelope)
	if err != nil {
		return err
	}
	defer clear(plaintext)

	if err := guard.CheckActive(); err != nil {
		return err
	}
	return a.driver.InjectSyntheticSecret(ctx, nodeRefID, plaintext)
}

func (a *LiveAdapter) Abort(ctx context.Context, reason string) error {
	a.mu.Lock()
	guard := a.guard
	a.active = nil
	a.hudText = ""
	a.mu.Unlock()
	if guard != nil {
		guard.TriggerRemoteAbort(reason)
	}
	return a.driver.SetHUDBanner(ctx, false, "")
}

func (a *LiveAdapter) Close(ctx context.Context) error {
	return a.Abort(ctx, "session_closed")
}
