package appdevice

import (
	"net"
	"net/url"
	"os"
	"strings"
	"unicode/utf8"
)

const MaxPairingComputerNameBytes = 40

type PairingLinkInput struct {
	Code                 string
	Fingerprint          string
	Role                 string
	IncludeMesh          bool
	PublicBaseURL        string
	PhoneAddress         string
	DirectFallbackURL    string
	RelayEnabled         bool
	RelayURL             string
	RelayRouteID         string
	RelayStaticX25519B64 string
	OfficialServicesHost string
	ComputerName         string
}

type PairingLinks struct {
	Link          string
	URI           string
	PhoneReady    bool
	TransportMode string
}

func TruncateUTF8Bytes(s string, maxBytes int) string {
	trimmed := strings.TrimSpace(s)
	if maxBytes <= 0 || len(trimmed) <= maxBytes {
		return trimmed
	}
	cut := 0
	for idx, r := range trimmed {
		n := utf8.RuneLen(r)
		if n < 0 {
			break
		}
		if idx+n > maxBytes {
			break
		}
		cut = idx + n
	}
	return trimmed[:cut]
}

func IsLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func IsLoopbackURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	return IsLoopbackHost(u.Hostname())
}

func IsPhoneReachableHTTPS(raw string) bool {
	canonical, err := CanonicalPublicBaseURL(raw)
	if err != nil {
		return false
	}
	u, err := url.Parse(canonical)
	if err != nil {
		return false
	}
	return u.Scheme == "https" && !IsLoopbackHost(u.Hostname())
}

func RelaySyntheticOrigin(routeID string) string {
	return "https://" + routeID + ".relay.aura.internal"
}

func resolvePairingComputerName(override string) string {
	name := strings.TrimSpace(override)
	if name == "" {
		if host, err := os.Hostname(); err == nil {
			name = strings.TrimSpace(host)
		}
	}
	if name == "" {
		name = "Aura"
	}
	return TruncateUTF8Bytes(name, MaxPairingComputerNameBytes)
}

func canonicalOrEmpty(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	canonical, err := CanonicalPublicBaseURL(trimmed)
	if err != nil {
		return ""
	}
	return canonical
}

func BuildPairingLinks(in *PairingLinkInput) PairingLinks {
	if in == nil {
		return PairingLinks{}
	}
	pubCanonical := canonicalOrEmpty(in.PublicBaseURL)
	phoneCanonical := canonicalOrEmpty(in.PhoneAddress)
	fallbackCanonical := canonicalOrEmpty(in.DirectFallbackURL)

	directURL := pubCanonical
	if directURL == "" {
		directURL = phoneCanonical
	}
	if directURL == "" {
		directURL = fallbackCanonical
	}

	relayActive := in.RelayEnabled && strings.TrimSpace(in.RelayURL) != "" && strings.TrimSpace(in.RelayRouteID) != ""
	phoneHTTPS := ""
	switch {
	case phoneCanonical != "" && strings.HasPrefix(phoneCanonical, "https://"):
		phoneHTTPS = phoneCanonical
	case IsPhoneReachableHTTPS(pubCanonical):
		phoneHTTPS = pubCanonical
	}

	phoneReady := relayActive || phoneHTTPS != ""
	transportMode := "direct"
	phoneBaseURL := directURL
	includeRelayOnPhone := false

	switch {
	case phoneHTTPS != "" && relayActive:
		phoneBaseURL = phoneHTTPS
		transportMode = "hybrid"
		includeRelayOnPhone = true
	case phoneHTTPS != "":
		phoneBaseURL = phoneHTTPS
		transportMode = "direct"
	case relayActive:
		phoneBaseURL = RelaySyntheticOrigin(strings.TrimSpace(in.RelayRouteID))
		transportMode = "relay"
		includeRelayOnPhone = true
	}

	role := strings.TrimSpace(in.Role)
	meshFlag := "0"
	if in.IncludeMesh {
		meshFlag = "1"
	}

	directQ := url.Values{}
	directQ.Set("v", "1")
	if directURL != "" {
		directQ.Set("url", directURL)
	}
	if in.Code != "" {
		directQ.Set("code", in.Code)
	}
	if in.Fingerprint != "" {
		directQ.Set("fp", in.Fingerprint)
	}
	if role != "" {
		directQ.Set("role", role)
		directQ.Set("mesh", meshFlag)
	}
	directURI := "aura://pair?" + directQ.Encode()

	phoneQ := url.Values{}
	phoneQ.Set("v", "1")
	if phoneBaseURL != "" {
		phoneQ.Set("url", phoneBaseURL)
	}
	if in.Code != "" {
		phoneQ.Set("code", in.Code)
	}
	if in.Fingerprint != "" {
		phoneQ.Set("fp", in.Fingerprint)
	}
	if role != "" {
		phoneQ.Set("role", role)
		phoneQ.Set("mesh", meshFlag)
	}
	if includeRelayOnPhone {
		phoneQ.Set("relay", strings.TrimSpace(in.RelayURL))
		phoneQ.Set("route", strings.TrimSpace(in.RelayRouteID))
		if strings.TrimSpace(in.RelayStaticX25519B64) != "" {
			phoneQ.Set("rpk", strings.TrimSpace(in.RelayStaticX25519B64))
		}
	}
	if compName := resolvePairingComputerName(in.ComputerName); compName != "" {
		phoneQ.Set("name", compName)
	}

	officialHost := strings.TrimSpace(in.OfficialServicesHost)
	var phoneLink string
	if officialHost != "" {
		phoneLink = "https://" + officialHost + "/p#" + phoneQ.Encode()
	} else {
		phoneLink = "aura://pair?" + phoneQ.Encode()
	}

	return PairingLinks{
		Link:          phoneLink,
		URI:           directURI,
		PhoneReady:    phoneReady,
		TransportMode: transportMode,
	}
}
