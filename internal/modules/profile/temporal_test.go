package profile_test

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/profile"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"go.opentelemetry.io/otel/metric/noop"
)

type stubRecallScopes struct {
	scopes map[string][]string
}

func (s stubRecallScopes) RecallScope(agentID string) ([]string, bool) {
	scope, ok := s.scopes[agentID]
	return scope, ok
}

func newScopedOpsRig(t *testing.T, scopes profile.RecallScopes, now time.Time) (*opsRig, *profile.SQLiteStore) {
	t.Helper()
	db := operationtest.OpenDatabase(t, profile.Schema())
	store, err := profile.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	vault := secret.New()
	vault.Set("api_key", "sk-canary-secret-123456")
	mod, err := profile.New(t.Context(), &profile.Deps{
		DB:       db,
		Config:   profile.Default(),
		Sessions: turnstore.NewSessionService(db),
		Events:   turnstore.NewEventStore(db),
		Scanner:  vault,
		Meters:   noop.NewMeterProvider(),
		Scopes:   scopes,
	})
	if err != nil {
		t.Fatalf("profile.New: %v", err)
	}
	ops, err := profile.NewOperations(&profile.OperationDeps{
		Service: mod.Service(),
		Scopes:  scopes,
		Now:     func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{profile.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})
	return &opsRig{Rig: rig, module: mod}, store
}

func seedEventForTemporal(t *testing.T, db *sql.DB, sessionID, eventID string, at time.Time) {
	t.Helper()
	ctx := t.Context()
	sessSvc := turnstore.NewSessionService(db)
	if _, err := sessSvc.Get(ctx, sessionID); err != nil {
		if err := sessSvc.Create(ctx, &turn.Session{ID: sessionID, OwnerID: principal.OwnerID, CreatedAt: at, UpdatedAt: at, Metadata: json.RawMessage(`{}`)}); err != nil {
			t.Fatalf("create session: %v", err)
		}
	}
	if _, err := turnstore.NewEventStore(db).AppendSequenced(ctx, sessionID, &turn.Event{
		ID: eventID, SessionID: sessionID, TurnID: "turn-" + eventID, Author: principal.OwnerID,
		Kind: turn.EventKindTurnAccepted, SchemaVersion: 1,
		Payload: json.RawMessage(`{"origin":"terminal","principal":"local-owner"}`), CreatedAt: at,
	}); err != nil {
		t.Fatalf("append event: %v", err)
	}
}

func TestTemporalMemoryMigrationStep60UpgradePreservesData(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	allSteps, err := sqlite.History(turnstore.Schema(), profile.Schema())
	if err != nil {
		t.Fatalf("sqlite.History: %v", err)
	}
	var pre60 []sqlite.Migration
	var step60 []sqlite.Migration
	for _, s := range allSteps {
		if s.Version < 60 {
			pre60 = append(pre60, s)
		} else if s.Version == 60 {
			step60 = append(step60, s)
		}
	}
	if len(step60) != 1 || step60[0].Version != 60 {
		t.Fatalf("step60 = %+v, want single version 60 step", step60)
	}
	db, err := sqlite.Open(ctx, t.TempDir()+"/upgrade.db", sqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := sqlite.Migrate(ctx, db, pre60); err != nil {
		t.Fatalf("migrate pre-60: %v", err)
	}

	now := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	stamp := now.UTC().Format(time.RFC3339Nano)
	if _, err := db.ExecContext(ctx,
		`INSERT INTO session (id, owner_id, agent_id, metadata_json, created_at, updated_at) VALUES ('sess-mig', ?, '', '{}', ?, ?)`,
		principal.OwnerID, stamp, stamp); err != nil {
		t.Fatalf("seed legacy session: %v", err)
	}
	if _, err := turnstore.NewEventStore(db).AppendSequenced(ctx, "sess-mig", &turn.Event{
		ID: "evt-mig-1", SessionID: "sess-mig", TurnID: "turn-evt-mig-1", Author: principal.OwnerID,
		Kind: turn.EventKindTurnAccepted, SchemaVersion: 1,
		Payload: json.RawMessage(`{"origin":"terminal","principal":"local-owner"}`), CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed legacy event: %v", err)
	}

	if _, err := db.ExecContext(ctx, `INSERT INTO profile_fact (
		id, owner_id, category, fact_key, fact_value, value_digest, status, origin,
		owner_verified, confidence, confidence_policy_version, conflicts_with_id,
		expires_at, created_at, updated_at, taint_source
	) VALUES
		('pf-legacy-exp', 'local-owner', 'identity', 'city', 'Bandung', 'd1', 'active', 'owner', 1, 1.0, 'conf-v1', NULL, '2026-12-31T00:00:00Z', '2026-05-01T10:00:00Z', '2026-05-01T10:00:00Z', NULL),
		('pf-legacy-blank', 'local-owner', 'workflow', 'editor', 'neovim', 'd2', 'active', 'owner', 1, 1.0, 'conf-v1', NULL, '   ', '2026-05-01T10:00:00Z', '2026-05-01T10:00:00Z', NULL),
		('pf-legacy-null', 'local-owner', 'preference', 'drink', 'coffee', 'd3', 'active', 'owner', 1, 1.0, 'conf-v1', NULL, NULL, '2026-05-01T10:00:00Z', '2026-05-01T10:00:00Z', NULL)`); err != nil {
		t.Fatalf("seed legacy facts: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO profile_evidence (fact_id, source_event_id, source_digest, extractor_provider, extractor_model, prompt_version, observed_at)
		VALUES ('pf-legacy-exp', 'evt-mig-1', 'sd1', 'p', 'm', 'v3', '2026-05-01T10:00:00Z')`); err != nil {
		t.Fatalf("seed legacy evidence: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO profile_embedding (fact_id, fingerprint, content_sha256, vector, created_at)
		VALUES ('pf-legacy-exp', 'fp1', 'sha1', X'01020304', '2026-05-01T10:00:00Z')`); err != nil {
		t.Fatalf("seed legacy embedding: %v", err)
	}

	if err := sqlite.Migrate(ctx, db, allSteps); err != nil {
		t.Fatalf("migrate to 60: %v", err)
	}

	store, err := profile.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	fExp, ok, err := store.GetFact(ctx, "pf-legacy-exp")
	if err != nil || !ok || fExp.AgentID != "main" || fExp.ValidUntil == nil || fExp.ValidUntil.Year() != 2026 {
		t.Fatalf("legacy exp = %+v (%v, %v)", fExp, ok, err)
	}
	fBlank, ok, err := store.GetFact(ctx, "pf-legacy-blank")
	if err != nil || !ok || fBlank.AgentID != "main" || fBlank.ValidUntil != nil {
		t.Fatalf("legacy blank = %+v (%v, %v), want nil valid_until", fBlank, ok, err)
	}
	evList, err := store.ListEvidence(ctx, "pf-legacy-exp")
	if err != nil || len(evList) != 1 || evList[0].ID == "" || evList[0].SourceEventID != "evt-mig-1" {
		t.Fatalf("migrated evidence = %+v (%v)", evList, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO profile_evidence (id, fact_id, source_event_id, source_doc_id, source_digest, extractor_provider, extractor_model, prompt_version, observed_at)
		VALUES ('pe-doc-1', 'pf-legacy-exp', NULL, 'mdoc-1', 'sd2', 'p', 'm', 'v4', '2026-05-02T10:00:00Z')`); err != nil {
		t.Fatalf("insert doc evidence: %v", err)
	}

	var embCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM profile_embedding WHERE fact_id = 'pf-legacy-exp'`).Scan(&embCount); err != nil || embCount != 1 {
		t.Fatalf("preserved embedding count = %d (%v), want 1", embCount, err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE profile_fact SET faded_at = '2026-06-01T00:00:00Z' WHERE id = 'pf-legacy-exp'`); err != nil {
		t.Fatalf("fade fact: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM profile_embedding WHERE fact_id = 'pf-legacy-exp'`).Scan(&embCount); err != nil || embCount != 0 {
		t.Fatalf("embedding cleanup trigger on faded_at: count = %d (%v), want 0", embCount, err)
	}
}

func TestTemporalSupersessionAsOfTimelineAndRecurrence(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	rig, _ := newScopedOpsRig(t, nil, now)
	svc := rig.module.Service()
	ctx := t.Context()

	t2025 := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	t2026May := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	t2027 := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)

	bandung1, err := svc.SetTemporalFact(ctx, &profile.SetFactInput{
		OwnerID: principal.OwnerID, AgentID: "main", Category: "identity", Key: "city", Value: "Bandung", ValidFrom: &t2025,
	}, now)
	if err != nil {
		t.Fatalf("set Bandung: %v", err)
	}
	jakarta, err := svc.SetTemporalFact(ctx, &profile.SetFactInput{
		OwnerID: principal.OwnerID, AgentID: "main", Category: "identity", Key: "city", Value: "Jakarta", ValidFrom: &t2026May,
	}, now)
	if err != nil {
		t.Fatalf("set Jakarta: %v", err)
	}

	gotBandung1, err := svc.GetFact(ctx, principal.OwnerID, bandung1.ID)
	if err != nil {
		t.Fatalf("get Bandung: %v", err)
	}
	if gotBandung1.Status != profile.StatusSuperseded || gotBandung1.SupersededByID != jakarta.ID || gotBandung1.ValidUntil == nil || !gotBandung1.ValidUntil.Equal(t2026May) {
		t.Fatalf("Bandung1 = %+v, want superseded by %s at %s", gotBandung1, jakarta.ID, t2026May)
	}

	q2026, err := rig.invoke(t, operation.SurfaceCLI, "profile.query", `{"as_of":"2026-06-01T00:00:00Z","category":"identity"}`)
	if err != nil {
		t.Fatalf("query 2026: %v", err)
	}
	if !strings.Contains(string(q2026.Data), "Jakarta") || strings.Contains(string(q2026.Data), "Bandung") {
		t.Fatalf("query 2026 = %s, want Jakarta only", q2026.Data)
	}

	q2025, err := rig.invoke(t, operation.SurfaceCLI, "profile.query", `{"as_of":"2025-06-01T00:00:00Z","category":"identity"}`)
	if err != nil {
		t.Fatalf("query 2025: %v", err)
	}
	if !strings.Contains(string(q2025.Data), "Bandung") || strings.Contains(string(q2025.Data), "Jakarta") {
		t.Fatalf("query 2025 = %s, want Bandung only", q2025.Data)
	}

	bandung2, err := svc.SetTemporalFact(ctx, &profile.SetFactInput{
		OwnerID: principal.OwnerID, AgentID: "main", Category: "identity", Key: "city", Value: "Bandung", ValidFrom: &t2027,
	}, t2027)
	if err != nil {
		t.Fatalf("return to Bandung: %v", err)
	}
	if bandung2.ID == bandung1.ID {
		t.Fatalf("recurring value overwrote historical id %s", bandung1.ID)
	}
	preserved, err := svc.GetFact(ctx, principal.OwnerID, bandung1.ID)
	if err != nil || preserved.Status != profile.StatusSuperseded || preserved.ValidFrom == nil || !preserved.ValidFrom.Equal(t2025) {
		t.Fatalf("historical Bandung1 altered: %+v (%v)", preserved, err)
	}
	tlRes, err := rig.invoke(t, operation.SurfaceCLI, "profile.timeline", `{"category":"identity","key":"city"}`)
	if err != nil {
		t.Fatalf("timeline: %v", err)
	}
	var tl struct {
		Rows []struct {
			ID     string `json:"id"`
			Value  string `json:"value"`
			Status string `json:"status"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(tlRes.Data, &tl); err != nil {
		t.Fatalf("unmarshal timeline: %v", err)
	}
	if len(tl.Rows) != 3 || tl.Rows[0].ID != bandung1.ID || tl.Rows[1].ID != jakarta.ID || tl.Rows[2].ID != bandung2.ID {
		t.Fatalf("timeline rows = %+v, want [Bandung1, Jakarta, Bandung2]", tl.Rows)
	}

	openRole, err := svc.SetTemporalFact(ctx, &profile.SetFactInput{
		OwnerID: principal.OwnerID, AgentID: "main", Category: "identity", Key: "role", Value: "CTO",
	}, now)
	if err != nil {
		t.Fatalf("set open role: %v", err)
	}
	histStart := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	histEnd := time.Date(2022, 1, 1, 0, 0, 0, 0, time.UTC)
	histRole, err := svc.SetTemporalFact(ctx, &profile.SetFactInput{
		OwnerID: principal.OwnerID, AgentID: "main", Category: "identity", Key: "role", Value: "Engineer", ValidFrom: &histStart, ValidUntil: &histEnd,
	}, now)
	if err != nil {
		t.Fatalf("set historical role: %v", err)
	}
	if histRole.Status != profile.StatusExpired {
		t.Fatalf("historical role status = %s, want expired", histRole.Status)
	}
	gotOpen, err := svc.GetFact(ctx, principal.OwnerID, openRole.ID)
	if err != nil || gotOpen.Status != profile.StatusActive {
		t.Fatalf("undated open active role superseded by historical fact: %+v (%v)", gotOpen, err)
	}

	laterStart := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	earlierStart := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	fLater, err := svc.SetTemporalFact(ctx, &profile.SetFactInput{
		OwnerID: principal.OwnerID, AgentID: "main", Category: "workflow", Key: "stack", Value: "Go", ValidFrom: &laterStart,
	}, now)
	if err != nil {
		t.Fatalf("set later stack: %v", err)
	}
	if _, err := svc.SetTemporalFact(ctx, &profile.SetFactInput{
		OwnerID: principal.OwnerID, AgentID: "main", Category: "workflow", Key: "stack", Value: "Rust", ValidFrom: &earlierStart,
	}, now); err != nil {
		t.Fatalf("set earlier stack: %v", err)
	}
	gotLater, err := svc.GetFact(ctx, principal.OwnerID, fLater.ID)
	if err != nil || gotLater.Status != profile.StatusSuperseded || gotLater.ValidUntil == nil || !gotLater.ValidUntil.Equal(laterStart) {
		t.Fatalf("zero-overlap closure = %+v (%v), want valid_until=%s", gotLater, err, laterStart)
	}
}

func TestTemporalDateAcceptAndTurnContextRecentChanges(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	rig, _ := newScopedOpsRig(t, nil, now)
	svc := rig.module.Service()
	ctx := t.Context()

	cand, err := svc.ProposeAgentFact(ctx, &profile.AgentProposal{
		OwnerID: principal.OwnerID, Category: "workflow", Key: "shell", Value: "zsh",
	}, now)
	if err != nil {
		t.Fatalf("propose cand: %v", err)
	}
	if _, err := rig.invoke(t, operation.SurfaceCLI, "profile.date", `{"id":"`+cand.ID+`","valid_from":"2026-01-01T00:00:00Z"}`); !fault.HasCode(err, profile.ErrorCodeProfileConflict) {
		t.Fatalf("date candidate err = %v, want %s", err, profile.ErrorCodeProfileConflict)
	}
	if _, err := rig.invoke(t, operation.SurfaceCLI, "profile.date", `{"id":"`+cand.ID+`","valid_from":"2026-05-01T00:00:00Z","valid_until":"2026-04-01T00:00:00Z"}`); !fault.HasCode(err, operation.ErrorCodeInputInvalid) {
		t.Fatalf("date inverted err = %v, want %s", err, operation.ErrorCodeInputInvalid)
	}

	pastEnd := now.Add(-24 * time.Hour)
	seedEventForTemporal(t, rig.DB, "sess-exp-cand", "evt-exp-cand", now)
	expCand, err := svc.ProposeTemporalFact(ctx, &profile.TemporalProposal{
		OwnerID: principal.OwnerID, AgentID: "main", Category: "project", Key: "sprint", Value: "Sprint 1", ValidUntil: &pastEnd,
		Evidence: &profile.Evidence{SourceEventID: "evt-exp-cand", SourceDigest: "sd", Provider: "p", Model: "m", ObservedAt: now},
	}, now)
	if err != nil {
		t.Fatalf("propose expired cand: %v", err)
	}
	acceptedExp, err := svc.AcceptFact(ctx, principal.OwnerID, expCand.ID, now)
	if err != nil {
		t.Fatalf("accept expired cand: %v", err)
	}
	if acceptedExp.Status != profile.StatusExpired || !acceptedExp.OwnerVerified {
		t.Fatalf("accepted past valid_until = %+v, want expired+verified", acceptedExp)
	}

	activeSprint, err := svc.SetFact(ctx, principal.OwnerID, "project", "sprint", "Sprint 2", nil, now)
	if err != nil {
		t.Fatalf("set Sprint 2: %v", err)
	}
	if _, err := rig.invoke(t, operation.SurfaceCLI, "profile.date", `{"id":"`+acceptedExp.ID+`","valid_until":"2026-12-01T00:00:00Z"}`); !fault.HasCode(err, profile.ErrorCodeProfileConflict) {
		t.Fatalf("reactivate without supersede err = %v, want %s", err, profile.ErrorCodeProfileConflict)
	}
	if _, err := rig.invoke(t, operation.SurfaceCLI, "profile.date", `{"id":"`+acceptedExp.ID+`","valid_until":"2026-12-01T00:00:00Z","supersede":true}`); err != nil {
		t.Fatalf("reactivate with supersede: %v", err)
	}
	reactivated, err := svc.GetFact(ctx, principal.OwnerID, acceptedExp.ID)
	if err != nil || reactivated.Status != profile.StatusActive {
		t.Fatalf("reactivated = %+v (%v), want active", reactivated, err)
	}
	prevSprint, err := svc.GetFact(ctx, principal.OwnerID, activeSprint.ID)
	if err != nil || prevSprint.Status != profile.StatusSuperseded || prevSprint.SupersededByID != acceptedExp.ID {
		t.Fatalf("superseded sprint = %+v (%v)", prevSprint, err)
	}

	retrieved, err := svc.Retrieve(ctx, &profile.RetrieveQuery{
		OwnerID: principal.OwnerID, AllowedAgents: []string{"main"}, Query: "Sprint", VerifiedOnly: true, MaxFacts: 10, MaxTokens: 512,
	}, now)
	if err != nil {
		t.Fatalf("Retrieve verified predecessor: %v", err)
	}
	rendered := retrieved.Render()
	if !strings.Contains(rendered, "changed from Sprint 2") {
		t.Fatalf("expected verified recent change in TurnContext:\n%s", rendered)
	}

	seedEventForTemporal(t, rig.DB, "sess-unver", "evt-unver", now)
	unverOld, err := svc.ProposeTemporalFact(ctx, &profile.TemporalProposal{
		OwnerID: principal.OwnerID, AgentID: "main", Category: "workflow", Key: "ci", Value: "JenkinsPipeline",
		Evidence: &profile.Evidence{SourceEventID: "evt-unver", SourceDigest: "sdu", Provider: "p", Model: "m", ObservedAt: now, TaintSource: "web_fetch"},
	}, now)
	if err != nil {
		t.Fatalf("propose tainted old: %v", err)
	}
	if _, err := rig.DB.ExecContext(ctx, `UPDATE profile_fact SET status = 'active' WHERE id = ?`, unverOld.ID); err != nil {
		t.Fatalf("force unverified active: %v", err)
	}
	if _, err := svc.SetFact(ctx, principal.OwnerID, "workflow", "ci", "GitHub Actions", nil, now); err != nil {
		t.Fatalf("set clean ci: %v", err)
	}
	retrieved2, err := svc.Retrieve(ctx, &profile.RetrieveQuery{
		OwnerID: principal.OwnerID, AllowedAgents: []string{"main"}, Query: "GitHub Actions", VerifiedOnly: true, MaxFacts: 10, MaxTokens: 512,
	}, now)
	if err != nil {
		t.Fatalf("Retrieve tainted predecessor: %v", err)
	}
	rendered2 := retrieved2.Render()
	if strings.Contains(rendered2, "JenkinsPipeline") {
		t.Fatalf("TurnContext leaked unverified/tainted predecessor:\n%s", rendered2)
	}
}

func TestTemporalEntityGraphAndAntiLaundering(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	rig, store := newScopedOpsRig(t, nil, now)
	svc := rig.module.Service()
	ctx := t.Context()

	seedEventForTemporal(t, rig.DB, "sess-ent", "evt-ent-1", now)
	if _, err := svc.ProposeTemporalFact(ctx, &profile.TemporalProposal{
		OwnerID: principal.OwnerID, AgentID: "main", Category: "person", Key: "Alice", Value: "Tech lead on Aura",
		Entities: []profile.EntityLinkInput{{Kind: profile.EntityKindPerson, Name: "Alice", Aliases: []string{"Ali"}, Role: profile.EntityRoleSubject}},
		Evidence: &profile.Evidence{SourceEventID: "evt-ent-1", SourceDigest: "sde", Provider: "p", Model: "m", ObservedAt: now, TaintSource: "web_fetch"},
	}, now); err != nil {
		t.Fatalf("propose tainted entity fact: %v", err)
	}

	if _, err := rig.invoke(t, operation.SurfaceCLI, "profile.set", `{"category":"project","key":"aura_lead","value":"Alice leads core architecture","entities":[{"kind":"person","name":"Alice","aliases":["Alicia"],"role":"related"}]}`); err != nil {
		t.Fatalf("set verified fact with Alice entity: %v", err)
	}

	entitiesDesc, _ := rig.Registry.Descriptor("profile.entities")
	entRes, err := rig.invoke(t, operation.SurfaceCLI, "profile.entities", `{"kind":"person","query":"Alicia"}`)
	if err != nil {
		t.Fatalf("profile.entities: %v", err)
	}
	if !entitiesDesc.ResultTaint(entRes.Data) {
		t.Fatalf("profile.entities failed to taint tainted/unverified entity: %s", entRes.Data)
	}
	var parsed struct {
		Rows []struct {
			Name                string   `json:"name"`
			Aliases             []string `json:"aliases"`
			FactCount           int      `json:"fact_count"`
			UnverifiedFactCount int      `json:"unverified_fact_count"`
			TaintSource         string   `json:"taint_source"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(entRes.Data, &parsed); err != nil {
		t.Fatalf("unmarshal entities: %v", err)
	}
	if len(parsed.Rows) != 1 || parsed.Rows[0].TaintSource == "" || parsed.Rows[0].FactCount != 2 || parsed.Rows[0].UnverifiedFactCount != 1 {
		t.Fatalf("entity rows = %+v, want single converged tainted entity with fact_count=2 unverified=1", parsed.Rows)
	}

	qByAlias, err := rig.invoke(t, operation.SurfaceCLI, "profile.query", `{"entity":"Ali"}`)
	if err != nil {
		t.Fatalf("query by alias: %v", err)
	}
	if !strings.Contains(string(qByAlias.Data), "Alice leads core architecture") {
		t.Fatalf("query by entity alias missed linked fact: %s", qByAlias.Data)
	}

	entities, err := store.ListEntities(ctx, principal.OwnerID, nil, profile.EntityKindPerson, "Alice", 10)
	if err != nil || len(entities) != 1 || entities[0].TaintSource == "" {
		t.Fatalf("store entity taint cleared by verified link: %+v (%v)", entities, err)
	}

	if _, err := rig.invoke(t, operation.SurfaceCLI, "profile.set", `{"category":"project","key":"secret_ent","value":"Normal project","entities":[{"kind":"project","name":"sk-canary-secret-123456","role":"related"}]}`); !fault.HasCode(err, profile.ErrorCodeProfileInvalid) {
		t.Fatalf("secret-bearing entity err = %v, want %s", err, profile.ErrorCodeProfileInvalid)
	}
}

func TestTemporalForgetTombstonesAndRelearningGuard(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	scopes := stubRecallScopes{scopes: map[string][]string{
		"main":    {"main", "planner"},
		"planner": {"main", "planner"},
		"health":  {"health"},
	}}
	rig, store := newScopedOpsRig(t, scopes, now)
	svc := rig.module.Service()
	ctx := t.Context()

	f1, err := svc.SetTemporalFact(ctx, &profile.SetFactInput{
		OwnerID: principal.OwnerID, AgentID: "main", Category: "person", Key: "Budi", Value: "College friend",
		Entities: []profile.EntityLinkInput{{Kind: profile.EntityKindPerson, Name: "Budi", Role: profile.EntityRoleSubject}},
	}, now)
	if err != nil {
		t.Fatalf("set Budi: %v", err)
	}
	if _, err := svc.SetTemporalFact(ctx, &profile.SetFactInput{
		OwnerID: principal.OwnerID, AgentID: "main", Category: "preference", Key: "music", Value: "Jazz records",
	}, now); err != nil {
		t.Fatalf("set music: %v", err)
	}
	if _, err := store.UpsertEntity(ctx, principal.OwnerID, "main", &profile.EntityLinkInput{
		Kind: profile.EntityKindProject, Name: "OrphanProj",
	}, "", now); err != nil {
		t.Fatalf("seed orphan entity: %v", err)
	}

	outcome := rig.tool("profile.forget", `{"entity":"OrphanProj"}`)
	requireOK(t, outcome)
	orphans, err := store.FindMatchingEntities(ctx, principal.OwnerID, []string{"main"}, "OrphanProj")
	if err != nil || len(orphans) != 0 {
		t.Fatalf("orphan entity survived forget: %+v (%v)", orphans, err)
	}

	outcomeBudi := rig.tool("profile.forget", `{"entity":"Budi"}`)
	requireOK(t, outcomeBudi)
	gotBudi, err := svc.GetFact(ctx, principal.OwnerID, f1.ID)
	if err != nil || gotBudi.Status != profile.StatusDeleted {
		t.Fatalf("Budi fact not deleted: %+v (%v)", gotBudi, err)
	}
	links, err := store.ListFactEntities(ctx, f1.ID)
	if err != nil || len(links) != 0 {
		t.Fatalf("profile_fact_entity not cleaned up: %+v (%v)", links, err)
	}

	seedEventForTemporal(t, rig.DB, "sess-old", "evt-old", now.Add(-time.Hour))
	if _, err := svc.ProposeTemporalFact(ctx, &profile.TemporalProposal{
		OwnerID: principal.OwnerID, AgentID: "planner", Category: "person", Key: "Budi", Value: "College friend",
		Entities: []profile.EntityLinkInput{{Kind: profile.EntityKindPerson, Name: "Budi", Role: profile.EntityRoleSubject}},
		Evidence: &profile.Evidence{SourceEventID: "evt-old", SourceDigest: "sd-old", Provider: "p", Model: "m", ObservedAt: now.Add(-time.Hour)},
	}, now.Add(time.Minute)); !fault.HasCode(err, profile.ErrorCodeProfileConflict) {
		t.Fatalf("older restatement across shared persona not blocked by tombstone: %v", err)
	}

	seedEventForTemporal(t, rig.DB, "sess-new", "evt-new", now.Add(2*time.Hour))
	restated, err := svc.ProposeTemporalFact(ctx, &profile.TemporalProposal{
		OwnerID: principal.OwnerID, AgentID: "planner", Category: "person", Key: "Budi", Value: "College friend",
		Entities: []profile.EntityLinkInput{{Kind: profile.EntityKindPerson, Name: "Budi", Role: profile.EntityRoleSubject}},
		Evidence: &profile.Evidence{SourceEventID: "evt-new", SourceDigest: "sd-new", Provider: "p", Model: "m", ObservedAt: now.Add(2 * time.Hour)},
	}, now.Add(2*time.Hour))
	if err != nil || restated.ID == "" {
		t.Fatalf("newer restatement after cutoff failed: %+v (%v)", restated, err)
	}

	topicOutcome := rig.tool("profile.forget", `{"topic":"jazz"}`)
	requireOK(t, topicOutcome)
	seedEventForTemporal(t, rig.DB, "sess-jazz", "evt-jazz", now.Add(-time.Minute))
	if _, err := svc.ProposeTemporalFact(ctx, &profile.TemporalProposal{
		OwnerID: principal.OwnerID, AgentID: "main", Category: "preference", Key: "music", Value: "Jazz records",
		Evidence: &profile.Evidence{SourceEventID: "evt-jazz", SourceDigest: "sd-jazz", Provider: "p", Model: "m", ObservedAt: now.Add(-time.Minute)},
	}, now.Add(time.Minute)); !fault.HasCode(err, profile.ErrorCodeProfileConflict) {
		t.Fatalf("topic tombstone did not block older restatement: %v", err)
	}

	if _, err := svc.SetTemporalFact(ctx, &profile.SetFactInput{
		OwnerID: principal.OwnerID, AgentID: "main", Category: "routine", Key: "gym", Value: "Morning run",
	}, now); err != nil {
		t.Fatalf("set routine: %v", err)
	}
	catOutcome := rig.tool("profile.forget", `{"category":"routine","key":"gym"}`)
	requireOK(t, catOutcome)
	seedEventForTemporal(t, rig.DB, "sess-gym", "evt-gym", now.Add(-time.Minute))
	if _, err := svc.ProposeTemporalFact(ctx, &profile.TemporalProposal{
		OwnerID: principal.OwnerID, AgentID: "main", Category: "routine", Key: "gym", Value: "Evening run",
		Evidence: &profile.Evidence{SourceEventID: "evt-gym", SourceDigest: "sd-gym", Provider: "p", Model: "m", ObservedAt: now.Add(-time.Minute)},
	}, now.Add(time.Minute)); !fault.HasCode(err, profile.ErrorCodeProfileConflict) {
		t.Fatalf("category tombstone did not block older restatement: %v", err)
	}
}

func TestTemporalPersonaIsolationAndRekey(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	scopes := stubRecallScopes{scopes: map[string][]string{
		"main":    {"main", "planner"},
		"planner": {"main", "planner"},
		"health":  {"health"},
	}}
	rig, store := newScopedOpsRig(t, scopes, now)
	svc := rig.module.Service()
	ctx := t.Context()

	mainFact, err := svc.SetTemporalFact(ctx, &profile.SetFactInput{
		OwnerID: principal.OwnerID, AgentID: "main", Category: "workflow", Key: "lang", Value: "Go",
	}, now)
	if err != nil {
		t.Fatalf("set main fact: %v", err)
	}
	healthFact, err := svc.SetTemporalFact(ctx, &profile.SetFactInput{
		OwnerID: principal.OwnerID, AgentID: "health", Category: "routine", Key: "sleep", Value: "10pm",
	}, now)
	if err != nil {
		t.Fatalf("set health fact: %v", err)
	}

	healthBlocks, err := rig.module.TurnContext(ctx, &turn.TurnRequest{
		SessionID: "s-health", AgentID: "health", PrincipalClass: principal.ClassOwner,
	})
	if err != nil {
		t.Fatalf("health TurnContext: %v", err)
	}
	var healthText strings.Builder
	for _, b := range healthBlocks {
		healthText.WriteString(b.Content)
	}
	if !strings.Contains(healthText.String(), "10pm") || strings.Contains(healthText.String(), "Go") {
		t.Fatalf("health TurnContext leaked cross-persona fact:\n%s", healthText.String())
	}
	plannerBlocks, err := rig.module.TurnContext(ctx, &turn.TurnRequest{
		SessionID: "s-planner", AgentID: "planner", PrincipalClass: principal.ClassOwner,
	})
	if err != nil {
		t.Fatalf("planner TurnContext: %v", err)
	}
	var plannerText strings.Builder
	for _, b := range plannerBlocks {
		plannerText.WriteString(b.Content)
	}
	if !strings.Contains(plannerText.String(), "Go") || strings.Contains(plannerText.String(), "10pm") {
		t.Fatalf("planner TurnContext failed shared/private isolation:\n%s", plannerText.String())
	}
	guestBlocks, err := rig.module.TurnContext(ctx, &turn.TurnRequest{
		SessionID: "s-guest", AgentID: "main", PrincipalClass: principal.ClassPublic,
	})
	if err != nil || len(guestBlocks) != 0 {
		t.Fatalf("public TurnContext = %+v (%v), want empty", guestBlocks, err)
	}

	if _, err := svc.GetFactScoped(ctx, principal.OwnerID, []string{"health"}, mainFact.ID); !fault.HasCode(err, profile.ErrorCodeProfileNotFound) {
		t.Fatalf("health read main fact err = %v, want %s", err, profile.ErrorCodeProfileNotFound)
	}
	if _, err := svc.GetFactScoped(ctx, principal.OwnerID, []string{"main", "planner"}, healthFact.ID); !fault.HasCode(err, profile.ErrorCodeProfileNotFound) {
		t.Fatalf("shared read health fact err = %v, want %s", err, profile.ErrorCodeProfileNotFound)
	}

	rekeyDB := operationtest.OpenDatabase(t, profile.Schema())
	rkStore, err := profile.NewSQLiteStore(rekeyDB)
	if err != nil {
		t.Fatalf("NewSQLiteStore rekey: %v", err)
	}
	rkSvc, err := profile.NewService(rkStore, profile.ServiceOptions{MinConfidence: 0.70})
	if err != nil {
		t.Fatalf("NewService rekey: %v", err)
	}
	if _, err := rkSvc.SetTemporalFact(ctx, &profile.SetFactInput{
		OwnerID: "owner-from", AgentID: "main", Category: "workflow", Key: "editor", Value: "neovim",
		Entities: []profile.EntityLinkInput{{Kind: profile.EntityKindProject, Name: "Aura", Aliases: []string{"AuraApp"}, Role: profile.EntityRoleRelated}},
	}, now); err != nil {
		t.Fatalf("seed from fact 1: %v", err)
	}
	if _, err := rkSvc.SetTemporalFact(ctx, &profile.SetFactInput{
		OwnerID: "owner-from", AgentID: "main", Category: "workflow", Key: "shell", Value: "zsh",
		Entities: []profile.EntityLinkInput{{Kind: profile.EntityKindProject, Name: "Aura", Aliases: []string{"AuraCLI"}, Role: profile.EntityRoleRelated}},
	}, now); err != nil {
		t.Fatalf("seed from fact 2: %v", err)
	}
	if _, err := rekeyDB.ExecContext(ctx, `UPDATE profile_entity SET taint_source = 'web_fetch' WHERE owner_id = 'owner-from' AND canonical_key = 'aura'`); err != nil {
		t.Fatalf("taint from entity: %v", err)
	}
	if _, err := rkSvc.SetTemporalFact(ctx, &profile.SetFactInput{
		OwnerID: "owner-to", AgentID: "main", Category: "workflow", Key: "editor", Value: "neovim",
		Entities: []profile.EntityLinkInput{{Kind: profile.EntityKindProject, Name: "Aura", Aliases: []string{"AuraCore"}, Role: profile.EntityRoleRelated}},
	}, now); err != nil {
		t.Fatalf("seed to colliding fact: %v", err)
	}
	if _, err := rekeyDB.ExecContext(ctx, `INSERT INTO profile_forget_tombstone (id, owner_id, agent_id, scope_kind, topic_query, source_cutoff_at, created_at)
		VALUES ('pft-1', 'owner-from', 'main', 'topic', 'secret', '2026-06-01T12:00:00Z', '2026-06-01T12:00:00Z')`); err != nil {
		t.Fatalf("seed tombstone: %v", err)
	}
	if _, err := rekeyDB.ExecContext(ctx, `INSERT INTO profile_consolidation_cursor (owner_id, agent_id, last_doc_created_at, last_doc_id, last_run_at, last_outcome, merged_count, superseded_count, distilled_count, faded_count)
		VALUES
		('owner-from', 'main', '2026-05-01T00:00:00Z', 'd1', '2026-06-01T12:00:00Z', 'ok', 2, 1, 3, 4),
		('owner-to', 'main', '2026-05-15T00:00:00Z', 'd5', '2026-06-01T12:00:00Z', 'ok', 5, 2, 1, 1)`); err != nil {
		t.Fatalf("seed cursors: %v", err)
	}

	rekeyer, err := profile.NewRekeyer(rekeyDB)
	if err != nil {
		t.Fatalf("NewRekeyer: %v", err)
	}
	report, err := principal.Rekey(ctx, rekeyDB, []principal.OwnerMove{{From: "owner-from", To: "owner-to"}}, true, []principal.Rekeyer{rekeyer})
	if err != nil {
		t.Fatalf("Rekey: %v", err)
	}
	if report.Count(principal.RekeyLineProfileFactConflicts) != 1 {
		t.Fatalf("rekey conflicts = %d, want 1", report.Count(principal.RekeyLineProfileFactConflicts))
	}
	mergedEnts, err := rkStore.ListEntities(ctx, "owner-to", nil, profile.EntityKindProject, "Aura", 10)
	if err != nil || len(mergedEnts) != 1 || mergedEnts[0].TaintSource != "web_fetch" || len(mergedEnts[0].Aliases) < 3 {
		t.Fatalf("merged entity = %+v (%v), want 1 entity with preserved taint and merged aliases", mergedEnts, err)
	}
	var tombOwner string
	if err := rekeyDB.QueryRowContext(ctx, `SELECT owner_id FROM profile_forget_tombstone WHERE id = 'pft-1'`).Scan(&tombOwner); err != nil || tombOwner != "owner-to" {
		t.Fatalf("tombstone owner = %q (%v), want owner-to", tombOwner, err)
	}
	var curAt string
	var curMerged int
	if err := rekeyDB.QueryRowContext(ctx, `SELECT last_doc_created_at, merged_count FROM profile_consolidation_cursor WHERE owner_id = 'owner-to' AND agent_id = 'main'`).Scan(&curAt, &curMerged); err != nil || curAt != "2026-05-01T00:00:00Z" || curMerged != 7 {
		t.Fatalf("merged cursor = (%q, %d, %v), want (2026-05-01T00:00:00Z, 7)", curAt, curMerged, err)
	}
	_ = store
}

func TestTemporalReviewRegressions(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	t.Run("rekey isolates colliding fact entities and compares RFC3339Nano watermarks by instant", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		db := operationtest.OpenDatabase(t, profile.Schema())
		st, err := profile.NewSQLiteStore(db)
		if err != nil {
			t.Fatalf("NewSQLiteStore: %v", err)
		}
		svc, err := profile.NewService(st, profile.ServiceOptions{MinConfidence: 0.70})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		if _, err := svc.SetTemporalFact(ctx, &profile.SetFactInput{
			OwnerID: "from", AgentID: "main", Category: "workflow", Key: "editor", Value: "neovim",
			Entities: []profile.EntityLinkInput{{Kind: profile.EntityKindProject, Name: "SharedProj", Role: profile.EntityRoleRelated}},
		}, now); err != nil {
			t.Fatalf("seed colliding from fact: %v", err)
		}
		if _, err := db.ExecContext(ctx, `UPDATE profile_entity SET taint_source = 'from_taint' WHERE owner_id = 'from' AND canonical_key = 'sharedproj'`); err != nil {
			t.Fatalf("taint from entity: %v", err)
		}
		if _, err := svc.SetTemporalFact(ctx, &profile.SetFactInput{
			OwnerID: "to", AgentID: "main", Category: "workflow", Key: "editor", Value: "neovim",
			Entities: []profile.EntityLinkInput{{Kind: profile.EntityKindProject, Name: "SharedProj", Role: profile.EntityRoleRelated}},
		}, now); err != nil {
			t.Fatalf("seed colliding to fact: %v", err)
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO profile_consolidation_cursor (owner_id, agent_id, last_doc_created_at, last_doc_id, last_run_at, last_outcome, merged_count, superseded_count, distilled_count, faded_count)
			VALUES
			('from', 'main', '2026-05-01T10:00:00.5Z', 'd-later', '2026-06-01T12:00:00Z', 'ok', 1, 0, 0, 0),
			('to', 'main', '2026-05-01T10:00:00Z', 'd-earlier', '2026-06-01T12:00:00Z', 'ok', 2, 0, 0, 0),
			('from', 'tie', '2026-05-01T10:00:00Z', 'doc-a', '2026-06-01T12:00:00Z', 'ok', 1, 0, 0, 0),
			('to', 'tie', '2026-05-01T10:00:00Z', 'doc-b', '2026-06-01T12:00:00Z', 'ok', 1, 0, 0, 0)`); err != nil {
			t.Fatalf("seed fractional cursors: %v", err)
		}

		rk, err := profile.NewRekeyer(db)
		if err != nil {
			t.Fatalf("NewRekeyer: %v", err)
		}
		report, err := principal.Rekey(ctx, db, []principal.OwnerMove{{From: "from", To: "to"}}, true, []principal.Rekeyer{rk})
		if err != nil {
			t.Fatalf("Rekey: %v", err)
		}
		if report.Count(principal.RekeyLineProfileFactConflicts) != 1 {
			t.Fatalf("conflicts = %d, want 1", report.Count(principal.RekeyLineProfileFactConflicts))
		}
		toEnts, err := st.ListEntities(ctx, "to", nil, profile.EntityKindProject, "SharedProj", 10)
		if err != nil || len(toEnts) != 1 || toEnts[0].TaintSource != "" || toEnts[0].FactCount != 1 {
			t.Fatalf("to entities leaked from conflicted fact: %+v (%v)", toEnts, err)
		}
		fromEnts, err := st.ListEntities(ctx, "from", nil, profile.EntityKindProject, "SharedProj", 10)
		if err != nil || len(fromEnts) != 1 || fromEnts[0].FactCount != 1 {
			t.Fatalf("from entity lost for remaining conflicted fact: %+v (%v)", fromEnts, err)
		}

		var mainAt, mainID, tieID string
		if err := db.QueryRowContext(ctx, `SELECT last_doc_created_at, last_doc_id FROM profile_consolidation_cursor WHERE owner_id = 'to' AND agent_id = 'main'`).Scan(&mainAt, &mainID); err != nil {
			t.Fatalf("query main cursor: %v", err)
		}
		if mainAt != "2026-05-01T10:00:00Z" || mainID != "d-earlier" {
			t.Fatalf("main cursor = (%q, %q), want earlier instant (2026-05-01T10:00:00Z, d-earlier)", mainAt, mainID)
		}
		if err := db.QueryRowContext(ctx, `SELECT last_doc_id FROM profile_consolidation_cursor WHERE owner_id = 'to' AND agent_id = 'tie'`).Scan(&tieID); err != nil {
			t.Fatalf("query tie cursor: %v", err)
		}
		if tieID != "doc-a" {
			t.Fatalf("tie cursor id = %q, want doc-a", tieID)
		}
	})

	t.Run("accept refuses superseded facts and owner-wide CLI forget fans tombstones to zero-row shared personas", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		scopes := stubRecallScopes{scopes: map[string][]string{
			"main":    {"main", "planner", "researcher"},
			"planner": {"main", "planner", "researcher"},
		}}
		rig, _ := newScopedOpsRig(t, scopes, now)
		svc := rig.module.Service()

		f1, err := svc.SetTemporalFact(ctx, &profile.SetFactInput{
			OwnerID: principal.OwnerID, AgentID: "main", Category: "identity", Key: "city", Value: "Bandung",
		}, now)
		if err != nil {
			t.Fatalf("set Bandung: %v", err)
		}
		if _, err := svc.SetTemporalFact(ctx, &profile.SetFactInput{
			OwnerID: principal.OwnerID, AgentID: "main", Category: "identity", Key: "city", Value: "Jakarta",
		}, now.Add(time.Second)); err != nil {
			t.Fatalf("set Jakarta: %v", err)
		}
		if _, err := svc.AcceptFactWithOptions(ctx, principal.OwnerID, nil, f1.ID, true, now.Add(2*time.Second)); !fault.HasCode(err, profile.ErrorCodeProfileConflict) {
			t.Fatalf("AcceptFact on superseded err = %v, want %s", err, profile.ErrorCodeProfileConflict)
		}
		if _, err := rig.invoke(t, operation.SurfaceCLI, "profile.set", `{"category":"project","key":"bad_ent","value":"Normal","entities":[{"kind":"project","name":"bad\u202ename"}]}`); !fault.HasCode(err, profile.ErrorCodeProfileInvalid) {
			t.Fatalf("bidi entity name err = %v, want %s", err, profile.ErrorCodeProfileInvalid)
		}

		fHobby, err := svc.SetTemporalFact(ctx, &profile.SetFactInput{
			OwnerID: principal.OwnerID, AgentID: "main", Category: "preference", Key: "hobby", Value: "Chess",
		}, now)
		if err != nil {
			t.Fatalf("set hobby: %v", err)
		}
		if _, err := rig.apply(t, operation.SurfaceCLI, "profile.forget", `{"id":"`+fHobby.ID+`"}`); err != nil {
			t.Fatalf("CLI owner-wide forget: %v", err)
		}
		seedEventForTemporal(t, rig.DB, "sess-zero-row-persona", "evt-zero-row-persona", now.Add(-time.Minute))
		if _, err := svc.ProposeTemporalFact(ctx, &profile.TemporalProposal{
			OwnerID: principal.OwnerID, AgentID: "researcher", Category: "preference", Key: "hobby", Value: "Chess",
			Evidence: &profile.Evidence{SourceEventID: "evt-zero-row-persona", SourceDigest: "sd-zero", Provider: "p", Model: "m", ObservedAt: now.Add(-time.Minute)},
		}, now.Add(time.Minute)); !fault.HasCode(err, profile.ErrorCodeProfileConflict) {
			t.Fatalf("zero-row shared persona researcher was not blocked by owner-wide forget tombstone: %v", err)
		}
	})
}
