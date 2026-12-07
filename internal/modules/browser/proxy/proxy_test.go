package proxy

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
)

type countingResolver struct {
	mu      sync.Mutex
	calls   int
	answers [][]net.IP
}

func (r *countingResolver) callCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

func (r *countingResolver) LookupIP(_ context.Context, _ string) ([]net.IP, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	idx := r.calls
	if idx >= len(r.answers) {
		idx = len(r.answers) - 1
	}
	r.calls++
	return r.answers[idx], nil
}

func startTestProxy(t *testing.T, policy *Policy) (addr string, stop func()) {
	t.Helper()
	srv, err := NewServer(policy)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.Serve(ctx, ln)
	}()
	return ln.Addr().String(), func() {
		cancel()
		_ = ln.Close()
		<-done
	}
}

func socksHandshakeAndRequest(t *testing.T, proxyAddr string, cmd, atyp byte, addrBytes []byte, port uint16) (conn net.Conn, replyCode byte) {
	t.Helper()
	conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(t.Context(), "tcp", proxyAddr)
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}
	if _, err := conn.Write([]byte{socksVersion5, 1, socksAuthNone}); err != nil {
		t.Fatalf("write greeting: %v", err)
	}
	var authResp [2]byte
	if _, err := io.ReadFull(conn, authResp[:]); err != nil {
		t.Fatalf("read greeting: %v", err)
	}
	if authResp[0] != socksVersion5 || authResp[1] != socksAuthNone {
		t.Fatalf("unexpected auth resp %v", authResp)
	}
	req := make([]byte, 0, 6+len(addrBytes))
	req = append(req, socksVersion5, cmd, 0x00, atyp)
	req = append(req, addrBytes...)
	var portBuf [2]byte
	binary.BigEndian.PutUint16(portBuf[:], port)
	req = append(req, portBuf[:]...)
	if _, err := conn.Write(req); err != nil {
		t.Fatalf("write request: %v", err)
	}
	var rep [10]byte
	if _, err := io.ReadFull(conn, rep[:]); err != nil {
		t.Fatalf("read reply: %v", err)
	}
	return conn, rep[1]
}

func domainBytes(host string) []byte {
	out := make([]byte, 1+len(host))
	out[0] = byte(len(host))
	copy(out[1:], host)
	return out
}

func TestProxyBlocksAdversarialSSRFProtocolsPortsAndHosts(t *testing.T) {
	t.Parallel()
	resolver := &countingResolver{answers: [][]net.IP{
		{net.ParseIP("93.184.216.34"), net.ParseIP("10.0.0.1")},
	}}
	addr, stop := startTestProxy(t, &Policy{
		AllowedPorts: []int{80, 443},
		Resolver:     resolver,
	})
	defer stop()

	cases := []struct {
		name    string
		cmd     byte
		atyp    byte
		target  []byte
		port    uint16
		wantRep byte
	}{
		{"reject BIND", 0x02, socksAddrIPv4, []byte{93, 184, 216, 34}, 443, socksRepCmdUnsupp},
		{"reject UDP ASSOCIATE", 0x03, socksAddrIPv4, []byte{93, 184, 216, 34}, 443, socksRepCmdUnsupp},
		{"reject non-allowed port 22", socksCmdConnect, socksAddrIPv4, []byte{93, 184, 216, 34}, 22, socksRepNotAllowed},
		{"reject loopback IPv4", socksCmdConnect, socksAddrIPv4, []byte{127, 0, 0, 1}, 443, socksRepNotAllowed},
		{"reject loopback IPv4 in domain ATYP", socksCmdConnect, socksAddrDomain, domainBytes("127.0.0.1"), 443, socksRepNotAllowed},
		{"reject metadata IPv4", socksCmdConnect, socksAddrIPv4, []byte{169, 254, 169, 254}, 80, socksRepNotAllowed},
		{"reject RFC1918 IPv4", socksCmdConnect, socksAddrIPv4, []byte{10, 0, 0, 1}, 443, socksRepNotAllowed},
		{"reject loopback IPv6", socksCmdConnect, socksAddrIPv6, net.ParseIP("::1").To16(), 443, socksRepNotAllowed},
		{"reject mapped loopback in domain ATYP", socksCmdConnect, socksAddrDomain, domainBytes("::ffff:127.0.0.1"), 443, socksRepNotAllowed},
		{"reject zone id in domain ATYP", socksCmdConnect, socksAddrDomain, domainBytes("fe80::1%eth0"), 443, socksRepNotAllowed},
		{"reject dual-answer DNS with private IP", socksCmdConnect, socksAddrDomain, domainBytes("mixed.example"), 443, socksRepNotAllowed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conn, rep := socksHandshakeAndRequest(t, addr, tc.cmd, tc.atyp, tc.target, tc.port)
			_ = conn.Close()
			if rep != tc.wantRep {
				t.Fatalf("reply = %#x, want %#x", rep, tc.wantRep)
			}
		})
	}
	if resolver.callCount() != 1 {
		t.Fatalf("resolver calls = %d, want 1 (only dual-answer domain should resolve)", resolver.callCount())
	}
}

func TestProxyEnforcesAllowedHostsAndRejectsLiteralIPs(t *testing.T) {
	t.Parallel()
	var dialedHost string
	echoLn, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen echo: %v", err)
	}
	defer func() { _ = echoLn.Close() }()
	go func() {
		for {
			c, acceptErr := echoLn.Accept()
			if acceptErr != nil {
				return
			}
			go func(conn net.Conn) {
				defer func() { _ = conn.Close() }()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()

	addr, stop := startTestProxy(t, &Policy{
		AllowedPorts: []int{443},
		AllowedHosts: []string{"allowed.example"},
		Dial: func(ctx context.Context, network, host string, _ int) (net.Conn, error) {
			dialedHost = host
			return (&net.Dialer{Timeout: time.Second}).DialContext(ctx, network, echoLn.Addr().String())
		},
	})
	defer stop()

	connDeniedHost, rep := socksHandshakeAndRequest(t, addr, socksCmdConnect, socksAddrDomain, domainBytes("evil.example"), 443)
	_ = connDeniedHost.Close()
	if rep != socksRepNotAllowed {
		t.Fatalf("unapproved host reply = %#x, want %#x", rep, socksRepNotAllowed)
	}

	connWhitespaceHost, rep := socksHandshakeAndRequest(t, addr, socksCmdConnect, socksAddrDomain, domainBytes(" allowed.example "), 443)
	_ = connWhitespaceHost.Close()
	if rep != socksRepNotAllowed {
		t.Fatalf("whitespace host reply = %#x, want %#x", rep, socksRepNotAllowed)
	}

	connDeniedIP, rep := socksHandshakeAndRequest(t, addr, socksCmdConnect, socksAddrIPv4, []byte{93, 184, 216, 34}, 443)
	_ = connDeniedIP.Close()
	if rep != socksRepNotAllowed {
		t.Fatalf("literal IP with AllowedHosts reply = %#x, want %#x", rep, socksRepNotAllowed)
	}

	connDeniedDomainIP, rep := socksHandshakeAndRequest(t, addr, socksCmdConnect, socksAddrDomain, domainBytes("93.184.216.34"), 443)
	_ = connDeniedDomainIP.Close()
	if rep != socksRepNotAllowed {
		t.Fatalf("domain-encoded literal IP with AllowedHosts reply = %#x, want %#x", rep, socksRepNotAllowed)
	}

	connOK, rep := socksHandshakeAndRequest(t, addr, socksCmdConnect, socksAddrDomain, domainBytes("ALLOWED.EXAMPLE."), 443)
	defer func() { _ = connOK.Close() }()
	if rep != socksRepSucceeded {
		t.Fatalf("allowed host reply = %#x, want %#x", rep, socksRepSucceeded)
	}
	if _, err := io.WriteString(connOK, "hello-socks"); err != nil {
		t.Fatalf("write tunnel: %v", err)
	}
	buf := make([]byte, len("hello-socks"))
	if _, err := io.ReadFull(connOK, buf); err != nil {
		t.Fatalf("read tunnel: %v", err)
	}
	if string(buf) != "hello-socks" || dialedHost != "ALLOWED.EXAMPLE." {
		t.Fatalf("echo=%q dialedHost=%q", string(buf), dialedHost)
	}
}

func TestProxyDNSRebindingPinsFirstValidatedResolution(t *testing.T) {
	t.Parallel()
	rebindResolver := &countingResolver{
		answers: [][]net.IP{
			{net.ParseIP("198.51.100.1")},
			{net.ParseIP("127.0.0.1")},
		},
	}
	var dialErr atomic.Pointer[error]
	addr, stop := startTestProxy(t, &Policy{
		AllowedPorts: []int{443},
		Resolver:     rebindResolver,
		DialTimeout:  150 * time.Millisecond,
		Dial: func(ctx context.Context, network, host string, port int) (net.Conn, error) {
			conn, _, err := egress.DialPinned(ctx, network, host, port, rebindResolver, 150*time.Millisecond)
			if err != nil {
				dialErr.Store(&err)
			}
			return conn, err
		},
	})
	defer stop()

	conn1, rep1 := socksHandshakeAndRequest(t, addr, socksCmdConnect, socksAddrDomain, domainBytes("rebind.example"), 443)
	_ = conn1.Close()
	if rep1 == socksRepNotAllowed {
		t.Fatalf("first resolve to public IP unexpectedly rejected as policy denied: %#x", rep1)
	}
	if rebindResolver.callCount() != 1 {
		t.Fatalf("first SOCKS CONNECT resolved %d times, want 1 (pinned dial)", rebindResolver.callCount())
	}

	conn2, rep2 := socksHandshakeAndRequest(t, addr, socksCmdConnect, socksAddrDomain, domainBytes("rebind.example"), 443)
	_ = conn2.Close()
	if rep2 != socksRepNotAllowed {
		t.Fatalf("rebound loopback CONNECT reply = %#x, want %#x", rep2, socksRepNotAllowed)
	}
	if rebindResolver.callCount() != 2 {
		t.Fatalf("resolver calls = %d, want 2", rebindResolver.callCount())
	}
	_ = dialErr.Load()
}

func TestProxyAllowedHostPortsEnforcesExactHostAndPortPairs(t *testing.T) {
	t.Parallel()
	echoLn, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen echo: %v", err)
	}
	defer func() { _ = echoLn.Close() }()
	go func() {
		for {
			c, acceptErr := echoLn.Accept()
			if acceptErr != nil {
				return
			}
			go func(conn net.Conn) {
				defer func() { _ = conn.Close() }()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()

	addr, stop := startTestProxy(t, &Policy{
		AllowedPorts:     []int{80, 443},
		AllowedHostPorts: []string{"app.example.com", "custom.example.com:8443"},
		Dial: func(ctx context.Context, network, _ string, _ int) (net.Conn, error) {
			return (&net.Dialer{Timeout: time.Second}).DialContext(ctx, network, echoLn.Addr().String())
		},
	})
	defer stop()

	cases := []struct {
		name    string
		host    string
		port    uint16
		wantRep byte
	}{
		{"bare host defaults to 443", "app.example.com", 443, socksRepSucceeded},
		{"bare host rejects plaintext 80", "app.example.com", 80, socksRepNotAllowed},
		{"explicit non-standard port allowed", "custom.example.com", 8443, socksRepSucceeded},
		{"explicit host rejects undeclared 443", "custom.example.com", 443, socksRepNotAllowed},
		{"unlisted host rejected", "other.example.com", 443, socksRepNotAllowed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conn, rep := socksHandshakeAndRequest(t, addr, socksCmdConnect, socksAddrDomain, domainBytes(tc.host), tc.port)
			_ = conn.Close()
			if rep != tc.wantRep {
				t.Fatalf("reply = %#x, want %#x", rep, tc.wantRep)
			}
		})
	}
}

func TestProxyRequireHostAllowlistRejectsEmptyAllowlist(t *testing.T) {
	t.Parallel()
	if _, err := NewServer(&Policy{
		AllowedPorts:         []int{443},
		RequireHostAllowlist: true,
	}); err == nil {
		t.Fatal("expected NewServer to fail closed when RequireHostAllowlist is true with empty allowlists")
	}
	srv := &Server{
		allowedPorts:         []int{443},
		requireHostAllowlist: true,
	}
	if srv.allowTarget("example.com", 443, false) {
		t.Fatal("expected allowTarget to fail closed when requireHostAllowlist is true with empty allowlists")
	}
}
