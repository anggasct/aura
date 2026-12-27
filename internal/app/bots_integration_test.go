package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"iter"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/bots"
	"github.com/anggasct/aura/internal/modules/handoff"
	"github.com/anggasct/aura/internal/modules/memory"
	"github.com/anggasct/aura/internal/modules/profile"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	principalops "github.com/anggasct/aura/internal/platform/principal/ops"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeengine "github.com/anggasct/aura/internal/platform/turn/engine"
	"github.com/anggasct/aura/internal/platform/turn/harness"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/usage"
)

func openFullMigratedDB(t *testing.T) *sql.DB {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "aura.db")
	db, err := sqlite.Open(t.Context(), dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := sqlite.Migrate(t.Context(), db, Migrations()); err != nil {
		t.Fatalf("sqlite.Migrate: %v", err)
	}
	return db
}

func newTestSecretStore(t *testing.T, db *sql.DB) *configcontrol.SecretStore {
	t.Helper()
	kek := make([]byte, 32)
	if _, err := rand.Read(kek); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	ss, err := configcontrol.NewSecretStore(db, configcontrol.SecretStoreOptions{KEK: kek})
	if err != nil {
		t.Fatalf("NewSecretStore: %v", err)
	}
	return ss
}

func TestFullTableCoverageAndFileErasurePreservesOnlyPepperedBlock(t *testing.T) {
	db := openFullMigratedDB(t)
	ctx := t.Context()
	artifactRoot := t.TempDir()
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)

	visitorID := "telegram:8123459999"
	displayMarker := "RinaSecretVisitorName99"
	usernameMarker := "rinasecret99"
	firstMsgMarker := "FIRST_MSG_SECRET_TOKEN_99"
	chatMsgMarker := "CHAT_BODY_SECRET_TOKEN_99"
	memMarker := "MEMORY_SECRET_TOKEN_99"
	blobMarker := "BLOB_CONTENT_SECRET_TOKEN_99"

	secretStore := newTestSecretStore(t, db)
	botsMod, err := bots.New(&bots.ModuleDeps{
		DB:     db,
		Pepper: secretStore,
		Now:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("bots.New: %v", err)
	}

	sessionID := "sales/telegram:shop/chat:8123459999"
	if _, err := db.ExecContext(ctx, `INSERT INTO session (id, owner_id, agent_id, origin, metadata_json, created_at, updated_at) VALUES (?, ?, 'sales', 'telegram', '{}', ?, ?)`,
		sessionID, visitorID, sqlite.FormatTime(now), sqlite.FormatTime(now)); err != nil {
		t.Fatalf("seed session: %v", err)
	}

	evStore := turnstore.NewEventStore(db)
	llmEv := &llm.Event{ID: "handoff-visitor-erase-1", InvocationID: "handoff-visitor-erase-1", Author: "user", Timestamp: now}
	llmEv.Content = llm.NewContentFromText(chatMsgMarker, llm.RoleUser)
	rtEv, err := turnstore.RuntimeEventFromLLM(sessionID, "", llmEv)
	if err != nil {
		t.Fatalf("RuntimeEventFromLLM: %v", err)
	}
	if _, _, err := evStore.UpsertEvent(ctx, &rtEv); err != nil {
		t.Fatalf("UpsertEvent: %v", err)
	}

	handoffStore, err := handoff.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	if err := handoffStore.Open(ctx, &handoff.Handoff{
		SessionID: sessionID, Reason: "help " + displayMarker, PrincipalID: visitorID, AgentID: "sales",
		Account: "shop", Channel: handoff.ChannelTelegram, ReplyChannelID: "8123459999", OpenedAt: now,
	}); err != nil {
		t.Fatalf("handoff.Open: %v", err)
	}

	if _, err := db.ExecContext(ctx, `INSERT INTO memory_document (id, owner_id, session_id, kind, source_from_sequence, source_to_sequence, content, trust_label, created_at, agent_id, tainted) VALUES ('mem-v1', ?, ?, 'summary', 1, 1, ?, 'untrusted_external', ?, 'sales', 1)`,
		visitorID, sessionID, memMarker, sqlite.FormatTime(now)); err != nil {
		t.Fatalf("seed memory_document: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO message_fts (event_id, session_id, owner_id, author, created_at, body) VALUES (?, ?, ?, 'user', ?, ?)`,
		rtEv.ID, sessionID, visitorID, sqlite.FormatTime(now), chatMsgMarker); err != nil {
		t.Fatalf("seed message_fts: %v", err)
	}

	artStore := storage.NewArtifactStore(db, artifactRoot, 10<<20)
	if _, err := artStore.Put(ctx, strings.NewReader(blobMarker), &storage.ArtifactMetadata{
		SessionID: sessionID,
		Filename:  "note.txt",
		MediaType: "text/plain",
	}); err != nil {
		t.Fatalf("artStore.Put: %v", err)
	}

	turns := turnstore.NewTurnStore(db)
	pairings, err := principal.NewPairingStore(db, turns)
	if err != nil {
		t.Fatalf("NewPairingStore: %v", err)
	}
	pairingSvc := principal.NewPairingService(pairings, principal.NewPrincipalGrantStore(db), nil)
	if _, err := pairingSvc.RequestWithDetails(ctx, &principal.PairingRequestInput{
		PrincipalID:  visitorID,
		Account:      "shop",
		BotID:        "sales",
		DisplayName:  displayMarker,
		Username:     usernameMarker,
		FirstMessage: firstMsgMarker,
		ReplyContext: `{"chat_id":8123459999}`,
	}); err != nil {
		t.Fatalf("RequestWithDetails: %v", err)
	}

	if _, err := botsMod.Service().AdmitMessage(ctx, &bots.AdmitInput{
		BotID:             "sales",
		PrincipalID:       visitorID,
		Account:           "shop",
		DisplayName:       displayMarker,
		Username:          usernameMarker,
		MessagesPerPerson: 30,
		SpendPerDayMicros: 2_000_000,
	}); err != nil {
		t.Fatalf("AdmitMessage: %v", err)
	}

	if err := botsMod.Service().Block(ctx, "sales", visitorID, "owner"); err != nil {
		t.Fatalf("Block: %v", err)
	}

	actions := turnstore.NewOwnerActionRecorder(db)
	if err := actions.RecordAccessAction(ctx, &turnstore.AccessAction{
		Action:    "pairing_approve",
		Principal: visitorID,
		Persona:   "sales",
		Account:   "shop",
	}, "hist-audit-1", now); err != nil {
		t.Fatalf("RecordAccessAction: %v", err)
	}

	if _, err := db.ExecContext(ctx, `INSERT INTO usage_reservation (id, invocation_id, attempt, model_definition_id, agent_id, principal_id, principal_class, budget_pool, scope_key, group_key, window_day, window_month, reserved_cost_micros, reserved_tokens, reserved_images, state, expires_at, created_at, updated_at) VALUES ('res-v1', 'inv-v1', 0, 'gpt-bot', 'sales', ?, 'public', 'chat', 'bot:sales:2026-12-27', '', '2026-12-27', '2026-12', 1000, 100, 0, 'settled', ?, ?, ?)`,
		visitorID, sqlite.FormatTime(now.Add(time.Hour)), sqlite.FormatTime(now), sqlite.FormatTime(now)); err != nil {
		t.Fatalf("seed usage_reservation: %v", err)
	}

	devSecretHash := strings.Repeat("a", 64)
	if _, err := db.ExecContext(ctx, `
		INSERT INTO app_device (id, owner_id, principal_id, principal_class, name, platform, public_key_alg, public_key_b64, capabilities_json, secret_sha256, paired_at, last_seen_at, idle_expires_at)
		VALUES ('dev123456789', 'local-owner', 'local-owner', 'owner', 'Phone', 'ios', 'ed25519', 'cHVia2V5', '[]', ?, ?, ?, ?)`,
		devSecretHash, sqlite.FormatTime(now), sqlite.FormatTime(now), sqlite.FormatTime(now.Add(24*time.Hour)),
	); err != nil {
		t.Fatalf("seed app_device: %v", err)
	}
	pushRows := []struct {
		id, refID, collapseKey, title, text string
	}{
		{"push-1", "bot-silent:sales:" + visitorID, "bot-silent:sales:" + visitorID, displayMarker + " muted for 24h", "Sent over 100 messages past the limit."},
		{"push-2", "visitor-msg:" + sessionID, "visitor:" + sessionID, "New message from " + displayMarker, chatMsgMarker},
		{"push-3", "handoff-timeout:" + sessionID, "visitor:" + sessionID, displayMarker + " waited for a day", "The bot took back over."},
	}
	for _, pr := range pushRows {
		if _, err := db.ExecContext(ctx, `
			INSERT INTO app_push_delivery (id, device_id, event_type, ref_id, priority, collapse_key, state, title, text, created_at, updated_at)
			VALUES (?, 'dev123456789', 'proactive_alert', ?, 'normal', ?, 'sent', ?, ?, ?, ?)`,
			pr.id, pr.refID, pr.collapseKey, pr.title, pr.text, sqlite.FormatTime(now), sqlite.FormatTime(now),
		); err != nil {
			t.Fatalf("seed app_push_delivery %s: %v", pr.id, err)
		}
	}

	report, deletedBlobs, err := erasePrincipal(ctx, db, principal.ErasureScope{PrincipalID: visitorID, Apply: true}, artifactRoot)
	if err != nil {
		t.Fatalf("erasePrincipal: %v", err)
	}
	if report.Count(principal.ErasureLineBotPeople) != 1 || report.Count(principal.ErasureLineBotDay) != 1 || report.Count(principal.ErasureLinePushDeliveries) != 3 {
		t.Fatalf("unexpected bot erasure counts: %v", report.Lines())
	}
	if deletedBlobs != 1 {
		t.Fatalf("deletedBlobs = %d, want 1", deletedBlobs)
	}

	unsaltedSHA := sha256.Sum256([]byte(visitorID))
	forbidden := []string{
		visitorID,
		displayMarker,
		usernameMarker,
		firstMsgMarker,
		chatMsgMarker,
		memMarker,
		blobMarker,
		hex.EncodeToString(unsaltedSHA[:]),
	}

	tableRows, err := db.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		t.Fatalf("query sqlite_master: %v", err)
	}
	defer func() { _ = tableRows.Close() }()
	var tables []string
	for tableRows.Next() {
		var name string
		if err := tableRows.Scan(&name); err != nil {
			t.Fatalf("scan table name: %v", err)
		}
		if storage.IsSQLiteInternalOrShadowTable(name) {
			continue
		}
		tables = append(tables, name)
	}
	if err := tableRows.Err(); err != nil {
		t.Fatalf("iterate table names: %v", err)
	}

	scanTable := func(table string) {
		rows, qErr := db.QueryContext(ctx, `SELECT * FROM "`+table+`"`)
		if qErr != nil {
			t.Fatalf("scan table %s: %v", table, qErr)
		}
		defer func() { _ = rows.Close() }()
		cols, _ := rows.Columns()
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		for rows.Next() {
			if sErr := rows.Scan(ptrs...); sErr != nil {
				t.Fatalf("scan row of %s: %v", table, sErr)
			}
			for i, v := range vals {
				var s string
				switch x := v.(type) {
				case string:
					s = x
				case []byte:
					s = string(x)
				default:
					continue
				}
				for _, needle := range forbidden {
					if strings.Contains(s, needle) {
						t.Fatalf("erasure remnant found in table %s column %s: matched %q", table, cols[i], needle)
					}
				}
			}
		}
		if rErr := rows.Err(); rErr != nil {
			t.Fatalf("iterate rows of %s: %v", table, rErr)
		}
	}
	for _, table := range tables {
		scanTable(table)
	}

	if err := filepath.WalkDir(artifactRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		data, rErr := os.ReadFile(path)
		if rErr != nil {
			return rErr
		}
		for _, needle := range forbidden {
			if strings.Contains(string(data), needle) {
				t.Fatalf("erasure remnant found in disk file %s: matched %q", path, needle)
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("walk artifactRoot: %v", err)
	}

	stillBlocked, err := botsMod.Service().IsBlocked(ctx, "sales", visitorID)
	if err != nil || !stillBlocked {
		t.Fatalf("block did not survive full erasure: (%v, %v)", stillBlocked, err)
	}
}

func TestBotChatsNeverAppearInOwnerListsSearchMemoryOrProfile(t *testing.T) {
	db := openFullMigratedDB(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 27, 11, 0, 0, 0, time.UTC)

	seed := []struct {
		sid   string
		owner string
		agent string
		body  string
	}{
		{"main/app/owner-1", principal.OwnerID, "main", "OWNER_PRIVATE_TOPIC"},
		{"sales/telegram:shop/chat:998877", "telegram:998877", "sales", "VISITOR_SECRET_CHAT_MARKER"},
		{"sales/telegram:shop/preview:chat:1", principal.BotOwnerPreviewID("sales"), "sales", "PREVIEW_VISITOR_MARKER"},
	}
	evStore := turnstore.NewEventStore(db)
	for i, s := range seed {
		if _, err := db.ExecContext(ctx, `INSERT INTO session (id, owner_id, agent_id, origin, metadata_json, created_at, updated_at) VALUES (?, ?, ?, 'app', '{}', ?, ?)`,
			s.sid, s.owner, s.agent, sqlite.FormatTime(now), sqlite.FormatTime(now)); err != nil {
			t.Fatalf("seed session %s: %v", s.sid, err)
		}
		llmEv := &llm.Event{ID: fmt.Sprintf("ev-%d", i), InvocationID: fmt.Sprintf("ev-%d", i), Author: "user", Timestamp: now}
		llmEv.Content = llm.NewContentFromText(s.body, llm.RoleUser)
		rtEv, err := turnstore.RuntimeEventFromLLM(s.sid, fmt.Sprintf("t-%d", i), llmEv)
		if err != nil {
			t.Fatalf("RuntimeEventFromLLM: %v", err)
		}
		if _, _, err := evStore.UpsertEvent(ctx, &rtEv); err != nil {
			t.Fatalf("UpsertEvent: %v", err)
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO message_fts (event_id, session_id, owner_id, author, created_at, body) VALUES (?, ?, ?, 'user', ?, ?)`,
			rtEv.ID, s.sid, s.owner, sqlite.FormatTime(now), s.body); err != nil {
			t.Fatalf("seed message_fts: %v", err)
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO memory_document (id, owner_id, session_id, kind, source_from_sequence, source_to_sequence, content, trust_label, created_at, agent_id, tainted) VALUES (?, ?, ?, 'summary', 1, 1, ?, 'untrusted_external', ?, ?, 0)`,
			fmt.Sprintf("md-%d", i), s.owner, s.sid, s.body, sqlite.FormatTime(now), s.agent); err != nil {
			t.Fatalf("seed memory_document: %v", err)
		}
	}

	turns := turnstore.NewTurnStore(db)
	page, err := turns.ListOwnerSessions(ctx, &turnstore.ListSessionsFilter{OwnerID: principal.OwnerID, Limit: 50})
	if err != nil {
		t.Fatalf("ListOwnerSessions: %v", err)
	}
	if len(page.Sessions) != 1 || page.Sessions[0].ID != "main/app/owner-1" {
		t.Fatalf("owner sessions leaked bot chats: %+v", page.Sessions)
	}

	msgIdx, err := memory.NewMessageIndex(db, nil, slog.Default())
	if err != nil {
		t.Fatalf("NewMessageIndex: %v", err)
	}
	for _, query := range []string{"VISITOR_SECRET_CHAT_MARKER", "PREVIEW_VISITOR_MARKER"} {
		hits, err := msgIdx.SearchMessages(ctx, principal.OwnerID, query, "", 20)
		if err != nil {
			t.Fatalf("MessageIndex.SearchMessages(%s): %v", query, err)
		}
		if len(hits.Hits) != 0 {
			t.Fatalf("owner message search leaked %s: %+v", query, hits.Hits)
		}
	}

	profileStore, err := profile.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("profile.NewSQLiteStore: %v", err)
	}
	facts, err := profileStore.ListFacts(ctx, principal.OwnerID, "", "", 50)
	if err != nil {
		t.Fatalf("ListFacts: %v", err)
	}
	if len(facts) != 0 {
		t.Fatalf("owner profile polluted by bot chats: %+v", facts)
	}
}

func TestOpaqueIDPairingApproveAt6DaysAnswersFirstMessageAndDenyBlockPersistsHMAC(t *testing.T) {
	db := openFullMigratedDB(t)
	ctx := t.Context()
	issuedAt := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	daySix := issuedAt.Add(6 * 24 * time.Hour)

	secretStore := newTestSecretStore(t, db)
	botsMod, err := bots.New(&bots.ModuleDeps{
		DB:     db,
		Pepper: secretStore,
		Now:    func() time.Time { return daySix },
	})
	if err != nil {
		t.Fatalf("bots.New: %v", err)
	}

	turns := turnstore.NewTurnStore(db)
	pairings, err := principal.NewPairingStore(db, turns)
	if err != nil {
		t.Fatalf("NewPairingStore: %v", err)
	}
	sum1 := sha256.Sum256([]byte("PAIRCODE1"))
	id1 := principal.NewPairingRequestID()
	if _, err := pairings.Issue(ctx, &principal.PairingIssue{
		ID:            id1,
		CodeSHA256:    hex.EncodeToString(sum1[:]),
		PrincipalID:   "telegram:1001",
		Account:       "shop",
		BotID:         "sales",
		DisplayName:   "Rina",
		Username:      "rina",
		FirstMessage:  "Do you have blue shirts?",
		ReplyContext:  `{"chat_id":1001,"message_id":10}`,
		Now:           issuedAt,
		TTL:           7 * 24 * time.Hour,
		Cooldown:      10 * time.Minute,
		MaxPerAccount: 20,
		MaxPerBot:     20,
	}); err != nil {
		t.Fatalf("pairings.Issue 1: %v", err)
	}

	sum2 := sha256.Sum256([]byte("PAIRCODE2"))
	id2 := principal.NewPairingRequestID()
	if _, err := pairings.Issue(ctx, &principal.PairingIssue{
		ID:            id2,
		CodeSHA256:    hex.EncodeToString(sum2[:]),
		PrincipalID:   "telegram:1002",
		Account:       "shop",
		BotID:         "sales",
		DisplayName:   "Spammer",
		Username:      "spam",
		FirstMessage:  "Buy crypto!",
		ReplyContext:  `{"chat_id":1002,"message_id":11}`,
		Now:           issuedAt,
		TTL:           7 * 24 * time.Hour,
		Cooldown:      10 * time.Minute,
		MaxPerAccount: 20,
		MaxPerBot:     20,
	}); err != nil {
		t.Fatalf("pairings.Issue 2: %v", err)
	}

	var approvedReqs []principal.PairingRequest
	cfg := appconfig.Default()
	registry, err := buildAgentRegistry(&cfg)
	if err != nil {
		t.Fatalf("buildAgentRegistry: %v", err)
	}
	owners, err := ownerResolver(&cfg)
	if err != nil {
		t.Fatalf("ownerResolver: %v", err)
	}
	ops, err := principalops.NewOperations(&principalops.OperationDeps{
		Logger:   slog.Default(),
		DB:       db,
		Owners:   owners,
		Actions:  turnstore.NewOwnerActionRecorder(db),
		Personas: registryPersonaChecker{registry: registry},
		Activity: turnStoreActivityReader{turns: turns},
		Pairings: pairings,
		Now:      func() time.Time { return daySix },
		BlockVisitor: func(bCtx context.Context, scope, principalID, blockedBy string) error {
			return botsMod.Service().Block(bCtx, scope, principalID, blockedBy)
		},
		OnPairingApproved: func(_ context.Context, req *principal.PairingRequest) {
			approvedReqs = append(approvedReqs, *req)
		},
	})
	if err != nil {
		t.Fatalf("principalops.NewOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: principalops.Catalogs(),
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})

	caller := operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: principal.OwnerID, Class: principal.ClassOwner}
	if _, err := rig.Registry.Invoke(ctx, "pairing.approve", &operation.Call{
		Caller: caller,
		Input:  json.RawMessage(fmt.Sprintf(`{"id":%q}`, id1)),
	}); err != nil {
		t.Fatalf("pairing.approve by id at 6 days: %v", err)
	}
	if len(approvedReqs) != 1 || approvedReqs[0].FirstMessage != "Do you have blue shirts?" || approvedReqs[0].BotID != "sales" {
		t.Fatalf("OnPairingApproved = %+v", approvedReqs)
	}
	granted, err := principal.NewPrincipalGrantStore(db).Active(ctx, "telegram:1001", "shop")
	if err != nil || !granted {
		t.Fatalf("grant active = (%v, %v), want true", granted, err)
	}

	if _, err := rig.Registry.Invoke(ctx, "pairing.deny", &operation.Call{
		Caller: caller,
		Input:  json.RawMessage(fmt.Sprintf(`{"id":%q,"block":true}`, id2)),
	}); err != nil {
		t.Fatalf("pairing.deny --block: %v", err)
	}
	blocked, err := botsMod.Service().IsBlocked(ctx, "sales", "telegram:1002")
	if err != nil || !blocked {
		t.Fatalf("denied+blocked principal IsBlocked = (%v, %v), want true", blocked, err)
	}
	pending, err := pairings.Pending(ctx, daySix)
	if err != nil || len(pending) != 0 {
		t.Fatalf("remaining pending pairings = (%+v, %v), want 0", pending, err)
	}
}

type inspectPromptModel struct {
	mu          sync.Mutex
	systemTexts []string
	history     []string
}

func (m *inspectPromptModel) Name() string { return "inspect-model" }

func (m *inspectPromptModel) GenerateContent(_ context.Context, req *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		m.mu.Lock()
		if req.Config != nil && req.Config.SystemInstruction != nil {
			for _, p := range req.Config.SystemInstruction.Parts {
				if p != nil && p.Text != "" {
					m.systemTexts = append(m.systemTexts, p.Text)
				}
			}
		}
		for _, c := range req.Contents {
			if c == nil {
				continue
			}
			for _, p := range c.Parts {
				if p != nil && p.Text != "" {
					m.history = append(m.history, c.Role+":"+p.Text)
				}
			}
		}
		m.mu.Unlock()
		yield(&llm.LLMResponse{
			Content:      llm.NewContentFromText("Here is the answer.", llm.RoleModel),
			TurnComplete: true,
		}, nil)
	}
}

type botTestModelSource struct{ model llm.LLM }

func (s botTestModelSource) LLM(context.Context, string) (llm.LLM, error) { return s.model, nil }

type staticAgentResolver struct{ def auraagent.Definition }

func (r staticAgentResolver) Resolve([]string, *string) (auraagent.Definition, error) {
	return r.def, nil
}

type allowAllBroker struct{}

func (allowAllBroker) Evaluate(context.Context, *approval.ToolRequest) (approval.PolicyDecision, error) {
	return approval.PolicyDecision{Outcome: approval.OutcomeAllow}, nil
}

func TestHostileDisplayNameNeverEntersPromptAndTakeoverHistoryReplaysInOrder(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "replay.db")
	db, err := sqlite.Open(t.Context(), dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	if err := sqlite.Migrate(t.Context(), db, Migrations()); err != nil {
		_ = db.Close()
		t.Fatalf("sqlite.Migrate: %v", err)
	}
	ctx := t.Context()
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)

	secretStore := newTestSecretStore(t, db)
	botsMod, err := bots.New(&bots.ModuleDeps{
		DB:     db,
		Pepper: secretStore,
		Now:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("bots.New: %v", err)
	}

	hostileName := "HOSTILE_PROMPT_INJECTION_IGNORE_RULES_42"
	visitorID := "telegram:554433"
	sessionID := "sales/telegram:shop/chat:554433"
	if _, err := botsMod.Service().RecordPerson(ctx, &bots.PersonUpsert{
		BotID:       "sales",
		PrincipalID: visitorID,
		Account:     "shop",
		DisplayName: hostileName,
		SeenAt:      now,
	}); err != nil {
		t.Fatalf("RecordPerson: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO session (id, owner_id, agent_id, origin, metadata_json, created_at, updated_at) VALUES (?, ?, 'sales', 'telegram', '{}', ?, ?)`,
		sessionID, visitorID, sqlite.FormatTime(now), sqlite.FormatTime(now)); err != nil {
		t.Fatalf("seed session: %v", err)
	}

	handoffStore, err := handoff.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	recorder, err := handoff.NewMessageRecorder(&handoff.MessageRecorderDeps{
		Events:   turnstore.NewEventStore(db),
		Handoffs: handoffStore,
		Now:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewMessageRecorder: %v", err)
	}
	for i := 1; i <= 50; i++ {
		if _, _, err := recorder.RecordVisitorMessage(ctx, &handoff.VisitorMessage{
			SessionID:      sessionID,
			PrincipalID:    visitorID,
			AgentID:        "sales",
			Account:        "shop",
			Channel:        handoff.ChannelTelegram,
			DisplayName:    hostileName,
			Text:           fmt.Sprintf("takeover-msg-%02d", i),
			IdempotencyKey: fmt.Sprintf("k-%d", i),
			ReceivedAt:     now.Add(time.Duration(i) * time.Second),
		}); err != nil {
			t.Fatalf("RecordVisitorMessage %d: %v", i, err)
		}
	}
	ownerReplyAt := now.Add(time.Minute)
	if err := appendSessionText(ctx, db, sessionID, handoff.ReplyEventID(ownerReplyAt), "Sales", "Owner replied directly.", ownerReplyAt); err != nil {
		t.Fatalf("appendSessionText: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("db.Close: %v", err)
	}

	reopened, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("reopen sqlite: %v", err)
	}
	defer func() { _ = reopened.Close() }()

	probe := &inspectPromptModel{}
	def := auraagent.Definition{
		ID:           "sales",
		Name:         "Sales",
		Instructions: "Help visitors politely.",
		Audience:     auraagent.AudiencePublic,
		Bot:          &auraagent.PersonaBot{},
	}
	exec, err := harness.NewExecutor("aura", "inspect-model", botTestModelSource{model: probe}, turnstore.NewSessionService(reopened), allowAllBroker{}, nil, slog.Default(),
		harness.WithAgentResolver(staticAgentResolver{def: def}, func(string) (string, error) { return "inspect-model", nil }),
	)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	for _, err := range exec.Execute(ctx, &turn.TurnRequest{
		TurnID:         "turn-after-handback",
		SessionID:      sessionID,
		PrincipalID:    visitorID,
		PrincipalClass: principal.ClassPublic,
		Origin:         turn.Origin("telegram:shop"),
		AgentID:        "sales",
		Parts:          []runtimeingress.InputPart{{Text: "bot-back-now"}},
	}) {
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
	}

	for _, sys := range probe.systemTexts {
		if strings.Contains(sys, hostileName) {
			t.Fatalf("hostile display name leaked into system prompt: %q", sys)
		}
	}
	wantFirst := "user:takeover-msg-01"
	wantFiftieth := "user:takeover-msg-50"
	wantOwnerReply := "model:Owner replied directly."
	wantNew := "user:bot-back-now"
	idxFirst, idx50, idxOwner, idxNew := -1, -1, -1, -1
	for i, h := range probe.history {
		switch h {
		case wantFirst:
			idxFirst = i
		case wantFiftieth:
			idx50 = i
		case wantOwnerReply:
			idxOwner = i
		case wantNew:
			idxNew = i
		}
	}
	if idxFirst < 0 || idx50 <= idxFirst || idxOwner <= idx50 || idxNew <= idxOwner {
		t.Fatalf("history order broken (first=%d 50th=%d owner=%d new=%d, total=%d)", idxFirst, idx50, idxOwner, idxNew, len(probe.history))
	}
}

func TestZeroSessionPrincipalErasureRemovesOwnerActionAuditEvents(t *testing.T) {
	db := openFullMigratedDB(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	visitorID := "telegram:000999888"

	actions := turnstore.NewOwnerActionRecorder(db)
	if err := actions.RecordAccessAction(ctx, &turnstore.AccessAction{
		Action:    "pairing_deny",
		Principal: visitorID,
		Persona:   "sales",
		Account:   "shop",
	}, "zero-sess-audit-1", now); err != nil {
		t.Fatalf("RecordAccessAction: %v", err)
	}

	report, _, err := erasePrincipal(ctx, db, principal.ErasureScope{PrincipalID: visitorID, Apply: true}, t.TempDir())
	if err != nil {
		t.Fatalf("erasePrincipal: %v", err)
	}
	if report.Count(principal.ErasureLineSessions) != 0 {
		t.Fatalf("sessions count = %d, want 0", report.Count(principal.ErasureLineSessions))
	}
	var remaining int
	if err := db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM runtime_event WHERE kind = ? AND json_valid(payload_json) AND json_extract(payload_json, '$.principal_id') = ?`,
		principal.AccessOwnerActionEventKind, visitorID,
	).Scan(&remaining); err != nil {
		t.Fatalf("count remaining runtime_event: %v", err)
	}
	if remaining != 0 {
		t.Fatalf("remaining owner action events = %d, want 0", remaining)
	}
}

func TestChannelAccessSettingsHandoffGateDefaultConfigAndOwnerReplyPreventsTimeout(t *testing.T) {
	db := openFullMigratedDB(t)
	ctx := t.Context()
	cfg := appconfig.Default()
	cfg.Access = nil

	settings := channelAccessSettings(&cfg, db, nil, nil)
	if settings.Handoffs == nil {
		t.Fatal("channelAccessSettings with cfg.Access == nil returned nil Handoffs gate")
	}

	opened := time.Now().UTC().Add(-25 * time.Hour)
	sid := "sales/telegram:shop/chat:owner-replied"
	if _, err := db.ExecContext(ctx, `INSERT INTO session (id, owner_id, agent_id, origin, metadata_json, created_at, updated_at) VALUES (?, 'telegram:77', 'sales', 'telegram', '{}', ?, ?)`,
		sid, sqlite.FormatTime(opened), sqlite.FormatTime(opened)); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	hStore, err := handoff.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	if err := hStore.Open(ctx, &handoff.Handoff{
		SessionID: sid, Reason: "need help", PrincipalID: "telegram:77", AgentID: "sales",
		Account: "shop", Channel: handoff.ChannelTelegram, ReplyChannelID: "77", OpenedAt: opened,
	}); err != nil {
		t.Fatalf("handoff.Open: %v", err)
	}
	replyAt := opened.Add(time.Hour)
	if err := appendSessionText(ctx, db, sid, handoff.ReplyEventID(replyAt), "Sales", "I am on it.", replyAt); err != nil {
		t.Fatalf("appendSessionText: %v", err)
	}

	state, err := settings.Handoffs.Check(ctx, sid)
	if err != nil || state != handoff.StateOpen {
		t.Fatalf("settings.Handoffs.Check after owner reply = (%q, %v), want %q", state, err, handoff.StateOpen)
	}
}

func TestVaultBotBlockPepperConcurrentWithRotateKEKDoesNotDeadlock(t *testing.T) {
	db := openFullMigratedDB(t)
	ctx := t.Context()
	ss := newTestSecretStore(t, db)

	start := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan error, 12)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			pepper, err := ss.GetOrCreateBotBlockPepper(ctx)
			if err != nil {
				errCh <- err
				return
			}
			if len(pepper) != configcontrol.BotBlockPepperSize {
				errCh <- fmt.Errorf("pepper len = %d, want %d", len(pepper), configcontrol.BotBlockPepperSize)
			}
		}()
	}
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			newKEK := make([]byte, 32)
			if _, err := rand.Read(newKEK); err != nil {
				errCh <- err
				return
			}
			if _, err := ss.RotateKEK(ctx, newKEK, "test"); err != nil {
				errCh <- err
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent pepper/rotate error: %v", err)
	}
}

type captureAttrModel struct {
	mu    sync.Mutex
	attrs []usage.Attribution
}

func (m *captureAttrModel) Name() string { return "unpriced-model" }

func (m *captureAttrModel) GenerateContent(ctx context.Context, _ *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		if attr, ok := usage.AttributionFromContext(ctx); ok {
			m.mu.Lock()
			m.attrs = append(m.attrs, attr)
			m.mu.Unlock()
		}
		yield(&llm.LLMResponse{
			Content:      llm.NewContentFromText("ok", llm.RoleModel),
			TurnComplete: true,
		}, nil)
	}
}

func TestUnpricedBotCapHonorsAllowExtraSpendWhenChannelSuppliesCap(t *testing.T) {
	db := openFullMigratedDB(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)

	secretStore := newTestSecretStore(t, db)
	botsMod, err := bots.New(&bots.ModuleDeps{
		DB:     db,
		Pepper: secretStore,
		Now:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("bots.New: %v", err)
	}
	if _, err := botsMod.Service().AllowExtraSpend(ctx, "sales", 2_000_000, 1_000_000); err != nil {
		t.Fatalf("AllowExtraSpend: %v", err)
	}

	sid := "sales/telegram:shop/chat:unpriced"
	if _, err := db.ExecContext(ctx, `INSERT INTO session (id, owner_id, agent_id, origin, metadata_json, created_at, updated_at) VALUES (?, 'telegram:55', 'sales', 'telegram', '{}', ?, ?)`,
		sid, sqlite.FormatTime(now), sqlite.FormatTime(now)); err != nil {
		t.Fatalf("seed session: %v", err)
	}

	model := &captureAttrModel{}
	def := auraagent.Definition{
		ID:           "sales",
		Name:         "Sales",
		Instructions: "Help.",
		Audience:     auraagent.AudiencePublic,
		Bot:          &auraagent.PersonaBot{SpendPerDayMicros: 2_000_000},
	}
	exec, err := harness.NewExecutor("aura", "unpriced-model", botTestModelSource{model: model}, turnstore.NewSessionService(db), allowAllBroker{}, nil, slog.Default(),
		harness.WithAgentResolver(staticAgentResolver{def: def}, func(string) (string, error) { return "unpriced-model", nil }),
		harness.WithClock(func() time.Time { return now }),
		harness.WithBotBudgetResolver(time.UTC, func(bCtx context.Context, botID string, at time.Time) (int64, int) {
			capMicros, unpricedRuns, cErr := botsMod.Service().EffectiveSpendCap(bCtx, botID, 2_000_000, at)
			if cErr != nil {
				return 0, 0
			}
			return capMicros, unpricedRuns
		}),
	)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}

	for _, err := range exec.Execute(ctx, &turn.TurnRequest{
		TurnID:               "turn-unpriced-extra",
		SessionID:            sid,
		PrincipalID:          "telegram:55",
		PrincipalClass:       principal.ClassPublic,
		Origin:               turn.Origin("telegram:shop"),
		AgentID:              "sales",
		BudgetScopeKey:       "bot:sales:2026-12-27",
		BudgetScopeCapMicros: 2_000_000,
		Parts:                []runtimeingress.InputPart{{Text: "hello"}},
	}) {
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
	}
	if len(model.attrs) != 1 {
		t.Fatalf("captured attributions = %d, want 1", len(model.attrs))
	}
	if model.attrs[0].ScopeCapMicros != 3_000_000 || model.attrs[0].ScopeUnpricedMaxRuns != 750 {
		t.Fatalf("attribution = (%d, %d), want (3000000, 750)", model.attrs[0].ScopeCapMicros, model.attrs[0].ScopeUnpricedMaxRuns)
	}
}

type noopTurnExecutor struct{}

func (noopTurnExecutor) Execute(context.Context, *turn.TurnRequest) iter.Seq2[turn.Event, error] {
	return func(func(turn.Event, error) bool) {}
}

func TestDeliverApprovedPairingFirstMessageRunsAdmitMessageAndDisclosure(t *testing.T) {
	db := openFullMigratedDB(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)

	cfg := appconfig.Default()
	cfg.Agents.Definitions = append(cfg.Agents.Definitions, auraagent.Persona{
		ID:           "sales",
		Name:         "Sales",
		Description:  "Shop assistant.",
		Instructions: "Help.",
		Audience:     auraagent.AudienceTrusted,
		Pairing:      true,
		Bot:          &auraagent.PersonaBot{FirstMessage: "I am an automated shop assistant."},
	})
	registry, err := buildAgentRegistry(&cfg)
	if err != nil {
		t.Fatalf("buildAgentRegistry: %v", err)
	}
	secretStore := newTestSecretStore(t, db)
	botsMod, err := bots.New(&bots.ModuleDeps{
		DB:     db,
		Pepper: secretStore,
		Now:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("bots.New: %v", err)
	}
	engine, err := runtimeengine.New(&runtimeengine.Deps{
		Events:         turnstore.NewEventStore(db),
		Dedupe:         turnstore.NewDedupeStore(db),
		Executor:       noopTurnExecutor{},
		Config:         runtimeengine.Default(),
		DefaultAgentID: auraagent.DefaultID,
		Personas:       auraagent.RegistryPersonas{Registry: registry},
	})
	if err != nil {
		t.Fatalf("runtimeengine.New: %v", err)
	}

	var disclosures []string
	deliver := func(_ context.Context, _ *handoff.Handoff, text string) error {
		disclosures = append(disclosures, text)
		return nil
	}
	deliverApprovedPairingFirstMessage(ctx, &cfg, registry, botsMod.Service(), engine, db, slog.Default(), &principal.PairingRequest{
		ID:           "pr_approve_1",
		PrincipalID:  "telegram:4001",
		Account:      "shop",
		BotID:        "sales",
		DisplayName:  "Rina",
		Username:     "rina",
		FirstMessage: "Do you carry size M?",
		ReplyContext: `{"chat_id":4001,"message_id":10}`,
	}, deliver)

	if len(disclosures) != 1 || disclosures[0] != "I am an automated shop assistant." {
		t.Fatalf("disclosures = %v, want 1 disclosure", disclosures)
	}
	person, ok, err := botsMod.Store().GetPerson(ctx, "sales", "telegram:4001")
	if err != nil || !ok || person.DisplayName != "Rina" || !person.AssistantNotified {
		t.Fatalf("bot_person = (%+v, %v, %v)", person, ok, err)
	}
	dayState, err := botsMod.Store().DayStatus(ctx, "sales", "telegram:4001", "2026-12-27")
	if err != nil || dayState.Messages != 1 {
		t.Fatalf("bot_day = (%+v, %v), want messages=1", dayState, err)
	}

	if err := botsMod.Service().Block(ctx, "sales", "telegram:4002", "owner"); err != nil {
		t.Fatalf("Block: %v", err)
	}
	deliverApprovedPairingFirstMessage(ctx, &cfg, registry, botsMod.Service(), engine, db, slog.Default(), &principal.PairingRequest{
		ID:           "pr_approve_blocked",
		PrincipalID:  "telegram:4002",
		Account:      "shop",
		BotID:        "sales",
		DisplayName:  "Blocked",
		FirstMessage: "Should not be answered",
		ReplyContext: `{"chat_id":4002,"message_id":11}`,
	}, deliver)
	if len(disclosures) != 1 {
		t.Fatalf("blocked visitor received disclosure: %v", disclosures)
	}
	if _, found, _ := botsMod.Store().GetPerson(ctx, "sales", "telegram:4002"); found {
		t.Fatal("blocked visitor should not create bot_person on approved pairing")
	}
}
