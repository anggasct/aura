package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/modules/plugin"
)

const cliPluginManifest = `api_version: aura.plugin/v1
id: demo
version: 1.0.0
name: Demo
description: A demo plugin.
capabilities: []
tools:
  - name: forecast
    description: Get a forecast.
    tier: read
egress: []
secrets: []
auth:
  kind: none
backend:
  kind: mcp
  transport: stdio
  command: ./server
`

func writeCLIPluginBundle(t *testing.T, manifest string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "plugin.yaml"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "server"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func runPluginCommand(t *testing.T, cfg string, args ...string) (string, error) {
	t.Helper()
	restoreDefaultLogger(t)
	cmd := NewRootCommand()
	out := &bytes.Buffer{}
	errOut := &bytes.Buffer{}
	cmd.SetOut(out)
	cmd.SetErr(errOut)
	fullArgs := append([]string{"plugin"}, args...)
	fullArgs = append(fullArgs, "--config", cfg)
	cmd.SetArgs(fullArgs)
	err := cmd.ExecuteContext(t.Context())
	return out.String(), err
}

func pluginDigestFromReview(t *testing.T, review string) string {
	t.Helper()
	match := regexp.MustCompile(`(?i)digest: ([0-9a-f]{64})`).FindStringSubmatch(review)
	if match == nil {
		t.Fatalf("review has no digest: %q", review)
	}
	return match[1]
}

func TestPluginCommandsInstallReviewApproveLifecycle(t *testing.T) {
	cfg := writeChildrenCLIConfig(t)
	if out, err := runPluginCommand(t, cfg, "list"); err != nil || len(strings.Split(strings.TrimSpace(out), "\n")) != 1 {
		t.Fatalf("empty list = %q, %v", out, err)
	}
	source := writeCLIPluginBundle(t, cliPluginManifest)
	out, err := runPluginCommand(t, cfg, "install", source)
	if err != nil || !strings.Contains(out, "id: demo") || !strings.Contains(out, "state: quarantined") {
		t.Fatalf("install = %q, %v", out, err)
	}
	if out, err := runPluginCommand(t, cfg, "install", source); err != nil || !strings.Contains(out, "unchanged: true") {
		t.Fatalf("reinstall = %q, %v", out, err)
	}
	review, err := runPluginCommand(t, cfg, "review", "demo")
	if err != nil {
		t.Fatalf("review: %v", err)
	}
	for _, want := range []string{"state: quarantined", "demo.forecast [read]: Get a forecast.", "backend: mcp"} {
		if !strings.Contains(review, want) {
			t.Fatalf("review lacks %q: %q", want, review)
		}
	}
	digest := pluginDigestFromReview(t, review)
	if _, err := runPluginCommand(t, cfg, "approve", "demo"); err == nil {
		t.Fatal("approve without a digest succeeded")
	}
	if _, err := runPluginCommand(t, cfg, "approve", "demo", "--digest", strings.Repeat("0", 16)); err == nil {
		t.Fatal("approve with a wrong digest succeeded")
	}
	if out, err := runPluginCommand(t, cfg, "list"); err != nil || !strings.Contains(out, "demo") || !strings.Contains(out, "quarantined") {
		t.Fatalf("list before approval = %q, %v", out, err)
	}
	preview, err := runPluginCommand(t, cfg, "approve", "demo", "--digest", digest[:16])
	if err != nil {
		t.Fatalf("approve preview = %q, %v", preview, err)
	}
	code := extractConfirmCodeFromLine(t, preview)
	if _, err := runPluginCommand(t, cfg, "approve", "demo", "--digest", digest[:16], "--apply", "AAAA-BBBB"); err == nil {
		t.Fatal("approve with wrong confirmation code succeeded")
	}
	if out, err := runPluginCommand(t, cfg, "approve", "demo", "--digest", digest[:16], "--apply", code); err != nil || !strings.Contains(out, "state: active") || !strings.Contains(out, "demo.forecast") {
		t.Fatalf("approve = %q, %v", out, err)
	}
	if accessEventCount(t, cfg, plugin.AuditActionApprove) != 1 {
		t.Fatal("approve left no owner-action event")
	}
	listed, err := runPluginCommand(t, cfg, "list", "--json")
	if err != nil {
		t.Fatalf("list json: %v", err)
	}
	var parsed struct {
		Rows []struct {
			ID              string `json:"id"`
			State           string `json:"state"`
			ApprovedVersion string `json:"approved_version"`
		} `json:"rows"`
	}
	if err := json.Unmarshal([]byte(listed), &parsed); err != nil || len(parsed.Rows) != 1 || parsed.Rows[0].State != "active" || parsed.Rows[0].ApprovedVersion != "1.0.0" {
		t.Fatalf("json list = %q, %v", listed, err)
	}
	if out, err := runPluginCommand(t, cfg, "disable", "demo"); err != nil || !strings.Contains(out, "state: disabled") {
		t.Fatalf("disable = %q, %v", out, err)
	}
	if accessEventCount(t, cfg, plugin.AuditActionDisable) != 1 {
		t.Fatal("disable left no owner-action event")
	}
	if out, _ := runPluginCommand(t, cfg, "list"); !strings.Contains(out, "demo") || !strings.Contains(out, "disabled") {
		t.Fatalf("list after disable = %q", out)
	}
}

func TestPluginRemoveDryRunKeepsEverythingUntilApply(t *testing.T) {
	cfg := writeChildrenCLIConfig(t)
	if _, err := runPluginCommand(t, cfg, "install", writeCLIPluginBundle(t, cliPluginManifest)); err != nil {
		t.Fatalf("install: %v", err)
	}
	bundle := filepath.Join(filepath.Dir(cfg), "plugins", "demo")
	if _, err := os.Stat(bundle); err != nil {
		t.Fatalf("bundle missing after install: %v", err)
	}
	out, err := runPluginCommand(t, cfg, "remove", "demo")
	if err != nil || !strings.Contains(out, "remove plugin: demo") {
		t.Fatalf("dry run = %q, %v", out, err)
	}
	if _, err := os.Stat(bundle); err != nil {
		t.Fatalf("dry run removed the bundle: %v", err)
	}
	if out, _ := runPluginCommand(t, cfg, "list"); !strings.Contains(out, "demo") {
		t.Fatalf("dry run removed the registry row: %q", out)
	}
	if accessEventCount(t, cfg, plugin.AuditActionRemove) != 0 {
		t.Fatal("dry run recorded an owner action")
	}
	if out, err := runPluginCommand(t, cfg, "remove", "demo", "--apply"); err != nil || !strings.Contains(out, "removed: true") {
		t.Fatalf("apply = %q, %v", out, err)
	}
	if _, err := os.Stat(bundle); !os.IsNotExist(err) {
		t.Fatalf("bundle still present: %v", err)
	}
	if out, _ := runPluginCommand(t, cfg, "list"); len(strings.Split(strings.TrimSpace(out), "\n")) != 1 {
		t.Fatalf("list after remove = %q", out)
	}
	if accessEventCount(t, cfg, plugin.AuditActionRemove) != 1 {
		t.Fatal("remove left no owner-action event")
	}
	if _, err := runPluginCommand(t, cfg, "remove", "demo", "--apply"); err == nil {
		t.Fatal("removing an unknown plugin succeeded")
	}
}

func TestPluginInstallRejectsBadBundlesWithoutCopying(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T) string
	}{
		{"malformed manifest", func(t *testing.T) string { return writeCLIPluginBundle(t, "not: [valid") }},
		{"unknown field", func(t *testing.T) string { return writeCLIPluginBundle(t, cliPluginManifest+"surprise: true\n") }},
		{"symlink in a subdirectory", func(t *testing.T) string {
			dir := writeCLIPluginBundle(t, cliPluginManifest)
			if err := os.Mkdir(filepath.Join(dir, "lib"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("/etc/passwd", filepath.Join(dir, "lib", "link")); err != nil {
				t.Fatal(err)
			}
			return dir
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := writeChildrenCLIConfig(t)
			if _, err := runPluginCommand(t, cfg, "install", tc.setup(t)); err == nil {
				t.Fatal("install succeeded")
			}
			entries, err := os.ReadDir(filepath.Join(filepath.Dir(cfg), "plugins"))
			if err == nil {
				for _, entry := range entries {
					if entry.Name() != ".lock" {
						t.Fatalf("install left %q behind", entry.Name())
					}
				}
			}
			if out, _ := runPluginCommand(t, cfg, "list"); len(strings.Split(strings.TrimSpace(out), "\n")) != 1 {
				t.Fatalf("rejected install registered a plugin: %q", out)
			}
		})
	}
}
