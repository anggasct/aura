package config

import (
	"os"
	"path/filepath"
	"testing"

	mcpserver "github.com/anggasct/aura/internal/modules/mcp/server"
	"github.com/anggasct/aura/internal/platform/fault"
)

func TestMCPServerConfigBansHostAndSecretOps(t *testing.T) {
	t.Parallel()

	writeYAML := func(t *testing.T, body string) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
		return p
	}

	t.Run("default allowlist passes validation", func(t *testing.T) {
		t.Parallel()
		p := writeYAML(t, "version: 1\nmcp_server:\n  enabled: true\n")
		res, err := Load(p)
		if err != nil {
			t.Fatalf("expected default mcp_server config to load cleanly, got %v", err)
		}
		if len(res.Config.MCPServer.AllowOperations) != 4 {
			t.Fatalf("expected 4 default allow_operations, got %v", res.Config.MCPServer.AllowOperations)
		}
	})

	cases := []struct {
		name string
		yaml string
		want mcpserver.ErrorCode
	}{
		{
			name: "rejects unknown operation",
			yaml: "version: 1\nmcp_server:\n  enabled: true\n  allow_operations:\n    - does.not.exist\n",
			want: mcpserver.ErrorCodeOperationForbidden,
		},
		{
			name: "rejects host exposure operation",
			yaml: "version: 1\nmcp_server:\n  enabled: true\n  allow_operations:\n    - mcp.serve\n",
			want: mcpserver.ErrorCodeOperationForbidden,
		},
		{
			name: "rejects secret output operation",
			yaml: "version: 1\nmcp_server:\n  enabled: true\n  allow_operations:\n    - apikey.create\n",
			want: mcpserver.ErrorCodeOperationForbidden,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := writeYAML(t, tc.yaml)
			_, err := Load(p)
			if err == nil {
				t.Fatalf("expected config load to fail for %s", tc.name)
			}
			if !fault.HasCode(err, tc.want) {
				t.Fatalf("expected error code %s, got %v", tc.want, err)
			}
		})
	}

	t.Run("rejects non-loopback http listen address without allow_non_loopback", func(t *testing.T) {
		t.Parallel()
		p := writeYAML(t, "version: 1\nchannels:\n  http:\n    enabled: true\n    listen_address: 0.0.0.0:8284\nmcp_server:\n  enabled: true\n  http_enabled: true\n  allow_non_loopback: false\n")
		if _, err := Load(p); err == nil {
			t.Fatal("expected non-loopback bind without allow_non_loopback to fail closed")
		}
		pAllowed := writeYAML(t, "version: 1\nchannels:\n  http:\n    enabled: true\n    listen_address: 0.0.0.0:8284\nmcp_server:\n  enabled: true\n  http_enabled: true\n  allow_non_loopback: true\n")
		if _, err := Load(pAllowed); err != nil {
			t.Fatalf("expected non-loopback bind with allow_non_loopback: true to pass, got %v", err)
		}
	})
}
