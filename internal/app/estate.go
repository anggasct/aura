package app

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/quotedprintable"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/channels/email"
	"github.com/anggasct/aura/internal/modules/archive"
	"github.com/anggasct/aura/internal/modules/constitution"
	"github.com/anggasct/aura/internal/modules/inbox"
	"github.com/anggasct/aura/internal/modules/mesh"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/turn"
)

const estateReason = "estate"

// estateRestTables hold what the owner and Aura produced that nobody else can
// receive. It is erased together with everything that was not chosen.
var estateRestTables = []string{
	"meeting_memory_link", "meeting_note_item", "meeting_note", "meeting_followup_draft", "meeting_ignore",
	"meeting_segment", "meeting_speaker", "meeting",
	"telephony_transcript_turn", "telephony_call",
	"inbox_update", "broadcast_item",
	"command_run_message", "command_run_outbox", "command_run_step", "command_run_worker", "command_run",
	"canvas_interaction", "canvas_panel",
	"purchase_receipt", "purchase_dispute", "purchase_virtual_card", "purchase_order", "purchase_spend_ledger",
	"smarthome_event_log", "ambient_event_log", "home_dismissed",
	"desktop_action_audit",
	"saved_view_form_draft", "saved_view_run", "saved_view_version", "saved_view",
	"limitation_triage_event", "limitation_occurrence", "limitation_entry",
	"bot_test_result", "bot_test", "bot_day", "bot_person",
	"child_completion_outbox", "child_message", "child_run",
	"staff_clarification", "staff_group_task", "staff_group_child", "staff_group",
	"proactive_finding", "proactive_check_log",
	"generated_image",
	"session_handoff", "workspace_checkpoint",
}

// estateMemoryTables hold what Aura remembers about the owner.
var estateMemoryTables = []string{
	"memory_relation_source", "memory_relation", "memory_playbook", "memory_embedding", "memory_document",
	"memory_consolidation_run", "memory_consolidation_cursor",
	"profile_fact_entity", "profile_evidence", "profile_embedding", "profile_fact", "profile_entity",
	"profile_forget_tombstone", "profile_consolidation_cursor",
	"owner_about",
}

type appEstateData struct {
	db      *sql.DB
	archive *archive.Service
	mesh    func() *mesh.Service
	hub     *turn.SessionHub
	logger  logWarner
	workDir string
}

type logWarner interface {
	WarnContext(ctx context.Context, msg string, args ...any)
}

func (d *appEstateData) query(ctx context.Context, query string, scan func(rows *sql.Rows) error, args ...any) (retErr error) {
	rows, err := sqlite.Conn(ctx, d.db).QueryContext(ctx, query, args...)
	if err != nil {
		return sqlite.Classify(err)
	}
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (d *appEstateData) count(ctx context.Context, tables []string) (int, error) {
	total := 0
	for _, table := range tables {
		var n int
		if err := sqlite.Conn(ctx, d.db).QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table).Scan(&n); err != nil { //nolint:gosec // fixed table names
			return 0, sqlite.Classify(err)
		}
		total += n
	}
	return total, nil
}

func (d *appEstateData) Areas(ctx context.Context, ownerID string) ([]constitution.EstateArea, error) {
	var out []constitution.EstateArea
	areaRows := func(kind, query string) error {
		return d.query(ctx, query, func(rows *sql.Rows) error {
			area := constitution.EstateArea{Kind: kind, Keepable: true}
			if err := rows.Scan(&area.ID, &area.Label, &area.Items); err != nil {
				return err
			}
			out = append(out, area)
			return nil
		}, ownerID)
	}
	if err := areaRows(constitution.ResourceKindProject, `SELECT p.id, p.name,
		(SELECT COUNT(*) FROM session s WHERE s.owner_id = p.owner_id AND s.project_id = p.id)
		FROM project p WHERE p.owner_id = ? ORDER BY p.name, p.id`); err != nil {
		return nil, err
	}

	var chats int
	if err := sqlite.Conn(ctx, d.db).QueryRowContext(ctx, `SELECT COUNT(*) FROM session WHERE owner_id = ?`, ownerID).Scan(&chats); err != nil {
		return nil, sqlite.Classify(err)
	}
	memories, err := d.count(ctx, []string{"memory_document", "profile_fact", "memory_playbook"})
	if err != nil {
		return nil, err
	}
	out = append(out,
		constitution.EstateArea{Kind: constitution.ResourceKindSession, ID: constitution.EstateKeepAll, Label: "All chats and their files", Items: chats, Keepable: true},
		constitution.EstateArea{Kind: constitution.ResourceKindMemoryDoc, ID: constitution.EstateKeepAll, Label: "What Aura remembers", Items: memories, Keepable: true},
	)

	// The knowledge and goal tables belong to the whole install, which has one owner.
	if err := d.query(ctx, `SELECT c.id, c.id, (SELECT COUNT(*) FROM kb_source s WHERE s.collection = c.id)
		FROM kb_collection c WHERE EXISTS (SELECT 1 FROM kb_source s WHERE s.collection = c.id) ORDER BY c.id`,
		func(rows *sql.Rows) error {
			area := constitution.EstateArea{Kind: constitution.ResourceKindKBCollection, Keepable: true}
			if err := rows.Scan(&area.ID, &area.Label, &area.Items); err != nil {
				return err
			}
			out = append(out, area)
			return nil
		}); err != nil {
		return nil, err
	}
	if err := areaRows(constitution.ResourceKindGoal,
		`SELECT id, title, 1 FROM goal WHERE owner_id = ? ORDER BY title, id`); err != nil {
		return nil, err
	}

	rest, err := d.count(ctx, estateRestTables)
	if err != nil {
		return nil, err
	}
	return append(out, constitution.EstateArea{
		Kind: constitution.ResourceKindArchiveStream, ID: constitution.EstateKeepAll,
		Label: "Meetings, calls, purchases, home history and everything else", Items: rest,
	}), nil
}

type estateChoice struct {
	projects map[string]bool
	goals    map[string]bool
	kb       map[string]bool
	allChats bool
	memory   bool
}

func readEstateChoice(keep []constitution.EstateKeep) estateChoice {
	c := estateChoice{projects: map[string]bool{}, goals: map[string]bool{}, kb: map[string]bool{}}
	for _, k := range keep {
		switch k.Kind {
		case constitution.ResourceKindProject:
			c.projects[k.ID] = true
		case constitution.ResourceKindGoal:
			c.goals[k.ID] = true
		case constitution.ResourceKindKBCollection:
			c.kb[k.ID] = true
		case constitution.ResourceKindSession:
			c.allChats = true
		case constitution.ResourceKindMemoryDoc:
			c.memory = true
		}
	}
	return c
}

// sessions splits the owner's chats into the ones handed over and the rest.
// A kept project keeps its chats.
func (d *appEstateData) sessions(ctx context.Context, ownerID string, choice *estateChoice) (kept, rest []string, err error) {
	err = d.query(ctx, `SELECT id, COALESCE(project_id, '') FROM session WHERE owner_id = ? ORDER BY id`, func(rows *sql.Rows) error {
		var id, project string
		if err := rows.Scan(&id, &project); err != nil {
			return err
		}
		if choice.allChats || choice.projects[project] {
			kept = append(kept, id)
		} else {
			rest = append(rest, id)
		}
		return nil
	}, ownerID)
	return kept, rest, err
}

func (d *appEstateData) jsonRows(ctx context.Context, keep map[string]bool, query string, args ...any) ([]json.RawMessage, error) {
	var out []json.RawMessage
	err := d.query(ctx, query, func(rows *sql.Rows) error {
		var id, record string
		if err := rows.Scan(&id, &record); err != nil {
			return err
		}
		if keep[id] {
			out = append(out, json.RawMessage(record))
		}
		return nil
	}, args...)
	return out, err
}

func (d *appEstateData) Export(ctx context.Context, ownerID string, keep []constitution.EstateKeep, w io.Writer) error {
	if d.archive == nil {
		return fault.New(constitution.ErrorCodeUnavailable, "the export service is not available")
	}
	choice := readEstateChoice(keep)
	kept, _, err := d.sessions(ctx, ownerID, &choice)
	if err != nil {
		return err
	}
	selection := &archive.Selection{Sessions: map[string]bool{}, Goals: choice.goals, Memory: choice.memory, Extra: map[string][]json.RawMessage{}}
	for _, id := range kept {
		selection.Sessions[id] = true
	}
	projects, err := d.jsonRows(ctx, choice.projects, `SELECT id, json_object('id', id, 'name', name, 'instructions', instructions)
		FROM project WHERE owner_id = ? ORDER BY id`, ownerID)
	if err != nil {
		return err
	}
	documents, err := d.jsonRows(ctx, choice.kb, `SELECT s.collection, json_object('collection', s.collection, 'name', s.label, 'source', s.uri,
		'text', (SELECT group_concat(content, char(10)) FROM (SELECT content FROM kb_chunk c WHERE c.source_id = s.id ORDER BY ordinal)))
		FROM kb_source s ORDER BY s.collection, s.uri`)
	if err != nil {
		return err
	}
	selection.Extra["projects.jsonl"] = projects
	selection.Extra["knowledge_documents.jsonl"] = documents

	dir, err := os.MkdirTemp(d.workDir, "estate-export-*")
	if err != nil {
		return fault.Wrap(constitution.ErrorCodeInternal, "create export folder", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "handover.tar")
	if _, err := d.archive.Export(ctx, ownerID, &archive.ExportRequest{OutputPath: path, Selection: selection}); err != nil {
		return err
	}
	if _, err := d.archive.Verify(ctx, ownerID, &archive.VerifyRequest{InputPath: path}); err != nil {
		return err
	}
	file, err := os.Open(path) //nolint:gosec // path inside the folder created above
	if err != nil {
		return fault.Wrap(constitution.ErrorCodeInternal, "read export", err)
	}
	defer func() { _ = file.Close() }()
	_, err = io.Copy(w, file)
	return err
}

// Destroy erases everything that was not chosen. It is safe to run again after
// a partial failure.
func (d *appEstateData) Destroy(ctx context.Context, ownerID string, keep []constitution.EstateKeep) (int, error) {
	if d.archive == nil {
		return 0, fault.New(constitution.ErrorCodeUnavailable, "the erase service is not available")
	}
	choice := readEstateChoice(keep)
	_, gone, err := d.sessions(ctx, ownerID, &choice)
	if err != nil {
		return 0, err
	}
	for _, id := range gone {
		if _, err := d.archive.Forget(ctx, ownerID, &archive.ForgetRequest{
			TargetKind: archive.TargetKindSession, TargetID: id, Reason: estateReason,
		}); err != nil {
			return 0, fmt.Errorf("erase chat: %w", err)
		}
	}
	total := len(gone)

	err = sqlite.RunInTx(ctx, d.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, d.db)
		exec := func(query string, args ...any) error {
			res, err := conn.ExecContext(txCtx, query, args...)
			if err != nil {
				return sqlite.Classify(err)
			}
			if n, err := res.RowsAffected(); err == nil {
				total += int(n)
			}
			return nil
		}
		if _, err := conn.ExecContext(txCtx, `PRAGMA defer_foreign_keys = ON`); err != nil {
			return sqlite.Classify(err)
		}
		tables := estateRestTables
		if !choice.memory {
			tables = slices.Concat(estateMemoryTables, tables)
		}
		for _, table := range tables {
			if err := exec(`DELETE FROM ` + table); err != nil { //nolint:gosec // fixed table names
				return fmt.Errorf("erase %s: %w", table, err)
			}
		}
		keptGoals, keptKB, keptProjects := estateIDList(choice.goals), estateIDList(choice.kb), estateIDList(choice.projects)
		for _, statement := range []struct {
			query string
			args  []any
		}{
			{`DELETE FROM goal WHERE id NOT IN (SELECT value FROM json_each(?))`, []any{keptGoals}},
			{`DELETE FROM kb_source WHERE collection NOT IN (SELECT value FROM json_each(?))`, []any{keptKB}},
			{`DELETE FROM kb_folder WHERE collection NOT IN (SELECT value FROM json_each(?))`, []any{keptKB}},
			{`UPDATE session SET project_id = NULL WHERE owner_id = ? AND project_id NOT IN (SELECT value FROM json_each(?))`, []any{ownerID, keptProjects}},
			{`DELETE FROM project WHERE owner_id = ? AND id NOT IN (SELECT value FROM json_each(?))`, []any{ownerID, keptProjects}},
		} {
			if err := exec(statement.query, statement.args...); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	d.tellCopies(ctx, ownerID, gone)
	return total, nil
}

func estateIDList(set map[string]bool) string {
	ids := make([]string, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	raw, err := json.Marshal(ids)
	if err != nil {
		return "[]"
	}
	return string(raw)
}

// tellCopies makes standby servers and companion apps drop what they cached.
func (d *appEstateData) tellCopies(ctx context.Context, ownerID string, sessions []string) {
	if d.mesh != nil {
		if svc := d.mesh(); svc != nil {
			for _, id := range sessions {
				if _, _, err := svc.AppendLocal(ctx, ownerID, &mesh.AppendRequest{
					StreamKind: mesh.StreamTombstone,
					Payload:    mesh.MutationPayload{TargetID: id, TargetKind: archive.TargetKindSession},
				}); err != nil {
					d.logger.WarnContext(ctx, "estate erasure was not passed to the other servers", "component", "constitution", "err", err)
					break
				}
			}
		}
	}
	epoch, err := storage.IncrementDataEpoch(ctx, d.db)
	if err != nil {
		d.logger.WarnContext(ctx, "estate erasure could not reset app caches", "component", "constitution", "err", err)
		return
	}
	d.hub.SetDataEpoch(epoch)
}

type appEstateMail struct {
	cfg constitution.NoticeMail
	now func() time.Time
}

func (m *appEstateMail) account() *email.Account {
	return &email.Account{
		Name:    "estate-notices",
		Address: m.cfg.From,
		SMTP: email.SMTPConfig{
			Host: m.cfg.Host, Port: m.cfg.Port, Username: m.cfg.Username, PasswordRef: m.cfg.PasswordRef,
		},
	}
}

func (m *appEstateMail) Configured() bool { return m.cfg.Configured() }

func (m *appEstateMail) Check(ctx context.Context) error {
	return email.CheckSMTP(ctx, m.account())
}

func (m *appEstateMail) Send(ctx context.Context, message *constitution.TrusteeMessage) error {
	mailer, err := email.NewSMTPMailer(m.account())
	if err != nil {
		return err
	}
	raw, err := composeEstateMail(m.cfg.From, message, m.now())
	if err != nil {
		return err
	}
	return mailer.Submit(ctx, &email.Submission{From: m.cfg.From, To: message.To, Message: raw})
}

func composeEstateMail(from string, message *constitution.TrusteeMessage, now time.Time) ([]byte, error) {
	if strings.ContainsAny(from+message.To+message.Subject, "\r\n") {
		return nil, fault.New(constitution.ErrorCodeInvalidArgument, "mail headers must be a single line")
	}
	domain := "localhost"
	if _, after, ok := strings.Cut(from, "@"); ok {
		domain = after
	}
	var out bytes.Buffer
	for _, header := range []string{
		"From: " + from,
		"To: " + message.To,
		"Subject: " + mime.QEncoding.Encode("utf-8", message.Subject),
		"Date: " + now.Format(time.RFC1123Z),
		fmt.Sprintf("Message-ID: <estate-%d@%s>", now.UnixNano(), domain),
		"MIME-Version: 1.0",
		"Content-Type: text/plain; charset=utf-8",
		"Content-Transfer-Encoding: quoted-printable",
	} {
		out.WriteString(header + "\r\n")
	}
	out.WriteString("\r\n")
	body := quotedprintable.NewWriter(&out)
	if _, err := io.WriteString(body, strings.ReplaceAll(message.Body, "\n", "\r\n")+"\r\n"); err != nil {
		return nil, fault.Wrap(constitution.ErrorCodeInternal, "write mail body", err)
	}
	if err := body.Close(); err != nil {
		return nil, fault.Wrap(constitution.ErrorCodeInternal, "write mail body", err)
	}
	return out.Bytes(), nil
}

type appEstateAlerts struct {
	notifier *appConstitutionLimitsNotifier
}

func (a *appEstateAlerts) Alert(ctx context.Context, ownerID string, alert *constitution.EstateAlert) error {
	a.notifier.deliver(ctx, &constitutionAlert{
		ownerID: ownerID, dedupeKey: alert.Key, refID: "estate", title: alert.Title, body: alert.Body,
		urgent: alert.Urgent, collapseKey: "estate:" + alert.Key, updateKind: inbox.UpdateKindNotice,
		eventType: appdevice.PushEventProactiveAlert,
	})
	return nil
}

const estateClockInterval = 5 * time.Minute

// runEstateClock moves the estate forward on boot and every few minutes.
func runEstateClock(ctx context.Context, svc *constitution.Service, logger logWarner) {
	ticker := time.NewTicker(estateClockInterval)
	defer ticker.Stop()
	for {
		if _, err := svc.EvaluateDeadManSwitch(ctx, principal.OwnerID); err != nil && !constitution.IsCode(err, constitution.ErrorCodeNotFound) {
			logger.WarnContext(ctx, "estate evaluation failed", "component", "constitution", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func recordEstateActivity(ctx context.Context, svc *constitution.Service, ownerID string, logger logWarner) {
	if err := svc.RecordOwnerActivity(ctx, ownerID); err != nil {
		logger.WarnContext(ctx, "record owner activity failed", "component", "constitution", "err", err)
	}
}

type appEstateService struct {
	svc    *constitution.Service
	logger logWarner
}

func estateJSON(v any, err error) (json.RawMessage, error) {
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, fault.Wrap(constitution.ErrorCodeInternal, "encode estate response", err)
	}
	return raw, nil
}

func (a *appEstateService) Status(ctx context.Context, ownerID string) (json.RawMessage, error) {
	status, err := a.svc.EstateState(ctx, ownerID)
	return estateJSON(status, err)
}

func (a *appEstateService) Overview(ctx context.Context, ownerID string) (json.RawMessage, error) {
	overview, err := a.svc.EstateOverview(ctx, ownerID)
	return estateJSON(overview, err)
}

func (a *appEstateService) Setup(ctx context.Context, ownerID string, in *appchannel.EstateSetupInput) (json.RawMessage, error) {
	req := &constitution.EstateSetupRequest{
		ThresholdK: in.ThresholdK, DeadManWindowDays: in.DeadManWindowDays,
		KeepHomeSafetyRules: in.KeepHomeSafetyRules, NoticeText: in.NoticeText,
		DestroyConfirmation: in.DestroyConfirmation,
	}
	for _, p := range in.People {
		req.People = append(req.People, constitution.EstatePersonInput(p))
	}
	for _, k := range in.Keep {
		req.Keep = append(req.Keep, constitution.EstateKeep(k))
	}
	res, err := a.svc.SetupEstate(ctx, ownerID, req)
	return estateJSON(res, err)
}

func (a *appEstateService) Confirm(ctx context.Context, ownerID, personID, code string) error {
	return a.svc.ConfirmEstatePerson(ctx, ownerID, personID, code)
}

func (a *appEstateService) Remind(ctx context.Context, ownerID, personID string) error {
	return a.svc.RemindEstatePerson(ctx, ownerID, personID)
}

func (a *appEstateService) TestNotice(ctx context.Context, ownerID string) (int, error) {
	return a.svc.SendEstateTestNotice(ctx, ownerID)
}

func parseEstateShares(texts []string) ([]constitution.ShareEnvelope, error) {
	if len(texts) > constitution.MaxEstatePeople {
		return nil, fault.New(constitution.ErrorCodeEstateQuorumError, "these parts do not open it")
	}
	shares := make([]constitution.ShareEnvelope, 0, len(texts))
	for _, text := range texts {
		share, err := constitution.ParseShareText(text)
		if err != nil {
			return nil, fault.New(constitution.ErrorCodeEstateQuorumError, "these parts do not open it")
		}
		shares = append(shares, share)
	}
	return shares, nil
}

func (a *appEstateService) VerifyShares(ctx context.Context, ownerID string, texts []string) error {
	shares, err := parseEstateShares(texts)
	if err != nil {
		return err
	}
	return a.svc.VerifyEstateShares(ctx, ownerID, shares)
}

func (a *appEstateService) Checkin(ctx context.Context, ownerID, nonce string) (json.RawMessage, error) {
	res, err := a.svc.EstateCheckin(ctx, ownerID, &constitution.EstateCheckinRequest{ChallengeNonce: nonce})
	return estateJSON(res, err)
}

func (a *appEstateService) SetAway(ctx context.Context, ownerID string, until time.Time) error {
	return a.svc.SetEstateAway(ctx, ownerID, until)
}

// Resume starts Aura again only when the estate stopped it, so this cannot
// lift a stop the owner set for another reason.
func (a *appEstateService) Resume(ctx context.Context, ownerID string) error {
	status, err := a.svc.EstateState(ctx, ownerID)
	if err != nil {
		return err
	}
	if status.State != constitution.DeadManStateHaltedAwaitingQuorum && status.State != constitution.DeadManStateOpenPendingShred {
		return fault.New(constitution.ErrorCodeConflict, "Aura was not stopped because you were away")
	}
	_, _, err = a.svc.ResumeWithVerifiedOwnerProof(ctx, ownerID)
	return err
}

func (a *appEstateService) Open(ctx context.Context, ownerID string, texts []string, deliver func(r io.Reader, size int64) error) error {
	shares, err := parseEstateShares(texts)
	if err != nil {
		return err
	}
	return a.svc.OpenEstate(ctx, ownerID, shares, deliver)
}

func (a *appEstateService) Activity(ctx context.Context, ownerID string) {
	recordEstateActivity(ctx, a.svc, ownerID, a.logger)
}
