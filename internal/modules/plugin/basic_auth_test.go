package plugin

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

func TestParseManifestBasicAuthValidationAndSummary(t *testing.T) {
	t.Parallel()
	validConnector := `api_version: aura.plugin/v1
id: caldav-home
version: 0.1.0
name: CalDAV Home
description: Self-hosted calendar and tasks
capabilities: []
tools:
  - name: list_calendars
    description: List calendars
    tier: read
egress:
  - dav.example.com:8443
secrets:
  - name: username
    ref: env://AURA_CALDAV_USERNAME
  - name: password
    ref: env://AURA_CALDAV_PASSWORD
auth:
  kind: basic
  username_secret: username
  password_secret: password
  hosts:
    - dav.example.com:8443
backend:
  kind: connector
  command: ./bin/caldav
  args: ["--base-url", "https://dav.example.com:8443/"]
`
	m, err := ParseManifest([]byte(validConnector))
	if err != nil {
		t.Fatalf("ParseManifest valid basic connector: %v", err)
	}
	if summary := authSummary(&m.Auth); !strings.Contains(summary, "basic (username username, password password, credential sent to dav.example.com:8443)") {
		t.Fatalf("authSummary = %q", summary)
	}

	validMCP := `api_version: aura.plugin/v1
id: dav-mcp
version: 0.1.0
name: DAV MCP
description: Streamable HTTP MCP with basic auth
capabilities: []
tools:
  - name: ping
    description: Ping
    tier: read
egress:
  - mcp.example.com
secrets:
  - name: username
    ref: env://MCP_USER
  - name: password
    ref: env://MCP_PASS
auth:
  kind: basic
  username_secret: username
  password_secret: password
backend:
  kind: mcp
  transport: streamable_http
  url: https://mcp.example.com/mcp
`
	if _, err := ParseManifest([]byte(validMCP)); err != nil {
		t.Fatalf("ParseManifest valid basic streamable_http: %v", err)
	}

	badCases := []struct {
		name string
		yaml string
	}{
		{
			"same username and password secret",
			strings.Replace(validConnector, "password_secret: password", "password_secret: username", 1),
		},
		{
			"missing auth.hosts on connector",
			strings.Replace(validConnector, "  hosts:\n    - dav.example.com:8443\n", "", 1),
		},
		{
			"auth.hosts forbidden on streamable_http",
			strings.Replace(validMCP, "  password_secret: password\n", "  password_secret: password\n  hosts:\n    - mcp.example.com\n", 1),
		},
		{
			"basic fields rejected on auth.kind none",
			strings.Replace(strings.Replace(validConnector, "  kind: basic\n", "  kind: none\n", 1), "  hosts:\n    - dav.example.com:8443\n", "", 1),
		},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := ParseManifest([]byte(tc.yaml)); !fault.HasCode(err, ErrManifestInvalid) {
				t.Fatalf("ParseManifest(%s) = %v, want %s", tc.name, err, ErrManifestInvalid)
			}
		})
	}
}

func TestBasicAuthActiveSecretValuesAndInvalidReadiness(t *testing.T) {
	t.Setenv("AURA_TEST_BASIC_USER", "bob\n")
	t.Setenv("AURA_TEST_BASIC_PASS", " pass-with-spaces-123 \r\n")

	db := sqlitetest.OpenMigrated(t, Schema())
	dataRoot := t.TempDir()
	broker, err := toolbroker.New(&toolbroker.Options{HostCapabilities: capabilitytest.Host(t)})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	bundleDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(bundleDir, ManifestFile), []byte(`api_version: aura.plugin/v1
id: caldav-test
version: 0.1.0
name: CalDAV Test
description: Self-hosted calendar
capabilities: []
tools:
  - name: list_calendars
    description: List calendars
    tier: read
egress:
  - dav.example.com
secrets:
  - name: username
    ref: env://AURA_TEST_BASIC_USER
  - name: password
    ref: env://AURA_TEST_BASIC_PASS
auth:
  kind: basic
  username_secret: username
  password_secret: password
  hosts:
    - dav.example.com
backend:
  kind: connector
  command: ./caldav-bin
`), 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(bundleDir, "caldav-bin"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatalf("write bin: %v", err)
	}

	svc, err := OpenService(db, dataRoot, broker, nil)
	if err != nil {
		t.Fatalf("OpenService: %v", err)
	}
	inst, err := svc.Install(t.Context(), bundleDir)
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if _, err := svc.Approve(t.Context(), inst.ID, inst.Digest); err != nil {
		t.Fatalf("Approve: %v", err)
	}

	secrets := svc.ActiveSecretValues(t.Context())
	wantEncoded := base64.StdEncoding.EncodeToString([]byte("bob: pass-with-spaces-123 "))
	if !slices.Contains(secrets, wantEncoded) || !slices.Contains(secrets, "Basic "+wantEncoded) || !slices.Contains(secrets, " pass-with-spaces-123 ") {
		t.Fatalf("ActiveSecretValues = %v, want encoded + password", secrets)
	}
	if slices.Contains(secrets, "bob") {
		t.Fatalf("ActiveSecretValues must not include raw username: %v", secrets)
	}

	t.Setenv("AURA_TEST_BASIC_USER", "bad:colon")
	plan, err := svc.Plan(t.Context())
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if len(plan.Held) != 1 || plan.Held[0].Code != ErrAuthFailed || strings.Contains(plan.Held[0].Detail, "aura plugin login") {
		t.Fatalf("invalid basic credential held = %+v, want %s without login guidance", plan.Held, ErrAuthFailed)
	}
}

func TestHealthCheckerSuppressesLoginForNonInteractiveAuth(t *testing.T) {
	env := newTestEnv(t)
	checker := newCheckerForTest(t, env, &CheckerOptions{
		Runtime: func(context.Context) []RuntimeStatus {
			return []RuntimeStatus{
				{ID: "caldav", Auth: ErrAuthFailed, AuthKind: AuthBasic},
				{ID: "static", Auth: ErrAuthRequired, AuthKind: AuthStaticSecret},
				{ID: "gcal", Auth: ErrAuthRequired, AuthKind: AuthOAuth2},
			}
		},
	})
	findings := checker.Check(t.Context())
	if len(findings) != 3 {
		t.Fatalf("findings len = %d, want 3", len(findings))
	}
	for _, f := range findings {
		switch f.Scope {
		case "caldav", "static":
			if f.Remediation != RemediationReview || strings.Contains(f.Detail, "aura plugin login") {
				t.Fatalf("non-interactive auth finding = %+v, want %s without login prompt", f, RemediationReview)
			}
		case "gcal":
			if f.Remediation != RemediationLogin || !strings.Contains(f.Detail, "aura plugin login") {
				t.Fatalf("oauth finding = %+v, want %s with login prompt", f, RemediationLogin)
			}
		}
	}
}
