package proxy

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
	"golang.org/x/net/idna"
)

const (
	socksVersion5       = 0x05
	socksAuthNone       = 0x00
	socksAuthNoAccept   = 0xFF
	socksCmdConnect     = 0x01
	socksAddrIPv4       = 0x01
	socksAddrDomain     = 0x03
	socksAddrIPv6       = 0x04
	socksRepSucceeded   = 0x00
	socksRepGeneralFail = 0x01
	socksRepNotAllowed  = 0x02
	socksRepHostUnreach = 0x04
	socksRepCmdUnsupp   = 0x07
	socksRepAddrUnsupp  = 0x08

	defaultMaxTunnels       = 64
	defaultHandshakeTimeout = 5 * time.Second
	defaultDialTimeout      = 10 * time.Second

	OutcomeAllowed        = "allowed"
	OutcomeDeniedPolicy   = "denied_policy"
	OutcomeDeniedProtocol = "denied_protocol"
	OutcomeDialFailed     = "dial_failed"
)

type DialFunc func(ctx context.Context, network, host string, port int) (net.Conn, error)

type Policy struct {
	AllowedPorts         []int
	AllowedHosts         []string
	AllowedHostPorts     []string
	RequireHostAllowlist bool
	MaxTunnels           int
	HandshakeTimeout     time.Duration
	DialTimeout          time.Duration
	Resolver             egress.Resolver
	Dial                 DialFunc
	OnEgress             func(outcome string)
}

type Server struct {
	allowedPorts         []int
	allowedHosts         map[string]struct{}
	allowedHostPorts     map[string]map[int]struct{}
	requireHostAllowlist bool
	maxTunnels           int
	handshakeTimeout     time.Duration
	dialTimeout          time.Duration
	resolver             egress.Resolver
	dial                 DialFunc
	onEgress             func(outcome string)
}

func NewServer(policy *Policy) (*Server, error) {
	if policy == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "proxy policy must not be nil")
	}
	ports := slices.Clone(policy.AllowedPorts)
	if len(ports) == 0 {
		ports = []int{80, 443}
	}
	for _, p := range ports {
		if p < 1 || p > 65535 {
			return nil, Errorf(ErrorCodeInvalidArgument, "invalid allowed port %d", p)
		}
	}
	var allowedHosts map[string]struct{}
	if len(policy.AllowedHosts) > 0 {
		allowedHosts = make(map[string]struct{}, len(policy.AllowedHosts))
		for _, raw := range policy.AllowedHosts {
			norm, ok := normalizeDomain(raw)
			if !ok {
				return nil, Errorf(ErrorCodeInvalidArgument, "invalid allowed host %q", raw)
			}
			allowedHosts[norm] = struct{}{}
		}
	}
	var allowedHostPorts map[string]map[int]struct{}
	if len(policy.AllowedHostPorts) > 0 {
		allowedHostPorts = make(map[string]map[int]struct{}, len(policy.AllowedHostPorts))
		for _, raw := range policy.AllowedHostPorts {
			hostPart, portPart, hasPort := strings.Cut(raw, ":")
			norm, ok := normalizeDomain(hostPart)
			if !ok {
				return nil, Errorf(ErrorCodeInvalidArgument, "invalid allowed host:port %q", raw)
			}
			port := 443
			if hasPort {
				p, err := strconv.Atoi(portPart)
				if err != nil || p < 1 || p > 65535 || strconv.Itoa(p) != portPart {
					return nil, Errorf(ErrorCodeInvalidArgument, "invalid allowed port in %q", raw)
				}
				port = p
			}
			if allowedHostPorts[norm] == nil {
				allowedHostPorts[norm] = make(map[int]struct{})
			}
			allowedHostPorts[norm][port] = struct{}{}
		}
	}
	if policy.RequireHostAllowlist && len(allowedHostPorts) == 0 && len(allowedHosts) == 0 {
		return nil, Errorf(ErrorCodeInvalidArgument, "proxy policy requires a non-empty host allowlist")
	}
	maxTunnels := policy.MaxTunnels
	if maxTunnels <= 0 {
		maxTunnels = defaultMaxTunnels
	}
	handshakeTimeout := policy.HandshakeTimeout
	if handshakeTimeout <= 0 {
		handshakeTimeout = defaultHandshakeTimeout
	}
	dialTimeout := policy.DialTimeout
	if dialTimeout <= 0 {
		dialTimeout = defaultDialTimeout
	}
	return &Server{
		allowedPorts:         ports,
		allowedHosts:         allowedHosts,
		allowedHostPorts:     allowedHostPorts,
		requireHostAllowlist: policy.RequireHostAllowlist,
		maxTunnels:           maxTunnels,
		handshakeTimeout:     handshakeTimeout,
		dialTimeout:          dialTimeout,
		resolver:             policy.Resolver,
		dial:                 policy.Dial,
		onEgress:             policy.OnEgress,
	}, nil
}

func (s *Server) Serve(ctx context.Context, listener net.Listener) error {
	if ctx == nil {
		return Errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if listener == nil {
		return Errorf(ErrorCodeInvalidArgument, "listener must not be nil")
	}
	serveCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	stopWatch := context.AfterFunc(serveCtx, func() {
		_ = listener.Close()
	})
	defer stopWatch()

	sem := make(chan struct{}, s.maxTunnels)
	var wg sync.WaitGroup
	defer func() {
		cancel()
		wg.Wait()
	}()

	for {
		conn, err := listener.Accept()
		if err != nil {
			if serveCtx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		select {
		case sem <- struct{}{}:
		default:
			s.record(OutcomeDeniedPolicy)
			_ = conn.Close()
			continue
		}
		wg.Add(1)
		go func(c net.Conn) {
			defer wg.Done()
			defer func() { <-sem }()
			s.handleConn(serveCtx, c)
		}(conn)
	}
}

func (s *Server) handleConn(ctx context.Context, client net.Conn) {
	defer func() { _ = client.Close() }()
	stopClose := context.AfterFunc(ctx, func() { _ = client.Close() })
	defer stopClose()
	if err := client.SetDeadline(time.Now().Add(s.handshakeTimeout)); err != nil {
		return
	}
	if err := s.negotiateAuth(client); err != nil {
		s.record(OutcomeDeniedProtocol)
		return
	}
	targetHost, targetPort, isLiteralIP, replyCode, err := readConnectRequest(client)
	if err != nil {
		if replyCode != 0 {
			_ = writeReply(client, replyCode)
		}
		s.record(OutcomeDeniedProtocol)
		return
	}
	if !s.allowTarget(targetHost, targetPort, isLiteralIP) {
		_ = writeReply(client, socksRepNotAllowed)
		s.record(OutcomeDeniedPolicy)
		return
	}

	upstream, err := s.dialTarget(ctx, targetHost, targetPort)
	if err != nil {
		if fault.HasCode(err, egress.ErrorCodeEgressDenied) || fault.HasCode(err, ErrorCodePolicyDenied) {
			_ = writeReply(client, socksRepNotAllowed)
			s.record(OutcomeDeniedPolicy)
			return
		}
		_ = writeReply(client, socksRepHostUnreach)
		s.record(OutcomeDialFailed)
		return
	}
	defer func() { _ = upstream.Close() }()

	if err := writeReply(client, socksRepSucceeded); err != nil {
		return
	}
	if err := client.SetDeadline(time.Time{}); err != nil {
		return
	}
	s.record(OutcomeAllowed)
	relayBidirectional(ctx, client, upstream)
}

func (s *Server) negotiateAuth(conn net.Conn) error {
	var header [2]byte
	if _, err := io.ReadFull(conn, header[:]); err != nil {
		return err
	}
	if header[0] != socksVersion5 || header[1] == 0 {
		return Errorf(ErrorCodePolicyDenied, "unsupported socks version")
	}
	methods := make([]byte, int(header[1]))
	if _, err := io.ReadFull(conn, methods); err != nil {
		return err
	}
	if !slices.Contains(methods, socksAuthNone) {
		_, _ = conn.Write([]byte{socksVersion5, socksAuthNoAccept})
		return Errorf(ErrorCodePolicyDenied, "unsupported socks auth method")
	}
	_, err := conn.Write([]byte{socksVersion5, socksAuthNone})
	return err
}

func readConnectRequest(conn net.Conn) (host string, port int, isLiteralIP bool, reply byte, err error) {
	var head [4]byte
	if _, err := io.ReadFull(conn, head[:]); err != nil {
		return "", 0, false, 0, err
	}
	if head[0] != socksVersion5 || head[2] != 0x00 {
		return "", 0, false, socksRepGeneralFail, Errorf(ErrorCodePolicyDenied, "malformed socks request")
	}
	if head[1] != socksCmdConnect {
		return "", 0, false, socksRepCmdUnsupp, Errorf(ErrorCodePolicyDenied, "unsupported socks command")
	}
	switch head[3] {
	case socksAddrIPv4:
		var addr [4]byte
		if _, err := io.ReadFull(conn, addr[:]); err != nil {
			return "", 0, false, 0, err
		}
		host = netip.AddrFrom4(addr).String()
		isLiteralIP = true
	case socksAddrIPv6:
		var addr [16]byte
		if _, err := io.ReadFull(conn, addr[:]); err != nil {
			return "", 0, false, 0, err
		}
		host = netip.AddrFrom16(addr).Unmap().String()
		isLiteralIP = true
	case socksAddrDomain:
		var lenBuf [1]byte
		if _, err := io.ReadFull(conn, lenBuf[:]); err != nil {
			return "", 0, false, 0, err
		}
		if lenBuf[0] == 0 {
			return "", 0, false, socksRepAddrUnsupp, Errorf(ErrorCodePolicyDenied, "empty domain")
		}
		domainBuf := make([]byte, int(lenBuf[0]))
		if _, err := io.ReadFull(conn, domainBuf); err != nil {
			return "", 0, false, 0, err
		}
		host = string(domainBuf)
		if addr, parseErr := netip.ParseAddr(host); parseErr == nil {
			isLiteralIP = true
			if addr.Zone() == "" {
				host = addr.Unmap().String()
			}
		}
	default:
		return "", 0, false, socksRepAddrUnsupp, Errorf(ErrorCodePolicyDenied, "unsupported socks address type")
	}
	var portBuf [2]byte
	if _, err := io.ReadFull(conn, portBuf[:]); err != nil {
		return "", 0, false, 0, err
	}
	port = int(binary.BigEndian.Uint16(portBuf[:]))
	return host, port, isLiteralIP, 0, nil
}

func (s *Server) allowTarget(host string, port int, isLiteralIP bool) bool {
	if len(s.allowedHostPorts) > 0 {
		if isLiteralIP {
			return false
		}
		norm, ok := normalizeDomain(host)
		if !ok {
			return false
		}
		ports, hostOK := s.allowedHostPorts[norm]
		if !hostOK {
			return false
		}
		_, portOK := ports[port]
		return portOK
	}
	if !slices.Contains(s.allowedPorts, port) {
		return false
	}
	if len(s.allowedHosts) == 0 {
		return !s.requireHostAllowlist
	}
	if isLiteralIP {
		return false
	}
	norm, ok := normalizeDomain(host)
	if !ok {
		return false
	}
	_, allowed := s.allowedHosts[norm]
	return allowed
}

func (s *Server) dialTarget(ctx context.Context, host string, port int) (net.Conn, error) {
	if s.dial != nil {
		return s.dial(ctx, "tcp", host, port)
	}
	conn, _, err := egress.DialPinned(ctx, "tcp", host, port, s.resolver, s.dialTimeout)
	return conn, err
}

func writeReply(conn net.Conn, rep byte) error {
	_, err := conn.Write([]byte{socksVersion5, rep, 0x00, socksAddrIPv4, 0, 0, 0, 0, 0, 0})
	return err
}

func relayBidirectional(ctx context.Context, a, b net.Conn) {
	stop := context.AfterFunc(ctx, func() {
		_ = a.Close()
		_ = b.Close()
	})
	defer stop()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(b, a)
		closeWrite(b)
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(a, b)
		closeWrite(a)
	}()
	wg.Wait()
}

func closeWrite(conn net.Conn) {
	if cw, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
		return
	}
	_ = conn.Close()
}

func normalizeDomain(raw string) (string, bool) {
	if strings.ContainsAny(raw, "[]%:/ \t\r\n") {
		return "", false
	}
	trimmed := strings.TrimSuffix(raw, ".")
	if trimmed == "" {
		return "", false
	}
	if _, err := netip.ParseAddr(trimmed); err == nil {
		return "", false
	}
	ascii, err := idna.Lookup.ToASCII(trimmed)
	if err != nil || ascii == "" {
		return "", false
	}
	return strings.ToLower(ascii), true
}

func (s *Server) record(outcome string) {
	if s.onEgress != nil {
		s.onEgress(outcome)
	}
}
