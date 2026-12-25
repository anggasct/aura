package appchannel

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log/slog"
	"math/big"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/relayproto"
	"github.com/coder/websocket"
)

const (
	RelayStateDisabled     = "disabled"
	RelayStatePaused       = "paused"
	RelayStateReconnecting = "reconnecting"
	RelayStateConnected    = "connected"

	RelayModeOff      = "off"
	RelayModeOfficial = "official"
	RelayModeCustom   = "custom"
	RelayModeAddress  = "address"

	relayDialTimeout          = 10 * time.Second
	relaySessionInboundFrames = 64
	relayDaemonOutboundFrames = 256
	relayWriteTimeout         = 5 * time.Second
)

type RelayStatus struct {
	Enabled         bool   `json:"enabled"`
	Mode            string `json:"mode"`
	OfficialURL     string `json:"official_url"`
	State           string `json:"state"`
	RelayURL        string `json:"relay_url,omitempty"`
	RouteID         string `json:"route_id,omitempty"`
	ActiveClients   int    `json:"active_clients"`
	LastConnectedAt string `json:"last_connected_at,omitempty"`
	LastError       string `json:"last_error,omitempty"`
}

type RelayDisconnectResponse struct {
	Disconnected   bool   `json:"disconnected"`
	State          string `json:"state"`
	ClosedSessions int    `json:"closed_sessions"`
}

type RelayReconnectResponse struct {
	Reconnecting bool   `json:"reconnecting"`
	State        string `json:"state"`
}

type daemonOutboundMsg struct {
	msgType websocket.MessageType
	data    []byte
}

type relayDaemonConn struct {
	ws            *websocket.Conn
	cancel        context.CancelFunc
	outCh         chan daemonOutboundMsg
	done          chan struct{}
	maxFrameBytes int
}

func (c *relayDaemonConn) sendControl(msg any) {
	raw, err := marshalControlJSON(msg)
	if err != nil {
		return
	}
	select {
	case c.outCh <- daemonOutboundMsg{msgType: websocket.MessageText, data: raw}:
	case <-c.done:
	default:
	}
}

func (c *relayDaemonConn) sendBinary(ctx context.Context, raw []byte) error {
	select {
	case c.outCh <- daemonOutboundMsg{msgType: websocket.MessageBinary, data: raw}:
		return nil
	case <-c.done:
		return fault.New(ErrorCodeUnavailable, "relay connection closed")
	case <-ctx.Done():
		return ctx.Err()
	}
}

type relayDaemonSession struct {
	id        [relayproto.SessionIDBytes]byte
	idHex     string
	routeID   string
	conn      *relayDaemonConn
	inboundCh chan []byte
	cancel    context.CancelFunc

	mu            sync.Mutex
	boundDeviceID string
	transport     *relayproto.TransportSession
	mux           *relayproto.MuxSession
	closed        bool
}

func (s *relayDaemonSession) bindDevice(deviceID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.boundDeviceID == "" {
		s.boundDeviceID = deviceID
		return nil
	}
	if s.boundDeviceID != deviceID {
		return fault.New(ErrorCodeForbidden, "relay session is bound to a different device")
	}
	return nil
}

func (s *relayDaemonSession) deviceID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.boundDeviceID
}

func (s *relayDaemonSession) attachTransport(tr *relayproto.TransportSession, mux *relayproto.MuxSession) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		tr.Zero()
		_ = mux.Close()
		return false
	}
	s.transport = tr
	s.mux = mux
	return true
}

func (s *relayDaemonSession) enqueueInbound(payload []byte) bool {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return false
	}
	select {
	case s.inboundCh <- payload:
		return true
	default:
		return false
	}
}

func (s *relayDaemonSession) sendDaemonBinary(ctx context.Context, raw []byte) error {
	return s.conn.sendBinary(ctx, raw)
}

func (s *relayDaemonSession) closeAndZero(reason string, notifyRelay bool) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	tr := s.transport
	mux := s.mux
	s.transport = nil
	s.mux = nil
	s.mu.Unlock()

	if tr != nil {
		tr.Zero()
	}
	if mux != nil {
		_ = mux.Close()
	}
	if s.cancel != nil {
		s.cancel()
	}
	if notifyRelay && s.conn != nil {
		s.conn.sendControl(relayproto.SessionCloseMessage{
			Type:      relayproto.MsgTypeSessionClose,
			SessionID: s.idHex,
			Reason:    reason,
		})
	}
}

type RelayManager struct {
	handler       *Handler
	identity      *appdevice.ServerIdentity
	clock         func() time.Time
	logger        *slog.Logger
	unauthLimiter *tokenBucketLimiter
	wakeCh        chan struct{}
	enableMu      sync.Mutex

	mu              sync.Mutex
	cfg             RelayConfig
	state           string
	paused          bool
	loopRunning     bool
	stateCh         chan struct{}
	lastConnectedAt time.Time
	lastError       string
	activeConn      *relayDaemonConn
	sessions        map[[relayproto.SessionIDBytes]byte]*relayDaemonSession
}

func newRelayManager(handler *Handler, identity *appdevice.ServerIdentity, cfg RelayConfig, clock func() time.Time, logger *slog.Logger) *RelayManager {
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	initState := RelayStateDisabled
	if cfg.Enabled {
		initState = RelayStateReconnecting
	}
	return &RelayManager{
		handler:       handler,
		identity:      identity,
		clock:         clock,
		logger:        logger,
		unauthLimiter: newTokenBucketLimiter(relayUnauthRatePerMin, relayUnauthBurst, clock),
		wakeCh:        make(chan struct{}, 1),
		cfg:           cfg,
		state:         initState,
		stateCh:       make(chan struct{}),
		sessions:      make(map[[relayproto.SessionIDBytes]byte]*relayDaemonSession),
	}
}

func (m *RelayManager) notifyStateChangedLocked() {
	if m.stateCh != nil {
		close(m.stateCh)
	}
	m.stateCh = make(chan struct{})
}

func relayConfigEqual(a, b RelayConfig) bool {
	return a.Enabled == b.Enabled &&
		strings.TrimSpace(a.URL) == strings.TrimSpace(b.URL) &&
		a.ReconnectMinBackoff == b.ReconnectMinBackoff &&
		a.ReconnectMaxBackoff == b.ReconnectMaxBackoff &&
		a.MaxConcurrentClients == b.MaxConcurrentClients
}

func (m *RelayManager) CurrentConfig() RelayConfig {
	if m == nil {
		return DefaultRelayConfig()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg
}

func (m *RelayManager) Status() RelayStatus {
	if m == nil {
		return RelayStatus{State: RelayStateDisabled}
	}
	m.mu.Lock()
	cfg := m.cfg
	state := m.state
	active := len(m.sessions)
	lastConn := m.lastConnectedAt
	lastErr := m.lastError
	m.mu.Unlock()

	var routeID string
	if m.identity != nil {
		if r, err := m.identity.RelayRouteID(); err == nil {
			routeID = r
		}
	}
	officialURL := OfficialRelayURL()
	mode := RelayModeOff
	if cfg.Enabled && strings.TrimSpace(cfg.URL) != "" {
		if officialURL != "" && matchesCanonicalRelayURL(cfg.URL, officialURL) {
			mode = RelayModeOfficial
		} else {
			mode = RelayModeCustom
		}
	}
	st := RelayStatus{
		Enabled:       cfg.Enabled,
		Mode:          mode,
		OfficialURL:   officialURL,
		State:         state,
		RelayURL:      strings.TrimSpace(cfg.URL),
		RouteID:       routeID,
		ActiveClients: active,
		LastError:     lastErr,
	}
	if !lastConn.IsZero() {
		st.LastConnectedAt = lastConn.UTC().Format(time.RFC3339Nano)
	}
	return st
}

func (m *RelayManager) ApplyConfig(cfg RelayConfig) error {
	if m == nil {
		return fault.New(ErrorCodeUnavailable, "relay manager is unavailable")
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	prev := m.cfg
	if relayConfigEqual(prev, cfg) {
		m.mu.Unlock()
		return nil
	}
	m.cfg = cfg
	var tearDownConn *relayDaemonConn
	var tearDownSessions []*relayDaemonSession
	if !cfg.Enabled {
		m.paused = false
		m.state = RelayStateDisabled
		m.lastError = ""
		tearDownConn, tearDownSessions = m.detachActiveLocked()
	} else {
		m.paused = false
		if !prev.Enabled || !matchesCanonicalRelayURL(prev.URL, cfg.URL) {
			m.state = RelayStateReconnecting
			tearDownConn, tearDownSessions = m.detachActiveLocked()
		} else if m.state == RelayStatePaused || m.state == RelayStateDisabled {
			m.state = RelayStateReconnecting
		}
	}
	m.notifyStateChangedLocked()
	m.mu.Unlock()

	for _, s := range tearDownSessions {
		s.closeAndZero("config_updated", true)
	}
	if tearDownConn != nil {
		tearDownConn.cancel()
		_ = tearDownConn.ws.CloseNow()
	}
	m.wake()
	return nil
}

func (m *RelayManager) ResumeIfPaused() {
	if m == nil {
		return
	}
	m.mu.Lock()
	if !m.cfg.Enabled || !m.paused {
		m.mu.Unlock()
		return
	}
	m.paused = false
	if m.activeConn == nil {
		m.state = RelayStateReconnecting
	}
	m.notifyStateChangedLocked()
	m.mu.Unlock()
	m.wake()
}

func (m *RelayManager) ProbeAndApply(ctx context.Context, targetURL string, commitFn func(context.Context) error) error {
	if m == nil {
		return fault.New(ErrorCodeUnavailable, "relay manager is unavailable")
	}
	if m.identity == nil {
		return fault.New(ErrorCodeUnavailable, "server identity is unavailable")
	}
	if commitFn == nil {
		return fault.New(ErrorCodeInvalidArgument, "commit callback is required")
	}
	targetHost, err := relayproto.CanonicalHostPort(strings.TrimSpace(targetURL))
	if err != nil {
		return fault.Wrap(ErrorCodeInvalidArgument, "invalid relay url", err)
	}

	m.enableMu.Lock()
	defer m.enableMu.Unlock()

	m.mu.Lock()
	currentHost, _ := relayproto.CanonicalHostPort(strings.TrimSpace(m.cfg.URL))
	if m.state == RelayStateConnected && m.activeConn != nil && currentHost == targetHost {
		m.mu.Unlock()
		if err := commitFn(ctx); err != nil {
			return err
		}
		m.ResumeIfPaused()
		return nil
	}
	coalesceSameHost := m.loopRunning && m.cfg.Enabled && !m.paused && m.state == RelayStateReconnecting && currentHost == targetHost
	m.mu.Unlock()

	if coalesceSameHost {
		m.wake()
		timer := time.NewTimer(relayDialTimeout)
		defer timer.Stop()
		for {
			m.mu.Lock()
			curHost, _ := relayproto.CanonicalHostPort(strings.TrimSpace(m.cfg.URL))
			if m.state == RelayStateConnected && m.activeConn != nil && curHost == targetHost {
				m.mu.Unlock()
				if err := commitFn(ctx); err != nil {
					return err
				}
				m.ResumeIfPaused()
				return nil
			}
			stillCoalescing := m.loopRunning && m.cfg.Enabled && !m.paused && m.state == RelayStateReconnecting && curHost == targetHost
			ch := m.stateCh
			m.mu.Unlock()
			if !stillCoalescing {
				break
			}
			select {
			case <-ch:
			case <-timer.C:
				return fault.New(ErrorCodeRelayUnreachable, "relay server did not connect within timeout")
			case <-ctx.Done():
				return fault.Wrap(ErrorCodeRelayUnreachable, "relay connection cancelled", ctx.Err())
			}
		}
	}

	if err := m.probeRelayConnection(ctx, targetURL); err != nil {
		return fault.Wrap(ErrorCodeRelayUnreachable, "relay server is unreachable", err)
	}
	if err := commitFn(ctx); err != nil {
		return err
	}
	m.ResumeIfPaused()
	return nil
}

func (m *RelayManager) probeRelayConnection(ctx context.Context, rawURL string) error {
	dialURL, expectedHost, err := buildDaemonDialURL(rawURL)
	if err != nil {
		return err
	}
	dialCtx, cancel := context.WithTimeout(ctx, relayDialTimeout)
	defer cancel()
	ws, resp, err := websocket.Dial(dialCtx, dialURL, &websocket.DialOptions{
		Subprotocols: []string{relayproto.Subprotocol},
	})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		return err
	}
	if ws.Subprotocol() != relayproto.Subprotocol {
		_ = ws.CloseNow()
		return fault.New(ErrorCodeRelayUnreachable, "relay server did not negotiate required subprotocol")
	}
	ws.SetReadLimit(relayproto.DefaultMaxFrameBytes + relayproto.DaemonFrameHeaderSize)

	msgType, challengeRaw, err := ws.Read(dialCtx)
	if err != nil || msgType != websocket.MessageText {
		_ = ws.CloseNow()
		return errors.New("failed to read relay challenge")
	}
	var ch relayproto.ChallengeMessage
	if err := json.Unmarshal(challengeRaw, &ch); err != nil || ch.Type != relayproto.MsgTypeChallenge {
		_ = ws.CloseNow()
		return errors.New("invalid relay challenge message")
	}
	challengeHost, err := relayproto.CanonicalHostPort(ch.RelayHost)
	if err != nil || challengeHost != expectedHost {
		_ = ws.CloseNow()
		return fault.New(ErrorCodeRelayUnreachable, "relay_host mismatch during probe")
	}
	nonceRaw, err := relayproto.DecodeHexNonce32(ch.Nonce)
	if err != nil {
		_ = ws.CloseNow()
		return err
	}
	powNonce, err := relayproto.SolvePoW(dialCtx, nonceRaw, ch.PoWBits)
	if err != nil {
		_ = ws.CloseNow()
		return err
	}
	routeID, pubB64, sigB64, err := m.identity.SignRelayRegistration(expectedHost, nonceRaw)
	if err != nil {
		_ = ws.CloseNow()
		return err
	}
	regRaw, err := json.Marshal(relayproto.RegisterMessage{
		Type:             relayproto.MsgTypeRegister,
		RouteID:          routeID,
		Ed25519PubKeyB64: pubB64,
		SignatureB64:     sigB64,
		PoWNonce:         powNonce,
	})
	if err != nil {
		_ = ws.CloseNow()
		return err
	}
	if err := ws.Write(dialCtx, websocket.MessageText, regRaw); err != nil {
		_ = ws.CloseNow()
		return err
	}
	ackType, ackRaw, err := ws.Read(dialCtx)
	if err != nil || ackType != websocket.MessageText {
		_ = ws.CloseNow()
		return errors.New("failed to read relay registration confirmation")
	}
	var ack relayproto.RegisteredMessage
	if err := json.Unmarshal(ackRaw, &ack); err != nil || ack.Type != relayproto.MsgTypeRegistered || ack.RouteID != routeID {
		_ = ws.CloseNow()
		return errors.New("invalid relay registration confirmation")
	}
	_ = ws.Close(websocket.StatusNormalClosure, "probe_ok")
	return nil
}

func (m *RelayManager) DisconnectAndPause() int {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	m.paused = true
	if m.cfg.Enabled {
		m.state = RelayStatePaused
	} else {
		m.state = RelayStateDisabled
	}
	conn, sessions := m.detachActiveLocked()
	m.notifyStateChangedLocked()
	m.mu.Unlock()

	for _, s := range sessions {
		s.closeAndZero("panic_disconnect", false)
	}
	if conn != nil {
		conn.cancel()
		_ = conn.ws.CloseNow()
	}
	m.wake()
	return len(sessions)
}

func (m *RelayManager) Reconnect() error {
	if m == nil {
		return fault.New(ErrorCodeUnavailable, "relay manager is unavailable")
	}
	m.mu.Lock()
	if !m.cfg.Enabled {
		m.mu.Unlock()
		return fault.New(ErrorCodeConflict, "relay is disabled")
	}
	m.paused = false
	if m.activeConn == nil {
		m.state = RelayStateReconnecting
	}
	m.notifyStateChangedLocked()
	m.mu.Unlock()
	m.wake()
	return nil
}

func (m *RelayManager) CloseDeviceSessions(deviceID string) {
	if m == nil || strings.TrimSpace(deviceID) == "" {
		return
	}
	m.mu.Lock()
	var targets []*relayDaemonSession
	for sid, sess := range m.sessions {
		if sess.deviceID() == deviceID {
			targets = append(targets, sess)
			delete(m.sessions, sid)
		}
	}
	m.mu.Unlock()

	for _, sess := range targets {
		sess.closeAndZero("revoked", true)
	}
}

func (m *RelayManager) detachActiveLocked() (*relayDaemonConn, []*relayDaemonSession) {
	conn := m.activeConn
	m.activeConn = nil
	sessions := make([]*relayDaemonSession, 0, len(m.sessions))
	for _, s := range m.sessions {
		sessions = append(sessions, s)
	}
	clear(m.sessions)
	return conn, sessions
}

func (m *RelayManager) wake() {
	select {
	case m.wakeCh <- struct{}{}:
	default:
	}
}

func (m *RelayManager) Run(ctx context.Context) error {
	if m == nil {
		return fault.New(ErrorCodeUnavailable, "relay manager is nil")
	}
	m.mu.Lock()
	m.loopRunning = true
	m.notifyStateChangedLocked()
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.loopRunning = false
		conn, sessions := m.detachActiveLocked()
		m.notifyStateChangedLocked()
		m.mu.Unlock()
		for _, s := range sessions {
			s.closeAndZero("daemon_shutdown", false)
		}
		if conn != nil {
			conn.cancel()
			_ = conn.ws.CloseNow()
		}
	}()

	var backoff time.Duration
	for {
		if ctx.Err() != nil {
			return nil
		}
		m.mu.Lock()
		cfg := m.cfg
		paused := m.paused
		if !cfg.Enabled {
			m.state = RelayStateDisabled
		} else if paused {
			m.state = RelayStatePaused
		}
		m.mu.Unlock()

		if !cfg.Enabled || paused || m.identity == nil {
			backoff = 0
			select {
			case <-m.wakeCh:
			case <-ctx.Done():
				return nil
			}
			continue
		}

		m.mu.Lock()
		if !m.paused && m.cfg.Enabled {
			m.state = RelayStateReconnecting
		}
		m.mu.Unlock()

		connectedOnce, err := m.connectAndServe(ctx, cfg)
		if ctx.Err() != nil {
			return nil
		}
		if connectedOnce {
			backoff = 0
		}
		if err != nil {
			m.mu.Lock()
			if !m.paused && m.cfg.Enabled {
				m.lastError = err.Error()
			}
			m.mu.Unlock()
		}

		m.mu.Lock()
		stillEnabled := m.cfg.Enabled
		nowPaused := m.paused
		minB := time.Duration(m.cfg.ReconnectMinBackoff)
		maxB := time.Duration(m.cfg.ReconnectMaxBackoff)
		m.mu.Unlock()

		if !stillEnabled || nowPaused {
			continue
		}
		if minB <= 0 {
			minB = DefaultRelayReconnectMinBackoff
		}
		if maxB < minB {
			maxB = DefaultRelayReconnectMaxBackoff
		}
		if backoff <= 0 {
			backoff = minB
		} else {
			backoff = min(backoff*2, maxB)
		}
		wait := addJitter(backoff)
		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
		case <-m.wakeCh:
			timer.Stop()
		case <-ctx.Done():
			timer.Stop()
			return nil
		}
	}
}

func buildDaemonDialURL(raw string) (dialURL, expectedHost string, err error) {
	trimmed := strings.TrimSpace(raw)
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", "", fault.Wrap(ErrorCodeInvalidArgument, "parse relay url", err)
	}
	expectedHost, err = relayproto.CanonicalHostPort(trimmed)
	if err != nil {
		return "", "", err
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = "/v1/relay/daemon"
	}
	return u.String(), expectedHost, nil
}

func (m *RelayManager) connectAndServe(ctx context.Context, cfg RelayConfig) (bool, error) {
	dialURL, expectedHost, err := buildDaemonDialURL(cfg.URL)
	if err != nil {
		return false, err
	}
	dialCtx, cancelDial := context.WithTimeout(ctx, relayDialTimeout)
	ws, resp, err := websocket.Dial(dialCtx, dialURL, &websocket.DialOptions{
		Subprotocols: []string{relayproto.Subprotocol},
	})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		cancelDial()
		return false, err
	}
	if ws.Subprotocol() != relayproto.Subprotocol {
		cancelDial()
		_ = ws.CloseNow()
		return false, fault.New(ErrorCodeConnectionFailed, "relay server did not negotiate required subprotocol")
	}
	ws.SetReadLimit(relayproto.DefaultMaxFrameBytes + relayproto.DaemonFrameHeaderSize)

	msgType, challengeRaw, err := ws.Read(dialCtx)
	if err != nil || msgType != websocket.MessageText {
		cancelDial()
		_ = ws.CloseNow()
		return false, errors.New("failed to read relay challenge")
	}
	var ch relayproto.ChallengeMessage
	if err := json.Unmarshal(challengeRaw, &ch); err != nil || ch.Type != relayproto.MsgTypeChallenge {
		cancelDial()
		_ = ws.CloseNow()
		return false, errors.New("invalid relay challenge message")
	}
	challengeHost, err := relayproto.CanonicalHostPort(ch.RelayHost)
	if err != nil || challengeHost != expectedHost {
		cancelDial()
		_ = ws.CloseNow()
		return false, fault.New(ErrorCodeConnectionFailed, "relay_host mismatch during challenge")
	}
	nonceRaw, err := relayproto.DecodeHexNonce32(ch.Nonce)
	if err != nil {
		cancelDial()
		_ = ws.CloseNow()
		return false, err
	}
	powNonce, err := relayproto.SolvePoW(dialCtx, nonceRaw, ch.PoWBits)
	if err != nil {
		cancelDial()
		_ = ws.CloseNow()
		return false, err
	}
	routeID, pubB64, sigB64, err := m.identity.SignRelayRegistration(expectedHost, nonceRaw)
	if err != nil {
		cancelDial()
		_ = ws.CloseNow()
		return false, err
	}
	regRaw, err := json.Marshal(relayproto.RegisterMessage{
		Type:             relayproto.MsgTypeRegister,
		RouteID:          routeID,
		Ed25519PubKeyB64: pubB64,
		SignatureB64:     sigB64,
		PoWNonce:         powNonce,
	})
	if err != nil {
		cancelDial()
		_ = ws.CloseNow()
		return false, err
	}
	if err := ws.Write(dialCtx, websocket.MessageText, regRaw); err != nil {
		cancelDial()
		_ = ws.CloseNow()
		return false, err
	}
	ackType, ackRaw, err := ws.Read(dialCtx)
	cancelDial()
	if err != nil || ackType != websocket.MessageText {
		_ = ws.CloseNow()
		return false, errors.New("failed to read relay registration confirmation")
	}
	var ack relayproto.RegisteredMessage
	if err := json.Unmarshal(ackRaw, &ack); err != nil || ack.Type != relayproto.MsgTypeRegistered || ack.RouteID != routeID {
		_ = ws.CloseNow()
		return false, errors.New("invalid relay registration confirmation")
	}
	maxFrameBytes := ack.MaxFrameBytes
	if maxFrameBytes < relayproto.DaemonFrameHeaderSize+64 || maxFrameBytes > relayproto.DefaultMaxFrameBytes {
		maxFrameBytes = relayproto.DefaultMaxFrameBytes
	}
	ws.SetReadLimit(int64(maxFrameBytes) + relayproto.DaemonFrameHeaderSize)

	connCtx, connCancel := context.WithCancel(ctx)
	dConn := &relayDaemonConn{
		ws:            ws,
		cancel:        connCancel,
		outCh:         make(chan daemonOutboundMsg, relayDaemonOutboundFrames),
		done:          make(chan struct{}),
		maxFrameBytes: maxFrameBytes,
	}

	m.mu.Lock()
	if m.paused || !m.cfg.Enabled {
		m.mu.Unlock()
		connCancel()
		_ = ws.CloseNow()
		return true, nil
	}
	m.activeConn = dConn
	m.state = RelayStateConnected
	m.lastConnectedAt = m.clock().UTC()
	m.lastError = ""
	m.notifyStateChangedLocked()
	m.mu.Unlock()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case msg := <-dConn.outCh:
				wCtx, wCancel := context.WithTimeout(connCtx, relayWriteTimeout)
				wErr := ws.Write(wCtx, msg.msgType, msg.data)
				wCancel()
				if wErr != nil {
					connCancel()
					return
				}
			case <-connCtx.Done():
				return
			}
		}
	}()

	maxNoisePayload := maxFrameBytes - relayproto.DaemonFrameHeaderSize
	var readErr error
	for {
		mt, raw, rErr := ws.Read(connCtx)
		if rErr != nil {
			readErr = rErr
			break
		}
		switch mt {
		case websocket.MessageText:
			m.handleDaemonControl(connCtx, dConn, routeID, raw, &wg)
		case websocket.MessageBinary:
			sid, _, payload, decErr := relayproto.DecodeDaemonFrame(raw, maxNoisePayload)
			if decErr != nil {
				continue
			}
			m.mu.Lock()
			sess := m.sessions[sid]
			m.mu.Unlock()
			if sess == nil {
				continue
			}
			payloadCopy := make([]byte, len(payload))
			copy(payloadCopy, payload)
			if !sess.enqueueInbound(payloadCopy) {
				m.removeSession(sid)
				sess.closeAndZero("queue_overflow", true)
			}
		}
	}

	close(dConn.done)
	connCancel()
	_ = ws.CloseNow()

	m.mu.Lock()
	var remaining []*relayDaemonSession
	if m.activeConn == dConn {
		_, remaining = m.detachActiveLocked()
	}
	m.mu.Unlock()
	for _, s := range remaining {
		s.closeAndZero("relay_disconnected", false)
	}
	wg.Wait()
	return true, readErr
}

func (m *RelayManager) handleDaemonControl(ctx context.Context, dConn *relayDaemonConn, routeID string, raw []byte, wg *sync.WaitGroup) {
	var env relayproto.ControlEnvelope
	if json.Unmarshal(raw, &env) != nil {
		return
	}
	switch env.Type {
	case relayproto.MsgTypeSessionOpen:
		var msg relayproto.SessionOpenMessage
		if json.Unmarshal(raw, &msg) != nil {
			return
		}
		sid, err := relayproto.DecodeSessionID(msg.SessionID)
		if err != nil {
			return
		}
		m.mu.Lock()
		if _, dup := m.sessions[sid]; dup {
			m.mu.Unlock()
			return
		}
		maxClients := m.cfg.MaxConcurrentClients
		if maxClients <= 0 {
			maxClients = DefaultRelayMaxConcurrentClients
		}
		if len(m.sessions) >= maxClients {
			m.mu.Unlock()
			dConn.sendControl(relayproto.SessionCloseMessage{
				Type:      relayproto.MsgTypeSessionClose,
				SessionID: msg.SessionID,
				Reason:    "max_clients_exceeded",
			})
			return
		}
		sessCtx, sessCancel := context.WithCancel(ctx)
		sess := &relayDaemonSession{
			id:        sid,
			idHex:     msg.SessionID,
			routeID:   routeID,
			conn:      dConn,
			inboundCh: make(chan []byte, relaySessionInboundFrames),
			cancel:    sessCancel,
		}
		m.sessions[sid] = sess
		m.mu.Unlock()

		wg.Add(1)
		go func() {
			defer wg.Done()
			m.runRelaySession(sessCtx, sess)
		}()
	case relayproto.MsgTypeSessionClose:
		var msg relayproto.SessionCloseMessage
		if json.Unmarshal(raw, &msg) != nil {
			return
		}
		sid, err := relayproto.DecodeSessionID(msg.SessionID)
		if err != nil {
			return
		}
		sess := m.removeSession(sid)
		if sess != nil {
			sess.closeAndZero(msg.Reason, false)
		}
	}
}

func (m *RelayManager) removeSession(sid [relayproto.SessionIDBytes]byte) *relayDaemonSession {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess := m.sessions[sid]
	delete(m.sessions, sid)
	return sess
}

func (m *RelayManager) runRelaySession(ctx context.Context, sess *relayDaemonSession) {
	defer func() {
		m.removeSession(sess.id)
		sess.closeAndZero("session_ended", true)
	}()

	staticPriv, err := m.identity.DeriveRelayStaticX25519()
	if err != nil {
		return
	}
	responder, err := relayproto.NewNoiseNKResponder(sess.routeID, staticPriv)
	if err != nil {
		return
	}

	hsCtx, hsCancel := context.WithTimeout(ctx, relayDialTimeout)
	var msg1 []byte
	select {
	case msg1 = <-sess.inboundCh:
	case <-hsCtx.Done():
		hsCancel()
		return
	}
	hsCancel()

	if err := responder.ReadMsg1(msg1); err != nil {
		return
	}
	msg2, transportSess, err := responder.WriteMsg2()
	if err != nil {
		return
	}
	if err := sess.sendDaemonBinary(ctx, relayproto.EncodeDaemonFrame(sess.id, 0, msg2)); err != nil {
		transportSess.Zero()
		return
	}

	maxPlain := sess.conn.maxFrameBytes - relayproto.DaemonFrameHeaderSize - 16
	frameTr := &noiseFrameTransport{
		sess:      sess,
		transport: transportSess,
		maxPlain:  maxPlain,
		closed:    make(chan struct{}),
	}

	var mux *relayproto.MuxSession
	mux, err = relayproto.NewMuxSession(frameTr, relayproto.MuxSessionCallbacks{
		OnOpenHTTP: func(sCtx context.Context, st *relayproto.MuxStream, head relayproto.OpenHTTPPayload) {
			m.handleMuxHTTP(sCtx, sess, st, head)
		},
		OnOpenWS: func(sCtx context.Context, st *relayproto.MuxStream, head relayproto.OpenWSPayload) {
			m.handleMuxWS(sCtx, sess, mux, st, head)
		},
	})
	if err != nil {
		transportSess.Zero()
		return
	}
	if !sess.attachTransport(transportSess, mux) {
		return
	}
	_ = mux.Run(ctx)
}

func addJitter(d time.Duration) time.Duration {
	if d <= 0 {
		return 0
	}
	quarter := int64(d / 4)
	if quarter <= 0 {
		return d
	}
	n, err := rand.Int(rand.Reader, big.NewInt(quarter))
	if err != nil {
		return d
	}
	return d + time.Duration(n.Int64())
}
