package telephony

import (
	"slices"
	"strings"
	"unicode"
)

var emergencyShortCodes = []string{
	"911",
	"112",
	"999",
	"000",
	"110",
	"118",
	"119",
	"122",
	"100",
	"101",
	"102",
	"108",
	"117",
	"190",
	"192",
	"193",
	"995",
	"997",
	"998",
	"111",
	"991",
	"992",
	"993",
	"994",
	"996",
}

var emergencyE164Numbers = []string{
	"+1911",
	"+1112",
	"+44999",
	"+44112",
	"+61000",
	"+61112",
	"+49110",
	"+49112",
	"+33112",
	"+3315",
	"+3317",
	"+3318",
	"+81110",
	"+81118",
	"+81119",
	"+86110",
	"+86119",
	"+86120",
	"+86122",
	"+91100",
	"+91101",
	"+91102",
	"+91108",
	"+91112",
	"+65995",
	"+65999",
	"+62110",
	"+62112",
	"+62118",
	"+62119",
	"+64111",
	"+55190",
	"+55192",
	"+55193",
	"+82112",
	"+82119",
}

func isForbiddenRune(r rune) bool {
	if r < 0x20 || r == 0x7f || unicode.IsControl(r) {
		return true
	}
	if (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) || r == 0x200e || r == 0x200f {
		return true
	}
	switch r {
	case '*', '#', ';', '@', ',', ':', '/', '\\', '?', '&', '=', '%':
		return true
	}
	return false
}

func isBenignSeparator(r rune) bool {
	switch r {
	case ' ', '-', '(', ')', '.':
		return true
	default:
		return false
	}
}

func stripDigitsOnly(raw string) (digits string, hasPlus bool, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false, CodedError(ErrorCodeInvalidPhoneNumber, "phone number must not be empty", nil)
	}
	var b strings.Builder
	b.Grow(len(trimmed))
	for i, r := range trimmed {
		if isForbiddenRune(r) {
			return "", false, CodedError(ErrorCodeInvalidPhoneNumber, "phone number contains forbidden control, DTMF, or SIP characters", nil)
		}
		if r == '+' {
			if i != 0 || hasPlus {
				return "", false, CodedError(ErrorCodeInvalidPhoneNumber, "phone number contains misplaced plus sign", nil)
			}
			hasPlus = true
			continue
		}
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
			continue
		}
		if isBenignSeparator(r) {
			continue
		}
		return "", false, CodedError(ErrorCodeInvalidPhoneNumber, "phone number contains invalid characters", nil)
	}
	return b.String(), hasPlus, nil
}

func IsEmergencyNumber(raw string) bool {
	digits, hasPlus, err := stripDigitsOnly(raw)
	if err != nil || digits == "" {
		return false
	}
	if slices.Contains(emergencyShortCodes, digits) {
		return true
	}
	candidate := "+" + digits
	if hasPlus && slices.Contains(emergencyE164Numbers, candidate) {
		return true
	}
	if !hasPlus && slices.Contains(emergencyE164Numbers, candidate) {
		return true
	}
	if strings.HasPrefix(digits, "1") && len(digits) == 4 && digits[1:] == "911" {
		return true
	}
	return false
}

func NormalizeE164(raw string) (string, error) {
	digits, hasPlus, err := stripDigitsOnly(raw)
	if err != nil {
		return "", err
	}
	if digits == "" {
		return "", CodedError(ErrorCodeInvalidPhoneNumber, "phone number must contain digits", nil)
	}
	if IsEmergencyNumber(raw) {
		return "", CodedError(ErrorCodeEmergencyNumberBlocked, "emergency service numbers are permanently blocked", nil)
	}
	if !hasPlus {
		return "", CodedError(ErrorCodeInvalidPhoneNumber, "phone number must be in E.164 format with leading '+'", nil)
	}
	if digits[0] == '0' {
		return "", CodedError(ErrorCodeInvalidPhoneNumber, "E.164 country code must start with 1-9", nil)
	}
	if len(digits) < 7 || len(digits) > 15 {
		return "", CodedError(ErrorCodeInvalidPhoneNumber, "E.164 phone number must have between 7 and 15 digits", nil)
	}
	normalized := "+" + digits
	if slices.Contains(emergencyE164Numbers, normalized) {
		return "", CodedError(ErrorCodeEmergencyNumberBlocked, "emergency service numbers are permanently blocked", nil)
	}
	return normalized, nil
}

func ValidateE164(e164 string) error {
	normalized, err := NormalizeE164(e164)
	if err != nil {
		return err
	}
	if normalized != e164 {
		return CodedError(ErrorCodeInvalidPhoneNumber, "phone number must be canonical E.164 without formatting characters", nil)
	}
	return nil
}

type NumberGuard struct {
	blockedPrefixes []string
	blockedNumbers  []string
}

func NewNumberGuard(blockedPrefixes, blockedNumbers []string) (*NumberGuard, error) {
	prefixes := make([]string, 0, len(blockedPrefixes))
	for _, p := range blockedPrefixes {
		cleaned := strings.TrimSpace(p)
		if cleaned == "" {
			continue
		}
		digits, hasPlus, err := stripDigitsOnly(cleaned)
		if err != nil || !hasPlus || digits == "" {
			return nil, CodedErrorf(ErrorCodeInvalidArgument, "blocked prefix must be E.164 prefix starting with '+'")
		}
		prefixes = append(prefixes, "+"+digits)
	}
	numbers := make([]string, 0, len(blockedNumbers))
	for _, n := range blockedNumbers {
		cleaned := strings.TrimSpace(n)
		if cleaned == "" {
			continue
		}
		norm, err := NormalizeE164(cleaned)
		if err != nil {
			return nil, err
		}
		numbers = append(numbers, norm)
	}
	return &NumberGuard{
		blockedPrefixes: prefixes,
		blockedNumbers:  numbers,
	}, nil
}

func (g *NumberGuard) CheckAndNormalize(raw string) (string, error) {
	if IsEmergencyNumber(raw) {
		return "", CodedError(ErrorCodeEmergencyNumberBlocked, "emergency service numbers are permanently blocked", nil)
	}
	normalized, err := NormalizeE164(raw)
	if err != nil {
		return "", err
	}
	if g == nil {
		return normalized, nil
	}
	if slices.Contains(g.blockedNumbers, normalized) {
		return "", CodedError(ErrorCodeEmergencyNumberBlocked, "destination number is on the configured blocklist", nil)
	}
	for _, prefix := range g.blockedPrefixes {
		if strings.HasPrefix(normalized, prefix) {
			return "", CodedError(ErrorCodeEmergencyNumberBlocked, "destination number matches a blocked prefix", nil)
		}
	}
	return normalized, nil
}
