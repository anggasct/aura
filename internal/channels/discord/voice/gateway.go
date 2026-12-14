package voice

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

const (
	voiceOpIdentify           = 0
	voiceOpSelectProtocol     = 1
	voiceOpReady              = 2
	voiceOpHeartbeat          = 3
	voiceOpSessionDescription = 4
	voiceOpSpeaking           = 5
	voiceOpHeartbeatACK       = 6
	voiceOpResume             = 7
	voiceOpHello              = 8
	voiceOpResumed            = 9
	voiceOpClientsConnect     = 11
	voiceOpClientDisconnect   = 13

	voiceCloseAuthFailed      = 4004
	voiceCloseServerNotFound  = 4011
	voiceCloseDisconnected    = 4014
	voiceCloseUnknownEncrypt  = 4016
	voiceCloseE2EEUnavailable = 4017

	voiceGatewayMaxFrameBytes = 1 << 20
	voiceHandshakeTimeout     = 15 * time.Second
	voiceWriteTimeout         = 10 * time.Second
	ipDiscoveryPacketBytes    = 74
	ipDiscoveryTypeRequest    = 0x0001
	ipDiscoveryTypeResponse   = 0x0002
	ipDiscoveryBodyLength     = 70
)

type voiceEnvelope struct {
	Op   int             `json:"op"`
	Data json.RawMessage `json:"d"`
	Seq  *int64          `json:"seq,omitempty"`
}

type voiceSendEnvelope struct {
	Op   int `json:"op"`
	Data any `json:"d"`
}

type voiceHelloPayload struct {
	HeartbeatInterval float64 `json:"heartbeat_interval"`
}

type voiceIdentifyPayload struct {
	ServerID               string `json:"server_id"`
	UserID                 string `json:"user_id"`
	SessionID              string `json:"session_id"`
	Token                  string `json:"token"`
	MaxDAVEProtocolVersion int    `json:"max_dave_protocol_version"`
}

type voiceResumePayload struct {
	ServerID  string `json:"server_id"`
	SessionID string `json:"session_id"`
	Token     string `json:"token"`
	SeqAck    int64  `json:"seq_ack"`
}

type voiceReadyPayload struct {
	SSRC  uint32   `json:"ssrc"`
	IP    string   `json:"ip"`
	Port  int      `json:"port"`
	Modes []string `json:"modes"`
}

type voiceSelectProtocolPayload struct {
	Protocol string                  `json:"protocol"`
	Data     voiceSelectProtocolData `json:"data"`
}

type voiceSelectProtocolData struct {
	Address string `json:"address"`
	Port    uint16 `json:"port"`
	Mode    string `json:"mode"`
}

type voiceSessionDescriptionPayload struct {
	Mode                string `json:"mode"`
	SecretKey           []byte `json:"secret_key"`
	DAVEProtocolVersion uint16 `json:"dave_protocol_version"`
}

type voiceSpeakingPayload struct {
	Speaking int    `json:"speaking"`
	Delay    int    `json:"delay"`
	SSRC     uint32 `json:"ssrc"`
	UserID   string `json:"user_id,omitempty"`
}

type voiceClientsConnectPayload struct {
	UserIDs []string `json:"user_ids"`
}

type voiceClientDisconnectPayload struct {
	UserID string `json:"user_id"`
}

type voiceDavePrepareTransitionPayload struct {
	TransitionID    uint16 `json:"transition_id"`
	ProtocolVersion uint16 `json:"protocol_version"`
}

type voiceDaveExecuteTransitionPayload struct {
	TransitionID uint16 `json:"transition_id"`
}

type voiceDaveTransitionReadyPayload struct {
	TransitionID uint16 `json:"transition_id"`
}

type voiceDavePrepareEpochPayload struct {
	Epoch           uint64 `json:"epoch"`
	ProtocolVersion uint16 `json:"protocol_version"`
}

type voiceDaveInvalidCommitPayload struct {
	TransitionID uint16 `json:"transition_id"`
}

type voiceHeartbeatPayload struct {
	T      int64 `json:"t"`
	SeqAck int64 `json:"seq_ack"`
}

type GatewayCredentials struct {
	Endpoint  string
	GuildID   string
	ChannelID string
	UserID    string
	SessionID string
	Token     string
}

type VoiceTransportReady struct {
	LocalSSRC uint32
	UDPConn   net.Conn
	Cipher    *TransportCipher
}

type VoiceGatewayClient struct {
	creds     GatewayCredentials
	ssrcs     *SSRCTracker
	dave      *DAVESession
	dialWS    func(ctx context.Context, rawURL string) (*websocket.Conn, error)
	dialUDP   func(ctx context.Context, addr string) (net.Conn, error)
	logger    *slog.Logger
	writeMu   sync.Mutex
	ws        *websocket.Conn
	lastSeq   atomic.Int64
	localSSRC uint32
}

type VoiceGatewayDeps struct {
	Creds      GatewayCredentials
	SSRCs      *SSRCTracker
	DAVE       *DAVESession
	InitialSeq int64
	LocalSSRC  uint32
	DialWS     func(ctx context.Context, rawURL string) (*websocket.Conn, error)
	DialUDP    func(ctx context.Context, addr string) (net.Conn, error)
	Logger     *slog.Logger
}

func NewVoiceGatewayClient(deps *VoiceGatewayDeps) (*VoiceGatewayClient, error) {
	if deps == nil || deps.SSRCs == nil || deps.DAVE == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "voice gateway deps, ssrc tracker, and dave session are required")
	}
	if strings.TrimSpace(deps.Creds.Endpoint) == "" || strings.TrimSpace(deps.Creds.GuildID) == "" ||
		strings.TrimSpace(deps.Creds.UserID) == "" || strings.TrimSpace(deps.Creds.SessionID) == "" ||
		strings.TrimSpace(deps.Creds.Token) == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "voice gateway credentials are incomplete")
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	client := &VoiceGatewayClient{
		creds:     deps.Creds,
		ssrcs:     deps.SSRCs,
		dave:      deps.DAVE,
		dialWS:    deps.DialWS,
		dialUDP:   deps.DialUDP,
		logger:    logger,
		localSSRC: deps.LocalSSRC,
	}
	if deps.InitialSeq > 0 {
		client.lastSeq.Store(deps.InitialSeq)
	}
	return client, nil
}

func (g *VoiceGatewayClient) LastSeq() int64 {
	if g == nil {
		return 0
	}
	return g.lastSeq.Load()
}

func isLoopbackVoiceHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func normalizeVoiceEndpoint(endpoint string) (string, error) {
	raw := strings.TrimSpace(endpoint)
	if raw == "" {
		return "", errorf(ErrorCodeGatewayFailed, "voice gateway endpoint is empty")
	}
	if !strings.HasPrefix(raw, "wss://") && !strings.HasPrefix(raw, "ws://") {
		raw = "wss://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return "", errorf(ErrorCodeGatewayFailed, "voice gateway endpoint is invalid")
	}
	if parsed.User != nil {
		return "", errorf(ErrorCodeGatewayFailed, "voice gateway endpoint must not embed credentials")
	}
	switch parsed.Scheme {
	case "wss":
	case "ws":
		if !isLoopbackVoiceHost(parsed.Hostname()) {
			return "", errorf(ErrorCodeGatewayFailed, "unencrypted ws:// voice endpoint is permitted on loopback only")
		}
	default:
		return "", errorf(ErrorCodeGatewayFailed, "voice gateway endpoint must use ws or wss")
	}
	q := parsed.Query()
	q.Set("v", "8")
	parsed.RawQuery = q.Encode()
	return parsed.String(), nil
}

func (g *VoiceGatewayClient) ConnectAndHandshake(ctx context.Context, resume bool) (*VoiceTransportReady, time.Duration, error) {
	targetURL, err := normalizeVoiceEndpoint(g.creds.Endpoint)
	if err != nil {
		return nil, 0, err
	}
	hsCtx, hsCancel := context.WithTimeout(ctx, voiceHandshakeTimeout)
	defer hsCancel()

	ws, err := g.openWS(hsCtx, targetURL)
	if err != nil {
		return nil, 0, wrapf(ErrorCodeGatewayFailed, err, "dial voice gateway")
	}
	ws.SetReadLimit(voiceGatewayMaxFrameBytes)
	g.writeMu.Lock()
	g.ws = ws
	g.writeMu.Unlock()

	msgType, rawHello, err := ws.Read(hsCtx)
	if err != nil {
		_ = g.Close()
		return nil, 0, classifyVoiceCloseError(err)
	}
	if msgType != websocket.MessageText {
		_ = g.Close()
		return nil, 0, errorf(ErrorCodeGatewayFailed, "first voice gateway frame must be text")
	}
	var env voiceEnvelope
	if err := json.Unmarshal(rawHello, &env); err != nil || env.Op != voiceOpHello {
		_ = g.Close()
		return nil, 0, errorf(ErrorCodeGatewayFailed, "first voice gateway frame is not hello")
	}
	var hello voiceHelloPayload
	if err := json.Unmarshal(env.Data, &hello); err != nil || hello.HeartbeatInterval <= 0 {
		_ = g.Close()
		return nil, 0, errorf(ErrorCodeGatewayFailed, "invalid voice hello heartbeat interval")
	}
	heartbeatInterval := time.Duration(hello.HeartbeatInterval) * time.Millisecond

	if resume {
		if err := g.sendJSON(hsCtx, voiceOpResume, voiceResumePayload{
			ServerID:  g.creds.GuildID,
			SessionID: g.creds.SessionID,
			Token:     g.creds.Token,
			SeqAck:    g.lastSeq.Load(),
		}); err != nil {
			_ = g.Close()
			return nil, 0, err
		}
		if err := g.awaitResumed(hsCtx, ws); err != nil {
			_ = g.Close()
			return nil, 0, err
		}
		return nil, heartbeatInterval, nil
	}
	if err := g.sendJSON(hsCtx, voiceOpIdentify, voiceIdentifyPayload{
		ServerID:               g.creds.GuildID,
		UserID:                 g.creds.UserID,
		SessionID:              g.creds.SessionID,
		Token:                  g.creds.Token,
		MaxDAVEProtocolVersion: DAVEMaxProtocolVersion,
	}); err != nil {
		_ = g.Close()
		return nil, 0, err
	}

	ready, err := g.awaitReady(hsCtx, ws)
	if err != nil {
		_ = g.Close()
		return nil, 0, err
	}
	if !slices.Contains(ready.Modes, TransportModeXChaCha20Poly1305RTPSize) {
		_ = g.Close()
		return nil, 0, errorf(ErrorCodeGatewayFailed, "voice gateway does not offer %s", TransportModeXChaCha20Poly1305RTPSize)
	}
	g.localSSRC = ready.SSRC

	udpAddr := net.JoinHostPort(ready.IP, strconv.Itoa(ready.Port))
	udpConn, err := g.openUDP(hsCtx, udpAddr)
	if err != nil {
		_ = g.Close()
		return nil, 0, wrapf(ErrorCodeTransportFailed, err, "dial voice udp")
	}
	extIP, extPort, err := discoverUDPExternalAddr(hsCtx, udpConn, ready.SSRC)
	if err != nil {
		_ = udpConn.Close()
		_ = g.Close()
		return nil, 0, err
	}
	if err := g.sendJSON(hsCtx, voiceOpSelectProtocol, voiceSelectProtocolPayload{
		Protocol: "udp",
		Data: voiceSelectProtocolData{
			Address: extIP,
			Port:    extPort,
			Mode:    TransportModeXChaCha20Poly1305RTPSize,
		},
	}); err != nil {
		_ = udpConn.Close()
		_ = g.Close()
		return nil, 0, err
	}

	desc, err := g.awaitSessionDescription(hsCtx, ws)
	if err != nil {
		_ = udpConn.Close()
		_ = g.Close()
		return nil, 0, err
	}
	if desc.Mode != TransportModeXChaCha20Poly1305RTPSize {
		_ = udpConn.Close()
		_ = g.Close()
		return nil, 0, errorf(ErrorCodeGatewayFailed, "unexpected voice transport mode %q", desc.Mode)
	}
	if err := g.dave.RequireE2EE(desc.DAVEProtocolVersion); err != nil {
		_ = udpConn.Close()
		_ = g.Close()
		return nil, 0, err
	}
	transportCipher, err := NewTransportCipher(desc.SecretKey)
	if err != nil {
		_ = udpConn.Close()
		_ = g.Close()
		return nil, 0, err
	}
	return &VoiceTransportReady{
		LocalSSRC: ready.SSRC,
		UDPConn:   udpConn,
		Cipher:    transportCipher,
	}, heartbeatInterval, nil
}

func (g *VoiceGatewayClient) RunLoop(ctx context.Context, heartbeatInterval time.Duration) error {
	g.writeMu.Lock()
	ws := g.ws
	g.writeMu.Unlock()
	if ws == nil {
		return errorf(ErrorCodeGatewayFailed, "voice gateway is not connected")
	}
	loopCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	acked := make(chan struct{}, 8)
	hbDone := make(chan struct{})
	go g.heartbeatLoop(loopCtx, heartbeatInterval, acked, hbDone)
	defer func() {
		cancel()
		<-hbDone
	}()

	for {
		readCtx, readCancel := context.WithTimeout(loopCtx, heartbeatInterval*2)
		msgType, raw, err := ws.Read(readCtx)
		readCancel()
		if err != nil {
			if loopCtx.Err() != nil {
				return nil
			}
			return classifyVoiceCloseError(err)
		}
		if msgType == websocket.MessageBinary {
			if err := g.handleBinaryFrame(loopCtx, raw); err != nil {
				return err
			}
			continue
		}
		if err := g.handleJSONFrame(loopCtx, raw, acked); err != nil {
			return err
		}
	}
}

func (g *VoiceGatewayClient) SendSpeaking(ctx context.Context, speaking bool) error {
	flags := 0
	if speaking {
		flags = 1
	}
	return g.sendJSON(ctx, voiceOpSpeaking, voiceSpeakingPayload{
		Speaking: flags,
		Delay:    0,
		SSRC:     g.localSSRC,
	})
}

func (g *VoiceGatewayClient) Close() error {
	g.writeMu.Lock()
	ws := g.ws
	g.ws = nil
	g.writeMu.Unlock()
	if ws != nil {
		return ws.Close(websocket.StatusNormalClosure, "voice session closed")
	}
	return nil
}

func (g *VoiceGatewayClient) heartbeatLoop(ctx context.Context, interval time.Duration, acked <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	awaiting := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-acked:
			awaiting = false
		case <-ticker.C:
			if awaiting {
				_ = g.Close()
				return
			}
			if err := g.sendJSON(ctx, voiceOpHeartbeat, voiceHeartbeatPayload{
				T:      time.Now().UTC().UnixMilli(),
				SeqAck: g.lastSeq.Load(),
			}); err != nil {
				_ = g.Close()
				return
			}
			awaiting = true
		}
	}
}

func (g *VoiceGatewayClient) awaitResumed(ctx context.Context, ws *websocket.Conn) error {
	for {
		msgType, raw, err := ws.Read(ctx)
		if err != nil {
			return classifyVoiceCloseError(err)
		}
		if msgType == websocket.MessageBinary {
			if err := g.handleBinaryFrame(ctx, raw); err != nil {
				return err
			}
			continue
		}
		var env voiceEnvelope
		if err := json.Unmarshal(raw, &env); err != nil {
			return errorf(ErrorCodeGatewayFailed, "decode voice frame during resume")
		}
		if env.Seq != nil {
			g.lastSeq.Store(*env.Seq)
		}
		if env.Op == voiceOpResumed {
			return nil
		}
		if err := g.handleJSONFrame(ctx, raw, nil); err != nil {
			return err
		}
	}
}

func (g *VoiceGatewayClient) awaitReady(ctx context.Context, ws *websocket.Conn) (voiceReadyPayload, error) {
	for {
		msgType, raw, err := ws.Read(ctx)
		if err != nil {
			return voiceReadyPayload{}, classifyVoiceCloseError(err)
		}
		if msgType == websocket.MessageBinary {
			if err := g.handleBinaryFrame(ctx, raw); err != nil {
				return voiceReadyPayload{}, err
			}
			continue
		}
		var env voiceEnvelope
		if err := json.Unmarshal(raw, &env); err != nil {
			return voiceReadyPayload{}, errorf(ErrorCodeGatewayFailed, "decode voice frame during ready")
		}
		if env.Seq != nil {
			g.lastSeq.Store(*env.Seq)
		}
		switch env.Op {
		case voiceOpReady:
			var ready voiceReadyPayload
			if err := json.Unmarshal(env.Data, &ready); err != nil || ready.IP == "" || ready.Port <= 0 || ready.SSRC == 0 {
				return voiceReadyPayload{}, errorf(ErrorCodeGatewayFailed, "invalid voice ready payload")
			}
			return ready, nil
		default:
			if err := g.handleJSONFrame(ctx, raw, nil); err != nil {
				return voiceReadyPayload{}, err
			}
		}
	}
}

func (g *VoiceGatewayClient) awaitSessionDescription(ctx context.Context, ws *websocket.Conn) (voiceSessionDescriptionPayload, error) {
	for {
		msgType, raw, err := ws.Read(ctx)
		if err != nil {
			return voiceSessionDescriptionPayload{}, classifyVoiceCloseError(err)
		}
		if msgType == websocket.MessageBinary {
			if err := g.handleBinaryFrame(ctx, raw); err != nil {
				return voiceSessionDescriptionPayload{}, err
			}
			continue
		}
		var env voiceEnvelope
		if err := json.Unmarshal(raw, &env); err != nil {
			return voiceSessionDescriptionPayload{}, errorf(ErrorCodeGatewayFailed, "decode voice frame during session description")
		}
		if env.Seq != nil {
			g.lastSeq.Store(*env.Seq)
		}
		switch env.Op {
		case voiceOpSessionDescription:
			var desc voiceSessionDescriptionPayload
			if err := json.Unmarshal(env.Data, &desc); err != nil {
				return voiceSessionDescriptionPayload{}, errorf(ErrorCodeGatewayFailed, "invalid voice session description")
			}
			return desc, nil
		default:
			if err := g.handleJSONFrame(ctx, raw, nil); err != nil {
				return voiceSessionDescriptionPayload{}, err
			}
		}
	}
}

func (g *VoiceGatewayClient) handleJSONFrame(ctx context.Context, raw []byte, acked chan<- struct{}) error {
	var env voiceEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return errorf(ErrorCodeGatewayFailed, "invalid voice gateway json frame")
	}
	if env.Seq != nil {
		g.lastSeq.Store(*env.Seq)
	}
	switch env.Op {
	case voiceOpHeartbeatACK:
		if acked != nil {
			select {
			case acked <- struct{}{}:
			default:
			}
		}
	case voiceOpSpeaking:
		var sp voiceSpeakingPayload
		if err := json.Unmarshal(env.Data, &sp); err != nil {
			return errorf(ErrorCodeGatewayFailed, "invalid voice speaking payload")
		}
		if sp.UserID != "" && sp.SSRC != 0 {
			g.ssrcs.Bind(sp.UserID, sp.SSRC)
		}
	case voiceOpClientsConnect:
		var cc voiceClientsConnectPayload
		_ = json.Unmarshal(env.Data, &cc)
	case voiceOpClientDisconnect:
		var cd voiceClientDisconnectPayload
		if err := json.Unmarshal(env.Data, &cd); err == nil && cd.UserID != "" {
			g.ssrcs.UnbindUser(cd.UserID)
		}
	case OpDavePrepareEpoch:
		var p voiceDavePrepareEpochPayload
		if err := json.Unmarshal(env.Data, &p); err != nil {
			return errorf(ErrorCodeDAVEFailed, "invalid dave prepare epoch payload")
		}
		kp, err := g.dave.HandlePrepareEpoch(p.Epoch, p.ProtocolVersion)
		if err != nil {
			return err
		}
		return g.sendBinary(ctx, kp)
	case OpDavePrepareTransition:
		var p voiceDavePrepareTransitionPayload
		if err := json.Unmarshal(env.Data, &p); err != nil {
			return errorf(ErrorCodeDAVEFailed, "invalid dave prepare transition payload")
		}
		if err := g.dave.HandlePrepareTransition(p.TransitionID, p.ProtocolVersion); err != nil {
			return err
		}
		if p.TransitionID != 0 {
			return g.sendJSON(ctx, OpDaveTransitionReady, voiceDaveTransitionReadyPayload{TransitionID: p.TransitionID})
		}
	case OpDaveExecuteTransition:
		var p voiceDaveExecuteTransitionPayload
		if err := json.Unmarshal(env.Data, &p); err != nil {
			return errorf(ErrorCodeDAVEFailed, "invalid dave execute transition payload")
		}
		return g.dave.HandleExecuteTransition(p.TransitionID)
	case voiceOpResumed:
		return nil
	default:
		return nil
	}
	return nil
}

func (g *VoiceGatewayClient) handleBinaryFrame(ctx context.Context, raw []byte) error {
	if len(raw) < 3 {
		return errorf(ErrorCodeDAVEFailed, "binary voice frame too short")
	}
	seq := int64(binary.BigEndian.Uint16(raw[0:2]))
	g.lastSeq.Store(seq)
	op := int(raw[2])
	payload := raw[3:]

	switch op {
	case OpDaveMlsExternalSender:
		return g.dave.HandleExternalSender(payload)
	case OpDaveMlsProposals:
		commitWelcome, err := g.dave.HandleProposals(payload)
		if err != nil {
			return err
		}
		return g.sendBinary(ctx, commitWelcome)
	case OpDaveMlsAnnounceCommit:
		if len(payload) < 2 {
			return errorf(ErrorCodeDAVEFailed, "announce commit payload missing transition id")
		}
		transitionID := binary.BigEndian.Uint16(payload[0:2])
		if err := g.dave.HandleAnnounceCommitTransition(transitionID, payload[2:]); err != nil {
			_ = g.sendJSON(ctx, OpDaveMlsInvalidCommitOrWelcome, voiceDaveInvalidCommitPayload{TransitionID: transitionID})
			return err
		}
		return g.sendJSON(ctx, OpDaveTransitionReady, voiceDaveTransitionReadyPayload{TransitionID: transitionID})
	case OpDaveMlsWelcome:
		if len(payload) < 2 {
			return errorf(ErrorCodeDAVEFailed, "welcome payload missing transition id")
		}
		transitionID := binary.BigEndian.Uint16(payload[0:2])
		if err := g.dave.HandleWelcome(transitionID, payload[2:]); err != nil {
			_ = g.sendJSON(ctx, OpDaveMlsInvalidCommitOrWelcome, voiceDaveInvalidCommitPayload{TransitionID: transitionID})
			return err
		}
		return g.sendJSON(ctx, OpDaveTransitionReady, voiceDaveTransitionReadyPayload{TransitionID: transitionID})
	default:
		return nil
	}
}

func (g *VoiceGatewayClient) sendJSON(ctx context.Context, op int, data any) error {
	raw, err := json.Marshal(voiceSendEnvelope{Op: op, Data: data})
	if err != nil {
		return wrapf(ErrorCodeGatewayFailed, err, "marshal voice gateway frame")
	}
	return g.writeFrame(ctx, websocket.MessageText, raw)
}

func (g *VoiceGatewayClient) sendBinary(ctx context.Context, data []byte) error {
	return g.writeFrame(ctx, websocket.MessageBinary, data)
}

func (g *VoiceGatewayClient) writeFrame(ctx context.Context, msgType websocket.MessageType, data []byte) error {
	g.writeMu.Lock()
	defer g.writeMu.Unlock()
	if g.ws == nil {
		return errorf(ErrorCodeGatewayFailed, "voice gateway connection is closed")
	}
	writeCtx, cancel := context.WithTimeout(ctx, voiceWriteTimeout)
	defer cancel()
	if err := g.ws.Write(writeCtx, msgType, data); err != nil {
		return wrapf(ErrorCodeGatewayFailed, err, "send voice gateway frame")
	}
	return nil
}

func (g *VoiceGatewayClient) openWS(ctx context.Context, rawURL string) (*websocket.Conn, error) {
	if g.dialWS != nil {
		return g.dialWS(ctx, rawURL)
	}
	conn, resp, err := websocket.Dial(ctx, rawURL, nil)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		return nil, err
	}
	return conn, nil
}

func (g *VoiceGatewayClient) openUDP(ctx context.Context, addr string) (net.Conn, error) {
	if g.dialUDP != nil {
		return g.dialUDP(ctx, addr)
	}
	dialer := &net.Dialer{Timeout: voiceWriteTimeout}
	return dialer.DialContext(ctx, "udp", addr)
}

func discoverUDPExternalAddr(ctx context.Context, conn net.Conn, ssrc uint32) (ipStr string, port uint16, err error) {
	req := make([]byte, ipDiscoveryPacketBytes)
	binary.BigEndian.PutUint16(req[0:2], ipDiscoveryTypeRequest)
	binary.BigEndian.PutUint16(req[2:4], ipDiscoveryBodyLength)
	binary.BigEndian.PutUint32(req[4:8], ssrc)

	deadline := time.Now().Add(voiceWriteTimeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	if err := conn.SetDeadline(deadline); err != nil {
		return "", 0, wrapf(ErrorCodeTransportFailed, err, "set udp discovery deadline")
	}
	if _, err := conn.Write(req); err != nil {
		return "", 0, wrapf(ErrorCodeTransportFailed, err, "send udp ip discovery")
	}
	resp := make([]byte, ipDiscoveryPacketBytes)
	n, err := conn.Read(resp)
	if err != nil {
		return "", 0, wrapf(ErrorCodeTransportFailed, err, "read udp ip discovery response")
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		return "", 0, wrapf(ErrorCodeTransportFailed, err, "clear udp discovery deadline")
	}
	if n < ipDiscoveryPacketBytes {
		return "", 0, errorf(ErrorCodeTransportFailed, "udp ip discovery response truncated")
	}
	if binary.BigEndian.Uint16(resp[0:2]) != ipDiscoveryTypeResponse {
		return "", 0, errorf(ErrorCodeTransportFailed, "unexpected udp ip discovery packet type")
	}
	rawIP := resp[8:72]
	if nul := slices.Index(rawIP, 0); nul >= 0 {
		rawIP = rawIP[:nul]
	}
	ipStr = strings.TrimSpace(string(rawIP))
	if net.ParseIP(ipStr) == nil {
		return "", 0, errorf(ErrorCodeTransportFailed, "udp ip discovery returned invalid ip")
	}
	port = binary.BigEndian.Uint16(resp[72:74])
	if port == 0 {
		return "", 0, errorf(ErrorCodeTransportFailed, "udp ip discovery returned zero port")
	}
	return ipStr, port, nil
}

func isFatalVoiceCloseCode(code websocket.StatusCode) bool {
	switch int(code) {
	case voiceCloseAuthFailed, voiceCloseServerNotFound, voiceCloseDisconnected, voiceCloseUnknownEncrypt, voiceCloseE2EEUnavailable:
		return true
	default:
		return false
	}
}

func classifyVoiceCloseError(err error) error {
	if err == nil {
		return nil
	}
	if status := websocket.CloseStatus(err); status != -1 && isFatalVoiceCloseCode(status) {
		return wrapf(ErrorCodePermissionLost, err, "voice gateway closed with fatal code %d", int(status))
	}
	if errors.Is(err, io.EOF) {
		return wrapf(ErrorCodeGatewayFailed, err, "voice gateway connection closed")
	}
	return wrapf(ErrorCodeGatewayFailed, err, "voice gateway read failed")
}
