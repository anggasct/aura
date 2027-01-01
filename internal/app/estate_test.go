package app

import (
	"archive/tar"
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/mail"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/archive"
	"github.com/anggasct/aura/internal/modules/constitution"
	"github.com/anggasct/aura/internal/modules/profile"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/storage"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

// estateStayTables hold settings, sign-ins, devices, safety records and running
// machinery. The estate erasure leaves them alone.
var estateStayTables = []string{
	"a2a_peer", "a2a_peer_grant", "a2a_task", "access_circle", "action_receipt", "ambient_node", "ambient_rule",
	"api_key", "archive_audit_log", "archive_tombstone", "automation_test", "avatar_consent_record",
	"avatar_persona_profile", "backup_place", "blob", "bot_block", "bot_removed_document", "bot_version",
	"bot_version_document", "broadcast_destination", "channel_resume", "circle_resource_binding",
	"client_error_event", "client_error_group", "config_active", "config_revision", "conversation_session", "delegation_grant",
	"delegation_token_jti", "desktop_node_policy", "desktop_session", "effect_approval", "effect_intent",
	"email_cursor", "erased_blob", "estate_person", "estate_policy", "exec_allow_rule",
	"exec_completion_outbox", "exec_job", "home_connection_meta", "home_rule", "home_rule_pending_timer",
	"ingress_dedupe", "kb_chunk", "limitation_approval_window", "kb_collection", "kb_embedding", "kb_folder", "kb_source", "mcp_trust",
	"message_index_state", "model_circuit_checkpoint", "operation_receipt", "operation_stub_ledger",
	"owner_halt", "pairing_request", "pending_clarification", "pending_clarification_delivery",
	"persona_eval_result", "plugin", "plugin_grant", "plugin_version", "principal_grant", "proactive_source_health",
	"proactive_state", "proactive_suppression", "proactive_trigger", "proactive_trigger_handoff",
	"purchase_policy", "runtime_event", "schema_migration", "secret_vault", "security_exception",
	"security_mode_override", "self_improve_cycle_log", "self_improve_persona_overlay",
	"self_improve_proposal", "self_improve_proposal_event", "self_improve_state", "session", "session_fork",
	"skill_package", "smarthome_action_receipt", "smarthome_entity", "smarthome_entity_override",
	"smarthome_rule", "standing_grant", "storage_meta", "talk_preference", "telegram_cursor",
	"telephony_preference", "trust_ladder_state", "voice_preference", "webhook_execution",
	"workflow_approval", "workflow_correlation", "workflow_definition", "workflow_proposal",
	"workflow_routine_meta", "workflow_run", "workflow_step_run", "workspace_taint",
	"artifact_ref", "goal", "project", "project_folder",
}

// estateStayPrefixes cover families of tables that are all machinery.
var estateStayPrefixes = []string{
	"app_", "benchmark_", "capability_eval_", "constitution_", "device_node", "durable_", "goal_", "matrix_",
	"mesh_", "reviewer_", "scheduled_", "usage_",
}

func openEstateDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sqlite.OpenAndMigrate(t.Context(), filepath.Join(t.TempDir(), "estate.db"), sqlite.Options{}, Migrations())
	if err != nil {
		t.Fatalf("OpenAndMigrate: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// Every table must be decided on: erased when the estate opens, or kept.
func TestEstateCoversEveryTable(t *testing.T) {
	db := openEstateDB(t)
	rows, err := db.QueryContext(t.Context(), `SELECT name FROM sqlite_master
		WHERE type = 'table' AND name NOT LIKE 'sqlite_%' AND name NOT LIKE '%_fts%' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	erased := slices.Concat(estateRestTables, estateMemoryTables)
	for _, name := range erased {
		if !slices.Contains(tables, name) {
			t.Errorf("table %s is erased by the estate but does not exist", name)
		}
	}
	for _, name := range tables {
		stays := slices.Contains(estateStayTables, name) ||
			slices.ContainsFunc(estateStayPrefixes, func(prefix string) bool { return strings.HasPrefix(name, prefix) })
		if !stays && !slices.Contains(erased, name) {
			t.Errorf("table %s: decide whether the estate erases it (estate.go) or keeps it (this test)", name)
		}
	}
}

func estateExec(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

func estateCount(t *testing.T, db *sql.DB, query string) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(t.Context(), query).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

func TestEstateOpensChosenDataAndErasesTheRest(t *testing.T) {
	db := openEstateDB(t)
	ctx := t.Context()
	dataRoot := t.TempDir()
	now := time.Date(2027, 1, 4, 9, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	archMod, err := archive.New(&archive.ModuleDeps{
		DB: db, DataRoot: dataRoot,
		Sessions: &appArchiveSessionAdapter{store: turnstore.NewTurnStore(db)},
		Now:      clock,
	})
	if err != nil {
		t.Fatalf("archive.New: %v", err)
	}
	build := func() *constitution.Service {
		mod, err := buildConstitutionModule(&constitutionModuleWiring{
			cfg:        constitution.Config{Enabled: true, DeadManGraceHours: 72},
			dataRoot:   dataRoot,
			db:         db,
			archiveSvc: archMod.Service(),
			now:        clock,
		})
		if err != nil {
			t.Fatalf("buildConstitutionModule: %v", err)
		}
		return mod.Service()
	}
	svc := build()

	stamp := now.Format(time.RFC3339)
	estateExec(t, db, `INSERT INTO project (id, owner_id, slug, name, instructions, created_at, updated_at)
		VALUES ('house', ?, 'house', 'House', 'roof is insured', ?, ?), ('work', ?, 'work', 'Work', 'work secrets', ?, ?)`,
		principal.OwnerID, stamp, stamp, principal.OwnerID, stamp, stamp)
	estateExec(t, db, `INSERT INTO session (id, owner_id, created_at, updated_at, project_id)
		VALUES ('house-chat', ?, ?, ?, 'house'), ('private-chat', ?, ?, ?, NULL), ('work-chat', ?, ?, ?, 'work')`,
		principal.OwnerID, stamp, stamp, principal.OwnerID, stamp, stamp, principal.OwnerID, stamp, stamp)
	for _, chat := range []string{"house-chat", "private-chat", "work-chat"} {
		estateExec(t, db, `INSERT INTO runtime_event (id, session_id, sequence, turn_id, invocation_id, author, kind, schema_version, payload_json, created_at)
			VALUES (?, ?, 1, 't1', 'i1', 'user', 'message', 1, ?, ?)`, chat+"-e", chat, `{"text":"words from `+chat+`"}`, stamp)
	}
	estateExec(t, db, `INSERT INTO memory_document (id, owner_id, session_id, kind, source_from_sequence, source_to_sequence, content, trust_label, created_at)
		VALUES ('m1', ?, 'private-chat', 'event_text', 1, 1, 'a private memory', 'owner_input', ?)`, principal.OwnerID, stamp)
	estateExec(t, db, `INSERT INTO inbox_update (id, owner_id, dedupe_key, kind, producer, title, created_at)
		VALUES ('u1', ?, 'k1', 'notice', 'test', 'something personal', ?)`, principal.OwnerID, stamp)

	areas, err := svc.EstateOverview(ctx, principal.OwnerID)
	if err != nil {
		t.Fatalf("EstateOverview: %v", err)
	}
	counts := map[string]int{}
	for _, a := range areas.Areas {
		counts[a.Kind+":"+a.ID] = a.Items
	}
	if counts["project:house"] != 1 || counts["session:*"] != 3 || counts["memory_doc:*"] != 1 || counts["archive_stream:*"] < 1 {
		t.Fatalf("areas = %+v", areas.Areas)
	}
	request := &constitution.EstateSetupRequest{
		People: []constitution.EstatePersonInput{
			{Name: "Rina", DeliveryKind: constitution.EstateDeliveryManual},
			{Name: "Budi", DeliveryKind: constitution.EstateDeliveryManual},
		},
		ThresholdK:          2,
		Keep:                []constitution.EstateKeep{{Kind: constitution.ResourceKindArchiveStream, ID: constitution.EstateKeepAll}},
		DestroyConfirmation: constitution.EstateDestroyPhrase,
	}
	if _, err := svc.SetupEstate(ctx, principal.OwnerID, request); !constitution.IsCode(err, constitution.ErrorCodeInvalidArgument) {
		t.Fatalf("keeping what nobody can receive = %v, want invalid_argument", err)
	}
	request.Keep = []constitution.EstateKeep{{Kind: constitution.ResourceKindProject, ID: "house"}}
	setup, err := svc.SetupEstate(ctx, principal.OwnerID, request)
	if err != nil {
		t.Fatalf("SetupEstate: %v", err)
	}

	evaluate := func() constitution.DeadManEvaluation {
		res, err := svc.EvaluateDeadManSwitch(ctx, principal.OwnerID)
		if err != nil {
			t.Fatalf("EvaluateDeadManSwitch: %v", err)
		}
		return res
	}
	now = now.Add(60 * 24 * time.Hour)
	evaluate()
	for range 3 {
		now = now.Add(24 * time.Hour)
		evaluate()
	}
	svc = build()
	if !evaluate().Halted {
		t.Fatal("Aura did not stop")
	}

	var bundle bytes.Buffer
	shares := []constitution.ShareEnvelope{setup.Shares[0].Share, setup.Shares[1].Share}
	checkEstateOpensFromBackup(t, db, dataRoot, shares)
	if err := svc.OpenEstate(ctx, principal.OwnerID, shares, func(r io.Reader, _ int64) error {
		_, err := io.Copy(&bundle, r)
		return err
	}); err != nil {
		t.Fatalf("OpenEstate: %v", err)
	}
	var text strings.Builder
	reader := tar.NewReader(&bundle)
	for {
		_, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("read bundle: %v", err)
		}
		if _, err := io.Copy(&text, reader); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range []string{"words from house-chat", "roof is insured"} {
		if !strings.Contains(text.String(), want) {
			t.Fatalf("bundle is missing %q", want)
		}
	}
	for _, leak := range []string{"words from private-chat", "words from work-chat", "work secrets", "a private memory", "something personal"} {
		if strings.Contains(text.String(), leak) {
			t.Fatalf("bundle holds %q", leak)
		}
	}

	var got constitution.DeadManEvaluation
	for range 7 {
		now = now.Add(24 * time.Hour)
		got = evaluate()
	}
	if got.State != constitution.DeadManStateActivated {
		t.Fatalf("state = %q", got.State)
	}
	for query, want := range map[string]int{
		`SELECT COUNT(*) FROM session`:                                             1,
		`SELECT COUNT(*) FROM session WHERE id = 'house-chat'`:                     1,
		`SELECT COUNT(*) FROM runtime_event`:                                       1,
		`SELECT COUNT(*) FROM project`:                                             1,
		`SELECT COUNT(*) FROM project WHERE id = 'house'`:                          1,
		`SELECT COUNT(*) FROM memory_document`:                                     0,
		`SELECT COUNT(*) FROM inbox_update WHERE producer = 'test'`:                0,
		`SELECT CAST(value AS INTEGER) FROM storage_meta WHERE key = 'data_epoch'`: 2,
	} {
		if got := estateCount(t, db, query); got != want {
			t.Errorf("%s = %d, want %d", query, got, want)
		}
	}
}

func TestEstateMailIsOnePlainMessage(t *testing.T) {
	raw, err := composeEstateMail("aura@example.test", &constitution.TrusteeMessage{
		To: "rina@example.test", Subject: "A message — untuk kamu", Body: "first line\nsecond line",
	}, time.Date(2027, 1, 4, 9, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	message, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	subject, err := new(mime.WordDecoder).DecodeHeader(message.Header.Get("Subject"))
	if err != nil || subject != "A message — untuk kamu" || message.Header.Get("To") != "rina@example.test" {
		t.Fatalf("headers = %q %q, %v", subject, message.Header.Get("To"), err)
	}
	if _, err := composeEstateMail("aura@example.test", &constitution.TrusteeMessage{
		To: "rina@example.test\r\nBcc: other@example.test", Subject: "x", Body: "y",
	}, time.Now()); err == nil {
		t.Fatal("a header break was accepted")
	}
}

func checkEstateOpensFromBackup(t *testing.T, db *sql.DB, dataRoot string, shares []constitution.ShareEnvelope) {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()
	backup := filepath.Join(dir, "backup")
	if _, err := storage.BackupV2(ctx, db, backup, &storage.BackupOptions{
		Kind: storage.BackupKindManual, DataRoot: dataRoot, SkipDiskPreflight: true,
	}); err != nil {
		t.Fatalf("BackupV2: %v", err)
	}
	var lines []string
	for i := range shares {
		raw, err := json.Marshal(shares[i])
		if err != nil {
			t.Fatalf("encode part: %v", err)
		}
		lines = append(lines, string(raw))
	}
	parts := filepath.Join(dir, "parts.txt")
	cfg := appconfig.Default()
	cfg.Storage.Path = dataRoot
	logger := slog.New(slog.DiscardHandler)

	if err := os.WriteFile(parts, []byte(lines[0]+"\n"), 0o600); err != nil {
		t.Fatalf("write one part: %v", err)
	}
	out := filepath.Join(dir, "opened.tar")
	if _, err := openEstateBackup(ctx, &cfg, logger, backup, parts, out); err == nil {
		t.Fatal("one part opened a backup")
	}
	if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a file was left behind: %v", err)
	}
	if err := os.WriteFile(parts, []byte(strings.Join(lines, "\n\n")), 0o600); err != nil {
		t.Fatalf("write parts: %v", err)
	}
	size, err := openEstateBackup(ctx, &cfg, logger, backup, parts, out)
	if err != nil || size == 0 {
		t.Fatalf("openEstateBackup = %d, %v", size, err)
	}
	left, err := filepath.Glob(filepath.Join(dir, "estate-open-*"))
	if err != nil || len(left) != 0 {
		t.Fatalf("working copy left behind: %v, %v", left, err)
	}
}

func TestEstateErasesWhatOnlyUnchosenChatsTaught(t *testing.T) {
	db := openEstateDB(t)
	stamp := time.Date(2027, 1, 4, 9, 0, 0, 0, time.UTC).Format(time.RFC3339)
	for _, chat := range []string{"house-chat", "private-chat"} {
		estateExec(t, db, `INSERT INTO session (id, owner_id, created_at, updated_at) VALUES (?, ?, ?, ?)`,
			chat, principal.OwnerID, stamp, stamp)
		estateExec(t, db, `INSERT INTO runtime_event (id, session_id, sequence, turn_id, invocation_id, author, kind, schema_version, payload_json, created_at)
			VALUES (?, ?, 1, 't1', 'i1', 'user', 'message', 1, '{}', ?)`, chat+"-e", chat, stamp)
	}
	for id, origin := range map[string]string{"house-fact": "derived", "private-fact": "derived", "both-fact": "derived", "typed-fact": "owner"} {
		estateExec(t, db, `INSERT INTO profile_fact (id, owner_id, category, fact_key, fact_value, value_digest, status, origin, confidence, confidence_policy_version, created_at, updated_at)
			VALUES (?, ?, 'preference', ?, 'v', ?, 'active', ?, 1, 'v1', ?, ?)`, id, principal.OwnerID, id, id, origin, stamp, stamp)
	}
	for i, link := range [][2]string{{"house-fact", "house-chat-e"}, {"private-fact", "private-chat-e"}, {"both-fact", "house-chat-e"}, {"both-fact", "private-chat-e"}} {
		estateExec(t, db, `INSERT INTO profile_evidence (id, fact_id, source_event_id, source_digest, observed_at) VALUES (?, ?, ?, 'd', ?)`,
			i, link[0], link[1], stamp)
	}

	data := &appEstateData{db: db}
	if err := data.forgetLearnedFrom(t.Context(), principal.OwnerID, []string{"private-chat"}); err != nil {
		t.Fatalf("forgetLearnedFrom: %v", err)
	}
	for id, want := range map[string]int{"house-fact": 1, "private-fact": 0, "both-fact": 1, "typed-fact": 1} {
		if got := estateCount(t, db, `SELECT COUNT(*) FROM profile_fact WHERE id = '`+id+`'`); got != want {
			t.Errorf("%s: %d rows, want %d", id, got, want)
		}
	}
}

// Facts the owner asks Aura to remember carry no source chat, so they are
// written here the way the product writes them.
func TestEstateHandsOverAndKeepsWhatTheOwnerAskedAuraToRemember(t *testing.T) {
	db := openEstateDB(t)
	ctx := t.Context()
	dataRoot := t.TempDir()
	now := time.Date(2027, 1, 4, 9, 0, 0, 0, time.UTC)
	discard := slog.New(slog.DiscardHandler)

	profMod, err := profile.New(ctx, &profile.Deps{
		Config: profile.Default(), DB: db, Scanner: resolvedAllSecrets(&appconfig.Config{}), Logger: discard,
	})
	if err != nil {
		t.Fatalf("profile.New: %v", err)
	}
	if _, err := profMod.Service().SetFact(ctx, principal.OwnerID, "preference", "drink", "ginger tea", nil, now); err != nil {
		t.Fatalf("SetFact: %v", err)
	}
	if _, err := profMod.Service().SetApprovedAgentFact(ctx, principal.OwnerID, "preference", "editor", "Helix editor", nil, now); err != nil {
		t.Fatalf("SetApprovedAgentFact: %v", err)
	}
	move := time.Date(2099, 3, 2, 0, 0, 0, 0, time.UTC)
	if _, err := profMod.Service().SetTemporalFact(ctx, &profile.SetFactInput{
		OwnerID: principal.OwnerID, Category: "preference", Key: "editor", Value: "Kakoune editor", ValidFrom: &move,
	}, now); err != nil {
		t.Fatalf("SetTemporalFact: %v", err)
	}
	stay := time.Date(2099, 4, 5, 0, 0, 0, 0, time.UTC)
	for _, input := range []profile.SetFactInput{{Value: "Lives in Bandung"}, {Value: "Visits Jakarta", ValidUntil: &stay}} {
		input.OwnerID, input.Category, input.Key = principal.OwnerID, "identity", "city"
		if _, err := profMod.Service().SetTemporalFact(ctx, &input, now); err != nil {
			t.Fatalf("SetTemporalFact: %v", err)
		}
	}
	// The background learner later hears both again in a chat nobody gets.
	stamp := now.Format(time.RFC3339)
	estateExec(t, db, `INSERT INTO session (id, owner_id, created_at, updated_at) VALUES ('private-chat', ?, ?, ?)`,
		principal.OwnerID, stamp, stamp)
	for i, fact := range [][2]string{{"drink", "ginger tea"}, {"editor", "Helix editor"}} {
		event := fmt.Sprintf("e%d", i)
		estateExec(t, db, `INSERT INTO runtime_event (id, session_id, sequence, turn_id, invocation_id, author, kind, schema_version, payload_json, created_at)
			VALUES (?, 'private-chat', ?, 't1', 'i1', 'user', 'message', 1, '{}', ?)`, event, i+1, stamp)
		if _, err := profMod.Service().ProposeFact(ctx, principal.OwnerID, "preference", fact[0], fact[1],
			&profile.Evidence{SourceEventID: event, SourceDigest: event, ObservedAt: now}, now); err != nil {
			t.Fatalf("ProposeFact: %v", err)
		}
	}
	if got := estateCount(t, db, `SELECT COUNT(*) FROM profile_evidence`); got != 2 {
		t.Fatalf("evidence rows = %d, want the two facts to be sourced", got)
	}

	archMod, err := buildArchiveModule(&archiveModuleWiring{
		dataRoot: dataRoot, db: db, profileStore: profMod.Store(), now: func() time.Time { return now }, logger: discard,
	})
	if err != nil {
		t.Fatalf("buildArchiveModule: %v", err)
	}
	data := &appEstateData{db: db, archive: archMod.Service(), logger: discard, workDir: t.TempDir()}
	keep := []constitution.EstateKeep{{Kind: constitution.ResourceKindMemoryDoc, ID: constitution.EstateKeepAll}}

	var bundle bytes.Buffer
	if err := data.Export(ctx, principal.OwnerID, keep, &bundle); err != nil {
		t.Fatalf("Export: %v", err)
	}
	for _, want := range []string{"ginger tea", "Helix editor", "Visits Jakarta"} {
		if !bytes.Contains(bundle.Bytes(), []byte(want)) {
			t.Errorf("the handover is missing %q", want)
		}
	}
	for _, leak := range []string{"Kakoune", "2099-03-02", "Bandung", "resumes_id"} {
		if bytes.Contains(bundle.Bytes(), []byte(leak)) {
			t.Errorf("the handover tells of a plan: %q", leak)
		}
	}
	if err := data.forgetLearnedFrom(ctx, principal.OwnerID, []string{"private-chat"}); err != nil {
		t.Fatalf("forgetLearnedFrom: %v", err)
	}
	if got := estateCount(t, db, `SELECT COUNT(*) FROM profile_fact`); got != 5 {
		t.Fatalf("facts left = %d, want 5", got)
	}
}
