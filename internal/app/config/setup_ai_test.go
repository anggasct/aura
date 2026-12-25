package config

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/modules/proactive"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

type setupTestHarness struct {
	db      *sql.DB
	store   *configcontrol.Store
	secrets *configcontrol.SecretStore
	vault   *secret.Vault
	svc     *ControlService
	dev     *appdevice.Device
	priv    ed25519.PrivateKey
	restart atomic.Bool
}

func newSetupTestHarness(t *testing.T, opts *ControlServiceOptions) *setupTestHarness {
	t.Helper()
	db := sqlitetest.OpenMigrated(t, appdevice.Schema(), configcontrol.Schema(), proactive.Schema())
	store, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
	if err != nil {
		t.Fatalf("configcontrol.NewStore: %v", err)
	}
	memVault := secret.New()
	kek := make([]byte, secret.VaultKeySize)
	for i := range kek {
		kek[i] = byte(i + 1)
	}
	secStore, err := configcontrol.NewSecretStore(db, configcontrol.SecretStoreOptions{
		KEK:   kek,
		Vault: memVault,
	})
	if err != nil {
		t.Fatalf("configcontrol.NewSecretStore: %v", err)
	}

	h := &setupTestHarness{
		db:      db,
		store:   store,
		secrets: secStore,
		vault:   memVault,
	}

	cfgOpts := ControlServiceOptions{}
	if opts != nil {
		cfgOpts = *opts
	}
	cfgOpts.Store = store
	if cfgOpts.Secrets == nil {
		cfgOpts.Secrets = secStore
	}
	if cfgOpts.Vault == nil {
		cfgOpts.Vault = memVault
	}
	if cfgOpts.RestartFunc == nil {
		cfgOpts.RestartFunc = func(context.Context) error {
			h.restart.Store(true)
			return nil
		}
	}
	svc, err := NewControlService(&cfgOpts)
	if err != nil {
		t.Fatalf("NewControlService: %v", err)
	}
	h.svc = svc

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	h.priv = priv
	h.dev = &appdevice.Device{
		ID:             "dev-owner-setup",
		OwnerID:        "owner",
		PrincipalID:    "owner",
		PrincipalClass: "owner",
		PublicKeyAlg:   appdevice.KeyAlgEd25519,
		PublicKeyB64:   base64.StdEncoding.EncodeToString(pub),
		Capabilities:   []string{appdevice.CapabilityChat, appdevice.CapabilityConfigAdmin, appdevice.CapabilityApprovals},
	}
	return h
}

func (h *setupTestHarness) signChallenge(t *testing.T, baseRev int64, payloadSHA string) *configcontrol.UnlockProof {
	t.Helper()
	ch, err := h.svc.IssueChallenge(t.Context(), h.dev, appchannel.ConfigChallengeRequest{
		ActionKind:    configcontrol.ActionConfigApply,
		BaseRevision:  baseRev,
		PayloadSHA256: payloadSHA,
	})
	if err != nil {
		t.Fatalf("IssueChallenge: %v", err)
	}
	msg, err := configcontrol.BuildConfigApplyMessage(h.dev.ID, ch.Nonce, baseRev, payloadSHA)
	if err != nil {
		t.Fatalf("BuildConfigApplyMessage: %v", err)
	}
	sig := ed25519.Sign(h.priv, msg)
	return &configcontrol.UnlockProof{
		Nonce:     ch.Nonce,
		SigFormat: appdevice.SigFormatEd25519,
		Signature: base64.StdEncoding.EncodeToString(sig),
	}
}

func (h *setupTestHarness) signAICheck(t *testing.T, req *appchannel.AICheckRequest) *configcontrol.UnlockProof {
	t.Helper()
	active, _, err := h.store.Active(t.Context())
	if err != nil {
		t.Fatalf("store.Active: %v", err)
	}
	sha, err := appchannel.AICheckUnlockPayloadSHA256(req.Provider, req.Protocol, req.BaseURL, req.AllowPrivateEndpoint)
	if err != nil {
		t.Fatalf("AICheckUnlockPayloadSHA256: %v", err)
	}
	return h.signChallenge(t, active.ActiveRevision, sha)
}

func (h *setupTestHarness) signSetupFinish(t *testing.T, req *appchannel.SetupFinishRequest) *configcontrol.UnlockProof {
	t.Helper()
	sha, err := appchannel.SetupFinishUnlockPayloadSHA256(req)
	if err != nil {
		t.Fatalf("SetupFinishUnlockPayloadSHA256: %v", err)
	}
	return h.signChallenge(t, req.BaseRevision, sha)
}

type redirectTransport struct {
	target *url.URL
	base   http.RoundTripper
}

func (rt *redirectTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	cloned := req.Clone(req.Context())
	cloned.URL.Scheme = rt.target.Scheme
	cloned.URL.Host = rt.target.Host
	cloned.Host = rt.target.Host
	return rt.base.RoundTrip(cloned)
}

func clientRedirectingToServer(srv *httptest.Server) func(egress.AICheckEndpoint, bool) (*http.Client, error) {
	u, _ := url.Parse(srv.URL)
	return func(_ egress.AICheckEndpoint, _ bool) (*http.Client, error) {
		return &http.Client{
			Transport: &redirectTransport{target: u, base: srv.Client().Transport},
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}, nil
	}
}

type fakeOllamaServer struct {
	mu             sync.Mutex
	srv            *httptest.Server
	tags           []map[string]any
	shows          map[string]map[string]any
	ps             []map[string]any
	created        []map[string]any
	hang           bool
	omitPS         bool
	toolCallOnStep bool
}

func newFakeOllamaServer(t *testing.T) *fakeOllamaServer {
	t.Helper()
	f := &fakeOllamaServer{
		shows:          make(map[string]map[string]any),
		toolCallOnStep: true,
	}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		hang := f.hang
		f.mu.Unlock()
		if hang {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(10 * time.Second):
				return
			}
		}
		switch r.URL.Path {
		case "/api/tags":
			f.mu.Lock()
			tags := f.tags
			f.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"models": tags})
		case "/api/show":
			var body struct {
				Model string `json:"model"`
				Name  string `json:"name"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			id := body.Model
			if id == "" {
				id = body.Name
			}
			f.mu.Lock()
			info, ok := f.shows[id]
			f.mu.Unlock()
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(info)
		case "/api/ps":
			f.mu.Lock()
			omit := f.omitPS
			ps := f.ps
			f.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			if omit {
				_, _ = w.Write([]byte(`{"models":[]}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"models": ps})
		case "/api/create":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.mu.Lock()
			f.created = append(f.created, body)
			copyName, _ := body["model"].(string)
			fromName, _ := body["from"].(string)
			numCtx := 32768
			if params, ok := body["parameters"].(map[string]any); ok {
				if v, ok := params["num_ctx"].(float64); ok && v > 0 {
					numCtx = int(v)
				}
			}
			f.tags = append(f.tags, map[string]any{
				"name":        copyName,
				"size":        int64(5000000000),
				"modified_at": time.Now().UTC().Format(time.RFC3339),
			})
			origShow := f.shows[fromName]
			newShow := map[string]any{
				"capabilities": []string{"completion", "tools"},
				"parameters":   "num_ctx " + jsonNumberString(numCtx) + "\n",
			}
			if origShow != nil {
				if mi, ok := origShow["model_info"]; ok {
					newShow["model_info"] = mi
				}
				if caps, ok := origShow["capabilities"]; ok {
					newShow["capabilities"] = caps
				}
			}
			f.shows[copyName] = newShow
			if !f.omitPS {
				f.ps = append(f.ps, map[string]any{
					"name":           copyName,
					"context_length": numCtx,
				})
			}
			f.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"success"}`))
		case "/v1/chat/completions":
			var reqBody struct {
				Model string `json:"model"`
				Tools []any  `json:"tools"`
			}
			_ = json.NewDecoder(r.Body).Decode(&reqBody)
			w.Header().Set("Content-Type", "text/event-stream")
			if len(reqBody.Tools) > 0 && f.toolCallOnStep {
				_, _ = w.Write([]byte("data: {\"id\":\"1\",\"model\":\"" + reqBody.Model + "\",\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"type\":\"function\",\"function\":{\"name\":\"setup_ping\",\"arguments\":\"{}\"}}]},\"finish_reason\":null}]}\n\n"))
				_, _ = w.Write([]byte("data: {\"id\":\"1\",\"model\":\"" + reqBody.Model + "\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n"))
				_, _ = w.Write([]byte("data: [DONE]\n\n"))
				return
			}
			_, _ = w.Write([]byte("data: {\"id\":\"1\",\"model\":\"" + reqBody.Model + "\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Hello from Ollama!\"},\"finish_reason\":null}]}\n\n"))
			_, _ = w.Write([]byte("data: {\"id\":\"1\",\"model\":\"" + reqBody.Model + "\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func jsonNumberString(n int) string {
	return strconv.Itoa(n)
}

func TestAILocalStatesRemoteFilteringTimeoutAndNonLoopbackEnvIgnored(t *testing.T) {
	fake := newFakeOllamaServer(t)
	fake.tags = []map[string]any{
		{"name": "old-tools:latest", "size": int64(3000000000), "modified_at": "2026-01-01T00:00:00Z"},
		{"name": "new-no-tools:latest", "size": int64(4000000000), "modified_at": "2026-06-01T00:00:00Z"},
		{"name": "qwen3:8b", "size": int64(5225388164), "modified_at": "2026-05-01T00:00:00Z"},
		{"name": "cloud-remote:latest", "size": int64(100), "modified_at": "2026-07-01T00:00:00Z", "remote_host": "https://ollama.com"},
		{"name": "cloud-proxy:latest", "size": int64(100), "modified_at": "2026-07-02T00:00:00Z", "remote_model": "gpt-5"},
	}
	fake.shows["old-tools:latest"] = map[string]any{
		"capabilities": []string{"completion", "tools"},
		"model_info":   map[string]any{"llama.context_length": 8192},
	}
	fake.shows["new-no-tools:latest"] = map[string]any{
		"capabilities": []string{"completion", "vision"},
		"model_info":   map[string]any{"gemma.context_length": 65536},
	}
	fake.shows["qwen3:8b"] = map[string]any{
		"capabilities": []string{"completion", "tools", "vision"},
		"model_info":   map[string]any{"qwen3.context_length": 40960},
	}

	t.Setenv("OLLAMA_HOST", fake.srv.URL)
	h := newSetupTestHarness(t, &ControlServiceOptions{
		OllamaLookPath: func(string) (string, error) { return "/usr/bin/ollama", nil },
	})

	res, err := h.svc.AILocal(t.Context())
	if err != nil {
		t.Fatalf("AILocal(running): %v", err)
	}
	if res.State != "running" || res.Recommended != "qwen3:8b" {
		t.Fatalf("AILocal = %+v, want state=running recommended=qwen3:8b", res)
	}
	if len(res.Models) != 3 {
		t.Fatalf("models count = %d, want 3 (remote_host/remote_model dropped): %+v", len(res.Models), res.Models)
	}
	for _, m := range res.Models {
		if strings.Contains(m.ID, "cloud-") {
			t.Fatalf("remote entry leaked into AILocal: %+v", m)
		}
	}

	fake.mu.Lock()
	fake.hang = true
	fake.mu.Unlock()
	start := time.Now()
	hangRes, err := h.svc.AILocal(t.Context())
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("AILocal(hang): %v", err)
	}
	if elapsed > 4500*time.Millisecond {
		t.Fatalf("AILocal took %v when Ollama hung, want <= 3s timeout", elapsed)
	}
	if hangRes.State != "installed" {
		t.Fatalf("AILocal(hang with binary installed) state = %q, want installed", hangRes.State)
	}

	hAbsent := newSetupTestHarness(t, &ControlServiceOptions{
		OllamaLookPath: func(string) (string, error) { return "", errors.New("not found") },
	})
	t.Setenv("OLLAMA_HOST", "http://127.0.0.1:1")
	absentRes, err := hAbsent.svc.AILocal(t.Context())
	if err != nil {
		t.Fatalf("AILocal(absent): %v", err)
	}
	if absentRes.State != "absent" {
		t.Fatalf("AILocal(absent) state = %q, want absent", absentRes.State)
	}

	t.Setenv("OLLAMA_HOST", "http://192.168.1.99:11434")
	if got := resolveLocalOllamaOrigin(); got != ollamaDefaultHost {
		t.Fatalf("resolveLocalOllamaOrigin with non-loopback OLLAMA_HOST = %q, want %q", got, ollamaDefaultHost)
	}
	t.Setenv("OLLAMA_HOST", "https://remote.example.com:11434")
	if got := resolveLocalOllamaOrigin(); got != ollamaDefaultHost {
		t.Fatalf("resolveLocalOllamaOrigin with remote hostname = %q, want %q", got, ollamaDefaultHost)
	}
}

func TestAICheckAllFourteenProblemsFromRecordedBodiesZeroRetries(t *testing.T) {
	t.Run("recorded provider HTTP error problems", func(t *testing.T) {
		cases := []struct {
			name        string
			provider    string
			status      int
			body        string
			wantProblem string
		}{
			{
				name:        "openai 401 key_rejected",
				provider:    "openai",
				status:      http.StatusUnauthorized,
				body:        `{"error":{"message":"Incorrect API key provided","type":"invalid_request_error","code":"invalid_api_key"}}`,
				wantProblem: aiProblemKeyRejected,
			},
			{
				name:        "anthropic 403 key_rejected",
				provider:    "anthropic",
				status:      http.StatusForbidden,
				body:        `{"type":"error","error":{"type":"permission_error","message":"Your API key does not have permission"}}`,
				wantProblem: aiProblemKeyRejected,
			},
			{
				name:        "gemini 400 API_KEY_INVALID key_rejected",
				provider:    "gemini",
				status:      http.StatusBadRequest,
				body:        `{"error":{"code":400,"message":"API key not valid. Please pass a valid API key.","status":"INVALID_ARGUMENT","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"API_KEY_INVALID"}]}}`,
				wantProblem: aiProblemKeyRejected,
			},
			{
				name:        "openrouter 402 no_credit",
				provider:    "openrouter",
				status:      http.StatusPaymentRequired,
				body:        `{"error":{"code":402,"message":"Insufficient credits. Add more using https://openrouter.ai/credits"}}`,
				wantProblem: aiProblemNoCredit,
			},
			{
				name:        "openai 429 insufficient_quota no_credit",
				provider:    "openai",
				status:      http.StatusTooManyRequests,
				body:        `{"error":{"message":"You exceeded your current quota, please check your plan and billing details.","type":"insufficient_quota","code":"insufficient_quota"}}`,
				wantProblem: aiProblemNoCredit,
			},
			{
				name:        "anthropic 400 credit balance no_credit",
				provider:    "anthropic",
				status:      http.StatusBadRequest,
				body:        `{"type":"error","error":{"type":"invalid_request_error","message":"Your credit balance is too low to access the Anthropic API."}}`,
				wantProblem: aiProblemNoCredit,
			},
			{
				name:        "openai 429 rate limit busy",
				provider:    "openai",
				status:      http.StatusTooManyRequests,
				body:        `{"error":{"message":"Rate limit reached for requests","type":"requests","code":"rate_limit_exceeded"}}`,
				wantProblem: aiProblemBusy,
			},
			{
				name:        "anthropic 529 overloaded busy",
				provider:    "anthropic",
				status:      529,
				body:        `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`,
				wantProblem: aiProblemBusy,
			},
			{
				name:        "openai 500 provider_error",
				provider:    "openai",
				status:      http.StatusInternalServerError,
				body:        `{"error":{"message":"The server had an error while processing your request.","type":"server_error"}}`,
				wantProblem: aiProblemProviderError,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var hits atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					hits.Add(1)
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(tc.body))
				}))
				defer srv.Close()

				h := newSetupTestHarness(t, &ControlServiceOptions{
					AICheckClient: clientRedirectingToServer(srv),
				})
				res, err := h.svc.AICheck(t.Context(), h.dev, &appchannel.AICheckRequest{
					Provider: tc.provider,
					APIKey:   "sk-recorded-fixture-key",
				})
				if err != nil {
					t.Fatalf("AICheck: %v", err)
				}
				if res.OK || res.Problem != tc.wantProblem {
					t.Fatalf("problem = %q (ok=%v msg=%q), want %q", res.Problem, res.OK, res.ProviderMessage, tc.wantProblem)
				}
				if hits.Load() != 1 {
					t.Fatalf("provider hits = %d, want 1 (zero retries)", hits.Load())
				}
			})
		}
	})

	t.Run("unreachable bad_address address_not_allowed choose_model model_missing no_tools no_answer", func(t *testing.T) {
		h := newSetupTestHarness(t, nil)

		for _, badURL := range []string{"http://llm.home.lan/v1", "https://100.64.0.10:8443/v1", "http://169.254.169.254/v1"} {
			res, err := h.svc.AICheck(t.Context(), h.dev, &appchannel.AICheckRequest{
				Provider: "custom",
				Protocol: "openai_chat_compat",
				BaseURL:  badURL,
				APIKey:   "sk-test",
			})
			if err != nil {
				t.Fatalf("AICheck(%s): %v", badURL, err)
			}
			if res.Problem != aiProblemAddressNotAllowed {
				t.Fatalf("AICheck(%s) problem = %q, want %q", badURL, res.Problem, aiProblemAddressNotAllowed)
			}
		}

		closedSrv := httptest.NewServer(http.NotFoundHandler())
		closedURL := closedSrv.URL
		closedSrv.Close()
		unreachReq := &appchannel.AICheckRequest{
			Provider:             "custom",
			Protocol:             "openai_chat_compat",
			BaseURL:              closedURL + "/v1",
			AllowPrivateEndpoint: true,
		}
		unreachReq.UnlockProof = h.signAICheck(t, unreachReq)
		unreachRes, err := h.svc.AICheck(t.Context(), h.dev, unreachReq)
		if err != nil || unreachRes.Problem != aiProblemUnreachable {
			t.Fatalf("unreachable = (%+v, %v), want problem=%q", unreachRes, err, aiProblemUnreachable)
		}

		notFoundSrv := httptest.NewServer(http.NotFoundHandler())
		defer notFoundSrv.Close()
		badAddrReq := &appchannel.AICheckRequest{
			Provider:             "custom",
			Protocol:             "openai_chat_compat",
			BaseURL:              notFoundSrv.URL + "/wrong",
			AllowPrivateEndpoint: true,
		}
		badAddrReq.UnlockProof = h.signAICheck(t, badAddrReq)
		badAddrRes, err := h.svc.AICheck(t.Context(), h.dev, badAddrReq)
		if err != nil || badAddrRes.Problem != aiProblemBadAddress {
			t.Fatalf("bad_address = (%+v, %v), want problem=%q", badAddrRes, err, aiProblemBadAddress)
		}

		catalogSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/models":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"data":[{"id":"unlisted-custom-model"}]}`))
			case "/v1/chat/completions":
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte("data: {\"id\":\"1\",\"model\":\"unlisted-custom-model\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Plain text only\"},\"finish_reason\":null}]}\n\n"))
				_, _ = w.Write([]byte("data: {\"id\":\"1\",\"model\":\"unlisted-custom-model\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"))
				_, _ = w.Write([]byte("data: [DONE]\n\n"))
			default:
				http.NotFound(w, r)
			}
		}))
		defer catalogSrv.Close()

		chooseReq := &appchannel.AICheckRequest{
			Provider:             "custom",
			Protocol:             "openai_chat_compat",
			BaseURL:              catalogSrv.URL + "/v1",
			AllowPrivateEndpoint: true,
		}
		chooseReq.UnlockProof = h.signAICheck(t, chooseReq)
		chooseRes, err := h.svc.AICheck(t.Context(), h.dev, chooseReq)
		if err != nil || chooseRes.Problem != aiProblemChooseModel || len(chooseRes.Models) != 1 {
			t.Fatalf("choose_model = (%+v, %v), want problem=%q", chooseRes, err, aiProblemChooseModel)
		}

		missingReq := &appchannel.AICheckRequest{
			Provider:             "custom",
			Protocol:             "openai_chat_compat",
			BaseURL:              catalogSrv.URL + "/v1",
			Model:                "does-not-exist",
			AllowPrivateEndpoint: true,
		}
		missingReq.UnlockProof = h.signAICheck(t, missingReq)
		missingRes, err := h.svc.AICheck(t.Context(), h.dev, missingReq)
		if err != nil || missingRes.Problem != aiProblemModelMissing {
			t.Fatalf("model_missing = (%+v, %v), want problem=%q", missingRes, err, aiProblemModelMissing)
		}

		noToolsReq := &appchannel.AICheckRequest{
			Provider:             "custom",
			Protocol:             "openai_chat_compat",
			BaseURL:              catalogSrv.URL + "/v1",
			Model:                "unlisted-custom-model",
			AllowPrivateEndpoint: true,
		}
		noToolsReq.UnlockProof = h.signAICheck(t, noToolsReq)
		noToolsRes, err := h.svc.AICheck(t.Context(), h.dev, noToolsReq)
		if err != nil || noToolsRes.Problem != aiProblemNoTools {
			t.Fatalf("no_tools = (%+v, %v), want problem=%q", noToolsRes, err, aiProblemNoTools)
		}

		emptySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/models":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"data":[{"id":"silent-model"}]}`))
			case "/v1/chat/completions":
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte("data: {\"id\":\"1\",\"model\":\"silent-model\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"))
				_, _ = w.Write([]byte("data: [DONE]\n\n"))
			default:
				http.NotFound(w, r)
			}
		}))
		defer emptySrv.Close()

		noAnsReq := &appchannel.AICheckRequest{
			Provider:             "custom",
			Protocol:             "openai_chat_compat",
			BaseURL:              emptySrv.URL + "/v1",
			Model:                "silent-model",
			AllowPrivateEndpoint: true,
		}
		noAnsReq.UnlockProof = h.signAICheck(t, noAnsReq)
		noAnsRes, err := h.svc.AICheck(t.Context(), h.dev, noAnsReq)
		if err != nil || noAnsRes.Problem != aiProblemNoAnswer {
			t.Fatalf("no_answer = (%+v, %v), want problem=%q", noAnsRes, err, aiProblemNoAnswer)
		}
	})

	t.Run("local_not_running local_no_model and little_room with give_more_room", func(t *testing.T) {
		h := newSetupTestHarness(t, nil)
		t.Setenv("OLLAMA_HOST", "http://127.0.0.1:1")
		notRunRes, err := h.svc.AICheck(t.Context(), h.dev, &appchannel.AICheckRequest{Provider: "ollama"})
		if err != nil || notRunRes.Problem != aiProblemLocalNotRunning {
			t.Fatalf("local_not_running = (%+v, %v), want %q", notRunRes, err, aiProblemLocalNotRunning)
		}

		fake := newFakeOllamaServer(t)
		t.Setenv("OLLAMA_HOST", fake.srv.URL)
		fake.tags = []map[string]any{
			{"name": "only-remote:latest", "remote_host": "https://ollama.com"},
		}
		noModelRes, err := h.svc.AICheck(t.Context(), h.dev, &appchannel.AICheckRequest{Provider: "ollama"})
		if err != nil || noModelRes.Problem != aiProblemLocalNoModel {
			t.Fatalf("local_no_model = (%+v, %v), want %q", noModelRes, err, aiProblemLocalNoModel)
		}

		fake.tags = []map[string]any{
			{"name": "library/qwen3:8b", "size": int64(5000000000), "modified_at": "2026-05-01T00:00:00Z"},
		}
		fake.shows["library/qwen3:8b"] = map[string]any{
			"capabilities": []string{"completion", "tools"},
			"model_info":   map[string]any{"qwen3.context_length": 40960},
		}
		fake.omitPS = true

		smallRes, err := h.svc.AICheck(t.Context(), h.dev, &appchannel.AICheckRequest{
			Provider: "ollama",
			Model:    "library/qwen3:8b",
		})
		if err != nil {
			t.Fatalf("AICheck(little_room): %v", err)
		}
		if smallRes.OK || smallRes.Problem != aiProblemLittleRoom || smallRes.ContextTokens != 4096 || smallRes.ContextNeeded != 16384 || smallRes.CanGiveMoreRoom == nil || !*smallRes.CanGiveMoreRoom {
			t.Fatalf("little_room response = %+v, want context=4096 needed=16384 can_give_more_room=true", smallRes)
		}

		moreRoomRes, err := h.svc.AICheck(t.Context(), h.dev, &appchannel.AICheckRequest{
			Provider:     "ollama",
			Model:        "library/qwen3:8b",
			GiveMoreRoom: true,
		})
		if err != nil {
			t.Fatalf("AICheck(give_more_room): %v", err)
		}
		if !moreRoomRes.OK || moreRoomRes.Model != "aura-library-qwen3-8b" || moreRoomRes.ContextTokens != 32768 {
			t.Fatalf("give_more_room response = %+v, want ok=true model=aura-library-qwen3-8b context=32768", moreRoomRes)
		}
		if len(fake.created) != 1 || fake.created[0]["from"] != "library/qwen3:8b" || fake.created[0]["model"] != "aura-library-qwen3-8b" {
			t.Fatalf("unexpected /api/create call: %+v", fake.created)
		}

		finishReq := &appchannel.SetupFinishRequest{
			Provider:     "ollama",
			Model:        "aura-library-qwen3-8b",
			OwnerName:    "Owner",
			TimeZone:     "Asia/Jakarta",
			ApprovalMode: "auto_safe",
			BaseRevision: 0,
		}
		finishReq.UnlockProof = h.signSetupFinish(t, finishReq)
		finRes, err := h.svc.SetupFinish(t.Context(), h.dev, finishReq)
		if err != nil {
			t.Fatalf("SetupFinish(ollama copy): %v", err)
		}
		if finRes.Revision != 1 || !finRes.Restarting {
			t.Fatalf("SetupFinish = %+v", finRes)
		}
		eff, _, err := h.svc.currentEffectiveLocked(t.Context())
		if err != nil {
			t.Fatalf("currentEffectiveLocked: %v", err)
		}
		def := eff.Config.Models.Definitions["ollama_aura_library_qwen3_8b"]
		if def.Capabilities.ContextTokens != 32768 {
			t.Fatalf("saved context_tokens = %d, want 32768 (measured, not advertised 40960)", def.Capabilities.ContextTokens)
		}
	})
}

func TestAICheckSecretCanaryNeverLeaksInOutputsOrRevisions(t *testing.T) {
	const canary = "sk-ultra-secret-canary-424242999"

	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"message":"echoed key ` + canary + ` in error"}}`))
	}))
	defer failSrv.Close()

	var failLogBuf bytes.Buffer
	hFail := newSetupTestHarness(t, &ControlServiceOptions{
		AICheckClient: clientRedirectingToServer(failSrv),
		Logger:        slog.New(slog.NewJSONHandler(&failLogBuf, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	failRes, err := hFail.svc.AICheck(t.Context(), hFail.dev, &appchannel.AICheckRequest{
		Provider: "openai",
		APIKey:   canary,
	})
	if err != nil {
		t.Fatalf("AICheck(fail): %v", err)
	}
	failJSON, err := json.Marshal(failRes)
	if err != nil {
		t.Fatalf("marshal failRes: %v", err)
	}
	if strings.Contains(string(failJSON), canary) {
		t.Fatalf("secret canary leaked in failed check response: %s", failJSON)
	}
	if strings.Contains(failLogBuf.String(), canary) {
		t.Fatalf("secret canary leaked in failed check logs: %s", failLogBuf.String())
	}

	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"gpt-5"}]}`))
		case "/v1/responses":
			var body struct {
				Tools []any `json:"tools"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			w.Header().Set("Content-Type", "text/event-stream")
			if len(body.Tools) > 0 {
				_, _ = w.Write([]byte("data: {\"type\":\"response.completed\",\"response\":{\"id\":\"r2\",\"model\":\"gpt-5\",\"status\":\"completed\",\"output\":[{\"type\":\"function_call\",\"call_id\":\"c1\",\"name\":\"setup_ping\",\"arguments\":\"{}\"}]}}\n\n"))
				return
			}
			_, _ = w.Write([]byte("data: {\"type\":\"response.output_text.delta\",\"delta\":\"Hello with echoed " + canary + "\"}\n\n"))
			_, _ = w.Write([]byte("data: {\"type\":\"response.completed\",\"response\":{\"id\":\"r1\",\"model\":\"gpt-5\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"Hello with echoed " + canary + "\"}]}]}}\n\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer okSrv.Close()

	var okLogBuf bytes.Buffer
	hOK := newSetupTestHarness(t, &ControlServiceOptions{
		AICheckClient: clientRedirectingToServer(okSrv),
		Logger:        slog.New(slog.NewJSONHandler(&okLogBuf, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	okRes, err := hOK.svc.AICheck(t.Context(), hOK.dev, &appchannel.AICheckRequest{
		Provider: "openai",
		APIKey:   canary,
	})
	if err != nil || !okRes.OK {
		t.Fatalf("AICheck(ok): err=%v res=%+v", err, okRes)
	}
	okJSON, err := json.Marshal(okRes)
	if err != nil {
		t.Fatalf("marshal okRes: %v", err)
	}
	if strings.Contains(string(okJSON), canary) {
		t.Fatalf("secret canary leaked in passed check response: %s", okJSON)
	}
	if strings.Contains(okLogBuf.String(), canary) {
		t.Fatalf("secret canary leaked in passed check logs: %s", okLogBuf.String())
	}

	limit := int64(10_000_000)
	finReq := &appchannel.SetupFinishRequest{
		Provider:         "openai",
		Model:            "gpt-5",
		APIKey:           canary,
		DailyLimitMicros: &limit,
		OwnerName:        "Owner",
		TimeZone:         "Asia/Jakarta",
		ApprovalMode:     "auto_safe",
		BaseRevision:     0,
	}
	finReq.UnlockProof = hOK.signSetupFinish(t, finReq)
	if _, err := hOK.svc.SetupFinish(t.Context(), hOK.dev, finReq); err != nil {
		t.Fatalf("SetupFinish: %v", err)
	}
	if strings.Contains(okLogBuf.String(), canary) {
		t.Fatalf("secret canary leaked in setup finish logs: %s", okLogBuf.String())
	}
	revs, err := hOK.svc.ListRevisions(t.Context(), 10, 0)
	if err != nil {
		t.Fatalf("ListRevisions: %v", err)
	}
	revJSON, err := json.Marshal(revs)
	if err != nil {
		t.Fatalf("marshal revs: %v", err)
	}
	if strings.Contains(string(revJSON), canary) {
		t.Fatalf("secret canary leaked in config_revision: %s", revJSON)
	}
	eff, _, err := hOK.svc.currentEffectiveLocked(t.Context())
	if err != nil {
		t.Fatalf("currentEffectiveLocked: %v", err)
	}
	exported, err := ExportEffectiveYAML(eff)
	if err != nil {
		t.Fatalf("ExportEffectiveYAML: %v", err)
	}
	if strings.Contains(string(exported), canary) {
		t.Fatalf("secret canary leaked in exported YAML: %s", exported)
	}
	configState, err := hOK.svc.GetConfig(t.Context(), "")
	if err != nil {
		t.Fatalf("GetConfig: %v", err)
	}
	cfgJSON, err := json.Marshal(configState)
	if err != nil {
		t.Fatalf("marshal GetConfig: %v", err)
	}
	if strings.Contains(string(cfgJSON), canary) {
		t.Fatalf("secret canary leaked in GetConfig output: %s", cfgJSON)
	}
}

func TestSetupFinishGuardsCacheInvalidationAndAtomicRollback(t *testing.T) {
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"gpt-5-mini"},{"id":"gpt-5"}]}`))
		case "/v1/responses":
			var body struct {
				Tools []any `json:"tools"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			w.Header().Set("Content-Type", "text/event-stream")
			if len(body.Tools) > 0 {
				_, _ = w.Write([]byte("data: {\"type\":\"response.completed\",\"response\":{\"id\":\"r2\",\"model\":\"gpt-5-mini\",\"status\":\"completed\",\"output\":[{\"type\":\"function_call\",\"call_id\":\"c1\",\"name\":\"setup_ping\",\"arguments\":\"{}\"}]}}\n\n"))
				return
			}
			_, _ = w.Write([]byte("data: {\"type\":\"response.completed\",\"response\":{\"id\":\"r1\",\"model\":\"gpt-5-mini\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"Hi!\"}]}]}}\n\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer okSrv.Close()

	h := newSetupTestHarness(t, &ControlServiceOptions{
		AICheckClient: clientRedirectingToServer(okSrv),
	})

	if _, err := h.secrets.Put(t.Context(), "openai_api_key", "old-existing-key", configcontrol.MeshScopeGlobal, "owner"); err != nil {
		t.Fatalf("seed old key: %v", err)
	}

	noCheckReq := &appchannel.SetupFinishRequest{
		Provider:     "openai",
		Model:        "gpt-5-mini",
		APIKey:       "sk-new-key-1",
		OwnerName:    "Owner",
		TimeZone:     "Asia/Jakarta",
		ApprovalMode: "auto_safe",
		BaseRevision: 0,
	}
	proofBeforeCheck := h.signSetupFinish(t, noCheckReq)
	noCheckReq.UnlockProof = proofBeforeCheck
	if _, err := h.svc.SetupFinish(t.Context(), h.dev, noCheckReq); !fault.HasCode(err, configcontrol.ErrorCodeSetupCheckRequired) {
		t.Fatalf("expected setup_check_required, got %v", err)
	}

	if _, err := h.svc.AICheck(t.Context(), h.dev, &appchannel.AICheckRequest{
		Provider: "openai",
		Model:    "gpt-5-mini",
		APIKey:   "sk-new-key-1",
	}); err != nil {
		t.Fatalf("AICheck: %v", err)
	}

	changedKeyReq := *noCheckReq
	changedKeyReq.APIKey = "sk-different-key"
	changedKeyReq.UnlockProof = h.signSetupFinish(t, &changedKeyReq)
	if _, err := h.svc.SetupFinish(t.Context(), h.dev, &changedKeyReq); !fault.HasCode(err, configcontrol.ErrorCodeSetupCheckRequired) {
		t.Fatalf("changed key must invalidate check, got %v", err)
	}

	changedModelReq := *noCheckReq
	changedModelReq.Model = "gpt-5"
	changedModelReq.UnlockProof = h.signSetupFinish(t, &changedModelReq)
	if _, err := h.svc.SetupFinish(t.Context(), h.dev, &changedModelReq); !fault.HasCode(err, configcontrol.ErrorCodeSetupCheckRequired) {
		t.Fatalf("changed model must invalidate check, got %v", err)
	}

	if _, err := h.db.ExecContext(t.Context(), `
		CREATE TRIGGER fail_after_secret_put
		BEFORE INSERT ON config_revision
		BEGIN
			SELECT RAISE(ABORT, 'injected revision failure');
		END`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}

	if _, err := h.svc.SetupFinish(t.Context(), h.dev, noCheckReq); err == nil {
		t.Fatal("expected injected failure inside SetupFinish transaction")
	}
	gotDBKey, err := h.secrets.Get(t.Context(), "openai_api_key")
	if err != nil || gotDBKey != "old-existing-key" {
		t.Fatalf("SQLite key after rollback = (%q, %v), want old-existing-key", gotDBKey, err)
	}
	if gotMemKey := h.vault.Raw("vault:openai_api_key"); gotMemKey != "old-existing-key" {
		t.Fatalf("in-memory vault key after rollback = %q, want old-existing-key", gotMemKey)
	}
	active, _, err := h.store.Active(t.Context())
	if err != nil || active.ActiveRevision != 0 {
		t.Fatalf("active revision after rollback = (%d, %v), want 0", active.ActiveRevision, err)
	}

	if _, err := h.db.ExecContext(t.Context(), `DROP TRIGGER fail_after_secret_put`); err != nil {
		t.Fatalf("drop trigger: %v", err)
	}

	if _, err := h.svc.SetupFinish(t.Context(), h.dev, noCheckReq); err != nil {
		t.Fatalf("SetupFinish with preserved unconsumed proof: %v", err)
	}
	gotDBKeyAfter, err := h.secrets.Get(t.Context(), "openai_api_key")
	if err != nil || gotDBKeyAfter != "sk-new-key-1" {
		t.Fatalf("SQLite key after commit = (%q, %v), want sk-new-key-1", gotDBKeyAfter, err)
	}
	if gotMemKeyAfter := h.vault.Raw("vault:openai_api_key"); gotMemKeyAfter != "sk-new-key-1" {
		t.Fatalf("in-memory vault key after commit = %q, want sk-new-key-1", gotMemKeyAfter)
	}

	if _, err := h.svc.SetupFinish(t.Context(), h.dev, noCheckReq); !fault.HasCode(err, configcontrol.ErrorCodeSetupAlreadyFinished) {
		t.Fatalf("second finish expected setup_already_finished, got %v", err)
	}
}

func TestSetupProgressLocksAndTimezoneInheritanceAndExport(t *testing.T) {
	dir := t.TempDir()
	unlockedPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(unlockedPath, []byte("version: 1\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	hUnlocked := newSetupTestHarness(t, &ControlServiceOptions{BaseYAMLPath: unlockedPath})
	prog, err := hUnlocked.svc.SetupProgress(t.Context())
	if err != nil {
		t.Fatalf("SetupProgress(unlocked): %v", err)
	}
	if !prog.NeedsAI || prog.ConfigFile != "" {
		t.Fatalf("present unlocked file should not set config_file: %+v", prog)
	}

	lockedPath := filepath.Join(dir, "locked.yaml")
	if err := os.WriteFile(lockedPath, []byte("version: 1\nconfig_mode: gitops_locked\n"), 0o600); err != nil {
		t.Fatalf("write locked config: %v", err)
	}
	hLocked := newSetupTestHarness(t, &ControlServiceOptions{BaseYAMLPath: lockedPath})
	lockedProg, err := hLocked.svc.SetupProgress(t.Context())
	if err != nil {
		t.Fatalf("SetupProgress(locked): %v", err)
	}
	if lockedProg.ConfigFile != lockedPath {
		t.Fatalf("gitops_locked config_file = %q, want %q", lockedProg.ConfigFile, lockedPath)
	}
	finLockedReq := &appchannel.SetupFinishRequest{
		Provider:     "ollama",
		Model:        "qwen3:8b",
		BaseRevision: 0,
	}
	_, finLockedErr := hLocked.svc.SetupFinish(t.Context(), hLocked.dev, finLockedReq)
	var lockedErr *appchannel.ConfigLockedError
	if !errors.As(finLockedErr, &lockedErr) || lockedErr.File != lockedPath {
		t.Fatalf("expected ConfigLockedError with file=%q, got %v", lockedPath, finLockedErr)
	}

	t.Setenv("AURA_OWNER_TIMEZONE", "Asia/Jakarta")
	fake := newFakeOllamaServer(t)
	fake.tags = []map[string]any{
		{"name": "qwen3:8b", "size": int64(5000000000), "modified_at": "2026-05-01T00:00:00Z"},
	}
	fake.shows["qwen3:8b"] = map[string]any{
		"capabilities": []string{"completion", "tools"},
		"model_info":   map[string]any{"qwen3.context_length": 40960},
		"parameters":   "num_ctx 32768\n",
	}
	fake.ps = []map[string]any{{"name": "qwen3:8b", "context_length": 32768}}
	t.Setenv("OLLAMA_HOST", fake.srv.URL)

	hEnv := newSetupTestHarness(t, nil)
	envProg, err := hEnv.svc.SetupProgress(t.Context())
	if err != nil {
		t.Fatalf("SetupProgress(env): %v", err)
	}
	foundLockedTZ := false
	for _, f := range envProg.Locked {
		if f == "owner.timezone" {
			foundLockedTZ = true
		}
	}
	if !foundLockedTZ {
		t.Fatalf("expected owner.timezone in locked, got %v", envProg.Locked)
	}

	if _, err := hEnv.svc.AICheck(t.Context(), hEnv.dev, &appchannel.AICheckRequest{Provider: "ollama"}); err != nil {
		t.Fatalf("AICheck(ollama): %v", err)
	}
	finEnvReq := &appchannel.SetupFinishRequest{
		Provider:     "ollama",
		Model:        "qwen3:8b",
		OwnerName:    "Angga",
		TimeZone:     "Europe/Berlin",
		ApprovalMode: "strict",
		BaseRevision: 0,
	}
	finEnvReq.UnlockProof = hEnv.signSetupFinish(t, finEnvReq)
	if _, err := hEnv.svc.SetupFinish(t.Context(), hEnv.dev, finEnvReq); err != nil {
		t.Fatalf("SetupFinish with env-locked timezone should succeed: %v", err)
	}

	eff, _, err := hEnv.svc.currentEffectiveLocked(t.Context())
	if err != nil {
		t.Fatalf("currentEffectiveLocked: %v", err)
	}
	if eff.Config.Scheduler.DefaultTimezone != "Asia/Jakarta" || eff.Config.Proactive.Timezone != "Asia/Jakarta" || eff.Config.Broadcast.Timezone != "Asia/Jakarta" {
		t.Fatalf("inherited timezones = (%q, %q, %q), want Asia/Jakarta", eff.Config.Scheduler.DefaultTimezone, eff.Config.Proactive.Timezone, eff.Config.Broadcast.Timezone)
	}

	proStore, err := proactive.NewSQLiteStore(hEnv.db)
	if err != nil {
		t.Fatalf("proactive.NewSQLiteStore: %v", err)
	}
	unclaimedCfg := proactive.Default()
	unclaimedCfg.Timezone = "UTC"
	if err := proStore.UpdateLastCheckAt(t.Context(), &unclaimedCfg, time.Now().UTC(), time.Now().UTC()); err != nil {
		t.Fatalf("UpdateLastCheckAt while unclaimed: %v", err)
	}
	stAfterSetup, err := proStore.LoadState(t.Context(), &eff.Config.Proactive)
	if err != nil {
		t.Fatalf("proactive.LoadState after setup: %v", err)
	}
	if stAfterSetup.Timezone != "Asia/Jakarta" || !stAfterSetup.TimezoneInherited {
		t.Fatalf("proactive state after unclaimed start + setup = %+v, want Asia/Jakarta inherited", stAfterSetup)
	}

	stExplicit := *stAfterSetup
	stExplicit.Timezone = "Europe/Berlin"
	stExplicit.TimezoneInherited = false
	if err := proStore.SaveState(t.Context(), &stExplicit); err != nil {
		t.Fatalf("SaveState explicit tz: %v", err)
	}
	stReloaded, err := proStore.LoadState(t.Context(), &eff.Config.Proactive)
	if err != nil {
		t.Fatalf("LoadState explicit tz: %v", err)
	}
	if stReloaded.Timezone != "Europe/Berlin" || stReloaded.TimezoneInherited {
		t.Fatalf("explicit proactive timezone was not preserved: %+v", stReloaded)
	}

	exported, _, err := hEnv.svc.ExportYAML(t.Context())
	if err != nil {
		t.Fatalf("ExportYAML: %v", err)
	}
	exportedMap, err := ParseYAMLToMap(exported)
	if err != nil {
		t.Fatalf("ParseYAMLToMap: %v", err)
	}
	if schedMap, ok := exportedMap["scheduler"].(map[string]any); ok {
		if _, exists := schedMap["default_timezone"]; exists {
			t.Fatalf("export must omit inherited scheduler.default_timezone:\n%s", exported)
		}
	}
	if proMap, ok := exportedMap["proactive"].(map[string]any); ok {
		if _, exists := proMap["timezone"]; exists {
			t.Fatalf("export must omit inherited proactive.timezone:\n%s", exported)
		}
	}
	if bcMap, ok := exportedMap["broadcast"].(map[string]any); ok {
		if _, exists := bcMap["timezone"]; exists {
			t.Fatalf("export must omit inherited broadcast.timezone:\n%s", exported)
		}
	}
}

func TestAICheckConcurrencyAndRateLimit(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	h := newSetupTestHarness(t, &ControlServiceOptions{
		AICheckClient: clientRedirectingToServer(srv),
	})

	done := make(chan error, 1)
	go func() {
		_, err := h.svc.AICheck(t.Context(), h.dev, &appchannel.AICheckRequest{
			Provider: "openai",
			APIKey:   "sk-concurrent-1",
		})
		done <- err
	}()

	<-started
	_, err := h.svc.AICheck(t.Context(), h.dev, &appchannel.AICheckRequest{
		Provider: "openai",
		APIKey:   "sk-concurrent-2",
	})
	if !fault.HasCode(err, configcontrol.ErrorCodeCheckRunning) {
		close(release)
		t.Fatalf("expected check_running, got %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("first concurrent check returned error: %v", err)
	}

	fastSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer fastSrv.Close()
	hRate := newSetupTestHarness(t, &ControlServiceOptions{
		AICheckClient: clientRedirectingToServer(fastSrv),
	})
	for i := range aiCheckRateLimitPerMin {
		if _, err := hRate.svc.AICheck(t.Context(), hRate.dev, &appchannel.AICheckRequest{
			Provider: "openai",
			APIKey:   "sk-rate-test",
		}); err != nil {
			t.Fatalf("check %d unexpected error: %v", i, err)
		}
	}
	if _, err := hRate.svc.AICheck(t.Context(), hRate.dev, &appchannel.AICheckRequest{
		Provider: "openai",
		APIKey:   "sk-rate-test",
	}); !fault.HasCode(err, configcontrol.ErrorCodeRateLimited) {
		t.Fatalf("11th check expected rate_limited, got %v", err)
	}
}

func TestAICheckHTTPSHostnamePrivateAndRFC1918LiteralAddresses(t *testing.T) {
	var hits atomic.Int32
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"home-model"}]}`))
		case "/v1/chat/completions":
			var reqBody struct {
				Tools []any `json:"tools"`
			}
			_ = json.NewDecoder(r.Body).Decode(&reqBody)
			w.Header().Set("Content-Type", "text/event-stream")
			if len(reqBody.Tools) > 0 {
				_, _ = w.Write([]byte("data: {\"id\":\"1\",\"model\":\"home-model\",\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"type\":\"function\",\"function\":{\"name\":\"setup_ping\",\"arguments\":\"{}\"}}]},\"finish_reason\":null}]}\n\n"))
				_, _ = w.Write([]byte("data: {\"id\":\"1\",\"model\":\"home-model\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n"))
				_, _ = w.Write([]byte("data: [DONE]\n\n"))
				return
			}
			_, _ = w.Write([]byte("data: {\"id\":\"1\",\"model\":\"home-model\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Hello from home!\"},\"finish_reason\":null}]}\n\n"))
			_, _ = w.Write([]byte("data: {\"id\":\"1\",\"model\":\"home-model\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer tlsSrv.Close()

	_, port, err := net.SplitHostPort(tlsSrv.Listener.Addr().String())
	if err != nil {
		t.Fatalf("SplitHostPort: %v", err)
	}
	tr, ok := tlsSrv.Client().Transport.(*http.Transport)
	if !ok {
		t.Fatal("expected *http.Transport")
	}
	rootCAs := tr.TLSClientConfig.RootCAs
	resolver := staticTestResolver{ips: []net.IP{net.ParseIP("127.0.0.1")}}

	h := newSetupTestHarness(t, &ControlServiceOptions{
		EgressResolver:    resolver,
		AICheckTLSRootCAs: rootCAs,
	})

	_, err = h.svc.AICheck(t.Context(), h.dev, &appchannel.AICheckRequest{
		Provider: "custom",
		Protocol: "openai_chat_compat",
		BaseURL:  "https://example.com:" + port + "/v1",
		Model:    "home-model",
		APIKey:   "sk-home-key",
	})
	if !fault.HasCode(err, configcontrol.ErrorCodeUnlockRequired) {
		t.Fatalf("hostname resolving to private IP without consent must return unlock_required, got %v", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("server received %d hits without consent, want 0", hits.Load())
	}

	req := &appchannel.AICheckRequest{
		Provider:             "custom",
		Protocol:             "openai_chat_compat",
		BaseURL:              "https://example.com:" + port + "/v1",
		Model:                "home-model",
		APIKey:               "sk-home-key",
		AllowPrivateEndpoint: true,
	}
	req.UnlockProof = h.signAICheck(t, req)
	res, err := h.svc.AICheck(t.Context(), h.dev, req)
	if err != nil || !res.OK {
		t.Fatalf("AICheck(https hostname to private IP with consent): err=%v res=%+v", err, res)
	}
	if res.Local {
		t.Fatalf("expected HTTPS hostname resolving home to be saved as normal provider (local=false), got %+v", res)
	}
}

type staticTestResolver struct {
	ips []net.IP
}

func (r staticTestResolver) LookupIP(_ context.Context, _ string) ([]net.IP, error) {
	return r.ips, nil
}

type sequenceTestResolver struct {
	mu      sync.Mutex
	results [][]net.IP
	idx     int
}

func (r *sequenceTestResolver) LookupIP(_ context.Context, _ string) ([]net.IP, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.results) == 0 {
		return nil, nil
	}
	if r.idx >= len(r.results) {
		return r.results[len(r.results)-1], nil
	}
	out := r.results[r.idx]
	r.idx++
	return out, nil
}

func TestAICheckToolStepDNSRebindToDisallowedIPReturnsAddressNotAllowed(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"home-model"}]}`))
		case "/v1/chat/completions":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"id\":\"c1\",\"model\":\"home-model\",\"choices\":[{\"delta\":{\"content\":\"Hello!\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatalf("SplitHostPort: %v", err)
	}
	tr, ok := srv.Client().Transport.(*http.Transport)
	if !ok {
		t.Fatal("expected *http.Transport")
	}

	resolver := &sequenceTestResolver{
		results: [][]net.IP{
			{net.ParseIP("127.0.0.1")},
			{net.ParseIP("127.0.0.1")},
			{net.ParseIP("100.64.0.10")},
		},
	}

	h := newSetupTestHarness(t, &ControlServiceOptions{
		EgressResolver:    resolver,
		AICheckTLSRootCAs: tr.TLSClientConfig.RootCAs,
	})
	req := &appchannel.AICheckRequest{
		Provider:             "custom",
		Protocol:             "openai_chat_compat",
		BaseURL:              "https://example.com:" + port + "/v1",
		Model:                "home-model",
		APIKey:               "sk-home-key",
		AllowPrivateEndpoint: true,
	}
	req.UnlockProof = h.signAICheck(t, req)
	res, err := h.svc.AICheck(t.Context(), h.dev, req)
	if err != nil {
		t.Fatalf("AICheck: %v", err)
	}
	if res.OK || res.Problem != aiProblemAddressNotAllowed {
		t.Fatalf("expected problem=address_not_allowed on tool-step CGNAT rebind, got %+v", res)
	}
}

func TestSetupFinishOmitsDefaultPortsOnSavedCustomBaseURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"custom-m"}]}`))
		case "/v1/chat/completions":
			var body struct {
				Tools []any `json:"tools"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			w.Header().Set("Content-Type", "text/event-stream")
			if len(body.Tools) > 0 {
				_, _ = w.Write([]byte("data: {\"id\":\"c2\",\"model\":\"custom-m\",\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"type\":\"function\",\"function\":{\"name\":\"setup_ping\",\"arguments\":\"{}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n"))
				return
			}
			_, _ = w.Write([]byte("data: {\"id\":\"c1\",\"model\":\"custom-m\",\"choices\":[{\"delta\":{\"content\":\"Hello!\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Run("https hostname omits :443", func(t *testing.T) {
		h := newSetupTestHarness(t, &ControlServiceOptions{
			AICheckClient: clientRedirectingToServer(srv),
		})
		chkRes, err := h.svc.AICheck(t.Context(), h.dev, &appchannel.AICheckRequest{
			Provider: "custom",
			Protocol: "openai_chat_compat",
			BaseURL:  "https://api.example.com/v1",
			Model:    "custom-m",
			APIKey:   "sk-custom-443",
		})
		if err != nil || !chkRes.OK {
			t.Fatalf("AICheck: err=%v res=%+v", err, chkRes)
		}
		finReq := &appchannel.SetupFinishRequest{
			Provider:     "custom",
			Protocol:     "openai_chat_compat",
			BaseURL:      "https://api.example.com/v1",
			Model:        "custom-m",
			APIKey:       "sk-custom-443",
			ApprovalMode: "auto_safe",
			BaseRevision: 0,
		}
		finReq.UnlockProof = h.signSetupFinish(t, finReq)
		if _, err := h.svc.SetupFinish(t.Context(), h.dev, finReq); err != nil {
			t.Fatalf("SetupFinish: %v", err)
		}
		eff, _, err := h.svc.currentEffectiveLocked(t.Context())
		if err != nil {
			t.Fatalf("currentEffectiveLocked: %v", err)
		}
		preset := eff.Config.Models.Providers["custom"]
		if preset.BaseURL != "https://api.example.com/v1" {
			t.Fatalf("saved provider base_url = %q, want https://api.example.com/v1", preset.BaseURL)
		}
	})

	t.Run("http rfc1918 omits :80", func(t *testing.T) {
		h := newSetupTestHarness(t, &ControlServiceOptions{
			AICheckClient: clientRedirectingToServer(srv),
		})
		chkReq := &appchannel.AICheckRequest{
			Provider:             "custom",
			Protocol:             "openai_chat_compat",
			BaseURL:              "http://192.168.1.50/v1",
			Model:                "custom-m",
			AllowPrivateEndpoint: true,
		}
		chkReq.UnlockProof = h.signAICheck(t, chkReq)
		chkRes, err := h.svc.AICheck(t.Context(), h.dev, chkReq)
		if err != nil || !chkRes.OK {
			t.Fatalf("AICheck: err=%v res=%+v", err, chkRes)
		}
		finReq := &appchannel.SetupFinishRequest{
			Provider:     "custom",
			Protocol:     "openai_chat_compat",
			BaseURL:      "http://192.168.1.50/v1",
			Model:        "custom-m",
			ApprovalMode: "auto_safe",
			BaseRevision: 0,
		}
		finReq.UnlockProof = h.signSetupFinish(t, finReq)
		if _, err := h.svc.SetupFinish(t.Context(), h.dev, finReq); err != nil {
			t.Fatalf("SetupFinish: %v", err)
		}
		eff, _, err := h.svc.currentEffectiveLocked(t.Context())
		if err != nil {
			t.Fatalf("currentEffectiveLocked: %v", err)
		}
		def := eff.Config.Models.Definitions["custom_custom_m"]
		if def.BaseURL != "http://192.168.1.50/v1" {
			t.Fatalf("saved local base_url = %q, want http://192.168.1.50/v1", def.BaseURL)
		}
	})
}
