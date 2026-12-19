package purchases

import (
	"strings"
)

const (
	redactedPANMask = "[REDACTED-PAN]"
	redactedCVVMask = "[REDACTED-CVV]"
)

func scrubCardData(text string, creds *EphemeralCardCredentials) string {
	if text == "" {
		return ""
	}
	out := text
	if creds != nil {
		if len(creds.PAN) > 0 {
			pan := string(creds.PAN)
			out = strings.ReplaceAll(out, pan, redactedPANMask)
			if formatted := formatPANWithSep(pan, " "); formatted != "" {
				out = strings.ReplaceAll(out, formatted, redactedPANMask)
			}
			if formatted := formatPANWithSep(pan, "-"); formatted != "" {
				out = strings.ReplaceAll(out, formatted, redactedPANMask)
			}
		}
		if len(creds.CVV) >= 3 {
			cvv := string(creds.CVV)
			out = redactCVVExact(out, cvv)
		}
	}
	return redactLuhnSequences(out)
}

func scrubBytes(raw []byte, creds *EphemeralCardCredentials) []byte {
	if len(raw) == 0 {
		return raw
	}
	return []byte(scrubCardData(string(raw), creds))
}

func formatPANWithSep(pan, sep string) string {
	if len(pan) < 13 || len(pan) > 19 {
		return ""
	}
	var b strings.Builder
	for i := range len(pan) {
		if i > 0 && i%4 == 0 {
			b.WriteString(sep)
		}
		b.WriteByte(pan[i])
	}
	return b.String()
}

func redactCVVExact(text, cvv string) string {
	if cvv == "" || !strings.Contains(text, cvv) {
		return text
	}
	var b strings.Builder
	b.Grow(len(text))
	i := 0
	for i < len(text) {
		if strings.HasPrefix(text[i:], cvv) {
			prevDigit := i > 0 && isASCIIDigit(text[i-1])
			nextDigit := i+len(cvv) < len(text) && isASCIIDigit(text[i+len(cvv)])
			if !prevDigit && !nextDigit {
				b.WriteString(redactedCVVMask)
				i += len(cvv)
				continue
			}
		}
		b.WriteByte(text[i])
		i++
	}
	return b.String()
}

func redactLuhnSequences(text string) string {
	n := len(text)
	var b strings.Builder
	b.Grow(n)
	i := 0
	for i < n {
		if !isASCIIDigit(text[i]) {
			b.WriteByte(text[i])
			i++
			continue
		}
		end := i
		var digits strings.Builder
		lastDigitEnd := i
		for end < n {
			ch := text[end]
			if isASCIIDigit(ch) {
				digits.WriteByte(ch)
				lastDigitEnd = end + 1
				end++
				continue
			}
			if (ch == ' ' || ch == '-') && end+1 < n && isASCIIDigit(text[end+1]) {
				end++
				continue
			}
			break
		}
		d := digits.String()
		if len(d) >= 13 && len(d) <= 19 && luhnValid(d) {
			b.WriteString(redactedPANMask)
			i = lastDigitEnd
			continue
		}
		b.WriteString(text[i:lastDigitEnd])
		i = lastDigitEnd
	}
	return b.String()
}

func isASCIIDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func luhnValid(digits string) bool {
	if len(digits) < 13 || len(digits) > 19 {
		return false
	}
	sum := 0
	alt := false
	for i := len(digits) - 1; i >= 0; i-- {
		ch := digits[i]
		if !isASCIIDigit(ch) {
			return false
		}
		d := int(ch - '0')
		if alt {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		alt = !alt
	}
	return sum%10 == 0
}
