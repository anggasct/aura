package connector

import (
	"bytes"
	"encoding/json"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

var (
	ownerPattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,38}$`)
	repoPattern   = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`)
	shaPattern    = regexp.MustCompile(`^[0-9a-f]{40}$`)
	refPattern    = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,255}$`)
	branchPattern = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,200}$`)
	loginPattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}$`)
)

type repoRef struct {
	owner string
	name  string
}

func (r repoRef) path() string {
	return "/repos/" + url.PathEscape(r.owner) + "/" + url.PathEscape(r.name)
}

func (r repoRef) full() string {
	return r.owner + "/" + r.name
}

func parseRepo(raw string) (repoRef, error) {
	owner, name, ok := strings.Cut(raw, "/")
	if !ok || strings.Contains(name, "/") {
		return repoRef{}, fail(CodeInvalidArgument)
	}
	if !ownerPattern.MatchString(owner) || !repoPattern.MatchString(name) {
		return repoRef{}, fail(CodeInvalidArgument)
	}
	if name == "." || name == ".." {
		return repoRef{}, fail(CodeInvalidArgument)
	}
	return repoRef{owner: owner, name: name}, nil
}

func validateNumber(n int) error {
	if n < 1 || n > maxNumber {
		return fail(CodeInvalidArgument)
	}
	return nil
}

func validateSHA(sha string) error {
	if !shaPattern.MatchString(sha) {
		return fail(CodeInvalidArgument)
	}
	return nil
}

func validateRefSegments(raw string) ([]string, error) {
	if strings.HasPrefix(raw, "/") || strings.HasSuffix(raw, "/") || strings.Contains(raw, "//") || strings.Contains(raw, "..") {
		return nil, fail(CodeInvalidArgument)
	}
	segments := strings.Split(raw, "/")
	for _, seg := range segments {
		if seg == "" || seg == "." || seg == ".." {
			return nil, fail(CodeInvalidArgument)
		}
	}
	return segments, nil
}

func validateRef(raw string) (string, error) {
	if !refPattern.MatchString(raw) {
		return "", fail(CodeInvalidArgument)
	}
	segments, err := validateRefSegments(raw)
	if err != nil {
		return "", err
	}
	escaped := make([]string, 0, len(segments))
	for _, seg := range segments {
		escaped = append(escaped, url.PathEscape(seg))
	}
	return strings.Join(escaped, "/"), nil
}

func validateBranch(raw string) error {
	if !branchPattern.MatchString(raw) {
		return fail(CodeInvalidArgument)
	}
	_, err := validateRefSegments(raw)
	return err
}

func validateHead(raw string) error {
	if raw == "" || len(raw) > 256 {
		return fail(CodeInvalidArgument)
	}
	if owner, branch, hasColon := strings.Cut(raw, ":"); hasColon {
		if strings.Contains(branch, ":") || !ownerPattern.MatchString(owner) {
			return fail(CodeInvalidArgument)
		}
		return validateBranch(branch)
	}
	return validateBranch(raw)
}

func validateLogin(raw string) error {
	if !loginPattern.MatchString(raw) {
		return fail(CodeInvalidArgument)
	}
	return nil
}

func hasControlByte(raw string, allowWhitespace bool) bool {
	for i := range len(raw) {
		b := raw[i]
		if b == 0x7f {
			return true
		}
		if b < 0x20 {
			if allowWhitespace && (b == '\t' || b == '\r' || b == '\n') {
				continue
			}
			return true
		}
	}
	return false
}

func validateLabels(labels []string) error {
	if len(labels) > maxInputLabels {
		return fail(CodeInvalidArgument)
	}
	for _, label := range labels {
		if label == "" || len(label) > maxInputLabelBytes || !utf8.ValidString(label) {
			return fail(CodeInvalidArgument)
		}
		if strings.Contains(label, ",") || hasControlByte(label, false) {
			return fail(CodeInvalidArgument)
		}
	}
	return nil
}

func validateTitle(raw string) error {
	if raw == "" || len(raw) > maxWriteTitleBytes || !utf8.ValidString(raw) {
		return fail(CodeInvalidArgument)
	}
	if strings.TrimSpace(raw) == "" || hasControlByte(raw, false) {
		return fail(CodeInvalidArgument)
	}
	return nil
}

func validateBody(raw string, required bool) error {
	if len(raw) > maxWriteBodyBytes || !utf8.ValidString(raw) || hasControlByte(raw, true) {
		return fail(CodeInvalidArgument)
	}
	if required && strings.TrimSpace(raw) == "" {
		return fail(CodeInvalidArgument)
	}
	return nil
}

func validateMergeMethod(method string) error {
	switch method {
	case "merge", "squash", "rebase":
		return nil
	default:
		return fail(CodeInvalidArgument)
	}
}

func validateIdempotencyKey(key string) error {
	if key == "" || len(key) > maxIdempotencyKeyBytes {
		return fail(CodeInvalidArgument)
	}
	for i := range len(key) {
		if key[i] < 0x21 || key[i] > 0x7e {
			return fail(CodeInvalidArgument)
		}
	}
	return nil
}

func validateEnum(value string, allowed ...string) error {
	if !slices.Contains(allowed, value) {
		return fail(CodeInvalidArgument)
	}
	return nil
}

func truncateUTF8(text string, limit int) (string, bool) {
	if !utf8.ValidString(text) {
		text = strings.ToValidUTF8(text, "\uFFFD")
	}
	if len(text) <= limit {
		return text, false
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut], true
}

func boundString(text string, limit int) string {
	out, _ := truncateUTF8(text, limit)
	return out
}

func decodeArguments(raw json.RawMessage, target any, allowed ...string) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		trimmed = []byte(`{}`)
	}
	if err := inspectTopLevelObject(trimmed, allowed); err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fail(CodeInvalidArgument)
	}
	if _, err := decoder.Token(); err != io.EOF {
		return fail(CodeInvalidArgument)
	}
	return nil
}

func inspectTopLevelObject(raw []byte, allowed []string) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return fail(CodeInvalidArgument)
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return fail(CodeInvalidArgument)
	}
	seenExact := make(map[string]struct{}, len(allowed))
	seenFold := make(map[string]struct{}, len(allowed))
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return fail(CodeInvalidArgument)
		}
		key, ok := keyTok.(string)
		if !ok || !slices.Contains(allowed, key) {
			return fail(CodeInvalidArgument)
		}
		lower := strings.ToLower(key)
		if _, dup := seenExact[key]; dup {
			return fail(CodeInvalidArgument)
		}
		if _, dup := seenFold[lower]; dup {
			return fail(CodeInvalidArgument)
		}
		seenExact[key] = struct{}{}
		seenFold[lower] = struct{}{}
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return fail(CodeInvalidArgument)
		}
	}
	endTok, err := dec.Token()
	if err != nil {
		return fail(CodeInvalidArgument)
	}
	if endDelim, ok := endTok.(json.Delim); !ok || endDelim != '}' {
		return fail(CodeInvalidArgument)
	}
	if _, err := dec.Token(); err != io.EOF {
		return fail(CodeInvalidArgument)
	}
	return nil
}
