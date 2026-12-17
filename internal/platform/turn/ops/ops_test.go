package turnops

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func openOpsTestDB(t *testing.T) *sql.DB {
	t.Helper()
	return openFileOpsTestDB(t, filepath.Join(t.TempDir(), "ops.db"))
}

func openFileOpsTestDB(t *testing.T, dbPath string) *sql.DB {
	t.Helper()
	sqlitetest.Seed(t, dbPath, turnstore.Schema(), effect.Schema(), operation.Schema())
	db, err := sqlite.Open(t.Context(), dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open(%s): %v", dbPath, err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func seedOpsSession(t *testing.T, db *sql.DB, sessionID, ownerID string) {
	t.Helper()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	if err := turnstore.NewSessionService(db).Create(t.Context(), &turn.Session{
		ID: sessionID, OwnerID: ownerID, AgentID: "main", Metadata: json.RawMessage(`{}`), CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create session %s: %v", sessionID, err)
	}
}

func appendOpsEvent(t *testing.T, db *sql.DB, ev *turn.Event) uint64 {
	t.Helper()
	seq, err := turnstore.NewEventStore(db).AppendSequenced(t.Context(), ev.SessionID, ev)
	if err != nil {
		t.Fatalf("AppendSequenced(%s): %v", ev.ID, err)
	}
	return seq
}

func TestReplaySessionDeterministicAndForwardCompatible(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "replay.db")
	db := openFileOpsTestDB(t, dbPath)
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

	seedOpsSession(t, db, "sess-r1", "owner-1")
	appendOpsEvent(t, db, &turn.Event{
		ID: "e1", SessionID: "sess-r1", TurnID: "t1", InvocationID: "inv1", Author: "user",
		Kind: turnstore.EventKindMessage, SchemaVersion: 1,
		Payload:   json.RawMessage(`{"content":{"role":"user","parts":[{"text":"hello"}]}}`),
		CreatedAt: now.Add(1 * time.Second),
	})
	appendOpsEvent(t, db, &turn.Event{
		ID: "e2", SessionID: "sess-r1", TurnID: "t1", InvocationID: "inv1", Author: "assistant",
		Kind: turnstore.EventKindMessage, SchemaVersion: 1,
		Payload:   json.RawMessage(`{"content":{"role":"model","parts":[{"functionCall":{"name":"read_file"}}]}}`),
		CreatedAt: now.Add(2 * time.Second),
	})
	appendOpsEvent(t, db, &turn.Event{
		ID: "e3", SessionID: "sess-r1", TurnID: "t1", InvocationID: "inv1", Author: "system",
		Kind: "approval.required", SchemaVersion: 1,
		Payload:   json.RawMessage(`{"outcome":"approved"}`),
		CreatedAt: now.Add(3 * time.Second),
	})
	appendOpsEvent(t, db, &turn.Event{
		ID: "e4", SessionID: "sess-r1", TurnID: "t1", InvocationID: "inv1", Author: "system",
		Kind: "future.telemetry.v9", SchemaVersion: 1,
		Payload:   json.RawMessage(`{"opaque":"raw-bytes-never-projected"}`),
		CreatedAt: now.Add(4 * time.Second),
	})

	if _, err := db.ExecContext(t.Context(),
		`INSERT INTO effect_intent (
			id, session_id, turn_id, tool_call_id, idempotency_key, provider, operation,
			classification, state, request_digest, request_json, prepared_at, updated_at
		) VALUES
		('ef-1', 'sess-r1', 't1', 'tc1', 'k1', 'exec', 'run', 'irreversible', 'succeeded', 'sha256:aa', '{}', ?, ?),
		('ef-2', 'sess-r1', 't1', 'tc2', 'k2', 'exec', 'run', 'irreversible', 'unknown', 'sha256:bb', '{}', ?, ?)`,
		sqlite.FormatTime(now), sqlite.FormatTime(now), sqlite.FormatTime(now), sqlite.FormatTime(now),
	); err != nil {
		t.Fatalf("insert effect_intent: %v", err)
	}

	effects := NewSQLiteEffectStateReader(db)
	req := &ReplayRequest{SessionID: "sess-r1", CallerOwnerID: "owner-1", Mode: ReplayModeProviderFree, MaxEvents: 100}
	r1, err := ReplaySession(t.Context(), db, effects, req)
	if err != nil {
		t.Fatalf("ReplaySession 1: %v", err)
	}
	if r1.EventCount != 4 || r1.UnrecognizedEventCount != 1 || r1.ModelTurns != 1 || r1.ToolCalls != 1 {
		t.Fatalf("unexpected counts: %+v", r1)
	}
	if r1.ApprovalOutcomes["approved"] != 1 || r1.EffectStates["succeeded"] != 1 || r1.EffectStates["unknown"] != 1 {
		t.Fatalf("unexpected outcomes/effects: %+v", r1)
	}
	if !strings.HasPrefix(r1.ReplayID, "rpl_") || !strings.HasPrefix(r1.ResultDigest, "sha256:") {
		t.Fatalf("unexpected replay identifiers: %+v", r1)
	}

	if err := db.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}
	reopened, err := sqlite.Open(t.Context(), dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("reopen db: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	r2, err := ReplaySession(t.Context(), reopened, NewSQLiteEffectStateReader(reopened), req)
	if err != nil {
		t.Fatalf("ReplaySession after restart: %v", err)
	}
	if r2.ReplayID != r1.ReplayID || r2.SourceDigest != r1.SourceDigest || r2.ResultDigest != r1.ResultDigest {
		t.Fatalf("non-deterministic replay across restart: %+v vs %+v", r1, r2)
	}

	if _, err := ReplaySession(t.Context(), reopened, nil, &ReplayRequest{
		SessionID: "sess-r1", CallerOwnerID: "owner-1", Mode: "live",
	}); !fault.HasCode(err, ErrorCodeReplayModeUnsupported) {
		t.Fatalf("live mode = %v, want %s", err, ErrorCodeReplayModeUnsupported)
	}
	if _, err := ReplaySession(t.Context(), reopened, nil, &ReplayRequest{
		SessionID: "missing-session", CallerOwnerID: "owner-1",
	}); !fault.HasCode(err, turnstore.ErrorCodeSessionNotFound) {
		t.Fatalf("missing session = %v, want %s", err, turnstore.ErrorCodeSessionNotFound)
	}
	if _, err := ReplaySession(t.Context(), reopened, nil, &ReplayRequest{
		SessionID: "sess-r1", CallerOwnerID: "owner-2",
	}); !fault.HasCode(err, turnstore.ErrorCodePolicyDenied) {
		t.Fatalf("wrong owner = %v, want %s", err, turnstore.ErrorCodePolicyDenied)
	}
	if _, err := ReplaySession(t.Context(), reopened, nil, &ReplayRequest{
		SessionID: "sess-r1", CallerOwnerID: "owner-1", ExpectedDigest: "sha256:bad",
	}); !fault.HasCode(err, turnstore.ErrorCodeReplaySourceChanged) {
		t.Fatalf("digest mismatch = %v, want %s", err, turnstore.ErrorCodeReplaySourceChanged)
	}
	if _, err := ReplaySession(t.Context(), reopened, nil, &ReplayRequest{
		SessionID: "sess-r1", CallerOwnerID: "owner-1", MaxEvents: 2,
	}); !fault.HasCode(err, turnstore.ErrorCodeReplayTooLarge) {
		t.Fatalf("too large = %v, want %s", err, turnstore.ErrorCodeReplayTooLarge)
	}

	appendOpsEvent(t, reopened, &turn.Event{
		ID: "e5-corrupt", SessionID: "sess-r1", TurnID: "t2", InvocationID: "inv2", Author: "assistant",
		Kind: turnstore.EventKindMessage, SchemaVersion: 1,
		Payload:   json.RawMessage(`"not-an-object"`),
		CreatedAt: now.Add(5 * time.Second),
	})
	if _, err := ReplaySession(t.Context(), reopened, nil, &ReplayRequest{
		SessionID: "sess-r1", CallerOwnerID: "owner-1",
	}); !fault.HasCode(err, turnstore.ErrorCodeReplayEventInvalid) {
		t.Fatalf("corrupt known event = %v, want %s", err, turnstore.ErrorCodeReplayEventInvalid)
	}
}

func TestReplaySessionRejectsStructurallyCorruptEvents(t *testing.T) {
	now := sqlite.FormatTime(time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC))
	cases := []struct {
		name          string
		kind          string
		schemaVersion int
		payload       string
		providerUsage any
		createdAt     string
	}{
		{
			name:          "unknown kind with invalid payload_json",
			kind:          "future.custom.v9",
			schemaVersion: 1,
			payload:       "{not-valid-json",
			providerUsage: nil,
			createdAt:     now,
		},
		{
			name:          "known kind with corrupt provider_usage_json",
			kind:          turnstore.EventKindMessage,
			schemaVersion: 1,
			payload:       `{"content":{"role":"user","parts":[{"text":"ok"}]}}`,
			providerUsage: "{bad-usage",
			createdAt:     now,
		},
		{
			name:          "schema_version out of uint16 range",
			kind:          "future.custom.v9",
			schemaVersion: 70000,
			payload:       `{"ok":true}`,
			providerUsage: nil,
			createdAt:     now,
		},
		{
			name:          "corrupt created_at timestamp",
			kind:          "future.custom.v9",
			schemaVersion: 1,
			payload:       `{"ok":true}`,
			providerUsage: nil,
			createdAt:     "not-a-timestamp",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := openOpsTestDB(t)
			seedOpsSession(t, db, "sess-corrupt", "owner-1")
			if _, err := db.ExecContext(t.Context(),
				`INSERT INTO runtime_event (
					id, session_id, sequence, turn_id, invocation_id, branch, author, kind,
					schema_version, payload_json, provider_usage_json, created_at
				) VALUES ('ev-bad', 'sess-corrupt', 1, 't1', 'inv1', '', 'system', ?, ?, ?, ?, ?)`,
				tc.kind, tc.schemaVersion, tc.payload, tc.providerUsage, tc.createdAt,
			); err != nil {
				t.Fatalf("insert corrupt event: %v", err)
			}
			res, err := ReplaySession(t.Context(), db, nil, &ReplayRequest{
				SessionID: "sess-corrupt", CallerOwnerID: "owner-1",
			})
			if res != nil {
				t.Fatalf("expected nil result on corrupt event, got %+v", res)
			}
			if !fault.HasCode(err, turnstore.ErrorCodeReplayEventInvalid) {
				t.Fatalf("ReplaySession(%s) = %v, want %s", tc.name, err, turnstore.ErrorCodeReplayEventInvalid)
			}
		})
	}

	if err := validateEventStructure([]turn.Event{{
		ID:            "ev-v0",
		Sequence:      1,
		Kind:          "future.custom.v9",
		SchemaVersion: 0,
		Payload:       json.RawMessage(`{"ok":true}`),
		CreatedAt:     time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC),
	}}); !fault.HasCode(err, turnstore.ErrorCodeReplayEventInvalid) {
		t.Fatalf("validateEventStructure(schema_version=0) = %v, want %s", err, turnstore.ErrorCodeReplayEventInvalid)
	}
}

func TestTranscriptTableRedactionAndByteCap(t *testing.T) {
	db := openOpsTestDB(t)
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	vault := secret.New()
	vault.Set("api_key", "super-secret-vault-value-99")
	awsKey := "AKIA" + "IOSFODNN7EXAMPLE"

	seedOpsSession(t, db, "sess-t1", "owner-1")
	appendOpsEvent(t, db, &turn.Event{
		ID: "et1", SessionID: "sess-t1", TurnID: "turn-1", InvocationID: "inv-1", Author: "user",
		Kind:          turnstore.EventKindMessage,
		SchemaVersion: 1,
		Payload:       json.RawMessage(`{"content":{"role":"user","parts":[{"text":"vault=super-secret-vault-value-99 aws=` + awsKey + ` ref=env://DB_PASS path=/home/alice/key.pem win=C:\\Users\\bob\\id_rsa ip=192.168.1.42 pub=8.8.8.8"}]}}`),
		CreatedAt:     now,
	})

	pemBody := "MIIEpAIBAAKCAQEAsecretBody12345"
	pemBlock := "-----BEGIN RSA PRIVATE KEY-----\\n" + pemBody + "\\n-----END RSA PRIVATE KEY-----"
	appendOpsEvent(t, db, &turn.Event{
		ID: "et2", SessionID: "sess-t1", TurnID: "turn-2", InvocationID: "inv-2", Author: "system",
		Kind: "tool.result", SchemaVersion: 1,
		Payload:   json.RawMessage(`{"escaped_key":"\u0041KIA` + `IOSFODNN7EXAMPLE","escaped_path":"\/home\/alice\/escaped.pem","pem":"` + pemBlock + `"}`),
		CreatedAt: now.Add(time.Second),
	})

	res, err := TranscriptTable(t.Context(), db, vault, &TranscriptRequest{
		SessionID: "sess-t1", CallerOwnerID: "owner-1", MaxEvents: 100, MaxTranscriptBytes: 4096,
	})
	if err != nil {
		t.Fatalf("TranscriptTable: %v", err)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("len(rows) = %d, want 2", len(res.Rows))
	}
	summary := res.Rows[0].Summary
	for _, forbidden := range []string{"super-secret-vault-value-99", awsKey, "env://DB_PASS", "/home/alice/key.pem", `C:\Users\bob\id_rsa`, "192.168.1.42"} {
		if strings.Contains(summary, forbidden) {
			t.Fatalf("summary leaked %q: %s", forbidden, summary)
		}
	}
	if !strings.Contains(summary, "8.8.8.8") {
		t.Fatalf("summary unexpectedly redacted public IP: %s", summary)
	}
	summary2 := res.Rows[1].Summary
	for _, forbidden := range []string{awsKey, "/home/alice/escaped.pem", pemBody, "BEGIN RSA PRIVATE KEY"} {
		if strings.Contains(summary2, forbidden) {
			t.Fatalf("escaped/PEM summary leaked %q: %s", forbidden, summary2)
		}
	}

	pemOut := filepath.Join(t.TempDir(), "pem.jsonl")
	if _, err := ExportTranscript(t.Context(), db, vault, &ExportRequest{
		SessionID: "sess-t1", CallerOwnerID: "owner-1", OutPath: pemOut, Format: ExportFormatJSONL,
	}); err != nil {
		t.Fatalf("ExportTranscript pem: %v", err)
	}
	pemExported, err := os.ReadFile(pemOut)
	if err != nil {
		t.Fatalf("read pem export: %v", err)
	}
	for _, forbidden := range []string{awsKey, "/home/alice/escaped.pem", pemBody, "BEGIN RSA PRIVATE KEY"} {
		if strings.Contains(string(pemExported), forbidden) {
			t.Fatalf("jsonl export leaked %q: %s", forbidden, string(pemExported))
		}
	}

	if _, err := TranscriptTable(t.Context(), db, vault, &TranscriptRequest{
		SessionID: "sess-t1", CallerOwnerID: "owner-1", MaxEvents: 100, MaxTranscriptBytes: 32,
	}); !fault.HasCode(err, ErrorCodeTranscriptTooLarge) {
		t.Fatalf("oversized transcript = %v, want %s", err, ErrorCodeTranscriptTooLarge)
	}
}

func TestExportTranscriptHardenedAndNoClobber(t *testing.T) {
	db := openOpsTestDB(t)
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	vault := secret.New()
	vault.Set("tok", "vault-export-secret-xyz")

	seedOpsSession(t, db, "sess-e1", "owner-1")
	appendOpsEvent(t, db, &turn.Event{
		ID: "ee1", SessionID: "sess-e1", TurnID: "turn-1", InvocationID: "inv-1", Author: "user",
		Kind: turnstore.EventKindMessage, SchemaVersion: 1,
		Payload:   json.RawMessage(`{"content":{"role":"user","parts":[{"text":"tok=vault-export-secret-xyz file=/var/log/secret.log ip=10.0.0.5"}]}}`),
		CreatedAt: now,
	})

	dir := t.TempDir()
	outJSONL := filepath.Join(dir, "out.jsonl")
	res, err := ExportTranscript(t.Context(), db, vault, &ExportRequest{
		SessionID: "sess-e1", CallerOwnerID: "owner-1", OutPath: outJSONL, Format: ExportFormatJSONL,
	})
	if err != nil {
		t.Fatalf("ExportTranscript jsonl: %v", err)
	}
	if res.EventCount != 1 || res.BytesWritten <= 0 {
		t.Fatalf("unexpected export result: %+v", res)
	}
	info, err := os.Stat(outJSONL)
	if err != nil {
		t.Fatalf("stat exported file: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("exported file mode = %o, want 0600", info.Mode().Perm())
	}
	raw, err := os.ReadFile(outJSONL)
	if err != nil {
		t.Fatalf("read exported file: %v", err)
	}
	if strings.Contains(string(raw), "vault-export-secret-xyz") || strings.Contains(string(raw), "/var/log/secret.log") || strings.Contains(string(raw), "10.0.0.5") {
		t.Fatalf("export leaked sensitive data: %s", string(raw))
	}

	if _, err := ExportTranscript(t.Context(), db, vault, &ExportRequest{
		SessionID: "sess-e1", CallerOwnerID: "owner-1", OutPath: outJSONL, Format: ExportFormatText, Overwrite: false,
	}); !fault.HasCode(err, ErrorCodeTranscriptExportExists) {
		t.Fatalf("no-clobber export = %v, want %s", err, ErrorCodeTranscriptExportExists)
	}
	afterNoClobber, err := os.ReadFile(outJSONL)
	if err != nil || !bytes.Equal(afterNoClobber, raw) {
		t.Fatalf("existing file mutated on no-clobber failure")
	}

	if _, err := ExportTranscript(t.Context(), db, vault, &ExportRequest{
		SessionID: "sess-e1", CallerOwnerID: "owner-1", OutPath: outJSONL, Format: ExportFormatText, Overwrite: true,
	}); err != nil {
		t.Fatalf("overwrite export: %v", err)
	}

	symlinkPath := filepath.Join(dir, "link.jsonl")
	if err := os.Symlink(outJSONL, symlinkPath); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if _, err := ExportTranscript(t.Context(), db, vault, &ExportRequest{
		SessionID: "sess-e1", CallerOwnerID: "owner-1", OutPath: symlinkPath, Overwrite: true,
	}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("symlink export with overwrite = %v, want %s", err, ErrorCodeInvalidArgument)
	}

	subDir := filepath.Join(dir, "subdir")
	if err := os.Mkdir(subDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if _, err := ExportTranscript(t.Context(), db, vault, &ExportRequest{
		SessionID: "sess-e1", CallerOwnerID: "owner-1", OutPath: subDir, Overwrite: true,
	}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("directory export with overwrite = %v, want %s", err, ErrorCodeInvalidArgument)
	}

	if runtime.GOOS != "windows" {
		fifoPath := filepath.Join(dir, "pipe.jsonl")
		if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
			t.Fatalf("mkfifo: %v", err)
		}
		if _, err := ExportTranscript(t.Context(), db, vault, &ExportRequest{
			SessionID: "sess-e1", CallerOwnerID: "owner-1", OutPath: fifoPath, Overwrite: true,
		}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
			t.Fatalf("fifo export with overwrite = %v, want %s", err, ErrorCodeInvalidArgument)
		}
	}

	cappedPath := filepath.Join(dir, "capped.jsonl")
	if _, err := ExportTranscript(t.Context(), db, vault, &ExportRequest{
		SessionID: "sess-e1", CallerOwnerID: "owner-1", OutPath: cappedPath, MaxTranscriptBytes: 16,
	}); !fault.HasCode(err, ErrorCodeTranscriptTooLarge) {
		t.Fatalf("capped export = %v, want %s", err, ErrorCodeTranscriptTooLarge)
	}
	if _, err := os.Stat(cappedPath); !os.IsNotExist(err) {
		t.Fatalf("capped export left destination file behind: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), ".aura-export-") {
			t.Fatalf("leftover temp file %s", ent.Name())
		}
	}
}

func TestSessionsOperationRegistryHandlers(t *testing.T) {
	db := openOpsTestDB(t)
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	seedOpsSession(t, db, "sess-op", principal.OwnerID)
	appendOpsEvent(t, db, &turn.Event{
		ID: "op-e1", SessionID: "sess-op", TurnID: "t1", InvocationID: "inv1", Author: "user",
		Kind: turnstore.EventKindMessage, SchemaVersion: 1,
		Payload:   json.RawMessage(`{"content":{"role":"user","parts":[{"text":"hi"}]}}`),
		CreatedAt: now,
	})

	ops := NewOperations(&OperationDeps{DB: db})
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding {
			return ops.Bindings()
		},
	})
	reg := rig.Registry
	caller := operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: principal.OwnerID, Class: principal.ClassOwner}

	forkRes1, err := reg.Invoke(t.Context(), OperationFork, &operation.Call{
		Caller: caller,
		Input:  json.RawMessage(`{"source":"sess-op","at":1,"idempotency_key":"op-idem-1"}`),
	})
	if err != nil {
		t.Fatalf("Invoke(%s) 1: %v", OperationFork, err)
	}
	forkRes2, err := reg.Invoke(t.Context(), OperationFork, &operation.Call{
		Caller: caller,
		Input:  json.RawMessage(`{"source":"sess-op","at":1,"idempotency_key":"op-idem-1"}`),
	})
	if err != nil {
		t.Fatalf("Invoke(%s) duplicate: %v", OperationFork, err)
	}
	if string(forkRes1.Data) != string(forkRes2.Data) {
		t.Fatalf("duplicate fork data mismatch: %s vs %s", forkRes1.Data, forkRes2.Data)
	}

	var forked struct {
		ChildSessionID string `json:"child_session_id"`
	}
	if err := json.Unmarshal(forkRes1.Data, &forked); err != nil || !strings.HasPrefix(forked.ChildSessionID, "fork:") {
		t.Fatalf("unexpected fork response: %s (%v)", forkRes1.Data, err)
	}

	if _, err := reg.Invoke(t.Context(), OperationReplay, &operation.Call{
		Caller: caller,
		Input:  json.RawMessage(`{"session":"` + forked.ChildSessionID + `"}`),
	}); err != nil {
		t.Fatalf("Invoke(%s): %v", OperationReplay, err)
	}

	tableRes, err := reg.Invoke(t.Context(), OperationTranscript, &operation.Call{
		Caller: caller,
		Input:  json.RawMessage(`{"session":"` + forked.ChildSessionID + `"}`),
	})
	if err != nil {
		t.Fatalf("Invoke(%s): %v", OperationTranscript, err)
	}
	var tableOut struct {
		Rows []TranscriptRow `json:"rows"`
	}
	if err := json.Unmarshal(tableRes.Data, &tableOut); err != nil || len(tableOut.Rows) != 2 {
		t.Fatalf("unexpected transcript table: %s (%v)", tableRes.Data, err)
	}

	outPath := filepath.Join(t.TempDir(), "exported.jsonl")
	exportIn, err := json.Marshal(map[string]any{"session": forked.ChildSessionID, "out": outPath, "format": "jsonl"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Invoke(t.Context(), OperationExport, &operation.Call{
		Caller: caller,
		Input:  exportIn,
	}); err != nil {
		t.Fatalf("Invoke(%s): %v", OperationExport, err)
	}

	if _, err := reg.Invoke(t.Context(), OperationReplay, &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: "other-owner", Class: principal.ClassOwner},
		Input:  json.RawMessage(`{"session":"sess-op"}`),
	}); !fault.HasCode(err, operation.ErrorCodePolicyDenied) {
		t.Fatalf("unauthorized replay = %v, want %s", err, operation.ErrorCodePolicyDenied)
	}
	if _, err := reg.Invoke(t.Context(), OperationExport, &operation.Call{
		Caller: caller,
		Input:  json.RawMessage(`{"session":"sess-op","out":"/","format":"jsonl"}`),
	}); !fault.HasCode(err, operation.ErrorCodeInputInvalid) {
		t.Fatalf("invalid export path = %v, want %s", err, operation.ErrorCodeInputInvalid)
	}
}

func FuzzRedactTranscriptText(f *testing.F) {
	f.Add("prefix", "suffix")
	f.Add("key=", "\nnext")
	f.Fuzz(func(t *testing.T, prefix, suffix string) {
		vault := secret.New()
		vault.Set("k", "vault-fuzz-secret-42")
		awsKey := "AKIA" + "IOSFODNN7EXAMPLE"
		input := prefix + " vault-fuzz-secret-42 " + awsKey + " env://SECRET_TOKEN /home/user/secret.txt 192.168.1.50 " + suffix
		out := RedactText(input, vault)
		for _, leaked := range []string{"vault-fuzz-secret-42", awsKey, "env://SECRET_TOKEN", "/home/user/secret.txt", "192.168.1.50"} {
			if strings.Contains(out, leaked) {
				t.Fatalf("RedactText leaked %q in %q", leaked, out)
			}
		}
	})
}
