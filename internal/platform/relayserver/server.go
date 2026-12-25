package relayserver

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/relayproto"
	"github.com/coder/websocket"
)

const (
	wsWriteTimeout          = 5 * time.Second
	shutdownGrace           = 5 * time.Second
	maxHTTPRequestBodyBytes = 4096
)

type outboundWSFrame struct {
	msgType websocket.MessageType
	data    []byte
}

type daemonSlot struct {
	routeID   string
	ip        string
	conn      *websocket.Conn
	bandwidth *byteTokenBucket
	maxSess   int
	cancel    context.CancelFunc

	mu       sync.Mutex
	closed   bool
	sessions map[[relayproto.SessionIDBytes]byte]*relaySession

	ctrlOut chan outboundWSFrame
	dataOut chan outboundWSFrame
	done    chan struct{}

	lastActivity atomic.Int64
}

func (d *daemonSlot) touch() {
	d.lastActivity.Store(time.Now().UnixNano())
}

func (d *daemonSlot) sendControl(msg any) bool {
	raw, err := json.Marshal(msg)
	if err != nil {
		return false
	}
	frame := outboundWSFrame{msgType: websocket.MessageText, data: raw}
	select {
	case d.ctrlOut <- frame:
		return true
	case <-d.done:
		return false
	default:
		return false
	}
}

func (d *daemonSlot) enqueueDataFrame(raw []byte) bool {
	frame := outboundWSFrame{msgType: websocket.MessageBinary, data: raw}
	select {
	case d.dataOut <- frame:
		return true
	case <-d.done:
		return false
	default:
		return false
	}
}

func (d *daemonSlot) closeAllSessions(reason string) {
	d.mu.Lock()
	d.closed = true
	list := make([]*relaySession, 0, len(d.sessions))
	for _, s := range d.sessions {
		list = append(list, s)
	}
	clear(d.sessions)
	d.mu.Unlock()

	for _, s := range list {
		s.terminate(websocket.StatusCode(relayproto.CloseCodeSessionShutdown), reason, false)
	}
}

type relaySession struct {
	id         [relayproto.SessionIDBytes]byte
	idHex      string
	slot       *daemonSlot
	clientConn *websocket.Conn
	server     *Server
	toClient   chan []byte
	done       chan struct{}
	closeOnce  sync.Once

	lastActivity atomic.Int64
}

func (rs *relaySession) touch() {
	rs.lastActivity.Store(time.Now().UnixNano())
}

func (rs *relaySession) enqueueToClient(noisePayload []byte) bool {
	select {
	case rs.toClient <- noisePayload:
		return true
	case <-rs.done:
		return false
	default:
		return false
	}
}

func (rs *relaySession) terminate(code websocket.StatusCode, reason string, notifyDaemon bool) {
	rs.closeOnce.Do(func() {
		close(rs.done)
		rs.slot.mu.Lock()
		delete(rs.slot.sessions, rs.id)
		rs.slot.mu.Unlock()
		rs.server.metrics.sessionsActive.Add(-1)
		if notifyDaemon {
			rs.slot.sendControl(relayproto.SessionCloseMessage{
				Type:      relayproto.MsgTypeSessionClose,
				SessionID: rs.idHex,
				Reason:    reason,
			})
		}
		_ = rs.clientConn.Close(code, reason)
	})
}

type Server struct {
	cfg            Config
	allowedHosts   map[string]struct{}
	clientIPHeader string
	trustedProxies []netip.Prefix
	pairPageHTML   []byte
	assetLinksJSON []byte
	push           *pushGateway
	metrics        *Metrics
	pow            *adaptivePoW
	logger         *slog.Logger

	mu          sync.Mutex
	daemons     map[string]*daemonSlot
	daemonsByIP map[string]int

	shuttingDown atomic.Bool
	addr         atomic.Pointer[string]
	ready        chan struct{}
	readyOnce    sync.Once
}

func New(cfg *Config) (*Server, error) {
	if cfg == nil {
		return nil, errNew(ErrorCodeInvalidArgument, "relay server config must not be nil")
	}
	resolved := cfg.withDefaults()
	if err := resolved.Validate(); err != nil {
		return nil, err
	}
	publicHosts, err := resolved.normalizedPublicHosts()
	if err != nil {
		return nil, err
	}
	allowedHosts := make(map[string]struct{}, len(publicHosts))
	for _, h := range publicHosts {
		allowedHosts[h] = struct{}{}
	}
	trustedProxies, err := parseTrustedProxies(resolved.TrustedProxies)
	if err != nil {
		return nil, err
	}
	appURL, err := validateAppURL(resolved.AppURL)
	if err != nil {
		return nil, err
	}
	certFingerprints, err := normalizeAppCertSHA256(resolved.AppCertSHA256)
	if err != nil {
		return nil, err
	}
	pairPageHTML, err := renderPairPageHTML(appURL)
	if err != nil {
		return nil, err
	}
	assetLinksJSON, err := renderAssetLinksJSON(resolved.AppPackageName, certFingerprints)
	if err != nil {
		return nil, err
	}
	metrics := newMetrics()
	var push *pushGateway
	if strings.TrimSpace(resolved.PushCredentialsFile) != "" {
		push, err = newPushGateway(&resolved, metrics)
		if err != nil {
			return nil, err
		}
	}
	return &Server{
		cfg:            resolved,
		allowedHosts:   allowedHosts,
		clientIPHeader: strings.TrimSpace(resolved.ClientIPHeader),
		trustedProxies: trustedProxies,
		pairPageHTML:   pairPageHTML,
		assetLinksJSON: assetLinksJSON,
		push:           push,
		metrics:        metrics,
		pow:            newAdaptivePoW(resolved.PoWForcedBits, resolved.PoWBitsBase, resolved.PoWAutoThreshold, resolved.PoWPerIPBurst),
		logger:         resolved.Logger,
		daemons:        make(map[string]*daemonSlot),
		daemonsByIP:    make(map[string]int),
		ready:          make(chan struct{}),
	}, nil
}

func (s *Server) PushEnabled() bool {
	return s != nil && s.push != nil
}

func (s *Server) Metrics() *Metrics {
	return s.metrics
}

func (s *Server) MetricsHandler() http.Handler {
	return s.metrics
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.withHTTPBodyGuard(s.handleHealthz))
	mux.HandleFunc("/readyz", s.withHTTPBodyGuard(s.handleReadyz))
	mux.HandleFunc("/p", s.withHTTPBodyGuard(s.handleStaticPairPage))
	mux.HandleFunc("/.well-known/assetlinks.json", s.withHTTPBodyGuard(s.handleAssetLinks))
	mux.HandleFunc("/v1/push/register", s.handlePushRegister)
	mux.HandleFunc("/v1/push/send", s.handlePushSend)
	mux.HandleFunc("/v1/relay/daemon", s.handleDaemonWS)
	mux.HandleFunc("/v1/relay/client", s.handleClientWS)
	return mux
}

func (s *Server) handlePushRegister(w http.ResponseWriter, r *http.Request) {
	if s.push == nil {
		http.NotFound(w, r)
		return
	}
	s.push.handleRegister(w, r, s.clientIP(r))
}

func (s *Server) handlePushSend(w http.ResponseWriter, r *http.Request) {
	if s.push == nil {
		http.NotFound(w, r)
		return
	}
	s.push.handleSend(w, r, s.clientIP(r))
}

func (s *Server) withHTTPBodyGuard(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rc := http.NewResponseController(w)
		_ = rc.SetReadDeadline(time.Now().Add(s.cfg.HTTPBodyReadTimeout))
		defer func() {
			_ = rc.SetReadDeadline(time.Time{})
		}()
		if r.Body != nil && r.Body != http.NoBody && (r.ContentLength != 0 || r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch) {
			r.Body = http.MaxBytesReader(w, r.Body, maxHTTPRequestBodyBytes)
			if _, err := io.Copy(io.Discard, r.Body); err != nil {
				w.Header().Set("Connection", "close")
				var maxErr *http.MaxBytesError
				if errors.As(err, &maxErr) {
					http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
					return
				}
				var netErr net.Error
				if errors.Is(err, os.ErrDeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
					http.Error(w, "request body read timeout", http.StatusRequestTimeout)
					return
				}
				http.Error(w, "invalid request body", http.StatusBadRequest)
				return
			}
		}
		next(w, r)
	}
}

func (s *Server) BoundAddr(ctx context.Context) (string, error) {
	select {
	case <-s.ready:
		if addr := s.addr.Load(); addr != nil {
			return *addr, nil
		}
		return "", errNew(ErrorCodeListenFailed, "relay listener did not bind")
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (s *Server) signalReady(addr string) {
	if addr != "" {
		s.addr.Store(&addr)
	}
	s.readyOnce.Do(func() { close(s.ready) })
}

func (s *Server) Run(ctx context.Context) error {
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", s.cfg.ListenAddr)
	if err != nil {
		s.signalReady("")
		return errWrap(ErrorCodeListenFailed, "listen relay address", err)
	}
	s.signalReady(ln.Addr().String())

	var metricsSrv *http.Server
	var metricsLn net.Listener
	if strings.TrimSpace(s.cfg.MetricsListenAddr) != "" {
		mln, mErr := (&net.ListenConfig{}).Listen(ctx, "tcp", s.cfg.MetricsListenAddr)
		if mErr != nil {
			_ = ln.Close()
			return errWrap(ErrorCodeListenFailed, "listen relay metrics address", mErr)
		}
		metricsLn = mln
		metricsMux := http.NewServeMux()
		metricsMux.Handle("/metrics", s.metrics)
		metricsSrv = &http.Server{
			Handler:           metricsMux,
			ReadHeaderTimeout: s.cfg.HTTPReadHeaderTimeout,
			IdleTimeout:       s.cfg.HTTPIdleTimeout,
		}
	}

	mainSrv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: s.cfg.HTTPReadHeaderTimeout,
		IdleTimeout:       s.cfg.HTTPIdleTimeout,
	}

	errCh := make(chan error, 2)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if srvErr := mainSrv.Serve(ln); srvErr != nil && !errors.Is(srvErr, http.ErrServerClosed) {
			errCh <- srvErr
		}
	}()
	if metricsSrv != nil && metricsLn != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if srvErr := metricsSrv.Serve(metricsLn); srvErr != nil && !errors.Is(srvErr, http.ErrServerClosed) {
				errCh <- srvErr
			}
		}()
	}

	var runErr error
	select {
	case <-ctx.Done():
	case runErr = <-errCh:
	}

	s.shuttingDown.Store(true)
	s.closeAllDaemons()

	sdCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownGrace)
	defer cancel()
	_ = mainSrv.Shutdown(sdCtx)
	if metricsSrv != nil {
		_ = metricsSrv.Shutdown(sdCtx)
	}
	wg.Wait()
	return runErr
}

func (s *Server) closeAllDaemons() {
	s.mu.Lock()
	slots := make([]*daemonSlot, 0, len(s.daemons))
	for _, slot := range s.daemons {
		slots = append(slots, slot)
	}
	clear(s.daemons)
	clear(s.daemonsByIP)
	s.mu.Unlock()

	for _, slot := range slots {
		slot.closeAllSessions("server_shutdown")
		slot.cancel()
		_ = slot.conn.Close(websocket.StatusGoingAway, "server_shutdown")
	}
	s.metrics.daemonsOnline.Store(0)
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}
}

func (s *Server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if s.shuttingDown.Load() {
		w.WriteHeader(http.StatusServiceUnavailable)
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"status":"shutting_down"}`))
		}
		return
	}
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write([]byte(`{"status":"ready"}`))
	}
}

func hasRequiredSubprotocol(r *http.Request) bool {
	for _, hdr := range r.Header.Values("Sec-WebSocket-Protocol") {
		for token := range strings.SplitSeq(hdr, ",") {
			if strings.TrimSpace(token) == relayproto.Subprotocol {
				return true
			}
		}
	}
	return false
}

func (s *Server) matchPublicHost(rawHost string) (string, bool) {
	canonical, err := relayproto.CanonicalHostPort(rawHost)
	if err != nil {
		return "", false
	}
	_, ok := s.allowedHosts[canonical]
	return canonical, ok
}

func (s *Server) isTrustedProxy(addr netip.Addr) bool {
	if !addr.IsValid() || len(s.trustedProxies) == 0 {
		return false
	}
	unmapped := addr.Unmap()
	for _, p := range s.trustedProxies {
		if p.Contains(unmapped) {
			return true
		}
	}
	return false
}

func parseRemoteAddr(remoteAddr string) (netip.Addr, bool) {
	trimmed := strings.TrimSpace(remoteAddr)
	if trimmed == "" {
		return netip.Addr{}, false
	}
	if ap, err := netip.ParseAddrPort(trimmed); err == nil {
		return ap.Addr().Unmap(), true
	}
	if host, _, err := net.SplitHostPort(trimmed); err == nil {
		if addr, addrErr := netip.ParseAddr(strings.TrimSpace(host)); addrErr == nil {
			return addr.Unmap(), true
		}
	}
	if addr, err := netip.ParseAddr(trimmed); err == nil {
		return addr.Unmap(), true
	}
	return netip.Addr{}, false
}

func rateLimitBucketKey(addr netip.Addr) string {
	unmapped := addr.Unmap()
	if unmapped.Is6() {
		return netip.PrefixFrom(unmapped, 64).Masked().String()
	}
	return unmapped.String()
}

func (s *Server) clientIP(r *http.Request) string {
	peer, peerOK := parseRemoteAddr(r.RemoteAddr)
	if peerOK && s.clientIPHeader != "" && s.isTrustedProxy(peer) {
		var candidates []netip.Addr
		for _, hdrVal := range r.Header.Values(s.clientIPHeader) {
			for token := range strings.SplitSeq(hdrVal, ",") {
				addr, err := netip.ParseAddr(strings.TrimSpace(token))
				if err == nil {
					candidates = append(candidates, addr.Unmap())
				}
			}
		}
		if len(candidates) > 0 {
			for i := len(candidates) - 1; i >= 0; i-- {
				if !s.isTrustedProxy(candidates[i]) {
					return rateLimitBucketKey(candidates[i])
				}
			}
			return rateLimitBucketKey(candidates[0])
		}
	}
	if peerOK {
		return rateLimitBucketKey(peer)
	}
	return strings.TrimSpace(r.RemoteAddr)
}

func (s *Server) handleDaemonWS(w http.ResponseWriter, r *http.Request) {
	relayHost, ok := s.matchPublicHost(r.Host)
	if !ok {
		s.metrics.IncRejection(RejectUnknownHost)
		http.Error(w, "unknown public host", http.StatusBadRequest)
		return
	}
	if !hasRequiredSubprotocol(r) {
		s.metrics.IncRejection(RejectMissingSubprotocol)
		http.Error(w, "missing required websocket subprotocol", http.StatusBadRequest)
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols:       []string{relayproto.Subprotocol},
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	if conn.Subprotocol() != relayproto.Subprotocol {
		s.metrics.IncRejection(RejectMissingSubprotocol)
		_ = conn.Close(websocket.StatusCode(relayproto.CloseCodeBadRequest), "missing_subprotocol")
		return
	}
	conn.SetReadLimit(int64(s.cfg.MaxFrameBytes) + relayproto.DaemonFrameHeaderSize)

	ip := s.clientIP(r)
	slot, slotCtx, ok := s.authenticateDaemon(r.Context(), conn, ip, relayHost)
	if !ok {
		return
	}
	s.serveDaemonSlot(slotCtx, slot)
}

func (s *Server) authenticateDaemon(reqCtx context.Context, conn *websocket.Conn, ip, relayHost string) (*daemonSlot, context.Context, bool) {
	hsCtx, cancel := context.WithTimeout(reqCtx, s.cfg.HandshakeTimeout)
	defer cancel()

	nonceRaw := make([]byte, relayproto.ChallengeNonceBytes)
	if _, err := rand.Read(nonceRaw); err != nil {
		_ = conn.Close(websocket.StatusInternalError, "rng_failed")
		return nil, nil, false
	}
	nonceHex := hex.EncodeToString(nonceRaw)

	globalCount := int(s.metrics.daemonsOnline.Load())
	powBits := s.pow.Difficulty(ip, globalCount)
	if powBits > 0 {
		s.metrics.powChallenges.Add(1)
	}

	challengeRaw, err := json.Marshal(relayproto.ChallengeMessage{
		Type:           relayproto.MsgTypeChallenge,
		Nonce:          nonceHex,
		RelayHost:      relayHost,
		PoWBits:        powBits,
		ServerTimeUnix: time.Now().UTC().Unix(),
	})
	if err != nil {
		_ = conn.Close(websocket.StatusInternalError, "challenge_marshal_failed")
		return nil, nil, false
	}
	if err := conn.Write(hsCtx, websocket.MessageText, challengeRaw); err != nil {
		_ = conn.Close(websocket.StatusCode(relayproto.CloseCodeAuthFailed), "challenge_write_failed")
		return nil, nil, false
	}

	msgType, raw, err := conn.Read(hsCtx)
	if err != nil || msgType != websocket.MessageText {
		s.metrics.IncRejection(RejectAuthFailed)
		_ = conn.Close(websocket.StatusCode(relayproto.CloseCodeAuthFailed), "register_read_failed")
		return nil, nil, false
	}
	var reg relayproto.RegisterMessage
	if err := json.Unmarshal(raw, &reg); err != nil || reg.Type != relayproto.MsgTypeRegister {
		s.metrics.IncRejection(RejectAuthFailed)
		_ = conn.Close(websocket.StatusCode(relayproto.CloseCodeAuthFailed), "invalid_register_message")
		return nil, nil, false
	}
	if err := relayproto.ValidateRouteID(reg.RouteID); err != nil {
		s.metrics.IncRejection(RejectAuthFailed)
		_ = conn.Close(websocket.StatusCode(relayproto.CloseCodeAuthFailed), "invalid_route_id")
		return nil, nil, false
	}
	pubRaw, err := base64.StdEncoding.DecodeString(reg.Ed25519PubKeyB64)
	if err != nil || len(pubRaw) != ed25519.PublicKeySize {
		s.metrics.IncRejection(RejectAuthFailed)
		_ = conn.Close(websocket.StatusCode(relayproto.CloseCodeAuthFailed), "invalid_pubkey")
		return nil, nil, false
	}
	sigRaw, err := base64.StdEncoding.DecodeString(reg.SignatureB64)
	if err != nil || len(sigRaw) != ed25519.SignatureSize {
		s.metrics.IncRejection(RejectAuthFailed)
		_ = conn.Close(websocket.StatusCode(relayproto.CloseCodeAuthFailed), "invalid_signature")
		return nil, nil, false
	}
	if err := relayproto.VerifyRegisterSignature(ed25519.PublicKey(pubRaw), reg.RouteID, relayHost, nonceRaw, sigRaw); err != nil {
		s.metrics.IncRejection(RejectAuthFailed)
		_ = conn.Close(websocket.StatusCode(relayproto.CloseCodeAuthFailed), "signature_verification_failed")
		return nil, nil, false
	}
	if err := relayproto.VerifyPoW(nonceRaw, reg.PoWNonce, powBits); err != nil {
		s.metrics.IncRejection(RejectPoWFailed)
		_ = conn.Close(websocket.StatusCode(relayproto.CloseCodeAuthFailed), "pow_failed")
		return nil, nil, false
	}

	slotCtx, slotCancel := context.WithCancel(reqCtx)
	slot := &daemonSlot{
		routeID:   reg.RouteID,
		ip:        ip,
		conn:      conn,
		bandwidth: newByteTokenBucket(s.cfg.RateBytesPerSec, s.cfg.BurstBytes),
		maxSess:   s.cfg.MaxSessionsPerDaemon,
		cancel:    slotCancel,
		sessions:  make(map[[relayproto.SessionIDBytes]byte]*relaySession),
		ctrlOut:   make(chan outboundWSFrame, 64),
		dataOut:   make(chan outboundWSFrame, s.cfg.SessionQueueFrames*max(s.cfg.MaxSessionsPerDaemon, 1)),
		done:      make(chan struct{}),
	}
	slot.touch()

	var oldSlot *daemonSlot
	s.mu.Lock()
	existing := s.daemons[reg.RouteID]
	if existing == nil {
		if len(s.daemons) >= s.cfg.MaxDaemons {
			s.mu.Unlock()
			slotCancel()
			s.metrics.IncRejection(RejectGlobalLimit)
			_ = conn.Close(websocket.StatusCode(relayproto.CloseCodeRateLimited), "max_daemons_exceeded")
			return nil, nil, false
		}
		if s.daemonsByIP[ip] >= s.cfg.MaxDaemonsPerIP {
			s.mu.Unlock()
			slotCancel()
			s.metrics.IncRejection(RejectIPLimit)
			_ = conn.Close(websocket.StatusCode(relayproto.CloseCodeRateLimited), "max_daemons_per_ip_exceeded")
			return nil, nil, false
		}
		s.daemons[reg.RouteID] = slot
		s.daemonsByIP[ip]++
		s.metrics.daemonsOnline.Add(1)
	} else {
		if existing.ip != ip && s.daemonsByIP[ip] >= s.cfg.MaxDaemonsPerIP {
			s.mu.Unlock()
			slotCancel()
			s.metrics.IncRejection(RejectIPLimit)
			_ = conn.Close(websocket.StatusCode(relayproto.CloseCodeRateLimited), "max_daemons_per_ip_exceeded")
			return nil, nil, false
		}
		oldSlot = existing
		s.daemons[reg.RouteID] = slot
		if existing.ip != ip {
			s.daemonsByIP[existing.ip]--
			if s.daemonsByIP[existing.ip] <= 0 {
				delete(s.daemonsByIP, existing.ip)
			}
			s.daemonsByIP[ip]++
		}
	}
	s.mu.Unlock()

	if oldSlot != nil {
		oldSlot.closeAllSessions("daemon_replaced")
		oldSlot.cancel()
		_ = oldSlot.conn.Close(websocket.StatusNormalClosure, "replaced")
	}

	regAckRaw, err := json.Marshal(relayproto.RegisteredMessage{
		Type:          relayproto.MsgTypeRegistered,
		RouteID:       reg.RouteID,
		MaxFrameBytes: s.cfg.MaxFrameBytes,
		MaxSessions:   s.cfg.MaxSessionsPerDaemon,
		HeartbeatSec:  max(1, int(s.cfg.HeartbeatInterval/time.Second)),
	})
	if err != nil {
		slotCancel()
		s.cleanupDaemonSlot(slot)
		_ = conn.Close(websocket.StatusInternalError, "ack_marshal_failed")
		return nil, nil, false
	}
	if err := conn.Write(hsCtx, websocket.MessageText, regAckRaw); err != nil {
		slotCancel()
		s.cleanupDaemonSlot(slot)
		_ = conn.Close(websocket.StatusNormalClosure, "ack_write_failed")
		return nil, nil, false
	}
	return slot, slotCtx, true
}

func (s *Server) cleanupDaemonSlot(slot *daemonSlot) {
	slot.closeAllSessions("daemon_disconnected")
	s.mu.Lock()
	if cur, ok := s.daemons[slot.routeID]; ok && cur == slot {
		delete(s.daemons, slot.routeID)
		s.daemonsByIP[slot.ip]--
		if s.daemonsByIP[slot.ip] <= 0 {
			delete(s.daemonsByIP, slot.ip)
		}
		s.metrics.daemonsOnline.Add(-1)
	}
	s.mu.Unlock()
}

func (s *Server) serveDaemonSlot(slotCtx context.Context, slot *daemonSlot) {
	var wg sync.WaitGroup
	defer func() {
		close(slot.done)
		slot.cancel()
		wg.Wait()
		s.cleanupDaemonSlot(slot)
		_ = slot.conn.Close(websocket.StatusNormalClosure, "closed")
	}()

	wg.Add(2)
	go func() {
		defer wg.Done()
		s.daemonWriteLoop(slotCtx, slot, slot.cancel)
	}()
	go func() {
		defer wg.Done()
		s.daemonHeartbeatLoop(slotCtx, slot, slot.cancel)
	}()

	maxNoisePayload := s.cfg.MaxFrameBytes - relayproto.DaemonFrameHeaderSize
	for {
		msgType, raw, err := slot.conn.Read(slotCtx)
		if err != nil {
			return
		}
		slot.touch()
		switch msgType {
		case websocket.MessageText:
			var env relayproto.ControlEnvelope
			if json.Unmarshal(raw, &env) != nil {
				continue
			}
			if env.Type == relayproto.MsgTypeSessionClose {
				var closeMsg relayproto.SessionCloseMessage
				if json.Unmarshal(raw, &closeMsg) != nil {
					continue
				}
				sid, sidErr := relayproto.DecodeSessionID(closeMsg.SessionID)
				if sidErr != nil {
					continue
				}
				slot.mu.Lock()
				rs := slot.sessions[sid]
				slot.mu.Unlock()
				if rs != nil {
					rs.terminate(websocket.StatusNormalClosure, closeMsg.Reason, false)
				}
			}
		case websocket.MessageBinary:
			sid, _, payload, decErr := relayproto.DecodeDaemonFrame(raw, maxNoisePayload)
			if decErr != nil {
				if fault.HasCode(decErr, relayproto.ErrorCodeFrameTooLarge) {
					s.metrics.IncRejection(RejectFrameTooLarge)
				} else {
					s.metrics.IncRejection(RejectProtocolViolation)
				}
				slot.cancel()
				return
			}
			slot.mu.Lock()
			rs := slot.sessions[sid]
			slot.mu.Unlock()
			if rs == nil {
				continue
			}
			if !slot.bandwidth.Consume(slotCtx, len(payload)) {
				s.metrics.IncRejection(RejectBandwidthExceeded)
				rs.terminate(websocket.StatusCode(relayproto.CloseCodeRateLimited), "bandwidth_exceeded", true)
				continue
			}
			payloadCopy := make([]byte, len(payload))
			copy(payloadCopy, payload)
			if !rs.enqueueToClient(payloadCopy) {
				s.metrics.IncRejection(RejectQueueOverflow)
				rs.terminate(websocket.StatusCode(relayproto.CloseCodeQueueOverflow), "queue_overflow", true)
				continue
			}
			s.metrics.bytesForwarded.Add(uint64(len(payloadCopy)))
		}
	}
}

func (s *Server) daemonWriteLoop(ctx context.Context, slot *daemonSlot, cancel context.CancelFunc) {
	for {
		select {
		case frame := <-slot.ctrlOut:
			if !writeWSFrame(ctx, slot.conn, frame) {
				cancel()
				return
			}
			continue
		default:
		}
		select {
		case frame := <-slot.ctrlOut:
			if !writeWSFrame(ctx, slot.conn, frame) {
				cancel()
				return
			}
		case frame := <-slot.dataOut:
			if !writeWSFrame(ctx, slot.conn, frame) {
				cancel()
				return
			}
		case <-ctx.Done():
			return
		}
	}
}

func (s *Server) daemonHeartbeatLoop(ctx context.Context, slot *daemonSlot, cancel context.CancelFunc) {
	ticker := time.NewTicker(s.cfg.HeartbeatInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			last := time.Unix(0, slot.lastActivity.Load())
			if time.Since(last) > s.cfg.IdleTimeout {
				cancel()
				return
			}
			pingCtx, pingCancel := context.WithTimeout(ctx, wsWriteTimeout)
			err := slot.conn.Ping(pingCtx)
			pingCancel()
			if err != nil {
				cancel()
				return
			}
			slot.touch()
		}
	}
}

func (s *Server) handleClientWS(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.matchPublicHost(r.Host); !ok {
		s.metrics.IncRejection(RejectUnknownHost)
		http.Error(w, "unknown public host", http.StatusBadRequest)
		return
	}
	if r.URL.Query().Has("route") {
		s.metrics.IncRejection(RejectQueryRouteParam)
		http.Error(w, "route query parameter is forbidden", http.StatusBadRequest)
		return
	}
	if !hasRequiredSubprotocol(r) {
		s.metrics.IncRejection(RejectMissingSubprotocol)
		http.Error(w, "missing required websocket subprotocol", http.StatusBadRequest)
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols:       []string{relayproto.Subprotocol},
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	if conn.Subprotocol() != relayproto.Subprotocol {
		s.metrics.IncRejection(RejectMissingSubprotocol)
		_ = conn.Close(websocket.StatusCode(relayproto.CloseCodeBadRequest), "missing_subprotocol")
		return
	}
	conn.SetReadLimit(int64(s.cfg.MaxFrameBytes) + relayproto.DaemonFrameHeaderSize)

	ip := s.clientIP(r)
	connectCtx, cancelConnect := context.WithTimeout(r.Context(), s.cfg.ClientConnectTimeout)
	msgType, raw, err := conn.Read(connectCtx)
	cancelConnect()
	if err != nil || msgType != websocket.MessageText {
		s.metrics.IncRejection(RejectInvalidConnect)
		_ = conn.Close(websocket.StatusCode(relayproto.CloseCodeBadRequest), "invalid_connect")
		return
	}
	var connectMsg relayproto.ClientConnectMessage
	if err := json.Unmarshal(raw, &connectMsg); err != nil || connectMsg.Type != relayproto.MsgTypeConnect {
		s.metrics.IncRejection(RejectInvalidConnect)
		_ = conn.Close(websocket.StatusCode(relayproto.CloseCodeBadRequest), "invalid_connect")
		return
	}
	if err := relayproto.ValidateRouteID(connectMsg.RouteID); err != nil {
		s.metrics.IncRejection(RejectInvalidConnect)
		_ = conn.Close(websocket.StatusCode(relayproto.CloseCodeBadRequest), "invalid_route_id")
		return
	}

	slot := s.lookupDaemon(connectMsg.RouteID)
	if slot == nil {
		s.metrics.IncRejection(RejectDaemonOffline)
		_ = conn.Close(websocket.StatusCode(relayproto.CloseCodeDaemonOffline), "daemon_offline")
		return
	}

	powBits := s.pow.Difficulty(ip, int(s.metrics.daemonsOnline.Load()))
	if powBits > 0 {
		s.metrics.powChallenges.Add(1)
		if !s.runClientPoW(r.Context(), conn, powBits) {
			return
		}
		slot = s.lookupDaemon(connectMsg.RouteID)
		if slot == nil {
			s.metrics.IncRejection(RejectDaemonOffline)
			_ = conn.Close(websocket.StatusCode(relayproto.CloseCodeDaemonOffline), "daemon_offline")
			return
		}
	}

	var sid [relayproto.SessionIDBytes]byte
	if _, err := rand.Read(sid[:]); err != nil {
		_ = conn.Close(websocket.StatusInternalError, "rng_failed")
		return
	}
	rs := &relaySession{
		id:         sid,
		idHex:      relayproto.EncodeSessionID(sid),
		slot:       slot,
		clientConn: conn,
		server:     s,
		toClient:   make(chan []byte, s.cfg.SessionQueueFrames),
		done:       make(chan struct{}),
	}
	rs.touch()

	slot.mu.Lock()
	if slot.closed {
		slot.mu.Unlock()
		s.metrics.IncRejection(RejectDaemonOffline)
		_ = conn.Close(websocket.StatusCode(relayproto.CloseCodeDaemonOffline), "daemon_offline")
		return
	}
	if len(slot.sessions) >= slot.maxSess {
		slot.mu.Unlock()
		s.metrics.IncRejection(RejectSessionLimit)
		_ = conn.Close(websocket.StatusCode(relayproto.CloseCodeRateLimited), "max_sessions_per_daemon_exceeded")
		return
	}
	slot.sessions[sid] = rs
	slot.mu.Unlock()
	s.metrics.sessionsActive.Add(1)

	if !slot.sendControl(relayproto.SessionOpenMessage{
		Type:      relayproto.MsgTypeSessionOpen,
		SessionID: rs.idHex,
	}) {
		rs.terminate(websocket.StatusCode(relayproto.CloseCodeDaemonOffline), "daemon_unavailable", false)
		return
	}

	readyRaw, err := json.Marshal(relayproto.ClientReadyMessage{
		Type:          relayproto.MsgTypeReady,
		SessionID:     rs.idHex,
		MaxFrameBytes: s.cfg.MaxFrameBytes,
	})
	if err != nil {
		rs.terminate(websocket.StatusInternalError, "ready_marshal_failed", true)
		return
	}
	readyCtx, cancelReady := context.WithTimeout(r.Context(), wsWriteTimeout)
	writeErr := conn.Write(readyCtx, websocket.MessageText, readyRaw)
	cancelReady()
	if writeErr != nil {
		rs.terminate(websocket.StatusNormalClosure, "ready_write_failed", true)
		return
	}

	s.serveClientSession(r.Context(), rs)
}

func (s *Server) runClientPoW(reqCtx context.Context, conn *websocket.Conn, powBits int) bool {
	powCtx, cancel := context.WithTimeout(reqCtx, s.cfg.HandshakeTimeout)
	defer cancel()

	nonceRaw := make([]byte, relayproto.ChallengeNonceBytes)
	if _, err := rand.Read(nonceRaw); err != nil {
		_ = conn.Close(websocket.StatusInternalError, "rng_failed")
		return false
	}
	challengeRaw, err := json.Marshal(relayproto.PoWChallengeMessage{
		Type:    relayproto.MsgTypePoWChallenge,
		Nonce:   hex.EncodeToString(nonceRaw),
		PoWBits: powBits,
	})
	if err != nil {
		_ = conn.Close(websocket.StatusInternalError, "pow_marshal_failed")
		return false
	}
	if err := conn.Write(powCtx, websocket.MessageText, challengeRaw); err != nil {
		s.metrics.IncRejection(RejectPoWFailed)
		_ = conn.Close(websocket.StatusCode(relayproto.CloseCodeAuthFailed), "pow_write_failed")
		return false
	}
	msgType, raw, err := conn.Read(powCtx)
	if err != nil || msgType != websocket.MessageText {
		s.metrics.IncRejection(RejectPoWFailed)
		_ = conn.Close(websocket.StatusCode(relayproto.CloseCodeAuthFailed), "pow_timeout")
		return false
	}
	var solve relayproto.PoWSolveMessage
	if err := json.Unmarshal(raw, &solve); err != nil || solve.Type != relayproto.MsgTypePoWSolve {
		s.metrics.IncRejection(RejectPoWFailed)
		_ = conn.Close(websocket.StatusCode(relayproto.CloseCodeAuthFailed), "invalid_pow_solve")
		return false
	}
	if err := relayproto.VerifyPoW(nonceRaw, solve.PoWNonce, powBits); err != nil {
		s.metrics.IncRejection(RejectPoWFailed)
		_ = conn.Close(websocket.StatusCode(relayproto.CloseCodeAuthFailed), "pow_failed")
		return false
	}
	return true
}

func (s *Server) lookupDaemon(routeID string) *daemonSlot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.daemons[routeID]
}

func (s *Server) serveClientSession(reqCtx context.Context, rs *relaySession) {
	sessCtx, cancel := context.WithCancel(reqCtx)
	defer func() {
		cancel()
		rs.terminate(websocket.StatusNormalClosure, "client_closed", true)
	}()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for {
			select {
			case payload := <-rs.toClient:
				if !writeWSFrame(sessCtx, rs.clientConn, outboundWSFrame{msgType: websocket.MessageBinary, data: payload}) {
					cancel()
					return
				}
				rs.touch()
			case <-rs.done:
				cancel()
				return
			case <-sessCtx.Done():
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(s.cfg.HeartbeatInterval)
		defer ticker.Stop()
		for {
			select {
			case <-sessCtx.Done():
				return
			case <-rs.done:
				return
			case <-ticker.C:
				last := time.Unix(0, rs.lastActivity.Load())
				if time.Since(last) > s.cfg.IdleTimeout {
					cancel()
					return
				}
				pingCtx, pingCancel := context.WithTimeout(sessCtx, wsWriteTimeout)
				err := rs.clientConn.Ping(pingCtx)
				pingCancel()
				if err != nil {
					cancel()
					return
				}
				rs.touch()
			}
		}
	}()

	maxNoisePayload := s.cfg.MaxFrameBytes - relayproto.DaemonFrameHeaderSize
	for {
		msgType, raw, err := rs.clientConn.Read(sessCtx)
		if err != nil {
			break
		}
		rs.touch()
		if msgType != websocket.MessageBinary {
			continue
		}
		if len(raw) > maxNoisePayload {
			s.metrics.IncRejection(RejectFrameTooLarge)
			rs.terminate(websocket.StatusMessageTooBig, "frame_too_large", true)
			break
		}
		if !rs.slot.bandwidth.Consume(sessCtx, len(raw)) {
			s.metrics.IncRejection(RejectBandwidthExceeded)
			rs.terminate(websocket.StatusCode(relayproto.CloseCodeRateLimited), "bandwidth_exceeded", true)
			break
		}
		wrapped := relayproto.EncodeDaemonFrame(rs.id, 0, raw)
		if !rs.slot.enqueueDataFrame(wrapped) {
			s.metrics.IncRejection(RejectQueueOverflow)
			rs.terminate(websocket.StatusCode(relayproto.CloseCodeQueueOverflow), "queue_overflow", true)
			break
		}
		s.metrics.bytesForwarded.Add(uint64(len(raw)))
	}

	cancel()
	wg.Wait()
}

func writeWSFrame(ctx context.Context, conn *websocket.Conn, frame outboundWSFrame) bool {
	wCtx, cancel := context.WithTimeout(ctx, wsWriteTimeout)
	defer cancel()
	return conn.Write(wCtx, frame.msgType, frame.data) == nil
}
