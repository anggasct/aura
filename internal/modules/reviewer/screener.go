package reviewer

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"

	"github.com/anggasct/aura/internal/platform/secret"
)

func screenReviewerInput(arguments json.RawMessage, previewLines []string, requestSummary string, secretValues []string, vault secret.Screen) error {
	forms := buildSecretForms(secretValues)
	texts := make([]string, 0, len(previewLines)+2)
	if len(arguments) > 0 {
		texts = append(texts, string(arguments))
	}
	if requestSummary != "" {
		texts = append(texts, requestSummary)
	}
	texts = append(texts, previewLines...)

	for _, text := range texts {
		if text == "" {
			continue
		}
		if _, matched := secret.MatchSensitive(text, vault); matched {
			return errf(ErrorCodeSecretDetected, "reviewer input holds sensitive content and failed closed")
		}
		if _, matched := secret.MatchCredentialPattern(text); matched {
			return errf(ErrorCodeSecretDetected, "reviewer input holds a credential pattern and failed closed")
		}
		if len(forms) > 0 && containsAnyForm([]byte(text), forms) {
			return errf(ErrorCodeSecretDetected, "reviewer input holds a configured secret and failed closed")
		}
	}
	return nil
}

func buildSecretForms(values []string) [][]byte {
	var forms [][]byte
	seen := map[string]struct{}{}
	add := func(s string) {
		if len(s) < 6 {
			return
		}
		if _, ok := seen[s]; ok {
			return
		}
		seen[s] = struct{}{}
		forms = append(forms, []byte(s))
	}
	for _, raw := range values {
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		add(v)
		add(base64.StdEncoding.EncodeToString([]byte(v)))
		add(base64.RawStdEncoding.EncodeToString([]byte(v)))
		add(base64.URLEncoding.EncodeToString([]byte(v)))
		add(base64.RawURLEncoding.EncodeToString([]byte(v)))
		add(url.QueryEscape(v))
	}
	return forms
}

func containsAnyForm(data []byte, forms [][]byte) bool {
	for _, form := range forms {
		if len(form) > 0 && bytes.Contains(data, form) {
			return true
		}
	}
	return false
}
