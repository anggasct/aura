package desktop

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	nodedesktop "github.com/anggasct/aura/internal/nodeclient/desktop"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type fakeTaintRecorder struct {
	mu    sync.Mutex
	err   error
	marks map[string][]turn.TaintMark
}

func (r *fakeTaintRecorder) RecordSessionTaint(_ context.Context, sessionID string, mark turn.TaintMark) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return r.err
	}
	if r.marks == nil {
		r.marks = make(map[string][]turn.TaintMark)
	}
	r.marks[sessionID] = append(r.marks[sessionID], mark)
	return nil
}

func (r *fakeTaintRecorder) count(sessionID string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.marks[sessionID])
}

type fakeTalkBridge struct {
	mu     sync.Mutex
	frames int
	lastID string
}

func (b *fakeTalkBridge) PushScreenShareFrame(_ context.Context, _, talkSessionID string, _ []byte, _, _ uint16, _ uint32) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.frames++
	b.lastID = talkSessionID
	return nil
}

type recordingApprovalCards struct {
	mu    sync.Mutex
	cards []*durable.ApprovalCard
}

func (c *recordingApprovalCards) CreateCard(_ context.Context, card *durable.ApprovalCard) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	cp := *card
	c.cards = append(c.cards, &cp)
	return nil
}

type liveAdapterTestDriver struct {
	mu         sync.Mutex
	status     nodedesktop.OSStatus
	snap       *nodedesktop.DriverSnapshot
	mode       string
	actions    int
	lastBanner string
	pngBytes   []byte
	events     chan nodedesktop.DriverEvent
}

func newLiveAdapterTestDriver(t *testing.T) *liveAdapterTestDriver {
	t.Helper()
	var buf bytes.Buffer
	img := makeSolidImage(40, 40, color.NRGBA{R: 20, G: 40, B: 60, A: 255})
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return &liveAdapterTestDriver{
		status: nodedesktop.OSStatus{
			OS:                     "linux_x11",
			AccessibilityGranted:   true,
			ScreenRecordingGranted: true,
			InputMonitoringGranted: false,
			ScreenUnlocked:         true,
		},
		snap: &nodedesktop.DriverSnapshot{
			FocusedApp: "com.example.App",
			FocusedRef: "n_1",
			Elements: []nodedesktop.NodeElement{{
				RefID:  "n_1",
				Role:   "button",
				Name:   "Open Folder",
				AppID:  "com.example.App",
				Bounds: image.Rect(10, 10, 80, 34),
			}},
		},
		pngBytes: buf.Bytes(),
		events:   make(chan nodedesktop.DriverEvent, 8),
	}
}

func (d *liveAdapterTestDriver) OSStatus(_ context.Context) (nodedesktop.OSStatus, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.status, nil
}

func (d *liveAdapterTestDriver) ListRunningApps(_ context.Context) ([]nodedesktop.RunningApp, error) {
	return nil, nil
}

func (d *liveAdapterTestDriver) StartSession(_ context.Context, cfg *nodedesktop.DriverSessionConfig) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.mode = cfg.Mode
	return nil
}

func (d *liveAdapterTestDriver) StopSession(_ context.Context, _, _ string) error { return nil }

func (d *liveAdapterTestDriver) Snapshot(_ context.Context, _ string, _ nodedesktop.SnapshotOptions) (*nodedesktop.DriverSnapshot, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	cp := *d.snap
	return &cp, nil
}

func (d *liveAdapterTestDriver) CaptureMaskedFrame(_ context.Context, _ string, _ nodedesktop.CaptureOptions) (*nodedesktop.DriverCapturedFrame, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return &nodedesktop.DriverCapturedFrame{
		Width:           40,
		Height:          40,
		ScaleFactor:     1.0,
		PerceptualHash:  "0123456789abcdef",
		OverlayExcluded: true,
		ImageBytes:      d.pngBytes,
	}, nil
}

func (d *liveAdapterTestDriver) PerformAction(_ context.Context, _ *nodedesktop.ActionParams) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.mode == nodedesktop.SessionModeGuide {
		return nodedesktop.Errorf(nodedesktop.ErrorCodeGuideModeReadOnly, "guide mode is read-only")
	}
	d.actions++
	return nil
}

func (d *liveAdapterTestDriver) InjectSyntheticSecret(_ context.Context, _, _ string, _ []byte) error {
	return nil
}

func (d *liveAdapterTestDriver) UpdateOverlay(_ context.Context, state *nodedesktop.OverlayState) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if state != nil {
		d.lastBanner = state.BannerText
	}
	return nil
}

func (d *liveAdapterTestDriver) Events() <-chan nodedesktop.DriverEvent { return d.events }

type liveAdapterBackendBridge struct {
	adapter *nodedesktop.LiveAdapter
}

func (b *liveAdapterBackendBridge) Start(ctx context.Context, req *StartBackendRequest) (BackendSession, error) {
	if err := b.adapter.StartSession(ctx, &nodedesktop.LiveSessionConfig{
		SessionID:   req.SessionID,
		DeviceID:    req.DeviceID,
		Mode:        req.Mode,
		AllowedApps: req.AllowedApps,
		PanicHotkey: req.PanicHotkey,
	}); err != nil {
		return BackendSession{}, err
	}
	return BackendSession{SessionID: req.SessionID, Target: req.Target, DeviceID: req.DeviceID, StartedAt: time.Now().UTC()}, nil
}

func (b *liveAdapterBackendBridge) UpdateMode(ctx context.Context, sessionID string, mode SessionMode) error {
	return b.adapter.UpdateMode(ctx, sessionID, string(mode))
}

func (b *liveAdapterBackendBridge) Inspect(ctx context.Context, _ string) (*AccessibilitySnapshot, error) {
	snap, err := b.adapter.Snapshot(ctx, nodedesktop.SnapshotOptions{MaxNodes: 100, MaxDepth: 10})
	if err != nil {
		return nil, err
	}
	out := make([]A11yNode, 0, len(snap.Elements))
	for i := range snap.Elements {
		el := &snap.Elements[i]
		out = append(out, A11yNode{
			RefID: el.RefID, Role: el.Role, Name: el.Name, AppID: el.AppID, Bounds: el.Bounds, Editable: el.Editable, PasswordField: el.PasswordField,
		})
	}
	return &AccessibilitySnapshot{FocusedAppID: snap.FocusedApp, FocusedRefID: snap.FocusedRef, Nodes: out}, nil
}

func (b *liveAdapterBackendBridge) CaptureMasked(ctx context.Context, _ string) (*MaskedCapture, error) {
	frame, err := b.adapter.CaptureMaskedFrame(ctx, nodedesktop.CaptureOptions{ForceKeyframe: true, Format: "png"})
	if err != nil {
		return nil, err
	}
	return &MaskedCapture{PNGBytes: frame.ImageBytes, Width: frame.Width, Height: frame.Height, Perceptual: frame.PerceptualHash}, nil
}

func (b *liveAdapterBackendBridge) PerformAction(ctx context.Context, req *ActionRequest) error {
	return b.adapter.ExecuteAction(ctx, &nodedesktop.ActionParams{
		SessionID: req.SessionID, ActionKind: req.ActionKind, NodeRefID: req.NodeRefID,
	})
}

func (b *liveAdapterBackendBridge) InjectSecret(_ context.Context, _ *SecretInjectRequest) error {
	return nil
}

func (b *liveAdapterBackendBridge) SubscribePreview(_ context.Context, _ string, _ int) (<-chan PreviewFrame, error) {
	ch := make(chan PreviewFrame)
	close(ch)
	return ch, nil
}

func (b *liveAdapterBackendBridge) Abort(ctx context.Context, _, reason string) error {
	return b.adapter.Abort(ctx, reason)
}

func (b *liveAdapterBackendBridge) Close(ctx context.Context, _ string) error {
	return b.adapter.Close(ctx)
}

func TestComputeAXDiffBoundedNestedChildrenAndPasswordRedaction(t *testing.T) {
	t.Parallel()
	prev := &AccessibilitySnapshot{
		FocusedAppID: "com.example.browser",
		FocusedRefID: "n_1",
		Nodes: []A11yNode{
			{
				RefID: "n_root", Role: "window", Name: "Main", AppID: "com.example.browser",
				Children: []A11yNode{
					{RefID: "n_child_1", Role: "button", Name: "Back", AppID: "com.example.browser", Bounds: image.Rect(0, 0, 40, 20)},
				},
			},
		},
	}
	currNested := &AccessibilitySnapshot{
		FocusedAppID: "com.example.browser",
		FocusedRefID: "n_pwd",
		Nodes: []A11yNode{
			{
				RefID: "n_root", Role: "window", Name: "Main", AppID: "com.example.browser",
				Children: []A11yNode{
					{RefID: "n_child_1", Role: "button", Name: "Back", AppID: "com.example.browser", Bounds: image.Rect(0, 0, 40, 20)},
					{RefID: "n_pwd", Role: "password", Name: "SuperSecretValue123", AppID: "com.example.browser", Editable: true, PasswordField: true, Bounds: image.Rect(10, 40, 200, 64)},
				},
			},
		},
	}

	diffNested, rawNested, err := ComputeAXDiff(prev, currNested)
	if err != nil {
		t.Fatalf("ComputeAXDiff nested: %v", err)
	}
	if strings.Contains(string(rawNested), "SuperSecretValue123") {
		t.Fatal("password field Name leaked into AXDiff JSON")
	}
	if diffNested.InteractiveCount != 2 || len(diffNested.Added) != 1 || diffNested.Added[0].Name != "[redacted]" {
		t.Fatalf("unexpected nested diff: %+v", diffNested)
	}

	largeNodes := make([]A11yNode, 0, 400)
	for i := range 400 {
		largeNodes = append(largeNodes, A11yNode{
			RefID:       fmt.Sprintf("n_%04d", i),
			Role:        "button",
			Name:        strings.Repeat("Label-", 10) + strconv.Itoa(i),
			AppID:       "com.example.browser",
			WindowTitle: "Large Workspace Window",
			Bounds:      image.Rect(i, i, i+80, i+24),
		})
	}
	adversarial := &AccessibilitySnapshot{
		FocusedAppID: strings.Repeat("a", 20000),
		FocusedRefID: strings.Repeat("r", 20000),
		Nodes:        largeNodes,
	}
	diffLarge, rawLarge, err := ComputeAXDiff(prev, adversarial)
	if err != nil {
		t.Fatalf("ComputeAXDiff adversarial: %v", err)
	}
	if len(rawLarge) > MaxAXDiffBytes {
		t.Fatalf("AXDiff serialized bytes = %d, want <= %d", len(rawLarge), MaxAXDiffBytes)
	}
	if !diffLarge.Truncated || !diffLarge.HasChanges() {
		t.Fatalf("expected truncated adversarial diff to report HasChanges()=true: %+v", diffLarge)
	}
}

func TestAdaptiveFPSGateFourStatesStrictCeilingsAndDecay(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	gate := NewAdaptiveFPSGate(AdaptiveFPSConfig{
		ActiveFPS:           2,
		MotionBurstFPS:      5,
		MotionBurstDuration: 3 * time.Second,
	}, base)

	for i := range 30 {
		dec := gate.Evaluate(base.Add(time.Duration(i)*100*time.Millisecond), &AdaptiveFPSSignal{
			FrameChanged:       false,
			AXDiffChanged:      false,
			InteractiveAXNodes: 10,
		})
		if dec.State != AdaptiveStateIdle || dec.EmitFrame {
			t.Fatalf("idle tick %d: got (%s, emit=%v), want (idle, false)", i, dec.State, dec.EmitFrame)
		}
	}

	for i := range 30 {
		dec := gate.Evaluate(base.Add(4*time.Second+time.Duration(i)*100*time.Millisecond), &AdaptiveFPSSignal{
			FrameChanged:       true,
			AXDiffChanged:      true,
			InteractiveAXNodes: 6,
		})
		if dec.State != AdaptiveStateAXSufficient || dec.EmitFrame {
			t.Fatalf("ax tick %d: got (%s, emit=%v), want (ax_sufficient, false)", i, dec.State, dec.EmitFrame)
		}
	}

	speechStart := base.Add(8 * time.Second)
	speechEntry := gate.Evaluate(speechStart, &AdaptiveFPSSignal{
		FrameChanged:       false,
		InteractiveAXNodes: 10,
		SpeechAboutScreen:  true,
	})
	if speechEntry.State != AdaptiveStateActiveVisual || !speechEntry.EmitFrame {
		t.Fatalf("expected initial keyframe on SpeechAboutScreen transition, got %+v", speechEntry)
	}

	activeEmitted := 0
	activeStart := base.Add(10 * time.Second)
	for i := range 10 {
		dec := gate.Evaluate(activeStart.Add(time.Duration(i)*100*time.Millisecond), &AdaptiveFPSSignal{
			FrameChanged:       true,
			InteractiveAXNodes: 1,
		})
		if dec.State != AdaptiveStateActiveVisual || dec.TargetFPS != 2 {
			t.Fatalf("active tick %d: got (%s, fps=%d), want (active_visual, 2)", i, dec.State, dec.TargetFPS)
		}
		if dec.EmitFrame {
			activeEmitted++
		}
	}
	if activeEmitted < 1 || activeEmitted > 2 {
		t.Fatalf("activeEmitted in 1s at 2 FPS = %d, want 1..2", activeEmitted)
	}

	motionStart := base.Add(20 * time.Second)
	motionEmitted := 0
	for i := range 10 {
		dec := gate.Evaluate(motionStart.Add(time.Duration(i)*100*time.Millisecond), &AdaptiveFPSSignal{
			FrameChanged:       true,
			InteractiveAXNodes: 1,
			MotionActive:       true,
		})
		if dec.State != AdaptiveStateMotionVerify || dec.TargetFPS != 5 {
			t.Fatalf("motion tick %d: got (%s, fps=%d), want (motion_verify, 5)", i, dec.State, dec.TargetFPS)
		}
		if dec.EmitFrame {
			motionEmitted++
		}
	}
	if motionEmitted < 4 || motionEmitted > 5 {
		t.Fatalf("motionEmitted in 1s at 5 FPS = %d, want 4..5", motionEmitted)
	}

	decAfterDecay := gate.Evaluate(motionStart.Add(3500*time.Millisecond), &AdaptiveFPSSignal{
		FrameChanged:       true,
		InteractiveAXNodes: 1,
		MotionActive:       true,
	})
	if decAfterDecay.State != AdaptiveStateActiveVisual {
		t.Fatalf("expected motion burst to auto-decay after 3s, got %s", decAfterDecay.State)
	}
}

func TestAstralCoordinatorFailClosedTaintBoundsAndNonTalk(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

	nilTaintCoord := NewAstralCoordinator(&AstralCoordinatorDeps{
		FPS: AdaptiveFPSConfig{ActiveFPS: 2},
		Now: func() time.Time { return now },
	})
	nilTaintCoord.BindSession(&AstralBindInput{
		SessionID:             "dsess_nil_taint",
		OwnerID:               "owner-1",
		ConversationSessionID: "main/app/conv-1",
		Mode:                  ModeGuide,
	})
	if out, err := nilTaintCoord.ProcessFrameTick(t.Context(), "dsess_nil_taint", &AstralFrameTick{
		Snapshot:          &AccessibilitySnapshot{FocusedAppID: "com.figma.Desktop"},
		FrameChanged:      true,
		JPEGBytes:         []byte{0xFF, 0xD8, 0xFF, 0xD9},
		Width:             800,
		Height:            600,
		SpeechAboutScreen: true,
	}); !fault.HasCode(err, ErrorCodeCapabilityUnavailable) || out.FrameEmitted {
		t.Fatalf("expected fail-closed capability_unavailable when taintRecorder is nil, got (%+v, %v)", out, err)
	}

	failTaint := &fakeTaintRecorder{err: errors.New("db locked")}
	failCoord := NewAstralCoordinator(&AstralCoordinatorDeps{
		FPS:           AdaptiveFPSConfig{ActiveFPS: 2},
		TaintRecorder: failTaint,
		Now:           func() time.Time { return now },
	})
	failCoord.BindSession(&AstralBindInput{
		SessionID:             "dsess_err_taint",
		OwnerID:               "owner-1",
		ConversationSessionID: "main/app/conv-1",
		Mode:                  ModeGuide,
	})
	if _, err := failCoord.ProcessFrameTick(t.Context(), "dsess_err_taint", &AstralFrameTick{
		Snapshot:          &AccessibilitySnapshot{FocusedAppID: "com.figma.Desktop"},
		FrameChanged:      true,
		JPEGBytes:         []byte{0xFF, 0xD8, 0xFF, 0xD9},
		Width:             800,
		Height:            600,
		SpeechAboutScreen: true,
	}); !fault.HasCode(err, ErrorCodeStorageFailed) {
		t.Fatalf("expected storage_failed on taint error, got %v", err)
	}

	taintRec := &fakeTaintRecorder{}
	coord := NewAstralCoordinator(&AstralCoordinatorDeps{
		FPS:           AdaptiveFPSConfig{ActiveFPS: 2},
		TaintRecorder: taintRec,
		Now:           func() time.Time { return now },
	})
	coord.BindSession(&AstralBindInput{
		SessionID:             "dsess_cascade_1",
		OwnerID:               "owner-1",
		ConversationSessionID: "main/app/conv-1",
		Mode:                  ModeGuide,
	})
	if _, err := coord.ProcessFrameTick(t.Context(), "dsess_cascade_1", &AstralFrameTick{
		Snapshot:          &AccessibilitySnapshot{FocusedAppID: "com.figma.Desktop"},
		FrameChanged:      true,
		JPEGBytes:         bytes.Repeat([]byte{0xAA}, MaxAstralFrameBytes+1),
		Width:             800,
		Height:            600,
		SpeechAboutScreen: true,
	}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("expected invalid_argument for oversized non-Talk frame, got %v", err)
	}

	now = now.Add(time.Second)
	out, err := coord.ProcessFrameTick(t.Context(), "dsess_cascade_1", &AstralFrameTick{
		Snapshot:          &AccessibilitySnapshot{FocusedAppID: "com.figma.Desktop"},
		FrameChanged:      true,
		JPEGBytes:         []byte{0xFF, 0xD8, 0xFF, 0xD9},
		Width:             800,
		Height:            600,
		SpeechAboutScreen: true,
	})
	if err != nil || !out.FrameEmitted || !out.TaintMarked || taintRec.count("main/app/conv-1") != 1 {
		t.Fatalf("expected emitted frame + persisted taint, got (%+v, %v, count=%d)", out, err, taintRec.count("main/app/conv-1"))
	}

	coord.BindSession(&AstralBindInput{
		SessionID:             "dsess_nil_bridge",
		OwnerID:               "owner-1",
		ConversationSessionID: "main/app/conv-2",
		TalkSessionID:         "talk_1",
		Mode:                  ModeGuide,
	})
	if _, err := coord.ProcessFrameTick(t.Context(), "dsess_nil_bridge", &AstralFrameTick{
		Snapshot:          &AccessibilitySnapshot{FocusedAppID: "com.figma.Desktop"},
		FrameChanged:      true,
		JPEGBytes:         []byte{0xFF, 0xD8, 0xFF, 0xD9},
		Width:             800,
		Height:            600,
		SpeechAboutScreen: true,
	}); !fault.HasCode(err, ErrorCodeCapabilityUnavailable) {
		t.Fatalf("expected capability_unavailable when talkSessionID set without TalkBridge, got %v", err)
	}

	bridge := &fakeTalkBridge{}
	talkCoord := NewAstralCoordinator(&AstralCoordinatorDeps{
		FPS:           AdaptiveFPSConfig{ActiveFPS: 2},
		TaintRecorder: taintRec,
		TalkBridge:    bridge,
		Now:           func() time.Time { return now },
	})
	talkCoord.BindSession(&AstralBindInput{
		SessionID:             "dsess_talk_bound",
		OwnerID:               "owner-1",
		ConversationSessionID: "main/app/conv-3",
		TalkSessionID:         "talk_bound_1",
		Mode:                  ModeGuide,
	})
	if out, err := talkCoord.ProcessFrameTick(t.Context(), "dsess_talk_bound", &AstralFrameTick{
		Snapshot:          &AccessibilitySnapshot{FocusedAppID: "com.figma.Desktop"},
		FrameChanged:      true,
		JPEGBytes:         []byte{0xFF, 0xD8, 0xFF, 0xD9},
		Width:             800,
		Height:            600,
		SpeechAboutScreen: true,
	}); err != nil || !out.FrameEmitted || bridge.frames != 1 || bridge.lastID != "talk_bound_1" {
		t.Fatalf("expected Talk-bound tick to forward frame via TalkBridge, got (%+v, %v, frames=%d, lastID=%q)", out, err, bridge.frames, bridge.lastID)
	}
}

func TestMigrationV122ToV134UpgradeAndModeCheckConstraint(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "upgrade_v134.db")
	db, err := sqlite.Open(t.Context(), dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	v122Schema := sqlite.StaticSchema{
		Name:  "desktop",
		Steps: []sqlite.Step{{Version: desktopSchemaStepVersion, SQL: schemaStep122SQL}},
	}
	initialMigs, err := sqlite.History(turnstore.Schema(), storage.Schema(), appdevice.Schema(), v122Schema)
	if err != nil {
		t.Fatalf("sqlite.History v122: %v", err)
	}
	if err := sqlite.Migrate(t.Context(), db, initialMigs); err != nil {
		t.Fatalf("sqlite.Migrate v122: %v", err)
	}

	nowStr := time.Now().UTC().Format(utcNanoLayout)
	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO desktop_session (
			id, owner_id, conversation_session_id, target_kind, device_id,
			state, step_count, max_steps, abort_reason, started_at, ended_at, updated_at
		) VALUES ('dsess_legacy', 'owner-1', 'conv-legacy', 'virtual', '', 'active', 0, 60, '', ?, '', ?)
	`, nowStr, nowStr); err != nil {
		t.Fatalf("seed legacy v122 row: %v", err)
	}

	fullMigs, err := sqlite.History(turnstore.Schema(), storage.Schema(), appdevice.Schema(), Schema())
	if err != nil {
		t.Fatalf("sqlite.History v134: %v", err)
	}
	if err := sqlite.Migrate(t.Context(), db, fullMigs); err != nil {
		t.Fatalf("sqlite.Migrate v134: %v", err)
	}

	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	rec, found, err := store.GetSession(t.Context(), "dsess_legacy")
	if err != nil || !found || rec.Mode != ModeBackground || rec.TalkSessionID != "" {
		t.Fatalf("upgraded legacy row = (%+v, %v, %v), want mode=background talk_session_id=''", rec, found, err)
	}

	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO desktop_session (
			id, owner_id, conversation_session_id, target_kind, mode, talk_session_id,
			device_id, state, step_count, max_steps, abort_reason, started_at, ended_at, updated_at
		) VALUES ('dsess_bad', 'owner-1', 'conv-bad', 'node', 'bogus', '', 'dev1', 'active', 0, 60, '', ?, '', ?)
	`, nowStr, nowStr); err == nil {
		t.Fatal("expected SQLite CHECK constraint to reject invalid mode 'bogus'")
	}
}

func TestDesktopSessionModeInvariantsGuideReadOnlyAndRealLiveAdapterEscalation(t *testing.T) {
	t.Parallel()
	db, _ := openTestDB(t)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	privKey, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}

	cfg := Default()
	cfg.Enabled = true
	cfg.LiveNode.Enabled = true
	cfg.Safety.MaxActionsPerMinute = 2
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
			InputMonitoringAvailable: false,
			EncryptionPublicKey:      privKey.PublicKey().Bytes(),
		},
	}
	vBackend := &memoryBackend{}
	drv := newLiveAdapterTestDriver(t)
	liveAdapter, err := nodedesktop.NewLiveAdapter(drv, privKey, nil)
	if err != nil {
		t.Fatalf("NewLiveAdapter: %v", err)
	}
	nBackend := &liveAdapterBackendBridge{adapter: liveAdapter}
	cards := &recordingApprovalCards{}
	taintRec := &fakeTaintRecorder{}

	svc, err := NewService(&ServiceDeps{
		Config:         cfg,
		Store:          store,
		VirtualBackend: vBackend,
		NodeBackend:    nBackend,
		NodeInspector:  inspector,
		ApprovalCards:  cards,
		VaultResolver:  &staticVaultResolver{values: map[string]string{"k": "secret"}},
		TaintRecorder:  taintRec,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	if _, err := svc.SetNodePolicy(t.Context(), &NodePolicy{
		DeviceID:              "dev000000001",
		OwnerID:               "owner-1",
		OwnerEnabled:          true,
		AllowedApps:           []string{"com.example.App"},
		ManifestSHA256:        manifestHash,
		RequireScreenUnlocked: false,
		PanicHotkey:           "Ctrl+Alt+Esc",
	}); err != nil {
		t.Fatalf("SetNodePolicy: %v", err)
	}

	if _, err := svc.StartSession(t.Context(), &StartSessionInput{
		OwnerID: "owner-1", ConversationSessionID: "conv-v",
		Target: TargetVirtual, Mode: ModeCopilot, IsOwnerPersona: true,
	}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("virtual target with copilot mode must fail invalid_argument, got %v", err)
	}

	if _, err := svc.StartSession(t.Context(), &StartSessionInput{
		OwnerID: "owner-1", ConversationSessionID: "conv-n",
		Target: TargetNode, Mode: ModeBackground, DeviceID: "dev000000001",
		FreshApproved: true, IsOwnerPersona: true,
	}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("node target with background mode must fail invalid_argument, got %v", err)
	}

	guideSess, err := svc.StartSession(t.Context(), &StartSessionInput{
		OwnerID: "owner-1", ConversationSessionID: "conv-guide",
		Target: TargetNode, TalkSessionID: "talk_123", DeviceID: "dev000000001",
		FreshApproved: true, IsOwnerPersona: true,
	})
	if err != nil {
		t.Fatalf("StartSession in Guide mode without InputMonitoringAvailable must succeed: %v", err)
	}
	if guideSess.Mode != ModeGuide || guideSess.TalkSessionID != "talk_123" {
		t.Fatalf("unexpected persisted guide session: %+v", guideSess)
	}

	if err := svc.Navigate(t.Context(), &ActionRequest{
		SessionID: guideSess.ID, ActionKind: "click", NodeRefID: "n_1", TargetAppID: "com.example.App",
	}); !fault.HasCode(err, ErrorCodeGuideModeReadOnly) {
		t.Fatalf("Guide Navigate must fail astral_guide_mode_readonly, got %v", err)
	}
	if err := svc.Type(t.Context(), &ActionRequest{
		SessionID: guideSess.ID, NodeRefID: "n_1", Text: "hello", TargetAppID: "com.example.App",
	}); !fault.HasCode(err, ErrorCodeGuideModeReadOnly) {
		t.Fatalf("Guide Type must fail astral_guide_mode_readonly, got %v", err)
	}
	if err := svc.TypeSecret(t.Context(), &TypeSecretInput{
		SessionID: guideSess.ID, NodeRefID: "n_1", SecretRef: "vault://k", TargetAppID: "com.example.App", FreshApproved: true,
	}); !fault.HasCode(err, ErrorCodeGuideModeReadOnly) {
		t.Fatalf("Guide TypeSecret must fail astral_guide_mode_readonly, got %v", err)
	}
	if err := svc.Commit(t.Context(), &CommitActionInput{
		Action: ActionRequest{SessionID: guideSess.ID, ActionKind: "click", NodeRefID: "n_1", TargetAppID: "com.example.App"}, FreshApproved: true,
	}); !fault.HasCode(err, ErrorCodeGuideModeReadOnly) {
		t.Fatalf("Guide Commit must fail astral_guide_mode_readonly, got %v", err)
	}

	if _, err := svc.Screenshot(t.Context(), guideSess.ID); err != nil {
		t.Fatalf("Guide Screenshot must succeed (guide rejections must not drain rate-limit): %v", err)
	}
	if taintRec.count("conv-guide") != 1 {
		t.Fatalf("expected non-Talk Screenshot to record live_vision taint, count=%d", taintRec.count("conv-guide"))
	}

	if _, err := svc.TransitionSessionMode(t.Context(), &TransitionModeInput{
		OwnerID: "owner-1", SessionID: guideSess.ID, RequestedMode: ModeCopilot,
	}); !fault.HasCode(err, ErrorCodePolicyDenied) {
		t.Fatalf("escalating to copilot without InputMonitoringAvailable must fail policy_denied, got %v", err)
	}

	inspector.mu.Lock()
	inspector.status.InputMonitoringAvailable = true
	inspector.status.ScreenUnlocked = false
	inspector.mu.Unlock()
	if _, err := svc.TransitionSessionMode(t.Context(), &TransitionModeInput{
		OwnerID: "owner-1", SessionID: guideSess.ID, RequestedMode: ModeCopilot,
	}); !fault.HasCode(err, ErrorCodeDeviceLocked) {
		t.Fatalf("escalating to copilot while screen locked must fail device_locked even when policy.RequireScreenUnlocked=false, got %v", err)
	}

	inspector.mu.Lock()
	inspector.status.ScreenUnlocked = true
	inspector.mu.Unlock()
	drv.mu.Lock()
	drv.status.InputMonitoringGranted = true
	drv.mu.Unlock()

	escRes, err := svc.TransitionSessionMode(t.Context(), &TransitionModeInput{
		OwnerID: "owner-1", SessionID: guideSess.ID, RequestedMode: ModeCopilot,
	})
	if err != nil || !escRes.ApprovalRequired || escRes.ApprovalTokenID == "" || escRes.RequestedMode != ModeCopilot {
		t.Fatalf("expected fresh approval required for guide -> copilot, got (%+v, %v)", escRes, err)
	}
	if err := svc.OnResolved(t.Context(), &durable.ApprovalCard{
		ApprovalID: cards.cards[0].ApprovalID,
		TokenID:    cards.cards[0].TokenID,
		Kind:       durable.ApprovalKindDeviceGrant,
		ToolName:   cards.cards[0].ToolName,
		ResolvedBy: "owner-1",
	}, "approved"); err != nil {
		t.Fatalf("OnResolved mode escalation: %v", err)
	}

	reopenedStore, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore reopen: %v", err)
	}
	afterEsc, _, err := reopenedStore.GetSession(t.Context(), guideSess.ID)
	if err != nil || afterEsc.Mode != ModeCopilot {
		t.Fatalf("after escalation mode = %q (err=%v), want copilot", afterEsc.Mode, err)
	}
	if err := svc.Navigate(t.Context(), &ActionRequest{
		SessionID: guideSess.ID, ActionKind: "click", NodeRefID: "n_1", TargetAppID: "com.example.App",
	}); err != nil {
		t.Fatalf("post-escalation Navigate through real LiveAdapter must succeed: %v", err)
	}
	drv.mu.Lock()
	gotActions := drv.actions
	drv.mu.Unlock()
	if gotActions != 1 {
		t.Fatalf("expected 1 executed action in LiveAdapter driver after escalation, got %d", gotActions)
	}

	deEscRes, err := svc.TransitionSessionMode(t.Context(), &TransitionModeInput{
		OwnerID: "owner-1", SessionID: guideSess.ID, RequestedMode: ModeGuide,
	})
	if err != nil || deEscRes.ApprovalRequired || deEscRes.Mode != ModeGuide {
		t.Fatalf("copilot -> guide de-escalation must succeed immediately without approval, got (%+v, %v)", deEscRes, err)
	}
	drv.mu.Lock()
	bannerAfterDeEsc := drv.lastBanner
	drv.mu.Unlock()
	if !strings.Contains(bannerAfterDeEsc, "guiding") {
		t.Fatalf("expected HUD banner refreshed to guide text after de-escalation, got %q", bannerAfterDeEsc)
	}
	if err := svc.Navigate(t.Context(), &ActionRequest{
		SessionID: guideSess.ID, ActionKind: "click", NodeRefID: "n_1", TargetAppID: "com.example.App",
	}); !fault.HasCode(err, ErrorCodeGuideModeReadOnly) {
		t.Fatalf("post-de-escalation Navigate must fail astral_guide_mode_readonly, got %v", err)
	}
}
