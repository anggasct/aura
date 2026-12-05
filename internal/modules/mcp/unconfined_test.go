package mcp

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/anggasct/aura/internal/platform/configkit"
)

func TestUnconfinedAndWorkingDirConfigValidation(t *testing.T) {
	t.Parallel()

	base := ServerConfig{
		Name:           "claude_code",
		Transport:      TransportStdio,
		Command:        "/usr/bin/env",
		Args:           []string{"true"},
		WorkingDir:     "/tmp",
		Unconfined:     true,
		StartupTimeout: configkit.Duration(10 * time.Second),
		RequestTimeout: configkit.Duration(30 * time.Second),
		MaxMessageSize: DefaultMaxMessageSize,
	}
	if err := ValidateServer(&base, "servers[0]"); err != nil {
		t.Fatalf("valid unconfined stdio config rejected: %v", err)
	}

	relWD := base
	relWD.WorkingDir = "relative/path"
	if err := ValidateServer(&relWD, "servers[0]"); err == nil {
		t.Fatalf("relative working_dir should fail validation")
	}

	dirtyWD := base
	dirtyWD.WorkingDir = "/tmp/../etc"
	if err := ValidateServer(&dirtyWD, "servers[0]"); err == nil {
		t.Fatalf("unclean working_dir should fail validation")
	}

	nulWD := base
	nulWD.WorkingDir = "/tmp/bad\x00dir"
	if err := ValidateServer(&nulWD, "servers[0]"); err == nil {
		t.Fatalf("NUL working_dir should fail validation")
	}

	httpUnconfined := ServerConfig{
		Name:           "remote",
		Transport:      TransportStreamableHTTP,
		URL:            "https://mcp.example.com/mcp",
		Unconfined:     true,
		WorkingDir:     "/tmp",
		StartupTimeout: configkit.Duration(10 * time.Second),
		RequestTimeout: configkit.Duration(30 * time.Second),
		MaxMessageSize: DefaultMaxMessageSize,
	}
	err := ValidateServer(&httpUnconfined, "servers[0]")
	if err == nil || !strings.Contains(err.Error(), "unconfined") || !strings.Contains(err.Error(), "working_dir") {
		t.Fatalf("expected unconfined and working_dir errors on HTTP transport, got %v", err)
	}

	sseUnconfined := ServerConfig{
		Name:             "legacy",
		Transport:        TransportLegacySSE,
		URL:              "https://mcp.example.com/sse",
		CompatibilityAck: true,
		Unconfined:       true,
		WorkingDir:       "/tmp",
		StartupTimeout:   configkit.Duration(10 * time.Second),
		RequestTimeout:   configkit.Duration(30 * time.Second),
		MaxMessageSize:   DefaultMaxMessageSize,
	}
	sseErr := ValidateServer(&sseUnconfined, "servers[0]")
	if sseErr == nil || !strings.Contains(sseErr.Error(), "unconfined") || !strings.Contains(sseErr.Error(), "working_dir") {
		t.Fatalf("expected unconfined and working_dir errors on legacy_sse transport, got %v", sseErr)
	}
}

func TestTrustDigestChangesOnUnconfinedOrWorkingDir(t *testing.T) {
	t.Parallel()

	base := ServerConfig{
		Name:           "claude_code",
		Transport:      TransportStdio,
		Command:        "/usr/local/bin/claude",
		Args:           []string{"mcp", "serve"},
		StartupTimeout: configkit.Duration(10 * time.Second),
		RequestTimeout: configkit.Duration(30 * time.Second),
		MaxMessageSize: DefaultMaxMessageSize,
	}
	d0, err := ComputeTrustDigest(&base, nil)
	if err != nil {
		t.Fatalf("ComputeTrustDigest(base): %v", err)
	}

	unconf := base
	unconf.Unconfined = true
	d1, err := ComputeTrustDigest(&unconf, nil)
	if err != nil {
		t.Fatalf("ComputeTrustDigest(unconfined): %v", err)
	}
	if d0 == d1 {
		t.Fatalf("toggling unconfined must invalidate trust digest")
	}

	wd := unconf
	wd.WorkingDir = "/workspace"
	d2, err := ComputeTrustDigest(&wd, nil)
	if err != nil {
		t.Fatalf("ComputeTrustDigest(working_dir): %v", err)
	}
	if d1 == d2 {
		t.Fatalf("changing working_dir must invalidate trust digest")
	}
}

func TestBuildUnconfinedEnvFiltersHostSecrets(t *testing.T) {
	t.Setenv("AURA_SECRET_CANARY", "super-secret-value")
	t.Setenv("HOME", "/home/tester")

	env := buildUnconfinedEnv(map[string]string{
		"CUSTOM_FLAG": "1",
		"BAD=KEY":     "ignored",
	})
	joined := strings.Join(env, "\n")
	if strings.Contains(joined, "AURA_SECRET_CANARY") || strings.Contains(joined, "super-secret-value") {
		t.Fatalf("unconfined env leaked unrelated host secret: %v", env)
	}
	if !strings.Contains(joined, "HOME=/home/tester") {
		t.Fatalf("expected HOME in unconfined env: %v", env)
	}
	if !strings.Contains(joined, "CUSTOM_FLAG=1") {
		t.Fatalf("expected explicit CUSTOM_FLAG in unconfined env: %v", env)
	}
	if strings.Contains(joined, "BAD=KEY") {
		t.Fatalf("expected invalid env key to be skipped: %v", env)
	}
}

func TestUnconfinedMCPHelperProcess(t *testing.T) {
	if os.Getenv("AURA_TEST_UNCONFINED_MCP_HELPER") != "1" {
		return
	}
	srv := sdk.NewServer(&sdk.Implementation{Name: "fake-unconfined", Version: "1.0.0"}, nil)
	sdk.AddTool(srv, &sdk.Tool{
		Name:        "echo",
		Description: "Echo tool",
	}, func(_ context.Context, _ *sdk.CallToolRequest, in map[string]any) (*sdk.CallToolResult, map[string]any, error) {
		return nil, in, nil
	})
	_ = srv.Run(t.Context(), &sdk.StdioTransport{})
	os.Exit(0)
}

func TestUnconfinedStdioClientConnectAndDiscover(t *testing.T) {
	t.Parallel()

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	tmp := t.TempDir()

	cfg := &ServerConfig{
		Name:           "fake_unconfined",
		Transport:      TransportStdio,
		Command:        exe,
		Args:           []string{"-test.run=^TestUnconfinedMCPHelperProcess$"},
		WorkingDir:     tmp,
		Unconfined:     true,
		Environment:    map[string]string{"AURA_TEST_UNCONFINED_MCP_HELPER": "1"},
		StartupTimeout: configkit.Duration(10 * time.Second),
		RequestTimeout: configkit.Duration(10 * time.Second),
		MaxMessageSize: DefaultMaxMessageSize,
	}
	client, err := NewClient(cfg, nil)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer func() { _ = client.Close(t.Context()) }()

	if err := client.Connect(t.Context(), nil); err != nil {
		t.Fatalf("Connect(unconfined): %v", err)
	}
	tools, err := client.DiscoverTools(t.Context())
	if err != nil {
		t.Fatalf("DiscoverTools: %v", err)
	}
	if len(tools) != 1 || tools[0].Name != "echo" {
		t.Fatalf("discovered tools = %+v, want [echo]", tools)
	}
}
