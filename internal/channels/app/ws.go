package appchannel

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/speech"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/coder/websocket"
)

const (
	WSCloseDeviceRevoked  websocket.StatusCode = 4001
	WSCloseTooManySockets websocket.StatusCode = 4008

	AudioTagIn  byte = 0x10
	AudioTagOut byte = 0x11
	VideoTagIn  byte = 0x12

	AudioFlagGap            byte = 1 << 0
	AudioFlagEndOfUtterance byte = 1 << 1

	VideoFlagSnapshot    byte = 1 << 0
	VideoFlagScreenShare byte = 1 << 1

	AudioCodecPCM16_16KMono uint16 = 1
	AudioCodecOpus_48KMono  uint16 = 2

	VideoCodecJPEG uint16 = 1

	audioHeaderBytes      = 8
	videoHeaderBytes      = 12
	maxAudioPayloadBytes  = 64 * 1024
	maxVideoPayloadBytes  = 128 * 1024
	maxVideoDimension     = 1024
	maxTextFrameBytes     = 128 * 1024
	maxNodeTextFrameBytes = 1024 * 1024
	wsReadLimitBytes      = 1024 * 1024
	wsWriteTimeout        = 5 * time.Second
)

type realtimeConn interface {
	Read(ctx context.Context) (websocket.MessageType, []byte, error)
	Write(ctx context.Context, typ websocket.MessageType, p []byte) error
	Ping(ctx context.Context) error
	Close(code websocket.StatusCode, reason string) error
	SetReadLimit(limit int64)
}

const wsSessionRevokedWriteTimeout = 250 * time.Millisecond

type wsClient struct {
	deviceID      string
	platform      string
	viaCookie     bool
	sessionID     string
	sessionToken  string
	sessionSHA256 string
	foreground    bool
	conn          realtimeConn
	writeMu       sync.Mutex
}

func isMobilePlatform(platform string) bool {
	return platform == appdevice.PlatformAndroid || platform == appdevice.PlatformIOS
}

func withWSWriteDeadline(ctx context.Context) (context.Context, context.CancelFunc) {
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= wsWriteTimeout {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, wsWriteTimeout)
}

func (c *wsClient) writeJSON(ctx context.Context, frame *turn.HubFrame) error {
	raw, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	writeCtx, cancel := withWSWriteDeadline(ctx)
	defer cancel()
	return c.conn.Write(writeCtx, websocket.MessageText, raw)
}

func (c *wsClient) writeBinary(ctx context.Context, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	writeCtx, cancel := withWSWriteDeadline(ctx)
	defer cancel()
	return c.conn.Write(writeCtx, websocket.MessageBinary, payload)
}

type wsManager struct {
	maxPerDevice int
	mu           sync.Mutex
	byDevice     map[string]map[*wsClient]struct{}
}

func newWSManager(maxPerDevice int) *wsManager {
	if maxPerDevice <= 0 {
		maxPerDevice = DefaultMaxWSPerDevice
	}
	return &wsManager{
		maxPerDevice: maxPerDevice,
		byDevice:     map[string]map[*wsClient]struct{}{},
	}
}

func (m *wsManager) register(client *wsClient) (registered, becameOnline bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	set := m.byDevice[client.deviceID]
	if len(set) >= m.maxPerDevice {
		return false, false
	}
	if set == nil {
		set = map[*wsClient]struct{}{}
		m.byDevice[client.deviceID] = set
		becameOnline = true
	}
	set[client] = struct{}{}
	return true, becameOnline
}

func (m *wsManager) unregister(client *wsClient) (becameOffline, leftForeground bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	wasClientFG := client.foreground
	client.foreground = false
	if set := m.byDevice[client.deviceID]; set != nil {
		delete(set, client)
		if len(set) == 0 {
			delete(m.byDevice, client.deviceID)
			becameOffline = true
		}
		if wasClientFG {
			stillFG := false
			for other := range set {
				if other.foreground {
					stillFG = true
					break
				}
			}
			leftForeground = !stillFG
		}
	}
	return becameOffline, leftForeground
}

func (m *wsManager) setForeground(client *wsClient, active bool) (leftForeground bool) {
	if client == nil || !isMobilePlatform(client.platform) {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	set := m.byDevice[client.deviceID]
	if set == nil {
		return false
	}
	if _, ok := set[client]; !ok {
		return false
	}
	wasAnyFG := false
	for c := range set {
		if c.foreground {
			wasAnyFG = true
			break
		}
	}
	client.foreground = active
	nowAnyFG := false
	for c := range set {
		if c.foreground {
			nowAnyFG = true
			break
		}
	}
	return wasAnyFG && !nowAnyFG
}

func (m *wsManager) isDeviceForeground(deviceID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for c := range m.byDevice[deviceID] {
		if c.foreground && isMobilePlatform(c.platform) {
			return true
		}
	}
	return false
}

func (m *wsManager) isOnline(deviceID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.byDevice[deviceID]) > 0
}

func (m *wsManager) sendToDevice(ctx context.Context, deviceID string, frame *turn.HubFrame) error {
	m.mu.Lock()
	set := m.byDevice[deviceID]
	clients := make([]*wsClient, 0, len(set))
	for c := range set {
		clients = append(clients, c)
	}
	m.mu.Unlock()
	if len(clients) == 0 {
		return fault.New(ErrorCodeUnavailable, "device has no active websocket connection")
	}
	if len(clients) == 1 {
		return clients[0].writeJSON(ctx, frame)
	}
	var (
		wg      sync.WaitGroup
		resMu   sync.Mutex
		lastErr error
		sent    bool
	)
	for _, c := range clients {
		wg.Add(1)
		go func(client *wsClient) {
			defer wg.Done()
			err := client.writeJSON(ctx, frame)
			resMu.Lock()
			if err != nil {
				lastErr = err
			} else {
				sent = true
			}
			resMu.Unlock()
		}(c)
	}
	wg.Wait()
	if !sent && lastErr != nil {
		return lastErr
	}
	return nil
}

func (m *wsManager) closeDeviceWithNotice(ctx context.Context, deviceID, byDeviceLabel string, revokedAt time.Time) {
	m.mu.Lock()
	set := m.byDevice[deviceID]
	clients := make([]*wsClient, 0, len(set))
	for c := range set {
		clients = append(clients, c)
	}
	delete(m.byDevice, deviceID)
	m.mu.Unlock()

	if revokedAt.IsZero() {
		revokedAt = time.Now().UTC()
	}
	baseCtx := context.WithoutCancel(ctx)
	for _, c := range clients {
		go closeWSClientWithRevokedNotice(baseCtx, c, byDeviceLabel, revokedAt, "device_revoked")
	}
}

func (m *wsManager) closeWebSessionWithNotice(ctx context.Context, sessionSHA256, byDeviceLabel string, revokedAt time.Time) {
	if sessionSHA256 == "" {
		return
	}
	m.mu.Lock()
	var targets []*wsClient
	for devID, set := range m.byDevice {
		for c := range set {
			if c.sessionSHA256 == sessionSHA256 {
				targets = append(targets, c)
				delete(set, c)
			}
		}
		if len(set) == 0 {
			delete(m.byDevice, devID)
		}
	}
	m.mu.Unlock()

	if revokedAt.IsZero() {
		revokedAt = time.Now().UTC()
	}
	baseCtx := context.WithoutCancel(ctx)
	for _, c := range targets {
		go closeWSClientWithRevokedNotice(baseCtx, c, byDeviceLabel, revokedAt, "session_logged_out")
	}
}

func closeWSClientWithRevokedNotice(ctx context.Context, c *wsClient, byDeviceLabel string, revokedAt time.Time, closeReason string) {
	if c == nil || c.conn == nil {
		return
	}
	if c.viaCookie || c.platform == appdevice.PlatformWeb {
		payload, err := json.Marshal(struct {
			ByDeviceLabel string    `json:"by_device_label"`
			RevokedAt     time.Time `json:"revoked_at"`
		}{
			ByDeviceLabel: byDeviceLabel,
			RevokedAt:     revokedAt.UTC(),
		})
		if err == nil {
			writeCtx, cancel := context.WithTimeout(ctx, wsSessionRevokedWriteTimeout)
			_ = c.writeJSON(writeCtx, &turn.HubFrame{
				Stream:  turn.HubStreamSystem,
				Type:    "session.revoked",
				Payload: payload,
			})
			cancel()
		}
	}
	_ = c.conn.Close(WSCloseDeviceRevoked, closeReason)
}

func (m *wsManager) sendToWebSession(ctx context.Context, sessionID string, frame *turn.HubFrame) bool {
	if m == nil || sessionID == "" || frame == nil {
		return false
	}
	m.mu.Lock()
	var targets []*wsClient
	for _, set := range m.byDevice {
		for c := range set {
			if c.sessionID == sessionID {
				targets = append(targets, c)
			}
		}
	}
	m.mu.Unlock()

	delivered := false
	for _, c := range targets {
		if err := c.writeJSON(ctx, frame); err == nil {
			delivered = true
		}
	}
	return delivered
}

func (m *wsManager) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	total := 0
	for _, set := range m.byDevice {
		total += len(set)
	}
	return total
}

func allowedOutboundStream(dev *appdevice.Device, stream string) bool {
	switch stream {
	case turn.HubStreamSystem:
		return true
	case turn.HubStreamChat, turn.HubStreamActivity, turn.HubStreamHome:
		return dev.HasCapability(appdevice.CapabilityChat)
	case turn.HubStreamApproval:
		return dev.HasCapability(appdevice.CapabilityApprovals)
	case turn.HubStreamAudio:
		return dev.HasCapability(appdevice.CapabilityVoice)
	case turn.HubStreamMeeting:
		return dev.PrincipalClass == string(principal.ClassOwner) && (dev.HasCapability(appdevice.CapabilityChat) || dev.HasCapability(appdevice.CapabilityVoice))
	case turn.HubStreamCanvas:
		return dev.HasCapability(appdevice.CapabilityCanvas)
	case turn.HubStreamNode:
		return dev.HasCapability(appdevice.CapabilityNodes)
	case turn.HubStreamDesktop:
		return hasDesktopControlCap(dev)
	default:
		return false
	}
}

func EncodeBinaryAudioFrame(tag, flags byte, seq uint32, codecID uint16, payload []byte) []byte {
	out := make([]byte, audioHeaderBytes+len(payload))
	out[0] = tag
	out[1] = flags
	binary.BigEndian.PutUint32(out[2:6], seq)
	binary.BigEndian.PutUint16(out[6:8], codecID)
	copy(out[audioHeaderBytes:], payload)
	return out
}

func EncodeBinaryVideoFrame(tag, flags byte, seq uint32, codecID, width, height uint16, payload []byte) []byte {
	out := make([]byte, videoHeaderBytes+len(payload))
	out[0] = tag
	out[1] = flags
	binary.BigEndian.PutUint32(out[2:6], seq)
	binary.BigEndian.PutUint16(out[6:8], codecID)
	binary.BigEndian.PutUint16(out[8:10], width)
	binary.BigEndian.PutUint16(out[10:12], height)
	copy(out[videoHeaderBytes:], payload)
	return out
}

type wsAudioState struct {
	mu              sync.Mutex
	stream          speech.SpeechStream
	talkConn        TalkConnection
	telephonyCallID string
}

func (a *wsAudioState) setTelephonyCall(callID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.telephonyCallID = callID
}

func (a *wsAudioState) clearTelephonyCall(callID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.telephonyCallID == callID {
		a.telephonyCallID = ""
	}
}

func (a *wsAudioState) activeTelephonyCall() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.telephonyCallID
}

func (a *wsAudioState) close() {
	a.mu.Lock()
	stream := a.stream
	a.stream = nil
	talkConn := a.talkConn
	a.talkConn = nil
	a.mu.Unlock()
	if talkConn != nil {
		talkConn.Close()
	}
	if stream != nil {
		_ = stream.Close()
	}
}

func (a *wsAudioState) getOrOpenTalk(h *Handler, client *wsClient, dev *appdevice.Device) TalkConnection {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.talkConn != nil {
		return a.talkConn
	}
	if h.talk == nil {
		return nil
	}
	a.talkConn = h.talk.OpenConnection(dev, &wsTalkSink{client: client})
	return a.talkConn
}

func (a *wsAudioState) activeTalk() TalkConnection {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.talkConn != nil && a.talkConn.HasActiveTalk() {
		return a.talkConn
	}
	return nil
}

func escapeOriginPatternGlob(raw string) string {
	var b strings.Builder
	b.Grow(len(raw) + 4)
	for i := range len(raw) {
		switch raw[i] {
		case '\\', '[', ']', '*', '?':
			b.WriteByte('\\')
		}
		b.WriteByte(raw[i])
	}
	return b.String()
}

func (h *Handler) wsOriginPatterns() []string {
	origins := h.allowedOrigins()
	patterns := make([]string, 0, len(origins))
	for _, orig := range origins {
		if parsed, err := url.Parse(orig); err == nil && parsed.Host != "" {
			patterns = append(patterns, parsed.Scheme+"://"+escapeOriginPatternGlob(parsed.Host))
		}
	}
	return patterns
}

func (h *Handler) handleRealtimeWS(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, authCtx requestAuthContext) {
	var acceptOpts *websocket.AcceptOptions
	if authCtx.viaCookie {
		if !isAllowedSecFetchSite(r) || !h.isAllowedOrigin(r.Header.Get("Origin")) {
			writeAppError(w, http.StatusForbidden, ErrorCodeCSRFOrOriginRejected, "cross-origin websocket upgrade rejected")
			return
		}
		acceptOpts = &websocket.AcceptOptions{
			OriginPatterns: h.wsOriginPatterns(),
		}
	} else {
		acceptOpts = &websocket.AcceptOptions{
			InsecureSkipVerify: true,
		}
	}
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})
	conn, err := websocket.Accept(w, r, acceptOpts)
	if err != nil {
		return
	}
	h.serveRealtimeConn(r.Context(), r, conn, dev, authCtx)
}

func (h *Handler) serveRealtimeConn(ctx context.Context, r *http.Request, conn realtimeConn, dev *appdevice.Device, authCtx requestAuthContext) {
	conn.SetReadLimit(wsReadLimitBytes)

	client := &wsClient{
		deviceID:      dev.ID,
		platform:      dev.Platform,
		viaCookie:     authCtx.viaCookie,
		sessionID:     authCtx.webSessionID(),
		sessionToken:  authCtx.sessionToken,
		sessionSHA256: authCtx.webSessionSHA256(),
		conn:          conn,
	}
	registered, becameOnline := h.wsMgr.register(client)
	if !registered {
		_ = conn.Close(WSCloseTooManySockets, "max_ws_per_device_exceeded")
		return
	}
	if becameOnline && h.nodeLifecycle != nil && dev.HasCapability(appdevice.CapabilityNodes) {
		h.nodeLifecycle.OnDeviceConnected(ctx, dev.ID)
		h.BroadcastNodePresenceProjects(ctx, dev.OwnerID, dev.ID)
	}
	defer func() {
		dctx, dcancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer dcancel()
		becameOffline, leftForeground := h.wsMgr.unregister(client)
		if leftForeground && h.onPhoneBackgrounded != nil {
			h.onPhoneBackgrounded(dctx, dev.OwnerID, dev.ID)
		}
		if becameOffline && h.nodeLifecycle != nil && dev.HasCapability(appdevice.CapabilityNodes) {
			h.nodeLifecycle.OnDeviceDisconnected(dctx, dev.ID)
			h.BroadcastNodePresenceProjects(dctx, dev.OwnerID, dev.ID)
		}
		_ = conn.Close(websocket.StatusNormalClosure, "closed")
	}()

	if authCtx.viaCookie && authCtx.sessionToken != "" && h.store != nil {
		if _, authErr := h.store.ValidateWebSession(ctx, authCtx.sessionToken); authErr != nil {
			_ = conn.Close(WSCloseDeviceRevoked, "web_session_revoked")
			return
		}
	}

	hubEpoch := strings.TrimSpace(r.Header.Get("X-Aura-Hub-Epoch"))
	if hubEpoch == "" {
		hubEpoch = strings.TrimSpace(r.URL.Query().Get("hub_epoch"))
	}
	lastSeqStr := strings.TrimSpace(r.Header.Get("X-Aura-Last-WS-Seq"))
	if lastSeqStr == "" {
		lastSeqStr = strings.TrimSpace(r.URL.Query().Get("last_ws_seq"))
	}
	var lastWSSeq uint64
	if lastSeqStr != "" {
		parsed, pErr := strconv.ParseUint(lastSeqStr, 10, 64)
		if pErr == nil {
			lastWSSeq = parsed
		}
	}
	dataEpochStr := strings.TrimSpace(r.Header.Get("X-Aura-Data-Epoch"))
	if dataEpochStr == "" {
		dataEpochStr = strings.TrimSpace(r.URL.Query().Get("data_epoch"))
	}
	var clientDataEpoch int64
	if dataEpochStr != "" {
		parsed, pErr := strconv.ParseInt(dataEpochStr, 10, 64)
		if pErr == nil && parsed > 0 {
			clientDataEpoch = parsed
		}
	}

	wsCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var sub *turn.HubSubscription
	if h.hub != nil {
		sub = h.hub.SubscribeWithDataEpoch(wsCtx, dev.OwnerID, hubEpoch, lastWSSeq, clientDataEpoch)
		defer sub.Close()
	}

	var wg sync.WaitGroup
	if sub != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-wsCtx.Done():
					return
				case frame, ok := <-sub.Frames():
					if !ok {
						return
					}
					if !allowedOutboundStream(dev, frame.Stream) {
						continue
					}
					filtered, send := filterSystemFrame(dev, &frame)
					if !send {
						continue
					}
					if err := client.writeJSON(wsCtx, &filtered); err != nil {
						cancel()
						return
					}
				}
			}
		}()
	}

	keepalive := time.Duration(h.cfg.KeepaliveInterval)
	if keepalive <= 0 {
		keepalive = DefaultKeepaliveInterval
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(keepalive)
		defer ticker.Stop()
		for {
			select {
			case <-wsCtx.Done():
				return
			case <-ticker.C:
				if h.store != nil {
					if authCtx.viaCookie && authCtx.sessionToken != "" {
						if _, sessErr := h.store.ValidateWebSession(wsCtx, authCtx.sessionToken); sessErr != nil {
							_ = conn.Close(WSCloseDeviceRevoked, "web_session_ended")
							cancel()
							return
						}
					} else if _, devErr := h.store.CheckAndTouchDevice(wsCtx, dev.ID); devErr != nil {
						_ = conn.Close(WSCloseDeviceRevoked, "device_session_ended")
						cancel()
						return
					}
				}
				pingCtx, pingCancel := context.WithTimeout(wsCtx, 5*time.Second)
				err := conn.Ping(pingCtx)
				pingCancel()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()

	audioState := &wsAudioState{}
	defer audioState.close()

readLoop:
	for {
		msgType, data, readErr := conn.Read(wsCtx)
		if readErr != nil {
			break
		}
		switch msgType {
		case websocket.MessageText:
			if len(data) > maxTextFrameBytes {
				var peek struct {
					Stream string `json:"stream"`
				}
				if len(data) > maxNodeTextFrameBytes || json.Unmarshal(data, &peek) != nil || peek.Stream != turn.HubStreamNode {
					h.writeWSError(wsCtx, client, turn.HubStreamSystem, string(ErrorCodeInvalidArgument), "text frame exceeds 128 KiB limit")
					continue
				}
			}
			h.handleInboundWSJSON(wsCtx, client, dev, data, audioState)
		case websocket.MessageBinary:
			if len(data) == 0 {
				h.writeWSError(wsCtx, client, turn.HubStreamAudio, "invalid_binary_frame", "empty binary frame")
				continue
			}
			if client.viaCookie && client.sessionToken != "" && h.store != nil {
				if _, sessErr := h.store.AuthenticateWebSession(wsCtx, client.sessionToken); sessErr != nil {
					_ = conn.Close(WSCloseDeviceRevoked, "web_session_ended")
					break readLoop
				}
			}
			switch data[0] {
			case AudioTagIn:
				h.handleInboundWSAudio(wsCtx, client, dev, data, audioState, &wg)
			case VideoTagIn:
				h.handleInboundWSVideo(wsCtx, client, dev, data, audioState)
			default:
				h.writeWSError(wsCtx, client, turn.HubStreamAudio, "invalid_binary_frame", "unsupported binary frame tag")
			}
		}
	}

	cancel()
	wg.Wait()
}

func wsErrorCode(err error, fallback string) string {
	if code, ok := fault.CodeString(err); ok && code != "" {
		return code
	}
	return fallback
}

func (h *Handler) writeWSError(ctx context.Context, client *wsClient, stream, code, detail string) {
	raw, err := json.Marshal(struct {
		Code    string `json:"code"`
		Message string `json:"message,omitempty"`
	}{Code: code, Message: detail})
	if err != nil {
		raw = []byte(`{"code":"internal_error"}`)
	}
	epoch := ""
	if h.hub != nil {
		epoch = h.hub.Epoch()
	}
	_ = client.writeJSON(ctx, &turn.HubFrame{
		HubEpoch: epoch,
		Stream:   stream,
		Type:     "error",
		Payload:  raw,
	})
}

func (h *Handler) handleInboundWSJSON(ctx context.Context, client *wsClient, dev *appdevice.Device, data []byte, audioState *wsAudioState) {
	var frame turn.HubFrame
	if err := json.Unmarshal(data, &frame); err != nil {
		h.writeWSError(ctx, client, turn.HubStreamSystem, string(ErrorCodeInvalidArgument), "invalid json frame")
		return
	}
	isKeepalive := frame.Stream == turn.HubStreamSystem && (frame.Type == "ping" || frame.Type == wsTypeAppForeground)
	if !isKeepalive && client.viaCookie && client.sessionToken != "" && h.store != nil {
		if _, sessErr := h.store.AuthenticateWebSession(ctx, client.sessionToken); sessErr != nil {
			_ = client.conn.Close(WSCloseDeviceRevoked, "web_session_ended")
			return
		}
	}
	switch frame.Stream {
	case turn.HubStreamSystem:
		switch frame.Type {
		case "ping":
			epoch := ""
			if h.hub != nil {
				epoch = h.hub.Epoch()
			}
			_ = client.writeJSON(ctx, &turn.HubFrame{
				HubEpoch: epoch,
				Stream:   turn.HubStreamSystem,
				Type:     "pong",
				Payload:  frame.Payload,
			})
		case wsTypeAppForeground:
			if !isMobilePlatform(dev.Platform) {
				return
			}
			var body struct {
				Active bool `json:"active"`
			}
			if err := json.Unmarshal(frame.Payload, &body); err != nil {
				h.writeWSError(ctx, client, turn.HubStreamSystem, string(ErrorCodeInvalidArgument), "invalid app.foreground payload")
				return
			}
			if h.wsMgr.setForeground(client, body.Active) && h.onPhoneBackgrounded != nil {
				h.onPhoneBackgrounded(ctx, dev.OwnerID, dev.ID)
			}
		}
	case turn.HubStreamChat:
		if !dev.HasCapability(appdevice.CapabilityChat) {
			h.writeWSError(ctx, client, turn.HubStreamChat, "capability_denied", "missing chat capability")
			return
		}
		switch frame.Type {
		case "message.send":
			var body struct {
				SessionID      string   `json:"session_id"`
				Text           string   `json:"text"`
				AttachmentIDs  []string `json:"attachment_ids,omitempty"`
				TierHint       string   `json:"tier_hint,omitempty"`
				EffortHint     string   `json:"effort_hint,omitempty"`
				IdempotencyKey string   `json:"idempotency_key,omitempty"`
			}
			if err := json.Unmarshal(frame.Payload, &body); err != nil {
				h.writeWSError(ctx, client, turn.HubStreamChat, string(ErrorCodeInvalidArgument), "invalid message.send payload")
				return
			}
			sessID := body.SessionID
			if sessID == "" {
				sessID = frame.SessionID
			}
			submitted, resolvedSess, err := h.submitAppMessage(ctx, dev, sessID, body.IdempotencyKey, &sendMessagePayload{
				Text:          body.Text,
				AttachmentIDs: body.AttachmentIDs,
				TierHint:      body.TierHint,
				EffortHint:    body.EffortHint,
			}, nil)
			if err != nil {
				h.writeWSError(ctx, client, turn.HubStreamChat, wsErrorCode(err, "message_rejected"), err.Error())
				return
			}
			ackRaw, err := json.Marshal(struct {
				TurnID    string `json:"turn_id"`
				SessionID string `json:"session_id"`
				Steered   bool   `json:"steered,omitempty"`
				SteerID   string `json:"steer_id,omitempty"`
			}{TurnID: submitted.TurnID, SessionID: resolvedSess, Steered: submitted.Steered, SteerID: submitted.SteerID})
			if err != nil {
				ackRaw = []byte(`{}`)
			}
			epoch := ""
			if h.hub != nil {
				epoch = h.hub.Epoch()
			}
			_ = client.writeJSON(ctx, &turn.HubFrame{
				HubEpoch:  epoch,
				Stream:    turn.HubStreamChat,
				Type:      "message.accepted",
				SessionID: resolvedSess,
				TurnID:    submitted.TurnID,
				Payload:   ackRaw,
			})
		case "turn.cancel":
			if h.turns == nil {
				h.writeWSError(ctx, client, turn.HubStreamChat, string(ErrorCodeUnavailable), "turn runtime unavailable")
				return
			}
			sessID := frame.SessionID
			if sessID == "" {
				var body struct {
					SessionID string `json:"session_id"`
				}
				_ = json.Unmarshal(frame.Payload, &body)
				sessID = body.SessionID
			}
			if sessID != "" {
				if h.sessions != nil {
					sess, sErr := h.sessions.Get(ctx, sessID)
					if sErr != nil {
						h.writeWSError(ctx, client, turn.HubStreamChat, wsErrorCode(sErr, string(ErrorCodeNotFound)), sErr.Error())
						return
					}
					if sess.OwnerID != dev.OwnerID {
						h.writeWSError(ctx, client, turn.HubStreamChat, string(ErrorCodeForbidden), "session access denied")
						return
					}
				}
				_, _ = h.turns.Cancel(ctx, sessID)
			}
		}
	case turn.HubStreamApproval:
		if !dev.HasCapability(appdevice.CapabilityApprovals) {
			h.writeWSError(ctx, client, turn.HubStreamApproval, "capability_denied", "missing approvals capability")
			return
		}
		switch frame.Type {
		case "approval.resolve":
			h.ownerActed(ctx, dev)
			var body struct {
				TokenID string `json:"token_id"`
				resolveApprovalPayload
			}
			if err := json.Unmarshal(frame.Payload, &body); err != nil || body.TokenID == "" {
				h.writeWSError(ctx, client, turn.HubStreamApproval, string(ErrorCodeInvalidArgument), "invalid approval.resolve payload")
				return
			}
			if _, err := h.resolveApprovalAction(ctx, dev, body.TokenID, &body.resolveApprovalPayload); err != nil {
				h.writeWSError(ctx, client, turn.HubStreamApproval, wsErrorCode(err, "approval_resolve_failed"), err.Error())
			}
		case "clarification.answer":
			var body struct {
				TokenID string `json:"token_id"`
				answerClarificationPayload
			}
			if err := json.Unmarshal(frame.Payload, &body); err != nil || body.TokenID == "" {
				h.writeWSError(ctx, client, turn.HubStreamApproval, string(ErrorCodeInvalidArgument), "invalid clarification.answer payload")
				return
			}
			if _, err := h.answerClarificationAction(ctx, dev, body.TokenID, &body.answerClarificationPayload); err != nil {
				h.writeWSError(ctx, client, turn.HubStreamApproval, wsErrorCode(err, "clarification_answer_failed"), err.Error())
			}
		}
	case turn.HubStreamCanvas:
		if !dev.HasCapability(appdevice.CapabilityCanvas) {
			h.writeWSError(ctx, client, turn.HubStreamCanvas, "capability_denied", "missing canvas capability")
			return
		}
		if h.canvasHandler != nil {
			if err := h.canvasHandler(ctx, dev, &frame); err != nil {
				h.writeWSError(ctx, client, turn.HubStreamCanvas, wsErrorCode(err, "canvas_error"), err.Error())
			}
		} else if h.canvas != nil {
			h.handleInboundWSCanvas(ctx, client, dev, &frame)
		}
	case turn.HubStreamAudio:
		if !dev.HasCapability(appdevice.CapabilityVoice) {
			h.writeWSError(ctx, client, turn.HubStreamAudio, "capability_denied", "missing voice capability")
			return
		}
		if strings.HasPrefix(frame.Type, "telephony.") {
			h.handleInboundWSTelephony(ctx, client, dev, &frame, audioState)
			return
		}
		talkConn := audioState.getOrOpenTalk(h, client, dev)
		if talkConn == nil {
			h.writeWSError(ctx, client, turn.HubStreamAudio, string(ErrorCodeUnavailable), "talk mode is unavailable")
			return
		}
		_ = talkConn.HandleJSON(ctx, &frame)
	case turn.HubStreamNode:
		if !dev.HasCapability(appdevice.CapabilityNodes) {
			h.writeWSError(ctx, client, turn.HubStreamNode, "capability_denied", "missing nodes capability")
			return
		}
		if h.nodeHandler != nil {
			if err := h.nodeHandler(ctx, dev, &frame); err != nil {
				h.writeWSError(ctx, client, turn.HubStreamNode, "node_error", err.Error())
			}
		}
	case turn.HubStreamMeeting:
		if !dev.HasCapability(appdevice.CapabilityChat) && !dev.HasCapability(appdevice.CapabilityVoice) {
			h.writeWSError(ctx, client, turn.HubStreamMeeting, "capability_denied", "missing chat or voice capability")
			return
		}
		h.handleInboundWSMeeting(ctx, client, dev, &frame)
	case turn.HubStreamDesktop:
		if !hasDesktopControlCap(dev) {
			h.writeWSError(ctx, client, turn.HubStreamDesktop, "capability_denied", "missing desktop-use or approvals capability")
			return
		}
		if h.desktop == nil {
			h.writeWSError(ctx, client, turn.HubStreamDesktop, string(ErrorCodeUnavailable), "desktop service is unavailable")
			return
		}
		switch frame.Type {
		case "desktop.control.abort":
			if _, err := h.desktop.AbortSession(ctx, dev, frame.SessionID, "ws", "owner_ws_panic"); err != nil {
				h.writeWSError(ctx, client, turn.HubStreamDesktop, "desktop_error", err.Error())
			}
		case "desktop.control.pause":
			if _, err := h.desktop.PauseSession(ctx, dev, frame.SessionID); err != nil {
				h.writeWSError(ctx, client, turn.HubStreamDesktop, "desktop_error", err.Error())
			}
		case "desktop.control.resume":
			if _, err := h.desktop.ResumeSession(ctx, dev, frame.SessionID); err != nil {
				h.writeWSError(ctx, client, turn.HubStreamDesktop, "desktop_error", err.Error())
			}
		default:
			h.writeWSError(ctx, client, turn.HubStreamDesktop, string(ErrorCodeInvalidArgument), "unsupported desktop control frame")
		}
	default:
		h.writeWSError(ctx, client, turn.HubStreamSystem, string(ErrorCodeInvalidArgument), "unsupported stream")
	}
}

func (h *Handler) handleInboundWSAudio(
	ctx context.Context,
	client *wsClient,
	dev *appdevice.Device,
	data []byte,
	audioState *wsAudioState,
	wg *sync.WaitGroup,
) {
	if !dev.HasCapability(appdevice.CapabilityVoice) {
		h.writeWSError(ctx, client, turn.HubStreamAudio, "capability_denied", "missing voice capability")
		return
	}
	if len(data) < audioHeaderBytes || len(data)-audioHeaderBytes > maxAudioPayloadBytes {
		h.writeWSError(ctx, client, turn.HubStreamAudio, "invalid_audio_frame", "audio frame header or payload size is invalid")
		return
	}
	tag := data[0]
	flags := data[1]
	seq := binary.BigEndian.Uint32(data[2:6])
	codecID := binary.BigEndian.Uint16(data[6:8])
	payload := data[audioHeaderBytes:]

	if tag != AudioTagIn {
		h.writeWSError(ctx, client, turn.HubStreamAudio, "invalid_audio_frame", "unexpected inbound audio tag")
		return
	}
	if codecID == AudioCodecOpus_48KMono {
		h.writeWSError(ctx, client, turn.HubStreamAudio, "unsupported_audio_codec", "opus_48k_mono is not enabled yet")
		return
	}
	if codecID != AudioCodecPCM16_16KMono {
		h.writeWSError(ctx, client, turn.HubStreamAudio, "unsupported_audio_codec", "unsupported audio codec_id")
		return
	}
	if callID := audioState.activeTelephonyCall(); callID != "" && h.telephony != nil {
		pcmCopy := append([]byte(nil), payload...)
		_ = h.telephony.ForwardOwnerAudio(ctx, deviceOwnerID(dev), callID, pcmCopy, seq, flags&AudioFlagGap != 0)
		return
	}
	if talkConn := audioState.activeTalk(); talkConn != nil {
		pcmCopy := append([]byte(nil), payload...)
		if err := talkConn.HandleAudio(ctx, pcmCopy, seq, flags&AudioFlagGap != 0, flags&AudioFlagEndOfUtterance != 0); err == nil || talkConn.HasActiveTalk() {
			return
		}
	}
	if h.realtimeSpeech == nil {
		h.writeWSError(ctx, client, turn.HubStreamAudio, string(ErrorCodeUnavailable), "realtime speech is not configured")
		return
	}

	audioState.mu.Lock()
	stream := audioState.stream
	if stream == nil {
		opened, err := h.realtimeSpeech.OpenStream(ctx, &speech.StreamOptions{
			SampleRate: 16000,
			Channels:   1,
			Budget: speech.BudgetContext{
				PrincipalID:    dev.OwnerID,
				PrincipalClass: dev.PrincipalClass,
			},
		})
		if err != nil {
			audioState.mu.Unlock()
			h.writeWSError(ctx, client, turn.HubStreamAudio, "audio_stream_failed", err.Error())
			return
		}
		stream = opened
		audioState.stream = opened
		wg.Add(2)
		go func(st speech.SpeechStream) {
			defer wg.Done()
			for {
				tr, rErr := st.RecvTranscript(ctx)
				if rErr != nil || tr == nil {
					return
				}
				raw, mErr := json.Marshal(tr)
				if mErr != nil {
					continue
				}
				epoch := ""
				if h.hub != nil {
					epoch = h.hub.Epoch()
				}
				if wErr := client.writeJSON(ctx, &turn.HubFrame{
					HubEpoch: epoch,
					Stream:   turn.HubStreamAudio,
					Type:     "transcript",
					Payload:  raw,
				}); wErr != nil {
					return
				}
			}
		}(opened)
		go func(st speech.SpeechStream) {
			defer wg.Done()
			for {
				fr, rErr := st.RecvAudio(ctx)
				if rErr != nil {
					return
				}
				var outFlags byte
				if fr.Gap {
					outFlags |= AudioFlagGap
				}
				encoded := EncodeBinaryAudioFrame(AudioTagOut, outFlags, fr.Seq, AudioCodecPCM16_16KMono, fr.PCM16)
				if wErr := client.writeBinary(ctx, encoded); wErr != nil {
					return
				}
			}
		}(opened)
	}
	audioState.mu.Unlock()

	pcmCopy := append([]byte(nil), payload...)
	if err := stream.SendAudio(ctx, speech.AudioFrame{
		PCM16:      pcmCopy,
		SampleRate: 16000,
		Channels:   1,
		Timestamp:  h.clock().UTC(),
		Seq:        seq,
		Gap:        flags&AudioFlagGap != 0,
	}); err != nil {
		h.writeWSError(ctx, client, turn.HubStreamAudio, "audio_send_failed", err.Error())
		return
	}
	if flags&AudioFlagEndOfUtterance != 0 {
		audioState.mu.Lock()
		if audioState.stream == stream {
			_ = stream.Close()
			audioState.stream = nil
		}
		audioState.mu.Unlock()
	}
}

func (h *Handler) handleInboundWSVideo(
	ctx context.Context,
	client *wsClient,
	dev *appdevice.Device,
	data []byte,
	audioState *wsAudioState,
) {
	if !dev.HasCapability(appdevice.CapabilityVision) {
		h.writeWSError(ctx, client, turn.HubStreamAudio, "capability_denied", "missing vision capability")
		return
	}
	if len(data) < videoHeaderBytes {
		h.writeWSError(ctx, client, turn.HubStreamAudio, "invalid_video_frame", "video frame header is truncated")
		return
	}
	payloadLen := len(data) - videoHeaderBytes
	if payloadLen < 1 || payloadLen > maxVideoPayloadBytes {
		h.writeWSError(ctx, client, turn.HubStreamAudio, "invalid_video_frame", "video frame payload size is out of bounds")
		return
	}
	flags := data[1]
	if flags&^(VideoFlagSnapshot|VideoFlagScreenShare) != 0 {
		h.writeWSError(ctx, client, turn.HubStreamAudio, "invalid_video_frame", "video frame reserved flag bits must be zero")
		return
	}
	seq := binary.BigEndian.Uint32(data[2:6])
	codecID := binary.BigEndian.Uint16(data[6:8])
	if codecID != VideoCodecJPEG {
		h.writeWSError(ctx, client, turn.HubStreamAudio, "unsupported_video_codec", "unsupported video codec_id")
		return
	}
	width := binary.BigEndian.Uint16(data[8:10])
	height := binary.BigEndian.Uint16(data[10:12])
	if width < 1 || height < 1 || width > maxVideoDimension || height > maxVideoDimension {
		h.writeWSError(ctx, client, turn.HubStreamAudio, "invalid_video_frame", "video frame dimensions must be between 1 and 1024")
		return
	}
	talkConn := audioState.activeTalk()
	if talkConn == nil {
		h.writeWSError(ctx, client, turn.HubStreamAudio, "vision_not_enabled", "live vision requires an active talk session")
		return
	}
	jpegCopy := append([]byte(nil), data[videoHeaderBytes:]...)
	if err := talkConn.HandleVideo(ctx, jpegCopy, width, height, seq, flags&VideoFlagSnapshot != 0, flags&VideoFlagScreenShare != 0); err != nil {
		h.writeWSError(ctx, client, turn.HubStreamAudio, wsErrorCode(err, "invalid_video_frame"), err.Error())
	}
}
