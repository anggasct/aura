package discord

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

func mustResumeStore(t *testing.T, instance string) (store *SQLiteResumeStore, corrupt func() error) {
	t.Helper()
	db := sqlitetest.OpenMigrated(t, Schema())
	s, err := NewSQLiteResumeStore(db, instance)
	if err != nil {
		t.Fatalf("NewSQLiteResumeStore(): %v", err)
	}
	return s, func() error {
		_, err := db.ExecContext(t.Context(),
			`UPDATE channel_resume SET updated_at = 'not-a-timestamp' WHERE source = 'discord' AND instance = ?`, instance)
		return err
	}
}

func TestChannelResumeStore_SaveLoadDelete(t *testing.T) {
	s, _ := mustResumeStore(t, "owner")
	ctx := t.Context()

	now := time.Date(2026, 9, 11, 12, 0, 0, 0, time.UTC)
	cursor := ResumeCursor{
		SessionID:    "session-one",
		Sequence:     42,
		ConfigDigest: "digest-one",
		UpdatedAt:    now,
	}
	if err := s.Save(ctx, &cursor); err != nil {
		t.Fatalf("Save(): %v", err)
	}

	got, found, err := s.Load(ctx)
	if err != nil {
		t.Fatalf("Load(): %v", err)
	}
	if !found {
		t.Fatalf("Load() found = false, want true")
	}
	if got.SessionID != "session-one" || got.Sequence != 42 || got.ConfigDigest != "digest-one" {
		t.Errorf("loaded resume mismatch: %+v", got)
	}
	if !got.UpdatedAt.Equal(now) {
		t.Errorf("updated_at = %v, want %v", got.UpdatedAt, now)
	}

	cursor.Sequence = 43
	cursor.ConfigDigest = "digest-two"
	if err := s.Save(ctx, &cursor); err != nil {
		t.Fatalf("Save() update: %v", err)
	}
	got, found, err = s.Load(ctx)
	if err != nil || !found {
		t.Fatalf("Load() after update: %v, found = %v", err, found)
	}
	if got.Sequence != 43 || got.ConfigDigest != "digest-two" {
		t.Errorf("updated resume mismatch: %+v", got)
	}

	if err := s.Delete(ctx); err != nil {
		t.Fatalf("Delete(): %v", err)
	}
	_, found, err = s.Load(ctx)
	if err != nil {
		t.Fatalf("Load() after delete: %v", err)
	}
	if found {
		t.Errorf("Load() found = true after delete, want false")
	}
}

func TestChannelResumeStore_SchemaPresent(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, Schema())
	var name string
	err := db.QueryRowContext(t.Context(),
		`SELECT name FROM sqlite_master WHERE type = 'table' AND name = 'channel_resume'`).Scan(&name)
	if err != nil {
		t.Fatalf("channel_resume table missing after migrate: %v", err)
	}
}

func TestChannelResumeStore_RejectsInvalid(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, Schema())
	if _, err := NewSQLiteResumeStore(nil, "owner"); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Errorf("NewSQLiteResumeStore(nil) = %v, want invalid_argument", err)
	}
	if _, err := NewSQLiteResumeStore(db, ""); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Errorf("NewSQLiteResumeStore(empty instance) = %v, want invalid_argument", err)
	}
	s, err := NewSQLiteResumeStore(db, "owner")
	if err != nil {
		t.Fatalf("NewSQLiteResumeStore(): %v", err)
	}
	ctx := t.Context()

	if err := s.Save(ctx, nil); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Errorf("Save(nil) = %v, want invalid_argument", err)
	}

	base := ResumeCursor{
		SessionID:    "session-one",
		Sequence:     1,
		ConfigDigest: "digest",
		UpdatedAt:    time.Now().UTC(),
	}
	cases := map[string]func(*ResumeCursor){
		"empty session": func(r *ResumeCursor) { r.SessionID = "" },
		"negative seq":  func(r *ResumeCursor) { r.Sequence = -1 },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			candidate := base
			mutate(&candidate)
			err := s.Save(ctx, &candidate)
			if !fault.HasCode(err, ErrorCodeInvalidArgument) {
				t.Errorf("Save() error = %v, want invalid_argument", err)
			}
		})
	}
}

func TestChannelResumeStore_RejectsCorruptTimestamp(t *testing.T) {
	s, corrupt := mustResumeStore(t, "owner")
	ctx := t.Context()

	cursor := ResumeCursor{
		SessionID:    "session-one",
		Sequence:     1,
		ConfigDigest: "digest",
		UpdatedAt:    time.Now().UTC(),
	}
	if err := s.Save(ctx, &cursor); err != nil {
		t.Fatalf("Save(): %v", err)
	}
	if err := corrupt(); err != nil {
		t.Fatalf("corrupt fixture: %v", err)
	}
	_, _, err := s.Load(ctx)
	if !fault.HasCode(err, ErrorCodeResumeInvalid) {
		t.Errorf("Load() error = %v, want channel_resume_invalid", err)
	}
}

func TestChannelResumeStore_ParticipatesInTransaction(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, Schema())
	s, err := NewSQLiteResumeStore(db, "owner")
	if err != nil {
		t.Fatalf("NewSQLiteResumeStore(): %v", err)
	}
	ctx := t.Context()
	rollbackErr := errors.New("rollback sentinel")

	err = sqlite.RunInTx(ctx, db, func(txCtx context.Context) error {
		if saveErr := s.Save(txCtx, &ResumeCursor{
			SessionID:    "tx-session",
			Sequence:     9,
			ConfigDigest: "tx-digest",
			UpdatedAt:    time.Now().UTC(),
		}); saveErr != nil {
			return saveErr
		}
		got, found, loadErr := s.Load(txCtx)
		if loadErr != nil {
			return loadErr
		}
		if !found || got.SessionID != "tx-session" {
			t.Errorf("Load inside tx = %+v, found=%v", got, found)
		}
		return rollbackErr
	})
	if !errors.Is(err, rollbackErr) {
		t.Fatalf("RunInTx() = %v, want rollback sentinel", err)
	}

	_, found, err := s.Load(ctx)
	if err != nil {
		t.Fatalf("Load after rollback: %v", err)
	}
	if found {
		t.Fatal("row saved inside rolled-back transaction remained visible")
	}
}

func TestNormalizeResumeGatewayURL(t *testing.T) {
	valid := []struct {
		raw  string
		want string
	}{
		{
			raw:  "wss://gateway.discord.gg",
			want: "wss://gateway.discord.gg/?v=10&encoding=json",
		},
		{
			raw:  "wss://GATEWAY-US-EAST1-D.DISCORD.GG:443/?v=9&encoding=etf",
			want: "wss://gateway-us-east1-d.discord.gg/?v=10&encoding=json",
		},
		{
			raw:  "wss://us-east1-d.gateway.discord.gg/",
			want: "wss://us-east1-d.gateway.discord.gg/?v=10&encoding=json",
		},
	}
	for _, tc := range valid {
		got, err := normalizeResumeGatewayURL(tc.raw)
		if err != nil {
			t.Errorf("normalizeResumeGatewayURL(%q) error = %v", tc.raw, err)
			continue
		}
		if got != tc.want {
			t.Errorf("normalizeResumeGatewayURL(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}

	invalid := []string{
		"",
		"ws://gateway.discord.gg",
		"https://gateway.discord.gg",
		"wss://evil-discord.gg",
		"wss://discord.gg.evil.com",
		"wss://status.discord.gg",
		"wss://cdn.discordapp.com",
		"wss://discord.com",
		"wss://localhost",
		"wss://127.0.0.1",
		"wss://[::1]",
		"wss://gateway.discord.gg:8443",
		"wss://gateway.discord.gg:",
		"wss://gateway.discord.gg:0443",
		"wss://gateway.discord.gg\\@evil.com",
		"wss://user@gateway.discord.gg",
		"wss://gateway.discord.gg/evil",
		"wss://gateway.discord.gg/#frag",
		"wss://gateway.discord.gg\r\n",
		"wss://gateway.discord.gg ",
		"wss://a.b.gateway.discord.gg",
		"wss://gateway-.discord.gg",
		"wss://gateway.discord.gg.",
		"wss://gateway-" + string(make([]byte, 260)) + ".discord.gg",
	}
	for _, raw := range invalid {
		if got, err := normalizeResumeGatewayURL(raw); err == nil {
			t.Errorf("normalizeResumeGatewayURL(%q) = %q, want error", raw, got)
		}
	}
}

func TestChannelResumeStore_ResumeGatewayURLPersistenceAndIsolation(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, Schema())
	ctx := t.Context()
	storeA, err := NewSQLiteResumeStore(db, "account-a")
	if err != nil {
		t.Fatalf("NewSQLiteResumeStore(account-a): %v", err)
	}
	storeB, err := NewSQLiteResumeStore(db, "account-b")
	if err != nil {
		t.Fatalf("NewSQLiteResumeStore(account-b): %v", err)
	}

	now := time.Date(2026, 9, 11, 12, 0, 0, 0, time.UTC)
	if err := storeA.Save(ctx, &ResumeCursor{
		SessionID:        "sess-a",
		Sequence:         10,
		ResumeGatewayURL: "wss://gateway-us-east1-d.discord.gg",
		ConfigDigest:     "digest-a",
		UpdatedAt:        now,
	}); err != nil {
		t.Fatalf("storeA.Save(): %v", err)
	}
	if err := storeB.Save(ctx, &ResumeCursor{
		SessionID:        "sess-b",
		Sequence:         20,
		ResumeGatewayURL: "wss://us-west1-b.gateway.discord.gg:443/?v=9",
		ConfigDigest:     "digest-b",
		UpdatedAt:        now,
	}); err != nil {
		t.Fatalf("storeB.Save(): %v", err)
	}

	gotA, foundA, err := storeA.Load(ctx)
	if err != nil || !foundA {
		t.Fatalf("storeA.Load(): err=%v found=%v", err, foundA)
	}
	if gotA.ResumeGatewayURL != "wss://gateway-us-east1-d.discord.gg/?v=10&encoding=json" {
		t.Errorf("account-a resume url = %q", gotA.ResumeGatewayURL)
	}

	gotB, foundB, err := storeB.Load(ctx)
	if err != nil || !foundB {
		t.Fatalf("storeB.Load(): err=%v found=%v", err, foundB)
	}
	if gotB.ResumeGatewayURL != "wss://us-west1-b.gateway.discord.gg/?v=10&encoding=json" {
		t.Errorf("account-b resume url = %q", gotB.ResumeGatewayURL)
	}

	if err := storeA.Save(ctx, &ResumeCursor{
		SessionID:        "sess-a",
		Sequence:         11,
		ResumeGatewayURL: "wss://evil.example.com",
		ConfigDigest:     "digest-a",
		UpdatedAt:        now,
	}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Errorf("Save(invalid url) = %v, want invalid_argument", err)
	}

	if _, err := db.ExecContext(ctx,
		`UPDATE channel_resume SET resume_gateway_url = 'wss://evil.example.com' WHERE source = 'discord' AND instance = 'account-a'`); err != nil {
		t.Fatalf("tamper resume_gateway_url: %v", err)
	}
	if _, _, err := storeA.Load(ctx); !fault.HasCode(err, ErrorCodeResumeInvalid) {
		t.Errorf("Load(tampered url) = %v, want channel_resume_invalid", err)
	}
}

func TestChannelResumeStore_UpgradeFromPreV42Schema(t *testing.T) {
	ctx := t.Context()
	baseOnly := sqlite.StaticSchema{
		Name: "channel_resume",
		SQL:  schemaSQL,
	}
	db := sqlitetest.OpenMigrated(t, baseOnly)
	now := time.Date(2026, 9, 11, 12, 0, 0, 0, time.UTC).Format(time.RFC3339Nano)
	if _, err := db.ExecContext(ctx,
		`INSERT INTO channel_resume (source, instance, gateway_session_id, last_sequence, config_digest, updated_at) VALUES ('discord', 'owner', 'legacy-sess', 7, 'legacy-digest', ?)`,
		now); err != nil {
		t.Fatalf("insert pre-v42 row: %v", err)
	}
	history, err := sqlite.History(Schema())
	if err != nil {
		t.Fatalf("sqlite.History(): %v", err)
	}
	if err := sqlite.Migrate(ctx, db, history); err != nil {
		t.Fatalf("Migrate(v42): %v", err)
	}
	store, err := NewSQLiteResumeStore(db, "owner")
	if err != nil {
		t.Fatalf("NewSQLiteResumeStore(): %v", err)
	}
	got, found, err := store.Load(ctx)
	if err != nil || !found {
		t.Fatalf("Load() after upgrade: err=%v found=%v", err, found)
	}
	if got.SessionID != "legacy-sess" || got.Sequence != 7 || got.ResumeGatewayURL != "" {
		t.Errorf("upgraded cursor = %+v, want legacy-sess seq 7 empty url", got)
	}
}
