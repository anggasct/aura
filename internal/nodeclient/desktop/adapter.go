package desktop

import (
	"context"
	"crypto/ecdh"
	"fmt"
	"image"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	SessionModeGuide   = "guide"
	SessionModeCopilot = "copilot"
)

type OSStatus struct {
	OS                         string `json:"os"`
	AccessibilityGranted       bool   `json:"accessibility_granted"`
	ScreenRecordingGranted     bool   `json:"screen_recording_granted"`
	InputMonitoringGranted     bool   `json:"input_monitoring_granted"`
	ScreenUnlocked             bool   `json:"screen_unlocked"`
	OverlayExclusionSupported  bool   `json:"overlay_exclusion_supported"`
	PhysicalMouseHookSupported bool   `json:"physical_mouse_hook_supported"`
}

type RunningApp struct {
	AppID       string `json:"app_id"`
	DisplayName string `json:"display_name"`
}

type NodeElement struct {
	RefID         string          `json:"ref_id"`
	Role          string          `json:"role"`
	Name          string          `json:"name"`
	AppID         string          `json:"app_id"`
	WindowTitle   string          `json:"window_title"`
	Bounds        image.Rectangle `json:"bounds"`
	Depth         int             `json:"depth"`
	Editable      bool            `json:"editable"`
	PasswordField bool            `json:"password_field"`
}

type DriverSessionConfig struct {
	SessionID              string   `json:"session_id"`
	Mode                   string   `json:"mode"`
	AllowedApps            []string `json:"allowed_apps"`
	SensitiveApps          []string `json:"sensitive_apps,omitempty"`
	BuiltinDenylistEnabled bool     `json:"builtin_denylist_enabled"`
	MaskPaddingPx          int      `json:"mask_padding_px"`
	PanicHotkey            string   `json:"panic_hotkey"`
	PhysicalOverridePx     int      `json:"physical_override_px"`
}

type SnapshotOptions struct {
	MaxNodes int `json:"max_nodes"`
	MaxDepth int `json:"max_depth"`
}

type DriverSnapshot struct {
	FocusedApp string        `json:"focused_app"`
	FocusedRef string        `json:"focused_ref"`
	Elements   []NodeElement `json:"elements"`
	Truncated  bool          `json:"truncated"`
}

type CaptureOptions struct {
	ForceKeyframe bool   `json:"force_keyframe"`
	Format        string `json:"format"`
	MaxWidth      int    `json:"max_width"`
}

type DriverCapturedFrame struct {
	Seq             uint64            `json:"seq"`
	Width           int               `json:"width"`
	Height          int               `json:"height"`
	ScaleFactor     float32           `json:"scale_factor"`
	DownscaleRatio  float32           `json:"downscale_ratio"`
	Changed         bool              `json:"changed"`
	DirtyRects      []image.Rectangle `json:"dirty_rects"`
	MaskedRects     []image.Rectangle `json:"masked_rects"`
	MaskedCount     int               `json:"masked_count"`
	PerceptualHash  string            `json:"perceptual_hash"`
	OverlayExcluded bool              `json:"overlay_excluded"`
	Format          string            `json:"format"`
	ImageBytes      []byte            `json:"-"`
}

type ActionParams struct {
	SessionID  string `json:"session_id"`
	ActionKind string `json:"action_kind"`
	NodeRefID  string `json:"node_ref_id,omitempty"`
	X          int    `json:"x,omitempty"`
	Y          int    `json:"y,omitempty"`
	Text       string `json:"text,omitempty"`
	KeyCombo   string `json:"key_combo,omitempty"`
	ScrollDX   int    `json:"scroll_dx,omitempty"`
	ScrollDY   int    `json:"scroll_dy,omitempty"`
}

type OverlayCursor struct {
	X        int  `json:"x"`
	Y        int  `json:"y"`
	Visible  bool `json:"visible"`
	Clicking bool `json:"clicking"`
}

type OverlayHighlight struct {
	Rect  image.Rectangle `json:"rect"`
	Label string          `json:"label,omitempty"`
}

type OverlayState struct {
	SessionID              string             `json:"session_id"`
	Mode                   string             `json:"mode"`
	Visible                bool               `json:"visible"`
	Cursor                 *OverlayCursor     `json:"cursor,omitempty"`
	Highlights             []OverlayHighlight `json:"highlights"`
	BannerText             string             `json:"banner_text"`
	PendingApprovalID      string             `json:"pending_approval_id,omitempty"`
	PendingApprovalSummary string             `json:"pending_approval_summary,omitempty"`
	PendingTargetRect      *image.Rectangle   `json:"pending_target_rect,omitempty"`
}

type DriverEventKind string

const (
	DriverEventPhysicalOverride  DriverEventKind = "physical_override"
	DriverEventOverlayUserAction DriverEventKind = "overlay_user_action"
)

type DriverEvent struct {
	Kind              DriverEventKind
	SessionID         string
	Reason            string
	Action            string
	ApprovalID        string
	DetectedLatencyMs uint64
	TimestampUnixMs   int64
}

type NativeDriver interface {
	OSStatus(ctx context.Context) (OSStatus, error)
	ListRunningApps(ctx context.Context) ([]RunningApp, error)
	StartSession(ctx context.Context, cfg *DriverSessionConfig) error
	StopSession(ctx context.Context, sessionID, reason string) error
	Snapshot(ctx context.Context, sessionID string, opts SnapshotOptions) (*DriverSnapshot, error)
	CaptureMaskedFrame(ctx context.Context, sessionID string, opts CaptureOptions) (*DriverCapturedFrame, error)
	PerformAction(ctx context.Context, params *ActionParams) error
	InjectSyntheticSecret(ctx context.Context, sessionID, nodeRefID string, secretBytes []byte) error
	UpdateOverlay(ctx context.Context, state *OverlayState) error
	Events() <-chan DriverEvent
}

type LiveSessionConfig struct {
	SessionID              string
	DeviceID               string
	Mode                   string
	AllowedApps            []string
	SensitiveApps          []string
	BuiltinDenylistEnabled bool
	PanicHotkey            string
	PhysicalOverridePx     int
	MaskPaddingPx          int
	OnOverlayAction        func(*DriverEvent)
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

func (a *LiveAdapter) Driver() NativeDriver {
	return a.driver
}

func (a *LiveAdapter) StartSession(ctx context.Context, cfg *LiveSessionConfig) error {
	if cfg == nil || strings.TrimSpace(cfg.SessionID) == "" || strings.TrimSpace(cfg.DeviceID) == "" {
		return Errorf(ErrorCodeInvalidArgument, "session_id and device_id are required")
	}
	if len(cfg.AllowedApps) == 0 {
		return Errorf(ErrorCodeAppNotAllowed, "allowed_apps must not be empty")
	}
	mode := strings.TrimSpace(cfg.Mode)
	if mode == "" {
		mode = SessionModeCopilot
	}
	if mode != SessionModeGuide && mode != SessionModeCopilot {
		return Errorf(ErrorCodeInvalidArgument, "mode must be guide or copilot")
	}

	status, err := a.driver.OSStatus(ctx)
	if err != nil {
		return Wrapf(ErrorCodeBackendFailed, err, "query OS permissions")
	}
	if !status.AccessibilityGranted || !status.ScreenRecordingGranted {
		return Errorf(ErrorCodePermissionDenied, "required OS permissions (accessibility, screen recording) are not granted")
	}
	if mode == SessionModeCopilot && !status.InputMonitoringGranted {
		return Errorf(ErrorCodePermissionDenied, "input monitoring permission is required for co-pilot mode")
	}
	if !status.ScreenUnlocked {
		return Errorf(ErrorCodeDeviceLocked, "desktop screen is locked")
	}

	panicHotkey := strings.TrimSpace(cfg.PanicHotkey)
	if panicHotkey == "" {
		panicHotkey = "Ctrl+Alt+Esc"
	}
	maskPadding := cfg.MaskPaddingPx
	if maskPadding <= 0 {
		maskPadding = 4
	}
	overridePx := cfg.PhysicalOverridePx
	if overridePx <= 0 {
		overridePx = 16
	}

	driverCfg := &DriverSessionConfig{
		SessionID:              cfg.SessionID,
		Mode:                   mode,
		AllowedApps:            slices.Clone(cfg.AllowedApps),
		SensitiveApps:          slices.Clone(cfg.SensitiveApps),
		BuiltinDenylistEnabled: cfg.BuiltinDenylistEnabled,
		MaskPaddingPx:          maskPadding,
		PanicHotkey:            panicHotkey,
		PhysicalOverridePx:     overridePx,
	}
	if err := a.driver.StartSession(ctx, driverCfg); err != nil {
		return err
	}

	abortCtx := context.WithoutCancel(ctx)
	guard := NewPhysicalOverrideGuard(cfg.SessionID, panicHotkey, overridePx, func(ev PhysicalOverrideEvent) {
		_ = a.driver.UpdateOverlay(abortCtx, &OverlayState{
			SessionID: cfg.SessionID,
			Mode:      mode,
			Visible:   false,
		})
		if a.onAbort != nil {
			a.onAbort(ev)
		}
	})

	hud := fmt.Sprintf("Aura controlling %s — Move mouse or press %s to stop", cfg.AllowedApps[0], panicHotkey)
	if mode == SessionModeGuide {
		hud = fmt.Sprintf("Aura guiding %s — Press %s to stop", cfg.AllowedApps[0], panicHotkey)
	}
	if err := a.driver.UpdateOverlay(ctx, &OverlayState{
		SessionID:  cfg.SessionID,
		Mode:       mode,
		Visible:    true,
		BannerText: hud,
	}); err != nil {
		_ = a.driver.StopSession(abortCtx, cfg.SessionID, "overlay_init_failed")
		return Wrapf(ErrorCodeBackendFailed, err, "enable HUD overlay")
	}

	cp := *cfg
	cp.Mode = mode
	cp.PanicHotkey = panicHotkey
	cp.MaskPaddingPx = maskPadding
	cp.PhysicalOverridePx = overridePx
	cp.AllowedApps = slices.Clone(cfg.AllowedApps)
	cp.SensitiveApps = slices.Clone(cfg.SensitiveApps)
	a.mu.Lock()
	a.active = &cp
	a.guard = guard
	a.hudText = hud
	a.mu.Unlock()
	return nil
}

func (a *LiveAdapter) UpdateMode(ctx context.Context, sessionID, mode string) error {
	a.mu.Lock()
	cur := a.active
	a.mu.Unlock()
	if cur == nil || cur.SessionID != strings.TrimSpace(sessionID) {
		return Errorf(ErrorCodePanicAborted, "no active live desktop session matching session_id")
	}
	nextMode := strings.ToLower(strings.TrimSpace(mode))
	if nextMode != SessionModeGuide && nextMode != SessionModeCopilot {
		return Errorf(ErrorCodeInvalidArgument, "live desktop session mode must be guide or copilot")
	}
	if cur.Mode == nextMode {
		return nil
	}
	nextCfg := *cur
	nextCfg.Mode = nextMode
	nextCfg.AllowedApps = slices.Clone(cur.AllowedApps)
	nextCfg.SensitiveApps = slices.Clone(cur.SensitiveApps)
	return a.StartSession(ctx, &nextCfg)
}

func (a *LiveAdapter) WatchEvents(ctx context.Context) error {
	ch := a.driver.Events()
	if ch == nil {
		<-ctx.Done()
		return nil
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case ev, ok := <-ch:
			if !ok {
				return nil
			}
			switch ev.Kind {
			case DriverEventPhysicalOverride:
				a.handleDriverOverride(&ev)
			case DriverEventOverlayUserAction:
				action := strings.ToLower(strings.TrimSpace(ev.Action))
				if action == "stop" {
					stopEv := ev
					stopEv.Reason = "overlay_user_stop"
					a.handleDriverOverride(&stopEv)
					continue
				}
				a.handleOverlayAction(&ev)
			}
		}
	}
}

func (a *LiveAdapter) handleOverlayAction(ev *DriverEvent) {
	a.mu.Lock()
	cfg := a.active
	a.mu.Unlock()
	if cfg == nil || cfg.OnOverlayAction == nil {
		return
	}
	if ev.SessionID != "" && ev.SessionID != cfg.SessionID {
		return
	}
	cfg.OnOverlayAction(ev)
}

func (a *LiveAdapter) handleDriverOverride(ev *DriverEvent) {
	a.mu.Lock()
	cfg := a.active
	guard := a.guard
	a.mu.Unlock()
	if cfg == nil || guard == nil {
		return
	}
	if ev.SessionID != "" && ev.SessionID != cfg.SessionID {
		return
	}
	reason := strings.TrimSpace(ev.Reason)
	if reason == "" {
		reason = "owner_physical_override"
	}
	guard.TriggerRemoteAbort(reason)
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

func (a *LiveAdapter) Snapshot(ctx context.Context, opts SnapshotOptions) (*DriverSnapshot, error) {
	a.mu.Lock()
	cfg := a.active
	guard := a.guard
	a.mu.Unlock()
	if cfg == nil || guard == nil {
		return nil, Errorf(ErrorCodePanicAborted, "no active live desktop session")
	}
	if err := guard.CheckActive(); err != nil {
		return nil, err
	}
	if opts.MaxNodes <= 0 {
		opts.MaxNodes = 250
	}
	if opts.MaxDepth <= 0 {
		opts.MaxDepth = 12
	}
	return a.driver.Snapshot(ctx, cfg.SessionID, opts)
}

func (a *LiveAdapter) CaptureMaskedFrame(ctx context.Context, opts CaptureOptions) (*DriverCapturedFrame, error) {
	a.mu.Lock()
	cfg := a.active
	guard := a.guard
	a.mu.Unlock()
	if cfg == nil || guard == nil {
		return nil, Errorf(ErrorCodePanicAborted, "no active live desktop session")
	}
	if err := guard.CheckActive(); err != nil {
		return nil, err
	}
	if opts.Format == "" {
		opts.Format = "png"
	}
	if opts.MaxWidth <= 0 {
		opts.MaxWidth = 1280
	}
	frame, err := a.driver.CaptureMaskedFrame(ctx, cfg.SessionID, opts)
	if err != nil {
		return nil, err
	}
	if frame == nil {
		return nil, Errorf(ErrorCodeBackendFailed, "driver returned empty captured frame")
	}
	if !frame.OverlayExcluded {
		return nil, Errorf(ErrorCodeOverlayExclusionFailed, "captured frame did not confirm overlay exclusion")
	}
	return frame, nil
}

func (a *LiveAdapter) CaptureMaskedPNG(ctx context.Context) (pngBytes []byte, maskedCount int, err error) {
	frame, err := a.CaptureMaskedFrame(ctx, CaptureOptions{
		ForceKeyframe: true,
		Format:        "png",
		MaxWidth:      1280,
	})
	if err != nil {
		return nil, 0, err
	}
	return frame.ImageBytes, frame.MaskedCount, nil
}

func (a *LiveAdapter) ExecuteAction(ctx context.Context, params *ActionParams) error {
	if params == nil {
		return Errorf(ErrorCodeInvalidArgument, "action params must not be nil")
	}
	a.mu.Lock()
	cfg := a.active
	guard := a.guard
	a.mu.Unlock()
	if cfg == nil || guard == nil {
		return Errorf(ErrorCodePanicAborted, "no active live desktop session")
	}
	if cfg.Mode == SessionModeGuide {
		return Errorf(ErrorCodeGuideModeReadOnly, "synthetic actions are prohibited in guide mode")
	}
	if err := guard.CheckActive(); err != nil {
		return err
	}
	snap, err := a.driver.Snapshot(ctx, cfg.SessionID, SnapshotOptions{MaxNodes: 250, MaxDepth: 12})
	if err != nil {
		return Wrapf(ErrorCodeBackendFailed, err, "verify focused app")
	}
	if !isAllowedLiveApp(cfg, snap) {
		return Errorf(ErrorCodeAppNotAllowed, "focused application %q is blocked by allowlist or privacy shield", snap.FocusedApp)
	}
	if err := guard.CheckActive(); err != nil {
		return err
	}
	req := *params
	req.SessionID = cfg.SessionID
	return a.driver.PerformAction(ctx, &req)
}

func (a *LiveAdapter) InjectSealedSecret(ctx context.Context, intentID, nodeRefID string, sealedEnvelope []byte) error {
	a.mu.Lock()
	cfg := a.active
	guard := a.guard
	a.mu.Unlock()
	if cfg == nil || guard == nil {
		return Errorf(ErrorCodePanicAborted, "no active live desktop session")
	}
	if cfg.Mode == SessionModeGuide {
		return Errorf(ErrorCodeGuideModeReadOnly, "secret injection is prohibited in guide mode")
	}
	if err := guard.CheckActive(); err != nil {
		return err
	}
	snap, err := a.driver.Snapshot(ctx, cfg.SessionID, SnapshotOptions{MaxNodes: 250, MaxDepth: 12})
	if err != nil {
		return Wrapf(ErrorCodeBackendFailed, err, "verify focused password element")
	}
	if !isAllowedLiveApp(cfg, snap) {
		return Errorf(ErrorCodeAppNotAllowed, "focused application %q is blocked by allowlist or privacy shield", snap.FocusedApp)
	}
	verified := false
	for i := range snap.Elements {
		if snap.Elements[i].RefID == nodeRefID && snap.Elements[i].PasswordField {
			if snap.FocusedRef != "" && snap.FocusedRef == nodeRefID {
				verified = true
			}
			break
		}
	}
	if !verified {
		return Errorf(ErrorCodeNotPasswordField, "target element is not a verified focused password field")
	}

	plaintext, err := OpenSecretEnvelope(a.devicePrivKey, intentID, cfg.DeviceID, sealedEnvelope)
	if err != nil {
		return err
	}
	defer clear(plaintext)

	if err := guard.CheckActive(); err != nil {
		return err
	}
	return a.driver.InjectSyntheticSecret(ctx, cfg.SessionID, nodeRefID, plaintext)
}

func (a *LiveAdapter) Abort(ctx context.Context, reason string) error {
	a.mu.Lock()
	cfg := a.active
	guard := a.guard
	a.active = nil
	a.hudText = ""
	a.mu.Unlock()
	if guard != nil {
		guard.TriggerRemoteAbort(reason)
	}
	if cfg != nil {
		_ = a.driver.UpdateOverlay(ctx, &OverlayState{
			SessionID: cfg.SessionID,
			Mode:      cfg.Mode,
			Visible:   false,
		})
		return a.driver.StopSession(ctx, cfg.SessionID, reason)
	}
	return nil
}

func (a *LiveAdapter) Close(ctx context.Context) error {
	return a.Abort(ctx, "session_closed")
}

var liveBuiltinSensitiveApps = []string{
	"1password", "com.1password", "bitwarden", "com.bitwarden",
	"keepassxc", "org.keepassxc", "keepass",
	"keychainaccess", "keychain access", "com.apple.keychainaccess",
	"com.apple.passwords", "apple passwords",
	"credentialmanager", "credential manager",
	"gnome-keyring", "seahorse", "kwallet",
	"lastpass", "dashlane", "enpass", "nordpass", "protonpass",
}

var liveBuiltinSensitiveTitles = []string{
	"incognito", "inprivate", "private browsing", "private window",
	"credential manager", "keychain access", "1password", "bitwarden", "keepassxc",
}

func matchesLiveAppList(appID string, list []string) bool {
	c := strings.TrimSpace(appID)
	if c == "" {
		return false
	}
	for _, entry := range list {
		if strings.EqualFold(strings.TrimSpace(entry), c) {
			return true
		}
	}
	return false
}

func isLiveBuiltinSensitive(appID, windowTitle string) bool {
	al := strings.ToLower(strings.TrimSpace(appID))
	if al != "" {
		if al == "passwords" {
			return true
		}
		for _, tok := range liveBuiltinSensitiveApps {
			if strings.Contains(al, tok) {
				return true
			}
		}
	}
	tl := strings.ToLower(strings.TrimSpace(windowTitle))
	if tl != "" {
		for _, tok := range liveBuiltinSensitiveTitles {
			if strings.Contains(tl, tok) {
				return true
			}
		}
	}
	return false
}

func isAllowedLiveApp(cfg *LiveSessionConfig, snap *DriverSnapshot) bool {
	if cfg == nil || snap == nil {
		return false
	}
	if !matchesLiveAppList(snap.FocusedApp, cfg.AllowedApps) {
		return false
	}
	if matchesLiveAppList(snap.FocusedApp, cfg.SensitiveApps) {
		return false
	}
	if cfg.BuiltinDenylistEnabled {
		focusedTitle := ""
		for i := range snap.Elements {
			el := &snap.Elements[i]
			if snap.FocusedRef != "" && el.RefID == snap.FocusedRef {
				focusedTitle = el.WindowTitle
				break
			}
			if focusedTitle == "" && strings.EqualFold(strings.TrimSpace(el.AppID), strings.TrimSpace(snap.FocusedApp)) && strings.TrimSpace(el.WindowTitle) != "" {
				focusedTitle = el.WindowTitle
			}
		}
		if isLiveBuiltinSensitive(snap.FocusedApp, focusedTitle) {
			return false
		}
	}
	return true
}

func NowUTC() time.Time {
	return time.Now().UTC()
}
