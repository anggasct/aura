package egress

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

type stubResolver struct {
	ips map[string][]net.IP
	err error
}

func (r stubResolver) LookupIP(_ context.Context, host string) ([]net.IP, error) {
	if r.err != nil {
		return nil, r.err
	}
	return r.ips[host], nil
}

func TestValidateIPBlocksPrivateMappedAndMetadata(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		ip    string
		allow bool
	}{
		{"public v4", "93.184.216.34", true},
		{"public v6", "2606:2800:220:1:248:1893:25c8:1946", true},
		{"loopback v4", "127.0.0.1", false},
		{"loopback v6", "::1", false},
		{"ipv4 mapped loopback", "::ffff:127.0.0.1", false},
		{"ipv4 mapped private", "::ffff:10.0.0.5", false},
		{"ipv4 mapped metadata", "::ffff:169.254.169.254", false},
		{"rfc1918", "192.168.1.10", false},
		{"ula v6", "fd12:3456:789a::1", false},
		{"cloud metadata v4", "169.254.169.254", false},
		{"cloud metadata v6", "fd00:ec2::254", false},
		{"cgnat", "100.64.0.1", false},
		{"unspecified", "0.0.0.0", false},
		{"multicast", "224.0.0.1", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := ValidateIP(net.ParseIP(tc.ip))
			if tc.allow && err != nil {
				t.Fatalf("ValidateIP(%s) = %v, want nil", tc.ip, err)
			}
			if !tc.allow && !fault.HasCode(err, ErrorCodeEgressDenied) {
				t.Fatalf("ValidateIP(%s) = %v, want %s", tc.ip, err, ErrorCodeEgressDenied)
			}
		})
	}
}

func TestResolveAndValidateHost(t *testing.T) {
	t.Parallel()
	resolver := stubResolver{ips: map[string][]net.IP{
		"public.example": {net.ParseIP("93.184.216.34"), net.ParseIP("93.184.216.35")},
		"mixed.example":  {net.ParseIP("93.184.216.34"), net.ParseIP("10.0.0.1")},
		"mapped.example": {net.ParseIP("::ffff:127.0.0.1")},
	}}

	t.Run("public multi-answer succeeds", func(t *testing.T) {
		t.Parallel()
		ips, err := ResolveAndValidateHost(t.Context(), "public.example.", resolver)
		if err != nil {
			t.Fatalf("ResolveAndValidateHost: %v", err)
		}
		if len(ips) != 2 {
			t.Fatalf("got %d ips, want 2", len(ips))
		}
	})

	t.Run("public literal IP skips DNS", func(t *testing.T) {
		t.Parallel()
		ips, err := ResolveAndValidateHost(t.Context(), "93.184.216.34", stubResolver{})
		if err != nil || len(ips) != 1 || ips[0].String() != "93.184.216.34" {
			t.Fatalf("got (%v, %v), want [93.184.216.34]", ips, err)
		}
	})

	denied := []struct {
		name string
		host string
	}{
		{"empty", ""},
		{"whitespace", " public.example "},
		{"bracketed", "[::1]"},
		{"ipv6 zone id", "fe80::1%eth0"},
		{"literal loopback", "127.0.0.1"},
		{"literal mapped loopback", "::ffff:127.0.0.1"},
		{"mixed public and private DNS", "mixed.example"},
		{"mapped loopback DNS", "mapped.example"},
		{"no answers", "empty.example"},
	}
	for _, tc := range denied {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := ResolveAndValidateHost(t.Context(), tc.host, resolver); !fault.HasCode(err, ErrorCodeEgressDenied) {
				t.Fatalf("host %q err = %v, want %s", tc.host, err, ErrorCodeEgressDenied)
			}
		})
	}
}

func TestDialPinnedRejectsInvalidPortAndBlockedTarget(t *testing.T) {
	t.Parallel()
	if _, _, err := DialPinned(t.Context(), "tcp", "93.184.216.34", 0, stubResolver{}, time.Second); !fault.HasCode(err, ErrorCodeEgressDenied) {
		t.Fatalf("port 0 err = %v, want %s", err, ErrorCodeEgressDenied)
	}
	if _, _, err := DialPinned(t.Context(), "tcp", "127.0.0.1", 443, stubResolver{}, time.Second); !fault.HasCode(err, ErrorCodeEgressDenied) {
		t.Fatalf("loopback err = %v, want %s", err, ErrorCodeEgressDenied)
	}
}
