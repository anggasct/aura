package delegation_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/delegation"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type staticHaltGate struct {
	halted atomic.Bool
}

func (g *staticHaltGate) IsHalted(_ context.Context, _ string) (bool, error) {
	return g.halted.Load(), nil
}

type recordingMeshRevoker struct {
	mu      sync.Mutex
	ownerID string
	grants  []string
}

func (r *recordingMeshRevoker) PublishDelegationRevocation(_ context.Context, ownerID string, revokedGrantIDs []string, _ time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ownerID = ownerID
	r.grants = append(r.grants, revokedGrantIDs...)
	return nil
}

type staticResolver struct {
	ips map[string][]net.IP
}

func (r staticResolver) LookupIP(_ context.Context, host string) ([]net.IP, error) {
	if ips, ok := r.ips[host]; ok {
		return ips, nil
	}
	return nil, net.UnknownNetworkError("host not found")
}

type hostRewriteTransport struct {
	target *url.URL
	base   http.RoundTripper
}

func (t *hostRewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	cloned := req.Clone(req.Context())
	cloned.URL.Scheme = t.target.Scheme
	cloned.URL.Host = t.target.Host
	return t.base.RoundTrip(cloned)
}

func openTestDB(t *testing.T, owners ...sqlite.SchemaOwner) *sql.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "delegation.db")
	db, err := sqlite.Open(t.Context(), path, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	migrations, err := sqlite.History(owners...)
	if err != nil {
		t.Fatalf("sqlite.History: %v", err)
	}
	if err := sqlite.Migrate(t.Context(), db, migrations); err != nil {
		t.Fatalf("sqlite.Migrate: %v", err)
	}
	return db
}

func newTestStore(t *testing.T, opts ...func(*delegation.StoreOptions)) (*delegation.Store, *sql.DB) {
	t.Helper()
	db := openTestDB(t, delegation.Schema())
	o := delegation.StoreOptions{
		DB:     db,
		Config: delegation.Default(),
		Logger: slog.New(slog.DiscardHandler),
	}
	for _, fn := range opts {
		fn(&o)
	}
	store, err := delegation.NewStore(&o)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	return store, db
}

func TestDelegationMonotonicAttenuationAndTaintInheritance(t *testing.T) {
	haltGate := &staticHaltGate{}
	baseTime := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	store, _ := newTestStore(t, func(o *delegation.StoreOptions) {
		o.Clock = func() time.Time { return baseTime }
		o.HaltGate = haltGate
	})

	root, err := store.IssueGrant(t.Context(), &delegation.IssueGrantRequest{
		OwnerID:     principal.OwnerID,
		ActorID:     "agent:root",
		Audience:    "https://mcp.example.test",
		Scopes:      []string{"mcp:read", "mcp:op:memory.search", "mcp:op:goals.list"},
		TaskID:      "task-1",
		Tainted:     true,
		TaintSource: "external_webhook",
		TTL:         30 * time.Minute,
	})
	if err != nil {
		t.Fatalf("IssueGrant root: %v", err)
	}
	if root.Depth != 0 || !root.Tainted || root.TaintSource != "external_webhook" {
		t.Fatalf("unexpected root grant: %+v", root)
	}

	if _, err := store.IssueGrant(t.Context(), &delegation.IssueGrantRequest{
		OwnerID:       principal.OwnerID,
		ParentGrantID: root.ID,
		ActorID:       "agent:child-wide-scope",
		Audience:      "https://mcp.example.test",
		Scopes:        []string{"mcp:read", "mcp:op:admin.wipe"},
		TaskID:        "task-1",
		TTL:           10 * time.Minute,
	}); !fault.HasCode(err, delegation.ErrorCodeAttenuationViolation) {
		t.Fatalf("expected attenuation violation for widened scope, got: %v", err)
	}

	if _, err := store.IssueGrant(t.Context(), &delegation.IssueGrantRequest{
		OwnerID:       principal.OwnerID,
		ParentGrantID: root.ID,
		ActorID:       "agent:child-long-ttl",
		Audience:      "https://mcp.example.test",
		Scopes:        []string{"mcp:read"},
		TaskID:        "task-1",
		TTL:           45 * time.Minute,
	}); !fault.HasCode(err, delegation.ErrorCodeAttenuationViolation) {
		t.Fatalf("expected attenuation violation for expiry beyond parent, got: %v", err)
	}

	if _, err := store.IssueGrant(t.Context(), &delegation.IssueGrantRequest{
		OwnerID:       principal.OwnerID,
		ParentGrantID: root.ID,
		ActorID:       "agent:child-wrong-aud",
		Audience:      "https://other.example.test",
		Scopes:        []string{"mcp:read"},
		TaskID:        "task-1",
		TTL:           10 * time.Minute,
	}); !fault.HasCode(err, delegation.ErrorCodeAttenuationViolation) {
		t.Fatalf("expected attenuation violation for audience mismatch, got: %v", err)
	}

	hop1, err := store.IssueGrant(t.Context(), &delegation.IssueGrantRequest{
		OwnerID:       principal.OwnerID,
		ParentGrantID: root.ID,
		ActorID:       "agent:hop1",
		Audience:      "https://mcp.example.test",
		Scopes:        []string{"mcp:read", "mcp:op:memory.search"},
		TaskID:        "task-1",
		Tainted:       false,
		TTL:           20 * time.Minute,
	})
	if err != nil {
		t.Fatalf("IssueGrant hop1: %v", err)
	}
	if !hop1.Tainted || hop1.TaintSource != "external_webhook" {
		t.Fatalf("expected monotonic taint inheritance on hop1, got tainted=%v source=%q", hop1.Tainted, hop1.TaintSource)
	}

	hop2, err := store.IssueGrant(t.Context(), &delegation.IssueGrantRequest{
		OwnerID:       principal.OwnerID,
		ParentGrantID: hop1.ID,
		ActorID:       "agent:hop2",
		Audience:      "https://mcp.example.test",
		Scopes:        []string{"mcp:read"},
		TaskID:        "task-1",
		TTL:           15 * time.Minute,
	})
	if err != nil {
		t.Fatalf("IssueGrant hop2: %v", err)
	}
	hop3, err := store.IssueGrant(t.Context(), &delegation.IssueGrantRequest{
		OwnerID:       principal.OwnerID,
		ParentGrantID: hop2.ID,
		ActorID:       "agent:hop3",
		Audience:      "https://mcp.example.test",
		Scopes:        []string{"mcp:read"},
		TaskID:        "task-1",
		TTL:           10 * time.Minute,
	})
	if err != nil {
		t.Fatalf("IssueGrant hop3: %v", err)
	}
	if hop3.Depth != 3 || !hop3.Tainted {
		t.Fatalf("expected depth=3 tainted=true on hop3, got %+v", hop3)
	}

	if _, err := store.IssueGrant(t.Context(), &delegation.IssueGrantRequest{
		OwnerID:       principal.OwnerID,
		ParentGrantID: hop3.ID,
		ActorID:       "agent:hop4",
		Audience:      "https://mcp.example.test",
		Scopes:        []string{"mcp:read"},
		TaskID:        "task-1",
		TTL:           5 * time.Minute,
	}); !fault.HasCode(err, delegation.ErrorCodeDepthExceeded) {
		t.Fatalf("expected depth exceeded on hop4, got: %v", err)
	}

	minted, err := store.MintToken(t.Context(), &delegation.MintTokenRequest{
		GrantID: hop3.ID,
		MaxUses: 2,
	})
	if err != nil {
		t.Fatalf("MintToken: %v", err)
	}

	haltGate.halted.Store(true)
	if _, err := store.VerifyAndConsume(t.Context(), minted.Token, "https://mcp.example.test", "mcp:read"); !fault.HasCode(err, delegation.ErrorCodeHalted) {
		t.Fatalf("expected delegation_halted from VerifyAndConsume, got: %v", err)
	}

	vault := secret.New()
	vault.Set("upstream_refresh", "super-secret-refresh")
	broker, err := delegation.NewTokenExchangeBroker(&delegation.BrokerOptions{
		Config:   delegation.Default(),
		Vault:    vault,
		HaltGate: haltGate,
		Connectors: map[string]delegation.ConnectorConfig{
			"crm": {
				Name:                  "crm",
				TokenEndpoint:         "https://oauth.example.test/token",
				ClientID:              "aura-client",
				SubjectTokenVaultName: "upstream_refresh",
				SupportsRFC8693:       true,
			},
		},
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewTokenExchangeBroker: %v", err)
	}
	if _, err := broker.Exchange(t.Context(), &delegation.ExchangeRequest{
		OwnerID:   principal.OwnerID,
		GrantID:   hop3.ID,
		Connector: "crm",
		Scopes:    []string{"crm:read"},
	}); !fault.HasCode(err, delegation.ErrorCodeHalted) {
		t.Fatalf("expected delegation_halted from Exchange, got: %v", err)
	}
}

func TestDelegationAtomicMaxUsesAndRecursiveRevoke(t *testing.T) {
	meshRevoker := &recordingMeshRevoker{}
	store, _ := newTestStore(t, func(o *delegation.StoreOptions) {
		o.MeshRevoker = meshRevoker
	})

	root, err := store.IssueGrant(t.Context(), &delegation.IssueGrantRequest{
		OwnerID:  principal.OwnerID,
		ActorID:  "agent:root",
		Audience: "/v1/mcp",
		Scopes:   []string{"mcp:read"},
		TaskID:   "task-race",
		TTL:      15 * time.Minute,
	})
	if err != nil {
		t.Fatalf("IssueGrant root: %v", err)
	}

	const maxUses = 3
	const callers = 12
	raceTok, err := store.MintToken(t.Context(), &delegation.MintTokenRequest{
		GrantID: root.ID,
		MaxUses: maxUses,
	})
	if err != nil {
		t.Fatalf("MintToken raceTok: %v", err)
	}

	var (
		wg        sync.WaitGroup
		succeeded atomic.Int32
		exhausted atomic.Int32
		otherErr  atomic.Int32
	)
	start := make(chan struct{})
	for range callers {
		wg.Go(func() {
			<-start
			_, vErr := store.VerifyAndConsume(t.Context(), raceTok.Token, "/v1/mcp", "mcp:read")
			switch {
			case vErr == nil:
				succeeded.Add(1)
			case fault.HasCode(vErr, delegation.ErrorCodeTokenExhausted):
				exhausted.Add(1)
			default:
				otherErr.Add(1)
			}
		})
	}
	close(start)
	wg.Wait()

	if succeeded.Load() != maxUses {
		t.Fatalf("concurrent VerifyAndConsume succeeded = %d, want %d (exhausted=%d, other=%d)", succeeded.Load(), maxUses, exhausted.Load(), otherErr.Load())
	}
	if exhausted.Load() != callers-maxUses {
		t.Fatalf("concurrent VerifyAndConsume exhausted = %d, want %d", exhausted.Load(), callers-maxUses)
	}

	childA, err := store.IssueGrant(t.Context(), &delegation.IssueGrantRequest{
		OwnerID:       principal.OwnerID,
		ParentGrantID: root.ID,
		ActorID:       "agent:child-a",
		Audience:      "/v1/mcp",
		Scopes:        []string{"mcp:read"},
		TaskID:        "task-race",
		TTL:           10 * time.Minute,
	})
	if err != nil {
		t.Fatalf("IssueGrant childA: %v", err)
	}
	grandchildA, err := store.IssueGrant(t.Context(), &delegation.IssueGrantRequest{
		OwnerID:       principal.OwnerID,
		ParentGrantID: childA.ID,
		ActorID:       "agent:grandchild-a",
		Audience:      "/v1/mcp",
		Scopes:        []string{"mcp:read"},
		TaskID:        "task-race",
		TTL:           5 * time.Minute,
	})
	if err != nil {
		t.Fatalf("IssueGrant grandchildA: %v", err)
	}
	childB, err := store.IssueGrant(t.Context(), &delegation.IssueGrantRequest{
		OwnerID:       principal.OwnerID,
		ParentGrantID: root.ID,
		ActorID:       "agent:child-b",
		Audience:      "/v1/mcp",
		Scopes:        []string{"mcp:read"},
		TaskID:        "task-race",
		TTL:           10 * time.Minute,
	})
	if err != nil {
		t.Fatalf("IssueGrant childB: %v", err)
	}

	tokChildA, err := store.MintToken(t.Context(), &delegation.MintTokenRequest{GrantID: childA.ID, MaxUses: 5})
	if err != nil {
		t.Fatalf("MintToken childA: %v", err)
	}
	tokGrandchildA, err := store.MintToken(t.Context(), &delegation.MintTokenRequest{GrantID: grandchildA.ID, MaxUses: 5})
	if err != nil {
		t.Fatalf("MintToken grandchildA: %v", err)
	}
	tokChildB, err := store.MintToken(t.Context(), &delegation.MintTokenRequest{GrantID: childB.ID, MaxUses: 5})
	if err != nil {
		t.Fatalf("MintToken childB: %v", err)
	}

	revChildA, err := store.RevokeGrant(t.Context(), childA.ID)
	if err != nil {
		t.Fatalf("RevokeGrant childA: %v", err)
	}
	if len(revChildA.RevokedGrantIDs) != 2 || !slices.Contains(revChildA.RevokedGrantIDs, childA.ID) || !slices.Contains(revChildA.RevokedGrantIDs, grandchildA.ID) {
		t.Fatalf("unexpected revoked subtree for childA: %+v", revChildA.RevokedGrantIDs)
	}
	if _, err := store.VerifyAndConsume(t.Context(), tokChildA.Token, "/v1/mcp", "mcp:read"); !fault.HasCode(err, delegation.ErrorCodeTokenRevoked) {
		t.Fatalf("expected childA token revoked, got: %v", err)
	}
	if _, err := store.VerifyAndConsume(t.Context(), tokGrandchildA.Token, "/v1/mcp", "mcp:read"); !fault.HasCode(err, delegation.ErrorCodeTokenRevoked) {
		t.Fatalf("expected grandchildA token revoked, got: %v", err)
	}
	if _, err := store.VerifyAndConsume(t.Context(), tokChildB.Token, "/v1/mcp", "mcp:read"); err != nil {
		t.Fatalf("expected sibling childB token to remain valid, got: %v", err)
	}

	revRoot, err := store.RevokeGrant(t.Context(), root.ID)
	if err != nil {
		t.Fatalf("RevokeGrant root: %v", err)
	}
	if len(revRoot.RevokedGrantIDs) != 4 {
		t.Fatalf("expected 4 grants in root subtree, got %d: %v", len(revRoot.RevokedGrantIDs), revRoot.RevokedGrantIDs)
	}
	if _, err := store.VerifyAndConsume(t.Context(), tokChildB.Token, "/v1/mcp", "mcp:read"); !fault.HasCode(err, delegation.ErrorCodeTokenRevoked) {
		t.Fatalf("expected childB token revoked after root revoke, got: %v", err)
	}
	meshRevoker.mu.Lock()
	published := len(meshRevoker.grants)
	meshRevoker.mu.Unlock()
	if published < 2 {
		t.Fatalf("expected mesh revoker to receive revoked grants, got %d", published)
	}
}

func TestDelegationRFC8693ExchangeAndProxyBoundary(t *testing.T) {
	const (
		refreshSecret   = "upstream_refresh_secret_value_do_not_leak"
		exchangedSecret = "upstream_exchanged_access_secret_do_not_leak"
		proxySecret     = "upstream_proxy_only_secret_do_not_leak"
	)

	var (
		mu             sync.Mutex
		exchangeForm   url.Values
		revokedTokens  []string
		upstreamAuth   string
		inFlightReady  = make(chan struct{})
		inFlightCancel = make(chan struct{})
	)

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth/token":
			if err := r.ParseForm(); err != nil {
				http.Error(w, "bad form", http.StatusBadRequest)
				return
			}
			mu.Lock()
			exchangeForm = r.PostForm
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": exchangedSecret,
				"token_type":   "Bearer",
				"expires_in":   3600,
				"scope":        "calendar:read",
			})
		case "/oauth/revoke":
			_ = r.ParseForm()
			mu.Lock()
			revokedTokens = append(revokedTokens, r.PostForm.Get("token"))
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		case "/api/items":
			mu.Lock()
			upstreamAuth = r.Header.Get("Authorization")
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/api/slow":
			close(inFlightReady)
			<-r.Context().Done()
			close(inFlightCancel)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	srvURL, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("url.Parse: %v", err)
	}
	httpClient := &http.Client{
		Transport: &hostRewriteTransport{
			target: srvURL,
			base:   &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}},
		},
	}

	vault := secret.New()
	vault.Set("cal_refresh", refreshSecret)
	vault.Set("legacy_token", proxySecret)

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))

	cfg := delegation.Default()
	cfg.UpstreamMaxTTL = configkit.Duration(5 * time.Minute)
	baseTime := time.Date(2026, 12, 19, 14, 0, 0, 0, time.UTC)

	broker, err := delegation.NewTokenExchangeBroker(&delegation.BrokerOptions{
		Config:     cfg,
		Vault:      vault,
		HTTPClient: httpClient,
		Clock:      func() time.Time { return baseTime },
		Logger:     logger,
		Resolver: staticResolver{
			ips: map[string][]net.IP{
				"oauth.example.test": {net.ParseIP("93.184.216.34")},
				"api.example.test":   {net.ParseIP("93.184.216.34")},
				"priv.example.test":  {net.ParseIP("10.0.0.5")},
			},
		},
		Connectors: map[string]delegation.ConnectorConfig{
			"calendar": {
				Name:                  "calendar",
				TokenEndpoint:         "https://oauth.example.test/oauth/token",
				RevocationEndpoint:    "https://oauth.example.test/oauth/revoke",
				ClientID:              "aura-host-client",
				AuthMethod:            delegation.ClientAuthPrivateKeyJWT,
				SubjectTokenVaultName: "cal_refresh",
				SubjectTokenType:      delegation.URNTypeRefresh,
				Resource:              "https://api.example.test/calendar",
				Audience:              "https://api.example.test",
				SupportsRFC8693:       true,
			},
			"legacy": {
				Name:                   "legacy",
				SupportsRFC8693:        false,
				UpstreamProxyVaultName: "legacy_token",
			},
			"ssrf_private": {
				Name:                  "ssrf_private",
				TokenEndpoint:         "https://priv.example.test/oauth/token",
				ClientID:              "aura-host-client",
				SubjectTokenVaultName: "cal_refresh",
				SupportsRFC8693:       true,
			},
			"ssrf_http": {
				Name:                  "ssrf_http",
				TokenEndpoint:         "http://oauth.example.test/oauth/token",
				ClientID:              "aura-host-client",
				SubjectTokenVaultName: "cal_refresh",
				SupportsRFC8693:       true,
			},
		},
	})
	if err != nil {
		t.Fatalf("NewTokenExchangeBroker: %v", err)
	}

	store, _ := newTestStore(t, func(o *delegation.StoreOptions) {
		o.Clock = func() time.Time { return baseTime }
		o.CancelHook = broker
	})
	grant, err := store.IssueGrant(t.Context(), &delegation.IssueGrantRequest{
		OwnerID:  principal.OwnerID,
		ActorID:  "agent:planner",
		Audience: "https://api.example.test",
		Scopes:   []string{"calendar:read"},
		TaskID:   "task-cal",
		TTL:      15 * time.Minute,
	})
	if err != nil {
		t.Fatalf("IssueGrant: %v", err)
	}

	for _, bad := range []struct {
		name string
		req  delegation.ExchangeRequest
	}{
		{
			name: "caller override URL",
			req: delegation.ExchangeRequest{
				OwnerID:             principal.OwnerID,
				GrantID:             grant.ID,
				Connector:           "calendar",
				Scopes:              []string{"calendar:read"},
				OverrideEndpointURL: "https://evil.example.test/token",
			},
		},
		{
			name: "unpinned connector",
			req: delegation.ExchangeRequest{
				OwnerID:   principal.OwnerID,
				GrantID:   grant.ID,
				Connector: "unknown",
				Scopes:    []string{"calendar:read"},
			},
		},
		{
			name: "private IP SSRF",
			req: delegation.ExchangeRequest{
				OwnerID:   principal.OwnerID,
				GrantID:   grant.ID,
				Connector: "ssrf_private",
				Scopes:    []string{"calendar:read"},
			},
		},
		{
			name: "non-HTTPS endpoint",
			req: delegation.ExchangeRequest{
				OwnerID:   principal.OwnerID,
				GrantID:   grant.ID,
				Connector: "ssrf_http",
				Scopes:    []string{"calendar:read"},
			},
		},
	} {
		if _, err := broker.Exchange(t.Context(), &bad.req); !fault.HasCode(err, delegation.ErrorCodeEgressDenied) {
			t.Fatalf("%s: expected delegation_egress_denied, got: %v", bad.name, err)
		}
	}

	exRes, err := broker.Exchange(t.Context(), &delegation.ExchangeRequest{
		OwnerID:   principal.OwnerID,
		GrantID:   grant.ID,
		Connector: "calendar",
		Scopes:    []string{"calendar:read"},
	})
	if err != nil {
		t.Fatalf("Exchange calendar: %v", err)
	}
	if exRes.AttenuationMode != delegation.AttenuationMode8693 {
		t.Fatalf("attenuation_mode = %q, want %q", exRes.AttenuationMode, delegation.AttenuationMode8693)
	}
	if exRes.ExpiresAt.After(baseTime.Add(5 * time.Minute)) {
		t.Fatalf("upstream TTL not capped at 5m: got %v", exRes.ExpiresAt.Sub(baseTime))
	}

	encodedRes, marshalErr := json.Marshal(exRes)
	if marshalErr != nil {
		t.Fatalf("json.Marshal(exRes): %v", marshalErr)
	}
	for _, forbidden := range []string{refreshSecret, exchangedSecret, proxySecret} {
		if strings.Contains(string(encodedRes), forbidden) {
			t.Fatalf("ExchangeResult leaked secret material")
		}
		if strings.Contains(logBuf.String(), forbidden) {
			t.Fatalf("logs leaked secret material")
		}
	}

	mu.Lock()
	gotForm := exchangeForm
	mu.Unlock()
	if gotForm.Get("grant_type") != delegation.GrantTypeRFC8693 {
		t.Fatalf("grant_type = %q", gotForm.Get("grant_type"))
	}
	if gotForm.Get("subject_token_type") != delegation.URNTypeRefresh {
		t.Fatalf("subject_token_type = %q", gotForm.Get("subject_token_type"))
	}
	if gotForm.Get("requested_token_type") != delegation.URNTypeAccess {
		t.Fatalf("requested_token_type = %q", gotForm.Get("requested_token_type"))
	}
	if gotForm.Get("scope") != "calendar:read" || gotForm.Get("resource") != "https://api.example.test/calendar" {
		t.Fatalf("unexpected scope/resource: %v", gotForm)
	}
	if gotForm.Get("client_assertion_type") != delegation.ClientAssertionTypeJWT || gotForm.Get("client_assertion") == "" {
		t.Fatalf("missing private_key_jwt client assertion")
	}

	apiReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://api.example.test/api/items", http.NoBody)
	if err != nil {
		t.Fatalf("NewRequestWithContext: %v", err)
	}
	apiResp, err := broker.ProxyDo(t.Context(), grant.ID, exRes.ProxyHandleID, apiReq)
	if err != nil {
		t.Fatalf("ProxyDo: %v", err)
	}
	_, _ = io.Copy(io.Discard, apiResp.Body)
	_ = apiResp.Body.Close()
	mu.Lock()
	gotAuth := upstreamAuth
	mu.Unlock()
	if gotAuth != "Bearer "+exchangedSecret {
		t.Fatalf("egress proxy did not inject exchanged token, got %q", gotAuth)
	}

	legacyRes, err := broker.Exchange(t.Context(), &delegation.ExchangeRequest{
		OwnerID:   principal.OwnerID,
		GrantID:   grant.ID,
		Connector: "legacy",
		Scopes:    []string{"legacy:read"},
	})
	if err != nil {
		t.Fatalf("Exchange legacy: %v", err)
	}
	if legacyRes.AttenuationMode != delegation.AttenuationModeProxy {
		t.Fatalf("legacy attenuation_mode = %q, want %q", legacyRes.AttenuationMode, delegation.AttenuationModeProxy)
	}
	legacyJSON, legacyErr := json.Marshal(legacyRes)
	if legacyErr != nil {
		t.Fatalf("json.Marshal(legacyRes): %v", legacyErr)
	}
	if strings.Contains(string(legacyJSON), proxySecret) {
		t.Fatalf("proxy_enforced result leaked secret")
	}

	slowErrCh := make(chan error, 1)
	go func() {
		slowReq, reqErr := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://api.example.test/api/slow", http.NoBody)
		if reqErr != nil {
			slowErrCh <- reqErr
			return
		}
		resp, doErr := broker.ProxyDo(t.Context(), grant.ID, exRes.ProxyHandleID, slowReq)
		if resp != nil {
			_ = resp.Body.Close()
		}
		slowErrCh <- doErr
	}()

	<-inFlightReady
	if _, err := store.RevokeGrant(t.Context(), grant.ID); err != nil {
		t.Fatalf("RevokeGrant: %v", err)
	}
	<-inFlightCancel
	if slowErr := <-slowErrCh; slowErr == nil {
		t.Fatalf("expected in-flight proxy request to be cancelled on revoke")
	}

	mu.Lock()
	gotRevoked := slices.Clone(revokedTokens)
	mu.Unlock()
	if !slices.Contains(gotRevoked, exchangedSecret) {
		t.Fatalf("expected RFC 7009 revocation for exchanged token, got %v", gotRevoked)
	}
}

func TestDelegationMCPAndA2ABearerMiddleware(t *testing.T) {
	haltGate := &staticHaltGate{}
	store, _ := newTestStore(t, func(o *delegation.StoreOptions) {
		o.HaltGate = haltGate
	})

	mcpGrant, err := store.IssueGrant(t.Context(), &delegation.IssueGrantRequest{
		OwnerID:     principal.OwnerID,
		ActorID:     "agent:mcp-peer",
		Audience:    "/v1/mcp",
		Scopes:      []string{"mcp:read"},
		TaskID:      "task-mcp-1",
		Tainted:     true,
		TaintSource: "untrusted_doc",
		TTL:         10 * time.Minute,
	})
	if err != nil {
		t.Fatalf("IssueGrant mcp: %v", err)
	}
	mcpTok, err := store.MintToken(t.Context(), &delegation.MintTokenRequest{
		GrantID: mcpGrant.ID,
		TurnID:  "turn-9",
		MaxUses: 2,
	})
	if err != nil {
		t.Fatalf("MintToken mcp: %v", err)
	}

	a2aGrant, err := store.IssueGrant(t.Context(), &delegation.IssueGrantRequest{
		OwnerID:     principal.OwnerID,
		ActorID:     "agent:a2a-peer",
		Audience:    "/v1/a2a",
		Scopes:      []string{"a2a:invoke"},
		TaskID:      "task-a2a-1",
		Tainted:     true,
		TaintSource: "a2a_inbound",
		TTL:         10 * time.Minute,
	})
	if err != nil {
		t.Fatalf("IssueGrant a2a: %v", err)
	}
	a2aTok, err := store.MintToken(t.Context(), &delegation.MintTokenRequest{
		GrantID: a2aGrant.ID,
		MaxUses: 2,
	})
	if err != nil {
		t.Fatalf("MintToken a2a: %v", err)
	}

	var fallbackCalled atomic.Int32
	mw := delegation.BearerMiddleware(delegation.BearerMiddlewareOptions{
		Verifier: store,
		ExpectedAudience: func(r *http.Request) string {
			return r.URL.Path
		},
		RequiredScope: func(r *http.Request) string {
			if r.URL.Path == "/v1/a2a" {
				return "a2a:invoke"
			}
			return "mcp:read"
		},
		Fallback: func(_ context.Context, rawBearer string) (operation.Caller, error) {
			fallbackCalled.Add(1)
			if rawBearer == "aura_static_key" {
				return operation.Caller{PrincipalID: "http:static", Class: principal.ClassTrusted}, nil
			}
			return operation.Caller{}, fault.New(delegation.ErrorCodeTokenInvalid, "bad key")
		},
	})

	var capturedCaller operation.Caller
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, ok := delegation.CallerFromContext(r.Context())
		if !ok {
			http.Error(w, "missing caller", http.StatusInternalServerError)
			return
		}
		capturedCaller = c
		w.WriteHeader(http.StatusOK)
	}))

	reqMCP := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/mcp", http.NoBody)
	reqMCP.Header.Set("Authorization", "Bearer "+mcpTok.Token)
	recMCP := httptest.NewRecorder()
	handler.ServeHTTP(recMCP, reqMCP)
	if recMCP.Code != http.StatusOK {
		t.Fatalf("/v1/mcp status = %d, want 200", recMCP.Code)
	}
	if capturedCaller.PrincipalID != principal.OwnerID || capturedCaller.TaskID != "task-mcp-1" || !capturedCaller.Tainted || capturedCaller.TaintSource != "untrusted_doc" {
		t.Fatalf("unexpected MCP caller projection: %+v", capturedCaller)
	}
	if !slices.Equal(capturedCaller.ActorChain, []string{"agent:mcp-peer"}) {
		t.Fatalf("unexpected MCP actor chain: %v", capturedCaller.ActorChain)
	}

	reqA2A := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/a2a", http.NoBody)
	reqA2A.Header.Set("Authorization", "Bearer "+a2aTok.Token)
	recA2A := httptest.NewRecorder()
	handler.ServeHTTP(recA2A, reqA2A)
	if recA2A.Code != http.StatusOK {
		t.Fatalf("/v1/a2a status = %d, want 200", recA2A.Code)
	}
	if capturedCaller.TaskID != "task-a2a-1" || !capturedCaller.Tainted || capturedCaller.TaintSource != "a2a_inbound" {
		t.Fatalf("unexpected A2A caller projection: %+v", capturedCaller)
	}

	reqBadCap := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/mcp", http.NoBody)
	reqBadCap.Header.Set("Authorization", "Bearer aura_cap_v1.invalid.token.sig")
	recBadCap := httptest.NewRecorder()
	handler.ServeHTTP(recBadCap, reqBadCap)
	if recBadCap.Code != http.StatusUnauthorized {
		t.Fatalf("bad capability token status = %d, want 401", recBadCap.Code)
	}
	if fallbackCalled.Load() != 0 {
		t.Fatalf("aura_cap_v1. token must never fall back to API key auth")
	}

	reqFallback := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/mcp", http.NoBody)
	reqFallback.Header.Set("Authorization", "Bearer aura_static_key")
	recFallback := httptest.NewRecorder()
	handler.ServeHTTP(recFallback, reqFallback)
	if recFallback.Code != http.StatusOK || fallbackCalled.Load() != 1 {
		t.Fatalf("non-prefixed key fallback failed: status=%d calls=%d", recFallback.Code, fallbackCalled.Load())
	}

	haltGate.halted.Store(true)
	reqHalted := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/mcp", http.NoBody)
	reqHalted.Header.Set("Authorization", "Bearer "+mcpTok.Token)
	recHalted := httptest.NewRecorder()
	handler.ServeHTTP(recHalted, reqHalted)
	if recHalted.Code != http.StatusForbidden {
		t.Fatalf("halted status = %d, want 403", recHalted.Code)
	}
}

type settlementHookAdapter struct {
	store *delegation.Store
}

func (a *settlementHookAdapter) OnEffectSettled(ctx context.Context, intent *effect.Intent) error {
	settledAt := intent.UpdatedAt
	if intent.FinishedAt != nil {
		settledAt = *intent.FinishedAt
	}
	_, err := a.store.EmitReceiptForSettlement(ctx, principal.OwnerID, intent.ID, intent.RequestDigest, string(intent.State), settledAt)
	return err
}

type funcClock func() time.Time

func (f funcClock) Now() time.Time                         { return f() }
func (f funcClock) Timer(d time.Duration) <-chan time.Time { return durable.RealClock().Timer(d) }

func TestDelegationActionReceiptRFC8785AndOfflineVerify(t *testing.T) {
	db := openTestDB(t, turnstore.Schema(), effect.Schema(), delegation.Schema())
	t0 := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	now := t0
	store, err := delegation.NewStore(&delegation.StoreOptions{
		DB:     db,
		Config: delegation.Default(),
		Clock:  func() time.Time { return now },
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	turns := turnstore.NewTurnStore(db)
	if err := turns.CreateSession(t.Context(), &turn.Session{
		ID:        "sess-1",
		OwnerID:   principal.OwnerID,
		AgentID:   "default",
		CreatedAt: t0,
		UpdatedAt: t0,
	}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	journal, err := effect.NewJournal(
		db,
		effect.Options{Turns: turns, Clock: funcClock(func() time.Time { return now }), Logger: slog.New(slog.DiscardHandler)},
		effect.WithSettlementHook(&settlementHookAdapter{store: store}),
	)
	if err != nil {
		t.Fatalf("NewJournal: %v", err)
	}

	ctx1 := delegation.WithDelegationContext(t.Context(), &delegation.DelegationContext{
		OwnerID:    principal.OwnerID,
		GrantID:    "dgr_epoch1",
		ActorChain: []string{"agent:root", "agent:worker"},
	})
	intent1, err := journal.Prepare(ctx1, &effect.PrepareRequest{
		SessionID:        "sess-1",
		TurnID:           "turn-1",
		ToolCallID:       "call-1",
		IdempotencyKey:   "idem-1",
		Provider:         "a2a",
		Operation:        "delegate",
		Classification:   effect.ClassificationEffectful,
		Request:          json.RawMessage(`{"action":"book"}`),
		EventKind:        effect.EventKindToolRequested,
		EventID:          "ev-1",
		AllocateSequence: true,
		EventInvocation:  "inv-1",
		EventAuthor:      "agent",
	})
	if err != nil {
		t.Fatalf("Prepare intent1: %v", err)
	}
	started1, err := journal.Start(ctx1, intent1.ID)
	if err != nil {
		t.Fatalf("Start intent1: %v", err)
	}
	if _, err := journal.Succeed(ctx1, started1.ID, started1.LeaseToken, json.RawMessage(`{"ok":true}`)); err != nil {
		t.Fatalf("Succeed intent1: %v", err)
	}

	rcpt1, err := store.GetReceipt(t.Context(), intent1.ID)
	if err != nil {
		t.Fatalf("GetReceipt intent1: %v", err)
	}
	if rcpt1.ReceiptVersion != delegation.ReceiptVersionV1 || rcpt1.SigAlg != delegation.SigAlgEd25519 {
		t.Fatalf("unexpected rcpt1 metadata: %+v", rcpt1)
	}

	now = t0.Add(24 * time.Hour)
	if err := store.Signer().Rotate(delegation.SigAlgECDSAP256, now); err != nil {
		t.Fatalf("Rotate to ecdsa_p256: %v", err)
	}
	rcpt2, err := store.EmitReceipt(t.Context(), &delegation.EmitReceiptRequest{
		OwnerID:        principal.OwnerID,
		EffectIntentID: "eff-epoch2",
		GrantID:        "dgr_epoch2",
		ActorChain:     []string{"agent:root"},
		RequestDigest:  "sha256:abcdef",
		Outcome:        "succeeded",
		SettledAt:      now.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("EmitReceipt epoch2: %v", err)
	}
	if rcpt2.SigAlg != delegation.SigAlgECDSAP256 {
		t.Fatalf("expected ecdsa_p256 on rcpt2, got %q", rcpt2.SigAlg)
	}

	exportedRing := store.Signer().ExportKeyRing()

	if _, err := db.ExecContext(t.Context(), `DELETE FROM effect_intent WHERE id = ?`, intent1.ID); err != nil {
		t.Fatalf("prune effect_intent: %v", err)
	}
	persistedAfterPrune, err := store.GetReceipt(t.Context(), rcpt1.ID)
	if err != nil {
		t.Fatalf("action_receipt must survive effect_intent pruning: %v", err)
	}

	if err := delegation.VerifyReceiptOffline(&persistedAfterPrune, exportedRing); err != nil {
		t.Fatalf("VerifyReceiptOffline epoch1 failed: %v", err)
	}
	if err := delegation.VerifyReceiptOffline(&rcpt2, exportedRing); err != nil {
		t.Fatalf("VerifyReceiptOffline epoch2 failed: %v", err)
	}

	var verifyBinding operation.Handler
	for _, b := range store.Bindings() {
		if b.ID == delegation.OperationReceiptVerify {
			verifyBinding = b.Handle
			break
		}
	}
	if verifyBinding == nil {
		t.Fatalf("missing %s binding", delegation.OperationReceiptVerify)
	}
	verifyInput, err := json.Marshal(map[string]string{"receipt_id": persistedAfterPrune.ID})
	if err != nil {
		t.Fatalf("marshal verify input: %v", err)
	}
	verifyRes, err := verifyBinding(t.Context(), &operation.Call{
		Caller: operation.Caller{PrincipalID: principal.OwnerID, Class: principal.ClassOwner},
		Input:  verifyInput,
	})
	if err != nil {
		t.Fatalf("delegation.receipt-verify binding failed for journal-settled receipt: %v", err)
	}
	var verifyOut struct {
		Valid bool `json:"valid"`
	}
	if err := json.Unmarshal(verifyRes.Data, &verifyOut); err != nil || !verifyOut.Valid {
		t.Fatalf("unexpected receipt-verify binding output: %s (%v)", string(verifyRes.Data), err)
	}

	tamperCases := []struct {
		name   string
		mutate func(*delegation.ActionReceipt)
	}{
		{"receipt_version", func(r *delegation.ActionReceipt) { r.ReceiptVersion = "aura-receipt.v2" }},
		{"request_digest", func(r *delegation.ActionReceipt) { r.RequestDigest += "x" }},
		{"actor_chain", func(r *delegation.ActionReceipt) { r.ActorChain = append(slices.Clone(r.ActorChain), "tamper") }},
		{"outcome", func(r *delegation.ActionReceipt) { r.Outcome = "failed" }},
		{"settled_at", func(r *delegation.ActionReceipt) { r.SettledAt = r.SettledAt.Add(time.Nanosecond) }},
	}
	for _, tc := range tamperCases {
		t.Run("tamper_"+tc.name, func(t *testing.T) {
			mutated := persistedAfterPrune
			tc.mutate(&mutated)
			if err := delegation.VerifyReceiptOffline(&mutated, exportedRing); err == nil {
				t.Fatalf("expected tamper on %s to fail verification", tc.name)
			}
		})
	}
}

func TestDelegationProxyDoStreamingBodyAndMidStreamCancel(t *testing.T) {
	const exchangedSecret = "stream_exchanged_secret_do_not_leak"
	streamChunkReady := make(chan struct{})
	streamCanceled := make(chan struct{})

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth/token":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": exchangedSecret,
				"token_type":   "Bearer",
				"expires_in":   120,
			})
		case "/api/stream-full":
			flusher, ok := w.(http.Flusher)
			if !ok {
				http.Error(w, "no flusher", http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("chunk-1\n"))
			flusher.Flush()
			_, _ = w.Write([]byte("chunk-2\n"))
			flusher.Flush()
		case "/api/stream-cancel":
			flusher, ok := w.(http.Flusher)
			if !ok {
				http.Error(w, "no flusher", http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("first-chunk\n"))
			flusher.Flush()
			close(streamChunkReady)
			<-r.Context().Done()
			close(streamCanceled)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	srvURL, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("url.Parse: %v", err)
	}
	httpClient := &http.Client{
		Transport: &hostRewriteTransport{
			target: srvURL,
			base:   &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}},
		},
	}

	vault := secret.New()
	vault.Set("stream_refresh", "stream_refresh_secret")

	broker, err := delegation.NewTokenExchangeBroker(&delegation.BrokerOptions{
		Config:     delegation.Default(),
		Vault:      vault,
		HTTPClient: httpClient,
		Logger:     slog.New(slog.DiscardHandler),
		Resolver: staticResolver{
			ips: map[string][]net.IP{
				"oauth.example.test": {net.ParseIP("93.184.216.34")},
				"api.example.test":   {net.ParseIP("93.184.216.34")},
			},
		},
		Connectors: map[string]delegation.ConnectorConfig{
			"stream": {
				Name:                  "stream",
				TokenEndpoint:         "https://oauth.example.test/oauth/token",
				ClientID:              "aura-stream-client",
				AuthMethod:            delegation.ClientAuthPrivateKeyJWT,
				SubjectTokenVaultName: "stream_refresh",
				Resource:              "https://api.example.test/stream",
				Audience:              "https://api.example.test",
				SupportsRFC8693:       true,
			},
		},
	})
	if err != nil {
		t.Fatalf("NewTokenExchangeBroker: %v", err)
	}
	store, _ := newTestStore(t, func(o *delegation.StoreOptions) {
		o.CancelHook = broker
	})
	grant, err := store.IssueGrant(t.Context(), &delegation.IssueGrantRequest{
		OwnerID:  principal.OwnerID,
		ActorID:  "agent:streamer",
		Audience: "https://api.example.test",
		Scopes:   []string{"stream:read"},
		TaskID:   "task-stream",
		TTL:      15 * time.Minute,
	})
	if err != nil {
		t.Fatalf("IssueGrant: %v", err)
	}
	exRes, err := broker.Exchange(t.Context(), &delegation.ExchangeRequest{
		OwnerID:   principal.OwnerID,
		GrantID:   grant.ID,
		Connector: "stream",
		Scopes:    []string{"stream:read"},
	})
	if err != nil {
		t.Fatalf("Exchange: %v", err)
	}

	fullReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://api.example.test/api/stream-full", http.NoBody)
	if err != nil {
		t.Fatalf("NewRequestWithContext full: %v", err)
	}
	fullResp, err := broker.ProxyDo(t.Context(), grant.ID, exRes.ProxyHandleID, fullReq)
	if err != nil {
		t.Fatalf("ProxyDo full: %v", err)
	}
	bodyBytes, readErr := io.ReadAll(fullResp.Body)
	_ = fullResp.Body.Close()
	if readErr != nil || string(bodyBytes) != "chunk-1\nchunk-2\n" {
		t.Fatalf("streaming body read = %q (%v), want full two chunks", string(bodyBytes), readErr)
	}

	cancelReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://api.example.test/api/stream-cancel", http.NoBody)
	if err != nil {
		t.Fatalf("NewRequestWithContext cancel: %v", err)
	}
	cancelResp, err := broker.ProxyDo(t.Context(), grant.ID, exRes.ProxyHandleID, cancelReq)
	if err != nil {
		t.Fatalf("ProxyDo cancel: %v", err)
	}
	defer func() { _ = cancelResp.Body.Close() }()

	buf := make([]byte, len("first-chunk\n"))
	if _, err := io.ReadFull(cancelResp.Body, buf); err != nil {
		t.Fatalf("read first chunk: %v", err)
	}
	<-streamChunkReady
	if _, err := store.RevokeGrant(t.Context(), grant.ID); err != nil {
		t.Fatalf("RevokeGrant mid-stream: %v", err)
	}
	<-streamCanceled
	if _, err := io.ReadAll(cancelResp.Body); err == nil {
		t.Fatalf("expected mid-stream body read to fail after RevokeGrant")
	}
}

func TestDelegationSchemaMigrationAndCatalogGolden(t *testing.T) {
	db := openTestDB(t, delegation.Schema())

	for _, table := range []string{"delegation_grant", "delegation_token_jti", "action_receipt"} {
		var name string
		if err := db.QueryRowContext(t.Context(), `SELECT name FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&name); err != nil {
			t.Fatalf("missing table %q: %v", table, err)
		}
	}

	cfg := delegation.Default()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Default().Validate(): %v", err)
	}
	badCfg := cfg
	badCfg.MaxDepth = 4
	if err := badCfg.Validate(); err == nil {
		t.Fatalf("expected MaxDepth=4 to fail validation")
	}

	cat := delegation.Catalog()
	if cat.Group.Name != delegation.GroupName {
		t.Fatalf("catalog group = %q, want %q", cat.Group.Name, delegation.GroupName)
	}
	if len(cat.Descriptors) != 5 {
		t.Fatalf("catalog descriptors = %d, want 5", len(cat.Descriptors))
	}
	byID := make(map[string]operation.Descriptor, len(cat.Descriptors))
	for _, d := range cat.Descriptors {
		byID[d.ID] = d
	}

	issue := byID[delegation.OperationGrantIssue]
	if issue.Exposure != operation.ExposureOwner || issue.Risk != operation.RiskTrustGrant || issue.Commit != operation.CommitTransactional || !issue.FreshApproval || !issue.Preview || issue.Confirmation != operation.ConfirmPreviewUntilApply {
		t.Fatalf("unexpected grant-issue descriptor: %+v", issue)
	}
	rev := byID[delegation.OperationRevoke]
	if rev.Exposure != operation.ExposureOwner || rev.Risk != operation.RiskChange || rev.Commit != operation.CommitTransactional || !rev.ReachesNetwork {
		t.Fatalf("unexpected revoke descriptor: %+v", rev)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type closeTrackingBody struct {
	io.Reader
	closed atomic.Bool
}

func (b *closeTrackingBody) Close() error {
	b.closed.Store(true)
	return nil
}

func TestProxyDoRejectsResponseWhenRevokedConcurrentlyWithRoundTrip(t *testing.T) {
	inFlight := make(chan struct{})
	body := &closeTrackingBody{Reader: strings.NewReader(`{"ok":true}`)}

	httpClient := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			close(inFlight)
			<-req.Context().Done()
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       body,
				Request:    req,
			}, nil
		}),
	}

	vault := secret.New()
	vault.Set("legacy_token", "proxy_secret_value")

	broker, err := delegation.NewTokenExchangeBroker(&delegation.BrokerOptions{
		Config:     delegation.Default(),
		Vault:      vault,
		HTTPClient: httpClient,
		Logger:     slog.New(slog.DiscardHandler),
		Resolver: staticResolver{
			ips: map[string][]net.IP{
				"api.example.test": {net.ParseIP("93.184.216.34")},
			},
		},
		Connectors: map[string]delegation.ConnectorConfig{
			"legacy": {
				Name:                   "legacy",
				Audience:               "https://api.example.test",
				SupportsRFC8693:        false,
				UpstreamProxyVaultName: "legacy_token",
			},
		},
	})
	if err != nil {
		t.Fatalf("NewTokenExchangeBroker: %v", err)
	}

	store, _ := newTestStore(t, func(o *delegation.StoreOptions) {
		o.CancelHook = broker
	})
	grant, err := store.IssueGrant(t.Context(), &delegation.IssueGrantRequest{
		OwnerID:  principal.OwnerID,
		ActorID:  "agent:planner",
		Audience: "https://api.example.test",
		Scopes:   []string{"legacy:read"},
		TaskID:   "task-race",
		TTL:      15 * time.Minute,
	})
	if err != nil {
		t.Fatalf("IssueGrant: %v", err)
	}
	exRes, err := broker.Exchange(t.Context(), &delegation.ExchangeRequest{
		OwnerID:   principal.OwnerID,
		GrantID:   grant.ID,
		Connector: "legacy",
		Scopes:    []string{"legacy:read"},
	})
	if err != nil {
		t.Fatalf("Exchange: %v", err)
	}

	errCh := make(chan error, 1)
	go func() {
		req, reqErr := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://api.example.test/api/slow", http.NoBody)
		if reqErr != nil {
			errCh <- reqErr
			return
		}
		resp, doErr := broker.ProxyDo(t.Context(), grant.ID, exRes.ProxyHandleID, req)
		if resp != nil {
			_ = resp.Body.Close()
		}
		errCh <- doErr
	}()

	<-inFlight
	if _, err := store.RevokeGrant(t.Context(), grant.ID); err != nil {
		t.Fatalf("RevokeGrant: %v", err)
	}

	gotErr := <-errCh
	if !fault.HasCode(gotErr, delegation.ErrorCodeTokenRevoked) {
		t.Fatalf("ProxyDo err = %v, want %s", gotErr, delegation.ErrorCodeTokenRevoked)
	}
	if !errors.Is(gotErr, context.Canceled) {
		t.Fatalf("ProxyDo err = %v, want cause %v", gotErr, context.Canceled)
	}
	if !body.closed.Load() {
		t.Fatalf("expected cancelled response body to be closed")
	}
}
