package desktop

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
)

const (
	socks5Version        = 0x05
	socks5AuthNone       = 0x00
	socks5AuthNoAccept   = 0xff
	socks5CmdConnect     = 0x01
	socks5AtypIPv4       = 0x01
	socks5AtypDomain     = 0x03
	socks5AtypIPv6       = 0x04
	socks5RepSucceeded   = 0x00
	socks5RepNotAllowed  = 0x02
	socks5RepNetUnreach  = 0x03
	socks5RepCmdNotSupp  = 0x07
	socks5RepAddrNotSupp = 0x08
	socks5HandshakeTTL   = 5 * time.Second
	socks5DialTTL        = 15 * time.Second
)

type SOCKS5Mediator struct {
	resolver     egress.Resolver
	allowedPorts []int
	allowedHosts []string

	mu     sync.Mutex
	closed bool
	ln     net.Listener
	wg     sync.WaitGroup
}

func NewSOCKS5Mediator(resolver egress.Resolver, allowedPorts []int, allowedHosts []string) *SOCKS5Mediator {
	hosts := make([]string, 0, len(allowedHosts))
	for _, h := range allowedHosts {
		if trimmed := strings.ToLower(strings.TrimSpace(h)); trimmed != "" {
			hosts = append(hosts, trimmed)
		}
	}
	return &SOCKS5Mediator{
		resolver:     resolver,
		allowedPorts: slices.Clone(allowedPorts),
		allowedHosts: hosts,
	}
}

func (m *SOCKS5Mediator) Serve(ctx context.Context, ln net.Listener) error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return net.ErrClosed
	}
	m.ln = ln
	m.mu.Unlock()

	stop := context.AfterFunc(ctx, func() {
		_ = ln.Close()
	})
	defer stop()

	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				m.wg.Wait()
				return nil
			}
			m.wg.Wait()
			return err
		}
		m.wg.Add(1)
		go func(c net.Conn) {
			defer m.wg.Done()
			m.handleConn(ctx, c)
		}(conn)
	}
}

func (m *SOCKS5Mediator) Close() error {
	m.mu.Lock()
	m.closed = true
	ln := m.ln
	m.mu.Unlock()
	var err error
	if ln != nil {
		err = ln.Close()
	}
	m.wg.Wait()
	return err
}

func (m *SOCKS5Mediator) handleConn(ctx context.Context, conn net.Conn) {
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(socks5HandshakeTTL))

	var hdr [2]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil || hdr[0] != socks5Version {
		return
	}
	methods := make([]byte, int(hdr[1]))
	if _, err := io.ReadFull(conn, methods); err != nil {
		return
	}
	if !slices.Contains(methods, socks5AuthNone) {
		_, _ = conn.Write([]byte{socks5Version, socks5AuthNoAccept})
		return
	}
	if _, err := conn.Write([]byte{socks5Version, socks5AuthNone}); err != nil {
		return
	}

	var reqHdr [4]byte
	if _, err := io.ReadFull(conn, reqHdr[:]); err != nil || reqHdr[0] != socks5Version {
		return
	}
	if reqHdr[1] != socks5CmdConnect {
		writeSOCKS5Reply(conn, socks5RepCmdNotSupp)
		return
	}

	host, err := readSOCKS5Host(conn, reqHdr[3])
	if err != nil {
		writeSOCKS5Reply(conn, socks5RepAddrNotSupp)
		return
	}
	var portBuf [2]byte
	if _, err := io.ReadFull(conn, portBuf[:]); err != nil {
		return
	}
	port := int(binary.BigEndian.Uint16(portBuf[:]))

	if !m.portAllowed(port) || !m.hostAllowed(host) {
		writeSOCKS5Reply(conn, socks5RepNotAllowed)
		return
	}

	dialCtx, cancel := context.WithTimeout(ctx, socks5DialTTL)
	defer cancel()

	if _, err := egress.ResolveAndValidateHost(dialCtx, host, m.resolver); err != nil {
		writeSOCKS5Reply(conn, socks5RepNotAllowed)
		return
	}
	upstream, _, err := egress.DialPinned(dialCtx, "tcp", host, port, m.resolver, socks5DialTTL)
	if err != nil {
		writeSOCKS5Reply(conn, socks5RepNetUnreach)
		return
	}
	defer func() { _ = upstream.Close() }()

	_ = conn.SetDeadline(time.Time{})
	writeSOCKS5Reply(conn, socks5RepSucceeded)

	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(upstream, conn)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(conn, upstream)
		done <- struct{}{}
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

func (m *SOCKS5Mediator) portAllowed(port int) bool {
	return slices.Contains(m.allowedPorts, port)
}

func (m *SOCKS5Mediator) hostAllowed(host string) bool {
	if len(m.allowedHosts) == 0 {
		return true
	}
	lower := strings.ToLower(strings.TrimSpace(host))
	return slices.Contains(m.allowedHosts, lower)
}

func readSOCKS5Host(r io.Reader, atyp byte) (string, error) {
	switch atyp {
	case socks5AtypIPv4:
		var ip [4]byte
		if _, err := io.ReadFull(r, ip[:]); err != nil {
			return "", err
		}
		return net.IP(ip[:]).String(), nil
	case socks5AtypIPv6:
		var ip [16]byte
		if _, err := io.ReadFull(r, ip[:]); err != nil {
			return "", err
		}
		return net.IP(ip[:]).String(), nil
	case socks5AtypDomain:
		var ln [1]byte
		if _, err := io.ReadFull(r, ln[:]); err != nil {
			return "", err
		}
		buf := make([]byte, int(ln[0]))
		if _, err := io.ReadFull(r, buf); err != nil {
			return "", err
		}
		return string(buf), nil
	default:
		return "", Errorf(ErrorCodePolicyDenied, "unsupported socks5 address type")
	}
}

func writeSOCKS5Reply(conn net.Conn, rep byte) {
	_, _ = conn.Write([]byte{socks5Version, rep, 0x00, socks5AtypIPv4, 0, 0, 0, 0, 0, 0})
}
