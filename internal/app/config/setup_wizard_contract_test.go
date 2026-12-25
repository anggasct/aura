package config

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/egress"
)

func TestSetupFinishGoldenRevisions(t *testing.T) {
	t.Run("public openai golden revision", func(t *testing.T) {
		srv := httptest.NewServer(newStrictStandinHandler(t, "openai_responses", "gpt-5-mini", "sk-golden-openai"))
		defer srv.Close()

		h := newSetupTestHarness(t, &ControlServiceOptions{
			AICheckClient: clientRedirectingToServer(srv),
		})
		res, err := h.svc.AICheck(t.Context(), h.dev, &appchannel.AICheckRequest{
			Provider: "openai",
			Model:    "gpt-5-mini",
			APIKey:   "sk-golden-openai",
		})
		if err != nil || !res.OK {
			t.Fatalf("AICheck(openai): err=%v res=%+v", err, res)
		}

		limit := int64(10_000_000)
		finReq := &appchannel.SetupFinishRequest{
			Provider:         "openai",
			Model:            "gpt-5-mini",
			APIKey:           "sk-golden-openai",
			DailyLimitMicros: &limit,
			OwnerName:        "Angga",
			TimeZone:         "Asia/Jakarta",
			ApprovalMode:     "auto_safe",
			BaseRevision:     0,
		}
		finReq.UnlockProof = h.signSetupFinish(t, finReq)
		if _, err := h.svc.SetupFinish(t.Context(), h.dev, finReq); err != nil {
			t.Fatalf("SetupFinish(openai): %v", err)
		}

		_, rev, err := h.store.Active(t.Context())
		if err != nil || rev == nil {
			t.Fatalf("store.Active: err=%v rev=%v", err, rev)
		}
		patchMap, err := unmarshalJSONMapPreserveInts([]byte(rev.PatchJSON))
		if err != nil {
			t.Fatalf("unmarshal patch: %v", err)
		}
		for _, forbidden := range []string{"agents", "channels"} {
			if _, exists := patchMap[forbidden]; exists {
				t.Fatalf("setup finish must not write %q: %s", forbidden, rev.PatchJSON)
			}
		}
		modelsMap := mustTestMap(t, patchMap["models"], "models")
		if _, exists := modelsMap["adaptive"]; exists {
			t.Fatalf("setup finish must not write models.adaptive: %s", rev.PatchJSON)
		}
		providersMap := mustTestMap(t, modelsMap["providers"], "models.providers")
		openaiProv := mustTestMap(t, providersMap["openai"], "models.providers.openai")
		if openaiProv["protocol"] != "openai_responses" || openaiProv["base_url"] != "https://api.openai.com/v1" || openaiProv["api_key_ref"] != "vault://openai_api_key" {
			t.Fatalf("unexpected openai provider preset: %+v", openaiProv)
		}
		defsMap := mustTestMap(t, modelsMap["definitions"], "models.definitions")
		def := mustTestMap(t, defsMap["openai_gpt_5_mini"], "models.definitions.openai_gpt_5_mini")
		if def["provider"] != "openai" || def["model"] != "gpt-5-mini" {
			t.Fatalf("unexpected openai definition: %+v", def)
		}
		routesMap := mustTestMap(t, patchMap["model_routes"], "model_routes")
		for _, rName := range []string{"default", "primary", "auxiliary"} {
			want := map[string]any{"candidates": []any{"openai_gpt_5_mini"}}
			if !reflect.DeepEqual(routesMap[rName], want) {
				t.Fatalf("model_routes.%s = %+v, want %+v", rName, routesMap[rName], want)
			}
		}
		usageMap := mustTestMap(t, patchMap["usage"], "usage")
		if fmt.Sprint(usageMap["daily_budget_micros"]) != "10000000" || fmt.Sprint(usageMap["monthly_budget_micros"]) != "0" {
			t.Fatalf("unexpected usage map: %+v", usageMap)
		}
		ownerMap := mustTestMap(t, patchMap["owner"], "owner")
		if ownerMap["name"] != "Angga" || ownerMap["timezone"] != "Asia/Jakarta" {
			t.Fatalf("unexpected owner map: %+v", ownerMap)
		}
		secMap := mustTestMap(t, patchMap["security"], "security")
		if secMap["approval_mode"] != "auto_safe" {
			t.Fatalf("unexpected security map: %+v", secMap)
		}
	})

	t.Run("ollama golden revision", func(t *testing.T) {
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

		h := newSetupTestHarness(t, nil)
		res, err := h.svc.AICheck(t.Context(), h.dev, &appchannel.AICheckRequest{Provider: "ollama"})
		if err != nil || !res.OK {
			t.Fatalf("AICheck(ollama): err=%v res=%+v", err, res)
		}

		badLimit := int64(5_000_000)
		badReq := &appchannel.SetupFinishRequest{
			Provider:         "ollama",
			Model:            "qwen3:8b",
			DailyLimitMicros: &badLimit,
			ApprovalMode:     "strict",
			BaseRevision:     0,
		}
		badReq.UnlockProof = h.signSetupFinish(t, badReq)
		if _, err := h.svc.SetupFinish(t.Context(), h.dev, badReq); err == nil {
			t.Fatal("expected daily_limit_micros for ollama to be rejected")
		}

		finReq := &appchannel.SetupFinishRequest{
			Provider:     "ollama",
			Model:        "qwen3:8b",
			OwnerName:    "Local Owner",
			TimeZone:     "Asia/Jakarta",
			ApprovalMode: "strict",
			BaseRevision: 0,
		}
		finReq.UnlockProof = h.signSetupFinish(t, finReq)
		if _, err := h.svc.SetupFinish(t.Context(), h.dev, finReq); err != nil {
			t.Fatalf("SetupFinish(ollama): %v", err)
		}
		_, rev, err := h.store.Active(t.Context())
		if err != nil || rev == nil {
			t.Fatalf("store.Active: err=%v rev=%v", err, rev)
		}
		patchMap, _ := unmarshalJSONMapPreserveInts([]byte(rev.PatchJSON))
		modelsMap := mustTestMap(t, patchMap["models"], "models")
		if _, hasProv := modelsMap["providers"]; hasProv {
			t.Fatalf("ollama revision must not write models.providers: %s", rev.PatchJSON)
		}
		defsMap := mustTestMap(t, modelsMap["definitions"], "models.definitions")
		def := mustTestMap(t, defsMap["ollama_qwen3_8b"], "models.definitions.ollama_qwen3_8b")
		caps := mustTestMap(t, def["capabilities"], "capabilities")
		if caps["egress_zone"] != "local" || fmt.Sprint(caps["context_tokens"]) != "32768" {
			t.Fatalf("unexpected ollama caps: %+v", caps)
		}
		if _, hasLAN := caps["allow_lan_local_http"]; hasLAN {
			t.Fatalf("loopback ollama must not set allow_lan_local_http: %+v", caps)
		}
		usageMap := mustTestMap(t, patchMap["usage"], "usage")
		if _, hasDaily := usageMap["daily_budget_micros"]; hasDaily {
			t.Fatalf("ollama must omit daily_budget_micros: %+v", usageMap)
		}
		if fmt.Sprint(usageMap["monthly_budget_micros"]) != "0" {
			t.Fatalf("ollama must set monthly_budget_micros=0: %+v", usageMap)
		}
	})

	t.Run("home network rfc1918 http and https golden revisions", func(t *testing.T) {
		srv := httptest.NewServer(newStrictStandinHandler(t, "openai_chat_compat", "local-llm", ""))
		defer srv.Close()

		for _, tc := range []struct {
			name        string
			baseURL     string
			wantAllowLA bool
		}{
			{"plain http rfc1918", "http://192.168.1.50:11434/v1", true},
			{"https rfc1918 without allow_lan_local_http", "https://192.168.1.50:8443/v1", false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				h := newSetupTestHarness(t, &ControlServiceOptions{
					AICheckClient: clientRedirectingToServer(srv),
				})
				chkReq := &appchannel.AICheckRequest{
					Provider:             "custom",
					Protocol:             "openai_chat_compat",
					BaseURL:              tc.baseURL,
					Model:                "local-llm",
					AllowPrivateEndpoint: true,
				}
				chkReq.UnlockProof = h.signAICheck(t, chkReq)
				res, err := h.svc.AICheck(t.Context(), h.dev, chkReq)
				if err != nil || !res.OK {
					t.Fatalf("AICheck(%s): err=%v res=%+v", tc.name, err, res)
				}

				finReq := &appchannel.SetupFinishRequest{
					Provider:             "custom",
					Protocol:             "openai_chat_compat",
					BaseURL:              tc.baseURL,
					Model:                "local-llm",
					AllowPrivateEndpoint: true,
					OwnerName:            "Home Owner",
					TimeZone:             "Asia/Jakarta",
					ApprovalMode:         "auto_safe",
					BaseRevision:         0,
				}
				finReq.UnlockProof = h.signSetupFinish(t, finReq)
				if _, err := h.svc.SetupFinish(t.Context(), h.dev, finReq); err != nil {
					t.Fatalf("SetupFinish(%s): %v", tc.name, err)
				}
				_, rev, _ := h.store.Active(t.Context())
				patchMap, _ := unmarshalJSONMapPreserveInts([]byte(rev.PatchJSON))
				modelsMap := mustTestMap(t, patchMap["models"], "models")
				if _, hasProv := modelsMap["providers"]; hasProv {
					t.Fatalf("literal rfc1918 must not write models.providers: %s", rev.PatchJSON)
				}
				defsMap := mustTestMap(t, modelsMap["definitions"], "models.definitions")
				def := mustTestMap(t, defsMap["custom_local_llm"], "models.definitions.custom_local_llm")
				caps := mustTestMap(t, def["capabilities"], "capabilities")
				if caps["egress_zone"] != "local" {
					t.Fatalf("expected egress_zone=local, got %+v", caps)
				}
				gotAllowLAN, _ := caps["allow_lan_local_http"].(bool)
				if gotAllowLAN != tc.wantAllowLA {
					t.Fatalf("allow_lan_local_http = %v, want %v", gotAllowLAN, tc.wantAllowLA)
				}
			})
		}
	})
}

func TestFirstSetupRealBinaryEndToEnd(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("self-replacing server restart real-binary suite targets Linux")
	}

	repoRoot := findRepoRoot(t)
	binPath := filepath.Join(t.TempDir(), "aura-e2e")
	buildCmd := exec.CommandContext(t.Context(), "go", "build", "-o", binPath, "./cmd/aura")
	buildCmd.Dir = repoRoot
	buildCmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build ./cmd/aura: %v\n%s", err, out)
	}

	type scenario struct {
		name      string
		provider  string
		protocol  string
		modelID   string
		apiKey    string
		useOllama bool
		useLAN    bool
	}

	scenarios := []scenario{
		{name: "openai_chat_compat", provider: "custom", protocol: "openai_chat_compat", modelID: "chat-model", apiKey: "sk-e2e-chat"},
		{name: "openai_responses", provider: "custom", protocol: "openai_responses", modelID: "resp-model", apiKey: "sk-e2e-resp"},
		{name: "anthropic_messages", provider: "custom", protocol: "anthropic_messages", modelID: "claude-e2e", apiKey: "sk-e2e-anth"},
		{name: "gemini_native", provider: "custom", protocol: "gemini_native", modelID: "gemini-e2e", apiKey: "sk-e2e-gem"},
		{name: "ollama", provider: "ollama", protocol: "openai_chat_compat", modelID: "qwen3:8b", useOllama: true},
		{name: "home_network_rfc1918", provider: "custom", protocol: "openai_chat_compat", modelID: "lan-model", useLAN: true},
	}

	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			runRealBinaryFirstSetupScenario(t, binPath, sc.provider, sc.protocol, sc.modelID, sc.apiKey, sc.useOllama, sc.useLAN)
		})
	}
}

func runRealBinaryFirstSetupScenario(t *testing.T, binPath, provider, protocol, modelID, apiKey string, useOllama, useLAN bool) {
	t.Helper()

	var (
		seenToolsOnChat atomic.Bool
		wrongPathMu     sync.Mutex
		wrongPaths      []string
	)
	recordWrong := func(p string) {
		wrongPathMu.Lock()
		wrongPaths = append(wrongPaths, p)
		wrongPathMu.Unlock()
	}

	var standinBaseURL string
	var standinClose func()
	if useOllama {
		fake := newFakeOllamaServer(t)
		fake.tags = []map[string]any{
			{"name": modelID, "size": int64(5000000000), "modified_at": "2026-05-01T00:00:00Z"},
		}
		fake.shows[modelID] = map[string]any{
			"capabilities": []string{"completion", "tools"},
			"model_info":   map[string]any{"qwen3.context_length": 40960},
			"parameters":   "num_ctx 32768\n",
		}
		fake.ps = []map[string]any{{"name": modelID, "context_length": 32768}}
		origHandler := fake.srv.Config.Handler
		fake.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/chat/completions" {
				raw, _ := io.ReadAll(r.Body)
				r.Body = io.NopCloser(bytes.NewReader(raw))
				var reqMap map[string]any
				if json.Unmarshal(raw, &reqMap) == nil {
					if tools, ok := reqMap["tools"].([]any); ok && len(tools) > 1 {
						seenToolsOnChat.Store(true)
						w.Header().Set("Content-Type", "text/event-stream")
						_, _ = w.Write([]byte("data: {\"id\":\"chat-1\",\"model\":\"" + modelID + "\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"FIRST_CHAT_OK\"},\"finish_reason\":null}]}\n\n"))
						_, _ = w.Write([]byte("data: {\"id\":\"chat-1\",\"model\":\"" + modelID + "\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"))
						_, _ = w.Write([]byte("data: [DONE]\n\n"))
						return
					}
				}
			}
			origHandler.ServeHTTP(w, r)
		})
		standinBaseURL = fake.srv.URL
		standinClose = func() {}
	} else {
		handler := newStrictE2EProviderHandler(t, protocol, modelID, apiKey, &seenToolsOnChat, recordWrong)
		if useLAN {
			lanIP := detectHostRFC1918IPv4()
			if lanIP == "" {
				t.Skip("no RFC1918 IPv4 interface available on this host")
			}
			ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp4", net.JoinHostPort(lanIP, "0"))
			if err != nil {
				t.Fatalf("listen on RFC1918 %s: %v", lanIP, err)
			}
			srv := &httptest.Server{
				Listener: ln,
				Config:   &http.Server{Handler: handler},
			}
			srv.Start()
			standinBaseURL = srv.URL + "/v1"
			standinClose = srv.Close
		} else {
			srv := httptest.NewServer(handler)
			if protocol == "gemini_native" {
				standinBaseURL = srv.URL + "/v1beta"
			} else {
				standinBaseURL = srv.URL + "/v1"
			}
			standinClose = srv.Close
		}
	}
	defer standinClose()

	appAddr := allocateFreeLoopbackAddr(t)
	healthAddr := allocateFreeLoopbackAddr(t)
	homeDir := t.TempDir()
	baseEnv := append(cleanAuraEnv(os.Environ()),
		"HOME="+homeDir,
		"XDG_CONFIG_HOME="+filepath.Join(homeDir, ".config"),
		"XDG_DATA_HOME="+filepath.Join(homeDir, ".local", "share"),
		"XDG_CACHE_HOME="+filepath.Join(homeDir, ".cache"),
		"AURA_BOOTSTRAP_LISTEN="+appAddr,
		"AURA_HEALTH_LISTEN="+healthAddr,
		"AURA_SECURITY_SANDBOX_MODE=none",
	)
	if useOllama {
		baseEnv = append(baseEnv, "OLLAMA_HOST="+standinBaseURL)
	}

	srvCtx, cancelSrv := context.WithCancel(t.Context())
	defer cancelSrv()
	cmd := exec.CommandContext(srvCtx, binPath, "server")
	cmd.Env = baseEnv
	var srvLogs bytes.Buffer
	cmd.Stdout = &srvLogs
	cmd.Stderr = &srvLogs
	if err := cmd.Start(); err != nil {
		t.Fatalf("start aura server: %v", err)
	}
	defer func() {
		cancelSrv()
		_ = cmd.Wait()
	}()

	httpClient := &http.Client{Timeout: 30 * time.Second}
	appBase := "http://" + appAddr

	id1 := waitForBootIdentity(t, httpClient, appBase, "")
	if id1.BootID == "" || id1.Fingerprint == "" {
		t.Fatalf("initial identity missing boot_id/fingerprint: %+v\nlogs:\n%s", id1, srvLogs.String())
	}

	linkCmd := exec.CommandContext(t.Context(), binPath, "setup", "link", "--json")
	linkCmd.Env = baseEnv
	var linkStderr bytes.Buffer
	linkCmd.Stderr = &linkStderr
	linkOut, err := linkCmd.Output()
	if err != nil {
		t.Fatalf("aura setup link --json failed: %v\nstdout:\n%s\nstderr:\n%s\nserver logs:\n%s", err, linkOut, linkStderr.String(), srvLogs.String())
	}
	var linkResp struct {
		URL       string `json:"url"`
		DeepLink  string `json:"deep_link"`
		ExpiresAt string `json:"expires_at"`
	}
	if err := json.Unmarshal(linkOut, &linkResp); err != nil {
		t.Fatalf("parse setup link json: %v\nout=%s", err, linkOut)
	}
	parsedLink, err := url.Parse(linkResp.URL)
	if err != nil {
		t.Fatalf("parse setup link url: %v", err)
	}
	setupToken := parsedLink.Query().Get("token")
	if setupToken == "" {
		t.Fatalf("setup link missing token: %+v", linkResp)
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	var claimResp appchannel.SetupClaimResponse
	doJSONRequest(t, httpClient, http.MethodPost, appBase+"/v1/app/setup/claim", "", appchannel.SetupClaimRequest{
		SetupToken:            setupToken,
		DeviceName:            "E2E Owner",
		Platform:              appdevice.PlatformWeb,
		PublicKeyAlg:          appdevice.KeyAlgEd25519,
		PublicKeyB64:          base64.StdEncoding.EncodeToString(pub),
		RequestedCapabilities: []string{appdevice.CapabilityChat, appdevice.CapabilityConfigAdmin, appdevice.CapabilityApprovals},
	}, http.StatusOK, &claimResp)
	bearer := claimResp.Credential
	deviceID := claimResp.DeviceID

	var progBefore appchannel.SetupProgressResponse
	doJSONRequest(t, httpClient, http.MethodGet, appBase+"/v1/app/setup/progress", bearer, nil, http.StatusOK, &progBefore)
	if !progBefore.NeedsAI {
		t.Fatalf("expected needs_ai=true before finish, got %+v", progBefore)
	}

	var cfgDoc appchannel.ConfigDocumentResponse
	doJSONRequest(t, httpClient, http.MethodGet, appBase+"/v1/app/config", bearer, nil, http.StatusOK, &cfgDoc)
	baseRev := cfgDoc.ActiveRevision

	signProof := func(rev int64, payloadSHA string) *configcontrol.UnlockProof {
		var ch configcontrol.Challenge
		doJSONRequest(t, httpClient, http.MethodPost, appBase+"/v1/app/config/challenge", bearer, appchannel.ConfigChallengeRequest{
			ActionKind:    configcontrol.ActionConfigApply,
			BaseRevision:  rev,
			PayloadSHA256: payloadSHA,
		}, http.StatusOK, &ch)
		msg, mErr := configcontrol.BuildConfigApplyMessage(deviceID, ch.Nonce, rev, payloadSHA)
		if mErr != nil {
			t.Fatalf("BuildConfigApplyMessage: %v", mErr)
		}
		sig := ed25519.Sign(priv, msg)
		return &configcontrol.UnlockProof{
			Nonce:     ch.Nonce,
			SigFormat: appdevice.SigFormatEd25519,
			Signature: base64.StdEncoding.EncodeToString(sig),
		}
	}

	chkReq := appchannel.AICheckRequest{
		Provider: provider,
		Model:    modelID,
		APIKey:   apiKey,
	}
	if provider == "custom" {
		chkReq.Protocol = protocol
		chkReq.BaseURL = standinBaseURL
		chkReq.AllowPrivateEndpoint = true
		sha, shaErr := appchannel.AICheckUnlockPayloadSHA256(chkReq.Provider, chkReq.Protocol, chkReq.BaseURL, chkReq.AllowPrivateEndpoint)
		if shaErr != nil {
			t.Fatalf("AICheckUnlockPayloadSHA256: %v", shaErr)
		}
		chkReq.UnlockProof = signProof(baseRev, sha)
	}

	var chkResp appchannel.AICheckResponse
	doJSONRequest(t, httpClient, http.MethodPost, appBase+"/v1/app/ai/check", bearer, chkReq, http.StatusOK, &chkResp)
	if !chkResp.OK || !chkResp.ToolsOK || chkResp.Reply == "" {
		t.Fatalf("ai/check failed: %+v\nserver logs:\n%s", chkResp, srvLogs.String())
	}

	finReq := appchannel.SetupFinishRequest{
		Provider:     provider,
		Model:        modelID,
		APIKey:       apiKey,
		OwnerName:    "E2E Owner",
		TimeZone:     "Asia/Jakarta",
		ApprovalMode: "auto_safe",
		BaseRevision: baseRev,
	}
	if provider == "custom" {
		finReq.Protocol = protocol
		finReq.BaseURL = standinBaseURL
		finReq.AllowPrivateEndpoint = true
	}
	finSHA, err := appchannel.SetupFinishUnlockPayloadSHA256(&finReq)
	if err != nil {
		t.Fatalf("SetupFinishUnlockPayloadSHA256: %v", err)
	}
	finReq.UnlockProof = signProof(baseRev, finSHA)

	var finResp appchannel.SetupFinishResponse
	doJSONRequest(t, httpClient, http.MethodPost, appBase+"/v1/app/setup/finish", bearer, finReq, http.StatusOK, &finResp)
	if !finResp.Restarting || finResp.Revision <= baseRev {
		t.Fatalf("setup/finish response = %+v", finResp)
	}

	id2 := waitForBootIdentity(t, httpClient, appBase, id1.BootID)
	if id2.BootID == id1.BootID {
		t.Fatalf("expected new boot_id after restart, stayed %q", id1.BootID)
	}

	var progAfter appchannel.SetupProgressResponse
	doJSONRequest(t, httpClient, http.MethodGet, appBase+"/v1/app/setup/progress", bearer, nil, http.StatusOK, &progAfter)
	if progAfter.NeedsAI {
		t.Fatalf("expected needs_ai=false after restart, got %+v", progAfter)
	}

	var cfgAfter appchannel.ConfigDocumentResponse
	doJSONRequest(t, httpClient, http.MethodGet, appBase+"/v1/app/config", bearer, nil, http.StatusOK, &cfgAfter)
	if cfgAfter.PendingRestart {
		t.Fatalf("expected pending_restart=false after restart, got %+v", cfgAfter)
	}

	var createSessResp struct {
		Session struct {
			ID string `json:"id"`
		} `json:"session"`
	}
	doJSONRequest(t, httpClient, http.MethodPost, appBase+"/v1/app/sessions", bearer, map[string]any{
		"agent_id": "main",
	}, http.StatusCreated, &createSessResp)
	sessionID := createSessResp.Session.ID
	if sessionID == "" {
		t.Fatal("POST /v1/app/sessions returned empty session.id")
	}
	doJSONRequest(t, httpClient, http.MethodPost, appBase+"/v1/app/sessions/"+url.PathEscape(sessionID)+"/messages", bearer, map[string]any{
		"text": "halo",
	}, http.StatusAccepted, nil)

	deadline := time.Now().Add(20 * time.Second)
	gotChatReply := false
	for time.Now().Before(deadline) {
		var evResp struct {
			Events []struct {
				Kind    string          `json:"kind"`
				Payload json.RawMessage `json:"payload"`
			} `json:"events"`
		}
		doJSONRequest(t, httpClient, http.MethodGet, appBase+"/v1/app/sessions/"+url.PathEscape(sessionID)+"/events", bearer, nil, http.StatusOK, &evResp)
		for _, ev := range evResp.Events {
			if strings.Contains(string(ev.Payload), "FIRST_CHAT_OK") {
				gotChatReply = true
				break
			}
		}
		if gotChatReply {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if !gotChatReply {
		t.Fatalf("did not receive assistant reply after first chat\nserver logs:\n%s", srvLogs.String())
	}
	if !seenToolsOnChat.Load() {
		t.Fatalf("expected stand-in provider to receive tools on first chat")
	}

	cancelSrv()
	_ = cmd.Wait()

	chatCmd := exec.CommandContext(t.Context(), binPath, "chat", "--plain")
	chatCmd.Env = baseEnv
	chatCmd.Stdin = strings.NewReader("hello from terminal\n")
	var chatOut, chatErr bytes.Buffer
	chatCmd.Stdout = &chatOut
	chatCmd.Stderr = &chatErr
	if err := chatCmd.Run(); err != nil {
		t.Fatalf("aura chat --plain without YAML failed: %v\nstdout:\n%s\nstderr:\n%s", err, chatOut.String(), chatErr.String())
	}
	if !strings.Contains(chatOut.String(), "FIRST_CHAT_OK") {
		t.Fatalf("aura chat --plain stdout = %q, want FIRST_CHAT_OK (stderr=%s)", chatOut.String(), chatErr.String())
	}

	wrongPathMu.Lock()
	defer wrongPathMu.Unlock()
	if len(wrongPaths) > 0 {
		t.Fatalf("stand-in provider received wrong paths: %v", wrongPaths)
	}
}

func newStrictStandinHandler(t *testing.T, protocol, modelID, expectedKey string) http.Handler {
	t.Helper()
	var dummy atomic.Bool
	return newStrictE2EProviderHandler(t, protocol, modelID, expectedKey, &dummy, func(string) {})
}

func newStrictE2EProviderHandler(t *testing.T, protocol, modelID, expectedKey string, seenTools *atomic.Bool, onWrongPath func(string)) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if expectedKey != "" {
			switch protocol {
			case "anthropic_messages":
				if r.Header.Get("x-api-key") != expectedKey {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
			case "gemini_native":
				if r.Header.Get("x-goog-api-key") != expectedKey {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
			default:
				if r.Header.Get("Authorization") != "Bearer "+expectedKey {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
			}
		}

		raw, _ := io.ReadAll(r.Body)
		var reqMap map[string]any
		_ = json.Unmarshal(raw, &reqMap)

		switch protocol {
		case "openai_chat_compat":
			switch r.URL.Path {
			case "/v1/models":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"data":[{"id":"` + modelID + `"}]}`))
			case "/v1/chat/completions":
				tools, _ := reqMap["tools"].([]any)
				w.Header().Set("Content-Type", "text/event-stream")
				if len(tools) == 1 && isSetupPingTool(tools[0]) {
					_, _ = w.Write([]byte("data: {\"id\":\"t1\",\"model\":\"" + modelID + "\",\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"type\":\"function\",\"function\":{\"name\":\"setup_ping\",\"arguments\":\"{}\"}}]},\"finish_reason\":null}]}\n\n"))
					_, _ = w.Write([]byte("data: {\"id\":\"t1\",\"model\":\"" + modelID + "\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n"))
					_, _ = w.Write([]byte("data: [DONE]\n\n"))
					return
				}
				if len(tools) > 1 {
					seenTools.Store(true)
				}
				_, _ = w.Write([]byte("data: {\"id\":\"c1\",\"model\":\"" + modelID + "\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"FIRST_CHAT_OK\"},\"finish_reason\":null}]}\n\n"))
				_, _ = w.Write([]byte("data: {\"id\":\"c1\",\"model\":\"" + modelID + "\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"))
				_, _ = w.Write([]byte("data: [DONE]\n\n"))
			default:
				onWrongPath(r.URL.Path)
				http.NotFound(w, r)
			}
		case "openai_responses":
			switch r.URL.Path {
			case "/v1/models":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"data":[{"id":"` + modelID + `"}]}`))
			case "/v1/responses":
				tools, _ := reqMap["tools"].([]any)
				w.Header().Set("Content-Type", "text/event-stream")
				if len(tools) == 1 && isSetupPingTool(tools[0]) {
					_, _ = w.Write([]byte("data: {\"type\":\"response.completed\",\"response\":{\"id\":\"r2\",\"model\":\"" + modelID + "\",\"status\":\"completed\",\"output\":[{\"type\":\"function_call\",\"call_id\":\"c1\",\"name\":\"setup_ping\",\"arguments\":\"{}\"}]}}\n\n"))
					return
				}
				if len(tools) > 1 {
					seenTools.Store(true)
				}
				_, _ = w.Write([]byte("data: {\"type\":\"response.output_text.delta\",\"delta\":\"FIRST_CHAT_OK\"}\n\n"))
				_, _ = w.Write([]byte("data: {\"type\":\"response.completed\",\"response\":{\"id\":\"r1\",\"model\":\"" + modelID + "\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"FIRST_CHAT_OK\"}]}]}}\n\n"))
			default:
				onWrongPath(r.URL.Path)
				http.NotFound(w, r)
			}
		case "anthropic_messages":
			switch r.URL.Path {
			case "/v1/models":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"data":[{"id":"` + modelID + `","display_name":"Claude E2E"}]}`))
			case "/v1/messages":
				tools, _ := reqMap["tools"].([]any)
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte("data: {\"type\":\"message_start\",\"message\":{\"id\":\"m1\",\"model\":\"" + modelID + "\",\"usage\":{\"input_tokens\":10}}}\n\n"))
				if len(tools) == 1 && isSetupPingTool(tools[0]) {
					_, _ = w.Write([]byte("data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"tu_1\",\"name\":\"setup_ping\",\"input\":{}}}\n\n"))
					_, _ = w.Write([]byte("data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{}\"}}\n\n"))
					_, _ = w.Write([]byte("data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"tool_use\"},\"usage\":{\"output_tokens\":5}}\n\n"))
					_, _ = w.Write([]byte("data: {\"type\":\"message_stop\"}\n\n"))
					return
				}
				if len(tools) > 1 {
					seenTools.Store(true)
				}
				_, _ = w.Write([]byte("data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n"))
				_, _ = w.Write([]byte("data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"FIRST_CHAT_OK\"}}\n\n"))
				_, _ = w.Write([]byte("data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":5}}\n\n"))
				_, _ = w.Write([]byte("data: {\"type\":\"message_stop\"}\n\n"))
			default:
				onWrongPath(r.URL.Path)
				http.NotFound(w, r)
			}
		case "gemini_native":
			streamPath := "/v1beta/models/" + modelID + ":streamGenerateContent"
			switch r.URL.Path {
			case "/v1beta/models":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"models":[{"name":"models/` + modelID + `","displayName":"Gemini E2E","supportedGenerationMethods":["generateContent"]}]}`))
			case streamPath:
				tools, _ := reqMap["tools"].([]any)
				declCount := 0
				hasSetupPing := false
				for _, tItem := range tools {
					if tm, ok := tItem.(map[string]any); ok {
						if decls, ok := tm["functionDeclarations"].([]any); ok {
							declCount += len(decls)
							for _, d := range decls {
								if dm, ok := d.(map[string]any); ok && dm["name"] == "setup_ping" {
									hasSetupPing = true
								}
							}
						}
					}
				}
				w.Header().Set("Content-Type", "text/event-stream")
				if declCount == 1 && hasSetupPing {
					_, _ = w.Write([]byte("data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"functionCall\":{\"name\":\"setup_ping\",\"args\":{}}}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":10,\"candidatesTokenCount\":5}}\n\n"))
					return
				}
				if declCount > 1 {
					seenTools.Store(true)
				}
				_, _ = w.Write([]byte("data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"FIRST_CHAT_OK\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":10,\"candidatesTokenCount\":5}}\n\n"))
			default:
				onWrongPath(r.URL.Path)
				http.NotFound(w, r)
			}
		default:
			onWrongPath(r.URL.Path)
			http.NotFound(w, r)
		}
	})
}

func isSetupPingTool(v any) bool {
	m, ok := v.(map[string]any)
	if !ok {
		return false
	}
	if m["name"] == "setup_ping" {
		return true
	}
	if fn, ok := m["function"].(map[string]any); ok && fn["name"] == "setup_ping" {
		return true
	}
	return false
}

func detectHostRFC1918IPv4() string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return ""
	}
	for _, a := range addrs {
		ipNet, ok := a.(*net.IPNet)
		if !ok || ipNet.IP == nil {
			continue
		}
		addr, ok := netip.AddrFromSlice(ipNet.IP)
		if !ok {
			continue
		}
		addr = addr.Unmap()
		if !addr.Is4() || addr.IsLoopback() {
			continue
		}
		if egress.IsAllowedLocalIP(net.IP(addr.AsSlice()), true) {
			return addr.String()
		}
	}
	return ""
}

func mustTestMap(t *testing.T, v any, label string) map[string]any {
	t.Helper()
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("%s is %T, want map[string]any", label, v)
	}
	return m
}

func allocateFreeLoopbackAddr(t *testing.T) string {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("allocate free port: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func cleanAuraEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if strings.HasPrefix(kv, "AURA_") || strings.HasPrefix(kv, "OLLAMA_HOST=") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func findRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("could not locate go.mod")
		}
		dir = parent
	}
}

func waitForBootIdentity(t *testing.T, client *http.Client, baseURL, avoidBootID string) appdevice.IdentityProof {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, baseURL+"/v1/app/identity?nonce=0123456789abcdef0123456789abcdef", http.NoBody)
		if err == nil {
			resp, doErr := client.Do(req)
			if doErr == nil {
				raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					var proof appdevice.IdentityProof
					if json.Unmarshal(raw, &proof) == nil && proof.BootID != "" && proof.BootID != avoidBootID {
						return proof
					}
				}
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for server identity at %s (avoidBootID=%q)", baseURL, avoidBootID)
	return appdevice.IdentityProof{}
}

func doJSONRequest(t *testing.T, client *http.Client, method, targetURL, bearer string, body any, wantStatus int, out any) {
	t.Helper()
	var bodyReader io.Reader = http.NoBody
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal %s %s: %v", method, targetURL, err)
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, targetURL, bodyReader)
	if err != nil {
		t.Fatalf("NewRequest %s %s: %v", method, targetURL, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("Do %s %s: %v", method, targetURL, err)
	}
	defer func() { _ = resp.Body.Close() }()
	rawResp, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode != wantStatus {
		t.Fatalf("%s %s status = %d, want %d (body=%s)", method, targetURL, resp.StatusCode, wantStatus, string(rawResp))
	}
	if out != nil {
		if err := json.Unmarshal(rawResp, out); err != nil {
			t.Fatalf("unmarshal %s %s response: %v (body=%s)", method, targetURL, err, string(rawResp))
		}
	}
}
