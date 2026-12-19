package avatar

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"strings"
)

var forbiddenManifestSubstrings = []string{
	"<script",
	"</script",
	"javascript:",
	"data:text/html",
	"eval(",
	"function(",
	"new function",
	"onerror=",
	"onload=",
}

func ValidateAgentID(raw string) (string, error) {
	id := strings.TrimSpace(raw)
	if id == "" || len(id) > MaxAgentIDBytes {
		return "", errorf(ErrorCodeInvalidArgument, "agent_id must be between 1 and 64 characters")
	}
	for i := range len(id) {
		c := id[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			continue
		}
		return "", errorf(ErrorCodeInvalidArgument, "agent_id contains unsupported characters")
	}
	if id[0] < 'a' || id[0] > 'z' {
		return "", errorf(ErrorCodeInvalidArgument, "agent_id must start with a lowercase letter")
	}
	return id, nil
}

func ParseAndValidateManifest(raw json.RawMessage) (RigManifest, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return RigManifest{}, errorf(ErrorCodeInvalidManifest, "rig manifest must not be empty")
	}
	if len(trimmed) > MaxManifestBytes {
		return RigManifest{}, errorf(ErrorCodeInvalidManifest, "rig manifest exceeds 32 KiB limit")
	}
	if bytes.IndexByte(trimmed, 0) >= 0 {
		return RigManifest{}, errorf(ErrorCodeInvalidManifest, "rig manifest must not contain null bytes")
	}
	lower := strings.ToLower(string(trimmed))
	for _, needle := range forbiddenManifestSubstrings {
		if strings.Contains(lower, needle) {
			return RigManifest{}, errorf(ErrorCodeInvalidManifest, "rig manifest contains disallowed executable content")
		}
	}

	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	var m RigManifest
	if err := dec.Decode(&m); err != nil {
		return RigManifest{}, wrapErr(ErrorCodeInvalidManifest, "rig manifest JSON is invalid", err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return RigManifest{}, errorf(ErrorCodeInvalidManifest, "rig manifest must contain a single JSON object")
	}
	if err := ValidateManifest(&m); err != nil {
		return RigManifest{}, err
	}
	return m, nil
}

func ValidateManifest(m *RigManifest) error {
	if m == nil {
		return errorf(ErrorCodeInvalidManifest, "rig manifest is required")
	}
	if strings.TrimSpace(m.Schema) != RigSchemaV1 {
		return errorf(ErrorCodeInvalidManifest, "rig manifest schema must be avatar_rig.v1")
	}
	if !isValidRigGeometry(m.Geometry) {
		return errorf(ErrorCodeInvalidManifest, "rig manifest geometry is unsupported")
	}
	if !isValidHexColor(m.Palette.Core) || !isValidHexColor(m.Palette.Shell) || !isValidHexColor(m.Palette.Rim) {
		return errorf(ErrorCodeInvalidManifest, "rig manifest palette colors must be #RRGGBB hex values")
	}
	if math.IsNaN(m.MotionScale) || math.IsInf(m.MotionScale, 0) || m.MotionScale < 0.0 || m.MotionScale > 2.0 {
		return errorf(ErrorCodeInvalidManifest, "rig manifest motion_scale must be between 0.0 and 2.0")
	}
	if math.IsNaN(m.VisemeGain) || math.IsInf(m.VisemeGain, 0) || m.VisemeGain < 0.0 || m.VisemeGain > 2.0 {
		return errorf(ErrorCodeInvalidManifest, "rig manifest viseme_gain must be between 0.0 and 2.0")
	}
	encoded, err := json.Marshal(m)
	if err != nil {
		return wrapErr(ErrorCodeInvalidManifest, "rig manifest failed serialization", err)
	}
	if len(encoded) > MaxManifestBytes {
		return errorf(ErrorCodeInvalidManifest, "rig manifest exceeds 32 KiB limit")
	}
	return nil
}

func isValidRigGeometry(geometry string) bool {
	switch strings.TrimSpace(geometry) {
	case PresetObsidianOrb,
		PresetCyanPrism,
		PresetTacticalHalo,
		PresetGeometricGlyph,
		PresetMinimalWaveform,
		PresetCustomStylized:
		return true
	default:
		return false
	}
}

func isValidHexColor(raw string) bool {
	if len(raw) != 7 || raw[0] != '#' {
		return false
	}
	for i := 1; i < 7; i++ {
		c := raw[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return false
		}
	}
	return true
}
