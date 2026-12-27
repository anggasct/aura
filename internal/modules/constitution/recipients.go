package constitution

import (
	"encoding/json"
	"math"
	"net/mail"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/anggasct/aura/internal/platform/tools"
)

type ExtractedRecipients struct {
	Recipients             []string
	Unverifiable           bool
	GroupMembershipUnknown bool
}

func IsOutboundCommunicationTool(def *tools.Definition) bool {
	if def == nil {
		return false
	}
	if def.ActionCategory == tools.ActionCategoryMessage || def.ActionCategory == tools.ActionCategoryOutboundCall {
		return true
	}
	if strings.TrimSpace(def.Channel) != "" {
		return true
	}
	lowerName := strings.ToLower(strings.TrimSpace(def.Name))
	lowerOp := strings.ToLower(strings.TrimSpace(def.Operation))
	if lowerName == "email_send" || lowerOp == "nodes.message.send" || lowerOp == "telephony.call-outbound" {
		return true
	}
	return false
}

func channelPrefixForDefinition(def *tools.Definition) string {
	if def == nil {
		return ""
	}
	if ch := strings.ToLower(strings.TrimSpace(def.Channel)); ch != "" {
		return ch
	}
	if def.Plugin != nil && strings.TrimSpace(def.Plugin.ID) != "" {
		p := strings.ToLower(strings.TrimSpace(def.Plugin.ID))
		if p == "gmail" || strings.Contains(p, "mail") {
			return "email"
		}
		return p
	}
	if def.ActionCategory == tools.ActionCategoryOutboundCall {
		return "phone"
	}
	return ""
}

func ExtractRecipients(def *tools.Definition, rawArgs []byte) ExtractedRecipients {
	if len(rawArgs) == 0 {
		return ExtractedRecipients{Unverifiable: true}
	}
	var m map[string]any
	if err := json.Unmarshal(rawArgs, &m); err != nil || m == nil {
		return ExtractedRecipients{Unverifiable: true}
	}
	chPrefix := channelPrefixForDefinition(def)
	var out ExtractedRecipients
	seen := map[string]struct{}{}
	addCanonical := func(s string) {
		s = strings.ToLower(strings.TrimSpace(s))
		if s == "" {
			return
		}
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			out.Recipients = append(out.Recipients, s)
		}
	}

	groupKeys := []string{"group_id", "room_id", "channel_id", "mailing_list", "distribution_list"}
	for _, key := range groupKeys {
		vals, present, ok := extractStringValues(m, key)
		if !present {
			continue
		}
		if !ok {
			out.Unverifiable = true
			continue
		}
		for _, v := range vals {
			out.GroupMembershipUnknown = true
			for _, tok := range normalizeRecipientValue(chPrefix, key, v, &out.GroupMembershipUnknown) {
				addCanonical(tok)
			}
		}
	}

	directKeys := []string{"to", "cc", "bcc", "recipient", "recipients", "email", "emails", "phone", "to_number", "phone_number", "number", "handle", "chat_id", "user_id", "target"}
	for _, key := range directKeys {
		vals, present, ok := extractStringValues(m, key)
		if !present {
			continue
		}
		if !ok {
			out.Unverifiable = true
			continue
		}
		for _, v := range vals {
			for _, tok := range normalizeRecipientValue(chPrefix, key, v, &out.GroupMembershipUnknown) {
				addCanonical(tok)
			}
		}
	}

	if len(out.Recipients) == 0 && !out.GroupMembershipUnknown {
		out.Unverifiable = true
	}
	slices.Sort(out.Recipients)
	return out
}

func scalarToString(raw any) (string, bool) {
	switch v := raw.(type) {
	case string:
		return strings.TrimSpace(v), true
	case json.Number:
		return strings.TrimSpace(v.String()), true
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Trunc(v) != v {
			return "", false
		}
		return strconv.FormatInt(int64(v), 10), true
	case int:
		return strconv.Itoa(v), true
	case int64:
		return strconv.FormatInt(v, 10), true
	default:
		return "", false
	}
}

func extractStringValues(m map[string]any, key string) (values []string, present, valid bool) {
	raw, exists := m[key]
	if !exists || raw == nil {
		return nil, false, true
	}
	if s, ok := scalarToString(raw); ok {
		if s == "" {
			return nil, true, true
		}
		return []string{s}, true, true
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil, true, false
	}
	out := make([]string, 0, len(arr))
	for _, elem := range arr {
		s, elemOK := scalarToString(elem)
		if !elemOK {
			return nil, true, false
		}
		if s != "" {
			out = append(out, s)
		}
	}
	return out, true, true
}

func normalizeRecipientValue(channelPrefix, key, raw string, groupUnknown *bool) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	lower := strings.ToLower(trimmed)
	isMatrixID := strings.HasPrefix(lower, "matrix:") || (strings.HasPrefix(lower, "@") && strings.Contains(lower[1:], ":"))
	if !isMatrixID && (key == "to" || key == "cc" || key == "bcc" || key == "email" || key == "emails" || strings.Contains(trimmed, "@")) {
		if addrs, err := mail.ParseAddressList(trimmed); err == nil && len(addrs) > 0 {
			var out []string
			for _, a := range addrs {
				out = append(out, normalizeSingleToken(channelPrefix, key, a.Address, groupUnknown)...)
			}
			return out
		}
		if strings.ContainsAny(trimmed, ",;") {
			parts := strings.FieldsFunc(trimmed, func(r rune) bool { return r == ',' || r == ';' })
			var out []string
			for _, p := range parts {
				out = append(out, normalizeSingleToken(channelPrefix, key, p, groupUnknown)...)
			}
			return out
		}
	}
	return normalizeSingleToken(channelPrefix, key, trimmed, groupUnknown)
}

func isSlackChannelToken(raw, lower, channelPrefix string) bool {
	if strings.HasPrefix(lower, "slack:") {
		restRaw := raw[len("slack:"):]
		restLow := lower[len("slack:"):]
		if len(restRaw) >= 2 && (restRaw[0] == 'C' || restRaw[0] == 'G') && isASCIIAlnum(restRaw[1:]) {
			return true
		}
		if len(restLow) >= 2 && (restLow[0] == 'c' || restLow[0] == 'g') && isASCIIAlnum(restLow[1:]) && containsASCIIDigit(restLow[1:]) {
			return true
		}
		return false
	}
	if channelPrefix == "slack" {
		if len(raw) >= 2 && (raw[0] == 'C' || raw[0] == 'G') && isASCIIAlnum(raw[1:]) {
			return true
		}
		if len(lower) >= 2 && (lower[0] == 'c' || lower[0] == 'g') && isASCIIAlnum(lower[1:]) && containsASCIIDigit(lower[1:]) {
			return true
		}
	}
	return false
}

func isASCIIAlnum(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			continue
		}
		return false
	}
	return true
}

func containsASCIIDigit(s string) bool {
	for i := range len(s) {
		if s[i] >= '0' && s[i] <= '9' {
			return true
		}
	}
	return false
}

func normalizeSingleToken(channelPrefix, key, raw string, groupUnknown *bool) []string {
	trimmedRaw := strings.TrimSpace(raw)
	s := strings.ToLower(trimmedRaw)
	if s == "" {
		return nil
	}
	if strings.HasPrefix(s, "!") || strings.HasPrefix(s, "#") ||
		strings.HasPrefix(s, "telegram:group:") ||
		strings.HasPrefix(s, "discord:channel:") ||
		strings.HasPrefix(s, "matrix:!") ||
		isSlackChannelToken(trimmedRaw, s, channelPrefix) {
		*groupUnknown = true
	}
	if key == "chat_id" && strings.HasPrefix(s, "-") {
		*groupUnknown = true
	}
	var out []string
	s = strings.TrimPrefix(s, "mailto:")
	s = strings.TrimPrefix(s, "tel:")
	if strings.HasPrefix(s, "email:") {
		addr := strings.TrimPrefix(s, "email:")
		out = append(out, "email:"+addr, addr)
		if _, dom, ok := strings.Cut(addr, "@"); ok && dom != "" {
			out = append(out, "domain:"+dom)
		}
		return out
	}
	if strings.HasPrefix(s, "phone:") {
		norm := normalizePhone(strings.TrimPrefix(s, "phone:"))
		if norm != "" {
			out = append(out, "phone:"+norm, norm)
		}
		return out
	}
	if strings.HasPrefix(s, "domain:") {
		dom := strings.TrimPrefix(s, "domain:")
		out = append(out, "domain:"+dom)
		return out
	}
	if strings.HasPrefix(s, "matrix:") {
		inner := strings.TrimPrefix(s, "matrix:")
		out = append(out, s)
		if inner != "" {
			out = append(out, inner)
		}
		return out
	}
	if strings.HasPrefix(s, "@") && strings.Contains(s[1:], ":") {
		out = append(out, "matrix:"+s, s)
		return out
	}
	if strings.Contains(s, ":") {
		out = append(out, s)
		if _, rest, ok := strings.Cut(s, ":"); ok && rest != "" {
			out = append(out, rest)
		}
		return out
	}
	if strings.Contains(s, "@") && !strings.HasPrefix(s, "@") {
		if addr, err := mail.ParseAddress(s); err == nil && strings.Contains(addr.Address, "@") {
			s = strings.ToLower(strings.TrimSpace(addr.Address))
		}
		local, dom, ok := strings.Cut(s, "@")
		if ok && local != "" && dom != "" && !strings.Contains(dom, ":") {
			if isLikelyMailingListLocal(local) {
				*groupUnknown = true
			}
			out = append(out, "email:"+s, s, "domain:"+dom)
			return out
		}
	}
	isPhoneKey := key == "phone" || key == "to_number" || key == "phone_number" || key == "number" || channelPrefix == "phone"
	if isPhoneKey {
		norm := normalizePhone(s)
		if norm != "" {
			out = append(out, "phone:"+norm, norm)
			return out
		}
	}
	if channelPrefix != "" {
		out = append(out, channelPrefix+":"+s)
		if looksLikePhoneNumber(s) && strings.HasPrefix(s, "+") {
			if norm := normalizePhone(s); norm != "" {
				out = append(out, "phone:"+norm, norm)
			}
		}
		out = append(out, s)
		return out
	}
	if looksLikePhoneNumber(s) {
		norm := normalizePhone(s)
		if norm != "" {
			out = append(out, "phone:"+norm, norm)
			return out
		}
	}
	out = append(out, s)
	return out
}

func isLikelyMailingListLocal(local string) bool {
	switch local {
	case "all", "everyone", "team", "staff", "company", "group", "list", "announce", "announcements":
		return true
	default:
		return false
	}
}

func looksLikePhoneNumber(s string) bool {
	digits := 0
	for i, r := range s {
		switch {
		case unicode.IsDigit(r):
			digits++
		case r == '+' && i == 0:
		case r == ' ' || r == '-' || r == '(' || r == ')' || r == '.':
		default:
			return false
		}
	}
	return digits >= 7
}

func normalizePhone(s string) string {
	var b strings.Builder
	for i, r := range strings.TrimSpace(s) {
		if r == '+' && i == 0 {
			b.WriteRune('+')
		} else if unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func canonicalizeForbiddenEntry(raw string) (kind, value string) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return "", ""
	}
	if strings.HasPrefix(s, "domain:") {
		return "domain", strings.TrimPrefix(s, "domain:")
	}
	if strings.HasPrefix(s, "email:") {
		return "email", strings.TrimPrefix(s, "email:")
	}
	if strings.HasPrefix(s, "phone:") {
		return "phone", normalizePhone(strings.TrimPrefix(s, "phone:"))
	}
	if strings.HasPrefix(s, "matrix:") {
		return "exact", s
	}
	if strings.HasPrefix(s, "@") && strings.Contains(s[1:], ":") {
		return "exact", "matrix:" + s
	}
	if strings.Contains(s, ":") {
		return "exact", s
	}
	if strings.HasPrefix(s, "@") && strings.Contains(s[1:], ".") {
		return "domain", strings.TrimPrefix(s, "@")
	}
	if strings.Contains(s, "@") && !strings.HasPrefix(s, "@") {
		return "email", s
	}
	if looksLikePhoneNumber(s) {
		return "phone", normalizePhone(s)
	}
	if strings.Contains(s, ".") && !strings.HasPrefix(s, "@") {
		return "domain", s
	}
	return "exact", s
}

func MatchesForbiddenRecipient(candidates, forbidden []string) bool {
	if len(candidates) == 0 || len(forbidden) == 0 {
		return false
	}
	for _, fRaw := range forbidden {
		fKind, fVal := canonicalizeForbiddenEntry(fRaw)
		if fVal == "" {
			continue
		}
		for _, cand := range candidates {
			c := strings.ToLower(strings.TrimSpace(cand))
			if c == "" {
				continue
			}
			switch fKind {
			case "email":
				if c == fVal || c == "email:"+fVal {
					return true
				}
			case "domain":
				if c == "domain:"+fVal || strings.HasSuffix(c, "@"+fVal) || strings.HasSuffix(c, "."+fVal) || c == fVal {
					return true
				}
			case "phone":
				if c == "phone:"+fVal || c == fVal {
					return true
				}
			default:
				if strings.Contains(fVal, ":") {
					if c == fVal {
						return true
					}
				} else if c == fVal || strings.HasSuffix(c, ":"+fVal) {
					return true
				}
			}
		}
	}
	return false
}
