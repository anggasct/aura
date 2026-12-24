package desktop

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/sandbox"
)

type virtualAgentRequest struct {
	Op           string `json:"op"`
	SessionID    string `json:"session_id"`
	ActionKind   string `json:"action_kind,omitempty"`
	NodeRefID    string `json:"node_ref_id,omitempty"`
	X            int    `json:"x,omitempty"`
	Y            int    `json:"y,omitempty"`
	Text         string `json:"text,omitempty"`
	KeyCombo     string `json:"key_combo,omitempty"`
	ScrollDeltaX int    `json:"scroll_delta_x,omitempty"`
	ScrollDeltaY int    `json:"scroll_delta_y,omitempty"`
	SecretB64    string `json:"secret_b64,omitempty"`
	FPS          int    `json:"fps,omitempty"`
}

type virtualAgentResponse struct {
	OK          bool                   `json:"ok"`
	Error       string                 `json:"error,omitempty"`
	Snapshot    *AccessibilitySnapshot `json:"snapshot,omitempty"`
	PNGBase64   string                 `json:"png_b64,omitempty"`
	Width       int                    `json:"width,omitempty"`
	Height      int                    `json:"height,omitempty"`
	Perceptual  string                 `json:"perceptual,omitempty"`
	MaskedCount int                    `json:"masked_count,omitempty"`
}

type virtualSessionHandle struct {
	sessionID              string
	workDir                string
	proc                   *sandbox.DesktopProcess
	mediator               *SOCKS5Mediator
	cancel                 context.CancelFunc
	allowedApps            []string
	sensitiveApps          []string
	builtinDenylistEnabled bool
	ioMu                   sync.Mutex
	scanner                *bufio.Scanner
	idleMu                 sync.Mutex
	idleTimer              *time.Timer
	closeOnce              sync.Once
}

func (h *virtualSessionHandle) touchIdle(idleTimeout time.Duration) {
	if idleTimeout <= 0 {
		return
	}
	h.idleMu.Lock()
	if h.idleTimer != nil {
		h.idleTimer.Reset(idleTimeout)
	}
	h.idleMu.Unlock()
}

func (h *virtualSessionHandle) close() error {
	var err error
	h.closeOnce.Do(func() {
		h.idleMu.Lock()
		if h.idleTimer != nil {
			h.idleTimer.Stop()
		}
		h.idleMu.Unlock()
		if h.cancel != nil {
			h.cancel()
		}
		if h.mediator != nil {
			_ = h.mediator.Close()
		}
		if h.proc != nil {
			err = h.proc.Close()
		}
		if h.workDir != "" {
			_ = os.RemoveAll(h.workDir)
		}
	})
	return err
}

func (h *virtualSessionHandle) roundTrip(req *virtualAgentRequest) (*virtualAgentResponse, error) {
	h.ioMu.Lock()
	defer h.ioMu.Unlock()

	if h.proc == nil || h.proc.ControlWriter() == nil {
		return nil, Errorf(ErrorCodeBackendFailed, "virtual desktop control channel unavailable")
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return nil, Wrapf(ErrorCodeBackendFailed, err, "encode virtual desktop command")
	}
	raw = append(raw, '\n')
	if _, err := h.proc.ControlWriter().Write(raw); err != nil {
		return nil, Wrapf(ErrorCodeBackendFailed, err, "write virtual desktop command")
	}
	if !h.scanner.Scan() {
		if scanErr := h.scanner.Err(); scanErr != nil {
			return nil, Wrapf(ErrorCodeBackendFailed, scanErr, "read virtual desktop response")
		}
		return nil, Errorf(ErrorCodeBackendFailed, "virtual desktop control channel closed")
	}
	var resp virtualAgentResponse
	if err := json.Unmarshal(h.scanner.Bytes(), &resp); err != nil {
		return nil, Wrapf(ErrorCodeBackendFailed, err, "decode virtual desktop response")
	}
	if !resp.OK {
		return nil, Errorf(ErrorCodeBackendFailed, "virtual desktop agent rejected command: %s", resp.Error)
	}
	return &resp, nil
}

type VirtualDesktopBackend struct {
	cfg           VirtualConfig
	maskPaddingPx int
	previewCfg    PreviewConfig
	resolver      egress.Resolver
	agentBin      string
	now           func() time.Time

	slots chan struct{}
	queue chan struct{}

	mu       sync.Mutex
	sessions map[string]*virtualSessionHandle
}

func NewVirtualDesktopBackend(cfg *VirtualConfig, resolver egress.Resolver, agentBin string, now func() time.Time) *VirtualDesktopBackend {
	return NewVirtualDesktopBackendWithOptions(cfg, 4, Default().Preview, resolver, agentBin, now)
}

func NewVirtualDesktopBackendWithOptions(cfg *VirtualConfig, maskPaddingPx int, previewCfg PreviewConfig, resolver egress.Resolver, agentBin string, now func() time.Time) *VirtualDesktopBackend {
	var c VirtualConfig
	if cfg != nil {
		c = *cfg
	}
	qCap := c.QueueCapacity
	if qCap < 1 {
		qCap = 2
	}
	if now == nil {
		now = time.Now
	}
	return &VirtualDesktopBackend{
		cfg:           c,
		maskPaddingPx: maskPaddingPx,
		previewCfg:    previewCfg,
		resolver:      resolver,
		agentBin:      agentBin,
		now:           now,
		slots:         make(chan struct{}, 1),
		queue:         make(chan struct{}, qCap),
		sessions:      make(map[string]*virtualSessionHandle),
	}
}

func CheckVirtualRuntimeSupport(displayBackend string) (supported bool, reason string) {
	if runtime.GOOS != "linux" {
		return false, "linux_host_required"
	}
	primitives, err := sandbox.Negotiate()
	if err != nil || sandbox.Require(primitives) != nil {
		return false, "userns_or_cgroup_v2_unavailable"
	}
	bin := "Xvfb"
	if displayBackend == DisplayBackendWaylandHeadless {
		bin = "weston"
	}
	if _, err := exec.LookPath(bin); err != nil {
		return false, "missing_display_server:" + bin
	}
	return true, ""
}

func (b *VirtualDesktopBackend) Start(ctx context.Context, req *StartBackendRequest) (BackendSession, error) {
	if req == nil {
		return BackendSession{}, Errorf(ErrorCodeInvalidArgument, "start backend request must not be nil")
	}
	ok, reason := CheckVirtualRuntimeSupport(b.cfg.DisplayBackend)
	if !ok {
		return BackendSession{}, Errorf(ErrorCodeCapabilityUnavailable, "virtual desktop unavailable: %s", reason)
	}
	if b.agentBin == "" {
		return BackendSession{}, Errorf(ErrorCodeCapabilityUnavailable, "virtual desktop agent binary not configured")
	}

	select {
	case b.queue <- struct{}{}:
	default:
		return BackendSession{}, Errorf(ErrorCodeResourceExhausted, "virtual desktop session queue is full")
	}
	defer func() { <-b.queue }()

	select {
	case b.slots <- struct{}{}:
	case <-ctx.Done():
		return BackendSession{}, Wrapf(ErrorCodeTimeout, ctx.Err(), "waiting for virtual desktop slot")
	}

	releaseSlot := true
	defer func() {
		if releaseSlot {
			<-b.slots
		}
	}()

	w, h, err := ParseResolution(req.Resolution)
	if err != nil {
		w, h, err = ParseResolution(b.cfg.Resolution)
		if err != nil {
			return BackendSession{}, err
		}
	}

	workDir, err := os.MkdirTemp("", "aura-desktop-*")
	if err != nil {
		return BackendSession{}, Wrapf(ErrorCodeBackendFailed, err, "create virtual desktop run dir")
	}

	spec := &sandbox.DesktopSpec{
		WorkingDir:     workDir,
		ReadWritePaths: []string{workDir},
		AllowEnv: []string{
			"HOME=" + workDir,
			"XDG_RUNTIME_DIR=" + workDir,
			"AURA_DESKTOP_BACKEND=" + b.cfg.DisplayBackend,
			"AURA_DESKTOP_RESOLUTION=" + fmt.Sprintf("%dx%d", w, h),
			"AURA_DESKTOP_MASK_PADDING_PX=" + strconv.Itoa(b.maskPaddingPx),
		},
		Limits: sandbox.Limits{
			Timeout:         time.Duration(b.cfg.SessionMaxDuration),
			MemoryBytes:     int64(b.cfg.MaxMemoryBytes),
			MaxProcesses:    int64(b.cfg.MaxProcesses),
			FileBytes:       DesktopFileBytes,
			MaxOpenFiles:    DesktopMaxOpenFiles,
			RunDirBytes:     int64(b.cfg.MaxRunDirBytes),
			CPUQuotaPercent: b.cfg.CPUQuotaPercent,
		},
		Command: b.agentBin,
		Args:    []string{"--session-id=" + req.SessionID, "--width=" + strconv.Itoa(w), "--height=" + strconv.Itoa(h)},
	}

	proc, err := sandbox.LaunchDesktop(ctx, spec)
	if err != nil {
		_ = os.RemoveAll(workDir)
		return BackendSession{}, Wrapf(ErrorCodeCapabilityUnavailable, err, "launch virtual desktop sandbox")
	}

	sessCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	mediator := NewSOCKS5Mediator(b.resolver, b.cfg.AllowedPorts, b.cfg.AllowedHosts)
	go func() {
		_ = mediator.Serve(sessCtx, proc.Listener())
	}()

	scanner := bufio.NewScanner(proc.ControlReader())
	scanner.Buffer(make([]byte, 64<<10), 24<<20)

	handle := &virtualSessionHandle{
		sessionID:              req.SessionID,
		workDir:                workDir,
		proc:                   proc,
		mediator:               mediator,
		cancel:                 cancel,
		allowedApps:            append([]string(nil), req.AllowedApps...),
		sensitiveApps:          append([]string(nil), req.SensitiveApps...),
		builtinDenylistEnabled: req.BuiltinDenylistEnabled,
		scanner:                scanner,
	}
	if idle := time.Duration(b.cfg.SessionIdleTimeout); idle > 0 {
		sid := req.SessionID
		handle.idleTimer = time.AfterFunc(idle, func() {
			_ = b.Close(sessCtx, sid)
		})
	}

	b.mu.Lock()
	b.sessions[req.SessionID] = handle
	b.mu.Unlock()
	releaseSlot = false

	return BackendSession{
		SessionID:     req.SessionID,
		Target:        TargetVirtual,
		DisplayWidth:  w,
		DisplayHeight: h,
		StartedAt:     b.now().UTC(),
	}, nil
}

func (b *VirtualDesktopBackend) getHandle(sessionID string) (*virtualSessionHandle, error) {
	b.mu.Lock()
	h := b.sessions[sessionID]
	b.mu.Unlock()
	if h == nil {
		return nil, Errorf(ErrorCodeSessionNotFound, "virtual desktop session not found")
	}
	h.touchIdle(time.Duration(b.cfg.SessionIdleTimeout))
	return h, nil
}

func (b *VirtualDesktopBackend) Inspect(_ context.Context, sessionID string) (*AccessibilitySnapshot, error) {
	h, err := b.getHandle(sessionID)
	if err != nil {
		return nil, err
	}
	resp, err := h.roundTrip(&virtualAgentRequest{Op: "inspect", SessionID: sessionID})
	if err != nil {
		return nil, err
	}
	if resp.Snapshot == nil {
		return nil, Errorf(ErrorCodeBackendFailed, "virtual desktop agent returned empty snapshot")
	}
	return resp.Snapshot, nil
}

func (b *VirtualDesktopBackend) CaptureMasked(_ context.Context, sessionID string) (*MaskedCapture, error) {
	h, err := b.getHandle(sessionID)
	if err != nil {
		return nil, err
	}
	resp, err := h.roundTrip(&virtualAgentRequest{Op: "capture_masked", SessionID: sessionID})
	if err != nil {
		return nil, err
	}
	pngBytes, err := base64.StdEncoding.DecodeString(resp.PNGBase64)
	if err != nil {
		return nil, Wrapf(ErrorCodeBackendFailed, err, "decode masked png payload")
	}
	snap := resp.Snapshot
	if snap == nil {
		inspResp, inspErr := h.roundTrip(&virtualAgentRequest{Op: "inspect", SessionID: sessionID})
		if inspErr != nil || inspResp == nil || inspResp.Snapshot == nil {
			return nil, Errorf(ErrorCodePrivacyMaskFailed, "virtual desktop snapshot unavailable for privacy shielding")
		}
		snap = inspResp.Snapshot
	}
	return b.applyVirtualPrivacyMask(h, pngBytes, resp.Width, resp.Height, resp.Perceptual, resp.MaskedCount, snap)
}

func (b *VirtualDesktopBackend) applyVirtualPrivacyMask(h *virtualSessionHandle, pngBytes []byte, width, height int, perceptual string, maskedCount int, snap *AccessibilitySnapshot) (*MaskedCapture, error) {
	if snap == nil {
		return nil, Errorf(ErrorCodePrivacyMaskFailed, "virtual desktop snapshot unavailable for privacy shielding")
	}
	snapCopy := *snap
	decoded, decErr := png.Decode(bytes.NewReader(pngBytes))
	if decErr != nil {
		return nil, Wrapf(ErrorCodePrivacyMaskFailed, decErr, "decode virtual frame for privacy mask")
	}
	bounds := decoded.Bounds()
	if snapCopy.DisplayWidth <= 0 {
		if width > 0 {
			snapCopy.DisplayWidth = width
		} else {
			snapCopy.DisplayWidth = bounds.Dx()
		}
	}
	if snapCopy.DisplayHeight <= 0 {
		if height > 0 {
			snapCopy.DisplayHeight = height
		} else {
			snapCopy.DisplayHeight = bounds.Dy()
		}
	}
	maskRects := CollectMaskRectsWithPolicy(&snapCopy, h.allowedApps, h.sensitiveApps, h.builtinDenylistEnabled, b.maskPaddingPx)
	if len(maskRects) > 0 {
		encoded, encErr := EncodeMaskedPNG(decoded, maskRects, 0)
		if encErr != nil {
			return nil, encErr
		}
		encoded.MaskedRects = maskRects
		encoded.ScaleFactor = 1.0
		encoded.CapturedAt = b.now().UTC()
		return encoded, nil
	}
	return &MaskedCapture{
		PNGBytes:    pngBytes,
		Width:       bounds.Dx(),
		Height:      bounds.Dy(),
		ScaleFactor: 1.0,
		Perceptual:  perceptual,
		MaskedCount: maskedCount,
		CapturedAt:  b.now().UTC(),
	}, nil
}

func (b *VirtualDesktopBackend) PerformAction(_ context.Context, req *ActionRequest) error {
	if req == nil {
		return Errorf(ErrorCodeInvalidArgument, "action request must not be nil")
	}
	h, err := b.getHandle(req.SessionID)
	if err != nil {
		return err
	}
	_, err = h.roundTrip(&virtualAgentRequest{
		Op:           "action",
		SessionID:    req.SessionID,
		ActionKind:   req.ActionKind,
		NodeRefID:    req.NodeRefID,
		X:            req.X,
		Y:            req.Y,
		Text:         req.Text,
		KeyCombo:     req.KeyCombo,
		ScrollDeltaX: req.ScrollDeltaX,
		ScrollDeltaY: req.ScrollDeltaY,
	})
	return err
}

func (b *VirtualDesktopBackend) InjectSecret(_ context.Context, req *SecretInjectRequest) error {
	if req == nil {
		return Errorf(ErrorCodeInvalidArgument, "secret inject request must not be nil")
	}
	defer ZeroBytes(req.PlaintextBytes)
	h, err := b.getHandle(req.SessionID)
	if err != nil {
		return err
	}
	encoded := base64.StdEncoding.EncodeToString(req.PlaintextBytes)
	_, err = h.roundTrip(&virtualAgentRequest{
		Op:        "inject_secret",
		SessionID: req.SessionID,
		NodeRefID: req.NodeRefID,
		SecretB64: encoded,
	})
	return err
}

func (b *VirtualDesktopBackend) SubscribePreview(ctx context.Context, sessionID string, fps int) (<-chan PreviewFrame, error) {
	if _, err := b.getHandle(sessionID); err != nil {
		return nil, err
	}
	if fps < MinPreviewFPS {
		fps = MinPreviewFPS
	}
	if fps > MaxPreviewFPS {
		fps = MaxPreviewFPS
	}
	ch := make(chan PreviewFrame, 4)
	go func() {
		defer close(ch)
		ticker := time.NewTicker(time.Second / time.Duration(fps))
		defer ticker.Stop()
		var seq uint64
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				capture, err := b.CaptureMasked(ctx, sessionID)
				if err != nil {
					return
				}
				frameBytes := capture.PNGBytes
				mediaType := "image/png"
				width := capture.Width
				height := capture.Height
				if img, decErr := png.Decode(bytes.NewReader(capture.PNGBytes)); decErr == nil {
					if jpegBytes, w, h, encErr := EncodeMaskedPreviewJPEG(img, nil, b.previewCfg.MaxWidth, b.previewCfg.MaxHeight, int(b.previewCfg.MaxFrameBytes)); encErr == nil {
						frameBytes = jpegBytes
						mediaType = "image/jpeg"
						width = w
						height = h
					}
				}
				seq++
				frame := PreviewFrame{
					SessionID:  sessionID,
					Seq:        seq,
					MediaType:  mediaType,
					Bytes:      frameBytes,
					Width:      width,
					Height:     height,
					CapturedAt: capture.CapturedAt,
				}
				select {
				case ch <- frame:
				default:
				}
			}
		}
	}()
	return ch, nil
}

func (b *VirtualDesktopBackend) Abort(ctx context.Context, sessionID, _ string) error {
	return b.Close(ctx, sessionID)
}

func (b *VirtualDesktopBackend) Close(_ context.Context, sessionID string) error {
	b.mu.Lock()
	h, ok := b.sessions[sessionID]
	if ok {
		delete(b.sessions, sessionID)
	}
	b.mu.Unlock()
	if !ok {
		return nil
	}
	err := h.close()
	select {
	case <-b.slots:
	default:
	}
	return err
}
