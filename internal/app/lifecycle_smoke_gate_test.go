package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/coder/websocket"
)

type lifecycleGateLLMRequest struct {
	Model    string           `json:"model"`
	Stream   bool             `json:"stream"`
	Messages []map[string]any `json:"messages"`
}

type lifecycleGateLLMStub struct {
	server *httptest.Server

	mu       sync.Mutex
	requests []lifecycleGateLLMRequest
	auths    []string
}

func newLifecycleGateLLMStub(t *testing.T) *lifecycleGateLLMStub {
	t.Helper()
	stub := &lifecycleGateLLMStub{}
	srv := httptest.NewServer(http.HandlerFunc(stub.serve))
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
	})
	stub.server = srv
	return stub
}

func (s *lifecycleGateLLMStub) URL() string {
	return s.server.URL
}

func (s *lifecycleGateLLMStub) snapshot() (reqs []lifecycleGateLLMRequest, auths []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	reqs = slices.Clone(s.requests)
	auths = slices.Clone(s.auths)
	return reqs, auths
}

func (s *lifecycleGateLLMStub) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
		http.NotFound(w, r)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		http.Error(w, "read failed", http.StatusBadRequest)
		return
	}
	var req lifecycleGateLLMRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}

	s.mu.Lock()
	s.requests = append(s.requests, req)
	s.auths = append(s.auths, r.Header.Get("Authorization"))
	callIdx := len(s.requests)
	s.mu.Unlock()

	if req.Stream {
		w.Header().Set("Content-Type", "text/event-stream")
		switch callIdx {
		case 1:
			writeSSEToolCall(w, "call_todo_1", "todo_update", `{"focus":"Inspect uploaded image","items":[{"id":"1","title":"Inspect image","status":"in_progress"}]}`)
		case 2:
			writeSSEToolCall(w, "call_todo_2", "todo_update", `{"focus":"Finalize image summary","items":[{"id":"1","title":"Inspect image","status":"completed"}]}`)
		default:
			writeSSETextReply(w, "Analyzed image and updated checklist.")
		}
		return
	}

	w.Header().Set("Content-Type", "application/json")
	reply := map[string]any{
		"id":      fmt.Sprintf("chatcmpl-gate-%d", callIdx),
		"object":  "chat.completion",
		"model":   req.Model,
		"choices": []map[string]any{{"index": 0, "message": map[string]any{"role": "assistant", "content": "Analyzed image and updated checklist."}, "finish_reason": "stop"}},
		"usage":   map[string]any{"prompt_tokens": 12, "completion_tokens": 8, "total_tokens": 20},
	}
	if err := json.NewEncoder(w).Encode(reply); err != nil {
		http.Error(w, "encode failed", http.StatusInternalServerError)
	}
}

func writeSSEToolCall(w io.Writer, callID, name, argsJSON string) {
	chunk1, err := json.Marshal(map[string]any{
		"id":    "chatcmpl-tool-" + callID,
		"model": "stub-vision-model",
		"choices": []map[string]any{{
			"index": 0,
			"delta": map[string]any{
				"role": "assistant",
				"tool_calls": []map[string]any{{
					"index": 0,
					"id":    callID,
					"type":  "function",
					"function": map[string]any{
						"name":      name,
						"arguments": argsJSON,
					},
				}},
			},
			"finish_reason": nil,
		}},
	})
	if err != nil {
		return
	}
	chunk2, err := json.Marshal(map[string]any{
		"id":    "chatcmpl-tool-" + callID,
		"model": "stub-vision-model",
		"choices": []map[string]any{{
			"index":         0,
			"delta":         map[string]any{},
			"finish_reason": "tool_calls",
		}},
		"usage": map[string]any{"prompt_tokens": 16, "completion_tokens": 10, "total_tokens": 26},
	})
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(w, "data: %s\n\ndata: %s\n\ndata: [DONE]\n\n", chunk1, chunk2)
}

func writeSSETextReply(w io.Writer, text string) {
	chunk1, err := json.Marshal(map[string]any{
		"id":    "chatcmpl-final",
		"model": "stub-vision-model",
		"choices": []map[string]any{{
			"index":         0,
			"delta":         map[string]any{"role": "assistant", "content": text},
			"finish_reason": nil,
		}},
	})
	if err != nil {
		return
	}
	chunk2, err := json.Marshal(map[string]any{
		"id":    "chatcmpl-final",
		"model": "stub-vision-model",
		"choices": []map[string]any{{
			"index":         0,
			"delta":         map[string]any{},
			"finish_reason": "stop",
		}},
		"usage": map[string]any{"prompt_tokens": 20, "completion_tokens": 12, "total_tokens": 32},
	})
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(w, "data: %s\n\ndata: %s\n\ndata: [DONE]\n\n", chunk1, chunk2)
}

func reserveLoopbackAddr(t *testing.T) string {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve loopback port: %v", err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatalf("close reserved listener: %v", err)
	}
	return addr
}

func makeGatePNGBytes(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			img.SetRGBA(x, y, color.RGBA{R: uint8((x * 13) % 256), G: uint8((y * 17) % 256), B: 180, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func startLifecycleServer(t *testing.T, loaded *appconfig.LoadResult) (built *App, addr string, stop func()) {
	t.Helper()
	ctx := t.Context()
	var err error
	built, err = Build(ctx, &Options{
		Surface:   SurfaceServer,
		Config:    loaded,
		LogLevel:  "warn",
		LogFormat: "text",
		LogOutput: io.Discard,
	})
	if err != nil {
		t.Fatalf("Build(SurfaceServer): %v", err)
	}
	if built.appServer == nil {
		_ = built.Close(ctx)
		t.Fatal("built.appServer is nil")
	}

	runCtx, cancel := context.WithCancel(ctx)
	ran := make(chan error, 1)
	go func() {
		ran <- built.Run(runCtx)
	}()

	var stopOnce sync.Once
	stop = func() {
		stopOnce.Do(func() {
			cancel()
			select {
			case runErr := <-ran:
				if runErr != nil {
					t.Errorf("App.Run returned error on shutdown: %v", runErr)
				}
			case <-time.After(15 * time.Second):
				t.Errorf("App.Run did not stop within 15s")
			}
			closeCtx, closeCancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer closeCancel()
			if closeErr := built.Close(closeCtx); closeErr != nil {
				t.Errorf("App.Close returned error: %v", closeErr)
			}
		})
	}
	t.Cleanup(stop)

	addr = awaitBoundAddr(t, built.appServer)
	return built, addr, stop
}

func signConfigUnlockProofHTTP(
	t *testing.T,
	client *http.Client,
	baseURL, bearer, deviceID string,
	priv ed25519.PrivateKey,
	actionKind string,
	baseRevision int64,
	payload any,
) *configcontrol.UnlockProof {
	t.Helper()
	payloadSHA, err := configcontrol.CanonicalSHA256(payload)
	if err != nil {
		t.Fatalf("CanonicalSHA256: %v", err)
	}
	chResp := doE2EJSON(t, client, http.MethodPost, baseURL+"/v1/app/config/challenge", bearer, appchannel.ConfigChallengeRequest{
		ActionKind:    actionKind,
		BaseRevision:  baseRevision,
		PayloadSHA256: payloadSHA,
	})
	if chResp.Status != http.StatusOK {
		t.Fatalf("POST /v1/app/config/challenge = %d, body=%s", chResp.Status, chResp.Body)
	}
	var challenge struct {
		Nonce string `json:"nonce"`
	}
	if err := json.Unmarshal(chResp.Body, &challenge); err != nil {
		t.Fatalf("decode challenge: %v", err)
	}
	msg, err := configcontrol.BuildConfigApplyMessage(deviceID, challenge.Nonce, baseRevision, payloadSHA)
	if err != nil {
		t.Fatalf("BuildConfigApplyMessage: %v", err)
	}
	return &configcontrol.UnlockProof{
		Nonce:     challenge.Nonce,
		SigFormat: appdevice.SigFormatEd25519,
		Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, msg)),
	}
}

func requestHasVisionImageURL(req lifecycleGateLLMRequest) bool {
	for _, msg := range req.Messages {
		parts, ok := msg["content"].([]any)
		if !ok {
			continue
		}
		for _, rawPart := range parts {
			partMap, ok := rawPart.(map[string]any)
			if !ok {
				continue
			}
			if partMap["type"] != "image_url" {
				continue
			}
			imgObj, _ := partMap["image_url"].(map[string]any)
			urlStr, _ := imgObj["url"].(string)
			if strings.HasPrefix(urlStr, "data:image/png;base64,") {
				return true
			}
		}
	}
	return false
}

func TestLifecycleSmokeGateRealServerRestartConfigAndVisionTurn(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Build(SurfaceServer) requires Linux: the filesystem adapters refuse other systems")
	}
	restoreDefaultLogger(t)
	ctx := t.Context()

	llmStub := newLifecycleGateLLMStub(t)
	home := t.TempDir()
	dataDir := filepath.Join(home, "data")
	bootstrapAddr := reserveLoopbackAddr(t)
	healthAddr := reserveLoopbackAddr(t)

	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("AURA_CONFIG", "")
	t.Setenv("AURA_STORAGE_PATH", dataDir)
	t.Setenv("AURA_BOOTSTRAP_LISTEN", bootstrapAddr)
	t.Setenv("AURA_HEALTH_LISTEN", healthAddr)
	t.Setenv("AURA_TEST_GATE_BOOTSTRAP_KEY", "bootstrap-placeholder-key")
	seedStorageIfAbsent(t, dataDir)

	loaded1, err := appconfig.Load("")
	if err != nil {
		t.Fatalf("zero-YAML appconfig.Load: %v", err)
	}
	if !loaded1.DefaultGenerated || loaded1.Path != "" {
		t.Fatalf("zero-YAML load = (DefaultGenerated=%v, Path=%q), want (true, \"\")", loaded1.DefaultGenerated, loaded1.Path)
	}
	bootstrapRef, err := secret.ParseRef("env://AURA_TEST_GATE_BOOTSTRAP_KEY")
	if err != nil {
		t.Fatalf("ParseRef: %v", err)
	}
	loaded1.Config.Skills = nil
	loaded1.Config.Models.Definitions["primary"] = model.Definition{
		Protocol:  model.ProtocolOpenAIChatCompat,
		Model:     "bootstrap-model",
		BaseURL:   llmStub.URL(),
		APIKeyRef: bootstrapRef,
		Capabilities: model.Capabilities{
			Streaming:     true,
			Tools:         true,
			ContextTokens: 128000,
			Tokenizer:     "o200k_base",
			EgressZone:    model.EgressZoneLocal,
		},
	}

	built1, addr1, stop1 := startLifecycleServer(t, &loaded1)
	baseURL1 := "http://" + addr1
	client := &http.Client{Timeout: 10 * time.Second}

	statusResp := doE2EJSON(t, client, http.MethodGet, baseURL1+"/v1/app/setup/status", "", nil)
	if statusResp.Status != http.StatusOK {
		t.Fatalf("GET /v1/app/setup/status = %d, body=%s", statusResp.Status, statusResp.Body)
	}
	var setupStatus appchannel.SetupStatusResponse
	if err := json.Unmarshal(statusResp.Body, &setupStatus); err != nil {
		t.Fatalf("decode setup status: %v", err)
	}
	if !setupStatus.Unclaimed || setupStatus.ServerFingerprint == "" || setupStatus.ProtocolVersion != appdevice.ProtocolVersion {
		t.Fatalf("unexpected setup status: %+v", setupStatus)
	}

	const identityNonce = "0123456789abcdef0123456789abcdef"
	identityResp := doE2EJSON(t, client, http.MethodGet, baseURL1+"/v1/app/identity?nonce="+identityNonce, "", nil)
	if identityResp.Status != http.StatusOK {
		t.Fatalf("GET /v1/app/identity = %d, body=%s", identityResp.Status, identityResp.Body)
	}
	var identityBody appdevice.IdentityProof
	if err := json.Unmarshal(identityResp.Body, &identityBody); err != nil {
		t.Fatalf("decode identity: %v", err)
	}
	if identityBody.Fingerprint != setupStatus.ServerFingerprint ||
		identityBody.ProtocolVersion != appdevice.ProtocolVersion ||
		identityBody.Nonce != identityNonce ||
		identityBody.PublicKeyEd25519 == "" ||
		identityBody.Signature == "" {
		t.Fatalf("unexpected identity proof: %+v", identityBody)
	}

	ccStore, err := configcontrol.NewStore(built1.db, configcontrol.StoreOptions{})
	if err != nil {
		t.Fatalf("configcontrol.NewStore: %v", err)
	}
	setupToken, _, err := ccStore.IssueSetupToken(ctx)
	if err != nil {
		t.Fatalf("IssueSetupToken: %v", err)
	}
	ownerPub, ownerPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	claimResp := doE2EJSON(t, client, http.MethodPost, baseURL1+"/v1/app/setup/claim", "", appchannel.SetupClaimRequest{
		SetupToken:   setupToken,
		DeviceName:   "Gate Owner Device",
		Platform:     appdevice.PlatformWeb,
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: base64.StdEncoding.EncodeToString(ownerPub),
	})
	if claimResp.Status != http.StatusOK {
		t.Fatalf("POST /v1/app/setup/claim = %d, body=%s", claimResp.Status, claimResp.Body)
	}
	var claimBody appchannel.SetupClaimResponse
	if err := json.Unmarshal(claimResp.Body, &claimBody); err != nil {
		t.Fatalf("decode claim: %v", err)
	}
	if claimBody.DeviceID == "" || claimBody.Credential == "" || !slices.Contains(claimBody.Capabilities, appdevice.CapabilityConfigAdmin) {
		t.Fatalf("unexpected claim response: %+v", claimBody)
	}

	afterClaimStatus := doE2EJSON(t, client, http.MethodGet, baseURL1+"/v1/app/setup/status", "", nil)
	if afterClaimStatus.Status != http.StatusGone {
		t.Fatalf("post-claim GET /v1/app/setup/status = %d, want 410 (body=%s)", afterClaimStatus.Status, afterClaimStatus.Body)
	}

	cfgBefore := doE2EJSON(t, client, http.MethodGet, baseURL1+"/v1/app/config", claimBody.Credential, nil)
	if cfgBefore.Status != http.StatusOK {
		t.Fatalf("GET /v1/app/config = %d, body=%s", cfgBefore.Status, cfgBefore.Body)
	}
	var cfgDoc appchannel.ConfigDocumentResponse
	if err := json.Unmarshal(cfgBefore.Body, &cfgDoc); err != nil {
		t.Fatalf("decode config doc: %v", err)
	}
	baseRev := cfgDoc.ActiveRevision

	secretProof := signConfigUnlockProofHTTP(t, client, baseURL1, claimBody.Credential, claimBody.DeviceID, ownerPriv, configcontrol.ActionSecretWrite, baseRev, map[string]any{
		"name":       "stub_llm_key",
		"mesh_scope": configcontrol.MeshScopeGlobal,
	})
	secretResp := doE2EJSON(t, client, http.MethodPost, baseURL1+"/v1/app/secrets", claimBody.Credential, appchannel.SecretWriteRequest{
		Name:        "stub_llm_key",
		Value:       "sk-lifecycle-gate-secret-token",
		MeshScope:   configcontrol.MeshScopeGlobal,
		UnlockProof: secretProof,
	})
	if secretResp.Status != http.StatusOK {
		t.Fatalf("POST /v1/app/secrets = %d, body=%s", secretResp.Status, secretResp.Body)
	}

	personasDir := filepath.Join(home, "personas")
	if err := os.MkdirAll(personasDir, 0o700); err != nil {
		t.Fatalf("mkdir personas: %v", err)
	}
	soulFilePath := filepath.Join(personasDir, "analyst.md")
	const soulFileText = "You are Analyst, concise and evidence-driven."
	if err := os.WriteFile(soulFilePath, []byte(soulFileText+"\n"), 0o600); err != nil {
		t.Fatalf("write soul_file: %v", err)
	}

	modelsAndVisionPatch := map[string]any{
		"models": map[string]any{
			"providers": map[string]any{
				"stub_openai": map[string]any{
					"protocol":         model.ProtocolOpenAIChatCompat,
					"auth_scheme":      model.ProviderAuthBearer,
					"session_behavior": model.ProviderSessionNone,
					"base_url":         llmStub.URL(),
				},
			},
			"definitions": map[string]any{
				"primary": map[string]any{
					"provider":    "stub_openai",
					"model":       "stub-vision-model",
					"api_key_ref": "vault://stub_llm_key",
					"capabilities": map[string]any{
						"streaming":                        true,
						"tools":                            true,
						"vision":                           true,
						"context_tokens":                   128000,
						"tokenizer":                        "o200k_base",
						"egress_zone":                      model.EgressZoneLocal,
						"micros_per_million_input_tokens":  1000000,
						"micros_per_million_output_tokens": 1000000,
					},
				},
				"fast_model": map[string]any{
					"provider":    "stub_openai",
					"model":       "stub-fast-model",
					"api_key_ref": "vault://stub_llm_key",
					"capabilities": map[string]any{
						"streaming":                        true,
						"tools":                            true,
						"context_tokens":                   64000,
						"tokenizer":                        "o200k_base",
						"egress_zone":                      model.EgressZoneLocal,
						"micros_per_million_input_tokens":  1000000,
						"micros_per_million_output_tokens": 1000000,
					},
				},
			},
			"routing": map[string]any{
				"agent":     "primary",
				"summarize": "auxiliary",
			},
		},
		"model_routes": map[string]any{
			"primary": map[string]any{
				"candidates": []any{"primary"},
			},
			"auxiliary": map[string]any{
				"candidates": []any{"primary"},
			},
			"fast": map[string]any{
				"candidates": []any{"fast_model"},
			},
		},
		"vision": map[string]any{
			"enabled": true,
		},
	}
	apply1Resp := doE2EJSON(t, client, http.MethodPost, baseURL1+"/v1/app/config/apply", claimBody.Credential, appchannel.ConfigApplyRequest{
		BaseRevision: baseRev,
		Patch:        modelsAndVisionPatch,
		Reason:       "configure providers, routes, and vision",
		UnlockProof:  signConfigUnlockProofHTTP(t, client, baseURL1, claimBody.Credential, claimBody.DeviceID, ownerPriv, configcontrol.ActionConfigApply, baseRev, modelsAndVisionPatch),
	})
	if apply1Resp.Status != http.StatusOK {
		t.Fatalf("POST /v1/app/config/apply (models+vision) = %d, body=%s", apply1Resp.Status, apply1Resp.Body)
	}
	var apply1Body appchannel.ConfigApplyResponse
	if err := json.Unmarshal(apply1Resp.Body, &apply1Body); err != nil {
		t.Fatalf("decode apply1: %v", err)
	}
	baseRev = apply1Body.ActiveRevision

	personaPatch := map[string]any{
		"agents": map[string]any{
			"definitions": []any{
				map[string]any{
					"id":           "analyst",
					"name":         "Analyst",
					"description":  "Evidence-driven persona",
					"model_route":  "primary",
					"soul_file":    soulFilePath,
					"tools_policy": "none",
				},
			},
		},
	}
	apply2Resp := doE2EJSON(t, client, http.MethodPost, baseURL1+"/v1/app/config/apply", claimBody.Credential, appchannel.ConfigApplyRequest{
		BaseRevision: baseRev,
		Patch:        personaPatch,
		Reason:       "configure persona with soul_file",
	})
	if apply2Resp.Status != http.StatusOK {
		t.Fatalf("POST /v1/app/config/apply (agents) = %d, body=%s", apply2Resp.Status, apply2Resp.Body)
	}
	var apply2Body appchannel.ConfigApplyResponse
	if err := json.Unmarshal(apply2Resp.Body, &apply2Body); err != nil {
		t.Fatalf("decode apply2: %v", err)
	}
	baseRev = apply2Body.ActiveRevision

	clearFastRoutePatch := map[string]any{
		"model_routes": map[string]any{
			"fast": nil,
		},
	}
	apply3Resp := doE2EJSON(t, client, http.MethodPost, baseURL1+"/v1/app/config/apply", claimBody.Credential, appchannel.ConfigApplyRequest{
		BaseRevision: baseRev,
		Patch:        clearFastRoutePatch,
		Reason:       "clear fast route via null merge patch",
		UnlockProof:  signConfigUnlockProofHTTP(t, client, baseURL1, claimBody.Credential, claimBody.DeviceID, ownerPriv, configcontrol.ActionConfigApply, baseRev, clearFastRoutePatch),
	})
	if apply3Resp.Status != http.StatusOK {
		t.Fatalf("POST /v1/app/config/apply (clear fast route) = %d, body=%s", apply3Resp.Status, apply3Resp.Body)
	}
	var apply3Body appchannel.ConfigApplyResponse
	if err := json.Unmarshal(apply3Resp.Body, &apply3Body); err != nil {
		t.Fatalf("decode apply3: %v", err)
	}
	finalRev := apply3Body.ActiveRevision

	createSessResp := doE2EJSON(t, client, http.MethodPost, baseURL1+"/v1/app/sessions", claimBody.Credential, map[string]any{
		"agent_id": "main",
	})
	if createSessResp.Status != http.StatusCreated {
		t.Fatalf("POST /v1/app/sessions = %d, body=%s", createSessResp.Status, createSessResp.Body)
	}
	var createdSess struct {
		Session struct {
			ID string `json:"id"`
		} `json:"session"`
	}
	if err := json.Unmarshal(createSessResp.Body, &createdSess); err != nil {
		t.Fatalf("decode session: %v", err)
	}
	sessionID := createdSess.Session.ID
	if sessionID == "" {
		t.Fatalf("created session id is empty: %s", createSessResp.Body)
	}

	stop1()

	restartedLoad, err := appconfig.Load("")
	if err != nil {
		t.Fatalf("restarted zero-YAML appconfig.Load: %v", err)
	}
	overlayCleanup, err := applyStartupConfigOverlay(ctx, &restartedLoad, false)
	if err != nil {
		t.Fatalf("applyStartupConfigOverlay after restart: %v", err)
	}
	t.Cleanup(overlayCleanup)
	restartedLoad.Config.Skills = nil
	restartedLoad.Config.Channels.App.ListenAddress = "127.0.0.1:0"
	restartedLoad.Config.Health.Listen = "127.0.0.1:0"

	if !restartedLoad.Config.Channels.App.Enabled {
		t.Fatal("restarted Channels.App.Enabled = false, want true")
	}
	if restartedLoad.Config.Vision == nil || !restartedLoad.Config.Vision.Enabled {
		t.Fatal("restarted Vision.Enabled = false, want true")
	}
	if _, hasFast := restartedLoad.Config.ModelRoutes["fast"]; hasFast {
		t.Fatalf("restarted ModelRoutes still contains cleared fast route: %+v", restartedLoad.Config.ModelRoutes)
	}
	if _, hasPrimary := restartedLoad.Config.ModelRoutes["primary"]; !hasPrimary {
		t.Fatalf("restarted ModelRoutes missing primary route: %+v", restartedLoad.Config.ModelRoutes)
	}
	if restartedLoad.Config.Agents == nil || len(restartedLoad.Config.Agents.Definitions) != 1 || restartedLoad.Config.Agents.Definitions[0].SoulFile != soulFilePath || restartedLoad.Config.Agents.Definitions[0].Soul != soulFileText {
		t.Fatalf("restarted agents definitions = %+v", restartedLoad.Config.Agents)
	}

	visionPolicy := model.NewVisionPolicy(restartedLoad.Config.Vision)
	if visionPolicy == nil {
		t.Fatal("NewVisionPolicy returned nil when vision is enabled")
	}
	pngBytes := makeGatePNGBytes(t, 16, 16)
	pngDigest := sha256.Sum256(pngBytes)
	validImage := model.VisionImage{
		RefID:            "art_gate_ok",
		Digest:           "sha256:" + hex.EncodeToString(pngDigest[:]),
		MIME:             "image/png",
		Width:            16,
		Height:           16,
		EncodedBytes:     int64(len(pngBytes)),
		TransformVersion: "v1",
	}
	if err := visionPolicy.CheckCandidate(model.ProtocolOpenAIChatCompat, []model.VisionImage{validImage}); err != nil {
		t.Fatalf("VisionPolicy.CheckCandidate(valid): %v", err)
	}
	oversizedImage := validImage
	oversizedImage.EncodedBytes = restartedLoad.Config.Vision.MaxEncodedBytes + 1
	if err := visionPolicy.CheckCandidate(model.ProtocolOpenAIChatCompat, []model.VisionImage{oversizedImage}); !fault.HasCode(err, model.ErrorCodeVisionBudgetExceeded) {
		t.Fatalf("VisionPolicy.CheckCandidate(oversized) = %v, want %s", err, model.ErrorCodeVisionBudgetExceeded)
	}

	_, addr2, stop2 := startLifecycleServer(t, &restartedLoad)
	baseURL2 := "http://" + addr2

	restartedSetup := doE2EJSON(t, client, http.MethodGet, baseURL2+"/v1/app/setup/status", "", nil)
	if restartedSetup.Status != http.StatusGone {
		t.Fatalf("restarted GET /v1/app/setup/status = %d, want 410", restartedSetup.Status)
	}

	restartedCfgResp := doE2EJSON(t, client, http.MethodGet, baseURL2+"/v1/app/config", claimBody.Credential, nil)
	if restartedCfgResp.Status != http.StatusOK {
		t.Fatalf("restarted GET /v1/app/config = %d, body=%s", restartedCfgResp.Status, restartedCfgResp.Body)
	}
	var restartedCfgDoc appchannel.ConfigDocumentResponse
	if err := json.Unmarshal(restartedCfgResp.Body, &restartedCfgDoc); err != nil {
		t.Fatalf("decode restarted config doc: %v", err)
	}
	if restartedCfgDoc.ActiveRevision != finalRev {
		t.Fatalf("restarted ActiveRevision = %d, want %d", restartedCfgDoc.ActiveRevision, finalRev)
	}
	cfgMap, _ := restartedCfgDoc.Config.(map[string]any)
	agentsMap, _ := cfgMap["agents"].(map[string]any)
	agentDefs, _ := agentsMap["definitions"].([]any)
	if len(agentDefs) != 1 {
		t.Fatalf("restarted agents.definitions len = %d, want 1", len(agentDefs))
	}
	agent0, _ := agentDefs[0].(map[string]any)
	if agent0["soul_file"] != soulFilePath {
		t.Fatalf("restarted agents.definitions[0].soul_file = %v, want %q", agent0["soul_file"], soulFilePath)
	}
	if inlineSoul, _ := agent0["soul"].(string); strings.TrimSpace(inlineSoul) != "" {
		t.Fatalf("restarted config unexpectedly inlined soul alongside soul_file: %q", inlineSoul)
	}
	routesMap, _ := cfgMap["model_routes"].(map[string]any)
	if _, hasFast := routesMap["fast"]; hasFast {
		t.Fatalf("restarted config model_routes still has fast: %+v", routesMap)
	}

	restartedSessionsResp := doE2EJSON(t, client, http.MethodGet, baseURL2+"/v1/app/sessions", claimBody.Credential, nil)
	if restartedSessionsResp.Status != http.StatusOK {
		t.Fatalf("restarted GET /v1/app/sessions = %d, body=%s", restartedSessionsResp.Status, restartedSessionsResp.Body)
	}
	if !strings.Contains(string(restartedSessionsResp.Body), sessionID) {
		t.Fatalf("restarted sessions list missing %q: %s", sessionID, restartedSessionsResp.Body)
	}

	wsURL := "ws://" + addr2 + "/v1/app/realtime"
	conn, wsResp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + claimBody.Credential}},
	})
	if wsResp != nil && wsResp.Body != nil {
		_ = wsResp.Body.Close()
	}
	if err != nil {
		t.Fatalf("websocket.Dial: %v", err)
	}
	defer func() { _ = conn.CloseNow() }()

	_, helloFrame, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read WS hello frame: %v", err)
	}
	if !strings.Contains(string(helloFrame), `"type":"resumed"`) {
		t.Fatalf("initial WS frame = %s, want resumed", helloFrame)
	}

	uploadReq, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL2+"/v1/app/attachments", bytes.NewReader(pngBytes))
	if err != nil {
		t.Fatalf("NewRequest attachment: %v", err)
	}
	uploadReq.Header.Set("Authorization", "Bearer "+claimBody.Credential)
	uploadReq.Header.Set("Content-Type", "image/png")
	uploadReq.Header.Set("X-Aura-Session", sessionID)
	uploadReq.Header.Set("X-Aura-Upload-Key", "gate-vision-upload-1")
	uploadReq.Header.Set("X-Aura-Filename", "diagram.png")
	uploadReq.Header.Set("X-Aura-Content-SHA256", hex.EncodeToString(pngDigest[:]))
	uploadResp, err := client.Do(uploadReq)
	if err != nil {
		t.Fatalf("POST /v1/app/attachments: %v", err)
	}
	uploadBodyBytes, readErr := io.ReadAll(uploadResp.Body)
	_ = uploadResp.Body.Close()
	if readErr != nil {
		t.Fatalf("read attachment response: %v", readErr)
	}
	if uploadResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/app/attachments = %d, body=%s", uploadResp.StatusCode, uploadBodyBytes)
	}
	var uploadBody struct {
		Kind              string `json:"kind"`
		PrimaryArtifactID string `json:"primary_artifact_id"`
	}
	if err := json.Unmarshal(uploadBodyBytes, &uploadBody); err != nil {
		t.Fatalf("decode attachment upload: %v", err)
	}
	if uploadBody.Kind != appdevice.AttachmentKindImage || uploadBody.PrimaryArtifactID == "" {
		t.Fatalf("unexpected attachment upload response: %+v", uploadBody)
	}

	msgResp := doE2EJSON(t, client, http.MethodPost, baseURL2+"/v1/app/sessions/"+sessionID+"/messages", claimBody.Credential, map[string]any{
		"text":           "Inspect this image and update my checklist.",
		"attachment_ids": []string{uploadBody.PrimaryArtifactID},
	})
	if msgResp.Status != http.StatusAccepted {
		t.Fatalf("POST /v1/app/sessions/.../messages = %d, body=%s", msgResp.Status, msgResp.Body)
	}
	var msgBody struct {
		TurnID string `json:"turn_id"`
	}
	if err := json.Unmarshal(msgResp.Body, &msgBody); err != nil {
		t.Fatalf("decode send message response: %v", err)
	}
	if msgBody.TurnID == "" {
		t.Fatal("send message response missing turn_id")
	}

	wsReadCtx, wsReadCancel := context.WithTimeout(ctx, 10*time.Second)
	defer wsReadCancel()
	var seenTypes []string
	sawCompleted := false
	for !sawCompleted {
		_, frameBytes, rErr := conn.Read(wsReadCtx)
		if rErr != nil {
			reqs, _ := llmStub.snapshot()
			t.Fatalf("read WS frame waiting for turn.completed (seen=%v, llmCalls=%d): %v", seenTypes, len(reqs), rErr)
		}
		var frame turn.HubFrame
		if err := json.Unmarshal(frameBytes, &frame); err != nil {
			continue
		}
		seenTypes = append(seenTypes, frame.Type)
		if frame.SessionID == sessionID && frame.Type == turn.EventKindTurnFailed {
			t.Fatalf("turn failed on WS: %s", frameBytes)
		}
		if frame.SessionID == sessionID && frame.Type == turn.EventKindTurnCompleted {
			sawCompleted = true
		}
	}

	reqs, auths := llmStub.snapshot()
	if len(reqs) < 3 {
		t.Fatalf("stub LLM calls = %d, want >= 3 (vision+tool1, tool2, final)", len(reqs))
	}
	if !requestHasVisionImageURL(reqs[0]) {
		t.Fatalf("first LLM request did not contain resolved vision image_url from artifact://%s", uploadBody.PrimaryArtifactID)
	}
	if auths[0] != "Bearer sk-lifecycle-gate-secret-token" {
		t.Fatalf("LLM Authorization header = %q, want vault-resolved bearer token", auths[0])
	}

	eventsResp := doE2EJSON(t, client, http.MethodGet, baseURL2+"/v1/app/sessions/"+sessionID+"/events?limit=50", claimBody.Credential, nil)
	if eventsResp.Status != http.StatusOK {
		t.Fatalf("GET /v1/app/sessions/.../events = %d, body=%s", eventsResp.Status, eventsResp.Body)
	}
	if !strings.Contains(string(eventsResp.Body), "Analyzed image and updated checklist.") {
		t.Fatalf("persisted session events missing final assistant reply: %s", eventsResp.Body)
	}
	if !strings.Contains(string(eventsResp.Body), "todo_update") {
		t.Fatalf("persisted session events missing multi-tool todo_update calls: %s", eventsResp.Body)
	}

	// Every source of Home answers on a real server, and the chat just held is
	// found by search and can be saved as a file.
	homeResp := doE2EJSON(t, client, http.MethodGet, baseURL2+"/v1/app/home", claimBody.Credential, nil)
	if homeResp.Status != http.StatusOK {
		t.Fatalf("GET /v1/app/home = %d, body=%s", homeResp.Status, homeResp.Body)
	}
	var homeBody struct {
		HasChats    bool                     `json:"has_chats"`
		Features    []appchannel.HomeFeature `json:"features"`
		Unavailable []string                 `json:"unavailable"`
	}
	if err := json.Unmarshal(homeResp.Body, &homeBody); err != nil {
		t.Fatalf("decode home: %v", err)
	}
	if !homeBody.HasChats || len(homeBody.Features) == 0 || len(homeBody.Unavailable) != 0 {
		t.Fatalf("home has_chats=%v features=%d unavailable=%v body=%s", homeBody.HasChats, len(homeBody.Features), homeBody.Unavailable, homeResp.Body)
	}
	searchResp := doE2EJSON(t, client, http.MethodGet, baseURL2+"/v1/app/sessions?q=updated+checklist", claimBody.Credential, nil)
	if searchResp.Status != http.StatusOK || !strings.Contains(string(searchResp.Body), sessionID) {
		t.Fatalf("search = %d, body=%s", searchResp.Status, searchResp.Body)
	}
	transcriptResp := doE2EJSON(t, client, http.MethodGet, baseURL2+"/v1/app/sessions/"+sessionID+"/transcript?format=markdown", claimBody.Credential, nil)
	if transcriptResp.Status != http.StatusOK || !strings.Contains(string(transcriptResp.Body), "Analyzed image and updated checklist.") {
		t.Fatalf("transcript = %d, body=%s", transcriptResp.Status, transcriptResp.Body)
	}

	stop2()
}

func TestLifecycleSmokeGateSetupClaimImmediateRestartSurvives(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Build(SurfaceServer) requires Linux: the filesystem adapters refuse other systems")
	}
	restoreDefaultLogger(t)
	ctx := t.Context()

	home := t.TempDir()
	dataDir := filepath.Join(home, "data")
	bootstrapAddr := reserveLoopbackAddr(t)
	healthAddr := reserveLoopbackAddr(t)

	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("AURA_CONFIG", "")
	t.Setenv("AURA_STORAGE_PATH", dataDir)
	t.Setenv("AURA_BOOTSTRAP_LISTEN", bootstrapAddr)
	t.Setenv("AURA_HEALTH_LISTEN", healthAddr)
	t.Setenv("AURA_TEST_IMMEDIATE_RESTART_KEY", "immediate-restart-placeholder-key")
	seedStorageIfAbsent(t, dataDir)

	loaded1, err := appconfig.Load("")
	if err != nil {
		t.Fatalf("zero-YAML appconfig.Load: %v", err)
	}
	if !loaded1.DefaultGenerated || loaded1.Path != "" {
		t.Fatalf("zero-YAML load = (DefaultGenerated=%v, Path=%q), want (true, \"\")", loaded1.DefaultGenerated, loaded1.Path)
	}
	bootstrapRef, err := secret.ParseRef("env://AURA_TEST_IMMEDIATE_RESTART_KEY")
	if err != nil {
		t.Fatalf("ParseRef: %v", err)
	}
	loaded1.Config.Skills = nil
	loaded1.Config.Models.Definitions["primary"] = model.Definition{
		Protocol:  model.ProtocolOpenAIChatCompat,
		Model:     "bootstrap-model",
		BaseURL:   "http://127.0.0.1:11434/v1",
		APIKeyRef: bootstrapRef,
		Capabilities: model.Capabilities{
			ContextTokens: 128000,
			Tokenizer:     "o200k_base",
			EgressZone:    model.EgressZoneLocal,
		},
	}

	built1, addr1, stop1 := startLifecycleServer(t, &loaded1)
	baseURL1 := "http://" + addr1
	client := &http.Client{Timeout: 10 * time.Second}

	ccStore, err := configcontrol.NewStore(built1.db, configcontrol.StoreOptions{})
	if err != nil {
		t.Fatalf("configcontrol.NewStore: %v", err)
	}
	setupToken, _, err := ccStore.IssueSetupToken(ctx)
	if err != nil {
		t.Fatalf("IssueSetupToken: %v", err)
	}
	ownerPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	claimResp := doE2EJSON(t, client, http.MethodPost, baseURL1+"/v1/app/setup/claim", "", appchannel.SetupClaimRequest{
		SetupToken:   setupToken,
		DeviceName:   "Immediate Restart Owner",
		Platform:     appdevice.PlatformWeb,
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: base64.StdEncoding.EncodeToString(ownerPub),
	})
	if claimResp.Status != http.StatusOK {
		t.Fatalf("POST /v1/app/setup/claim = %d, body=%s", claimResp.Status, claimResp.Body)
	}
	var claimBody appchannel.SetupClaimResponse
	if err := json.Unmarshal(claimResp.Body, &claimBody); err != nil {
		t.Fatalf("decode claim: %v", err)
	}
	if claimBody.Credential == "" {
		t.Fatalf("claim missing credential: %+v", claimBody)
	}

	stop1()

	loaded2, err := appconfig.Load("")
	if err != nil {
		t.Fatalf("restarted zero-YAML appconfig.Load: %v", err)
	}
	overlayCleanup, err := applyStartupConfigOverlay(ctx, &loaded2, false)
	if err != nil {
		t.Fatalf("applyStartupConfigOverlay after immediate restart: %v", err)
	}
	t.Cleanup(overlayCleanup)
	if !loaded2.Config.Channels.App.Enabled {
		t.Fatal("restarted Channels.App.Enabled = false after immediate setup/claim restart, want true")
	}
	wantPublicBase := configcontrol.ResolveSetupBaseURL("", bootstrapAddr)
	if loaded2.Config.Channels.App.PublicBaseURL != wantPublicBase {
		t.Fatalf("restarted PublicBaseURL = %q, want %q", loaded2.Config.Channels.App.PublicBaseURL, wantPublicBase)
	}
	if loaded2.Config.Channels.App.ListenAddress != bootstrapAddr {
		t.Fatalf("restarted ListenAddress = %q, want %q", loaded2.Config.Channels.App.ListenAddress, bootstrapAddr)
	}

	loaded2.Config.Skills = nil
	loaded2.Config.Channels.App.ListenAddress = "127.0.0.1:0"
	loaded2.Config.Health.Listen = "127.0.0.1:0"
	loaded2.Config.Models.Definitions["primary"] = model.Definition{
		Protocol:  model.ProtocolOpenAIChatCompat,
		Model:     "bootstrap-model",
		BaseURL:   "http://127.0.0.1:11434/v1",
		APIKeyRef: bootstrapRef,
		Capabilities: model.Capabilities{
			ContextTokens: 128000,
			Tokenizer:     "o200k_base",
			EgressZone:    model.EgressZoneLocal,
		},
	}

	_, addr2, stop2 := startLifecycleServer(t, &loaded2)
	baseURL2 := "http://" + addr2

	postRestartStatus := doE2EJSON(t, client, http.MethodGet, baseURL2+"/v1/app/setup/status", "", nil)
	if postRestartStatus.Status != http.StatusGone {
		t.Fatalf("post-restart GET /v1/app/setup/status = %d, want 410 (body=%s)", postRestartStatus.Status, postRestartStatus.Body)
	}
	cfgResp := doE2EJSON(t, client, http.MethodGet, baseURL2+"/v1/app/config", claimBody.Credential, nil)
	if cfgResp.Status != http.StatusOK {
		t.Fatalf("post-restart GET /v1/app/config = %d, want 200 (body=%s)", cfgResp.Status, cfgResp.Body)
	}
	sessResp := doE2EJSON(t, client, http.MethodGet, baseURL2+"/v1/app/sessions", claimBody.Credential, nil)
	if sessResp.Status != http.StatusOK {
		t.Fatalf("post-restart GET /v1/app/sessions = %d, want 200 (body=%s)", sessResp.Status, sessResp.Body)
	}

	wsDialCtx, wsDialCancel := context.WithTimeout(ctx, 5*time.Second)
	defer wsDialCancel()
	wsHeaders := http.Header{}
	wsHeaders.Set("Authorization", "Bearer "+claimBody.Credential)
	conn, wsResp, err := websocket.Dial(wsDialCtx, "ws://"+addr2+"/v1/app/realtime", &websocket.DialOptions{HTTPHeader: wsHeaders})
	if wsResp != nil && wsResp.Body != nil {
		_ = wsResp.Body.Close()
	}
	if err != nil {
		t.Fatalf("post-restart WS dial /v1/app/realtime: %v", err)
	}
	_ = conn.Close(websocket.StatusNormalClosure, "done")

	stop2()
}

type syncedOutputBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncedOutputBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncedOutputBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func buildRealAuraBinaryForGate(t *testing.T) string {
	t.Helper()
	binPath := filepath.Join(t.TempDir(), "aura")
	cmd := exec.CommandContext(t.Context(), "go", "build", "-o", binPath, "../../cmd/aura")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go build ../../cmd/aura failed: %v\n%s", err, out)
	}
	return binPath
}

func isolatedZeroYAMLEnv(home, dataDir string, extra map[string]string) []string {
	var env []string
	for _, entry := range os.Environ() {
		key, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		upper := strings.ToUpper(key)
		if strings.HasPrefix(upper, "AURA_") ||
			strings.HasPrefix(upper, "XDG_") ||
			strings.HasPrefix(upper, "OPENAI_") ||
			strings.HasPrefix(upper, "ANTHROPIC_") ||
			strings.HasPrefix(upper, "GEMINI_") ||
			upper == "HOME" {
			continue
		}
		env = append(env, entry)
	}
	env = append(env,
		"HOME="+home,
		"XDG_CONFIG_HOME="+filepath.Join(home, "config"),
		"XDG_DATA_HOME="+filepath.Join(home, "share"),
		"AURA_STORAGE_PATH="+dataDir,
	)
	for k, v := range extra {
		env = append(env, k+"="+v)
	}
	return env
}

func startRealAuraSubprocess(t *testing.T, binPath string, env []string) (stop func(), output func() string, exited <-chan struct{}, exitErr func() error) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), binPath, "server")
	cmd.Env = env
	outBuf := &syncedOutputBuffer{}
	cmd.Stdout = outBuf
	cmd.Stderr = outBuf
	if err := cmd.Start(); err != nil {
		t.Fatalf("start aura server subprocess: %v", err)
	}
	done := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = cmd.Wait()
		close(done)
	}()
	var stopOnce sync.Once
	stop = func() {
		stopOnce.Do(func() {
			if cmd.Process != nil {
				_ = cmd.Process.Signal(syscall.SIGTERM)
			}
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				if cmd.Process != nil {
					_ = cmd.Process.Kill()
				}
				<-done
			}
		})
	}
	t.Cleanup(stop)
	return stop, outBuf.String, done, func() error {
		<-done
		return waitErr
	}
}

func extractSetupTokenFromOutput(output, wantPrefix string) (string, bool) {
	idx := strings.Index(output, wantPrefix)
	if idx < 0 {
		return "", false
	}
	rest := output[idx:]
	end := strings.IndexAny(rest, " \t\r\n")
	if end >= 0 {
		rest = rest[:end]
	}
	parsed, err := url.Parse(rest)
	if err != nil {
		return "", false
	}
	tok := strings.TrimSpace(parsed.Query().Get("token"))
	return tok, tok != ""
}

func waitForHTTPStatus(t *testing.T, client *http.Client, method, targetURL string, wantStatus int, exited <-chan struct{}, exitErr func() error, output func() string) []byte {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-exited:
			t.Fatalf("aura server exited prematurely while waiting for %s %s: %v\noutput:\n%s", method, targetURL, exitErr(), output())
		default:
		}
		req, err := http.NewRequestWithContext(t.Context(), method, targetURL, http.NoBody)
		if err != nil {
			t.Fatalf("NewRequest(%s): %v", targetURL, err)
		}
		resp, err := client.Do(req)
		if err == nil {
			body, readErr := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if readErr == nil && resp.StatusCode == wantStatus {
				return body
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s %s to return %d\noutput:\n%s", method, targetURL, wantStatus, output())
	return nil
}

// TestRealBinary builds the program once for everything that runs it. A build
// without a warm cache takes minutes on a CI machine.
func TestRealBinary(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the server build needs Linux: the filesystem adapters refuse other systems")
	}
	binPath := buildRealAuraBinaryForGate(t)
	t.Run("fresh boot, claim, restart and web login", func(t *testing.T) { runZeroYAMLFreshBootClaimRestartAndWebLogin(t, binPath) })
	t.Run("team work survives a restart and answers once", func(t *testing.T) { runTeamWorkSurvivesARestartAndAnswersOnce(t, binPath) })
}

func runZeroYAMLFreshBootClaimRestartAndWebLogin(t *testing.T, binPath string) {
	ctx := t.Context()
	llmStub := newLifecycleGateLLMStub(t)

	home := t.TempDir()
	dataDir := filepath.Join(home, "data")
	bootstrapAddr := reserveLoopbackAddr(t)
	healthAddr := reserveLoopbackAddr(t)
	_, appPort, err := net.SplitHostPort(bootstrapAddr)
	if err != nil {
		t.Fatalf("SplitHostPort(%q): %v", bootstrapAddr, err)
	}

	env1 := isolatedZeroYAMLEnv(home, dataDir, map[string]string{
		"AURA_BOOTSTRAP_LISTEN": bootstrapAddr,
		"AURA_HEALTH_LISTEN":    healthAddr,
	})
	stop1, output1, exited1, exitErr1 := startRealAuraSubprocess(t, binPath, env1)

	client := &http.Client{Timeout: 10 * time.Second}
	baseURL := "http://" + bootstrapAddr

	statusBody := waitForHTTPStatus(t, client, http.MethodGet, baseURL+"/v1/app/setup/status", http.StatusOK, exited1, exitErr1, output1)
	var setupStatus appchannel.SetupStatusResponse
	if err := json.Unmarshal(statusBody, &setupStatus); err != nil {
		t.Fatalf("decode setup status: %v", err)
	}
	if !setupStatus.Unclaimed || setupStatus.ServerFingerprint == "" || setupStatus.ProtocolVersion != appdevice.ProtocolVersion {
		t.Fatalf("unexpected setup status: %+v", setupStatus)
	}

	wantSetupPrefix := "http://localhost:" + appPort + "/setup?token="
	var setupToken string
	tokenDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(tokenDeadline) {
		if tok, ok := extractSetupTokenFromOutput(output1(), wantSetupPrefix); ok {
			setupToken = tok
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if setupToken == "" {
		t.Fatalf("setup card output missing %q:\n%s", wantSetupPrefix, output1())
	}

	skillsDir := filepath.Join(dataDir, "skills")
	if info, statErr := os.Stat(skillsDir); statErr != nil || !info.IsDir() {
		t.Fatalf("expected user-writable default skills dir at %q: err=%v", skillsDir, statErr)
	}

	const identityNonce = "fedcba9876543210fedcba9876543210"
	identityResp := doE2EJSON(t, client, http.MethodGet, baseURL+"/v1/app/identity?nonce="+identityNonce, "", nil)
	if identityResp.Status != http.StatusOK {
		t.Fatalf("GET /v1/app/identity = %d, body=%s", identityResp.Status, identityResp.Body)
	}
	var identityBody appdevice.IdentityProof
	if err := json.Unmarshal(identityResp.Body, &identityBody); err != nil {
		t.Fatalf("decode identity: %v", err)
	}
	if identityBody.Fingerprint != setupStatus.ServerFingerprint || identityBody.Nonce != identityNonce {
		t.Fatalf("unexpected identity proof: %+v", identityBody)
	}
	serverPubBytes, err := base64.StdEncoding.DecodeString(identityBody.PublicKeyEd25519)
	if err != nil || len(serverPubBytes) != ed25519.PublicKeySize {
		t.Fatalf("invalid server public key: err=%v len=%d", err, len(serverPubBytes))
	}
	if err := appdevice.VerifyIdentityChallenge(ed25519.PublicKey(serverPubBytes), identityNonce, baseURL, identityBody.Signature); err != nil {
		t.Fatalf("VerifyIdentityChallenge failed: %v", err)
	}

	ownerPub, ownerPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	claimResp := doE2EJSON(t, client, http.MethodPost, baseURL+"/v1/app/setup/claim", "", appchannel.SetupClaimRequest{
		SetupToken:   setupToken,
		DeviceName:   "Real Binary Gate Owner",
		Platform:     appdevice.PlatformWeb,
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: base64.StdEncoding.EncodeToString(ownerPub),
	})
	if claimResp.Status != http.StatusOK {
		t.Fatalf("POST /v1/app/setup/claim = %d, body=%s", claimResp.Status, claimResp.Body)
	}
	var claimBody appchannel.SetupClaimResponse
	if err := json.Unmarshal(claimResp.Body, &claimBody); err != nil {
		t.Fatalf("decode claim: %v", err)
	}
	if claimBody.DeviceID == "" || claimBody.Credential == "" || !slices.Contains(claimBody.Capabilities, appdevice.CapabilityConfigAdmin) {
		t.Fatalf("unexpected claim response: %+v", claimBody)
	}

	stop1()

	healthAddr2 := reserveLoopbackAddr(t)
	env2 := isolatedZeroYAMLEnv(home, dataDir, map[string]string{
		"AURA_HEALTH_LISTEN": healthAddr2,
	})
	stop2, output2, exited2, exitErr2 := startRealAuraSubprocess(t, binPath, env2)

	waitForHTTPStatus(t, client, http.MethodGet, baseURL+"/v1/app/setup/status", http.StatusGone, exited2, exitErr2, output2)

	sessionsResp := doE2EJSON(t, client, http.MethodGet, baseURL+"/v1/app/sessions", claimBody.Credential, nil)
	if sessionsResp.Status != http.StatusOK {
		t.Fatalf("post-restart GET /v1/app/sessions = %d, body=%s", sessionsResp.Status, sessionsResp.Body)
	}

	sandboxResp := doE2EJSON(t, client, http.MethodPost, baseURL+"/v1/app/operations/security.sandbox", claimBody.Credential, map[string]any{
		"input": map[string]any{"mode": "none", "ttl": "15m"},
	})
	if sandboxResp.Status != http.StatusForbidden || !strings.Contains(string(sandboxResp.Body), "unlock_proof_required") {
		t.Fatalf("POST /v1/app/operations/security.sandbox without proof = %d %s, want 403 unlock_proof_required", sandboxResp.Status, sandboxResp.Body)
	}

	cfgResp := doE2EJSON(t, client, http.MethodGet, baseURL+"/v1/app/config", claimBody.Credential, nil)
	if cfgResp.Status != http.StatusOK {
		t.Fatalf("GET /v1/app/config = %d, body=%s", cfgResp.Status, cfgResp.Body)
	}
	var cfgDoc appchannel.ConfigDocumentResponse
	if err := json.Unmarshal(cfgResp.Body, &cfgDoc); err != nil {
		t.Fatalf("decode config doc: %v", err)
	}
	baseRev := cfgDoc.ActiveRevision

	secretProof := signConfigUnlockProofHTTP(t, client, baseURL, claimBody.Credential, claimBody.DeviceID, ownerPriv, configcontrol.ActionSecretWrite, baseRev, map[string]any{
		"name":       "real_bin_llm_key",
		"mesh_scope": configcontrol.MeshScopeGlobal,
	})
	secretResp := doE2EJSON(t, client, http.MethodPost, baseURL+"/v1/app/secrets", claimBody.Credential, appchannel.SecretWriteRequest{
		Name:        "real_bin_llm_key",
		Value:       "sk-real-bin-live-reload-key",
		MeshScope:   configcontrol.MeshScopeGlobal,
		UnlockProof: secretProof,
	})
	if secretResp.Status != http.StatusOK {
		t.Fatalf("POST /v1/app/secrets = %d, body=%s", secretResp.Status, secretResp.Body)
	}

	singleModelPatch := map[string]any{
		"models": map[string]any{
			"definitions": map[string]any{
				"primary": map[string]any{
					"protocol":    model.ProtocolOpenAIChatCompat,
					"model":       "live-reloaded-model",
					"base_url":    llmStub.URL(),
					"api_key_ref": "vault://real_bin_llm_key",
					"capabilities": map[string]any{
						"streaming":                        true,
						"tools":                            true,
						"context_tokens":                   128000,
						"tokenizer":                        "o200k_base",
						"egress_zone":                      model.EgressZoneLocal,
						"micros_per_million_input_tokens":  1000000,
						"micros_per_million_output_tokens": 1000000,
					},
				},
			},
		},
	}
	applyResp := doE2EJSON(t, client, http.MethodPost, baseURL+"/v1/app/config/apply", claimBody.Credential, appchannel.ConfigApplyRequest{
		BaseRevision: baseRev,
		Patch:        singleModelPatch,
		Reason:       "configure single primary model live without restart",
		UnlockProof:  signConfigUnlockProofHTTP(t, client, baseURL, claimBody.Credential, claimBody.DeviceID, ownerPriv, configcontrol.ActionConfigApply, baseRev, singleModelPatch),
	})
	if applyResp.Status != http.StatusOK {
		t.Fatalf("POST /v1/app/config/apply (single model live) = %d, body=%s", applyResp.Status, applyResp.Body)
	}

	createSessResp := doE2EJSON(t, client, http.MethodPost, baseURL+"/v1/app/sessions", claimBody.Credential, map[string]any{
		"agent_id": "main",
	})
	if createSessResp.Status != http.StatusCreated {
		t.Fatalf("POST /v1/app/sessions = %d, body=%s", createSessResp.Status, createSessResp.Body)
	}
	var createdSess struct {
		Session struct {
			ID string `json:"id"`
		} `json:"session"`
	}
	if err := json.Unmarshal(createSessResp.Body, &createdSess); err != nil {
		t.Fatalf("decode session: %v", err)
	}

	wsConn, wsResp, err := websocket.Dial(ctx, "ws://"+bootstrapAddr+"/v1/app/realtime", &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + claimBody.Credential}},
	})
	if wsResp != nil && wsResp.Body != nil {
		_ = wsResp.Body.Close()
	}
	if err != nil {
		t.Fatalf("websocket.Dial: %v", err)
	}
	defer func() { _ = wsConn.CloseNow() }()

	if _, _, err := wsConn.Read(ctx); err != nil {
		t.Fatalf("read initial WS frame: %v", err)
	}

	sendResp := doE2EJSON(t, client, http.MethodPost, baseURL+"/v1/app/sessions/"+createdSess.Session.ID+"/messages", claimBody.Credential, map[string]any{
		"text": "Hello after live model reload.",
	})
	if sendResp.Status != http.StatusAccepted {
		t.Fatalf("POST /v1/app/sessions/.../messages = %d, body=%s", sendResp.Status, sendResp.Body)
	}

	wsReadCtx, wsReadCancel := context.WithTimeout(ctx, 10*time.Second)
	defer wsReadCancel()
	sawCompleted := false
	for !sawCompleted {
		_, frameBytes, rErr := wsConn.Read(wsReadCtx)
		if rErr != nil {
			t.Fatalf("read WS frame waiting for live-reload turn.completed: %v\nserver output:\n%s", rErr, output2())
		}
		var frame turn.HubFrame
		if err := json.Unmarshal(frameBytes, &frame); err != nil {
			continue
		}
		if frame.SessionID == createdSess.Session.ID && frame.Type == turn.EventKindTurnFailed {
			t.Fatalf("live-reload turn failed on WS: %s", frameBytes)
		}
		if frame.SessionID == createdSess.Session.ID && frame.Type == turn.EventKindTurnCompleted {
			sawCompleted = true
		}
	}
	reqs, auths := llmStub.snapshot()
	if len(reqs) == 0 || auths[0] != "Bearer sk-real-bin-live-reload-key" {
		t.Fatalf("unexpected stub LLM calls after live reload: count=%d auths=%v", len(reqs), auths)
	}

	webLoginCmd := exec.CommandContext(ctx, binPath, "web", "login")
	webLoginCmd.Env = isolatedZeroYAMLEnv(home, dataDir, nil)
	webLoginOut, err := webLoginCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("aura web login failed: %v\n%s", err, webLoginOut)
	}
	wantLoginURL := "http://localhost:" + appPort + "/login?mode=recovery"
	if !strings.Contains(string(webLoginOut), wantLoginURL) {
		t.Fatalf("aura web login output missing %q:\n%s", wantLoginURL, webLoginOut)
	}
	if strings.Contains(string(webLoginOut), "127.0.0.1:8285") {
		t.Fatalf("aura web login printed hardcoded fallback 127.0.0.1:8285:\n%s", webLoginOut)
	}

	stop2()
}
