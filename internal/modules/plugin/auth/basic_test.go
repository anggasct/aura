package auth

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"slices"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
)

type mapSecretResolver map[string]string

func (m mapSecretResolver) ResolveSecret(_ context.Context, ref string) (string, error) {
	val, ok := m[ref]
	if !ok {
		return "", errors.New("missing")
	}
	return val, nil
}

func TestBasicAuthStrategyAuthorizeRedactionAndValidation(t *testing.T) {
	t.Parallel()
	redactor := &testBrowserRedactor{}
	reg, err := NewRegistry(&Options{
		Dir: t.TempDir(),
		Secrets: mapSecretResolver{
			"env://DAV_USER":  "alice\r\n",
			"env://DAV_PASS":  " super-secret-pass \n",
			"env://SHORT_PW":  "1234",
			"env://COLON_USR": "bad:user",
			"env://CTRL_PW":   "bad\x00pass",
		},
		HTTPClient: http.DefaultClient,
		Redactor:   redactor,
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	strategy, err := reg.Strategy(&Spec{
		PluginID:          "caldav",
		Kind:              KindBasic,
		UsernameSecretRef: "env://DAV_USER",
		PasswordSecretRef: "env://DAV_PASS",
	})
	if err != nil {
		t.Fatalf("Strategy: %v", err)
	}
	if err := strategy.Ready(t.Context()); err != nil {
		t.Fatalf("Ready: %v", err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://dav.example.com/", http.NoBody)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if err := strategy.Authorize(t.Context(), req); err != nil {
		t.Fatalf("Authorize: %v", err)
	}
	wantEncoded := base64.StdEncoding.EncodeToString([]byte("alice: super-secret-pass "))
	if got := req.Header.Get("Authorization"); got != "Basic "+wantEncoded {
		t.Fatalf("Authorization = %q, want %q", got, "Basic "+wantEncoded)
	}
	if !slices.Contains(redactor.values, wantEncoded) || !slices.Contains(redactor.values, "Basic "+wantEncoded) || !slices.Contains(redactor.values, " super-secret-pass ") {
		t.Fatalf("redactor values = %v, missing encoded/password secrets", redactor.values)
	}
	if slices.Contains(redactor.values, "alice") {
		t.Fatalf("redactor must not register raw username: %v", redactor.values)
	}

	shortRedactor := &testBrowserRedactor{}
	shortReg, err := NewRegistry(&Options{
		Dir: t.TempDir(),
		Secrets: mapSecretResolver{
			"env://DAV_USER": "alice",
			"env://SHORT_PW": "true",
		},
		HTTPClient: http.DefaultClient,
		Redactor:   shortRedactor,
	})
	if err != nil {
		t.Fatalf("NewRegistry short: %v", err)
	}
	shortStrat, err := shortReg.Strategy(&Spec{
		PluginID:          "caldav",
		Kind:              KindBasic,
		UsernameSecretRef: "env://DAV_USER",
		PasswordSecretRef: "env://SHORT_PW",
	})
	if err != nil {
		t.Fatalf("short Strategy: %v", err)
	}
	if err := shortStrat.Ready(t.Context()); err != nil {
		t.Fatalf("short Ready: %v", err)
	}
	shortEncoded := base64.StdEncoding.EncodeToString([]byte("alice:true"))
	if !slices.Contains(shortRedactor.values, shortEncoded) || slices.Contains(shortRedactor.values, "true") {
		t.Fatalf("short password redaction = %v, want encoded only", shortRedactor.values)
	}

	colonStrat, err := reg.Strategy(&Spec{
		PluginID:          "caldav",
		Kind:              KindBasic,
		UsernameSecretRef: "env://COLON_USR",
		PasswordSecretRef: "env://DAV_PASS",
	})
	if err != nil {
		t.Fatalf("colon Strategy: %v", err)
	}
	if err := colonStrat.Ready(t.Context()); !fault.HasCode(err, ErrInvalid) {
		t.Fatalf("colon username Ready = %v, want %s", err, ErrInvalid)
	}

	ctrlStrat, err := reg.Strategy(&Spec{
		PluginID:          "caldav",
		Kind:              KindBasic,
		UsernameSecretRef: "env://DAV_USER",
		PasswordSecretRef: "env://CTRL_PW",
	})
	if err != nil {
		t.Fatalf("ctrl Strategy: %v", err)
	}
	if err := ctrlStrat.Ready(t.Context()); !fault.HasCode(err, ErrInvalid) {
		t.Fatalf("control password Ready = %v, want %s", err, ErrInvalid)
	}
}
