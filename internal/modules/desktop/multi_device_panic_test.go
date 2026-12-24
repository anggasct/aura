package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type stubDesktopNodeDirectory struct {
	nodes []DesktopNodeInfo
}

func (s *stubDesktopNodeDirectory) ListPairedDesktopNodes(_ context.Context, _ string) ([]DesktopNodeInfo, error) {
	out := make([]DesktopNodeInfo, len(s.nodes))
	copy(out, s.nodes)
	return out, nil
}

type spyRemoteAbortBroadcaster struct {
	mu      sync.Mutex
	aborted []string
}

func (s *spyRemoteAbortBroadcaster) BroadcastNodeAbort(_ context.Context, deviceID string) error {
	s.mu.Lock()
	s.aborted = append(s.aborted, deviceID)
	s.mu.Unlock()
	return nil
}

type stubNodeInspector struct {
	statusByDevice map[string]NodeDeviceStatus
}

func (s *stubNodeInspector) InspectDesktopNode(_ context.Context, deviceID string) (NodeDeviceStatus, error) {
	st, ok := s.statusByDevice[deviceID]
	if !ok {
		return NodeDeviceStatus{}, Errorf(ErrorCodePolicyDenied, "device not found")
	}
	return st, nil
}

type stubNodeGrounderTransport struct {
	calls int
	res   GroundResult
	err   error
}

func (s *stubNodeGrounderTransport) GroundOnNode(_ context.Context, _, _, _ string, jpegBytes []byte, _ time.Duration) (GroundResult, error) {
	s.calls++
	if len(jpegBytes) == 0 || len(jpegBytes) > maxRemoteGrounderJPEGBytes {
		return GroundResult{}, Errorf(ErrorCodeInvalidArgument, "invalid jpeg payload size %d", len(jpegBytes))
	}
	if s.err != nil {
		return GroundResult{}, s.err
	}
	return s.res, nil
}

func TestPreApprovalTargetResolutionLeaseLockAndPanicCascades(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "multi-device-panic.db")
	db, err := sqlite.Open(t.Context(), dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	migs, err := sqlite.History(appdevice.Schema(), Schema())
	if err != nil {
		t.Fatalf("sqlite.History: %v", err)
	}
	if err := sqlite.Migrate(t.Context(), db, migs); err != nil {
		t.Fatalf("sqlite.Migrate: %v", err)
	}
	nowStr := time.Now().UTC().Format(utcNanoLayout)
	for _, devID := range []string{"devmacbook01", "devwindows01"} {
		if _, err := db.ExecContext(t.Context(), `
			INSERT INTO app_device (
				id, owner_id, principal_id, principal_class, name, platform,
				public_key_alg, public_key_b64, secret_sha256, capabilities_json,
				credential_version, paired_at, last_seen_at, idle_expires_at
			) VALUES (?, 'owner-1', 'owner-1', 'owner', ?, 'macos', 'ed25519', 'cHVi', ?, '["desktop_use"]', 1, ?, ?, ?)
		`, devID, devID, strings.Repeat("c", 64), nowStr, nowStr, nowStr); err != nil {
			t.Fatalf("seed app_device(%s): %v", devID, err)
		}
	}
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	dir := &stubDesktopNodeDirectory{
		nodes: []DesktopNodeInfo{
			{DeviceID: "devmacbook01", DisplayName: "MacBook Pro", OS: "macos", Online: true, ScreenUnlocked: true, ManifestSHA256: strings.Repeat("a", 64)},
			{DeviceID: "devwindows01", DisplayName: "Office Windows PC", OS: "windows", Online: true, ScreenUnlocked: true, ManifestSHA256: strings.Repeat("b", 64)},
		},
	}
	inspector := &stubNodeInspector{
		statusByDevice: map[string]NodeDeviceStatus{
			"devmacbook01": {
				DeviceID:                 "devmacbook01",
				OwnerID:                  "owner-1",
				Active:                   true,
				HasDesktopUseCapability:  true,
				ManifestSHA256:           strings.Repeat("a", 64),
				AccessibilityPermission:  "granted",
				ScreenRecordingPerm:      "granted",
				ScreenUnlocked:           true,
				InputMonitoringAvailable: true,
			},
			"devwindows01": {
				DeviceID:                 "devwindows01",
				OwnerID:                  "owner-1",
				Active:                   true,
				HasDesktopUseCapability:  true,
				ManifestSHA256:           strings.Repeat("b", 64),
				AccessibilityPermission:  "granted",
				ScreenRecordingPerm:      "granted",
				ScreenUnlocked:           true,
				InputMonitoringAvailable: true,
			},
		},
	}
	abortSpy := &spyRemoteAbortBroadcaster{}
	cfg := Default()
	cfg.Enabled = true
	cfg.LiveNode.Enabled = true

	svc, err := NewService(&ServiceDeps{
		Config:         cfg,
		Store:          store,
		VirtualBackend: &skillCompileFakeBackend{},
		NodeBackend:    &skillCompileFakeBackend{},
		NodeInspector:  inspector,
		NodeDirectory:  dir,
		RemoteAbort:    abortSpy,
		TaintRecorder:  &fakeTaintRecorder{},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	ops := NewOperations(svc)
	ownerCall := func(input any) *operation.Call {
		raw, mErr := json.Marshal(input)
		if mErr != nil {
			t.Fatalf("json.Marshal: %v", mErr)
		}
		return &operation.Call{
			Caller: operation.Caller{
				PrincipalID: "owner-1",
				Class:       principal.ClassOwner,
				SessionID:   "conv-1",
			},
			Input: raw,
		}
	}

	dec0, err := ops.policySessionStart(t.Context(), ownerCall(map[string]any{"target": "node"}))
	if err != nil || dec0.Outcome != operation.PolicyDeny || dec0.ReasonCode != string(ErrorCodePolicyDenied) {
		t.Fatalf("0 opted-in nodes must deny desktop_policy_denied before approval: dec=%+v err=%v", dec0, err)
	}

	for _, devID := range []string{"devmacbook01", "devwindows01"} {
		digest := strings.Repeat("a", 64)
		if devID == "devwindows01" {
			digest = strings.Repeat("b", 64)
		}
		if _, err := svc.SetNodePolicy(t.Context(), &NodePolicy{
			DeviceID:              devID,
			OwnerID:               "owner-1",
			OwnerEnabled:          true,
			AllowedApps:           []string{"com.figma.Desktop"},
			ManifestSHA256:        digest,
			RequireScreenUnlocked: true,
		}); err != nil {
			t.Fatalf("SetNodePolicy(%s): %v", devID, err)
		}
	}

	decAmb, err := ops.policySessionStart(t.Context(), ownerCall(map[string]any{"target": "node"}))
	if err != nil || decAmb.Outcome != operation.PolicyDeny || decAmb.ReasonCode != string(ErrorCodeTargetNodeAmbiguous) {
		t.Fatalf(">1 online opted-in nodes with omitted device_id must fail desktop_target_node_ambiguous: dec=%+v err=%v", decAmb, err)
	}
	if !strings.Contains(decAmb.DenyErr.Error(), "MacBook Pro") || !strings.Contains(decAmb.DenyErr.Error(), "Office Windows PC") {
		t.Fatalf("ambiguous target error must include friendly display names: %v", decAmb.DenyErr)
	}

	decNamed, err := ops.policySessionStart(t.Context(), ownerCall(map[string]any{"target": "node", "device_id": "Office Windows PC"}))
	if err != nil || decNamed.Outcome != operation.PolicyRequireApproval {
		t.Fatalf("friendly display_name resolution must require fresh approval: dec=%+v err=%v", decNamed, err)
	}
	joinedPreview := strings.Join(decNamed.PreviewLines, "\n")
	if !strings.Contains(joinedPreview, "devwindows01") || !strings.Contains(joinedPreview, strings.Repeat("b", 64)) {
		t.Fatalf("approval preview must bind canonical device_id and manifest_sha256: %s", joinedPreview)
	}
	pinnedDev, pinnedDigest := svc.ConsumePendingStartTarget("owner-1", "conv-1", "Office Windows PC")
	if pinnedDev != "devwindows01" || pinnedDigest != strings.Repeat("b", 64) {
		t.Fatalf("policySessionStart must pin canonical target & digest: dev=%q digest=%q", pinnedDev, pinnedDigest)
	}

	if _, err := svc.StartSession(t.Context(), &StartSessionInput{
		OwnerID:               "owner-1",
		ConversationSessionID: "conv-toctou",
		Target:                TargetNode,
		Mode:                  ModeGuide,
		DeviceID:              "Office Windows PC",
		PinnedDeviceID:        "devwindows01",
		PinnedManifestSHA256:  strings.Repeat("f", 64),
		FreshApproved:         true,
		IsOwnerPersona:        true,
	}); !fault.HasCode(err, ErrorCodePolicyDenied) {
		t.Fatalf("manifest drift after approval must fail desktop_policy_denied, got %v", err)
	}

	if _, err := svc.StartSession(t.Context(), &StartSessionInput{
		OwnerID:               "owner-1",
		ConversationSessionID: "conv-toctou-dev",
		Target:                TargetNode,
		Mode:                  ModeGuide,
		DeviceID:              "MacBook Pro",
		PinnedDeviceID:        "devwindows01",
		PinnedManifestSHA256:  strings.Repeat("b", 64),
		FreshApproved:         true,
		IsOwnerPersona:        true,
	}); !fault.HasCode(err, ErrorCodePolicyDenied) {
		t.Fatalf("target device swap after approval must fail desktop_policy_denied, got %v", err)
	}

	liveRec, err := svc.StartSession(t.Context(), &StartSessionInput{
		OwnerID:               "owner-1",
		ConversationSessionID: "conv-1",
		Target:                TargetNode,
		Mode:                  ModeGuide,
		DeviceID:              "Office Windows PC",
		FreshApproved:         true,
		IsOwnerPersona:        true,
	})
	if err != nil || liveRec.DeviceID != "devwindows01" {
		t.Fatalf("StartSession by friendly name: rec=%+v err=%v", liveRec, err)
	}

	if _, err := svc.StartSession(t.Context(), &StartSessionInput{
		OwnerID:               "owner-1",
		ConversationSessionID: "conv-2",
		Target:                TargetNode,
		Mode:                  ModeGuide,
		DeviceID:              "devwindows01",
		FreshApproved:         true,
		IsOwnerPersona:        true,
	}); !fault.HasCode(err, ErrorCodeNodeBusy) {
		t.Fatalf("concurrent second session on same live node must fail desktop_node_busy, got %v", err)
	}

	virtRec, err := svc.StartSession(t.Context(), &StartSessionInput{
		OwnerID:               "owner-1",
		ConversationSessionID: "conv-virt",
		Target:                TargetVirtual,
		IsOwnerPersona:        true,
	})
	if err != nil {
		t.Fatalf("StartSession virtual: %v", err)
	}

	devAbort, err := svc.AbortDeviceSessions(t.Context(), "owner-1", "devwindows01", "device panic")
	if err != nil || devAbort.AbortedCount != 1 || devAbort.AbortedSessionIDs[0] != liveRec.ID {
		t.Fatalf("AbortDeviceSessions must abort only devwindows01: res=%+v err=%v", devAbort, err)
	}
	virtStillActive, found, err := store.GetSession(t.Context(), virtRec.ID)
	if err != nil || !found || virtStillActive.State != StateActive {
		t.Fatalf("virtual session must remain active after single-device panic: rec=%+v err=%v", virtStillActive, err)
	}

	liveRec2, err := svc.StartSession(t.Context(), &StartSessionInput{
		OwnerID:               "owner-1",
		ConversationSessionID: "conv-3",
		Target:                TargetNode,
		Mode:                  ModeGuide,
		DeviceID:              "devmacbook01",
		FreshApproved:         true,
		IsOwnerPersona:        true,
	})
	if err != nil {
		t.Fatalf("StartSession macbook: %v", err)
	}

	globalAbort, err := svc.AbortAllActiveSessions(t.Context(), "owner-1", "global panic")
	if err != nil || globalAbort.AbortedCount != 2 {
		t.Fatalf("AbortAllActiveSessions expected 2 aborted sessions (virtual + live), got %+v err=%v", globalAbort, err)
	}
	abortSpy.mu.Lock()
	abortedDevs := append([]string(nil), abortSpy.aborted...)
	abortSpy.mu.Unlock()
	if len(abortedDevs) != 1 || abortedDevs[0] != "devmacbook01" {
		t.Fatalf("expected signed FrameNodeAbort broadcast to devmacbook01, got %v", abortedDevs)
	}

	_ = db.Close()
	db2, err := sqlite.Open(t.Context(), dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("reopen sqlite: %v", err)
	}
	defer func() { _ = db2.Close() }()
	store2, err := NewStore(db2)
	if err != nil {
		t.Fatalf("NewStore after restart: %v", err)
	}
	for _, id := range []string{virtRec.ID, liveRec2.ID} {
		rec, ok, gErr := store2.GetSession(t.Context(), id)
		if gErr != nil || !ok || rec.State != StateAbortedPanic {
			t.Fatalf("session %s must persist aborted_panic across restart: rec=%+v ok=%v err=%v", id, rec, ok, gErr)
		}
	}
}

func TestSplitComputeRemoteNodeGrounderEnforcesMaskedRectsAndZeroCloudEgress(t *testing.T) {
	t.Parallel()
	img := image.NewNRGBA(image.Rect(0, 0, 1000, 1000))
	img.SetNRGBA(10, 10, color.NRGBA{R: 50, G: 100, B: 150, A: 255})
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}

	transport := &stubNodeGrounderTransport{
		res: GroundResult{XNorm: 200, YNorm: 200, Confidence: 0.92, ElementLabel: "Export"},
	}
	gCfg := Default().Grounding
	gCfg.Preset = GroundingPresetLocalOnly
	gCfg.GrounderNodeID = "dev_homelab1"
	if err := gCfg.validate(); len(err) > 0 {
		t.Fatalf("valid split-compute grounding config rejected: %v", err)
	}

	cloudCalls := 0
	cloudStub := &stubGrounder{
		fn: func(_ context.Context, _ *GroundRequest) (GroundResult, error) {
			cloudCalls++
			return GroundResult{}, nil
		},
	}
	router := NewGroundingRouter(&gCfg, NewRemoteNodeGrounder(&gCfg, transport, "owner-1"), cloudStub)

	res, err := router.Ground(t.Context(), &GroundRequest{
		TargetDescription: "Export button",
		DisplayWidth:      1000,
		DisplayHeight:     1000,
		AllowedApps:       []string{"com.figma.Desktop"},
		Snapshot: &AccessibilitySnapshot{
			Nodes: []A11yNode{
				{RefID: "n_figma", AppID: "com.figma.Desktop", Bounds: image.Rect(0, 0, 500, 500)},
			},
		},
		MaskedFrame: &MaskedCapture{
			PNGBytes:    pngBuf.Bytes(),
			Width:       1000,
			Height:      1000,
			ScaleFactor: 1.0,
			MaskedRects: []image.Rectangle{image.Rect(600, 600, 800, 800)},
		},
	})
	if err != nil {
		t.Fatalf("split-compute remote grounding failed: %v", err)
	}
	if res.X != 200 || res.Y != 200 || res.Provider != "remote_node_grounder" || cloudCalls != 0 {
		t.Fatalf("unexpected split-compute grounding result: %+v cloudCalls=%d", res, cloudCalls)
	}

	transport.res = GroundResult{XNorm: 700, YNorm: 700, Confidence: 0.95, ElementLabel: "Password"}
	if _, err := router.Ground(t.Context(), &GroundRequest{
		TargetDescription: "Secret field",
		DisplayWidth:      1000,
		DisplayHeight:     1000,
		MaskedFrame: &MaskedCapture{
			PNGBytes:    pngBuf.Bytes(),
			Width:       1000,
			Height:      1000,
			ScaleFactor: 1.0,
			MaskedRects: []image.Rectangle{image.Rect(600, 600, 800, 800)},
		},
	}); !fault.HasCode(err, ErrorCodeAppNotAllowed) {
		t.Fatalf("split-compute coordinate inside MaskedRects must fail desktop_app_not_allowed, got %v", err)
	}
	if cloudCalls != 0 {
		t.Fatalf("local_only split-compute must emit 0 cloud calls, got %d", cloudCalls)
	}
}
