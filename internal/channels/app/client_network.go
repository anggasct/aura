package appchannel

import (
	"net/http"
	"net/netip"
	"strings"

	"github.com/anggasct/aura/internal/platform/appdevice"
)

const relayClientNetworkBucket = "relay"

var forwardingHeaderNames = []string{
	"Forwarded",
	"X-Forwarded-For",
	"X-Real-IP",
	"CF-Connecting-IP",
	"True-Client-IP",
}

type ResolvedClientNetwork struct {
	ClientIP              netip.Addr
	NetworkBucket         string
	ClientIPPrefix        string
	WhereKind             string
	UntrustedProxyHeaders bool
}

func ResolveClientNetwork(r *http.Request, trustedProxies []netip.Prefix, clientIPHeader string) ResolvedClientNetwork {
	if r == nil {
		return unknownClientNetwork()
	}
	remote := strings.TrimSpace(r.RemoteAddr)
	if strings.HasPrefix(remote, "relay-session:") {
		return ResolvedClientNetwork{
			NetworkBucket: relayClientNetworkBucket,
			WhereKind:     appdevice.WebWhereKindOutside,
		}
	}
	peerIP, ok := parseSingleAddrOrPort(remote)
	if !ok || !peerIP.IsValid() || peerIP.IsUnspecified() || peerIP.IsMulticast() {
		return unknownClientNetwork()
	}

	canonicalHeader, headerErr := ValidateClientIPHeader(clientIPHeader)
	hasAnyForwardingHeader := hasForwardingHeaders(r.Header, canonicalHeader)

	if addrInPrefixes(peerIP, trustedProxies) {
		if headerErr != nil || canonicalHeader == "" {
			return ResolvedClientNetwork{
				ClientIP:              peerIP,
				NetworkBucket:         networkBucketForAddr(peerIP),
				ClientIPPrefix:        clientIPPrefixForAddr(peerIP),
				WhereKind:             appdevice.WebWhereKindUnknown,
				UntrustedProxyHeaders: true,
			}
		}
		extracted, extractedOK := extractForwardedClientIP(r.Header, canonicalHeader, trustedProxies)
		if !extractedOK || !extracted.IsValid() || extracted.IsUnspecified() || extracted.IsMulticast() {
			return ResolvedClientNetwork{
				ClientIP:              peerIP,
				NetworkBucket:         networkBucketForAddr(peerIP),
				ClientIPPrefix:        clientIPPrefixForAddr(peerIP),
				WhereKind:             appdevice.WebWhereKindUnknown,
				UntrustedProxyHeaders: true,
			}
		}
		return ResolvedClientNetwork{
			ClientIP:       extracted,
			NetworkBucket:  networkBucketForAddr(extracted),
			ClientIPPrefix: clientIPPrefixForAddr(extracted),
			WhereKind:      whereKindForAddr(extracted),
		}
	}

	whereKind := whereKindForAddr(peerIP)
	if hasAnyForwardingHeader {
		whereKind = appdevice.WebWhereKindUnknown
	}
	return ResolvedClientNetwork{
		ClientIP:              peerIP,
		NetworkBucket:         networkBucketForAddr(peerIP),
		ClientIPPrefix:        clientIPPrefixForAddr(peerIP),
		WhereKind:             whereKind,
		UntrustedProxyHeaders: hasAnyForwardingHeader,
	}
}

func unknownClientNetwork() ResolvedClientNetwork {
	return ResolvedClientNetwork{
		NetworkBucket: appdevice.WebWhereKindUnknown,
		WhereKind:     appdevice.WebWhereKindUnknown,
	}
}

func hasForwardingHeaders(h http.Header, configuredHeader string) bool {
	if h == nil {
		return false
	}
	for _, name := range forwardingHeaderNames {
		if len(h.Values(name)) > 0 {
			return true
		}
	}
	if configuredHeader != "" && len(h.Values(configuredHeader)) > 0 {
		return true
	}
	return false
}

func addrInPrefixes(addr netip.Addr, prefixes []netip.Prefix) bool {
	if !addr.IsValid() || len(prefixes) == 0 {
		return false
	}
	addr = addr.Unmap()
	for _, p := range prefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func parseSingleAddrOrPort(raw string) (netip.Addr, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return netip.Addr{}, false
	}
	if addr, err := netip.ParseAddr(trimmed); err == nil {
		return addr.Unmap(), true
	}
	if ap, err := netip.ParseAddrPort(trimmed); err == nil {
		return ap.Addr().Unmap(), true
	}
	return netip.Addr{}, false
}

func extractForwardedClientIP(h http.Header, canonicalHeader string, trustedProxies []netip.Prefix) (netip.Addr, bool) {
	if h == nil {
		return netip.Addr{}, false
	}
	values := h.Values(canonicalHeader)
	if len(values) == 0 {
		return netip.Addr{}, false
	}

	switch canonicalHeader {
	case "X-Real-IP", "CF-Connecting-IP", "True-Client-IP":
		if len(values) != 1 || strings.Contains(values[0], ",") {
			return netip.Addr{}, false
		}
		addr, ok := parseSingleAddrOrPort(values[0])
		if !ok || !addr.IsValid() || addr.IsUnspecified() || addr.IsMulticast() {
			return netip.Addr{}, false
		}
		return addr, true
	case "X-Forwarded-For":
		var hops []netip.Addr
		for _, v := range values {
			for part := range strings.SplitSeq(v, ",") {
				addr, ok := parseSingleAddrOrPort(part)
				if !ok || !addr.IsValid() || addr.IsUnspecified() || addr.IsMulticast() {
					return netip.Addr{}, false
				}
				hops = append(hops, addr)
			}
		}
		return pickFirstUntrustedRightToLeft(hops, trustedProxies)
	case "Forwarded":
		var hops []netip.Addr
		for _, v := range values {
			for elem := range strings.SplitSeq(v, ",") {
				addr, ok := parseForwardedForParam(elem)
				if !ok || !addr.IsValid() || addr.IsUnspecified() || addr.IsMulticast() {
					return netip.Addr{}, false
				}
				hops = append(hops, addr)
			}
		}
		return pickFirstUntrustedRightToLeft(hops, trustedProxies)
	default:
		return netip.Addr{}, false
	}
}

func parseForwardedForParam(elem string) (netip.Addr, bool) {
	var found bool
	var out netip.Addr
	for param := range strings.SplitSeq(elem, ";") {
		kv := strings.TrimSpace(param)
		if kv == "" {
			continue
		}
		eqIdx := strings.IndexByte(kv, '=')
		if eqIdx <= 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(kv[:eqIdx]))
		if key != "for" {
			continue
		}
		if found {
			return netip.Addr{}, false
		}
		val := strings.TrimSpace(kv[eqIdx+1:])
		if len(val) >= 2 && val[0] == '"' && val[len(val)-1] == '"' {
			val = val[1 : len(val)-1]
		}
		addr, ok := parseSingleAddrOrPort(val)
		if !ok {
			return netip.Addr{}, false
		}
		found = true
		out = addr
	}
	return out, found
}

func pickFirstUntrustedRightToLeft(hops []netip.Addr, trustedProxies []netip.Prefix) (netip.Addr, bool) {
	if len(hops) == 0 {
		return netip.Addr{}, false
	}
	for i := len(hops) - 1; i >= 0; i-- {
		hop := hops[i]
		if addrInPrefixes(hop, trustedProxies) {
			continue
		}
		return hop, true
	}
	return netip.Addr{}, false
}

func networkBucketForAddr(addr netip.Addr) string {
	addr = addr.Unmap()
	if addr.Is4() {
		return netip.PrefixFrom(addr, 32).String()
	}
	return netip.PrefixFrom(addr, 64).Masked().String()
}

func clientIPPrefixForAddr(addr netip.Addr) string {
	addr = addr.Unmap()
	if addr.IsLoopback() {
		return "loopback"
	}
	if addr.Is4() {
		return netip.PrefixFrom(addr, 24).Masked().String()
	}
	return netip.PrefixFrom(addr, 48).Masked().String()
}

func whereKindForAddr(addr netip.Addr) string {
	if !addr.IsValid() || addr.IsUnspecified() || addr.IsMulticast() {
		return appdevice.WebWhereKindUnknown
	}
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() {
		return appdevice.WebWhereKindHome
	}
	return appdevice.WebWhereKindOutside
}
