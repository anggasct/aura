package bots

import (
	"regexp"
	"slices"

	"github.com/anggasct/aura/internal/platform/privacy"
	"github.com/anggasct/aura/internal/platform/secret"
)

var (
	passwordAssignPattern = regexp.MustCompile(`(?i)\b(?:password|passwd|secret_key|api_key|access_token|private_key)\s*[:=]\s*["']?[^\s"']{6,}`)
	bearerTokenPattern    = regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._\-]{16,}`)
)

type SecretPIIScanner interface {
	ScanText(text string) []string
}

type DefaultSecretPIIScanner struct {
	vault    secret.Screen
	scrubber *privacy.Scrubber
}

func NewDefaultSecretPIIScanner(vault secret.Screen) *DefaultSecretPIIScanner {
	scrubber := privacy.NewScrubber(&privacy.Config{
		Classes: []string{privacy.ClassCard, privacy.ClassNationalID, privacy.ClassIBAN},
	})
	return &DefaultSecretPIIScanner{
		vault:    vault,
		scrubber: scrubber,
	}
}

func (s *DefaultSecretPIIScanner) ScanText(text string) []string {
	if text == "" {
		return nil
	}
	var findings []string
	add := func(kind string) {
		if kind != "" && !slices.Contains(findings, kind) {
			findings = append(findings, kind)
		}
	}
	var vault secret.Screen
	var scrubber *privacy.Scrubber
	if s != nil {
		vault = s.vault
		scrubber = s.scrubber
	}
	if scrubber == nil {
		scrubber = privacy.NewScrubber(&privacy.Config{Classes: []string{privacy.ClassCard, privacy.ClassNationalID, privacy.ClassIBAN}})
	}
	if pattern, matched := secret.MatchSensitive(text, vault); matched {
		add("secret:" + pattern)
	}
	if passwordAssignPattern.MatchString(text) {
		add("secret:password_assignment")
	}
	if bearerTokenPattern.MatchString(text) {
		add("secret:bearer_token")
	}
	if scrubMap, err := privacy.NewScrubMap(); err == nil {
		_ = scrubber.ScrubText(text, scrubMap)
		for class, n := range scrubMap.ClassCounts() {
			if n > 0 {
				add("pii:" + class)
			}
		}
	}
	slices.Sort(findings)
	return findings
}
