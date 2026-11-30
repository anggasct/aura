package googleapi

import (
	"strings"
	"testing"
)

func TestValidators(t *testing.T) {
	for _, valid := range []string{"primary", "alice@example.com", "team_1+cal@group.calendar.google.com"} {
		if err := ValidateCalendarID(valid); err != nil {
			t.Errorf("ValidateCalendarID(%q) = %v, want nil", valid, err)
		}
	}
	for _, invalid := range []string{"", ".", "..", "../other", "a/b", "a?b=1", "a#frag", "a%2fb", "bad space"} {
		assertCode(t, ValidateCalendarID(invalid), CodeInvalidArguments)
	}

	for _, valid := range []string{"abc123", "evt_1-2"} {
		if err := ValidateEventID(valid); err != nil {
			t.Errorf("ValidateEventID(%q) = %v", valid, err)
		}
	}
	for _, invalid := range []string{"", "../x", "a/b", "a.b", "a?x"} {
		assertCode(t, ValidateEventID(invalid), CodeInvalidArguments)
	}

	if err := ValidateResourceID("sheet_123-abc", 128); err != nil {
		t.Errorf("ValidateResourceID: %v", err)
	}
	for _, invalid := range []string{"", ".", "..", "a..b", "a/b", strings.Repeat("a", 129)} {
		assertCode(t, ValidateResourceID(invalid, 128), CodeInvalidArguments)
	}

	if err := ValidatePageToken(""); err != nil {
		t.Errorf("ValidatePageToken empty: %v", err)
	}
	if err := ValidatePageToken("tok_abc123=="); err != nil {
		t.Errorf("ValidatePageToken valid: %v", err)
	}
	assertCode(t, ValidatePageToken("bad token"), CodeInvalidArguments)

	if _, err := ValidateRFC3339("2026-11-30T10:00:00Z"); err != nil {
		t.Errorf("ValidateRFC3339 Z: %v", err)
	}
	if _, err := ValidateRFC3339("2026-11-30T10:00:00+07:00"); err != nil {
		t.Errorf("ValidateRFC3339 offset: %v", err)
	}
	assertCode(t, func() error { _, err := ValidateRFC3339("2026-11-30T10:00:00"); return err }(), CodeInvalidArguments)

	if _, err := ValidateDateYYYYMMDD("2026-11-30"); err != nil {
		t.Errorf("ValidateDateYYYYMMDD: %v", err)
	}
	assertCode(t, func() error { _, err := ValidateDateYYYYMMDD("2026-13-01"); return err }(), CodeInvalidArguments)

	for _, tz := range []string{"", "UTC", "Asia/Jakarta", "America/New_York"} {
		if err := ValidateIANAOrEmpty(tz); err != nil {
			t.Errorf("ValidateIANAOrEmpty(%q) = %v", tz, err)
		}
	}
	for _, bad := range []string{"Not/AZone", "../UTC", "/UTC", "bad zone"} {
		assertCode(t, ValidateIANAOrEmpty(bad), CodeInvalidArguments)
	}

	got, err := ValidateBareEmail("alice@example.com")
	if err != nil || got != "alice@example.com" {
		t.Fatalf("ValidateBareEmail = %q, %v", got, err)
	}
	for _, bad := range []string{"", "Alice <alice@example.com>", "<alice@example.com>", "not-an-email", "a@b.com\n"} {
		if _, err := ValidateBareEmail(bad); err == nil {
			t.Errorf("ValidateBareEmail(%q) succeeded, want error", bad)
		}
	}
}
