package browser

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/browser/cdp"
	"github.com/anggasct/aura/internal/modules/browser/dist"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/vision"
)

func makeValidPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

type fakeBrowserLauncher struct {
	mu                  sync.Mutex
	launches            int
	allowedHostsSeen    [][]string
	cookiesSet          []cdp.Cookie
	pngPayload          []byte
	downloadBody        []byte
	downloadName        string
	directDownload      bool
	redirectDownloadURL string
	blockNavigate       chan struct{}
	navigateStarted     chan struct{}
}

func (l *fakeBrowserLauncher) Launch(_ context.Context, req *LaunchRequest) (*LaunchedBrowser, error) {
	l.mu.Lock()
	l.launches++
	l.allowedHostsSeen = append(l.allowedHostsSeen, append([]string(nil), req.AllowedHosts...))
	blockCh := l.blockNavigate
	startedCh := l.navigateStarted
	l.mu.Unlock()

	toSrvR, toSrvW := io.Pipe()
	toCliR, toCliW := io.Pipe()
	client, err := cdp.NewClient(toSrvW, toCliR)
	if err != nil {
		return nil, err
	}
	done := make(chan struct{})
	stopCh := make(chan struct{})
	var stopOnce sync.Once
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
				result = map[string]any{"browserContextId": "ctx-1"}
			case "Target.createTarget":
				result = map[string]any{"targetId": "tgt-1"}
			case "Target.attachToTarget":
				result = map[string]any{"sessionId": "cdp-sess-1"}
			case "Browser.setDownloadBehavior":
				var p struct {
					DownloadPath string `json:"downloadPath"`
				}
				_ = json.Unmarshal(msg.Params, &p)
				downloadPath = p.DownloadPath
			case "Network.setCookies":
				var p struct {
					Cookies []cdp.Cookie `json:"cookies"`
				}
				_ = json.Unmarshal(msg.Params, &p)
				l.mu.Lock()
				l.cookiesSet = append(l.cookiesSet, p.Cookies...)
				l.mu.Unlock()
			case "Page.navigate":
				var p struct {
					URL string `json:"url"`
				}
				_ = json.Unmarshal(msg.Params, &p)
				if startedCh != nil {
					select {
					case startedCh <- struct{}{}:
					default:
					}
				}
				if blockCh != nil {
					select {
					case <-blockCh:
					case <-stopCh:
						return
					}
				}
				currentURL = p.URL
				l.mu.Lock()
				dlBody := append([]byte(nil), l.downloadBody...)
				dlName := l.downloadName
				isDirect := l.directDownload
				redirURL := l.redirectDownloadURL
				l.mu.Unlock()
				if isDirect && len(dlBody) > 0 && downloadPath != "" {
					dlURL := p.URL
					if redirURL != "" {
						dlURL = redirURL
					}
					dlDir := downloadPath
					go func() {
						send(cdp.Event{Method: "Browser.downloadWillBegin", Params: json.RawMessage(`{"guid":"dl-guid-1","url":"` + dlURL + `","suggestedFilename":"` + dlName + `"}`)})
						_ = os.WriteFile(filepath.Join(dlDir, "dl-guid-1"), dlBody, 0o600)
						send(cdp.Event{Method: "Browser.downloadProgress", Params: json.RawMessage(`{"guid":"dl-guid-1","totalBytes":` + jsonNumber(len(dlBody)) + `,"receivedBytes":` + jsonNumber(len(dlBody)) + `,"state":"completed"}`)})
					}()
					result = map[string]any{"frameId": "f1", "errorText": "net::ERR_ABORTED"}
				} else {
					if len(dlBody) > 0 && downloadPath != "" {
						_ = os.WriteFile(filepath.Join(downloadPath, "dl-guid-1"), dlBody, 0o600)
						send(cdp.Event{Method: "Browser.downloadWillBegin", Params: json.RawMessage(`{"guid":"dl-guid-1","url":"` + p.URL + `","suggestedFilename":"` + dlName + `"}`)})
						send(cdp.Event{Method: "Browser.downloadProgress", Params: json.RawMessage(`{"guid":"dl-guid-1","totalBytes":` + jsonNumber(len(dlBody)) + `,"receivedBytes":` + jsonNumber(len(dlBody)) + `,"state":"completed"}`)})
					}
					go send(cdp.Event{SessionID: msg.SessionID, Method: "Page.loadEventFired", Params: json.RawMessage(`{}`)})
					result = map[string]any{"frameId": "f1"}
				}
			case "Runtime.evaluate":
				var p struct {
					Expression string `json:"expression"`
				}
				_ = json.Unmarshal(msg.Params, &p)
				switch {
				case strings.Contains(p.Expression, "innerText"):
					result = map[string]any{"result": map[string]any{"value": map[string]any{
						"url": currentURL, "title": "Test Page", "text": "Rendered body text", "truncated": false,
					}}}
				case strings.Contains(p.Expression, "elementFromPoint"):
					if strings.Contains(p.Expression, "#missing") {
						result = map[string]any{"result": map[string]any{"value": map[string]any{
							"ok": false, "reason": "not_found", "current_url": currentURL, "count": 0,
						}}}
					} else {
						result = map[string]any{"result": map[string]any{"value": map[string]any{
							"ok": true, "current_url": currentURL, "count": 1, "x": 15, "y": 25,
						}}}
					}
				case strings.Contains(p.Expression, "isContentEditable") && strings.Contains(p.Expression, "current_url"):
					result = map[string]any{"result": map[string]any{"value": map[string]any{
						"ok": true, "current_url": currentURL, "count": 1, "x": 15, "y": 25,
					}}}
				case strings.Contains(p.Expression, "dispatchEvent"):
					result = map[string]any{"result": map[string]any{"value": map[string]any{"ok": true}}}
				case strings.Contains(p.Expression, "getBoundingClientRect"):
					result = map[string]any{"result": map[string]any{"value": map[string]any{
						"found": true, "count": 1, "x": 0, "y": 0, "width": 16, "height": 16,
					}}}
				}
			case "Page.captureScreenshot":
				l.mu.Lock()
				pngBytes := append([]byte(nil), l.pngPayload...)
				l.mu.Unlock()
				result = map[string]any{"data": base64.StdEncoding.EncodeToString(pngBytes)}
			}
			send(map[string]any{"id": msg.ID, "result": result})
		}
	}()
	return &LaunchedBrowser{
		Client: client,
		Done:   done,
		Close: func() error {
			stopOnce.Do(func() { close(stopCh) })
			_ = client.Close()
			_ = toSrvR.Close()
			_ = toCliW.Close()
			<-done
			return nil
		},
	}, nil
}

func jsonNumber(n int) string {
	return strconv.Itoa(n)
}

func installedTestStore(t *testing.T, releaseDate string, now time.Time) (store *dist.Store, archive []byte) {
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
	sum := sha256.Sum256(raw)
	manifest := &dist.Manifest{
		Runtimes: []dist.RuntimeEntry{{
			ID:                dist.DefaultRuntimeID,
			Version:           "149.0.0.1",
			ReleaseDate:       releaseDate,
			DownloadURL:       "https://storage.googleapis.com/chrome/149.zip",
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
		t.Fatalf("NewStore: %v", err)
	}
	if _, err := store.InstallFromReader(t.Context(), dist.DefaultRuntimeID, bytes.NewReader(raw)); err != nil {
		t.Fatalf("InstallFromReader: %v", err)
	}
	t.Cleanup(func() { _, _ = store.Remove(context.Background(), dist.DefaultRuntimeID) })
	return store, raw
}

func openTestArtifactStore(t *testing.T, sessionIDs ...string) storage.ArtifactStore {
	t.Helper()
	dir := t.TempDir()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), storage.Schema())
	svc := turnstore.NewSessionService(db)
	now := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	for _, sid := range sessionIDs {
		sess := turn.Session{
			ID:        sid,
			OwnerID:   "owner-1",
			CreatedAt: now,
			UpdatedAt: now,
			Metadata:  json.RawMessage(`{}`),
		}
		if err := svc.Create(t.Context(), &sess); err != nil {
			t.Fatalf("create session %s: %v", sid, err)
		}
	}
	return storage.NewArtifactStore(db, dir, 10<<20)
}

func TestConfigValidationAndToolDisplaySchema(t *testing.T) {
	t.Parallel()
	cfg := Default()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Default().Validate(): %v", err)
	}
	bad := Default()
	bad.QueueCapacity = 0
	bad.AllowedPorts = nil
	if err := bad.Validate(); err == nil {
		t.Fatal("expected invalid config error")
	}
	for _, def := range ToolDefinitions() {
		if def.ExactDisplay {
			if err := tools.CheckExactDisplaySchema(def.Display, def.ExactDisplay, def.Schema); err != nil {
				t.Fatalf("tool %s exact display schema: %v", def.Name, err)
			}
			if def.Effectful {
				if !def.RequiresApproval || !def.NoStandingGrant {
					t.Fatalf("tool %s must require exact effectful approval without standing grant", def.Name)
				}
			} else if !def.ExternalSink {
				t.Fatalf("non-effectful exact-display tool %s must be marked ExternalSink", def.Name)
			}
		}
	}
}

func TestBrowserModuleEndToEndNavigateScreenshotDownloadClickFillAndIsolation(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	store, _ := installedTestStore(t, "2026-11-06", now)
	artifacts := openTestArtifactStore(t, "sess-a", "sess-dl")
	launcher := &fakeBrowserLauncher{
		pngPayload: makeValidPNG(t, 16, 12),
	}
	mod, err := New(&Deps{
		Config:           Default(),
		Store:            store,
		Artifacts:        artifacts,
		Launcher:         launcher,
		CapabilityActive: true,
		SecretScreen: func(raw string) bool {
			return strings.Contains(raw, "TOPSECRET_TOKEN")
		},
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = mod.Close() }()

	if findings := mod.checkHealthFindings(t.Context()); len(findings) != 1 || findings[0].Status != health.StatusUp {
		t.Fatalf("health = %+v, want up", findings)
	}

	regByName := map[string]toolbroker.ToolRegistration{}
	for _, r := range mod.Tools() {
		regByName[r.Definition.Name] = r
	}

	if err := regByName[ToolNameNavigate].ArgumentCheck(json.RawMessage(`{"url":"https://example.com/?k=TOPSECRET_TOKEN"}`)); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
		t.Fatalf("secret URL screen err = %v, want %s", err, toolbroker.ResultPolicyDenied)
	}

	noPageRes, err := regByName[ToolNameScreenshot].Adapter(t.Context(), &toolbroker.ToolRequest{
		SessionID: "sess-a",
		Arguments: json.RawMessage(`{}`),
	}, approval.Constraints{})
	if err != nil || noPageRes.Class != toolbroker.ResultInvalidArgument || noPageRes.ErrorCode != string(ErrorCodeNotFound) {
		t.Fatalf("screenshot before navigate = (%+v, %v)", noPageRes, err)
	}

	navRes, err := regByName[ToolNameNavigate].Adapter(t.Context(), &toolbroker.ToolRequest{
		SessionID: "sess-a",
		Arguments: json.RawMessage(`{"url":"https://example.com/app?p=1"}`),
	}, approval.Constraints{})
	if err != nil || navRes.Class != toolbroker.ResultOK || !navRes.Untrusted {
		t.Fatalf("navigate = (%+v, %v)", navRes, err)
	}

	shotRes, err := regByName[ToolNameScreenshot].Adapter(t.Context(), &toolbroker.ToolRequest{
		SessionID: "sess-a",
		Arguments: json.RawMessage(`{"selector":"#card"}`),
	}, approval.Constraints{})
	if err != nil || shotRes.Class != toolbroker.ResultOK || len(shotRes.ImageRefs) != 1 {
		t.Fatalf("screenshot = (%+v, %v)", shotRes, err)
	}
	var shotOut screenshotOutput
	if err := json.Unmarshal(shotRes.Output, &shotOut); err != nil {
		t.Fatalf("decode screenshot output: %v", err)
	}
	if shotOut.Width != 16 || shotOut.Height != 12 || shotOut.URL != "https://example.com/app?p=1" || shotOut.ArtifactID == "" {
		t.Fatalf("unexpected screenshot output: %+v", shotOut)
	}
	part, err := vision.UnmarshalPart(shotRes.ImageRefs[0])
	if err != nil || part.ArtifactID != shotOut.ArtifactID || part.MIME != "image/png" {
		t.Fatalf("ImageRef part = (%+v, %v)", part, err)
	}

	_, clickPrecheckErr := regByName[ToolNameClick].Adapter(t.Context(), &toolbroker.ToolRequest{
		SessionID: "sess-a",
		Arguments: json.RawMessage(`{"selector":"#missing","expected_url":"https://example.com/app?p=1"}`),
	}, approval.Constraints{})
	var np *toolbroker.NotPerformedError
	if !errors.As(clickPrecheckErr, &np) || np.Code != string(ErrorCodeNotFound) {
		t.Fatalf("missing selector click err = %v, want NotPerformedError(%s)", clickPrecheckErr, ErrorCodeNotFound)
	}

	clickRes, err := regByName[ToolNameClick].Adapter(t.Context(), &toolbroker.ToolRequest{
		SessionID: "sess-a",
		Arguments: json.RawMessage(`{"selector":"#submit","expected_url":"https://example.com/app?p=1"}`),
	}, approval.Constraints{})
	if err != nil || clickRes.Class != toolbroker.ResultOK {
		t.Fatalf("click = (%+v, %v)", clickRes, err)
	}

	fillRes, err := regByName[ToolNameFill].Adapter(t.Context(), &toolbroker.ToolRequest{
		SessionID: "sess-a",
		Arguments: json.RawMessage(`{"selector":"#email","expected_url":"https://example.com/app?p=1","value":"a@example.com"}`),
	}, approval.Constraints{})
	if err != nil || fillRes.Class != toolbroker.ResultOK {
		t.Fatalf("fill = (%+v, %v)", fillRes, err)
	}

	if closed, prev := mod.sessions.closeSession(t.Context(), "sess-b", false); closed || prev != "" {
		t.Fatalf("agent session B must not close session A: closed=%v prev=%q", closed, prev)
	}
	if closed, prev := mod.sessions.closeSession(t.Context(), "sess-a", false); !closed || prev != "self" {
		t.Fatalf("agent session A close = (%v, %q), want (true, self)", closed, prev)
	}

	iso, err := mod.OpenIsolatedContext(t.Context(), &IsolatedSessionSpec{
		AllowedHosts: []string{"portal.example"},
		Cookies:      []cdp.Cookie{{Name: "sid", Value: "v1", Domain: "portal.example", Secure: true}},
	})
	if err != nil {
		t.Fatalf("OpenIsolatedContext: %v", err)
	}
	if err := iso.Close(); err != nil {
		t.Fatalf("iso.Close: %v", err)
	}
	launcher.mu.Lock()
	gotHosts := launcher.allowedHostsSeen[len(launcher.allowedHostsSeen)-1]
	gotCookies := len(launcher.cookiesSet)
	launcher.mu.Unlock()
	if len(gotHosts) != 1 || gotHosts[0] != "portal.example" || gotCookies != 1 {
		t.Fatalf("isolated context hosts=%v cookies=%d", gotHosts, gotCookies)
	}
}

func TestBrowserDownloadsValidAndDisallowedMIME(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	store, _ := installedTestStore(t, "2026-11-06", now)
	artifacts := openTestArtifactStore(t, "sess-a", "sess-dl")
	launcher := &fakeBrowserLauncher{
		downloadBody: []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\n"),
		downloadName: "invoice.pdf",
	}
	mod, err := New(&Deps{
		Config:           Default(),
		Store:            store,
		Artifacts:        artifacts,
		Launcher:         launcher,
		CapabilityActive: true,
		Now:              func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = mod.Close() }()

	navAdapter := mod.Tools()[0].Adapter
	res, err := navAdapter(t.Context(), &toolbroker.ToolRequest{
		SessionID: "sess-dl",
		Arguments: json.RawMessage(`{"url":"https://example.com/invoice.pdf"}`),
	}, approval.Constraints{})
	if err != nil || res.Class != toolbroker.ResultOK {
		t.Fatalf("PDF download navigate = (%+v, %v)", res, err)
	}
	var out pageOutput
	if err := json.Unmarshal(res.Output, &out); err != nil {
		t.Fatalf("decode pageOutput: %v", err)
	}
	if len(out.Downloads) != 1 || out.Downloads[0].MediaType != "application/pdf" || out.Downloads[0].Filename != "invoice.pdf" {
		t.Fatalf("downloads = %+v", out.Downloads)
	}

	launcher.mu.Lock()
	launcher.downloadBody = []byte("#!/bin/sh\nrm -rf /\n")
	launcher.downloadName = "bad.sh"
	launcher.mu.Unlock()
	deniedRes, err := navAdapter(t.Context(), &toolbroker.ToolRequest{
		SessionID: "sess-dl",
		Arguments: json.RawMessage(`{"url":"https://example.com/bad.sh"}`),
	}, approval.Constraints{})
	if err != nil || deniedRes.Class != toolbroker.ResultPolicyDenied {
		t.Fatalf("disallowed MIME download = (%+v, %v), want policy_denied", deniedRes, err)
	}
}

func TestBrowserQueueSaturationAndOperationPreviewRemove(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	store, _ := installedTestStore(t, "2026-11-06", now)
	blockCh := make(chan struct{})
	startedCh := make(chan struct{}, 1)
	launcher := &fakeBrowserLauncher{
		blockNavigate:   blockCh,
		navigateStarted: startedCh,
	}
	cfg := Default()
	cfg.QueueCapacity = 1
	mod, err := New(&Deps{
		Config:           cfg,
		Store:            store,
		Launcher:         launcher,
		CapabilityActive: true,
		Now:              func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = mod.Close() }()

	navAdapter := mod.Tools()[0].Adapter
	var done1 atomic.Bool
	go func() {
		_, _ = navAdapter(t.Context(), &toolbroker.ToolRequest{
			SessionID: "s1",
			Arguments: json.RawMessage(`{"url":"https://example.com/1"}`),
		}, approval.Constraints{})
		done1.Store(true)
	}()
	<-startedCh

	queuedCh := make(chan struct{}, 2)
	mod.sessions.onEnqueued = func() {
		select {
		case queuedCh <- struct{}{}:
		default:
		}
	}

	waiterCtx, waiterCancel := context.WithCancel(t.Context())
	waiterDone := make(chan toolbroker.ToolResult, 1)
	go func() {
		r, _ := navAdapter(waiterCtx, &toolbroker.ToolRequest{
			SessionID: "s2",
			Arguments: json.RawMessage(`{"url":"https://example.com/2"}`),
		}, approval.Constraints{})
		waiterDone <- r
	}()
	<-queuedCh

	overflowRes, err := navAdapter(t.Context(), &toolbroker.ToolRequest{
		SessionID: "s3",
		Arguments: json.RawMessage(`{"url":"https://example.com/3"}`),
	}, approval.Constraints{})
	if err != nil || overflowRes.ErrorCode != string(ErrorCodeResourceExhausted) {
		t.Fatalf("overflow = (%+v, %v), want %s", overflowRes, err, ErrorCodeResourceExhausted)
	}
	waiterCancel()
	<-waiterDone
	close(blockCh)

	ops := mod.Operations()
	preview, err := ops.previewRemove(t.Context(), &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceCLI},
		Input:  json.RawMessage(`{}`),
	})
	if err != nil || preview.Empty || preview.Digest == "" {
		t.Fatalf("previewRemove = (%+v, %v)", preview, err)
	}
	if _, err := ops.remove(t.Context(), &operation.Call{
		Caller:        operation.Caller{Surface: operation.SurfaceCLI},
		Input:         json.RawMessage(`{}`),
		PreviewDigest: "0000000000000000000000000000000000000000000000000000000000000000",
	}); !fault.HasCode(err, operation.ErrorCodePreviewStale) {
		t.Fatalf("stale preview digest err = %v, want %s", err, operation.ErrorCodePreviewStale)
	}
	if _, err := ops.remove(t.Context(), &operation.Call{
		Caller:        operation.Caller{Surface: operation.SurfaceCLI},
		Input:         json.RawMessage(`{}`),
		PreviewDigest: preview.Digest,
	}); err != nil {
		t.Fatalf("remove with matching digest: %v", err)
	}
	if findings := mod.checkHealthFindings(t.Context()); len(findings) != 1 || findings[0].Status != health.StatusDegraded || findings[0].Code != FindingRuntimeUnverified {
		t.Fatalf("health after remove = %+v, want degraded %s", findings, FindingRuntimeUnverified)
	}
	_ = done1.Load()
}

func TestBrowserToolBrokerClassificationAndExactDisplay(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	store, _ := installedTestStore(t, "2026-11-06", now)
	artifacts := openTestArtifactStore(t, "sess-broker")
	launcher := &fakeBrowserLauncher{pngPayload: makeValidPNG(t, 4, 4)}
	mod, err := New(&Deps{
		Config:           Default(),
		Store:            store,
		Artifacts:        artifacts,
		Launcher:         launcher,
		CapabilityActive: true,
		Now:              func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = mod.Close() }()

	journalDB := sqlitetest.OpenMigrated(t, turnstore.Schema(), effect.Schema())
	if err := turnstore.NewSessionService(journalDB).Create(t.Context(), &turn.Session{
		ID:        "sess-broker",
		OwnerID:   "owner-1",
		CreatedAt: now,
		UpdatedAt: now,
		Metadata:  json.RawMessage(`{}`),
	}); err != nil {
		t.Fatalf("create journal session: %v", err)
	}
	journal, err := effect.NewJournal(journalDB, effect.Options{Turns: turnstore.NewTurnStore(journalDB)})
	if err != nil {
		t.Fatalf("NewJournal: %v", err)
	}
	executor, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	broker, err := toolbroker.New(&toolbroker.Options{
		HostCapabilities: capabilitytest.Host(t),
		Effects:          executor,
		ApprovalDecider: func(_ context.Context, _ *toolbroker.ApprovalPrompt) (bool, error) {
			return true, nil
		},
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	if err := broker.RegisterProvider(mod); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	navReq := &toolbroker.ToolRequest{
		RequestID:      "req-nav",
		TurnID:         "turn-1",
		SessionID:      "sess-broker",
		PrincipalID:    "owner-1",
		ToolName:       ToolNameNavigate,
		ToolVersion:    tools.Version,
		Arguments:      json.RawMessage(`{"url":"https://example.com/form"}`),
		Capabilities:   []string{CapabilityName},
		Trust:          approval.TrustOwnerInput,
		IdempotencyKey: "idem-nav",
		EventSequence:  1,
	}
	if res, err := broker.Execute(t.Context(), navReq); err != nil || res.Class != toolbroker.ResultOK {
		t.Fatalf("navigate via broker = (%+v, %v), want ok", res, err)
	}

	missingClickReq := &toolbroker.ToolRequest{
		RequestID:      "req-click-missing",
		TurnID:         "turn-1",
		SessionID:      "sess-broker",
		PrincipalID:    "owner-1",
		ToolName:       ToolNameClick,
		ToolVersion:    tools.Version,
		Arguments:      json.RawMessage(`{"selector":"#missing","expected_url":"https://example.com/form"}`),
		Capabilities:   []string{CapabilityName},
		Trust:          approval.TrustOwnerInput,
		IdempotencyKey: "idem-click-missing",
		EventSequence:  2,
	}
	if _, err := broker.Execute(t.Context(), missingClickReq); !fault.HasCode(err, toolbroker.ResultInvalidArgument) {
		t.Fatalf("missing selector via broker err = %v, want %s", err, toolbroker.ResultInvalidArgument)
	}

	mismatchClickReq := &toolbroker.ToolRequest{
		RequestID:      "req-click-mismatch",
		TurnID:         "turn-1",
		SessionID:      "sess-broker",
		PrincipalID:    "owner-1",
		ToolName:       ToolNameClick,
		ToolVersion:    tools.Version,
		Arguments:      json.RawMessage(`{"selector":"#ok","expected_url":"https://example.com/other"}`),
		Capabilities:   []string{CapabilityName},
		Trust:          approval.TrustOwnerInput,
		IdempotencyKey: "idem-click-mismatch",
		EventSequence:  3,
	}
	if _, err := broker.Execute(t.Context(), mismatchClickReq); !fault.HasCode(err, toolbroker.ResultInvalidArgument) {
		t.Fatalf("url mismatch via broker err = %v, want %s", err, toolbroker.ResultInvalidArgument)
	}

	invalidCases := []struct {
		name string
		tool string
		args string
	}{
		{"fill missing value", ToolNameFill, `{"selector":"#name","expected_url":"https://example.com/form"}`},
		{"fill null value", ToolNameFill, `{"selector":"#name","expected_url":"https://example.com/form","value":null}`},
		{"screenshot empty selector", ToolNameScreenshot, `{"selector":""}`},
		{"screenshot null root", ToolNameScreenshot, `null`},
		{"navigate malformed trailing", ToolNameNavigate, `{"url":"https://example.com/form"} {`},
	}
	for i, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			_, execErr := broker.Execute(t.Context(), &toolbroker.ToolRequest{
				RequestID:      "req-bad-" + strconv.Itoa(i),
				TurnID:         "turn-1",
				SessionID:      "sess-broker",
				PrincipalID:    "owner-1",
				ToolName:       tc.tool,
				ToolVersion:    tools.Version,
				Arguments:      json.RawMessage(tc.args),
				Capabilities:   []string{CapabilityName},
				Trust:          approval.TrustOwnerInput,
				IdempotencyKey: "idem-bad-" + strconv.Itoa(i),
				EventSequence:  uint64(10 + i),
			})
			if !fault.HasCode(execErr, toolbroker.ResultInvalidArgument) {
				t.Fatalf("%s err = %v, want %s", tc.name, execErr, toolbroker.ResultInvalidArgument)
			}
		})
	}

	oversizeValue := strings.Repeat("a", 5000)
	oversizeArgs, err := json.Marshal(fillInput{
		Selector:    "#bio",
		ExpectedURL: "https://example.com/form",
		Value:       oversizeValue,
	})
	if err != nil {
		t.Fatalf("marshal oversize fill args: %v", err)
	}
	if _, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "req-fill-oversize",
		TurnID:         "turn-1",
		SessionID:      "sess-broker",
		PrincipalID:    "owner-1",
		ToolName:       ToolNameFill,
		ToolVersion:    tools.Version,
		Arguments:      oversizeArgs,
		Capabilities:   []string{CapabilityName},
		Trust:          approval.TrustOwnerInput,
		IdempotencyKey: "idem-fill-oversize",
		EventSequence:  20,
	}); !fault.HasCode(err, toolbroker.ResultApprovalDisplayTooLarge) {
		t.Fatalf("oversize exact display err = %v, want %s", err, toolbroker.ResultApprovalDisplayTooLarge)
	}
}

func TestBrowserCloseCancelsActiveWithoutBlockingBehindWaiter(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	store, _ := installedTestStore(t, "2026-11-06", now)
	blockCh := make(chan struct{})
	startedCh := make(chan struct{}, 2)
	launcher := &fakeBrowserLauncher{
		blockNavigate:   blockCh,
		navigateStarted: startedCh,
	}
	mod, err := New(&Deps{
		Config:           Default(),
		Store:            store,
		Launcher:         launcher,
		CapabilityActive: true,
		Now:              func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = mod.Close() }()

	queuedCh := make(chan struct{}, 1)
	mod.sessions.onEnqueued = func() {
		select {
		case queuedCh <- struct{}{}:
		default:
		}
	}

	navAdapter := mod.Tools()[0].Adapter
	s1Done := make(chan toolbroker.ToolResult, 1)
	go func() {
		res, _ := navAdapter(t.Context(), &toolbroker.ToolRequest{
			SessionID: "s1",
			Arguments: json.RawMessage(`{"url":"https://example.com/1"}`),
		}, approval.Constraints{})
		s1Done <- res
	}()
	<-startedCh

	s2Done := make(chan toolbroker.ToolResult, 1)
	go func() {
		res, _ := navAdapter(t.Context(), &toolbroker.ToolRequest{
			SessionID: "s2",
			Arguments: json.RawMessage(`{"url":"https://example.com/2"}`),
		}, approval.Constraints{})
		s2Done <- res
	}()
	<-queuedCh

	closeCtx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	closeRes, err := mod.Operations().closeSession(closeCtx, &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceAgent, SessionID: "s1"},
		Input:  json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("closeSession: %v", err)
	}
	var closedOut struct {
		Closed          bool   `json:"closed"`
		PreviousSession string `json:"previous_session"`
	}
	if err := json.Unmarshal(closeRes.Data, &closedOut); err != nil {
		t.Fatalf("unmarshal close: %v", err)
	}
	if !closedOut.Closed || closedOut.PreviousSession != "self" {
		t.Fatalf("closeOut = %+v, want closed=true previous_session=self", closedOut)
	}
	<-s1Done
	close(blockCh)
	s2Res := <-s2Done
	if s2Res.Class != toolbroker.ResultOK {
		t.Fatalf("queued waiter s2 result = %+v, want ok", s2Res)
	}
}

func TestBrowserDirectDownloadWaitsForCompletionAndPreservesRedirectURL(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	store, _ := installedTestStore(t, "2026-11-06", now)
	artifacts := openTestArtifactStore(t, "sess-direct")
	launcher := &fakeBrowserLauncher{
		downloadBody:        []byte("%PDF-1.7\n1 0 obj\n<<>>\nendobj\n"),
		downloadName:        "statement.pdf",
		directDownload:      true,
		redirectDownloadURL: "https://cdn.example.com/files/statement.pdf",
	}
	mod, err := New(&Deps{
		Config:           Default(),
		Store:            store,
		Artifacts:        artifacts,
		Launcher:         launcher,
		CapabilityActive: true,
		Now:              func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = mod.Close() }()

	res, err := mod.Tools()[0].Adapter(t.Context(), &toolbroker.ToolRequest{
		SessionID: "sess-direct",
		Arguments: json.RawMessage(`{"url":"https://example.com/download"}`),
	}, approval.Constraints{})
	if err != nil || res.Class != toolbroker.ResultOK {
		t.Fatalf("direct download navigate = (%+v, %v), want ok", res, err)
	}
	var out pageOutput
	if err := json.Unmarshal(res.Output, &out); err != nil {
		t.Fatalf("unmarshal output: %v", err)
	}
	if out.URL != "https://cdn.example.com/files/statement.pdf" {
		t.Fatalf("direct download url = %q, want redirected download URL", out.URL)
	}
	if len(out.Downloads) != 1 || out.Downloads[0].MediaType != "application/pdf" || out.Downloads[0].Filename != "statement.pdf" {
		t.Fatalf("direct downloads = %+v, want 1 pdf statement.pdf", out.Downloads)
	}
}

func TestBrowserRejectsTamperedOrExternallyRemovedRuntime(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	store, _ := installedTestStore(t, "2026-11-06", now)
	launcher := &fakeBrowserLauncher{pngPayload: makeValidPNG(t, 4, 4)}
	mod, err := New(&Deps{
		Config:           Default(),
		Store:            store,
		Launcher:         launcher,
		CapabilityActive: true,
		Now:              func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = mod.Close() }()

	navAdapter := mod.Tools()[0].Adapter
	if res, err := navAdapter(t.Context(), &toolbroker.ToolRequest{
		SessionID: "s1",
		Arguments: json.RawMessage(`{"url":"https://example.com/1"}`),
	}, approval.Constraints{}); err != nil || res.Class != toolbroker.ResultOK {
		t.Fatalf("initial navigate = (%+v, %v), want ok", res, err)
	}
	if _, err := store.Remove(t.Context(), dist.DefaultRuntimeID); err != nil {
		t.Fatalf("external store.Remove: %v", err)
	}
	res, err := navAdapter(t.Context(), &toolbroker.ToolRequest{
		SessionID: "s1",
		Arguments: json.RawMessage(`{"url":"https://example.com/2"}`),
	}, approval.Constraints{})
	if err != nil || res.Class != toolbroker.ResultCapabilityUnavailable {
		t.Fatalf("navigate after external removal = (%+v, %v), want capability_unavailable", res, err)
	}
	if findings := mod.checkHealthFindings(t.Context()); len(findings) != 1 || findings[0].Status != health.StatusDegraded {
		t.Fatalf("health after external removal = %+v, want degraded", findings)
	}
}
