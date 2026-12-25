package egress

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

var (
	rfc1918Prefixes = []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("192.168.0.0/16"),
	}
	ulaPrefix = netip.MustParsePrefix("fc00::/7")
)

func IsUnixBaseURL(raw string) bool {
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "unix"
}

func UnixSocketPath(raw string) (string, bool) {
	if raw == "" {
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "unix" || u.Host != "" || u.Path == "" {
		return "", false
	}
	return u.Path, true
}

func IsLocalBaseURL(raw string) bool {
	if IsLoopbackBaseURL(raw) || IsUnixBaseURL(raw) {
		return true
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	ip := net.ParseIP(strings.TrimSuffix(u.Hostname(), "."))
	return ip != nil && IsAllowedLocalIP(ip, true)
}

func IsAllowedLocalIP(ip net.IP, allowLAN bool) bool {
	if len(ip) == 0 {
		return false
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	addr = addr.Unmap()
	if addr.IsLoopback() {
		return true
	}
	if !allowLAN {
		return false
	}
	return isRFC1918OrULA(addr)
}

func isRFC1918OrULA(addr netip.Addr) bool {
	if addr.Is4() {
		for _, p := range rfc1918Prefixes {
			if p.Contains(addr) {
				return true
			}
		}
		return false
	}
	return ulaPrefix.Contains(addr)
}

func isLocalLANHostname(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if h == "" {
		return false
	}
	if !strings.Contains(h, ".") {
		return true
	}
	for _, suffix := range []string{".local", ".lan", ".home.arpa", ".internal"} {
		if strings.HasSuffix(h, suffix) {
			return true
		}
	}
	return false
}

func ValidateUnixSocketPermissions(path string) error {
	if !filepath.IsAbs(path) {
		return errors.New("unix socket path must be absolute")
	}
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("unix socket stat failed: %w", err)
	}
	perm := info.Mode().Perm()
	if perm != 0o600 && perm != 0o660 {
		return fmt.Errorf("unix socket permissions %04o must be 0600 or 0660", perm)
	}
	return nil
}

func ValidateLocalBaseURL(raw string, allowLAN bool) error {
	if strings.TrimSpace(raw) == "" {
		return errors.New("base_url is required for local egress_zone")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("is not a valid URL")
	}
	if u.User != nil {
		return errors.New("user info is not allowed")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return errors.New("query and fragment are not allowed")
	}
	if u.Scheme == "unix" {
		if u.Host != "" {
			return errors.New("unix socket URL must not include a host")
		}
		if !filepath.IsAbs(u.Path) {
			return errors.New("unix socket path must be absolute")
		}
		if info, statErr := os.Stat(u.Path); statErr == nil {
			perm := info.Mode().Perm()
			if perm != 0o600 && perm != 0o660 {
				return fmt.Errorf("unix socket permissions %04o must be 0600 or 0660", perm)
			}
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return fmt.Errorf("unix socket stat failed: %w", statErr)
		}
		return nil
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("scheme must be http, https, or unix for local egress_zone")
	}
	if u.Host == "" {
		return errors.New("missing host")
	}
	if isLoopbackURL(u) {
		return nil
	}
	host := strings.TrimSuffix(u.Hostname(), ".")
	if ip := net.ParseIP(host); ip != nil {
		if !IsAllowedLocalIP(ip, true) {
			return fmt.Errorf("public or non-local address %s is not allowed under egress_zone local", host)
		}
		if !allowLAN && u.Scheme != "https" {
			return errors.New("allow_lan_local_http is required for RFC1918/ULA local endpoints")
		}
		return nil
	}
	if !allowLAN {
		return fmt.Errorf("non-loopback host %q is not allowed under egress_zone local", host)
	}
	if !isLocalLANHostname(host) {
		return fmt.Errorf("public host %q is not allowed under egress_zone local", host)
	}
	return nil
}

func NewLocalDialContext(allowLAN bool, resolver Resolver) func(ctx context.Context, network, address string) (net.Conn, error) {
	if resolver == nil {
		resolver = systemResolver{}
	}
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, portStr, err := net.SplitHostPort(address)
		if err != nil {
			return nil, Errorf(ErrorCodeEgressDenied, "invalid dial address %q: %v", address, err)
		}
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 1 || port > 65535 {
			return nil, Errorf(ErrorCodeEgressDenied, "invalid port %q", portStr)
		}
		var ips []net.IP
		if ip := net.ParseIP(host); ip != nil {
			if !IsAllowedLocalIP(ip, allowLAN) {
				return nil, Errorf(ErrorCodeEgressDenied, "local egress_zone blocked non-local IP %s", ip)
			}
			ips = []net.IP{ip}
		} else {
			resolved, lookupErr := resolver.LookupIP(ctx, strings.TrimSuffix(host, "."))
			if lookupErr != nil {
				return nil, Errorf(ErrorCodeEgressDenied, "cannot resolve local host %q: %v", host, lookupErr)
			}
			if len(resolved) == 0 {
				return nil, Errorf(ErrorCodeEgressDenied, "no addresses for local host %q", host)
			}
			for _, ip := range resolved {
				if !IsAllowedLocalIP(ip, allowLAN) {
					return nil, Errorf(ErrorCodeEgressDenied, "local egress_zone blocked DNS resolution of %q to non-local IP %s", host, ip)
				}
			}
			ips = resolved
		}

		dialer := &net.Dialer{Timeout: 10 * time.Second}
		var lastErr error
		for _, ip := range ips {
			conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), portStr))
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
		}
		return nil, lastErr
	}
}

func NewUnixDialContext(socketPath string) func(ctx context.Context, network, address string) (net.Conn, error) {
	return func(ctx context.Context, _, _ string) (net.Conn, error) {
		if err := ValidateUnixSocketPermissions(socketPath); err != nil {
			return nil, Errorf(ErrorCodeEgressDenied, "%v", err)
		}
		dialer := &net.Dialer{Timeout: 10 * time.Second}
		return dialer.DialContext(ctx, "unix", socketPath)
	}
}
