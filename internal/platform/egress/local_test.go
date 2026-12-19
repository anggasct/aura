package egress

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
)

type localTestResolver struct {
	ips map[string][]net.IP
}

func (r localTestResolver) LookupIP(_ context.Context, host string) ([]net.IP, error) {
	return r.ips[host], nil
}

func TestValidateLocalBaseURL(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	goodSock := filepath.Join(tmpDir, "good.sock")
	if err := os.WriteFile(goodSock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	badSock := filepath.Join(tmpDir, "bad.sock")
	if err := os.WriteFile(badSock, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name     string
		raw      string
		allowLAN bool
		wantErr  bool
	}{
		{name: "loopback ipv4 http", raw: "http://127.0.0.1:11434/v1", allowLAN: false, wantErr: false},
		{name: "loopback ipv6 http", raw: "http://[::1]:11434/v1", allowLAN: false, wantErr: false},
		{name: "localhost http", raw: "http://localhost:11434/v1", allowLAN: false, wantErr: false},
		{name: "lan ipv4 http denied without flag", raw: "http://192.168.1.50:11434/v1", allowLAN: false, wantErr: true},
		{name: "lan ipv4 http allowed with flag", raw: "http://192.168.1.50:11434/v1", allowLAN: true, wantErr: false},
		{name: "lan ula ipv6 http allowed with flag", raw: "http://[fd12:3456::1]:11434/v1", allowLAN: true, wantErr: false},
		{name: "public ip rejected even with allowLAN", raw: "https://8.8.8.8/v1", allowLAN: true, wantErr: true},
		{name: "cloud metadata ip rejected", raw: "http://169.254.169.254/latest", allowLAN: true, wantErr: true},
		{name: "public host rejected", raw: "https://api.openai.com/v1", allowLAN: true, wantErr: true},
		{name: "lan hostname allowed with flag", raw: "http://ollama.local:11434/v1", allowLAN: true, wantErr: false},
		{name: "unix socket 0600 allowed", raw: "unix://" + goodSock, allowLAN: false, wantErr: false},
		{name: "unix socket 0644 rejected", raw: "unix://" + badSock, allowLAN: false, wantErr: true},
		{name: "unix socket nonexistent path allowed at config time", raw: "unix://" + filepath.Join(tmpDir, "future.sock"), allowLAN: false, wantErr: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := ValidateLocalBaseURL(tc.raw, tc.allowLAN)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ValidateLocalBaseURL(%q, %v) err=%v, wantErr=%v", tc.raw, tc.allowLAN, err, tc.wantErr)
			}
		})
	}
}

func TestNewLocalDialContextBlocksDNSRebinding(t *testing.T) {
	t.Parallel()

	resolver := localTestResolver{
		ips: map[string][]net.IP{
			"rebind.local": {net.ParseIP("127.0.0.1"), net.ParseIP("93.184.216.34")},
			"public.local": {net.ParseIP("8.8.8.8")},
		},
	}

	dial := NewLocalDialContext(true, resolver)
	if _, err := dial(t.Context(), "tcp", "rebind.local:11434"); !fault.HasCode(err, ErrorCodeEgressDenied) {
		t.Fatalf("expected egress_denied for mixed public/loopback DNS rebinding, got %v", err)
	}
	if _, err := dial(t.Context(), "tcp", "public.local:11434"); !fault.HasCode(err, ErrorCodeEgressDenied) {
		t.Fatalf("expected egress_denied for public IP resolution, got %v", err)
	}
	if _, err := dial(t.Context(), "tcp", "169.254.169.254:80"); !fault.HasCode(err, ErrorCodeEgressDenied) {
		t.Fatalf("expected egress_denied for cloud metadata IP, got %v", err)
	}
}
