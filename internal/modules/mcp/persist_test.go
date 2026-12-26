package mcp

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

func TestFileTokenStoreRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tokens.json")
	store, err := NewFileTokenStore(path)
	if err != nil {
		t.Fatalf("NewFileTokenStore(): %v", err)
	}
	if _, found, err := store.Load(); err != nil || found {
		t.Fatalf("Load() = %v, %v, want missing", found, err)
	}
	record := TokenRecord{
		AccessToken: "access-1", RefreshToken: "refresh-1",
		TokenType: "Bearer", Expiry: time.Now().Add(time.Hour).UTC().Truncate(time.Second),
	}
	if err := store.Store(&record); err != nil {
		t.Fatalf("Store(): %v", err)
	}
	loaded, found, err := store.Load()
	if err != nil || !found {
		t.Fatalf("Load() = %+v, %v, %v", loaded, found, err)
	}
	if !tokenRecordsEqual(&loaded, &record) {
		t.Errorf("loaded = %+v, want %+v", loaded, record)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat(): %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %o, want 600", info.Mode().Perm())
	}
}

func TestFileTokenStoreCorruptFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tokens.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
	store, err := NewFileTokenStore(path)
	if err != nil {
		t.Fatalf("NewFileTokenStore(): %v", err)
	}
	if _, _, err := store.Load(); err == nil {
		t.Fatal("corrupt store accepted")
	} else if _, ok := fault.CodeOf[ErrorCode](err); !ok {
		t.Errorf("uncoded error: %v", err)
	}
}

func TestSQLiteTrustRegistryPersistsApprovals(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "mcp.db")
	migrations, err := sqlite.History(Schema())
	if err != nil {
		t.Fatalf("sqlite.History: %v", err)
	}
	firstDB, err := sqlite.OpenAndMigrate(ctx, dbPath, sqlite.Options{}, migrations)
	if err != nil {
		t.Fatalf("OpenAndMigrate(first): %v", err)
	}
	first, err := NewSQLiteTrustRegistry(firstDB)
	if err != nil {
		t.Fatalf("NewSQLiteTrustRegistry(): %v", err)
	}
	if err := first.ApproveConfig(ctx, "srv", "config-1"); err != nil {
		t.Fatalf("ApproveConfig(): %v", err)
	}
	if err := first.SaveSessionTrust(ctx, "srv", "digest-1", []string{"tools"}, []string{"echo"}); err != nil {
		t.Fatalf("SaveSessionTrust(): %v", err)
	}
	if trusted, err := first.IsTrusted(ctx, "srv", "digest-1"); err != nil || trusted {
		t.Fatalf("unapproved trust accepted: %v, %v", trusted, err)
	}
	if err := first.Approve(ctx, "srv", "digest-1"); err != nil {
		t.Fatalf("Approve(): %v", err)
	}
	if err := firstDB.Close(); err != nil {
		t.Fatalf("close first db: %v", err)
	}

	secondDB, err := sqlite.OpenAndMigrate(ctx, dbPath, sqlite.Options{}, migrations)
	if err != nil {
		t.Fatalf("OpenAndMigrate(second): %v", err)
	}
	t.Cleanup(func() { _ = secondDB.Close() })
	second, err := NewSQLiteTrustRegistry(secondDB)
	if err != nil {
		t.Fatalf("NewSQLiteTrustRegistry(): %v", err)
	}
	if trusted, err := second.IsTrusted(ctx, "srv", "digest-1"); err != nil || !trusted {
		t.Errorf("approval lost across restart: %v, %v", trusted, err)
	}
	if trusted, err := second.IsConfigTrusted(ctx, "srv", "config-1"); err != nil || !trusted {
		t.Errorf("config approval lost across restart: %v, %v", trusted, err)
	}
	record, err := second.GetTrust(ctx, "srv")
	if err != nil {
		t.Fatalf("GetTrust(): %v", err)
	}
	if len(record.Tools) != 1 || record.Tools[0] != "echo" {
		t.Errorf("record = %+v", record)
	}
	if err := second.ApproveConfig(ctx, "srv", "config-1"); err != nil {
		t.Fatalf("ApproveConfig(same): %v", err)
	}
	if err := second.SaveSessionTrust(ctx, "srv", "digest-2", nil, nil); err != nil {
		t.Fatalf("SaveSessionTrust(): %v", err)
	}
	if trusted, err := second.IsTrusted(ctx, "srv", "digest-1"); err != nil || trusted {
		t.Errorf("stale digest still trusted after change: %v, %v", trusted, err)
	}
}

func TestSQLiteTrustRegistryAcrossInstancesSeesLatestWrites(t *testing.T) {
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, Schema())
	daemon, err := NewSQLiteTrustRegistry(db)
	if err != nil {
		t.Fatalf("NewSQLiteTrustRegistry(daemon): %v", err)
	}
	cli, err := NewSQLiteTrustRegistry(db)
	if err != nil {
		t.Fatalf("NewSQLiteTrustRegistry(cli): %v", err)
	}
	if trusted, err := daemon.IsConfigTrusted(ctx, "srv", "cfg"); err != nil || trusted {
		t.Fatalf("empty registry trusted: %v, %v", trusted, err)
	}
	if err := cli.ApproveConfig(ctx, "srv", "cfg"); err != nil {
		t.Fatalf("ApproveConfig(): %v", err)
	}
	if trusted, err := daemon.IsConfigTrusted(ctx, "srv", "cfg"); err != nil || !trusted {
		t.Fatalf("approval written by another instance not seen: %v, %v", trusted, err)
	}
	if err := daemon.SaveSessionTrust(ctx, "srv", "tools", nil, nil); err != nil {
		t.Fatalf("SaveSessionTrust(): %v", err)
	}
	if trusted, err := cli.IsConfigTrusted(ctx, "srv", "cfg"); err != nil || !trusted {
		t.Fatalf("daemon write dropped the config approval: %v, %v", trusted, err)
	}
}

func TestSQLiteTrustRegistryRejectsNilDB(t *testing.T) {
	if _, err := NewSQLiteTrustRegistry(nil); !fault.HasCode(err, ErrConfigInvalid) {
		t.Fatalf("NewSQLiteTrustRegistry(nil) = %v, want %s", err, ErrConfigInvalid)
	}
}
