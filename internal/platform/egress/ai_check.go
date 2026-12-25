package egress

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

var ErrPrivateEndpointNotAllowed = errors.New("egress: private endpoint requires explicit confirmation")

type AICheckEndpoint struct {
	Scheme                 string
	Host                   string
	Port                   string
	Path                   string
	IsLiteralIP            bool
	IsLoopback             bool
	IsRFC1918              bool
	RequiresPrivateConsent bool
}

func (e AICheckEndpoint) Authority() string {
	return joinHostPort(e.Host, e.Port)
}

func (e AICheckEndpoint) URL() string {
	return e.Scheme + "://" + e.Authority() + e.Path
}

func (e AICheckEndpoint) CanonicalURL() string {
	isDefaultPort := (e.Scheme == "https" && e.Port == "443") || (e.Scheme == "http" && e.Port == "80")
	if isDefaultPort {
		host := e.Host
		if strings.Contains(host, ":") {
			host = "[" + host + "]"
		}
		return e.Scheme + "://" + host + e.Path
	}
	return e.URL()
}

func isRFC1918IPv4(addr netip.Addr) bool {
	if !addr.Is4() {
		return false
	}
	for _, p := range rfc1918Prefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func rewriteLocalhostURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return trimmed
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host != "localhost" {
		return trimmed
	}
	cloned := *u
	if port := u.Port(); port != "" {
		cloned.Host = "127.0.0.1:" + port
	} else {
		cloned.Host = "127.0.0.1"
	}
	return cloned.String()
}

func ParseAICheckEndpoint(raw string) (AICheckEndpoint, error) {
	rewritten := rewriteLocalhostURL(raw)
	u, base, err := parseServiceURL(rewritten)
	if err != nil {
		return AICheckEndpoint{}, Errorf(ErrorCodeEgressDenied, "%v", err)
	}
	host := strings.ToLower(strings.TrimSuffix(base.Host, "."))
	if host == "" {
		return AICheckEndpoint{}, Errorf(ErrorCodeEgressDenied, "host is not valid")
	}

	ep := AICheckEndpoint{
		Scheme: u.Scheme,
		Host:   host,
		Port:   base.Port,
		Path:   base.Path,
	}

	if addr, parseErr := netip.ParseAddr(host); parseErr == nil {
		if addr.Zone() != "" {
			return AICheckEndpoint{}, Errorf(ErrorCodeEgressDenied, "IPv6 zone identifier is not allowed")
		}
		addr = addr.Unmap()
		ip := net.IP(addr.AsSlice())
		ep.Host = addr.String()
		ep.IsLiteralIP = true

		if addr.IsLoopback() {
			ep.IsLoopback = true
			ep.RequiresPrivateConsent = true
			return ep, nil
		}
		if err := rejectCommonBlockedIP(ip, true); err != nil {
			return AICheckEndpoint{}, Errorf(ErrorCodeEgressDenied, "%v", err)
		}
		if isRFC1918IPv4(addr) {
			ep.IsRFC1918 = true
			ep.RequiresPrivateConsent = true
			return ep, nil
		}
		if ipIsPrivate(ip) {
			return AICheckEndpoint{}, Errorf(ErrorCodeEgressDenied, "address %s is not allowed", ep.Host)
		}
		if u.Scheme != "https" {
			return AICheckEndpoint{}, Errorf(ErrorCodeEgressDenied, "public address must use https")
		}
		return ep, nil
	}

	if err := rejectLoopbackLookalike(host); err != nil {
		return AICheckEndpoint{}, Errorf(ErrorCodeEgressDenied, "%v", err)
	}
	if u.Scheme != "https" {
		return AICheckEndpoint{}, Errorf(ErrorCodeEgressDenied, "hostname must use https")
	}
	return ep, nil
}

type aiCheckTransport struct {
	ep           AICheckEndpoint
	pinned       string
	allowPrivate bool
	resolver     Resolver
	next         http.RoundTripper
}

func (t *aiCheckTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil {
		return nil, Errorf(ErrorCodeEgressDenied, "destination URL is required")
	}
	if req.URL.Scheme != t.ep.Scheme {
		return nil, Errorf(ErrorCodeEgressDenied, "scheme %q does not match endpoint", req.URL.Scheme)
	}
	if req.URL.User != nil {
		return nil, Errorf(ErrorCodeEgressDenied, "credentials in destination URL are not allowed")
	}
	reqPort, err := servicePort(req.URL)
	if err != nil {
		return nil, Errorf(ErrorCodeEgressDenied, "destination port is not valid")
	}
	reqHost := strings.ToLower(strings.TrimSuffix(req.URL.Hostname(), "."))
	if reqHost == "localhost" {
		reqHost = "127.0.0.1"
	}
	if joinHostPort(reqHost, reqPort) != t.pinned {
		return nil, Errorf(ErrorCodeEgressDenied, "check client dials only its configured endpoint")
	}
	dest, err := resolveAICheckDestination(req.Context(), t.ep, t.allowPrivate, t.resolver)
	if err != nil {
		return nil, err
	}
	return t.next.RoundTrip(req.WithContext(withDestination(req.Context(), dest)))
}

func (t *aiCheckTransport) CloseIdleConnections() {
	if closer, ok := t.next.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

func resolveAICheckDestination(ctx context.Context, ep AICheckEndpoint, allowPrivate bool, resolver Resolver) (Destination, error) {
	if ep.IsLiteralIP {
		addr, err := netip.ParseAddr(ep.Host)
		if err != nil {
			return Destination{}, Errorf(ErrorCodeEgressDenied, "invalid literal IP %q", ep.Host)
		}
		addr = addr.Unmap()
		ip := net.IP(addr.AsSlice())
		if err := validateAICheckIP(ip, allowPrivate); err != nil {
			return Destination{}, err
		}
		return Destination{Host: ep.Host, IP: ip}, nil
	}
	ips, err := resolver.LookupIP(ctx, ep.Host)
	if err != nil {
		return Destination{}, err
	}
	if len(ips) == 0 {
		return Destination{}, Errorf(ErrorCodeEgressDenied, "no addresses for %q", ep.Host)
	}
	var chosen net.IP
	for _, rawIP := range ips {
		addr, ok := netip.AddrFromSlice(rawIP)
		if !ok {
			return Destination{}, Errorf(ErrorCodeEgressDenied, "invalid resolved IP for %q", ep.Host)
		}
		canonical := net.IP(addr.Unmap().AsSlice())
		if err := validateAICheckIP(canonical, allowPrivate); err != nil {
			return Destination{}, err
		}
		if chosen == nil {
			chosen = canonical
		}
	}
	return Destination{Host: ep.Host, IP: chosen}, nil
}

func validateAICheckIP(ip net.IP, allowPrivate bool) error {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return Errorf(ErrorCodeEgressDenied, "invalid destination IP")
	}
	addr = addr.Unmap()
	canonical := net.IP(addr.AsSlice())
	if addr.IsLoopback() {
		if !allowPrivate {
			return ErrPrivateEndpointNotAllowed
		}
		return nil
	}
	if err := rejectCommonBlockedIP(canonical, true); err != nil {
		return Errorf(ErrorCodeEgressDenied, "%v", err)
	}
	if isRFC1918IPv4(addr) {
		if !allowPrivate {
			return ErrPrivateEndpointNotAllowed
		}
		return nil
	}
	if ipIsPrivate(canonical) {
		return Errorf(ErrorCodeEgressDenied, "address %s is not allowed", addr.String())
	}
	return nil
}

func NewAICheckClient(ep AICheckEndpoint, allowPrivate bool, resolver Resolver) (*http.Client, error) {
	return NewAICheckClientWithTLS(ep, allowPrivate, resolver, nil)
}

func NewAICheckClientWithTLS(ep AICheckEndpoint, allowPrivate bool, resolver Resolver, rootCAs *x509.CertPool) (*http.Client, error) {
	if ep.Scheme != "http" && ep.Scheme != "https" {
		return nil, Errorf(ErrorCodeEgressDenied, "scheme must be http or https")
	}
	if ep.Host == "" {
		return nil, Errorf(ErrorCodeEgressDenied, "host is required")
	}
	portNum, err := strconv.Atoi(ep.Port)
	if err != nil || portNum < 1 || portNum > 65535 || strconv.Itoa(portNum) != ep.Port {
		return nil, Errorf(ErrorCodeEgressDenied, "port must be between 1 and 65535")
	}
	if ep.RequiresPrivateConsent && !allowPrivate {
		return nil, ErrPrivateEndpointNotAllowed
	}
	if resolver == nil {
		resolver = systemResolver{}
	}
	pinned := ep.Authority()
	dialer := &net.Dialer{}
	inner := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			if !strings.EqualFold(address, pinned) {
				return nil, Errorf(ErrorCodeEgressDenied, "check client dials only its configured endpoint")
			}
			dest, ok := destinationFromContext(ctx)
			if !ok {
				var dialErr error
				dest, dialErr = resolveAICheckDestination(ctx, ep, allowPrivate, resolver)
				if dialErr != nil {
					return nil, dialErr
				}
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(dest.IP.String(), ep.Port))
		},
	}
	if ep.Scheme == "https" || rootCAs != nil {
		inner.TLSClientConfig = &tls.Config{
			RootCAs:            rootCAs,
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: false,
		}
	}
	return &http.Client{
		Transport: &aiCheckTransport{
			ep:           ep,
			pinned:       pinned,
			allowPrivate: allowPrivate,
			resolver:     resolver,
			next:         inner,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}, nil
}
