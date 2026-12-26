package meetings

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

func normalizeDisclosureLocale(raw string) string {
	loc := strings.ToLower(strings.TrimSpace(raw))
	if loc == "" {
		return "en"
	}
	if loc == "id" || strings.HasPrefix(loc, "id-") || strings.HasPrefix(loc, "id_") {
		return "id"
	}
	return "en"
}

func computeDisclosureHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func buildDisclosure(private bool, locale, jurisdiction string, egressProviders []EgressProviderInfo) DisclosureResponse {
	loc := normalizeDisclosureLocale(locale)
	if !ValidJurisdictionMode(jurisdiction) {
		jurisdiction = JurisdictionAllParty
	}
	if private {
		egressProviders = []EgressProviderInfo{}
	}
	if egressProviders == nil {
		egressProviders = []EgressProviderInfo{}
	}

	var text string
	if private || len(egressProviders) == 0 {
		if loc == "id" {
			if jurisdiction == JurisdictionOneParty {
				text = "Saya memakai Aura di komputer saya sendiri untuk membuat catatan tertulis. Audio diproses secara lokal hanya di memori dan langsung dihapus; tidak ada yang dikirim ke layanan cloud luar."
			} else {
				text = "Saya memakai Aura di komputer saya sendiri untuk membuat catatan tertulis. Audio diproses secara lokal hanya di memori dan langsung dihapus; tidak ada yang dikirim ke layanan cloud luar. Apakah semua setuju?"
			}
		} else {
			if jurisdiction == JurisdictionOneParty {
				text = "I'm using Aura on my own computer to take written notes. Audio is processed locally in memory only and deleted immediately; nothing is sent to external cloud services."
			} else {
				text = "I'm using Aura on my own computer to take written notes. Audio is processed locally in memory only and deleted immediately; nothing is sent to external cloud services. Is everyone okay with that?"
			}
		}
	} else {
		names := make([]string, 0, len(egressProviders))
		seenNames := make(map[string]struct{}, len(egressProviders))
		maxRetentionDays := 0
		retentionPolicyText := ""
		for _, p := range egressProviders {
			name := strings.TrimSpace(p.Name)
			if name == "" {
				name = strings.TrimSpace(p.ID)
			}
			if name == "" {
				name = "external cloud service"
			}
			if _, dup := seenNames[name]; !dup {
				seenNames[name] = struct{}{}
				names = append(names, name)
			}
			if p.RetentionDays > maxRetentionDays {
				maxRetentionDays = p.RetentionDays
			}
			if retentionPolicyText == "" && strings.TrimSpace(p.RetentionPolicy) != "" {
				retentionPolicyText = strings.TrimSpace(p.RetentionPolicy)
			}
		}
		providerList := strings.Join(names, ", ")
		if loc == "id" {
			var policyClause string
			switch {
			case maxRetentionDays > 0:
				policyClause = fmt.Sprintf("disimpan hingga %d hari sesuai kebijakan mereka; Aura langsung menghapus audio dari memori", maxRetentionDays)
			case retentionPolicyText != "":
				policyClause = fmt.Sprintf("mengikuti kebijakan retensi mereka (%s); Aura langsung menghapus audio dari memori", retentionPolicyText)
			default:
				policyClause = "mengikuti kebijakan data mereka; Aura langsung menghapus audio dari memori"
			}
			if jurisdiction == JurisdictionOneParty {
				text = fmt.Sprintf("Saya memakai Aura untuk membuat catatan tertulis. Ucapan dan catatan diproses menggunakan %s (%s).", providerList, policyClause)
			} else {
				text = fmt.Sprintf("Saya memakai Aura untuk membuat catatan tertulis. Ucapan dan catatan diproses menggunakan %s (%s). Apakah semua setuju?", providerList, policyClause)
			}
		} else {
			var policyClause string
			switch {
			case maxRetentionDays > 0:
				policyClause = fmt.Sprintf("retained up to %d days under their policy; Aura deletes audio from memory right away", maxRetentionDays)
			case retentionPolicyText != "":
				policyClause = fmt.Sprintf("under their retention policy (%s); Aura deletes audio from memory right away", retentionPolicyText)
			default:
				policyClause = "under their data policy; Aura deletes audio from memory right away"
			}
			if jurisdiction == JurisdictionOneParty {
				text = fmt.Sprintf("I'm using Aura to take written notes. Speech and notes are processed using %s (%s).", providerList, policyClause)
			} else {
				text = fmt.Sprintf("I'm using Aura to take written notes. Speech and notes are processed using %s (%s). Is everyone okay with that?", providerList, policyClause)
			}
		}
	}

	return DisclosureResponse{
		DisclosureText:   text,
		DisclosureHash:   computeDisclosureHash(text),
		DisclosureLocale: loc,
		JurisdictionMode: jurisdiction,
		EgressProviders:  egressProviders,
	}
}

func formatCloudErasureDisclaimer(providers []EgressProviderInfo) string {
	if len(providers) == 0 {
		return ""
	}
	names := make([]string, 0, len(providers))
	seen := make(map[string]struct{}, len(providers))
	for _, p := range providers {
		name := strings.TrimSpace(p.Name)
		if name == "" {
			name = strings.TrimSpace(p.ID)
		}
		if name == "" {
			continue
		}
		if _, dup := seen[name]; !dup {
			seen[name] = struct{}{}
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return ""
	}
	return fmt.Sprintf("Deleted from Aura. Parts already sent to %s during the meeting follow their data policy.", strings.Join(names, ", "))
}
