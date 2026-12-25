package app

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	appconfig "github.com/anggasct/aura/internal/app/config"
	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/usage"
)

func TestFirstSetupPostRestartAllSubsystemsCompleteRealCall(t *testing.T) {
	ctx := t.Context()

	var providerCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"post-restart-model"}]}`))
		case "/v1/chat/completions":
			providerCalls.Add(1)
			var reqBody struct {
				Tools []any `json:"tools"`
			}
			_ = json.NewDecoder(r.Body).Decode(&reqBody)
			w.Header().Set("Content-Type", "text/event-stream")
			if len(reqBody.Tools) == 1 {
				_, _ = w.Write([]byte("data: {\"id\":\"t1\",\"model\":\"post-restart-model\",\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"type\":\"function\",\"function\":{\"name\":\"setup_ping\",\"arguments\":\"{}\"}}]},\"finish_reason\":null}]}\n\n"))
				_, _ = w.Write([]byte("data: {\"id\":\"t1\",\"model\":\"post-restart-model\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n"))
				_, _ = w.Write([]byte("data: [DONE]\n\n"))
				return
			}
			_, _ = w.Write([]byte("data: {\"id\":\"c1\",\"model\":\"post-restart-model\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"SUBSYSTEM_OK\"},\"finish_reason\":null}]}\n\n"))
			_, _ = w.Write([]byte("data: {\"id\":\"c1\",\"model\":\"post-restart-model\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	db := sqlitetest.OpenMigrated(t, Schemas()...)

	cfgStore, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
	if err != nil {
		t.Fatalf("configcontrol.NewStore: %v", err)
	}
	memVault := secret.New()
	kek := make([]byte, secret.VaultKeySize)
	for i := range kek {
		kek[i] = byte(i + 7)
	}
	secStore, err := configcontrol.NewSecretStore(db, configcontrol.SecretStoreOptions{
		KEK:   kek,
		Vault: memVault,
	})
	if err != nil {
		t.Fatalf("configcontrol.NewSecretStore: %v", err)
	}

	ctrlSvc, err := appconfig.NewControlService(&appconfig.ControlServiceOptions{
		Store:   cfgStore,
		Secrets: secStore,
		Vault:   memVault,
	})
	if err != nil {
		t.Fatalf("NewControlService: %v", err)
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	dev := &appdevice.Device{
		ID:             "dev-subsystem",
		OwnerID:        "owner",
		PrincipalID:    "owner",
		PrincipalClass: "owner",
		PublicKeyAlg:   appdevice.KeyAlgEd25519,
		PublicKeyB64:   base64.StdEncoding.EncodeToString(pub),
		Capabilities:   []string{appdevice.CapabilityChat, appdevice.CapabilityConfigAdmin},
	}

	sign := func(baseRev int64, payloadSHA string) *configcontrol.UnlockProof {
		ch, chErr := ctrlSvc.IssueChallenge(ctx, dev, appchannel.ConfigChallengeRequest{
			ActionKind:    configcontrol.ActionConfigApply,
			BaseRevision:  baseRev,
			PayloadSHA256: payloadSHA,
		})
		if chErr != nil {
			t.Fatalf("IssueChallenge: %v", chErr)
		}
		msg, mErr := configcontrol.BuildConfigApplyMessage(dev.ID, ch.Nonce, baseRev, payloadSHA)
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

	chkReq := &appchannel.AICheckRequest{
		Provider:             "custom",
		Protocol:             "openai_chat_compat",
		BaseURL:              srv.URL + "/v1",
		Model:                "post-restart-model",
		AllowPrivateEndpoint: true,
	}
	chkSHA, _ := appchannel.AICheckUnlockPayloadSHA256(chkReq.Provider, chkReq.Protocol, chkReq.BaseURL, chkReq.AllowPrivateEndpoint)
	chkReq.UnlockProof = sign(0, chkSHA)
	chkRes, err := ctrlSvc.AICheck(ctx, dev, chkReq)
	if err != nil || !chkRes.OK {
		t.Fatalf("AICheck: err=%v res=%+v", err, chkRes)
	}

	finReq := &appchannel.SetupFinishRequest{
		Provider:             "custom",
		Protocol:             "openai_chat_compat",
		BaseURL:              srv.URL + "/v1",
		Model:                "post-restart-model",
		AllowPrivateEndpoint: true,
		OwnerName:            "Owner",
		TimeZone:             "Asia/Jakarta",
		ApprovalMode:         "auto_safe",
		BaseRevision:         0,
	}
	finSHA, _ := appchannel.SetupFinishUnlockPayloadSHA256(finReq)
	finReq.UnlockProof = sign(0, finSHA)
	if _, err := ctrlSvc.SetupFinish(ctx, dev, finReq); err != nil {
		t.Fatalf("SetupFinish: %v", err)
	}

	if err := cfgStore.ClearPendingRestart(ctx); err != nil {
		t.Fatalf("ClearPendingRestart: %v", err)
	}
	docAfter, err := ctrlSvc.GetConfig(ctx, "")
	if err != nil {
		t.Fatalf("GetConfig after restart: %v", err)
	}
	if docAfter.PendingRestart {
		t.Fatalf("expected pending_restart=false after restart, got %+v", docAfter)
	}

	_, rev, err := cfgStore.Active(ctx)
	if err != nil || rev == nil {
		t.Fatalf("Active revision: err=%v rev=%v", err, rev)
	}
	var overlayMap map[string]any
	if err := json.Unmarshal([]byte(rev.SnapshotJSON), &overlayMap); err != nil {
		t.Fatalf("unmarshal overlay: %v", err)
	}
	eff, err := appconfig.LoadEffective(&appconfig.EffectiveOptions{OverlayMap: overlayMap})
	if err != nil {
		t.Fatalf("LoadEffective post-restart: %v", err)
	}

	prices := usage.NewPriceRegistry()
	reg, err := model.NewRegistry(ctx, &model.RegistryOptions{
		Models: eff.Config.Models,
		Routes: eff.Config.ModelRoutes,
		Prices: prices,
	})
	if err != nil {
		t.Fatalf("model.NewRegistry post-restart: %v", err)
	}
	ledger, err := usage.NewLedger(db, &usage.LedgerOptions{
		Prices:   prices,
		Location: ownerLocation(eff.Config),
	})
	if err != nil {
		t.Fatalf("usage.NewLedger: %v", err)
	}
	source, err := model.NewBudgetedSource(&model.BudgetedSourceOptions{
		Source: reg,
		Ledger: ledger,
		Config: func() (model.Config, map[string]model.ModelRoute) {
			return eff.Config.Models, eff.Config.ModelRoutes
		},
	})
	if err != nil {
		t.Fatalf("model.NewBudgetedSource: %v", err)
	}

	beforeCalls := providerCalls.Load()
	subsystemRequests := []struct {
		name  string
		route string
		pool  string
	}{
		{"summarizer", "auxiliary", usage.PoolChat},
		{"goals", "primary", usage.PoolProactive},
		{"reviewer", "auxiliary", usage.PoolReviewer},
		{"talk", "primary", usage.PoolChat},
		{"meetings", "primary", usage.PoolChat},
	}

	for _, sub := range subsystemRequests {
		m, mErr := source.LLMWithAttribution(ctx, sub.route, &usage.Attribution{BudgetPool: sub.pool})
		if mErr != nil {
			t.Fatalf("%s model resolve failed: %v", sub.name, mErr)
		}
		var got strings.Builder
		for resp, iterErr := range m.GenerateContent(ctx, &llm.LLMRequest{
			Model:    "post-restart-model",
			Contents: []*llm.Content{{Role: "user", Parts: []*llm.Part{{Text: "ping " + sub.name}}}},
		}, false) {
			if iterErr != nil {
				t.Fatalf("%s GenerateContent failed: %v", sub.name, iterErr)
			}
			if resp != nil && resp.Content != nil {
				for _, p := range resp.Content.Parts {
					if p != nil && p.Text != "" {
						got.WriteString(p.Text)
					}
				}
			}
		}
		if got.String() != "SUBSYSTEM_OK" {
			t.Fatalf("%s reply = %q, want SUBSYSTEM_OK", sub.name, got.String())
		}
	}
	if delta := providerCalls.Load() - beforeCalls; delta != int32(len(subsystemRequests)) {
		t.Fatalf("provider calls = %d, want %d", delta, len(subsystemRequests))
	}

	providerCheck := health.ProviderChecker{Probe: func(context.Context) error { return providerConfigured(eff.Config) }}
	findings := providerCheck.Check(ctx)
	if len(findings) == 0 || findings[0].Status != health.StatusUp {
		t.Fatalf("provider health check after restart = %+v, want StatusUp", findings)
	}
}
