package app

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

func TestSecretsShredLegacyHostOnlyAndPreviewWithCodeFlow(t *testing.T) {
	cat := secretsCatalog()
	var desc *operation.Descriptor
	for i := range cat.Descriptors {
		if cat.Descriptors[i].ID == "secrets.shred-legacy" {
			desc = &cat.Descriptors[i]
			break
		}
	}
	if desc == nil {
		t.Fatal("secrets.shred-legacy descriptor missing from secretsCatalog")
	}
	if desc.Exposure != operation.ExposureHost {
		t.Fatalf("Exposure = %s, want host", desc.Exposure)
	}
	if desc.Risk != operation.RiskDestructive || !desc.Preview || desc.OwnerConfirmation() != operation.ConfirmPreviewWithCode {
		t.Fatalf("unexpected risk/preview/confirmation: risk=%s preview=%v confirm=%s", desc.Risk, desc.Preview, desc.OwnerConfirmation())
	}
	if !desc.Projects(operation.SurfaceCLI) || desc.Projects(operation.SurfaceAgent) || desc.Projects(operation.SurfaceChat) || desc.GeneratesTool() {
		t.Fatalf("secrets.shred-legacy must project ONLY to CLI and never generate an agent tool")
	}

	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "aura.db")
	db, err := dbsqlite.Open(t.Context(), dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := dbsqlite.Migrate(t.Context(), db, Migrations()); err != nil {
		t.Fatalf("migrate db: %v", err)
	}

	secretFile := filepath.Join(tmpDir, "legacy-api-key")
	if err := os.WriteFile(secretFile, []byte("sk-legacy-shred-test\n"), 0o600); err != nil {
		t.Fatalf("write secret file: %v", err)
	}
	yamlPath := filepath.Join(tmpDir, "aura.yaml")
	if err := os.WriteFile(yamlPath, []byte("version: 1\nsmarthome:\n  token_ref: file://"+secretFile+"\n"), 0o600); err != nil {
		t.Fatalf("write aura.yaml: %v", err)
	}

	confirmer, err := operation.NewConfirmer(tmpDir)
	if err != nil {
		t.Fatalf("NewConfirmer: %v", err)
	}
	effects, err := newChannelEffects(db, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("newChannelEffects: %v", err)
	}
	broker, err := toolbroker.New(&toolbroker.Options{Effects: effects})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	cfg := appconfig.Default()
	reg, err := operation.NewRegistry(
		[]operation.Catalog{cat},
		secretsBindings(&cfg, yamlPath, db),
		&operation.Deps{DB: db, Effects: effects, Tools: broker, Confirmer: confirmer},
	)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	if err := broker.RegisterProvider(reg); err != nil {
		t.Fatalf("broker.RegisterProvider: %v", err)
	}
	if defs := broker.Definitions(); len(defs) != 0 {
		t.Fatalf("host-only secrets catalog must never register ToolBroker tools, got %+v", defs)
	}

	inputJSON, err := json.Marshal(struct {
		Path string `json:"path"`
	}{Path: secretFile})
	if err != nil {
		t.Fatalf("marshal input: %v", err)
	}
	cliCall := &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceCLI},
		Input:  inputJSON,
	}

	if _, err := reg.Preview(t.Context(), "secrets.shred-legacy", cliCall); !fault.HasCode(err, configcontrol.ErrorCodeLegacySecretStillReferenced) {
		t.Fatalf("Preview while referenced in aura.yaml = %v, want %s", err, configcontrol.ErrorCodeLegacySecretStillReferenced)
	}

	if err := os.WriteFile(yamlPath, []byte("version: 1\nsmarthome:\n  token_ref: vault://smarthome_token\n"), 0o600); err != nil {
		t.Fatalf("update aura.yaml: %v", err)
	}

	preview, err := reg.Preview(t.Context(), "secrets.shred-legacy", cliCall)
	if err != nil {
		t.Fatalf("Preview after removing ref: %v", err)
	}
	if preview.Code == "" || preview.Digest == "" {
		t.Fatalf("preview missing confirmation code or digest: %+v", preview)
	}

	agentCall := &operation.Call{
		Caller:        operation.Caller{Surface: operation.SurfaceAgent},
		Input:         inputJSON,
		PreviewDigest: preview.Digest,
		Confirmation:  preview.Code,
	}
	if _, err := reg.Invoke(t.Context(), "secrets.shred-legacy", agentCall); err == nil {
		t.Fatal("Invoke on SurfaceAgent succeeded, must be denied")
	}

	badCodeCall := &operation.Call{
		Caller:        operation.Caller{Surface: operation.SurfaceCLI},
		Input:         inputJSON,
		PreviewDigest: preview.Digest,
		Confirmation:  "ZZZZ-ZZZZ",
	}
	if _, err := reg.Invoke(t.Context(), "secrets.shred-legacy", badCodeCall); !fault.HasCode(err, operation.ErrorCodeConfirmation) {
		t.Fatalf("Invoke with bad confirmation code = %v, want %s", err, operation.ErrorCodeConfirmation)
	}
	if _, statErr := os.Lstat(secretFile); statErr != nil {
		t.Fatalf("file must not be deleted on bad confirmation code: %v", statErr)
	}

	goodCall := &operation.Call{
		Caller:        operation.Caller{Surface: operation.SurfaceCLI},
		Input:         inputJSON,
		PreviewDigest: preview.Digest,
		Confirmation:  preview.Code,
	}
	res, err := reg.Invoke(t.Context(), "secrets.shred-legacy", goodCall)
	if err != nil {
		t.Fatalf("Invoke with valid confirmation code: %v", err)
	}
	var out appconfig.LegacyShredResult
	if err := json.Unmarshal(res.Data, &out); err != nil {
		t.Fatalf("unmarshal shred output: %v", err)
	}
	if out.Count != 1 || len(out.Shredded) != 1 {
		t.Fatalf("shred output = %+v, want count=1", out)
	}
	if _, statErr := os.Lstat(secretFile); !os.IsNotExist(statErr) {
		t.Fatalf("secret file still exists after shred: %v", statErr)
	}
}
