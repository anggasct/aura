package egress

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
)

type switchingResolver struct {
	calls atomic.Int32
	first []net.IP
	next  []net.IP
}

func (r *switchingResolver) LookupIP(_ context.Context, _ string) ([]net.IP, error) {
	if r.calls.Add(1) == 1 {
		return r.first, nil
	}
	return r.next, nil
}

func TestParseAICheckEndpointRules(t *testing.T) {
	cases := []struct {
		name               string
		raw                string
		wantErr            bool
		wantHost           string
		wantLoopback       bool
		wantRFC1918        bool
		wantPrivateConsent bool
	}{
		{
			name:               "localhost rewritten to 127.0.0.1",
			raw:                "http://localhost:11434/v1",
			wantHost:           "127.0.0.1",
			wantLoopback:       true,
			wantPrivateConsent: true,
		},
		{
			name:               "literal ipv4 loopback https",
			raw:                "https://127.0.0.1:8443/v1",
			wantHost:           "127.0.0.1",
			wantLoopback:       true,
			wantPrivateConsent: true,
		},
		{
			name:               "literal ipv6 loopback",
			raw:                "http://[::1]:11434/v1",
			wantHost:           "::1",
			wantLoopback:       true,
			wantPrivateConsent: true,
		},
		{
			name:               "rfc1918 10.x http",
			raw:                "http://10.0.0.5:11434/v1",
			wantHost:           "10.0.0.5",
			wantRFC1918:        true,
			wantPrivateConsent: true,
		},
		{
			name:               "rfc1918 172.16.x https",
			raw:                "https://172.16.4.20:8443/v1",
			wantHost:           "172.16.4.20",
			wantRFC1918:        true,
			wantPrivateConsent: true,
		},
		{
			name:               "rfc1918 192.168.x http",
			raw:                "http://192.168.1.50:11434/v1",
			wantHost:           "192.168.1.50",
			wantRFC1918:        true,
			wantPrivateConsent: true,
		},
		{
			name:     "public https hostname",
			raw:      "https://api.example.com/v1",
			wantHost: "api.example.com",
		},
		{
			name:    "plain http hostname rejected",
			raw:     "http://llm.home.lan/v1",
			wantErr: true,
		},
		{
			name:    "cgnat rejected",
			raw:     "https://100.64.0.10:8443/v1",
			wantErr: true,
		},
		{
			name:    "cgnat http rejected",
			raw:     "http://100.100.100.100:8080/v1",
			wantErr: true,
		},
		{
			name:    "cloud metadata rejected",
			raw:     "http://169.254.169.254/latest",
			wantErr: true,
		},
		{
			name:    "public plain http literal ip rejected",
			raw:     "http://93.184.216.34/v1",
			wantErr: true,
		},
		{
			name:    "literal ipv6 ula rejected",
			raw:     "https://[fd00::1]:8443/v1",
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ep, err := ParseAICheckEndpoint(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ParseAICheckEndpoint(%q) succeeded (%+v), want error", tc.raw, ep)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseAICheckEndpoint(%q) unexpected error: %v", tc.raw, err)
			}
			if ep.Host != tc.wantHost || ep.IsLoopback != tc.wantLoopback || ep.IsRFC1918 != tc.wantRFC1918 || ep.RequiresPrivateConsent != tc.wantPrivateConsent {
				t.Fatalf("got %+v, want host=%q loopback=%v rfc1918=%v consent=%v", ep, tc.wantHost, tc.wantLoopback, tc.wantRFC1918, tc.wantPrivateConsent)
			}
		})
	}
}

func TestAICheckClientBlocksDNSRebindingToPrivateIPWithoutConsent(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatalf("SplitHostPort: %v", err)
	}
	ep, err := ParseAICheckEndpoint("https://rebind.example.com:" + port + "/v1")
	if err != nil {
		t.Fatalf("ParseAICheckEndpoint: %v", err)
	}

	resolver := &switchingResolver{
		first: []net.IP{net.ParseIP("127.0.0.1")},
		next:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	tr, ok := srv.Client().Transport.(*http.Transport)
	if !ok {
		t.Fatal("expected *http.Transport")
	}
	client, err := NewAICheckClientWithTLS(ep, false, resolver, tr.TLSClientConfig.RootCAs)
	if err != nil {
		t.Fatalf("NewAICheckClientWithTLS: %v", err)
	}

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, ep.URL()+"/models", http.NoBody)
	if err != nil {
		t.Fatalf("NewRequestWithContext: %v", err)
	}
	resp, doErr := client.Do(req)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(doErr, ErrPrivateEndpointNotAllowed) {
		t.Fatalf("expected ErrPrivateEndpointNotAllowed, got %v", doErr)
	}
	if hits.Load() != 0 {
		t.Fatalf("private endpoint received %d requests, want 0", hits.Load())
	}

	rebindResolver := &switchingResolver{
		first: []net.IP{net.ParseIP("93.184.216.34")},
		next:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	clientRebind, err := NewAICheckClientWithTLS(ep, false, rebindResolver, tr.TLSClientConfig.RootCAs)
	if err != nil {
		t.Fatalf("NewAICheckClientWithTLS(rebind): %v", err)
	}
	_, _ = resolveAICheckDestination(t.Context(), ep, false, rebindResolver)
	req2, err := http.NewRequestWithContext(t.Context(), http.MethodGet, ep.URL()+"/models", http.NoBody)
	if err != nil {
		t.Fatalf("NewRequestWithContext: %v", err)
	}
	resp2, doErr2 := clientRebind.Do(req2)
	if resp2 != nil {
		_ = resp2.Body.Close()
	}
	if !errors.Is(doErr2, ErrPrivateEndpointNotAllowed) {
		t.Fatalf("expected ErrPrivateEndpointNotAllowed on second lookup rebind, got %v", doErr2)
	}
	if hits.Load() != 0 {
		t.Fatalf("private endpoint received %d requests after rebind, want 0", hits.Load())
	}
}

func TestValidateLocalBaseURLAllowsRFC1918HTTPSWithoutAllowLAN(t *testing.T) {
	if err := ValidateLocalBaseURL("https://192.168.1.50:8443/v1", false); err != nil {
		t.Fatalf("expected https RFC1918 to pass without allow_lan_local_http: %v", err)
	}
	if err := ValidateLocalBaseURL("https://10.0.0.9:8443/v1", false); err != nil {
		t.Fatalf("expected https 10.x RFC1918 to pass without allow_lan_local_http: %v", err)
	}
	if err := ValidateLocalBaseURL("http://192.168.1.50:11434/v1", false); err == nil {
		t.Fatal("expected plain http RFC1918 without allow_lan_local_http to fail")
	}
	if err := ValidateLocalBaseURL("http://192.168.1.50:11434/v1", true); err != nil {
		t.Fatalf("expected plain http RFC1918 with allow_lan_local_http=true to pass: %v", err)
	}
}

func TestAICheckEndpointCanonicalURLOmitsDefaultPorts(t *testing.T) {
	cases := []struct {
		raw           string
		wantCanonical string
		wantAuthority string
	}{
		{
			raw:           "https://api.example.com/v1",
			wantCanonical: "https://api.example.com/v1",
			wantAuthority: "api.example.com:443",
		},
		{
			raw:           "https://api.example.com:443/v1",
			wantCanonical: "https://api.example.com/v1",
			wantAuthority: "api.example.com:443",
		},
		{
			raw:           "https://api.example.com:8443/v1",
			wantCanonical: "https://api.example.com:8443/v1",
			wantAuthority: "api.example.com:8443",
		},
		{
			raw:           "http://192.168.1.50/v1",
			wantCanonical: "http://192.168.1.50/v1",
			wantAuthority: "192.168.1.50:80",
		},
		{
			raw:           "http://192.168.1.50:11434/v1",
			wantCanonical: "http://192.168.1.50:11434/v1",
			wantAuthority: "192.168.1.50:11434",
		},
		{
			raw:           "http://[::1]/v1",
			wantCanonical: "http://[::1]/v1",
			wantAuthority: "[::1]:80",
		},
	}
	for _, tc := range cases {
		ep, err := ParseAICheckEndpoint(tc.raw)
		if err != nil {
			t.Fatalf("ParseAICheckEndpoint(%q): %v", tc.raw, err)
		}
		if ep.CanonicalURL() != tc.wantCanonical {
			t.Fatalf("CanonicalURL(%q) = %q, want %q", tc.raw, ep.CanonicalURL(), tc.wantCanonical)
		}
		if ep.Authority() != tc.wantAuthority {
			t.Fatalf("Authority(%q) = %q, want %q", tc.raw, ep.Authority(), tc.wantAuthority)
		}
	}
}

func TestAICheckRejectsDNSResolvedIPv6ULAEvenWhenPrivateAllowed(t *testing.T) {
	ep, err := ParseAICheckEndpoint("https://ula.example.com/v1")
	if err != nil {
		t.Fatalf("ParseAICheckEndpoint: %v", err)
	}
	resolver := &switchingResolver{
		first: []net.IP{net.ParseIP("fd00::1")},
		next:  []net.IP{net.ParseIP("fd00::1")},
	}
	for _, allowPrivate := range []bool{false, true} {
		client, err := NewAICheckClient(ep, allowPrivate, resolver)
		if err != nil {
			t.Fatalf("NewAICheckClient(allowPrivate=%v): %v", allowPrivate, err)
		}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, ep.CanonicalURL()+"/models", http.NoBody)
		if err != nil {
			t.Fatalf("NewRequestWithContext: %v", err)
		}
		resp, doErr := client.Do(req)
		if resp != nil {
			_ = resp.Body.Close()
		}
		if doErr == nil {
			t.Fatalf("allowPrivate=%v: expected DNS-resolved IPv6 ULA to be rejected", allowPrivate)
		}
		if errors.Is(doErr, ErrPrivateEndpointNotAllowed) {
			t.Fatalf("allowPrivate=%v: expected ErrorCodeEgressDenied, not ErrPrivateEndpointNotAllowed: %v", allowPrivate, doErr)
		}
		if !fault.HasCode(doErr, ErrorCodeEgressDenied) {
			t.Fatalf("allowPrivate=%v: expected ErrorCodeEgressDenied, got %v", allowPrivate, doErr)
		}
	}
}
