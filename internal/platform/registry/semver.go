package registry

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	MaxVersionLength = 64
	maxSkillIDRunes  = 64
)

type ArtifactKind string

const (
	KindPlugin ArtifactKind = "plugin"
	KindSkill  ArtifactKind = "skill"
)

var (
	pluginIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,47}$`)
	skillIDPattern  = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,62}[a-z0-9])?$`)
	semVerPattern   = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-((0|[1-9][0-9]*|[0-9]*[a-zA-Z-][0-9a-zA-Z-]*)(\.(0|[1-9][0-9]*|[0-9]*[a-zA-Z-][0-9a-zA-Z-]*))*))?(\+[0-9a-zA-Z-]+(\.[0-9a-zA-Z-]+)*)?$`)
)

func ValidPluginID(id string) bool {
	return pluginIDPattern.MatchString(id)
}

func ValidSkillID(id string) bool {
	return utf8.RuneCountInString(id) <= maxSkillIDRunes && skillIDPattern.MatchString(id) && !strings.Contains(id, "--")
}

func ValidSemVer(version string) bool {
	return len(version) <= MaxVersionLength && semVerPattern.MatchString(version)
}

func ParseRef(raw string, kind ArtifactKind) (id, version string, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, "/\\ \t\r\n") {
		return "", "", errorf(ErrorCodeRefInvalid, "invalid registry reference %q", raw)
	}
	idPart, verPart, hasAt := strings.Cut(trimmed, "@")
	switch kind {
	case KindPlugin:
		if !ValidPluginID(idPart) {
			return "", "", errorf(ErrorCodeRefInvalid, "invalid plugin id %q", idPart)
		}
	case KindSkill:
		if !ValidSkillID(idPart) {
			return "", "", errorf(ErrorCodeRefInvalid, "invalid skill id %q", idPart)
		}
	default:
		return "", "", errorf(ErrorCodeRefInvalid, "unsupported artifact kind %q", kind)
	}
	if hasAt {
		if verPart == "" || !ValidSemVer(verPart) {
			return "", "", errorf(ErrorCodeRefInvalid, "invalid version %q in registry reference", verPart)
		}
		return idPart, verPart, nil
	}
	return idPart, "", nil
}

type parsedSemVer struct {
	major int64
	minor int64
	patch int64
	pre   []string
}

func parseSemVer(v string) (parsedSemVer, error) {
	if !ValidSemVer(v) {
		return parsedSemVer{}, errorf(ErrorCodeRefInvalid, "invalid semver %q", v)
	}
	coreAndPre, _, _ := strings.Cut(v, "+")
	core, preRaw, hasPre := strings.Cut(coreAndPre, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return parsedSemVer{}, errorf(ErrorCodeRefInvalid, "invalid semver %q", v)
	}
	maj, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return parsedSemVer{}, errorf(ErrorCodeRefInvalid, "invalid semver major %q", v)
	}
	minV, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return parsedSemVer{}, errorf(ErrorCodeRefInvalid, "invalid semver minor %q", v)
	}
	pat, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil {
		return parsedSemVer{}, errorf(ErrorCodeRefInvalid, "invalid semver patch %q", v)
	}
	out := parsedSemVer{major: maj, minor: minV, patch: pat}
	if hasPre {
		out.pre = strings.Split(preRaw, ".")
	}
	return out, nil
}

func CompareSemVer(a, b string) (int, error) {
	pa, err := parseSemVer(a)
	if err != nil {
		return 0, err
	}
	pb, err := parseSemVer(b)
	if err != nil {
		return 0, err
	}
	if pa.major != pb.major {
		return cmpInt64(pa.major, pb.major), nil
	}
	if pa.minor != pb.minor {
		return cmpInt64(pa.minor, pb.minor), nil
	}
	if pa.patch != pb.patch {
		return cmpInt64(pa.patch, pb.patch), nil
	}
	switch {
	case len(pa.pre) == 0 && len(pb.pre) == 0:
		return 0, nil
	case len(pa.pre) == 0:
		return 1, nil
	case len(pb.pre) == 0:
		return -1, nil
	}
	limit := min(len(pa.pre), len(pb.pre))
	for i := range limit {
		if pa.pre[i] == pb.pre[i] {
			continue
		}
		ai, aNum := parseAllDigits(pa.pre[i])
		bi, bNum := parseAllDigits(pb.pre[i])
		switch {
		case aNum && bNum:
			return cmpInt64(ai, bi), nil
		case aNum && !bNum:
			return -1, nil
		case !aNum && bNum:
			return 1, nil
		default:
			if pa.pre[i] < pb.pre[i] {
				return -1, nil
			}
			return 1, nil
		}
	}
	return cmpInt64(int64(len(pa.pre)), int64(len(pb.pre))), nil
}

func cmpInt64(a, b int64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

func parseAllDigits(s string) (int64, bool) {
	if s == "" {
		return 0, false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}
