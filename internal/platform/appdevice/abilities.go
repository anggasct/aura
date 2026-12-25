package appdevice

import (
	"fmt"
	"slices"
	"strings"
)

const (
	abilityChatHistory    = "Chat and see your history"
	abilityApprovals      = "Answer questions and permissions"
	abilityConfigSettings = "Change settings. Asks for your fingerprint or face for sensitive ones"
	abilityNodesSensors   = "Use Screen control and phone sensors, only after you turn them on"

	PairingViaRelay   = "relay"
	PairingViaAddress = "address"
	PairingViaLocal   = "local"
)

var capabilityPlainAbility = map[string]string{
	CapabilityChat:          abilityChatHistory,
	CapabilityVoice:         abilityChatHistory,
	CapabilityVision:        abilityChatHistory,
	CapabilityCanvas:        abilityChatHistory,
	CapabilityApprovals:     abilityApprovals,
	CapabilityNotifications: abilityApprovals,
	CapabilityConfigAdmin:   abilityConfigSettings,
	CapabilityNodes:         abilityNodesSensors,
	CapabilityDesktopUse:    abilityNodesSensors,
}

var abilityDisplayOrder = []string{
	abilityChatHistory,
	abilityApprovals,
	abilityConfigSettings,
	abilityNodesSensors,
}

func AllCapabilities() []string {
	out := make([]string, 0, len(validCapabilities))
	for c := range validCapabilities {
		out = append(out, c)
	}
	slices.Sort(out)
	return out
}

func CapabilityPlainAbility(capName string) (string, bool) {
	text, ok := capabilityPlainAbility[strings.ToLower(strings.TrimSpace(capName))]
	return text, ok
}

func DescribeCapabilities(caps []string) []string {
	matched := make(map[string]bool, len(abilityDisplayOrder))
	for _, raw := range caps {
		if text, ok := CapabilityPlainAbility(raw); ok {
			matched[text] = true
		}
	}
	out := make([]string, 0, len(matched))
	for _, text := range abilityDisplayOrder {
		if matched[text] {
			out = append(out, text)
		}
	}
	return out
}

func DescribePairingRole(role string, includeMesh bool) string {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case RoleExecutor:
		return "Computer that runs tasks for your Aura"
	case RoleStandalone:
		if includeMesh {
			return "Standalone Aura computer (standby sync)"
		}
		return "Standalone Aura computer"
	default:
		return "Companion device"
	}
}

func DescribePairingRoleForDevice(role, platform string, includeMesh bool) string {
	if IsNodePairing(role, includeMesh) {
		return DescribePairingRole(role, includeMesh)
	}
	if IsPhonePlatform(platform) {
		return "Phone"
	}
	if strings.EqualFold(strings.TrimSpace(platform), PlatformWeb) {
		return "Web browser"
	}
	return DescribePairingRole(role, includeMesh)
}

func NormalizePairingVia(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case PairingViaRelay:
		return PairingViaRelay
	case PairingViaAddress:
		return PairingViaAddress
	default:
		return PairingViaLocal
	}
}

func IsNodePairing(role string, hasMesh bool) bool {
	r := strings.ToLower(strings.TrimSpace(role))
	return hasMesh || r == RoleExecutor || r == RoleStandalone
}

func IsPhonePlatform(platform string) bool {
	p := strings.ToLower(strings.TrimSpace(platform))
	return p == PlatformAndroid || p == PlatformIOS
}

func IsBrowserPlatform(platform string) bool {
	return strings.EqualFold(strings.TrimSpace(platform), PlatformWeb)
}

func FormatPairingApprovalCardText(p *PairingApprovalPayload) string {
	if p == nil {
		return "Connect this device to your Aura?"
	}
	isNode := IsNodePairing(p.Role, p.Mesh != nil)
	isPhone := !isNode && IsPhonePlatform(p.Platform)
	isBrowser := !isNode && IsBrowserPlatform(p.Platform)

	var b strings.Builder
	switch {
	case isNode:
		b.WriteString("Connect this computer to your Aura?")
	case isPhone:
		b.WriteString("Is this your phone?")
	case isBrowser:
		b.WriteString("Connect this browser to your Aura?")
	default:
		b.WriteString("Connect this device to your Aura?")
	}

	fmt.Fprintf(&b, "\nDevice: %s (%s)", p.DeviceName, p.Platform)
	if p.MatchNumber != "" {
		fmt.Fprintf(&b, "\nMatch number: %s", p.MatchNumber)
		if isPhone {
			b.WriteString("\nMake sure your phone shows the same number.")
		} else {
			b.WriteString("\nThe other device must show the same number.")
		}
	}
	roleLabel := p.RoleLabel
	if roleLabel == "" {
		roleLabel = DescribePairingRoleForDevice(p.Role, p.Platform, p.Mesh != nil)
	}
	if isNode || isBrowser {
		fmt.Fprintf(&b, "\nRole: %s", roleLabel)
	}
	if len(p.Abilities) > 0 {
		b.WriteString("\nCan:")
		for _, ab := range p.Abilities {
			b.WriteString("\n- ")
			b.WriteString(ab)
		}
	}
	if p.Mesh != nil {
		fmt.Fprintf(
			&b,
			"\nTechnical details:\nMesh Node: %s (role: %s, sig: %s/%s, kem: %s/%s)\n%s",
			p.Mesh.NodeID,
			p.Mesh.MeshRole,
			p.Mesh.SigAlg,
			p.Mesh.SigKeyPrefix,
			p.Mesh.KEMAlg,
			p.Mesh.KEMKeyPrefix,
			p.Mesh.LeaderNotice,
		)
	}
	return b.String()
}
