package smarthome

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
)

const (
	mdnsMulticastAddr     = "224.0.0.251:5353"
	mdnsHAServiceName     = "_home-assistant._tcp.local"
	haLocalHostname       = "homeassistant.local"
	haDefaultPort         = 8123
	discoveryHardTimeout  = 2500 * time.Millisecond
	dnsTypeA              = 1
	dnsTypePTR            = 12
	dnsTypeTXT            = 16
	dnsTypeAAAA           = 28
	dnsTypeSRV            = 33
	dnsClassIN            = 1
	dnsMaxResponseBytes   = 65535
	maxDiscoveryResponses = 64
)

type parsedMDNSResponse struct {
	targets  map[string]struct{}
	srvPort  map[string]uint16
	srvHost  map[string]string
	txtBySvc map[string]map[string]string
	addrs    map[string][]netip.Addr
}

func DiscoverHomeAssistant(ctx context.Context, resolver egress.Resolver) ([]DiscoveryCandidate, error) {
	discCtx, cancel := context.WithTimeout(ctx, discoveryHardTimeout)
	defer cancel()

	var (
		wg         sync.WaitGroup
		mu         sync.Mutex
		candidates []DiscoveryCandidate
	)

	wg.Add(2)
	go func() {
		defer wg.Done()
		found := discoverViaMDNS(discCtx)
		if len(found) > 0 {
			mu.Lock()
			candidates = append(candidates, found...)
			mu.Unlock()
		}
	}()

	go func() {
		defer wg.Done()
		found := discoverViaLocalHost(discCtx, resolver)
		if len(found) > 0 {
			mu.Lock()
			candidates = append(candidates, found...)
			mu.Unlock()
		}
	}()

	wg.Wait()

	deduped := make([]DiscoveryCandidate, 0, len(candidates))
	seen := make(map[string]struct{}, len(candidates))
	for _, c := range candidates {
		if _, err := egress.ParsePrivateServiceEndpoint(c.URL); err != nil {
			continue
		}
		key := strings.ToLower(strings.TrimRight(c.URL, "/"))
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		deduped = append(deduped, c)
	}
	slices.SortFunc(deduped, func(a, b DiscoveryCandidate) int {
		return strings.Compare(a.URL, b.URL)
	})
	return deduped, nil
}

func discoverViaLocalHost(ctx context.Context, resolver egress.Resolver) []DiscoveryCandidate {
	var ips []netip.Addr
	if resolver != nil {
		resolved, err := resolver.LookupIP(ctx, haLocalHostname)
		if err != nil {
			return nil
		}
		for _, ip := range resolved {
			if addr, ok := netip.AddrFromSlice(ip); ok {
				ips = append(ips, addr.Unmap())
			}
		}
	} else {
		resolved, err := net.DefaultResolver.LookupNetIP(ctx, "ip", haLocalHostname)
		if err != nil {
			return nil
		}
		ips = resolved
	}
	out := make([]DiscoveryCandidate, 0, len(ips))
	for _, ip := range ips {
		ip = ip.Unmap()
		if !ip.IsValid() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
			continue
		}
		host := ip.String()
		if ip.Is6() {
			host = "[" + host + "]"
		}
		rawURL := fmt.Sprintf("http://%s:%d", host, haDefaultPort)
		if _, err := egress.ParsePrivateServiceEndpoint(rawURL); err != nil {
			continue
		}
		out = append(out, DiscoveryCandidate{
			URL:              rawURL,
			IP:               ip.String(),
			Port:             haDefaultPort,
			Scheme:           "http",
			LocationName:     haLocalHostname,
			CleartextWarning: true,
		})
	}
	return out
}

func discoverViaMDNS(ctx context.Context) []DiscoveryCandidate {
	query := buildMDNSPTRQuery(mdnsHAServiceName)
	dst, err := net.ResolveUDPAddr("udp4", mdnsMulticastAddr)
	if err != nil {
		return nil
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		return nil
	}
	defer func() { _ = conn.Close() }()

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	if _, err := conn.WriteToUDP(query, dst); err != nil {
		return nil
	}

	agg := &parsedMDNSResponse{
		targets:  make(map[string]struct{}),
		srvPort:  make(map[string]uint16),
		srvHost:  make(map[string]string),
		txtBySvc: make(map[string]map[string]string),
		addrs:    make(map[string][]netip.Addr),
	}
	buf := make([]byte, dnsMaxResponseBytes)
	for range maxDiscoveryResponses {
		if ctx.Err() != nil {
			break
		}
		n, _, readErr := conn.ReadFromUDP(buf)
		if readErr != nil {
			break
		}
		parseMDNSPacket(buf[:n], agg)
	}
	return buildCandidatesFromMDNS(agg)
}

func buildMDNSPTRQuery(serviceName string) []byte {
	var pkt []byte
	pkt = append(pkt, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0)
	for label := range strings.SplitSeq(strings.TrimSuffix(serviceName, "."), ".") {
		if label == "" || len(label) > 63 {
			continue
		}
		pkt = append(pkt, byte(len(label)&0x3f))
		pkt = append(pkt, label...)
	}
	pkt = append(pkt, 0)
	pkt = binary.BigEndian.AppendUint16(pkt, dnsTypePTR)
	pkt = binary.BigEndian.AppendUint16(pkt, dnsClassIN|0x8000)
	return pkt
}

func parseMDNSPacket(pkt []byte, out *parsedMDNSResponse) {
	if len(pkt) < 12 {
		return
	}
	qdCount := int(binary.BigEndian.Uint16(pkt[4:6]))
	anCount := int(binary.BigEndian.Uint16(pkt[6:8]))
	nsCount := int(binary.BigEndian.Uint16(pkt[8:10]))
	arCount := int(binary.BigEndian.Uint16(pkt[10:12]))

	offset := 12
	for range qdCount {
		_, next, ok := readDNSName(pkt, offset)
		if !ok || next+4 > len(pkt) {
			return
		}
		offset = next + 4
	}
	totalRR := anCount + nsCount + arCount
	for range totalRR {
		name, next, ok := readDNSName(pkt, offset)
		if !ok || next+10 > len(pkt) {
			return
		}
		rrType := binary.BigEndian.Uint16(pkt[next : next+2])
		rdLen := int(binary.BigEndian.Uint16(pkt[next+8 : next+10]))
		rdataStart := next + 10
		rdataEnd := rdataStart + rdLen
		if rdataEnd > len(pkt) {
			return
		}
		normName := normalizeDNSName(name)
		switch rrType {
		case dnsTypePTR:
			if target, _, tok := readDNSName(pkt, rdataStart); tok {
				out.targets[normalizeDNSName(target)] = struct{}{}
			}
		case dnsTypeSRV:
			if rdLen >= 6 {
				port := binary.BigEndian.Uint16(pkt[rdataStart+4 : rdataStart+6])
				if target, _, tok := readDNSName(pkt, rdataStart+6); tok {
					out.srvPort[normName] = port
					out.srvHost[normName] = normalizeDNSName(target)
					out.targets[normName] = struct{}{}
				}
			}
		case dnsTypeTXT:
			kv := parseDNSTXT(pkt[rdataStart:rdataEnd])
			if len(kv) > 0 {
				if out.txtBySvc[normName] == nil {
					out.txtBySvc[normName] = make(map[string]string, len(kv))
				}
				for k, v := range kv {
					out.txtBySvc[normName][k] = v
				}
			}
		case dnsTypeA:
			if rdLen == 4 {
				addr, okAddr := netip.AddrFromSlice(pkt[rdataStart:rdataEnd])
				if okAddr {
					out.addrs[normName] = append(out.addrs[normName], addr.Unmap())
				}
			}
		case dnsTypeAAAA:
			if rdLen == 16 {
				addr, okAddr := netip.AddrFromSlice(pkt[rdataStart:rdataEnd])
				if okAddr {
					out.addrs[normName] = append(out.addrs[normName], addr.Unmap())
				}
			}
		}
		offset = rdataEnd
	}
}

func readDNSName(pkt []byte, offset int) (name string, next int, ok bool) {
	if offset < 0 || offset >= len(pkt) {
		return "", offset, false
	}
	var labels []string
	cur := offset
	nextOffset := -1
	for hops := range 64 {
		_ = hops
		if cur >= len(pkt) {
			return "", offset, false
		}
		length := int(pkt[cur])
		if length == 0 {
			if nextOffset < 0 {
				nextOffset = cur + 1
			}
			return strings.Join(labels, "."), nextOffset, true
		}
		if length&0xC0 == 0xC0 {
			if cur+1 >= len(pkt) {
				return "", offset, false
			}
			ptr := int(binary.BigEndian.Uint16(pkt[cur:cur+2]) & 0x3FFF)
			if ptr >= len(pkt) {
				return "", offset, false
			}
			if nextOffset < 0 {
				nextOffset = cur + 2
			}
			cur = ptr
			continue
		}
		if length > 63 || cur+1+length > len(pkt) {
			return "", offset, false
		}
		labels = append(labels, string(pkt[cur+1:cur+1+length]))
		cur += 1 + length
	}
	return "", offset, false
}

func parseDNSTXT(rdata []byte) map[string]string {
	kv := make(map[string]string)
	for i := 0; i < len(rdata); {
		n := int(rdata[i])
		i++
		if n == 0 || i+n > len(rdata) {
			break
		}
		entry := string(rdata[i : i+n])
		i += n
		if k, v, ok := strings.Cut(entry, "="); ok {
			kv[strings.ToLower(strings.TrimSpace(k))] = SanitizeUntrustedText(v, 128)
		}
	}
	return kv
}

func normalizeDNSName(name string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(name), "."))
}

func buildCandidatesFromMDNS(agg *parsedMDNSResponse) []DiscoveryCandidate {
	var out []DiscoveryCandidate
	for svc := range agg.targets {
		txt := agg.txtBySvc[svc]
		port := int(agg.srvPort[svc])
		if port <= 0 {
			port = haDefaultPort
		}
		host := agg.srvHost[svc]
		ips := agg.addrs[host]
		locName := txt["location_name"]
		ver := txt["version"]
		scheme := "http"
		for _, urlKey := range []string{"internal_url", "base_url"} {
			if raw := strings.TrimSpace(txt[urlKey]); raw != "" {
				if ep, err := egress.ParsePrivateServiceEndpoint(raw); err == nil {
					scheme = ep.Scheme
					if ep.Port != "" {
						if p, perr := parsePort(ep.Port); perr == nil {
							port = p
						}
					}
					break
				}
			}
		}
		for _, ip := range ips {
			ip = ip.Unmap()
			if !ip.IsValid() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
				continue
			}
			hostPart := ip.String()
			if ip.Is6() {
				hostPart = "[" + hostPart + "]"
			}
			rawURL := fmt.Sprintf("%s://%s:%d", scheme, hostPart, port)
			if _, err := egress.ParsePrivateServiceEndpoint(rawURL); err != nil {
				continue
			}
			out = append(out, DiscoveryCandidate{
				URL:              rawURL,
				IP:               ip.String(),
				Port:             port,
				Scheme:           scheme,
				LocationName:     locName,
				Version:          ver,
				CleartextWarning: scheme == "http",
			})
		}
	}
	return out
}

func parsePort(raw string) (int, error) {
	var port int
	for i := range len(raw) {
		c := raw[i]
		if c < '0' || c > '9' {
			return 0, errorf(ErrorCodeInvalidArgument, "invalid port")
		}
		port = port*10 + int(c-'0')
		if port > 65535 {
			return 0, errorf(ErrorCodeInvalidArgument, "port out of range")
		}
	}
	if port <= 0 {
		return 0, errorf(ErrorCodeInvalidArgument, "port out of range")
	}
	return port, nil
}
