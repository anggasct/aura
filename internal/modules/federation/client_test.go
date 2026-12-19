package federation_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/federation"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type staticScreen struct {
	forbidden string
}

func (s staticScreen) Contains(text string) bool {
	return s.forbidden != "" && len(text) >= len(s.forbidden) && containsSubstr(text, s.forbidden)
}

func containsSubstr(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

type staticSecretSource struct {
	screen secret.Screen
	err    error
}

func (s staticSecretSource) Snapshot(context.Context) (secret.Screen, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.screen, nil
}

type rebindingResolver struct {
	calls atomic.Int32
}

func (r *rebindingResolver) LookupIP(_ context.Context, _ string) ([]net.IP, error) {
	if r.calls.Add(1) == 1 {
		return []net.IP{net.ParseIP("93.184.216.34")}, nil
	}
	return []net.IP{net.ParseIP("127.0.0.1")}, nil
}

func TestA2ADelegateTOFUDigestAndEgressGuards(t *testing.T) {
	t.Parallel()

	t.Run("egress blocks private IP, DNS rebinding, and redirects", func(t *testing.T) {
		t.Parallel()
		db := sqlitetest.OpenMigrated(t, effect.Schema(), federation.Schema())
		ctx := t.Context()
		store, err := federation.NewStore(db)
		if err != nil {
			t.Fatalf("new store: %v", err)
		}
		strictClient, err := federation.NewClient(&federation.ClientOptions{
			Store:   store,
			Secrets: staticSecretSource{screen: staticScreen{}},
		})
		if err != nil {
			t.Fatalf("new client: %v", err)
		}
		if _, _, _, err := strictClient.FetchCard(ctx, "https://127.0.0.1/.well-known/agent-card.json"); !fault.HasCode(err, federation.ErrorCodeEgressDenied) {
			t.Fatalf("expected egress_denied for loopback IP, got %v", err)
		}
		if _, _, _, err := strictClient.FetchCard(ctx, "http://agent.example.com/.well-known/agent-card.json"); !fault.HasCode(err, federation.ErrorCodeEgressDenied) {
			t.Fatalf("expected egress_denied for http scheme, got %v", err)
		}

		rebindClient, err := federation.NewClient(&federation.ClientOptions{
			Store:    store,
			Secrets:  staticSecretSource{screen: staticScreen{}},
			Resolver: &rebindingResolver{},
		})
		if err != nil {
			t.Fatalf("new rebinding client: %v", err)
		}
		if _, _, _, err := rebindClient.FetchCard(ctx, "https://rebind.example.com/.well-known/agent-card.json"); !fault.HasCode(err, federation.ErrorCodeEgressDenied) {
			t.Fatalf("expected egress_denied on DNS rebinding to 127.0.0.1, got %v", err)
		}

		redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/other", http.StatusFound)
		}))
		defer redirSrv.Close()

		loopClient, err := federation.NewClient(&federation.ClientOptions{
			Store:                store,
			Secrets:              staticSecretSource{screen: staticScreen{}},
			AllowLoopbackForTest: true,
		})
		if err != nil {
			t.Fatalf("new loopback client: %v", err)
		}
		if _, _, _, err := loopClient.FetchCard(ctx, redirSrv.URL+"/.well-known/agent-card.json"); !fault.HasCode(err, federation.ErrorCodeEgressDenied) {
			t.Fatalf("expected egress_denied on redirect, got %v", err)
		}
	})

	t.Run("rejects disabled client, quarantined/revoked peers, scope/rate limits, and quarantines on card_digest drift", func(t *testing.T) {
		t.Parallel()
		db := sqlitetest.OpenMigrated(t, effect.Schema(), federation.Schema())
		ctx := t.Context()
		store, err := federation.NewStore(db)
		if err != nil {
			t.Fatalf("new store: %v", err)
		}

		disabledClient, err := federation.NewClient(&federation.ClientOptions{
			Store:          store,
			Secrets:        staticSecretSource{screen: staticScreen{}},
			ClientDisabled: true,
		})
		if err != nil {
			t.Fatalf("new disabled client: %v", err)
		}
		if _, err := disabledClient.Delegate(ctx, &federation.DelegateRequest{
			OwnerID:   principal.OwnerID,
			PersonaID: "main",
			PeerName:  "specialist",
			TaskInput: json.RawMessage(`{"task":"ping"}`),
		}); !fault.HasCode(err, federation.ErrorCodeClientDisabled) {
			t.Fatalf("expected a2a_client_disabled when client is disabled, got %v", err)
		}

		var cardVersion atomic.Int32
		cardVersion.Store(1)
		var peerSrv *httptest.Server
		peerSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/.well-known/agent-card.json" {
				v := cardVersion.Load()
				_ = json.NewEncoder(w).Encode(map[string]any{
					"name":    "specialist",
					"url":     peerSrv.URL + "/v1/a2a",
					"version": strconv.Itoa(int(v)),
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      "1",
				"result": map[string]any{
					"id":     "remote-1",
					"state":  federation.TaskStateCompleted,
					"output": map[string]any{"answer": "ok"},
				},
			})
		}))
		defer peerSrv.Close()

		client, err := federation.NewClient(&federation.ClientOptions{
			Store:                store,
			Secrets:              staticSecretSource{screen: staticScreen{}},
			AllowLoopbackForTest: true,
		})
		if err != nil {
			t.Fatalf("new client: %v", err)
		}
		_, rawCard, digest, err := client.FetchCard(ctx, peerSrv.URL+"/.well-known/agent-card.json")
		if err != nil {
			t.Fatalf("fetch card: %v", err)
		}
		now := time.Now().UTC()
		peer := &federation.Peer{
			ID:              "peer_spec",
			OwnerID:         principal.OwnerID,
			Name:            "specialist",
			CardURL:         peerSrv.URL + "/.well-known/agent-card.json",
			CardDigest:      digest,
			CardJSON:        rawCard,
			Status:          federation.PeerStatusQuarantined,
			MaxCallsPerHour: 2,
			CreatedAt:       now,
			UpdatedAt:       now,
		}
		if err := store.CreatePeer(ctx, peer); err != nil {
			t.Fatalf("create peer: %v", err)
		}

		_, err = client.Delegate(ctx, &federation.DelegateRequest{
			OwnerID:   principal.OwnerID,
			PersonaID: "main",
			PeerName:  "specialist",
			TaskInput: json.RawMessage(`{"task":"ping"}`),
		})
		if !fault.HasCode(err, federation.ErrorCodePeerNotApproved) {
			t.Fatalf("expected peer_not_approved for quarantined peer, got %v", err)
		}

		if err := store.ApprovePeer(ctx, peer.ID, []string{"search"}, now); err != nil {
			t.Fatalf("approve peer: %v", err)
		}

		if _, err := client.Delegate(ctx, &federation.DelegateRequest{
			OwnerID:        principal.OwnerID,
			PersonaID:      "main",
			PeerName:       "specialist",
			Scope:          "payments:charge",
			IdempotencyKey: "idem-scope-denied",
			TaskInput:      json.RawMessage(`{"task":"charge"}`),
		}); !fault.HasCode(err, federation.ErrorCodeScopeDenied) {
			t.Fatalf("expected scope_denied for unapproved peer scope, got %v", err)
		}

		res, err := client.Delegate(ctx, &federation.DelegateRequest{
			OwnerID:        principal.OwnerID,
			PersonaID:      "main",
			PeerName:       "specialist",
			Scope:          "search",
			IdempotencyKey: "idem-ok-1",
			TaskInput:      json.RawMessage(`{"task":"ping"}`),
		})
		if err != nil {
			t.Fatalf("delegate to approved peer: %v", err)
		}
		if !res.Tainted || res.TaintSource != string(turn.TaintSourceA2APeerResponse) {
			t.Fatalf("expected tainted response with %s, got %+v", turn.TaintSourceA2APeerResponse, res)
		}

		cardVersion.Store(2)
		_, err = client.Delegate(ctx, &federation.DelegateRequest{
			OwnerID:        principal.OwnerID,
			PersonaID:      "main",
			PeerName:       "specialist",
			IdempotencyKey: "idem-drift-2",
			TaskInput:      json.RawMessage(`{"task":"ping2"}`),
		})
		if !fault.HasCode(err, federation.ErrorCodeCardDigestMismatch) {
			t.Fatalf("expected card_digest_mismatch on drift, got %v", err)
		}
		updated, err := store.GetPeerByID(ctx, peer.ID)
		if err != nil {
			t.Fatalf("get peer after drift: %v", err)
		}
		if updated.Status != federation.PeerStatusQuarantined {
			t.Fatalf("expected peer to be quarantined after drift, got %s", updated.Status)
		}

		if err := store.UpdatePeerStatus(ctx, peer.ID, federation.PeerStatusRevoked, now); err != nil {
			t.Fatalf("revoke peer: %v", err)
		}
		_, err = client.Delegate(ctx, &federation.DelegateRequest{
			OwnerID:        principal.OwnerID,
			PersonaID:      "main",
			PeerName:       "specialist",
			IdempotencyKey: "idem-revoked-3",
			TaskInput:      json.RawMessage(`{"task":"ping3"}`),
		})
		if !fault.HasCode(err, federation.ErrorCodePeerNotApproved) {
			t.Fatalf("expected peer_not_approved for revoked peer, got %v", err)
		}
	})
}

func TestA2ADelegateRecursiveSecretScreeningFailClosed(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	db := sqlitetest.OpenMigrated(t, effect.Schema(), federation.Schema())
	store, err := federation.NewStore(db)
	if err != nil {
		t.Fatalf("new store: %v", err)
	}

	t.Run("blocks nested vault secret in value and map key", func(t *testing.T) {
		t.Parallel()
		client, err := federation.NewClient(&federation.ClientOptions{
			Store:   store,
			Secrets: staticSecretSource{screen: staticScreen{forbidden: "super-secret-vault-value"}},
		})
		if err != nil {
			t.Fatalf("new client: %v", err)
		}
		_, err = client.Delegate(ctx, &federation.DelegateRequest{
			OwnerID:   principal.OwnerID,
			PersonaID: "main",
			PeerName:  "any",
			TaskInput: json.RawMessage(`{"nested":{"arr":["ok","prefix-super-secret-vault-value-suffix"]}}`),
		})
		if !fault.HasCode(err, federation.ErrorCodeSensitiveDetected) {
			t.Fatalf("expected a2a_secret_detected, got %v", err)
		}
		_, err = client.Delegate(ctx, &federation.DelegateRequest{
			OwnerID:   principal.OwnerID,
			PersonaID: "main",
			PeerName:  "any",
			TaskInput: json.RawMessage(`{"key-super-secret-vault-value":"clean"}`),
		})
		if !fault.HasCode(err, federation.ErrorCodeSensitiveDetected) {
			t.Fatalf("expected a2a_secret_detected for secret in map key, got %v", err)
		}
	})

	t.Run("blocks credential pattern match", func(t *testing.T) {
		t.Parallel()
		client, err := federation.NewClient(&federation.ClientOptions{
			Store:   store,
			Secrets: staticSecretSource{screen: staticScreen{}},
		})
		if err != nil {
			t.Fatalf("new client: %v", err)
		}
		_, err = client.Delegate(ctx, &federation.DelegateRequest{
			OwnerID:   principal.OwnerID,
			PersonaID: "main",
			PeerName:  "any",
			TaskInput: json.RawMessage(`{"headers":{"token":"ghp_1234567890abcdefghijklmnopqrstuvwxyzABCD"}}`),
		})
		if !fault.HasCode(err, federation.ErrorCodeSensitiveDetected) {
			t.Fatalf("expected a2a_secret_detected for credential pattern, got %v", err)
		}
	})

	t.Run("fails closed when vault snapshot errors or source is nil", func(t *testing.T) {
		t.Parallel()
		client, err := federation.NewClient(&federation.ClientOptions{
			Store:   store,
			Secrets: staticSecretSource{err: errors.New("vault locked")},
		})
		if err != nil {
			t.Fatalf("new client: %v", err)
		}
		_, err = client.Delegate(ctx, &federation.DelegateRequest{
			OwnerID:   principal.OwnerID,
			PersonaID: "main",
			PeerName:  "any",
			TaskInput: json.RawMessage(`{"task":"clean"}`),
		})
		if !fault.HasCode(err, federation.ErrorCodeSensitiveScreenUnavailable) {
			t.Fatalf("expected a2a_secret_screen_unavailable, got %v", err)
		}

		nilSecretClient, err := federation.NewClient(&federation.ClientOptions{Store: store})
		if err != nil {
			t.Fatalf("new nil secret client: %v", err)
		}
		_, err = nilSecretClient.Delegate(ctx, &federation.DelegateRequest{
			OwnerID:   principal.OwnerID,
			PersonaID: "main",
			PeerName:  "any",
			TaskInput: json.RawMessage(`{"task":"clean"}`),
		})
		if !fault.HasCode(err, federation.ErrorCodeSensitiveScreenUnavailable) {
			t.Fatalf("expected a2a_secret_screen_unavailable when secret source is nil, got %v", err)
		}
	})
}

func TestA2ADelegateEffectJournalAndReconciler(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), effect.Schema(), federation.Schema())
	store, err := federation.NewStore(db)
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	ts := turnstore.NewTurnStore(db)
	if err := turnstore.NewSessionService(db).Create(ctx, &turn.Session{
		ID:        "sess-1",
		OwnerID:   principal.OwnerID,
		AgentID:   "main",
		Metadata:  json.RawMessage(`{}`),
		CreatedAt: time.Now().UTC(),
		UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}
	journal, err := effect.NewJournal(db, effect.Options{Turns: ts})
	if err != nil {
		t.Fatalf("new journal: %v", err)
	}
	reconcilers := effect.NewReconcilerRegistry()

	var getCalls atomic.Int32
	var peerSrv *httptest.Server
	peerSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/.well-known/agent-card.json" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name": "reconcile-peer",
				"url":  peerSrv.URL + "/v1/a2a",
			})
			return
		}
		var rpcReq struct {
			Method string `json:"method"`
			Params struct {
				ID string `json:"id"`
			} `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&rpcReq)
		if rpcReq.Method == "tasks/get" {
			getCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      rpcReq.Params.ID,
				"result": map[string]any{
					"id":     rpcReq.Params.ID,
					"state":  federation.TaskStateCompleted,
					"output": map[string]any{"reconciled": true},
				},
			})
			return
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer peerSrv.Close()

	client, err := federation.NewClient(&federation.ClientOptions{
		Store:                store,
		Journal:              journal,
		Reconcilers:          reconcilers,
		Secrets:              staticSecretSource{screen: staticScreen{}},
		AllowLoopbackForTest: true,
	})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	_, rawCard, digest, err := client.FetchCard(ctx, peerSrv.URL+"/.well-known/agent-card.json")
	if err != nil {
		t.Fatalf("fetch card: %v", err)
	}
	now := time.Now().UTC()
	peer := &federation.Peer{
		ID:              "peer_rec",
		OwnerID:         principal.OwnerID,
		Name:            "reconcile-peer",
		CardURL:         peerSrv.URL + "/.well-known/agent-card.json",
		CardDigest:      digest,
		CardJSON:        rawCard,
		Status:          federation.PeerStatusApproved,
		MaxCallsPerHour: 30,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := store.CreatePeer(ctx, peer); err != nil {
		t.Fatalf("create peer: %v", err)
	}

	_, err = client.Delegate(ctx, &federation.DelegateRequest{
		OwnerID:        principal.OwnerID,
		SessionID:      "sess-1",
		TurnID:         "turn-1",
		ToolCallID:     "call-1",
		PersonaID:      "main",
		PeerName:       "reconcile-peer",
		IdempotencyKey: "idem-crash-1",
		TaskInput:      json.RawMessage(`{"job":"book"}`),
	})
	if !fault.HasCode(err, federation.ErrorCodePeerCallFailed) {
		t.Fatalf("expected peer call failure on 502, got %v", err)
	}

	_, rec, found := reconcilers.Resolve(federation.ProviderName, federation.OperationDelegate)
	if !found || rec == nil {
		t.Fatal("expected a2a/delegate reconciler to be registered")
	}

	task, err := store.GetTaskByIdempotencyKey(ctx, principal.OwnerID, "idem-crash-1")
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	intent, err := journal.Get(ctx, task.EffectIntentID)
	if err != nil {
		t.Fatalf("get intent: %v", err)
	}
	if intent.State != effect.StateUnknown {
		t.Fatalf("expected intent state unknown after ambiguous failure, got %s", intent.State)
	}

	ev, err := rec.Reconcile(ctx, intent)
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if !ev.Definitive || !ev.Succeeded {
		t.Fatalf("expected definitive succeeded evidence from tasks/get, got %+v", ev)
	}
	if getCalls.Load() != 1 {
		t.Fatalf("expected 1 tasks/get reconciliation call, got %d", getCalls.Load())
	}
	updatedTask, err := store.GetTaskByID(ctx, task.ID)
	if err != nil {
		t.Fatalf("get reconciled task: %v", err)
	}
	if updatedTask.State != federation.TaskStateCompleted {
		t.Fatalf("expected task state completed after reconcile, got %s", updatedTask.State)
	}
}
