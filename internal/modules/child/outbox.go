package child

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	maxChildWakeupDepth = 2
	outboxClaimLease    = 60 * time.Second
	outboxMaxAttempts   = 5
	outboxPollInterval  = 2 * time.Second
	outboxBatchLimit    = 16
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
	ChildID          string
	ChildAgentID     string
	ChildState       string
}

type ParentTurnAdmitter interface {
	AdmitChildWakeup(ctx context.Context, req *WakeupTurnRequest) error
}

type OutboxSweeper struct {
	mu       sync.RWMutex
	db       *sql.DB
	admitter ParentTurnAdmitter
	logger   *slog.Logger
	now      func() time.Time
	nudgeCh  chan struct{}
}

func NewOutboxSweeper(db *sql.DB, admitter ParentTurnAdmitter, logger *slog.Logger, now func() time.Time) (*OutboxSweeper, error) {
	if db == nil {
		return nil, errNilArgument("db")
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
		logger:   logger,
		now:      now,
		nudgeCh:  make(chan struct{}, 1),
	}, nil
}

func (s *OutboxSweeper) BindAdmitter(admitter ParentTurnAdmitter) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.admitter = admitter
	s.mu.Unlock()
}

func (s *OutboxSweeper) currentAdmitter() ParentTurnAdmitter {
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
		s.logger.WarnContext(ctx, "child completion outbox sweep failed", "component", "child", "error", err)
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
			s.logger.WarnContext(ctx, "child completion outbox sweep failed", "component", "child", "error", err)
		}
	}
}

type outboxRow struct {
	childID           string
	childAgentID      string
	generation        int
	parentSessionID   string
	parentAgentID     string
	parentOrigin      string
	parentReplyJSON   string
	parentWakeupDepth int
	childState        string
	tainted           bool
	summary           string
}

func FormatWakeupPrompt(childID string, generation int, childState, summary string) string {
	safeSummary := turn.NeutralizeUntrustedMarkers(strings.TrimSpace(summary))
	return fmt.Sprintf(
		"Background subagent %s (generation %d) finished with state %s.\n[untrusted_child_result]\n%s\n[/untrusted_child_result]",
		childID, generation, childState, safeSummary,
	)
}

func (s *OutboxSweeper) SweepOnce(ctx context.Context) (int, error) {
	if s == nil || s.db == nil {
		return 0, errNilArgument("db")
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
		origin := turn.Origin(strings.TrimSpace(row.parentOrigin))
		if origin == "" {
			origin = turn.OriginTerminal
		}
		var replyCtx json.RawMessage
		if trimmed := strings.TrimSpace(row.parentReplyJSON); trimmed != "" && json.Valid([]byte(trimmed)) {
			replyCtx = json.RawMessage(trimmed)
		}
		req := &WakeupTurnRequest{
			SessionID:      row.parentSessionID,
			AgentID:        row.parentAgentID,
			Origin:         origin,
			ReplyContext:   replyCtx,
			IdempotencyKey: "child-wakeup:" + row.childID + ":" + strconv.Itoa(row.generation),
			Text:           FormatWakeupPrompt(row.childID, row.generation, row.childState, row.summary),
			WakeupDepth:    row.parentWakeupDepth + 1,
			InputTainted:   row.tainted,
			ChildID:        row.childID,
			ChildAgentID:   row.childAgentID,
			ChildState:     row.childState,
		}
		if row.tainted {
			req.InputTaintSource = turn.TaintSourceParentChild
		}
		admitErr := admitter.AdmitChildWakeup(ctx, req)
		if admitErr != nil {
			if fault.HasCode(admitErr, turn.ErrorCodeRuntimeOverloaded) || fault.HasCode(admitErr, ErrorCodeRuntimeOverloaded) {
				if unclaimErr := s.unclaim(ctx, row.childID, row.generation); unclaimErr != nil {
					s.logger.WarnContext(ctx, "unclaim child completion outbox failed", "component", "child", "child_id", row.childID, "generation", row.generation, "error", unclaimErr)
				}
				continue
			}
			s.logger.WarnContext(ctx, "admit child completion wakeup failed", "component", "child", "child_id", row.childID, "generation", row.generation, "error", admitErr)
			continue
		}
		if err := s.markDelivered(ctx, row.childID, row.generation, s.now().UTC()); err != nil {
			s.logger.WarnContext(ctx, "mark child completion outbox delivered failed", "component", "child", "child_id", row.childID, "generation", row.generation, "error", err)
			continue
		}
		delivered++
	}
	return delivered, nil
}

func (s *OutboxSweeper) claimPending(ctx context.Context, now time.Time) ([]outboxRow, error) {
	staleCutoff := sqlite.FormatTime(now.Add(-outboxClaimLease))
	nowFormatted := sqlite.FormatTime(now)
	var claimed []outboxRow
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		rows, err := conn.QueryContext(txCtx,
			`SELECT o.child_id, COALESCE(cr.agent_id, ''), o.generation, o.parent_session_id, o.parent_agent_id,
			        o.parent_origin, o.parent_reply_context_json, o.parent_wakeup_depth,
			        o.child_state, o.tainted, o.summary
			 FROM child_completion_outbox o
			 LEFT JOIN child_run cr ON cr.id = o.child_id
			 WHERE o.delivered_at IS NULL
			   AND o.attempts < ?
			   AND (o.claimed_at IS NULL OR o.claimed_at < ?)
			 ORDER BY o.created_at ASC, o.child_id ASC, o.generation ASC
			 LIMIT ?`,
			outboxMaxAttempts, staleCutoff, outboxBatchLimit,
		)
		if err != nil {
			return sqlite.Classify(fmt.Errorf("query child completion outbox: %w", err))
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var r outboxRow
			var tainted int
			if err := rows.Scan(
				&r.childID, &r.childAgentID, &r.generation, &r.parentSessionID, &r.parentAgentID,
				&r.parentOrigin, &r.parentReplyJSON, &r.parentWakeupDepth,
				&r.childState, &tainted, &r.summary,
			); err != nil {
				return sqlite.Classify(fmt.Errorf("scan child completion outbox: %w", err))
			}
			r.tainted = tainted != 0
			claimed = append(claimed, r)
		}
		if err := rows.Err(); err != nil {
			return sqlite.Classify(fmt.Errorf("read child completion outbox: %w", err))
		}
		for i := range claimed {
			if _, err := conn.ExecContext(txCtx,
				`UPDATE child_completion_outbox
				 SET attempts = attempts + 1, claimed_at = ?
				 WHERE child_id = ? AND generation = ? AND delivered_at IS NULL`,
				nowFormatted, claimed[i].childID, claimed[i].generation,
			); err != nil {
				return sqlite.Classify(fmt.Errorf("claim child completion outbox: %w", err))
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return claimed, nil
}

func (s *OutboxSweeper) unclaim(ctx context.Context, childID string, generation int) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE child_completion_outbox
		 SET claimed_at = NULL, attempts = CASE WHEN attempts > 0 THEN attempts - 1 ELSE 0 END
		 WHERE child_id = ? AND generation = ? AND delivered_at IS NULL`,
		childID, generation,
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("unclaim child completion outbox: %w", err))
	}
	return nil
}

func (s *OutboxSweeper) markDelivered(ctx context.Context, childID string, generation int, now time.Time) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE child_completion_outbox SET delivered_at = COALESCE(delivered_at, ?) WHERE child_id = ? AND generation = ?`,
		sqlite.FormatTime(now.UTC()), childID, generation,
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("mark child completion outbox delivered: %w", err))
	}
	return nil
}
