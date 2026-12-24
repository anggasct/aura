package desktop

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image"
	"io"
	"sync"
	"sync/atomic"
)

const (
	AstralIPCVersion   = "astral.ipc.v1"
	FrameKindJSON      = byte(0x01)
	FrameKindJSONBin   = byte(0x02)
	MaxIPCFrameBytes   = 16 * 1024 * 1024
	frameHeaderLen     = 5
	defaultEventBufCap = 64
)

type wireRect struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

func wireRectToImage(r wireRect) image.Rectangle {
	return image.Rect(r.X, r.Y, r.X+r.Width, r.Y+r.Height)
}

func imageRectToWire(r image.Rectangle) wireRect {
	return wireRect{
		X:      r.Min.X,
		Y:      r.Min.Y,
		Width:  r.Dx(),
		Height: r.Dy(),
	}
}

type wireEnvelope struct {
	Version string          `json:"v"`
	ID      uint64          `json:"id"`
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

type wireErrorPayload struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type wireNode struct {
	RefID         string   `json:"ref_id"`
	Role          string   `json:"role"`
	Name          string   `json:"name"`
	AppID         string   `json:"app_id"`
	WindowTitle   string   `json:"window_title"`
	Bounds        wireRect `json:"bounds"`
	Depth         int      `json:"depth"`
	Editable      bool     `json:"editable"`
	PasswordField bool     `json:"password_field"`
}

type wireSnapshot struct {
	FocusedApp string     `json:"focused_app"`
	FocusedRef string     `json:"focused_ref"`
	Elements   []wireNode `json:"elements"`
	Truncated  bool       `json:"truncated"`
}

type wireCapturedFrame struct {
	Seq             uint64     `json:"seq"`
	Width           int        `json:"width"`
	Height          int        `json:"height"`
	ScaleFactor     float32    `json:"scale_factor"`
	DownscaleRatio  float32    `json:"downscale_ratio"`
	Changed         bool       `json:"changed"`
	DirtyRects      []wireRect `json:"dirty_rects"`
	MaskedRects     []wireRect `json:"masked_rects"`
	MaskedCount     int        `json:"masked_count"`
	PerceptualHash  string     `json:"perceptual_hash"`
	OverlayExcluded bool       `json:"overlay_excluded"`
	Format          string     `json:"format"`
}

type wireOverlayHighlight struct {
	Rect  wireRect `json:"rect"`
	Label string   `json:"label,omitempty"`
}

type wireOverlayState struct {
	SessionID              string                 `json:"session_id"`
	Mode                   string                 `json:"mode"`
	Visible                bool                   `json:"visible"`
	Cursor                 *OverlayCursor         `json:"cursor,omitempty"`
	Highlights             []wireOverlayHighlight `json:"highlights"`
	BannerText             string                 `json:"banner_text"`
	PendingApprovalID      string                 `json:"pending_approval_id,omitempty"`
	PendingApprovalSummary string                 `json:"pending_approval_summary,omitempty"`
	PendingTargetRect      *wireRect              `json:"pending_target_rect,omitempty"`
}

type ipcResponse struct {
	env wireEnvelope
	bin []byte
	err error
}

type IPCDriver struct {
	conn   io.ReadWriteCloser
	events chan DriverEvent

	writeMu sync.Mutex
	nextID  atomic.Uint64

	pendingMu sync.Mutex
	pending   map[uint64]chan ipcResponse
	closed    bool

	done chan struct{}
}

func DialIPCDriver(ctx context.Context, bootstrap IPCBootstrap) (*IPCDriver, error) {
	if bootstrap.IPCAddr == "" || len(bootstrap.Token) < 32 {
		return nil, Errorf(ErrorCodeInvalidArgument, "valid ipc_addr and token are required")
	}
	conn, err := dialLocalIPC(ctx, bootstrap.IPCAddr)
	if err != nil {
		return nil, err
	}
	return NewIPCDriverFromConn(ctx, conn, bootstrap.Token)
}

func NewIPCDriverFromConn(ctx context.Context, conn io.ReadWriteCloser, token string) (*IPCDriver, error) {
	if conn == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "ipc connection must not be nil")
	}
	if len(token) < 32 {
		_ = conn.Close()
		return nil, Errorf(ErrorCodeInvalidArgument, "ipc auth token must be at least 32 characters")
	}
	d := &IPCDriver{
		conn:    conn,
		events:  make(chan DriverEvent, defaultEventBufCap),
		pending: make(map[uint64]chan ipcResponse),
		done:    make(chan struct{}),
	}
	go d.readLoop()

	if _, _, err := d.call(ctx, FrameKindJSON, "auth", struct {
		Token string `json:"token"`
	}{Token: token}, nil); err != nil {
		_ = d.Close()
		return nil, err
	}
	return d, nil
}

func (d *IPCDriver) Close() error {
	if d == nil {
		return nil
	}
	d.pendingMu.Lock()
	if d.closed {
		d.pendingMu.Unlock()
		<-d.done
		return nil
	}
	d.closed = true
	d.pendingMu.Unlock()

	err := d.conn.Close()
	<-d.done
	return err
}

func (d *IPCDriver) Events() <-chan DriverEvent {
	return d.events
}

func WriteIPCFrame(w io.Writer, kind byte, jsonBytes, binBytes []byte) error {
	if kind != FrameKindJSON && kind != FrameKindJSONBin {
		return Errorf(ErrorCodeInvalidArgument, "unsupported ipc frame kind")
	}
	if kind == FrameKindJSON && len(binBytes) > 0 {
		return Errorf(ErrorCodeInvalidArgument, "json-only ipc frame must not carry binary payload")
	}
	const maxBody = MaxIPCFrameBytes - frameHeaderLen
	jsonLen := len(jsonBytes)
	binLen := len(binBytes)
	if jsonLen > maxBody || binLen > maxBody-jsonLen {
		return Errorf(ErrorCodeInvalidArgument, "ipc frame exceeds 16 MiB cap")
	}
	totalLen := frameHeaderLen + jsonLen + binLen
	var header [9]byte
	binary.BigEndian.PutUint32(header[0:4], uint32(totalLen&0x0fffffff))
	header[4] = kind
	binary.BigEndian.PutUint32(header[5:9], uint32(jsonLen&0x0fffffff))
	if _, err := w.Write(header[:]); err != nil {
		return Wrapf(ErrorCodeBackendFailed, err, "write ipc frame header")
	}
	if _, err := w.Write(jsonBytes); err != nil {
		return Wrapf(ErrorCodeBackendFailed, err, "write ipc frame json")
	}
	if len(binBytes) > 0 {
		if _, err := w.Write(binBytes); err != nil {
			return Wrapf(ErrorCodeBackendFailed, err, "write ipc frame binary")
		}
	}
	return nil
}

func ReadIPCFrame(r io.Reader) (kind byte, jsonBytes, binBytes []byte, err error) {
	var lenBuf [4]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return 0, nil, nil, err
	}
	totalLen := int(binary.BigEndian.Uint32(lenBuf[:]))
	if totalLen < frameHeaderLen || totalLen > MaxIPCFrameBytes {
		return 0, nil, nil, Errorf(ErrorCodeInvalidArgument, "ipc frame length out of bounds")
	}
	var prefix [5]byte
	if _, err := io.ReadFull(r, prefix[:]); err != nil {
		return 0, nil, nil, err
	}
	kind = prefix[0]
	if kind != FrameKindJSON && kind != FrameKindJSONBin {
		return 0, nil, nil, Errorf(ErrorCodeInvalidArgument, "unknown ipc frame kind")
	}
	jsonLen := int(binary.BigEndian.Uint32(prefix[1:5]))
	bodyLen := totalLen - frameHeaderLen
	if jsonLen < 0 || jsonLen > bodyLen {
		return 0, nil, nil, Errorf(ErrorCodeInvalidArgument, "ipc json length exceeds frame body")
	}
	binLen := bodyLen - jsonLen
	if kind == FrameKindJSON && binLen > 0 {
		return 0, nil, nil, Errorf(ErrorCodeInvalidArgument, "json-only ipc frame has trailing binary payload")
	}

	jsonBytes = make([]byte, jsonLen)
	if _, err := io.ReadFull(r, jsonBytes); err != nil {
		return 0, nil, nil, err
	}
	if binLen > 0 {
		binBytes = make([]byte, binLen)
		if _, err := io.ReadFull(r, binBytes); err != nil {
			return 0, nil, nil, err
		}
	}
	return kind, jsonBytes, binBytes, nil
}

func (d *IPCDriver) readLoop() {
	defer close(d.done)
	defer close(d.events)

	br := bufio.NewReaderSize(d.conn, 64*1024)
	for {
		_, jsonBytes, binBytes, err := ReadIPCFrame(br)
		if err != nil {
			d.failAllPending(err)
			return
		}
		var env wireEnvelope
		if err := json.Unmarshal(jsonBytes, &env); err != nil {
			clear(binBytes)
			continue
		}
		if env.ID == 0 {
			d.dispatchPushEvent(env)
			clear(binBytes)
			continue
		}
		d.pendingMu.Lock()
		ch := d.pending[env.ID]
		delete(d.pending, env.ID)
		d.pendingMu.Unlock()
		if ch != nil {
			ch <- ipcResponse{env: env, bin: binBytes}
		} else {
			clear(binBytes)
		}
	}
}

func (d *IPCDriver) failAllPending(err error) {
	d.pendingMu.Lock()
	d.closed = true
	for id, ch := range d.pending {
		ch <- ipcResponse{err: Wrapf(ErrorCodeBackendFailed, err, "astral ipc disconnected")}
		delete(d.pending, id)
	}
	d.pendingMu.Unlock()
}

func (d *IPCDriver) dispatchPushEvent(env wireEnvelope) {
	switch env.Type {
	case "physical_override":
		var payload struct {
			SessionID         string `json:"session_id"`
			Reason            string `json:"reason"`
			DetectedLatencyMs uint64 `json:"detected_latency_ms"`
			TimestampUnixMs   int64  `json:"timestamp_unix_ms"`
		}
		if err := json.Unmarshal(env.Payload, &payload); err != nil {
			return
		}
		ev := DriverEvent{
			Kind:              DriverEventPhysicalOverride,
			SessionID:         payload.SessionID,
			Reason:            payload.Reason,
			DetectedLatencyMs: payload.DetectedLatencyMs,
			TimestampUnixMs:   payload.TimestampUnixMs,
		}
		select {
		case d.events <- ev:
		default:
			select {
			case <-d.events:
			default:
			}
			select {
			case d.events <- ev:
			default:
			}
		}
	case "overlay_user_action":
		var payload struct {
			SessionID  string `json:"session_id"`
			Action     string `json:"action"`
			ApprovalID string `json:"approval_id"`
		}
		if err := json.Unmarshal(env.Payload, &payload); err != nil {
			return
		}
		ev := DriverEvent{
			Kind:       DriverEventOverlayUserAction,
			SessionID:  payload.SessionID,
			Action:     payload.Action,
			ApprovalID: payload.ApprovalID,
		}
		select {
		case d.events <- ev:
		default:
			select {
			case <-d.events:
			default:
			}
			select {
			case d.events <- ev:
			default:
			}
		}
	}
}

func mapWireError(code, msg string) error {
	switch code {
	case "astral_ipc_unauthorized":
		return Errorf(ErrorCodeIPCUnauthorized, "%s", msg)
	case "astral_permission_denied":
		return Errorf(ErrorCodePermissionDenied, "%s", msg)
	case "astral_device_locked":
		return Errorf(ErrorCodeDeviceLocked, "%s", msg)
	case "astral_guide_mode_readonly":
		return Errorf(ErrorCodeGuideModeReadOnly, "%s", msg)
	case "astral_overlay_exclusion_failed":
		return Errorf(ErrorCodeOverlayExclusionFailed, "%s", msg)
	case "astral_privacy_mask_failed":
		return Errorf(ErrorCodePrivacyMaskFailed, "%s", msg)
	case "astral_session_aborted":
		return Errorf(ErrorCodePanicAborted, "%s", msg)
	case "astral_not_password_field":
		return Errorf(ErrorCodeNotPasswordField, "%s", msg)
	case "invalid_argument", "astral_invalid_argument":
		return Errorf(ErrorCodeInvalidArgument, "%s", msg)
	default:
		return Errorf(ErrorCodeBackendFailed, "%s: %s", code, msg)
	}
}

func (d *IPCDriver) call(ctx context.Context, kind byte, msgType string, payload any, bin []byte) (wireEnvelope, []byte, error) {
	if d == nil {
		return wireEnvelope{}, nil, Errorf(ErrorCodeBackendFailed, "ipc driver is not initialized")
	}
	id := d.nextID.Add(1)
	rawPayload, err := json.Marshal(payload)
	if err != nil {
		return wireEnvelope{}, nil, Wrapf(ErrorCodeInvalidArgument, err, "encode ipc payload")
	}
	defer clear(rawPayload)
	rawEnv, err := json.Marshal(wireEnvelope{
		Version: AstralIPCVersion,
		ID:      id,
		Type:    msgType,
		Payload: rawPayload,
	})
	if err != nil {
		return wireEnvelope{}, nil, Wrapf(ErrorCodeInvalidArgument, err, "encode ipc envelope")
	}
	defer clear(rawEnv)

	respCh := make(chan ipcResponse, 1)
	d.pendingMu.Lock()
	if d.closed {
		d.pendingMu.Unlock()
		return wireEnvelope{}, nil, Errorf(ErrorCodeBackendFailed, "astral ipc connection is closed")
	}
	d.pending[id] = respCh
	d.pendingMu.Unlock()

	d.writeMu.Lock()
	writeErr := WriteIPCFrame(d.conn, kind, rawEnv, bin)
	d.writeMu.Unlock()
	if writeErr != nil {
		d.pendingMu.Lock()
		delete(d.pending, id)
		d.pendingMu.Unlock()
		return wireEnvelope{}, nil, writeErr
	}

	select {
	case <-ctx.Done():
		d.pendingMu.Lock()
		delete(d.pending, id)
		d.pendingMu.Unlock()
		return wireEnvelope{}, nil, ctx.Err()
	case resp := <-respCh:
		if resp.err != nil {
			return wireEnvelope{}, nil, resp.err
		}
		if resp.env.Type == "error" {
			var errPayload wireErrorPayload
			if unmarshalErr := json.Unmarshal(resp.env.Payload, &errPayload); unmarshalErr != nil {
				return wireEnvelope{}, nil, errors.New("astral ipc returned error")
			}
			return wireEnvelope{}, nil, mapWireError(errPayload.Code, errPayload.Message)
		}
		return resp.env, resp.bin, nil
	}
}

func (d *IPCDriver) OSStatus(ctx context.Context) (OSStatus, error) {
	env, _, err := d.call(ctx, FrameKindJSON, "os_status", struct{}{}, nil)
	if err != nil {
		return OSStatus{}, err
	}
	var out OSStatus
	if err := json.Unmarshal(env.Payload, &out); err != nil {
		return OSStatus{}, Wrapf(ErrorCodeBackendFailed, err, "decode os_status")
	}
	return out, nil
}

func (d *IPCDriver) ListRunningApps(ctx context.Context) ([]RunningApp, error) {
	env, _, err := d.call(ctx, FrameKindJSON, "list_running_apps", struct{}{}, nil)
	if err != nil {
		return nil, err
	}
	var out struct {
		Apps []RunningApp `json:"apps"`
	}
	if err := json.Unmarshal(env.Payload, &out); err != nil {
		return nil, Wrapf(ErrorCodeBackendFailed, err, "decode list_running_apps")
	}
	return out.Apps, nil
}

func (d *IPCDriver) StartSession(ctx context.Context, cfg *DriverSessionConfig) error {
	if cfg == nil {
		return Errorf(ErrorCodeInvalidArgument, "session config must not be nil")
	}
	_, _, err := d.call(ctx, FrameKindJSON, "session_start", cfg, nil)
	return err
}

func (d *IPCDriver) StopSession(ctx context.Context, sessionID, reason string) error {
	_, _, err := d.call(ctx, FrameKindJSON, "session_stop", struct {
		SessionID string `json:"session_id"`
		Reason    string `json:"reason"`
	}{
		SessionID: sessionID,
		Reason:    reason,
	}, nil)
	return err
}

func (d *IPCDriver) Snapshot(ctx context.Context, sessionID string, opts SnapshotOptions) (*DriverSnapshot, error) {
	env, _, err := d.call(ctx, FrameKindJSON, "snapshot", struct {
		SessionID string `json:"session_id"`
		MaxNodes  int    `json:"max_nodes"`
		MaxDepth  int    `json:"max_depth"`
	}{
		SessionID: sessionID,
		MaxNodes:  opts.MaxNodes,
		MaxDepth:  opts.MaxDepth,
	}, nil)
	if err != nil {
		return nil, err
	}
	var wire wireSnapshot
	if err := json.Unmarshal(env.Payload, &wire); err != nil {
		return nil, Wrapf(ErrorCodeBackendFailed, err, "decode snapshot")
	}
	elements := make([]NodeElement, 0, len(wire.Elements))
	for i := range wire.Elements {
		el := &wire.Elements[i]
		elements = append(elements, NodeElement{
			RefID:         el.RefID,
			Role:          el.Role,
			Name:          el.Name,
			AppID:         el.AppID,
			WindowTitle:   el.WindowTitle,
			Bounds:        wireRectToImage(el.Bounds),
			Depth:         el.Depth,
			Editable:      el.Editable,
			PasswordField: el.PasswordField,
		})
	}
	return &DriverSnapshot{
		FocusedApp: wire.FocusedApp,
		FocusedRef: wire.FocusedRef,
		Elements:   elements,
		Truncated:  wire.Truncated,
	}, nil
}

func (d *IPCDriver) CaptureMaskedFrame(ctx context.Context, sessionID string, opts CaptureOptions) (*DriverCapturedFrame, error) {
	env, bin, err := d.call(ctx, FrameKindJSON, "capture", struct {
		SessionID     string `json:"session_id"`
		ForceKeyframe bool   `json:"force_keyframe"`
		Format        string `json:"format"`
		MaxWidth      int    `json:"max_width,omitempty"`
	}{
		SessionID:     sessionID,
		ForceKeyframe: opts.ForceKeyframe,
		Format:        opts.Format,
		MaxWidth:      opts.MaxWidth,
	}, nil)
	if err != nil {
		return nil, err
	}
	var wire wireCapturedFrame
	if err := json.Unmarshal(env.Payload, &wire); err != nil {
		return nil, Wrapf(ErrorCodeBackendFailed, err, "decode capture")
	}
	dirty := make([]image.Rectangle, 0, len(wire.DirtyRects))
	for _, r := range wire.DirtyRects {
		dirty = append(dirty, wireRectToImage(r))
	}
	masked := make([]image.Rectangle, 0, len(wire.MaskedRects))
	for _, r := range wire.MaskedRects {
		masked = append(masked, wireRectToImage(r))
	}
	return &DriverCapturedFrame{
		Seq:             wire.Seq,
		Width:           wire.Width,
		Height:          wire.Height,
		ScaleFactor:     wire.ScaleFactor,
		DownscaleRatio:  wire.DownscaleRatio,
		Changed:         wire.Changed,
		DirtyRects:      dirty,
		MaskedRects:     masked,
		MaskedCount:     wire.MaskedCount,
		PerceptualHash:  wire.PerceptualHash,
		OverlayExcluded: wire.OverlayExcluded,
		Format:          wire.Format,
		ImageBytes:      bin,
	}, nil
}

func (d *IPCDriver) PerformAction(ctx context.Context, params *ActionParams) error {
	if params == nil {
		return Errorf(ErrorCodeInvalidArgument, "action params must not be nil")
	}
	_, _, err := d.call(ctx, FrameKindJSON, "perform_action", params, nil)
	return err
}

func (d *IPCDriver) InjectSyntheticSecret(ctx context.Context, sessionID, nodeRefID string, secretBytes []byte) error {
	if len(secretBytes) == 0 {
		return Errorf(ErrorCodeInvalidArgument, "secret bytes must not be empty")
	}
	_, _, err := d.call(ctx, FrameKindJSONBin, "inject_secret", struct {
		SessionID string `json:"session_id"`
		NodeRefID string `json:"node_ref_id"`
	}{
		SessionID: sessionID,
		NodeRefID: nodeRefID,
	}, secretBytes)
	return err
}

func (d *IPCDriver) UpdateOverlay(ctx context.Context, state *OverlayState) error {
	if state == nil {
		return Errorf(ErrorCodeInvalidArgument, "overlay state must not be nil")
	}
	highlights := make([]wireOverlayHighlight, 0, len(state.Highlights))
	for _, h := range state.Highlights {
		highlights = append(highlights, wireOverlayHighlight{
			Rect:  imageRectToWire(h.Rect),
			Label: h.Label,
		})
	}
	var targetRect *wireRect
	if state.PendingTargetRect != nil {
		r := imageRectToWire(*state.PendingTargetRect)
		targetRect = &r
	}
	wire := wireOverlayState{
		SessionID:              state.SessionID,
		Mode:                   state.Mode,
		Visible:                state.Visible,
		Cursor:                 state.Cursor,
		Highlights:             highlights,
		BannerText:             state.BannerText,
		PendingApprovalID:      state.PendingApprovalID,
		PendingApprovalSummary: state.PendingApprovalSummary,
		PendingTargetRect:      targetRect,
	}
	_, _, err := d.call(ctx, FrameKindJSON, "overlay_update", wire, nil)
	return err
}
