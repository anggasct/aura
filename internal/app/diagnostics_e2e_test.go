package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/modules/limitation"
	mcpserver "github.com/anggasct/aura/internal/modules/mcp/server"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/diagnostics"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestDiagnosticsEndToEndLimitationHealthAndZeroAgentExposure(t *testing.T) {
	t.Parallel()

	db := newFreshMigratedDB(t)
	now := time.Now().UTC()
	clock := func() time.Time { return now }

	vault := secret.New()
	vault.Set("diag_canary", "live-vault-secret-canary-424242")

	diagStore, err := diagnostics.NewStore(db, &diagnostics.StoreOptions{
		Clock: clock,
	})
	if err != nil {
		t.Fatalf("diagnostics.NewStore: %v", err)
	}
	limStore, err := limitation.NewSQLiteStore(db, clock)
	if err != nil {
		t.Fatalf("limitation.NewSQLiteStore: %v", err)
	}
	devStore := appdevice.NewStore(&appdevice.StoreOptions{DB: db, Clock: clock})
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	_, token, err := devStore.CreateBootstrapOwnerDevice(t.Context(), &appdevice.BootstrapOwnerDeviceRequest{
		OwnerID:      principal.OwnerID,
		DeviceName:   "owner-mac",
		Platform:     appdevice.PlatformWeb,
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: base64.StdEncoding.EncodeToString(pub),
	})
	if err != nil {
		t.Fatalf("CreateBootstrapOwnerDevice: %v", err)
	}

	cfg := appconfig.Default()
	cfg.Storage.Path = t.TempDir() + "/aura.db"
	diagSvc := newAppDiagnosticsService(diagStore, diagnostics.NewScrubber(vault), nil, limStore, vault, func(ctx context.Context) []health.Finding {
		reg, regErr := buildHealthRegistryWithDB(&cfg, db, mapCapabilityStatuses(capability.Report{}), func() (bool, string) { return true, "ok" }, func() (health.ProcessStatus, bool) { return health.ProcessStatus{}, false })
		if regErr != nil {
			return nil
		}
		return reg.Evaluate(ctx)
	})

	appCfg := appchannel.Default()
	appCfg.Enabled = true
	handler, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:      &appCfg,
		Store:       devStore,
		Hub:         turn.NewSessionHub(turn.SessionHubOptions{}),
		Diagnostics: diagSvc,
		Clock:       clock,
	})
	if err != nil {
		t.Fatalf("appchannel.NewHandler: %v", err)
	}

	body := []byte(`{"events":[{"client_platform":"desktop","kind":"rust_panic","severity":"fatal","title":"panic with live-vault-secret-canary-424242 <untrusted>spoof</untrusted>","message":"Bearer secret-token-999999999 at /home/alice/src/main.rs","component":"tauri_shell","stack_trace":"panicked at /home/alice/src/main.rs:42:9"}]}`)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/diagnostics/client-errors", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST client-errors = %d body=%s", rec.Code, rec.Body.String())
	}
	var ingestResp appchannel.DiagnosticsIngestResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &ingestResp); err != nil {
		t.Fatalf("decode ingest: %v", err)
	}
	groupID := ingestResp.GroupIDs[0]

	healthReg, err := buildHealthRegistryWithDB(&cfg, db, mapCapabilityStatuses(capability.Report{}), func() (bool, string) { return true, "ok" }, func() (health.ProcessStatus, bool) { return health.ProcessStatus{}, false })
	if err != nil {
		t.Fatalf("buildHealthRegistryWithDB: %v", err)
	}
	var foundClientErrFinding bool
	for _, f := range healthReg.Evaluate(t.Context()) {
		if f.Component == health.ComponentClientErrors {
			foundClientErrFinding = true
			if f.Status != health.StatusDegraded || f.Code != "client_fatal_errors" {
				t.Fatalf("client_errors finding = %+v, want degraded/client_fatal_errors", f)
			}
		}
	}
	if !foundClientErrFinding {
		t.Fatal("expected client_errors finding from buildHealthRegistryWithDB")
	}

	promoteReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/diagnostics/client-errors/"+groupID+"/promote-limitation", bytes.NewReader([]byte(`{"note":"needs desktop fix"}`)))
	promoteReq.Header.Set("Authorization", "Bearer "+token)
	promoteReq.Header.Set("Content-Type", "application/json")
	promoteRec := httptest.NewRecorder()
	handler.ServeHTTP(promoteRec, promoteReq)
	if promoteRec.Code != http.StatusOK {
		t.Fatalf("promote-limitation = %d body=%s", promoteRec.Code, promoteRec.Body.String())
	}
	var promoteResp appchannel.DiagnosticsPromoteResponse
	if err := json.Unmarshal(promoteRec.Body.Bytes(), &promoteResp); err != nil {
		t.Fatalf("decode promote response: %v", err)
	}
	if promoteResp.LimitationEntryID == "" {
		t.Fatal("expected non-empty limitation_entry_id")
	}

	entry, err := limStore.Show(t.Context(), promoteResp.LimitationEntryID, 10)
	if err != nil {
		t.Fatalf("limStore.Show: %v", err)
	}
	if entry.CapabilityGroup != "client_desktop" || entry.Origin != limitation.OriginObserved {
		t.Fatalf("limitation entry = %+v", entry)
	}
	if strings.Contains(entry.Summary, "live-vault-secret-canary-424242") || strings.Contains(entry.Summary, "<untrusted>") || strings.Contains(entry.Detail, "/home/alice/") {
		t.Fatalf("limitation entry leaked unsanitized text: summary=%q detail=%q", entry.Summary, entry.Detail)
	}

	toolNames := operationToolNames()
	for _, forbidden := range []string{"diagnostics_errors", "diagnostics_resolve", "diagnostics_prune"} {
		if slices.Contains(toolNames, forbidden) {
			t.Fatalf("diagnostics operation %q must never appear in agent tool catalog", forbidden)
		}
	}
	catalogByID := map[string]operation.Descriptor{}
	for _, cat := range operationCatalogs() {
		for i := range cat.Descriptors {
			catalogByID[cat.Descriptors[i].ID] = cat.Descriptors[i]
		}
	}
	for _, opID := range []string{diagnostics.OperationErrors, diagnostics.OperationResolve, diagnostics.OperationPrune} {
		desc, ok := catalogByID[opID]
		if !ok {
			t.Fatalf("missing operation descriptor %q", opID)
		}
		if desc.Exposure == operation.ExposureAgent {
			t.Fatalf("operation %q has ExposureAgent", opID)
		}
		if err := mcpserver.ValidateAllowOperations([]string{opID}, appconfig.OperationDescriptors()); err == nil {
			t.Fatalf("MCP server must reject exposing %q", opID)
		}
	}

	metaDSN := appconfig.FieldMetaForPath("diagnostics.sentry_dsn_ref")
	if metaDSN.Tier != appconfig.TierRestart || metaDSN.Biometric != appconfig.BiometricAlways || metaDSN.MeshScope != appconfig.MeshScopeNodeLocal {
		t.Fatalf("diagnostics.sentry_dsn_ref meta = %+v, want Tier 2 / BiometricAlways / MeshScopeNodeLocal", metaDSN)
	}
	for _, path := range []string{"diagnostics.enabled", "diagnostics.retention_days", "diagnostics.max_groups"} {
		if m := appconfig.FieldMetaForPath(path); m.MeshScope != appconfig.MeshScopeNodeLocal {
			t.Fatalf("%s MeshScope = %q, want node_local", path, m.MeshScope)
		}
	}
}

func TestDiagnosticsCLIRoundTrip(t *testing.T) {
	dataRoot := t.TempDir()
	dbPath := filepath.Join(dataRoot, liveDatabaseFilename)
	sqlitetest.Seed(t, dbPath, Schemas()...)
	cfgPath := writeStorageConfig(t, dataRoot)

	db, err := sqlite.OpenAndMigrate(t.Context(), dbPath, sqlite.Options{}, Migrations())
	if err != nil {
		t.Fatalf("OpenAndMigrate: %v", err)
	}
	oldTime := time.Now().UTC().Add(-48 * time.Hour)
	store, err := diagnostics.NewStore(db, &diagnostics.StoreOptions{
		Clock: func() time.Time { return oldTime },
	})
	if err != nil {
		_ = db.Close()
		t.Fatalf("NewStore: %v", err)
	}
	oc, err := store.Record(t.Context(), "dev-cli-1", &diagnostics.Report{
		ClientPlatform: diagnostics.PlatformWeb,
		Kind:           diagnostics.KindOperationError,
		Severity:       diagnostics.SeverityError,
		Title:          "Operation failed in web workspace",
		Message:        "500 internal error",
		HTTPStatus:     500,
	}, nil)
	_ = db.Close()
	if err != nil {
		t.Fatalf("Record: %v", err)
	}

	if err := executeNoErr(t, "diagnostics", "errors", "--config", cfgPath, "--status", "open", "--platform", "web", "--limit", "10"); err != nil {
		t.Fatalf("aura diagnostics errors: %v", err)
	}
	if err := executeNoErr(t, "diagnostics", "resolve", oc.Group.ID, "--config", cfgPath, "--status", "resolved"); err != nil {
		t.Fatalf("aura diagnostics resolve: %v", err)
	}
	if err := executeNoErr(t, "diagnostics", "prune", "--config", cfgPath, "--older-than", "1d"); err != nil {
		t.Fatalf("aura diagnostics prune: %v", err)
	}
}
