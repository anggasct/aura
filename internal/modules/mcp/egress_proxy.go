package mcp

import (
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
)

const (
	egressProxyDialTimeout     = 15 * time.Second
	egressProxyReadHeaderTime  = 10 * time.Second
	maxEgressProxyForwardBytes = 32 << 20
)

type egressProxy struct {
	listener  net.Listener
	server    *http.Server
	allowed   map[string]struct{}
	resolver  egress.Resolver
	transport http.RoundTripper
	closeMu   sync.Mutex
	closed    bool
}

func parseAllowedEgressHosts(allowedHosts []string) (map[string]struct{}, error) {
	if len(allowedHosts) == 0 {
		return nil, Errorf(ErrConfigInvalid, "at least one allowed egress host is required")
	}
	allowed := make(map[string]struct{}, len(allowedHosts))
	for _, raw := range allowedHosts {
		host := strings.ToLower(strings.TrimSpace(raw))
		if host == "" {
			continue
		}
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = strings.ToLower(h)
		}
		allowed[host] = struct{}{}
	}
	if len(allowed) == 0 {
		return nil, Errorf(ErrConfigInvalid, "at least one allowed egress host is required")
	}
	return allowed, nil
}

func serveEgressProxyOnListener(ln net.Listener, allowedHosts []string, resolver egress.Resolver) (*egressProxy, error) {
	if ln == nil {
		return nil, Errorf(ErrConfigInvalid, "listener must not be nil")
	}
	allowed, err := parseAllowedEgressHosts(allowedHosts)
	if err != nil {
		return nil, err
	}
	transport := egress.NewClient(resolver).Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	p := &egressProxy{
		listener:  ln,
		allowed:   allowed,
		resolver:  resolver,
		transport: transport,
	}
	p.server = &http.Server{
		Handler:           p,
		ReadHeaderTimeout: egressProxyReadHeaderTime,
	}
	go func() {
		_ = p.server.Serve(ln)
	}()
	return p, nil
}

func (p *egressProxy) URL() string {
	if p == nil || p.listener == nil {
		return ""
	}
	return "http://" + p.listener.Addr().String()
}

func (p *egressProxy) Close() error {
	if p == nil {
		return nil
	}
	p.closeMu.Lock()
	if p.closed {
		p.closeMu.Unlock()
		return nil
	}
	p.closed = true
	p.closeMu.Unlock()
	if p.server != nil {
		_ = p.server.Close()
	}
	if p.listener != nil {
		return p.listener.Close()
	}
	return nil
}

func (p *egressProxy) hostAllowed(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if splitHost, _, err := net.SplitHostPort(h); err == nil {
		h = strings.ToLower(splitHost)
	}
	_, ok := p.allowed[h]
	return ok
}

func (p *egressProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		p.handleConnect(w, r)
		return
	}
	p.handleHTTPForward(w, r)
}

func (p *egressProxy) handleConnect(w http.ResponseWriter, r *http.Request) {
	targetHost, port, err := net.SplitHostPort(r.Host)
	if err != nil || targetHost == "" || port == "" {
		http.Error(w, "invalid target host", http.StatusBadRequest)
		return
	}
	if !p.hostAllowed(targetHost) {
		http.Error(w, "egress host not allowlisted", http.StatusForbidden)
		return
	}
	validated, err := egress.Validate(r.Context(), "https://"+net.JoinHostPort(targetHost, port), p.resolver)
	if err != nil {
		http.Error(w, "egress denied", http.StatusForbidden)
		return
	}
	dialer := &net.Dialer{Timeout: egressProxyDialTimeout}
	upstream, dialErr := dialer.DialContext(r.Context(), "tcp", net.JoinHostPort(validated.IP.String(), port))
	if dialErr != nil || upstream == nil {
		http.Error(w, "upstream dial failed", http.StatusBadGateway)
		return
	}
	defer func() { _ = upstream.Close() }()

	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "hijacking unsupported", http.StatusInternalServerError)
		return
	}
	clientConn, buf, err := hj.Hijack()
	if err != nil {
		return
	}
	defer func() { _ = clientConn.Close() }()
	if _, err := clientConn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n")); err != nil {
		return
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(upstream, buf)
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(clientConn, upstream)
	}()
	wg.Wait()
}

func (p *egressProxy) handleHTTPForward(w http.ResponseWriter, r *http.Request) {
	if r.URL == nil || !p.hostAllowed(r.URL.Hostname()) {
		http.Error(w, "egress host not allowlisted", http.StatusForbidden)
		return
	}
	dest, err := egress.Validate(r.Context(), r.URL.String(), p.resolver)
	if err != nil {
		http.Error(w, "egress denied", http.StatusForbidden)
		return
	}
	target := *r.URL
	target.Host = dest.Host
	outReq := r.Clone(r.Context())
	outReq.URL = &target
	outReq.RequestURI = ""
	outReq.Header.Del("Proxy-Connection")
	outReq.Header.Del("Proxy-Authorization")
	resp, err := p.transport.RoundTrip(outReq)
	if err != nil {
		http.Error(w, "upstream request failed", http.StatusBadGateway)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	for k, vals := range resp.Header {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, maxEgressProxyForwardBytes))
}
