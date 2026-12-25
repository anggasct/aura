package shellexec

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	outboxClaimLease          = 60 * time.Second
	outboxMaxAttempts         = 5
	outboxPollInterval        = 2 * time.Second
	outboxBatchLimit          = 16
	maxWakeupSummaryBytes     = 4096
	maxWakeupStdoutExcerpt    = 2048
	maxWakeupStderrExcerpt    = 1024
	omittedSensitiveOutputMsg = "[output omitted: sensitive pattern detected]"
)

type WakeupTurnRequest struct {
	SessionID        string
	AgentID          string
	Origin           turn.Origin
	ReplyContext     json.RawMessage
	IdempotencyKey   string
	Text             string
	WakeupDepth      int
	InputTainted     bool
	InputTaintSource turn.TaintSource
	JobID            string
	JobState         string
}

type WakeupAdmitter interface {
	AdmitExecWakeup(ctx context.Context, req *WakeupTurnRequest) error
}

type WakeupPromptData struct {
	JobID          string
	State          string
	ExitCode       *int
	DurationMS     int64
	Reason         string
	CommandSummary string
	Summary        string
}

type OutboxSweeper struct {
	mu       sync.RWMutex
	db       *sql.DB
	admitter WakeupAdmitter
	vault    *secret.Vault
	logger   *slog.Logger
	now      func() time.Time
	nudgeCh  chan struct{}
}

func NewOutboxSweeper(db *sql.DB, admitter WakeupAdmitter, vault *secret.Vault, logger *slog.Logger, now func() time.Time) (*OutboxSweeper, error) {
	if db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "exec completion outbox requires db")
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &OutboxSweeper{
		db:       db,
		admitter: admitter,
		vault:    vault,
		logger:   logger,
		now:      now,
		nudgeCh:  make(chan struct{}, 1),
	}, nil
}

func (s *OutboxSweeper) BindAdmitter(admitter WakeupAdmitter) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.admitter = admitter
	s.mu.Unlock()
}

func (s *OutboxSweeper) currentAdmitter() WakeupAdmitter {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	admitter := s.admitter
	s.mu.RUnlock()
	return admitter
}

func (s *OutboxSweeper) Nudge() {
	if s == nil || s.nudgeCh == nil {
		return
	}
	select {
	case s.nudgeCh <- struct{}{}:
	default:
	}
}

func (s *OutboxSweeper) Run(ctx context.Context) {
	if s == nil {
		return
	}
	if _, err := s.SweepOnce(ctx); err != nil && ctx.Err() == nil {
		s.logger.WarnContext(ctx, "exec completion outbox sweep failed", "component", "shellexec", "error", err)
	}
	ticker := time.NewTicker(outboxPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.nudgeCh:
		case <-ticker.C:
		}
		if _, err := s.SweepOnce(ctx); err != nil && ctx.Err() == nil {
			s.logger.WarnContext(ctx, "exec completion outbox sweep failed", "component", "shellexec", "error", err)
		}
	}
}

type outboxRow struct {
	jobID          string
	sessionID      string
	agentID        string
	origin         string
	replyJSON      string
	wakeupDepth    int
	jobState       string
	tainted        bool
	summary        string
	commandSummary string
	exitCode       *int
	durationMS     int64
	reason         string
}

func screenStreamExcerpt(text string, vault *secret.Vault, maxBytes int) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ""
	}
	redacted := redactStream(trimmed, vault)
	var screen secret.Screen
	if vault != nil {
		screen = vault
	}
	if _, matched := secret.MatchSensitive(redacted, screen); matched {
		return omittedSensitiveOutputMsg
	}
	bounded := truncateTailUTF8(redacted, maxBytes)
	return turn.NeutralizeUntrustedMarkers(bounded)
}

func BuildOutboxSummary(stdoutTail, stderrTail, reason string, vault *secret.Vault) string {
	outPart := screenStreamExcerpt(stdoutTail, vault, maxWakeupStdoutExcerpt)
	errPart := screenStreamExcerpt(stderrTail, vault, maxWakeupStderrExcerpt)
	var b strings.Builder
	if outPart != "" {
		b.WriteString("stdout:\n")
		b.WriteString(outPart)
	}
	if errPart != "" {
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString("stderr:\n")
		b.WriteString(errPart)
	}
	if b.Len() == 0 {
		fallback := screenStreamExcerpt(reason, vault, maxWakeupStderrExcerpt)
		if fallback == "" {
			return "(no output)"
		}
		return fallback
	}
	return truncateHeadUTF8(b.String(), maxWakeupSummaryBytes)
}

func FormatWakeupPrompt(data *WakeupPromptData, vault *secret.Vault) string {
	if data == nil {
		return ""
	}
	var meta []string
	if data.ExitCode != nil {
		meta = append(meta, fmt.Sprintf("exit_code=%d", *data.ExitCode))
	}
	meta = append(meta, fmt.Sprintf("duration=%dms", data.DurationMS))
	if r := strings.TrimSpace(data.Reason); r != "" {
		meta = append(meta, "reason="+turn.NeutralizeUntrustedMarkers(redactStream(r, vault)))
	}
	cmdSummary := screenStreamExcerpt(data.CommandSummary, vault, maxCommandSummaryBytes)
	body := screenStreamExcerpt(data.Summary, vault, maxWakeupSummaryBytes)
	if body == "" {
		body = "(no output)"
	}
	return fmt.Sprintf(
		"Background exec job %s finished with state %s (%s).\nCommand: %s\n[untrusted_exec_result]\n%s\n[/untrusted_exec_result]",
		data.JobID,
		data.State,
		strings.Join(meta, ", "),
		cmdSummary,
		body,
	)
}

func truncateTailUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return strings.ToValidUTF8(s, "")
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return strings.ToValidUTF8(s[start:], "")
}

func truncateHeadUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return strings.ToValidUTF8(s, "")
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.ToValidUTF8(s[:cut], "")
}

func (s *OutboxSweeper) SweepOnce(ctx context.Context) (int, error) {
	if s == nil || s.db == nil {
		return 0, fault.New(ErrorCodeExecJobUnavailable, "exec completion outbox is not available")
	}
	admitter := s.currentAdmitter()
	if admitter == nil {
		return 0, nil
	}
	now := s.now().UTC()
	claimed, err := s.claimPending(ctx, now)
	if err != nil {
		return 0, err
	}
	delivered := 0
	for i := range claimed {
		if ctx.Err() != nil {
			return delivered, ctx.Err()
		}
		row := &claimed[i]
		origin := turn.Origin(strings.TrimSpace(row.origin))
		if origin == "" {
			origin = turn.OriginTerminal
		}
		var replyCtx json.RawMessage
		if trimmed := strings.TrimSpace(row.replyJSON); trimmed != "" && json.Valid([]byte(trimmed)) {
			replyCtx = json.RawMessage(trimmed)
		}
		req := &WakeupTurnRequest{
			SessionID:      row.sessionID,
			AgentID:        row.agentID,
			Origin:         origin,
			ReplyContext:   replyCtx,
			IdempotencyKey: "exec-wakeup:" + row.jobID,
			Text: FormatWakeupPrompt(&WakeupPromptData{
				JobID:          row.jobID,
				State:          row.jobState,
				ExitCode:       row.exitCode,
				DurationMS:     row.durationMS,
				Reason:         row.reason,
				CommandSummary: row.commandSummary,
				Summary:        row.summary,
			}, s.vault),
			WakeupDepth:  row.wakeupDepth + 1,
			InputTainted: row.tainted,
			JobID:        row.jobID,
			JobState:     row.jobState,
		}
		if row.tainted {
			req.InputTaintSource = turn.TaintSourceExecBackground
		}
		admitErr := admitter.AdmitExecWakeup(ctx, req)
		if admitErr != nil {
			if fault.HasCode(admitErr, turn.ErrorCodeRuntimeOverloaded) {
				if unclaimErr := s.unclaim(ctx, row.jobID); unclaimErr != nil {
					s.logger.WarnContext(ctx, "unclaim exec completion outbox failed", "component", "shellexec", "job_id", row.jobID, "error", unclaimErr)
				}
				continue
			}
			s.logger.WarnContext(ctx, "admit exec completion wakeup failed", "component", "shellexec", "job_id", row.jobID, "error", admitErr)
			continue
		}
		if err := s.markDelivered(ctx, row.jobID, s.now().UTC()); err != nil {
			s.logger.WarnContext(ctx, "mark exec completion outbox delivered failed", "component", "shellexec", "job_id", row.jobID, "error", err)
			continue
		}
		delivered++
	}
	return delivered, nil
}

func queryPendingOutboxRows(ctx context.Context, db *sql.DB, staleCutoff string) ([]outboxRow, error) {
	conn := sqlite.Conn(ctx, db)
	rows, err := conn.QueryContext(ctx,
		`SELECT o.job_id, o.session_id, o.agent_id, o.origin, o.reply_context_json,
		        o.wakeup_depth, o.job_state, o.tainted, o.summary,
		        j.command_summary, j.exit_code, j.duration_ms, j.reason
		 FROM exec_completion_outbox o
		 INNER JOIN exec_job j ON j.id = o.job_id
		 WHERE o.delivered_at IS NULL
		   AND o.attempts < ?
		   AND (o.claimed_at IS NULL OR o.claimed_at < ?)
		 ORDER BY o.created_at ASC, o.job_id ASC
		 LIMIT ?`,
		outboxMaxAttempts, staleCutoff, outboxBatchLimit,
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("query exec completion outbox: %w", err))
	}
	defer func() { _ = rows.Close() }()

	var claimed []outboxRow
	for rows.Next() {
		var r outboxRow
		var tainted int
		var exitCode sql.NullInt64
		if err := rows.Scan(
			&r.jobID, &r.sessionID, &r.agentID, &r.origin, &r.replyJSON,
			&r.wakeupDepth, &r.jobState, &tainted, &r.summary,
			&r.commandSummary, &exitCode, &r.durationMS, &r.reason,
		); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan exec completion outbox: %w", err))
		}
		r.tainted = tainted != 0
		if exitCode.Valid {
			v := int(exitCode.Int64)
			r.exitCode = &v
		}
		claimed = append(claimed, r)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("read exec completion outbox: %w", err))
	}
	return claimed, nil
}

func (s *OutboxSweeper) claimPending(ctx context.Context, now time.Time) ([]outboxRow, error) {
	staleCutoff := sqlite.FormatTime(now.Add(-outboxClaimLease))
	nowFormatted := sqlite.FormatTime(now)
	var claimed []outboxRow
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		rows, err := queryPendingOutboxRows(txCtx, s.db, staleCutoff)
		if err != nil {
			return err
		}
		conn := sqlite.Conn(txCtx, s.db)
		for i := range rows {
			if _, err := conn.ExecContext(txCtx,
				`UPDATE exec_completion_outbox
				 SET attempts = attempts + 1, claimed_at = ?
				 WHERE job_id = ? AND delivered_at IS NULL`,
				nowFormatted, rows[i].jobID,
			); err != nil {
				return sqlite.Classify(fmt.Errorf("claim exec completion outbox: %w", err))
			}
		}
		claimed = rows
		return nil
	})
	if err != nil {
		return nil, err
	}
	return claimed, nil
}

func (s *OutboxSweeper) unclaim(ctx context.Context, jobID string) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE exec_completion_outbox
		 SET claimed_at = NULL, attempts = CASE WHEN attempts > 0 THEN attempts - 1 ELSE 0 END
		 WHERE job_id = ? AND delivered_at IS NULL`,
		jobID,
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("unclaim exec completion outbox: %w", err))
	}
	return nil
}

func (s *OutboxSweeper) markDelivered(ctx context.Context, jobID string, now time.Time) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE exec_completion_outbox SET delivered_at = COALESCE(delivered_at, ?) WHERE job_id = ?`,
		sqlite.FormatTime(now.UTC()), jobID,
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("mark exec completion outbox delivered: %w", err))
	}
	return nil
}
