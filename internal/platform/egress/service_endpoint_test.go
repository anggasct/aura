package egress

import (
	"strings"
	"testing"
)

func TestParseServiceEndpointAcceptsValidEndpoints(t *testing.T) {
	tests := map[string]struct {
		raw      string
		want     ServiceEndpoint
		wantAuth string
		wantURL  string
	}{
		"remote https default port": {
			raw:      "https://API.Example.com/v1/",
			want:     ServiceEndpoint{Scheme: "https", Host: "api.example.com", Port: "443", Path: "/v1", Loopback: false},
			wantAuth: "api.example.com:443",
			wantURL:  "https://api.example.com:443/v1",
		},
		"remote https custom port": {
			raw:      "https://api.example.com:8443/v1/embed",
			want:     ServiceEndpoint{Scheme: "https", Host: "api.example.com", Port: "8443", Path: "/v1/embed", Loopback: false},
			wantAuth: "api.example.com:8443",
			wantURL:  "https://api.example.com:8443/v1/embed",
		},
		"ipv4 loopback http": {
			raw:      "http://127.0.0.1:11434/v1",
			want:     ServiceEndpoint{Scheme: "http", Host: "127.0.0.1", Port: "11434", Path: "/v1", Loopback: true},
			wantAuth: "127.0.0.1:11434",
			wantURL:  "http://127.0.0.1:11434/v1",
		},
		"ipv4 loopback https default port": {
			raw:      "https://127.0.0.1/v1",
			want:     ServiceEndpoint{Scheme: "https", Host: "127.0.0.1", Port: "443", Path: "/v1", Loopback: true},
			wantAuth: "127.0.0.1:443",
			wantURL:  "https://127.0.0.1:443/v1",
		},
		"ipv6 loopback http": {
			raw:      "http://[::1]:11434/v1",
			want:     ServiceEndpoint{Scheme: "http", Host: "::1", Port: "11434", Path: "/v1", Loopback: true},
			wantAuth: "[::1]:11434",
			wantURL:  "http://[::1]:11434/v1",
		},
		"ipv4 loopback default http port": {
			raw:      "http://127.0.0.1",
			want:     ServiceEndpoint{Scheme: "http", Host: "127.0.0.1", Port: "80", Path: "", Loopback: true},
			wantAuth: "127.0.0.1:80",
			wantURL:  "http://127.0.0.1:80",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := ParseServiceEndpoint(tc.raw)
			if err != nil {
				t.Fatalf("ParseServiceEndpoint(%q): %v", tc.raw, err)
			}
			if got != tc.want {
				t.Fatalf("endpoint = %+v, want %+v", got, tc.want)
			}
			if got.Authority() != tc.wantAuth {
				t.Errorf("Authority() = %q, want %q", got.Authority(), tc.wantAuth)
			}
			if got.URL() != tc.wantURL {
				t.Errorf("URL() = %q, want %q", got.URL(), tc.wantURL)
			}
		})
	}
}

func TestParseServiceEndpointRejectsLoopbackLookalikes(t *testing.T) {
	for _, raw := range []string{
		"http://localhost:11434/v1",
		"https://localhost/v1",
		"http://LOCALHOST/v1",
		"http://localhost./v1",
		"http://embed.localhost/v1",
		"http://127.0.0.2/v1",
		"http://127.1/v1",
		"http://[::ffff:127.0.0.1]/v1",
		"http://127.0.0.1./v1",
		"http://[0:0:0:0:0:0:0:1]/v1",
		"http://2130706433/v1",
		"http://0x7f.0.0.1/v1",
		"https://127.0.0.2/v1",
		"https://[::ffff:7f00:1]/v1",
		"http://[::1%25lo]/v1",
	} {
		t.Run(raw, func(t *testing.T) {
			if _, err := ParseServiceEndpoint(raw); err == nil {
				t.Fatalf("ParseServiceEndpoint(%q) succeeded, want error", raw)
			}
		})
	}
}

func TestParseServiceEndpointRejectsInvalidInputs(t *testing.T) {
	tests := map[string]struct {
		raw    string
		detail string
	}{
		"empty":                {raw: "", detail: "must be set"},
		"surrounding space":    {raw: " https://api.example.com/v1 ", detail: "surrounding whitespace"},
		"ftp scheme":           {raw: "ftp://api.example.com/v1", detail: "scheme must be http or https"},
		"missing host":         {raw: "https:///v1", detail: "must have a host"},
		"embedded credentials": {raw: "https://user:pw@api.example.com/v1", detail: "must not embed credentials"},
		"query string":         {raw: "https://api.example.com/v1?key=1", detail: "query or fragment"},
		"empty query":          {raw: "https://api.example.com/v1?", detail: "query or fragment"},
		"fragment":             {raw: "https://api.example.com/v1#x", detail: "query or fragment"},
		"plain http remote":    {raw: "http://api.example.com/v1", detail: "must use https"},
		"private literal":      {raw: "https://10.0.0.5/v1", detail: "not a permitted destination"},
		"metadata literal":     {raw: "https://169.254.169.254/v1", detail: "not a permitted destination"},
		"port zero":            {raw: "https://api.example.com:0/v1", detail: "port must be between"},
		"port above max":       {raw: "https://api.example.com:65536/v1", detail: "port must be between"},
		"leading zero port":    {raw: "https://api.example.com:0443/v1", detail: "port must be between"},
		"dot segment":          {raw: "https://api.example.com/a/../v1", detail: "path must be plain"},
		"encoded path":         {raw: "https://api.example.com/a%2Fb", detail: "path must be plain"},
		"double slash path":    {raw: "https://api.example.com/a//b", detail: "path must be plain"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := ParseServiceEndpoint(tc.raw)
			if err == nil || !strings.Contains(err.Error(), tc.detail) {
				t.Fatalf("ParseServiceEndpoint(%q) error = %v, want %q", tc.raw, err, tc.detail)
			}
		})
	}
}

func TestPrivateServiceEndpointParsing(t *testing.T) {
	accepted := map[string]struct {
		raw      string
		want     ServiceEndpoint
		wantAuth string
	}{
		"loopback ipv4 http": {
			raw:      "http://127.0.0.1:8888/search",
			want:     ServiceEndpoint{Scheme: "http", Host: "127.0.0.1", Port: "8888", Path: "/search", Loopback: true},
			wantAuth: "127.0.0.1:8888",
		},
		"loopback ipv6 http": {
			raw:      "http://[::1]:8888/search",
			want:     ServiceEndpoint{Scheme: "http", Host: "::1", Port: "8888", Path: "/search", Loopback: true},
			wantAuth: "[::1]:8888",
		},
		"loopback ipv4 https": {
			raw:      "https://127.0.0.1:8888/search",
			want:     ServiceEndpoint{Scheme: "https", Host: "127.0.0.1", Port: "8888", Path: "/search", Loopback: true},
			wantAuth: "127.0.0.1:8888",
		},
		"loopback ipv6 https": {
			raw:      "https://[::1]:8888/search",
			want:     ServiceEndpoint{Scheme: "https", Host: "::1", Port: "8888", Path: "/search", Loopback: true},
			wantAuth: "[::1]:8888",
		},
		"rfc1918 192.168 http": {
			raw:      "http://192.168.1.50:8080/search",
			want:     ServiceEndpoint{Scheme: "http", Host: "192.168.1.50", Port: "8080", Path: "/search", Private: true},
			wantAuth: "192.168.1.50:8080",
		},
		"rfc1918 10.x https": {
			raw:      "https://10.0.0.5/search",
			want:     ServiceEndpoint{Scheme: "https", Host: "10.0.0.5", Port: "443", Path: "/search", Private: true},
			wantAuth: "10.0.0.5:443",
		},
		"rfc1918 172.16 http": {
			raw:      "http://172.16.0.10:8080/search",
			want:     ServiceEndpoint{Scheme: "http", Host: "172.16.0.10", Port: "8080", Path: "/search", Private: true},
			wantAuth: "172.16.0.10:8080",
		},
		"ipv6 ula http": {
			raw:      "http://[fd00::10]:8080/search",
			want:     ServiceEndpoint{Scheme: "http", Host: "fd00::10", Port: "8080", Path: "/search", Private: true},
			wantAuth: "[fd00::10]:8080",
		},
		"lan hostname http": {
			raw:      "http://searx.home.arpa:8080/search",
			want:     ServiceEndpoint{Scheme: "http", Host: "searx.home.arpa", Port: "8080", Path: "/search", Private: true},
			wantAuth: "searx.home.arpa:8080",
		},
		"lan hostname https": {
			raw:      "https://SEARX.LAN/search",
			want:     ServiceEndpoint{Scheme: "https", Host: "searx.lan", Port: "443", Path: "/search", Private: true},
			wantAuth: "searx.lan:443",
		},
		"public literal https": {
			raw:      "https://93.184.216.34/search",
			want:     ServiceEndpoint{Scheme: "https", Host: "93.184.216.34", Port: "443", Path: "/search", Private: false},
			wantAuth: "93.184.216.34:443",
		},
	}
	for name, tc := range accepted {
		t.Run("accepts_"+name, func(t *testing.T) {
			got, err := ParsePrivateServiceEndpoint(tc.raw)
			if err != nil {
				t.Fatalf("ParsePrivateServiceEndpoint(%q): %v", tc.raw, err)
			}
			if got != tc.want {
				t.Fatalf("endpoint = %+v, want %+v", got, tc.want)
			}
			if got.Authority() != tc.wantAuth {
				t.Errorf("Authority() = %q, want %q", got.Authority(), tc.wantAuth)
			}
		})
	}

	rejected := []string{
		"http://localhost:8888/search",
		"http://127.0.0.2:8888/search",
		"http://127.1:8888/search",
		"http://169.254.169.254/latest/meta-data",
		"https://169.254.169.254/search",
		"http://169.254.169.253/search",
		"http://[fd00:ec2::254]/latest/meta-data",
		"https://[fd00:ec2::254]/search",
		"http://169.254.0.1/search",
		"http://[fe80::1]:8080/search",
		"http://0.0.0.0:8080/search",
		"http://[::]:8080/search",
		"http://224.0.0.1:8080/search",
		"http://100.64.0.1:8080/search",
		"http://93.184.216.34/search",
		"http://user:pw@192.168.1.50:8080/search",
		"http://192.168.1.50:8080/search?q=test",
		"http://192.168.1.50:8080/search#frag",
	}
	for _, raw := range rejected {
		t.Run("rejects_"+raw, func(t *testing.T) {
			if _, err := ParsePrivateServiceEndpoint(raw); err == nil {
				t.Fatalf("ParsePrivateServiceEndpoint(%q) succeeded, want error", raw)
			}
		})
	}
}
