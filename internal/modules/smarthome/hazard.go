package smarthome

import (
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxFriendlyNameRunes = 128
	maxStateRunes        = 128
	maxAttributesBytes   = 8 << 10
)

var (
	entityIDPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}\.[a-z0-9_]{1,128}$`)
	domainPattern   = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	servicePattern  = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
)

func IsValidEntityID(id string) bool {
	return entityIDPattern.MatchString(id)
}

func IsValidDomain(domain string) bool {
	return domainPattern.MatchString(domain)
}

func IsValidService(service string) bool {
	return servicePattern.MatchString(service)
}

func entityDomain(entityID string) string {
	dom, _, ok := strings.Cut(entityID, ".")
	if !ok {
		return ""
	}
	return dom
}

func IsValidHazardClass(c HazardClass) bool {
	switch c {
	case HazardInformational, HazardReversibleEnv, HazardSecurityCritical, HazardPhysicalIrreversible:
		return true
	default:
		return false
	}
}

func hazardRank(c HazardClass) int {
	switch c {
	case HazardInformational:
		return 0
	case HazardReversibleEnv:
		return 1
	case HazardSecurityCritical:
		return 2
	case HazardPhysicalIrreversible:
		return 3
	default:
		return 2
	}
}

func IsHighHazard(c HazardClass) bool {
	return c == HazardSecurityCritical || c == HazardPhysicalIrreversible
}

func ComputeHazardFloor(domain, deviceClass string) HazardClass {
	dom := strings.ToLower(strings.TrimSpace(domain))
	dc := strings.ToLower(strings.TrimSpace(deviceClass))
	switch dom {
	case "lock", "alarm_control_panel", "camera", "siren":
		return HazardSecurityCritical
	case "cover":
		switch dc {
		case "blind", "curtain", "shade", "shutter", "awning":
			return HazardReversibleEnv
		default:
			return HazardSecurityCritical
		}
	case "valve", "water_heater":
		return HazardPhysicalIrreversible
	case "switch", "outlet":
		switch dc {
		case "heater", "heat_source", "appliance", "circuit":
			return HazardPhysicalIrreversible
		default:
			return HazardReversibleEnv
		}
	case "climate", "script", "scene":
		return HazardReversibleEnv
	case "light", "media_player", "fan", "humidifier", "vacuum",
		"input_boolean", "input_number", "input_select":
		return HazardReversibleEnv
	case "sensor", "binary_sensor", "person", "zone", "weather", "sun", "device_tracker":
		return HazardInformational
	default:
		return HazardSecurityCritical
	}
}

func DefaultHazardClass(domain, deviceClass string) HazardClass {
	dom := strings.ToLower(strings.TrimSpace(domain))
	if dom == "script" || dom == "scene" {
		return HazardSecurityCritical
	}
	return ComputeHazardFloor(dom, deviceClass)
}

func ValidateHazardClass(floor, target HazardClass) error {
	if !IsValidHazardClass(floor) || !IsValidHazardClass(target) {
		return errorf(ErrorCodeInvalidArgument, "invalid hazard class")
	}
	if hazardRank(target) < hazardRank(floor) {
		return errorf(ErrorCodeHazardDowngradeDenied, "cannot downgrade hazard class %q below immutable floor %q", target, floor)
	}
	return nil
}

func EffectiveActuationHazard(entity *EntityRecord, service string, data map[string]any, comfortMinC, comfortMaxC float64) HazardClass {
	if entity == nil {
		return HazardSecurityCritical
	}
	effective := entity.HazardClass
	if hazardRank(entity.HazardFloor) > hazardRank(effective) {
		effective = entity.HazardFloor
	}
	if strings.EqualFold(entity.Domain, "climate") {
		if climateExceedsComfortBounds(service, data, comfortMinC, comfortMaxC) {
			return HazardPhysicalIrreversible
		}
	}
	return effective
}

func climateExceedsComfortBounds(service string, data map[string]any, minC, maxC float64) bool {
	svc := strings.ToLower(strings.TrimSpace(service))
	if svc == "set_aux_heat" {
		if aux, ok := extractBool(data["aux_heat"]); ok && aux {
			return true
		}
	}
	if mode, ok := data["hvac_mode"].(string); ok {
		m := strings.ToLower(strings.TrimSpace(mode))
		if m == "aux_heat" || m == "emergency_heat" {
			return true
		}
	}
	for _, key := range []string{"temperature", "target_temp_high", "target_temp_low"} {
		if raw, exists := data[key]; exists {
			temp, ok := extractFloat(raw)
			if !ok || math.IsNaN(temp) || math.IsInf(temp, 0) {
				return true
			}
			if temp < minC || temp > maxC {
				return true
			}
		}
	}
	return false
}

func extractFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		return f, err == nil
	default:
		return 0, false
	}
}

func extractBool(v any) (val, ok bool) {
	switch b := v.(type) {
	case bool:
		return b, true
	case string:
		parsed, err := strconv.ParseBool(strings.TrimSpace(b))
		return parsed, err == nil
	default:
		return false, false
	}
}

func DeriveExpectedState(domain, service string, data map[string]any) string {
	dom := strings.ToLower(strings.TrimSpace(domain))
	svc := strings.ToLower(strings.TrimSpace(service))
	switch dom {
	case "light", "switch", "fan", "humidifier", "input_boolean", "siren":
		switch svc {
		case "turn_on":
			return "on"
		case "turn_off":
			return "off"
		}
	case "lock":
		switch svc {
		case "lock":
			return "locked"
		case "unlock":
			return "unlocked"
		case "open":
			return "open"
		}
	case "cover":
		switch svc {
		case "open_cover":
			return "open"
		case "close_cover":
			return "closed"
		}
	case "valve":
		switch svc {
		case "open_valve":
			return "open"
		case "close_valve":
			return "closed"
		}
	case "alarm_control_panel":
		switch svc {
		case "alarm_disarm":
			return "disarmed"
		case "alarm_arm_home":
			return "armed_home"
		case "alarm_arm_away":
			return "armed_away"
		case "alarm_arm_night":
			return "armed_night"
		}
	case "climate":
		if svc == "set_hvac_mode" {
			if mode, ok := data["hvac_mode"].(string); ok {
				return strings.TrimSpace(mode)
			}
		}
	case "input_select":
		if svc == "select_option" {
			if opt, ok := data["option"].(string); ok {
				return strings.TrimSpace(opt)
			}
		}
	case "script", "scene":
		return ""
	}
	return ""
}

func SanitizeUntrustedText(raw string, maxRunes int) string {
	if raw == "" {
		return ""
	}
	valid := strings.ToValidUTF8(raw, "")
	var b strings.Builder
	b.Grow(len(valid))
	count := 0
	for _, r := range valid {
		if isForbiddenControlOrBidi(r) {
			continue
		}
		if maxRunes > 0 && count >= maxRunes {
			break
		}
		b.WriteRune(r)
		count++
	}
	return strings.TrimSpace(b.String())
}

func isForbiddenControlOrBidi(r rune) bool {
	if r == '\t' || r == ' ' {
		return false
	}
	if unicode.IsControl(r) {
		return true
	}
	switch {
	case r >= 0x202A && r <= 0x202E:
		return true
	case r >= 0x2066 && r <= 0x2069:
		return true
	case r == 0x200E || r == 0x200F || r == 0x061C:
		return true
	case r == utf8.RuneError:
		return true
	}
	return false
}

func SanitizeAttributesJSON(attrs map[string]any) (cleaned map[string]any, encoded string) {
	if len(attrs) == 0 {
		return map[string]any{}, "{}"
	}
	cleaned = make(map[string]any, len(attrs))
	for k, v := range attrs {
		ck := SanitizeUntrustedText(k, 64)
		if ck == "" {
			continue
		}
		cleaned[ck] = sanitizeAttributeValue(v, 0)
	}
	raw, err := json.Marshal(cleaned)
	if err != nil || len(raw) > maxAttributesBytes {
		reduced := make(map[string]any)
		for _, keep := range []string{"friendly_name", "device_class", "unit_of_measurement", "battery", "battery_level", "temperature", "current_temperature", "hvac_mode", "brightness"} {
			if val, ok := cleaned[keep]; ok {
				reduced[keep] = val
			}
		}
		fallback, ferr := json.Marshal(reduced)
		if ferr != nil || len(fallback) > maxAttributesBytes {
			return map[string]any{}, "{}"
		}
		return reduced, string(fallback)
	}
	return cleaned, string(raw)
}

func sanitizeAttributeValue(v any, depth int) any {
	if depth > 4 {
		return nil
	}
	switch val := v.(type) {
	case string:
		return SanitizeUntrustedText(val, 256)
	case []any:
		limit := min(len(val), 32)
		out := make([]any, 0, limit)
		for i := range limit {
			out = append(out, sanitizeAttributeValue(val[i], depth+1))
		}
		return out
	case map[string]any:
		out := make(map[string]any, min(len(val), 32))
		count := 0
		for k, inner := range val {
			if count >= 32 {
				break
			}
			ck := SanitizeUntrustedText(k, 64)
			if ck == "" {
				continue
			}
			out[ck] = sanitizeAttributeValue(inner, depth+1)
			count++
		}
		return out
	default:
		return val
	}
}
