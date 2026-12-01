package commandcenter

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	cc "github.com/anggasct/aura/internal/platform/commandcenter"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	outboxClaimLease   = 60 * time.Second
	outboxMaxAttempts  = 5
	outboxBatchLimit   = 16
	outboxPollInterval = 2 * time.Second
)

type OutboxSweeperDeps struct {
	Config         *Config
	Store          *SQLiteStore
	Launcher       WorkerLauncher
	Wakeups        WakeupAdmitter
	Logger         *slog.Logger
	Now            func() time.Time
	PollInterval   time.Duration
	OnDepthDropped func(runID string, seq int64, err error)
}

type OutboxSweeper struct {
	cfg            *Config
	store          *SQLiteStore
	launcher       WorkerLauncher
	wakeups        WakeupAdmitter
	logger         *slog.Logger
	now            func() time.Time
	pollInterval   time.Duration
	nudgeCh        chan struct{}
	onDepthDropped func(runID string, seq int64, err error)
}

func NewOutboxSweeper(deps *OutboxSweeperDeps) (*OutboxSweeper, error) {
	if deps == nil || deps.Store == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "outbox sweeper requires store")
	}
	cfg := deps.Config
	if cfg == nil {
		cfg = Default()
	}
	nowFn := deps.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	poll := deps.PollInterval
	if poll <= 0 {
		poll = outboxPollInterval
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &OutboxSweeper{
		cfg:            cfg,
		store:          deps.Store,
		launcher:       deps.Launcher,
		wakeups:        deps.Wakeups,
		logger:         logger,
		now:            nowFn,
		pollInterval:   poll,
		nudgeCh:        make(chan struct{}, 1),
		onDepthDropped: deps.OnDepthDropped,
	}, nil
}

func (s *OutboxSweeper) Nudge() {
	if s == nil {
		return
	}
	select {
	case s.nudgeCh <- struct{}{}:
	default:
	}
}

func (s *OutboxSweeper) Run(ctx context.Context) error {
	ticker := time.NewTicker(s.pollInterval)
	defer ticker.Stop()
	for {
		if err := s.DrainOnce(ctx); err != nil && ctx.Err() == nil {
			s.logger.WarnContext(ctx, "command center outbox drain error", "component", "commandcenter", "error", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-s.nudgeCh:
		case <-ticker.C:
		}
	}
}

func (s *OutboxSweeper) DrainOnce(ctx context.Context) error {
	rows, err := s.store.ClaimOutbox(ctx, s.now().UTC(), outboxClaimLease, outboxMaxAttempts, outboxBatchLimit)
	if err != nil {
		return err
	}
	for i := range rows {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		s.deliverRow(ctx, &rows[i])
	}
	return nil
}

func (s *OutboxSweeper) deliverRow(ctx context.Context, row *OutboxRow) {
	if row.RunState.IsTerminal() {
		_ = s.store.MarkOutboxDelivered(ctx, row.RunID, row.Seq, row.TargetKind, row.TargetName, s.now().UTC())
		return
	}
	tainted := row.MessageTainted || row.RunTainted
	taintSource := turn.TaintSource("")
	if tainted {
		taintSource = turn.TaintSourceCommandCenter
	}
	formatted := formatBoardWakeupPrompt(row)

	switch row.TargetKind {
	case "coordinator":
		nextDepth := row.ParentWakeupDepth + 1
		if nextDepth > s.cfg.MaxWakeupDepth {
			depthErr := Errorf(ErrorCodeWakeupDepthExceeded, "command run %q wakeup depth %d exceeds max %d", row.RunID, nextDepth, s.cfg.MaxWakeupDepth)
			s.logger.WarnContext(ctx, "command center wakeup depth exceeded",
				"component", "commandcenter", "run_id", row.RunID, "session_id", row.SessionID, "seq", row.Seq,
				"depth", nextDepth, "error_code", string(ErrorCodeWakeupDepthExceeded), "error", depthErr)
			if s.onDepthDropped != nil {
				s.onDepthDropped(row.RunID, row.Seq, depthErr)
			}
			_ = s.store.MarkOutboxDelivered(ctx, row.RunID, row.Seq, row.TargetKind, row.TargetName, s.now().UTC())
			return
		}
		if s.wakeups == nil {
			return
		}
		err := s.wakeups.AdmitCommandCenterWakeup(ctx, &WakeupRequest{
			RunID:            row.RunID,
			Seq:              row.Seq,
			SessionID:        row.SessionID,
			AgentID:          row.ParentAgentID,
			Origin:           turn.Origin(row.ParentOrigin),
			ReplyContextJSON: row.ParentReplyContextJSON,
			WakeupDepth:      nextDepth,
			IdempotencyKey:   "cc-coord:" + row.RunID + ":" + strconv.FormatInt(row.Seq, 10),
			Body:             formatted,
			InputTainted:     tainted,
			InputTaintSource: taintSource,
		})
		if err != nil {
			if fault.HasCode(err, turn.ErrorCodeRuntimeOverloaded) {
				_ = s.store.UnclaimOutbox(ctx, row.RunID, row.Seq, row.TargetKind, row.TargetName)
				return
			}
			s.logger.WarnContext(ctx, "command center coordinator wakeup failed",
				"component", "commandcenter", "run_id", row.RunID, "session_id", row.SessionID, "seq", row.Seq, "error", err)
			return
		}
		now := s.now().UTC()
		_ = s.store.UpdateWakeupDepthTx(ctx, row.RunID, nextDepth, now)
		_ = s.store.MarkOutboxDelivered(ctx, row.RunID, row.Seq, row.TargetKind, row.TargetName, now)

	case "worker":
		if s.launcher == nil {
			return
		}
		worker, found, err := s.store.GetWorkerByName(ctx, row.RunID, row.TargetName)
		if err != nil {
			return
		}
		if !found || worker.Role == cc.WorkerRoleVerifier || isTerminalWorkerState(worker.State) {
			_ = s.store.MarkOutboxDelivered(ctx, row.RunID, row.Seq, row.TargetKind, row.TargetName, s.now().UTC())
			return
		}
		idemKey := "cc-msg:" + row.RunID + ":" + strconv.FormatInt(row.Seq, 10) + ":" + row.TargetName
		err = s.launcher.MessageWorker(ctx, worker.ChildID, idemKey, formatted, row.SenderRole == "operator", tainted, string(taintSource))
		if err != nil {
			if fault.HasCode(err, turn.ErrorCodeRuntimeOverloaded) {
				_ = s.store.UnclaimOutbox(ctx, row.RunID, row.Seq, row.TargetKind, row.TargetName)
				return
			}
			s.logger.WarnContext(ctx, "command center worker wakeup failed",
				"component", "commandcenter", "run_id", row.RunID, "worker_name", row.TargetName, "seq", row.Seq, "error", err)
			return
		}
		_ = s.store.MarkOutboxDelivered(ctx, row.RunID, row.Seq, row.TargetKind, row.TargetName, s.now().UTC())
	}
}

func formatBoardWakeupPrompt(row *OutboxRow) string {
	safe := turn.NeutralizeUntrustedMarkers(strings.TrimSpace(row.Body))
	return fmt.Sprintf("Command Center board update (run %s, seq #%d, from %s [%s]):\n%s\n%s\n%s",
		row.RunID, row.Seq, row.SenderName, row.SenderRole,
		cc.UntrustedBoardStart, safe, cc.UntrustedBoardEnd)
}
