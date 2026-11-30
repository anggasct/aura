package googleapi

import (
	"net/mail"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	calendarIDPattern = regexp.MustCompile(`^[A-Za-z0-9._@+-]{1,256}$`)
	resourceIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	eventIDPattern    = regexp.MustCompile(`^[A-Za-z0-9_-]{1,256}$`)
)

const (
	maxPageTokenBytes = 512
	maxTimeZoneBytes  = 64
	maxEmailBytes     = 254
)

func isPrintableASCII(s string, maxLen int) bool {
	if s == "" || len(s) > maxLen {
		return false
	}
	for i := range len(s) {
		if s[i] < 0x21 || s[i] > 0x7E {
			return false
		}
	}
	return true
}

func ValidateCalendarID(id string) error {
	if !calendarIDPattern.MatchString(id) || id == "." || id == ".." || strings.Contains(id, "..") {
		return Fail(CodeInvalidArguments)
	}
	return nil
}

func ValidateEventID(id string) error {
	if !eventIDPattern.MatchString(id) {
		return Fail(CodeInvalidArguments)
	}
	return nil
}

func ValidateResourceID(id string, maxLen int) error {
	if maxLen <= 0 || id == "" || len(id) > maxLen {
		return Fail(CodeInvalidArguments)
	}
	if !resourceIDPattern.MatchString(id) || id == "." || id == ".." || strings.Contains(id, "..") {
		return Fail(CodeInvalidArguments)
	}
	return nil
}

func ValidatePageToken(token string) error {
	if token == "" {
		return nil
	}
	if !isPrintableASCII(token, maxPageTokenBytes) {
		return Fail(CodeInvalidArguments)
	}
	return nil
}

func ValidateRFC3339(s string) (time.Time, error) {
	if s == "" || len(s) > 64 {
		return time.Time{}, Fail(CodeInvalidArguments)
	}
	parsed, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, Fail(CodeInvalidArguments)
	}
	return parsed, nil
}

func ValidateDateYYYYMMDD(s string) (time.Time, error) {
	if len(s) != 10 {
		return time.Time{}, Fail(CodeInvalidArguments)
	}
	parsed, err := time.Parse("2006-01-02", s)
	if err != nil {
		return time.Time{}, Fail(CodeInvalidArguments)
	}
	return parsed, nil
}

func ValidateIANAOrEmpty(tz string) error {
	if tz == "" {
		return nil
	}
	if !isPrintableASCII(tz, maxTimeZoneBytes) || strings.HasPrefix(tz, "/") || strings.Contains(tz, "..") {
		return Fail(CodeInvalidArguments)
	}
	if _, err := time.LoadLocation(tz); err != nil {
		return Fail(CodeInvalidArguments)
	}
	return nil
}

func ValidateBareEmail(raw string) (string, error) {
	if raw == "" || len(raw) > maxEmailBytes || HasControlChars(raw, false) {
		return "", Fail(CodeInvalidArguments)
	}
	if strings.ContainsAny(raw, "<>\" \t\r\n") {
		return "", Fail(CodeInvalidArguments)
	}
	addr, err := mail.ParseAddress(raw)
	if err != nil || addr.Name != "" || addr.Address != raw {
		return "", Fail(CodeInvalidArguments)
	}
	return addr.Address, nil
}

func HasControlChars(s string, allowNewlineTab bool) bool {
	if !utf8.ValidString(s) {
		return true
	}
	for _, r := range s {
		if allowNewlineTab && (r == '\n' || r == '\t' || r == '\r') {
			continue
		}
		if r < 0x20 || r == 0x7F {
			return true
		}
	}
	return false
}
