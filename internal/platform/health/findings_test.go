package health

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCapabilityDownBlocksReadiness(t *testing.T) {
	ready := NewReadiness()
	ready.SetStarted()

	cases := []struct {
		name      string
		component string
		status    Status
		wantReady bool
		wantCode  string
	}{
		{
			name:      "prefixed capability down blocks readiness",
			component: ComponentCapability + "/exec-linux",
			status:    StatusDown,
			wantReady: false,
			wantCode:  "capability/exec-linux.capability_unavailable",
		},
		{
			name:      "exact capability down blocks readiness",
			component: ComponentCapability,
			status:    StatusDown,
			wantReady: false,
			wantCode:  "capability.capability_unavailable",
		},
		{
			name:      "prefixed capability degraded does not block",
			component: ComponentCapability + "/exec-linux",
			status:    StatusDegraded,
			wantReady: true,
			wantCode:  ProbeCodeReadyDegraded,
		},
		{
			name:      "prefixed capability up is ready",
			component: ComponentCapability + "/exec-linux",
			status:    StatusUp,
			wantReady: true,
			wantCode:  ProbeCodeReady,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ok, code := ready.Probe([]Finding{{
				Component: tc.component,
				Code:      "capability_unavailable",
				Status:    tc.status,
			}})
			if ok != tc.wantReady || code != tc.wantCode {
				t.Fatalf("Probe() = (%v, %q), want (%v, %q)", ok, code, tc.wantReady, tc.wantCode)
			}
		})
	}
}

func TestFindingsHandlerSanitizesDeduplicatesAndEnforcesMethods(t *testing.T) {
	t1 := time.Date(2026, time.November, 30, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(10 * time.Second)
	t3 := t1.Add(20 * time.Second)

	canaries := []string{
		"sk-canary-secret-value",
		"https://internal.example.invalid/feed",
		"owner@private.example",
		"my-secret-collection",
		"custom-mcp-server-id",
		"/var/lib/aura/secret.db",
	}

	findings := []Finding{
		{
			ID:          "custom-mcp-server-id",
			Component:   "mcp",
			Scope:       "my-secret-collection",
			Code:        "mcp_server_unavailable",
			Status:      StatusDegraded,
			Severity:    SeverityWarning,
			Detail:      "sk-canary-secret-value https://internal.example.invalid/feed",
			Remediation: "check-mcp",
			FirstSeen:   t2,
			LastSeen:    t2,
			CheckedAt:   t2,
		},
		{
			ID:          "custom-mcp-server-id-2",
			Component:   "mcp",
			Scope:       "owner@private.example",
			Code:        "mcp_server_unavailable",
			Status:      StatusDegraded,
			Severity:    "",
			Detail:      "/var/lib/aura/secret.db",
			Remediation: "check-mcp",
			FirstSeen:   t1,
			LastSeen:    t3,
			CheckedAt:   t3,
		},
		{
			ID:          "sandbox-up",
			Component:   ComponentSandbox,
			Scope:       ScopeLocal,
			Code:        "ok",
			Status:      StatusUp,
			Detail:      "cgroup_root=aura.service",
			Remediation: RemediationReviewSandbox,
			FirstSeen:   t1,
			LastSeen:    t2,
			CheckedAt:   t2,
		},
	}

	ready := NewReadiness()
	ready.SetStarted()
	handler := FindingsHandler(ready, func(context.Context) []Finding { return findings }, "v1.2.3", func() time.Time { return t3 })

	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), method, "/findings", http.NoBody)
		handler(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s status = %d, want 405", method, rec.Code)
		}
		if allow := rec.Header().Get("Allow"); allow != "GET, HEAD" {
			t.Errorf("%s Allow = %q, want GET, HEAD", method, allow)
		}
	}

	headRec := httptest.NewRecorder()
	handler(headRec, httptest.NewRequestWithContext(t.Context(), http.MethodHead, "/findings", http.NoBody))
	if headRec.Code != http.StatusOK || headRec.Body.Len() != 0 {
		t.Fatalf("HEAD /findings = %d body %d bytes, want 200 empty", headRec.Code, headRec.Body.Len())
	}
	if headRec.Header().Get("Cache-Control") != "no-store" || headRec.Header().Get("Content-Type") != "application/json" {
		t.Errorf("HEAD headers = %+v", headRec.Header())
	}

	getRec := httptest.NewRecorder()
	handler(getRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/findings", http.NoBody))
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /findings status = %d, want 200", getRec.Code)
	}
	raw := getRec.Body.String()
	for _, canary := range canaries {
		if strings.Contains(raw, canary) {
			t.Errorf("GET /findings leaked canary %q: %s", canary, raw)
		}
	}
	for _, forbidden := range []string{`"detail"`, `"scope"`, `"id"`} {
		if strings.Contains(raw, forbidden) {
			t.Errorf("GET /findings exposed forbidden field %s: %s", forbidden, raw)
		}
	}

	var decoded FindingsBody
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		t.Fatalf("unmarshal findings body: %v", err)
	}
	if decoded.Status != ProbeStatusReady || decoded.Code != ProbeCodeReadyDegraded || decoded.Version != "v1.2.3" {
		t.Fatalf("decoded header = %+v", decoded)
	}
	if len(decoded.Findings) != 2 {
		t.Fatalf("len(findings) = %d, want 2 deduplicated entries: %+v", len(decoded.Findings), decoded.Findings)
	}
	mcp := decoded.Findings[0]
	if mcp.Component != "mcp" || !mcp.FirstSeen.Equal(t1) || !mcp.LastSeen.Equal(t3) || !mcp.CheckedAt.Equal(t3) || mcp.Remediation != "check-mcp" {
		t.Errorf("deduplicated mcp finding = %+v", mcp)
	}
	sb := decoded.Findings[1]
	if sb.Component != ComponentSandbox || sb.Remediation != "" || sb.Severity != SeverityInfo {
		t.Errorf("sandbox up finding = %+v, want empty remediation and info severity", sb)
	}

	emptyRec := httptest.NewRecorder()
	emptyHandler := FindingsHandler(ready, func(context.Context) []Finding { return nil }, "", func() time.Time { return t3 })
	emptyHandler(emptyRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/findings", http.NoBody))
	if !strings.Contains(emptyRec.Body.String(), `"findings":[]`) {
		t.Errorf("empty /findings = %s, want [] not null", emptyRec.Body.String())
	}
}

func TestLiveFindingsClientRejectsRedirectsOversizedAndNonOK(t *testing.T) {
	t.Run("offline or empty listen skips", func(t *testing.T) {
		if _, ok := LiveFindings(t.Context(), true, "127.0.0.1:1"); ok {
			t.Fatal("offline LiveFindings returned ok")
		}
		if _, ok := LiveFindings(t.Context(), false, ""); ok {
			t.Fatal("empty listen LiveFindings returned ok")
		}
	})

	t.Run("rejects redirect", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/other", http.StatusFound)
		}))
		defer srv.Close()
		if _, ok := LiveFindings(t.Context(), false, strings.TrimPrefix(srv.URL, "http://")); ok {
			t.Fatal("LiveFindings followed a redirect")
		}
	})

	t.Run("rejects oversized body", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"status":"ready","code":"ready","findings":[],"pad":"`+strings.Repeat("a", maxProbeResponseBytes)+`"}`)
		}))
		defer srv.Close()
		if _, ok := LiveFindings(t.Context(), false, strings.TrimPrefix(srv.URL, "http://")); ok {
			t.Fatal("LiveFindings accepted an oversized response")
		}
	})

	t.Run("rejects 404 and empty status", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/findings" {
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
		if _, ok := LiveFindings(t.Context(), false, strings.TrimPrefix(srv.URL, "http://")); ok {
			t.Fatal("LiveFindings accepted 404")
		}
	})

	t.Run("maps projected findings to daemon scope", func(t *testing.T) {
		now := time.Now().UTC().Truncate(time.Second)
		got := ProbeFindingsToFindings([]ProbeFinding{
			{Component: ComponentSandbox, Code: "ok", Status: StatusUp, CheckedAt: now},
			{Component: "mcp", Code: "mcp_server_unavailable", Status: StatusDegraded, Remediation: "check-mcp", CheckedAt: now},
		})
		if len(got) != 2 {
			t.Fatalf("len = %d, want 2", len(got))
		}
		if got[0].Scope != ScopeDaemon || got[0].Detail != "verified by running daemon" || got[0].Severity != SeverityInfo {
			t.Errorf("up finding = %+v", got[0])
		}
		if got[1].Scope != ScopeDaemon || got[1].Detail != "reported by running daemon" || got[1].Severity != SeverityWarning || got[1].ID != "mcp/mcp_server_unavailable" {
			t.Errorf("degraded finding = %+v", got[1])
		}
	})
}
