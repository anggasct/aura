package app

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/constitution"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/storage"
)

const operationEstateOpen = "estate.open"

func estateCatalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{Name: "estate", Summary: "Open the data left for trusted people"},
		Descriptors: []operation.Descriptor{{
			ID:          operationEstateOpen,
			Summary:     "Save the chosen data from a backup with the printed parts",
			Description: "Reads a copy of a backup, checks the parts the owner handed out and saves what was chosen for those people to a file. Nothing is changed or erased.",
			Exposure:    operation.ExposureHost,
			Risk:        operation.RiskRead,
			Commit:      operation.CommitNone,
			Params: []operation.Param{
				{Name: "backup", Kind: operation.KindString, Required: true, Summary: "backup folder to read"},
				{Name: "parts", Kind: operation.KindString, Required: true, Summary: "text file with one printed part per line"},
				{Name: "out", Kind: operation.KindString, Required: true, Summary: "new file to save the data in (.tar)"},
			},
			Output: operation.Output{
				Kind:   operation.OutputRecord,
				Fields: []operation.OutputField{{Name: "file"}, {Name: "bytes"}},
			},
		}},
	}
}

func estateBindings(cfg *appconfig.Config, logger *slog.Logger) []operation.Binding {
	return []operation.Binding{{ID: operationEstateOpen, Handle: func(ctx context.Context, call *operation.Call) (operation.Result, error) {
		var in struct {
			Backup string `json:"backup"`
			Parts  string `json:"parts"`
			Out    string `json:"out"`
		}
		if err := json.Unmarshal(call.Input, &in); err != nil {
			return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "invalid input")
		}
		if cfg == nil {
			return operation.Result{}, operation.NewError(operation.ErrorCodeFailed, "opening needs a configuration")
		}
		size, err := openEstateBackup(ctx, cfg, logger, in.Backup, in.Parts, in.Out)
		if err != nil {
			return operation.Result{}, fault.Wrap(operation.ErrorCodeFailed, err.Error(), err)
		}
		data, err := json.Marshal(map[string]any{"file": in.Out, "bytes": size})
		if err != nil {
			return operation.Result{}, operation.NewError(operation.ErrorCodeFailed, "failed to encode result")
		}
		return operation.Result{Data: data}, nil
	}}}
}

const maxEstatePartsFileBytes = 64 << 10

func readEstateParts(path string) ([]constitution.ShareEnvelope, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxEstatePartsFileBytes {
		return nil, fault.New(constitution.ErrorCodeInvalidArgument, "the parts file must be a small text file")
	}
	raw, err := os.ReadFile(path) //nolint:gosec // the person on the host names the file
	if err != nil {
		return nil, err
	}
	var texts []string
	for _, line := range strings.Split(string(raw), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			texts = append(texts, line)
		}
	}
	return parseEstateShares(texts)
}

// openEstateBackup works on a throwaway copy of the backup, so neither the
// backup nor the live data is touched. The files themselves are not part of a
// backup and are read from the data folder.
func openEstateBackup(ctx context.Context, cfg *appconfig.Config, logger *slog.Logger, backupDir, partsPath, outPath string) (size int64, err error) {
	shares, err := readEstateParts(partsPath)
	if err != nil {
		return 0, err
	}
	_, artifactRoot, _, err := storage.ResolvePaths(&cfg.Storage)
	if err != nil {
		return 0, err
	}
	work, err := os.MkdirTemp(filepath.Dir(outPath), "estate-open-*")
	if err != nil {
		return 0, err
	}
	defer func() { _ = os.RemoveAll(work) }()

	copyCfg := cfg.Storage
	copyCfg.Path = work
	copyCfg.BackupDirectory = filepath.Join(work, "backups")
	if _, err := storage.Restore(ctx, backupDir, artifactRoot, filepath.Join(work, storage.LiveDatabaseFilename), storage.RestoreOptions{Exact: true}); err != nil {
		return 0, err
	}
	db, err := storage.OpenAndMigrate(ctx, &copyCfg, Migrations())
	if err != nil {
		return 0, err
	}
	defer func() { _ = db.Close() }()

	archiveMod, err := buildArchiveModule(&archiveModuleWiring{
		cfg: cfg.Archive, dataRoot: work, artifactRoot: artifactRoot, db: db, now: time.Now, logger: logger,
	})
	if err != nil {
		return 0, err
	}
	mod, err := constitution.New(&constitution.ModuleDeps{
		Config: cfg.Constitution, DB: db, DataRoot: work, Logger: logger, Now: time.Now,
		EstateData: &appEstateData{db: db, archive: archiveMod.Service(), logger: logger, workDir: work},
	})
	if err != nil {
		return 0, err
	}

	out, err := os.OpenFile(outPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // the person on the host names the file
	if err != nil {
		return 0, err
	}
	defer func() {
		err = errors.Join(err, out.Close())
		if err != nil {
			_ = os.Remove(outPath)
		}
	}()
	if err := mod.Service().OpenEstateOffline(ctx, principal.OwnerID, shares, out); err != nil {
		return 0, err
	}
	info, err := out.Stat()
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}
