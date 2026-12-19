package omniws

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/multimodal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/coder/websocket"
)

type staticResolver struct {
	ips []net.IP
}

func (r staticResolver) LookupIP(_ context.Context, _ string) ([]net.IP, error) {
	return r.ips, nil
}

func TestOmniWSEgressAndSecretRefGuards(t *testing.T) {
	t.Run("rejects insecure ws scheme and private or metadata IPs", func(t *testing.T) {
		if _, err := New(&Config{
			Profile:     multimodal.AdapterOpenAIWS,
			EndpointURL: "ws://api.example.com/v1/realtime",
		}); !fault.HasCode(err, multimodal.ErrorCodeEgressDenied) {
			t.Fatalf("ws:// error = %v, want egress_denied", err)
		}

		if _, err := New(&Config{
			Profile:     multimodal.AdapterOpenAIWS,
			EndpointURL: "wss://user:pass@api.example.com/v1/realtime",
		}); !fault.HasCode(err, multimodal.ErrorCodeEgressDenied) {
			t.Fatalf("URL credentials error = %v, want egress_denied", err)
		}

		ssrfAdapter, err := New(&Config{
			Profile:     multimodal.AdapterOpenAIWS,
			EndpointURL: "wss://metadata.internal/v1/realtime",
			Resolver:    staticResolver{ips: []net.IP{net.ParseIP("169.254.169.254")}},
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if _, err := ssrfAdapter.OpenSession(t.Context(), &multimodal.SessionConfig{SessionID: "s1"}); !fault.HasCode(err, multimodal.ErrorCodeEgressDenied) {
			t.Fatalf("SSRF OpenSession error = %v, want egress_denied", err)
		}

		privateAdapter, err := New(&Config{
			Profile:     multimodal.AdapterOpenAIWS,
			EndpointURL: "wss://10.0.0.5/v1/realtime",
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if _, err := privateAdapter.OpenSession(t.Context(), &multimodal.SessionConfig{SessionID: "s2"}); !fault.HasCode(err, multimodal.ErrorCodeEgressDenied) {
			t.Fatalf("private IP OpenSession error = %v, want egress_denied", err)
		}
	})

	t.Run("rejects HTTP redirects", func(t *testing.T) {
		redirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://example.com/elsewhere", http.StatusFound)
		}))
		defer redirectSrv.Close()

		adapter, err := New(&Config{
			Profile:              multimodal.AdapterGenericOmniWS,
			EndpointURL:          "ws" + strings.TrimPrefix(redirectSrv.URL, "http"),
			AllowLoopback:        true,
			ReconnectMaxAttempts: 0,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		_, err = adapter.OpenSession(t.Context(), &multimodal.SessionConfig{SessionID: "s-redir"})
		if !fault.HasCode(err, multimodal.ErrorCodeEgressDenied) {
			t.Fatalf("redirect OpenSession error = %v, want egress_denied", err)
		}
	})

	t.Run("enforces secret.Ref without inline secrets", func(t *testing.T) {
		if _, err := secret.ParseRef("sk-inline-secret-not-allowed"); err == nil {
			t.Fatal("expected inline secret to be rejected by secret.ParseRef")
		}

		ref, err := secret.ParseRef("env://AURA_TEST_OMNI_API_KEY")
		if err != nil {
			t.Fatalf("ParseRef: %v", err)
		}
		var gotAuth string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			conn, aErr := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
			if aErr != nil {
				return
			}
			defer func() { _ = conn.Close(websocket.StatusNormalClosure, "ok") }()
			_, _, _ = conn.Read(r.Context())
		}))
		defer srv.Close()

		adapter, err := New(&Config{
			Profile:       multimodal.AdapterOpenAIWS,
			EndpointURL:   "ws" + strings.TrimPrefix(srv.URL, "http"),
			APIKeyRef:     ref,
			AllowLoopback: true,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		if _, err := adapter.OpenSession(t.Context(), &multimodal.SessionConfig{SessionID: "s-missing"}); !fault.HasCode(err, multimodal.ErrorCodeSecretUnavailable) {
			t.Fatalf("missing env secret error = %v, want secret_unavailable", err)
		}

		t.Setenv("AURA_TEST_OMNI_API_KEY", "test-secret-token-xyz")
		sess, err := adapter.OpenSession(t.Context(), &multimodal.SessionConfig{SessionID: "s-ok"})
		if err != nil {
			t.Fatalf("OpenSession with env secret: %v", err)
		}
		_ = sess.Close()
		if gotAuth != "Bearer test-secret-token-xyz" {
			t.Fatalf("Authorization header = %q, want Bearer token", gotAuth)
		}
	})

	t.Run("circuit breaker trips and recovers after cooldown", func(t *testing.T) {
		now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
		shouldAccept := false
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !shouldAccept {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			conn, aErr := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
			if aErr != nil {
				return
			}
			defer func() { _ = conn.Close(websocket.StatusNormalClosure, "ok") }()
			_, _, _ = conn.Read(r.Context())
		}))
		defer srv.Close()

		adapter, err := New(&Config{
			Profile:                multimodal.AdapterGenericOmniWS,
			EndpointURL:            "ws" + strings.TrimPrefix(srv.URL, "http"),
			AllowLoopback:          true,
			ReconnectMaxAttempts:   0,
			CircuitBreakerFailures: 2,
			CircuitBreakerCooldown: 30 * time.Second,
			Now:                    func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		for range 2 {
			_, oErr := adapter.OpenSession(t.Context(), &multimodal.SessionConfig{SessionID: "s-fail"})
			if oErr == nil {
				t.Fatal("expected dial failure")
			}
		}
		if adapter.CircuitState() != "open" {
			t.Fatalf("circuit state = %q, want open", adapter.CircuitState())
		}
		if _, err := adapter.OpenSession(t.Context(), &multimodal.SessionConfig{SessionID: "s-open"}); !fault.HasCode(err, multimodal.ErrorCodeCircuitOpen) {
			t.Fatalf("open circuit error = %v, want multimodal_circuit_open", err)
		}

		now = now.Add(31 * time.Second)
		shouldAccept = true
		sess, err := adapter.OpenSession(t.Context(), &multimodal.SessionConfig{SessionID: "s-recover"})
		if err != nil {
			t.Fatalf("OpenSession after cooldown: %v", err)
		}
		_ = sess.Close()
		if adapter.CircuitState() != "closed" {
			t.Fatalf("circuit state after recovery = %q, want closed", adapter.CircuitState())
		}
	})
}
