package egress

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeEgressDenied ErrorCode = "egress_denied"
)

func Errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

type Resolver interface {
	LookupIP(ctx context.Context, host string) ([]net.IP, error)
}

type systemResolver struct{}

func (systemResolver) LookupIP(ctx context.Context, host string) ([]net.IP, error) {
	return net.DefaultResolver.LookupIP(ctx, "ip", host)
}

var cloudMetadataIPs = []net.IP{
	net.ParseIP("169.254.169.254"),
	net.ParseIP("169.254.169.253"),
	net.ParseIP("fd00:ec2::254"),
}

var specialPurposePrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.31.196.0/24"),
	netip.MustParsePrefix("192.52.193.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("192.175.48.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("::/96"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("100:0:0:1::/64"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("2620:4f:8000::/48"),
	netip.MustParsePrefix("5f00::/16"),
	netip.MustParsePrefix("fec0::/10"),
}

func isSpecialPurpose(ip net.IP) bool {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	addr = addr.Unmap()
	return slices.ContainsFunc(specialPurposePrefixes, func(prefix netip.Prefix) bool { return prefix.Contains(addr) })
}

type Destination struct {
	Host string
	IP   net.IP
}

type destinationContextKey struct{}

func withDestination(ctx context.Context, destination Destination) context.Context {
	return context.WithValue(ctx, destinationContextKey{}, destination)
}

func destinationFromContext(ctx context.Context) (Destination, bool) {
	destination, ok := ctx.Value(destinationContextKey{}).(Destination)
	return destination, ok
}

func ValidateDestinationShape(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return Errorf(ErrorCodeEgressDenied, "invalid destination %q", raw)
	}
	if u.Scheme != "https" {
		return Errorf(ErrorCodeEgressDenied, "scheme %q is not allowed: https is required", u.Scheme)
	}
	if u.Host == "" {
		return Errorf(ErrorCodeEgressDenied, "destination has no host")
	}
	if strings.TrimSpace(u.Hostname()) == "" {
		return Errorf(ErrorCodeEgressDenied, "destination has no hostname")
	}
	if u.User != nil {
		return Errorf(ErrorCodeEgressDenied, "credentials in the destination URL are not allowed")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return Errorf(ErrorCodeEgressDenied, "query and fragment are not allowed in the destination URL")
	}
	return nil
}

func Validate(ctx context.Context, raw string, resolver Resolver) (Destination, error) {
	if resolver == nil {
		resolver = systemResolver{}
	}
	if err := ValidateDestinationShape(raw); err != nil {
		return Destination{}, err
	}
	u, err := url.Parse(raw)
	if err != nil {
		return Destination{}, Errorf(ErrorCodeEgressDenied, "invalid destination %q", raw)
	}
	host := u.Hostname()

	ip := net.ParseIP(host)
	if ip != nil {
		if err := rejectIP(ip); err != nil {
			return Destination{}, Errorf(ErrorCodeEgressDenied, "%v", err)
		}
		return Destination{Host: host, IP: ip}, nil
	}
	ips, err := resolver.LookupIP(ctx, host)
	if err != nil {
		return Destination{}, Errorf(ErrorCodeEgressDenied, "cannot resolve %q: %v", host, err)
	}
	if len(ips) == 0 {
		return Destination{}, Errorf(ErrorCodeEgressDenied, "no addresses for %q", host)
	}
	for _, ip := range ips {
		if err := rejectIP(ip); err != nil {
			return Destination{}, Errorf(ErrorCodeEgressDenied, "%q resolves to a rejected address: %v", host, err)
		}
	}
	return Destination{Host: host, IP: ips[0]}, nil
}

func ValidateLiteralDestination(raw string) error {
	if err := ValidateDestinationShape(raw); err != nil {
		return err
	}
	u, err := url.Parse(raw)
	if err != nil {
		return Errorf(ErrorCodeEgressDenied, "invalid destination %q", raw)
	}
	ip := net.ParseIP(u.Hostname())
	if ip == nil {
		return Errorf(ErrorCodeEgressDenied, "destination host is not a literal address")
	}
	if err := rejectIP(ip); err != nil {
		return Errorf(ErrorCodeEgressDenied, "%v", err)
	}
	return nil
}

func rejectIP(ip net.IP) error {
	if err := rejectCommonBlockedIP(ip, false); err != nil {
		return err
	}
	if ipIsPrivate(ip) {
		return fmt.Errorf("private address %s", ip)
	}
	return nil
}

func ValidateIP(ip net.IP) error {
	if len(ip) == 0 {
		return Errorf(ErrorCodeEgressDenied, "empty IP address")
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return Errorf(ErrorCodeEgressDenied, "invalid IP address")
	}
	canonical := net.IP(addr.Unmap().AsSlice())
	if err := rejectIP(canonical); err != nil {
		return Errorf(ErrorCodeEgressDenied, "%v", err)
	}
	return nil
}

func ResolveAndValidateHost(ctx context.Context, host string, resolver Resolver) ([]net.IP, error) {
	if resolver == nil {
		resolver = systemResolver{}
	}
	trimmed := strings.TrimSpace(host)
	if trimmed == "" || trimmed != host {
		return nil, Errorf(ErrorCodeEgressDenied, "invalid empty or whitespace host")
	}
	if strings.ContainsAny(trimmed, "[]%") {
		return nil, Errorf(ErrorCodeEgressDenied, "invalid host %q", host)
	}
	if addr, err := netip.ParseAddr(trimmed); err == nil {
		if addr.Zone() != "" {
			return nil, Errorf(ErrorCodeEgressDenied, "IPv6 zone identifier is not allowed")
		}
		canonical := net.IP(addr.Unmap().AsSlice())
		if err := ValidateIP(canonical); err != nil {
			return nil, err
		}
		return []net.IP{canonical}, nil
	}
	lookupHost := strings.TrimSuffix(trimmed, ".")
	if lookupHost == "" {
		return nil, Errorf(ErrorCodeEgressDenied, "invalid host %q", host)
	}
	ips, err := resolver.LookupIP(ctx, lookupHost)
	if err != nil {
		return nil, Errorf(ErrorCodeEgressDenied, "cannot resolve %q: %v", lookupHost, err)
	}
	if len(ips) == 0 {
		return nil, Errorf(ErrorCodeEgressDenied, "no addresses for %q", lookupHost)
	}
	validated := make([]net.IP, 0, len(ips))
	for _, rawIP := range ips {
		addr, ok := netip.AddrFromSlice(rawIP)
		if !ok {
			return nil, Errorf(ErrorCodeEgressDenied, "%q resolved to an invalid address", lookupHost)
		}
		canonical := net.IP(addr.Unmap().AsSlice())
		if err := ValidateIP(canonical); err != nil {
			return nil, Errorf(ErrorCodeEgressDenied, "%q resolves to a rejected address: %v", lookupHost, err)
		}
		validated = append(validated, canonical)
	}
	return validated, nil
}

const (
	defaultPinnedDialBudget = 10 * time.Second
	minPerIPDialTimeout     = 2 * time.Second
)

func DialPinned(ctx context.Context, network, host string, port int, resolver Resolver, totalBudget time.Duration) (net.Conn, net.IP, error) {
	if port < 1 || port > 65535 {
		return nil, nil, Errorf(ErrorCodeEgressDenied, "invalid port %d", port)
	}
	if totalBudget <= 0 {
		totalBudget = defaultPinnedDialBudget
	}
	budgetCtx, cancel := context.WithTimeout(ctx, totalBudget)
	defer cancel()
	ips, err := ResolveAndValidateHost(budgetCtx, host, resolver)
	if err != nil {
		return nil, nil, err
	}
	deadline, hasDeadline := budgetCtx.Deadline()
	portStr := strconv.Itoa(port)
	var lastErr error
	for i, ip := range ips {
		if err := budgetCtx.Err(); err != nil {
			if lastErr != nil {
				return nil, nil, lastErr
			}
			return nil, nil, err
		}
		attemptCtx := budgetCtx
		var attemptCancel context.CancelFunc
		if hasDeadline {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				if lastErr != nil {
					return nil, nil, lastErr
				}
				return nil, nil, context.DeadlineExceeded
			}
			left := len(ips) - i
			perAttempt := remaining
			if left > 1 {
				share := max(remaining/time.Duration(left), minPerIPDialTimeout)
				perAttempt = min(remaining, share)
			}
			attemptCtx, attemptCancel = context.WithTimeout(budgetCtx, perAttempt)
		}
		dialer := &net.Dialer{}
		conn, dialErr := dialer.DialContext(attemptCtx, network, net.JoinHostPort(ip.String(), portStr))
		if attemptCancel != nil {
			attemptCancel()
		}
		if dialErr == nil {
			return conn, ip, nil
		}
		lastErr = dialErr
	}
	return nil, nil, lastErr
}

func rejectPrivateServiceIP(ip net.IP, allowLoopback bool) error {
	return rejectCommonBlockedIP(ip, allowLoopback)
}

func rejectCommonBlockedIP(ip net.IP, allowLoopback bool) error {
	if addr, ok := netip.AddrFromSlice(ip); ok {
		ip = net.IP(addr.Unmap().AsSlice())
	}
	for _, blocked := range cloudMetadataIPs {
		if ip.Equal(blocked) {
			return fmt.Errorf("cloud metadata address %s", ip)
		}
	}
	switch {
	case !allowLoopback && ip.IsLoopback():
		return fmt.Errorf("loopback address %s", ip)
	case ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast():
		return fmt.Errorf("link-local address %s", ip)
	case ip.IsUnspecified():
		return fmt.Errorf("unspecified address %s", ip)
	case ip.IsMulticast():
		return fmt.Errorf("multicast address %s", ip)
	case isSpecialPurpose(ip):
		return fmt.Errorf("special-purpose address %s", ip)
	}
	return nil
}

func ipIsPrivate(ip net.IP) bool {
	if ip4 := ip.To4(); ip4 != nil {
		return ip4.IsPrivate()
	}
	return ip.IsPrivate()
}

type PinnedDialer struct {
	Resolver Resolver
}

func (d PinnedDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	dest, ok := destinationFromContext(ctx)
	if !ok {
		dest, err = Validate(ctx, "https://"+host, d.Resolver)
		if err != nil {
			return nil, err
		}
	}
	dialer := &net.Dialer{}
	return dialer.DialContext(ctx, network, net.JoinHostPort(dest.IP.String(), port))
}

type validatingTransport struct {
	resolver Resolver
	next     http.RoundTripper
	target   func(*url.URL) string
}

func fullTarget(target *url.URL) string {
	return target.String()
}

func originTarget(target *url.URL) string {
	origin := *target
	origin.RawQuery = ""
	origin.ForceQuery = false
	return origin.String()
}

func (t *validatingTransport) destination(target *url.URL) string {
	if t.target == nil {
		return fullTarget(target)
	}
	return t.target(target)
}

func (t *validatingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	destination, err := Validate(req.Context(), t.destination(req.URL), t.resolver)
	if err != nil {
		return nil, err
	}
	return t.next.RoundTrip(req.WithContext(withDestination(req.Context(), destination)))
}

func (t *validatingTransport) CloseIdleConnections() {
	if closer, ok := t.next.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

func NewClient(resolver Resolver) *http.Client {
	return newClient(resolver, fullTarget)
}

func NewAPIClient(resolver Resolver) *http.Client {
	return newClient(resolver, originTarget)
}

func NewAPIClientWithTLS(resolver Resolver, rootCAs *x509.CertPool) *http.Client {
	if resolver == nil {
		resolver = systemResolver{}
	}
	inner := &http.Transport{
		Proxy:       nil,
		DialContext: (PinnedDialer{Resolver: resolver}).DialContext,
		TLSClientConfig: &tls.Config{
			RootCAs:            rootCAs,
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: false,
		},
	}
	return &http.Client{
		Transport: &validatingTransport{
			resolver: resolver,
			next:     inner,
			target:   originTarget,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

type allowedHostsTransport struct {
	resolver Resolver
	allowed  map[string]struct{}
	next     http.RoundTripper
}

func (t *allowedHostsTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil {
		return nil, Errorf(ErrorCodeEgressDenied, "destination URL is required")
	}
	if req.URL.Scheme != "https" {
		return nil, Errorf(ErrorCodeEgressDenied, "scheme %q is not allowed: https is required", req.URL.Scheme)
	}
	if req.URL.User != nil {
		return nil, Errorf(ErrorCodeEgressDenied, "credentials in the destination URL are not allowed")
	}
	host := strings.ToLower(req.URL.Hostname())
	if _, ok := t.allowed[host]; !ok {
		return nil, Errorf(ErrorCodeEgressDenied, "host %q is not in allowed_download_hosts", host)
	}
	destination, err := Validate(req.Context(), originTarget(req.URL), t.resolver)
	if err != nil {
		return nil, err
	}
	return t.next.RoundTrip(req.WithContext(withDestination(req.Context(), destination)))
}

func (t *allowedHostsTransport) CloseIdleConnections() {
	if closer, ok := t.next.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

func NewAllowedHostsClient(resolver Resolver, allowedHosts []string, maxRedirects int) *http.Client {
	if resolver == nil {
		resolver = systemResolver{}
	}
	if maxRedirects <= 0 {
		maxRedirects = 5
	}
	allowed := make(map[string]struct{}, len(allowedHosts))
	for _, h := range allowedHosts {
		trimmed := strings.ToLower(strings.TrimSpace(h))
		if trimmed != "" {
			allowed[trimmed] = struct{}{}
		}
	}
	pinned := &http.Transport{
		Proxy:       nil,
		DialContext: PinnedDialer{Resolver: resolver}.DialContext,
	}
	return &http.Client{
		Transport: &allowedHostsTransport{
			resolver: resolver,
			allowed:  allowed,
			next:     pinned,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return errors.New("too many redirects")
			}
			if req.URL == nil || req.URL.Scheme != "https" {
				return Errorf(ErrorCodeEgressDenied, "redirect scheme must be https")
			}
			if req.URL.User != nil {
				return Errorf(ErrorCodeEgressDenied, "credentials in redirect URL are not allowed")
			}
			host := strings.ToLower(req.URL.Hostname())
			if _, ok := allowed[host]; !ok {
				return Errorf(ErrorCodeEgressDenied, "redirect host %q is not in allowed_download_hosts", host)
			}
			if len(via) > 0 {
				prev := via[len(via)-1].URL
				if prev.Scheme != req.URL.Scheme || !strings.EqualFold(prev.Host, req.URL.Host) {
					req.Header.Del("Authorization")
					req.Header.Del("Cookie")
					req.Header.Del("Proxy-Authorization")
				}
			}
			return nil
		},
	}
}

func newClient(resolver Resolver, target func(*url.URL) string) *http.Client {
	if resolver == nil {
		resolver = systemResolver{}
	}
	pinned := &http.Transport{
		DialContext: PinnedDialer{Resolver: resolver}.DialContext,
	}
	return &http.Client{
		Transport: &validatingTransport{resolver: resolver, next: pinned, target: target},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if _, err := Validate(req.Context(), target(req.URL), resolver); err != nil {
				return err
			}
			if len(via) > 0 {
				prev := via[len(via)-1].URL
				if prev.Scheme != req.URL.Scheme || prev.Host != req.URL.Host {
					return Errorf(ErrorCodeEgressDenied, "cross-origin redirect to %q is not allowed", req.URL.Host)
				}
			}
			if len(via) >= 10 {
				return errors.New("too many redirects")
			}
			return nil
		},
	}
}

func NewLoopbackClient(authority string) (*http.Client, error) {
	host, port, err := net.SplitHostPort(authority)
	if err != nil {
		return nil, Errorf(ErrorCodeEgressDenied, "loopback authority must be 127.0.0.1:<port> or [::1]:<port>")
	}
	number, err := strconv.Atoi(port)
	if (host != "127.0.0.1" && host != "::1") || err != nil || number < 1 || number > 65535 || strconv.Itoa(number) != port {
		return nil, Errorf(ErrorCodeEgressDenied, "loopback authority must be 127.0.0.1:<port> or [::1]:<port>")
	}
	pinned := net.JoinHostPort(host, port)
	dialer := &net.Dialer{}
	transport := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			if address != pinned {
				return nil, Errorf(ErrorCodeEgressDenied, "the loopback client dials only its configured address")
			}
			return dialer.DialContext(ctx, network, pinned)
		},
	}
	return &http.Client{Transport: transport}, nil
}

type privateServiceTransport struct {
	endpoint ServiceEndpoint
	pinned   string
	resolver Resolver
	next     http.RoundTripper
}

func (t *privateServiceTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil {
		return nil, Errorf(ErrorCodeEgressDenied, "destination URL is required")
	}
	if req.URL.Scheme != t.endpoint.Scheme {
		return nil, Errorf(ErrorCodeEgressDenied, "scheme %q does not match configured endpoint", req.URL.Scheme)
	}
	if req.URL.User != nil {
		return nil, Errorf(ErrorCodeEgressDenied, "credentials in the destination URL are not allowed")
	}
	reqPort, err := servicePort(req.URL)
	if err != nil {
		return nil, Errorf(ErrorCodeEgressDenied, "destination port is not valid")
	}
	reqAuthority := joinHostPort(strings.ToLower(req.URL.Hostname()), reqPort)
	if reqAuthority != t.pinned {
		return nil, Errorf(ErrorCodeEgressDenied, "private service client dials only its configured endpoint")
	}
	destination, err := validatePrivateDestination(req.Context(), t.endpoint, t.resolver)
	if err != nil {
		return nil, err
	}
	return t.next.RoundTrip(req.WithContext(withDestination(req.Context(), destination)))
}

func (t *privateServiceTransport) CloseIdleConnections() {
	if closer, ok := t.next.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

func validatePrivateDestination(ctx context.Context, endpoint ServiceEndpoint, resolver Resolver) (Destination, error) {
	host := strings.ToLower(endpoint.Host)
	if addr, err := netip.ParseAddr(host); err == nil {
		ip := net.IP(addr.Unmap().AsSlice())
		if err := validatePrivateResolvedIP(ip, endpoint); err != nil {
			return Destination{}, err
		}
		return Destination{Host: host, IP: ip}, nil
	}
	ips, err := resolver.LookupIP(ctx, host)
	if err != nil {
		return Destination{}, Errorf(ErrorCodeEgressDenied, "cannot resolve %q: %v", host, err)
	}
	if len(ips) == 0 {
		return Destination{}, Errorf(ErrorCodeEgressDenied, "no addresses for %q", host)
	}
	for _, ip := range ips {
		if err := validatePrivateResolvedIP(ip, endpoint); err != nil {
			return Destination{}, err
		}
	}
	return Destination{Host: host, IP: ips[0]}, nil
}

func validatePrivateResolvedIP(ip net.IP, endpoint ServiceEndpoint) error {
	if err := rejectPrivateServiceIP(ip, endpoint.Loopback); err != nil {
		return Errorf(ErrorCodeEgressDenied, "%v", err)
	}
	if endpoint.Scheme == "http" && !endpoint.Loopback && !ipIsPrivate(ip) {
		return Errorf(ErrorCodeEgressDenied, "cleartext http requires a private or loopback address, got %s", ip)
	}
	return nil
}

func NewPrivateServiceClient(endpoint ServiceEndpoint, resolver Resolver) (*http.Client, error) {
	return NewPrivateServiceClientWithTLS(endpoint, resolver, nil)
}

func NewPrivateServiceClientWithTLS(endpoint ServiceEndpoint, resolver Resolver, rootCAs *x509.CertPool) (*http.Client, error) {
	if endpoint.Scheme != "http" && endpoint.Scheme != "https" {
		return nil, Errorf(ErrorCodeEgressDenied, "private service scheme must be http or https")
	}
	if endpoint.Host == "" || strings.ContainsAny(endpoint.Host, "%\\") {
		return nil, Errorf(ErrorCodeEgressDenied, "private service host is required")
	}
	number, err := strconv.Atoi(endpoint.Port)
	if err != nil || number < 1 || number > 65535 || strconv.Itoa(number) != endpoint.Port {
		return nil, Errorf(ErrorCodeEgressDenied, "private service port must be between 1 and 65535")
	}
	endpoint.Host = strings.ToLower(endpoint.Host)
	if endpoint.Loopback {
		if endpoint.Host != serviceLoopbackIPv4 && endpoint.Host != serviceLoopbackIPv6 {
			return nil, Errorf(ErrorCodeEgressDenied, "loopback private service must use 127.0.0.1 or ::1")
		}
		if endpoint.Scheme == "https" && rootCAs == nil {
			return nil, Errorf(ErrorCodeEgressDenied, "loopback https private service requires pinned root CAs")
		}
	} else {
		if err := rejectLoopbackLookalike(endpoint.Host); err != nil {
			return nil, Errorf(ErrorCodeEgressDenied, "%v", err)
		}
		if addr, err := netip.ParseAddr(endpoint.Host); err == nil {
			if err := validatePrivateResolvedIP(net.IP(addr.Unmap().AsSlice()), endpoint); err != nil {
				return nil, err
			}
		}
	}
	if resolver == nil {
		resolver = systemResolver{}
	}
	pinned := endpoint.Authority()
	dialer := &net.Dialer{}
	inner := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			if !strings.EqualFold(address, pinned) {
				return nil, Errorf(ErrorCodeEgressDenied, "private service client dials only its configured endpoint")
			}
			dest, ok := destinationFromContext(ctx)
			if !ok {
				var dialErr error
				dest, dialErr = validatePrivateDestination(ctx, endpoint, resolver)
				if dialErr != nil {
					return nil, dialErr
				}
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(dest.IP.String(), endpoint.Port))
		},
	}
	if endpoint.Scheme == "https" || rootCAs != nil {
		inner.TLSClientConfig = &tls.Config{
			RootCAs:            rootCAs,
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: false,
		}
	}
	return &http.Client{
		Transport: &privateServiceTransport{
			endpoint: endpoint,
			pinned:   pinned,
			resolver: resolver,
			next:     inner,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}, nil
}
