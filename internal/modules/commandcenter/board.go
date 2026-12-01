package commandcenter

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"time"

	cc "github.com/anggasct/aura/internal/platform/commandcenter"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	maxMentionsPerMessage = 8
	maxBoardBodyRunes     = 4096
)

var (
	workerNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,23}$`)
	mentionPattern    = regexp.MustCompile(`(?:^|[^a-zA-Z0-9_-])@([a-z0-9][a-z0-9_-]{0,23})`)
)

func ValidWorkerName(name string) bool {
	if !workerNamePattern.MatchString(name) {
		return false
	}
	return name != "all" && name != "coordinator" && !strings.HasPrefix(name, "coordinator-") && name != "owner"
}

func ParseMentions(body string) []string {
	matches := mentionPattern.FindAllStringSubmatch(body, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(matches))
	out := make([]string, 0, min(len(matches), maxMentionsPerMessage))
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		target := m[1]
		if _, exists := seen[target]; exists {
			continue
		}
		seen[target] = struct{}{}
		out = append(out, target)
		if len(out) >= maxMentionsPerMessage {
			break
		}
	}
	return out
}

type PostMessageInput struct {
	RunID         string
	SessionID     string
	IsChildOrigin bool
	IsOperator    bool
	WakeupDepth   int
	Body          string
	Target        string
	Tainted       bool
	TaintSource   string
}

type BoardService struct {
	store     *SQLiteStore
	nudge     func()
	onMessage func(context.Context, *cc.BoardMessage)
	now       func() time.Time
}

func NewBoardService(store *SQLiteStore, nudge func(), onMessage func(context.Context, *cc.BoardMessage), now func() time.Time) *BoardService {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &BoardService{
		store:     store,
		nudge:     nudge,
		onMessage: onMessage,
		now:       now,
	}
}

func (b *BoardService) PostMessage(ctx context.Context, in *PostMessageInput) (cc.BoardMessage, error) {
	if b == nil || b.store == nil {
		return cc.BoardMessage{}, Errorf(ErrorCodeUnavailable, "board service is unavailable")
	}
	if in == nil || strings.TrimSpace(in.RunID) == "" {
		return cc.BoardMessage{}, Errorf(ErrorCodeInvalidArgument, "run_id is required")
	}
	body := strings.TrimSpace(in.Body)
	if body == "" {
		return cc.BoardMessage{}, Errorf(ErrorCodeInvalidArgument, "message body is required")
	}
	if len([]rune(body)) > maxBoardBodyRunes {
		return cc.BoardMessage{}, Errorf(ErrorCodeInvalidArgument, "message body exceeds %d runes", maxBoardBodyRunes)
	}

	mentions := ParseMentions(body)
	if target := strings.TrimPrefix(strings.TrimSpace(in.Target), "@"); target != "" {
		if !slices.Contains(mentions, target) && len(mentions) < maxMentionsPerMessage {
			mentions = append(mentions, target)
		}
	}

	var msg cc.BoardMessage
	err := sqlite.RunInTx(ctx, b.store.db, func(txCtx context.Context) error {
		run, found, err := b.store.GetRun(txCtx, in.RunID)
		if err != nil {
			return err
		}
		if !found {
			return Errorf(ErrorCodeRunNotFound, "command run %q not found", in.RunID)
		}
		if run.State.IsTerminal() {
			return Errorf(ErrorCodeRunTerminal, "command run %q is terminal (%s)", in.RunID, run.State)
		}
		now := b.now().UTC()
		if !in.IsOperator {
			if err := checkRunBudgetsAt(&run, now); err != nil {
				return err
			}
		}

		senderRole := "coordinator"
		senderName := "coordinator"
		tainted := in.Tainted
		taintSource := in.TaintSource
		switch {
		case in.IsOperator:
			senderRole = "operator"
			senderName = "owner"
			if err := b.store.UpdateWakeupDepthTx(txCtx, in.RunID, 0, now); err != nil {
				return err
			}
		case in.IsChildOrigin:
			worker, ok, wErr := b.store.GetWorkerBySessionID(txCtx, in.SessionID)
			if wErr != nil {
				return wErr
			}
			if !ok || worker.RunID != in.RunID {
				return Errorf(ErrorCodeWorkerNotBound, "child session is not bound to command run %q", in.RunID)
			}
			if worker.Role == cc.WorkerRoleVerifier {
				return Errorf(ErrorCodePermissionDenied, "verifier workers cannot access the coordination board")
			}
			senderRole = "worker"
			senderName = worker.WorkerName
			if worker.Tainted {
				tainted = true
			}
		default:
			if in.SessionID == "" || in.SessionID != run.SessionID {
				return Errorf(ErrorCodePermissionDenied, "session does not own command run %q", in.RunID)
			}
			if in.WakeupDepth > 0 {
				if err := b.store.UpdateWakeupDepthTx(txCtx, in.RunID, in.WakeupDepth, now); err != nil {
					return err
				}
			}
		}

		if tainted && taintSource == "" {
			taintSource = "command_center"
		}

		workers, err := b.store.ListWorkers(txCtx, in.RunID)
		if err != nil {
			return err
		}
		targets := resolveOutboxTargets(senderName, mentions, workers)

		created, err := b.store.AppendMessageAndOutboxTx(txCtx, &AppendMessageParams{
			RunID:       in.RunID,
			MaxMessages: run.MaxMessages,
			SenderRole:  senderRole,
			SenderName:  senderName,
			Mentions:    mentions,
			Body:        body,
			Tainted:     tainted,
			TaintSource: taintSource,
			Targets:     targets,
			Now:         now,
		})
		if err != nil {
			return err
		}
		msg = created
		if len(targets) > 0 && b.nudge != nil {
			sqlite.AfterCommit(txCtx, b.store.db, b.nudge)
		}
		if b.onMessage != nil {
			msgCopy := created
			notifyCtx := context.WithoutCancel(ctx)
			sqlite.AfterCommit(txCtx, b.store.db, func() {
				b.onMessage(notifyCtx, &msgCopy)
			})
		}
		return nil
	})
	if err != nil {
		return cc.BoardMessage{}, err
	}
	return msg, nil
}

func (b *BoardService) ReadBoard(ctx context.Context, runID, sessionID string, isChildOrigin, isOperator bool, sinceSeq int64, limit int) ([]cc.BoardMessage, error) {
	if b == nil || b.store == nil {
		return nil, Errorf(ErrorCodeUnavailable, "board service is unavailable")
	}
	run, found, err := b.store.GetRun(ctx, runID)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, Errorf(ErrorCodeRunNotFound, "command run %q not found", runID)
	}
	switch {
	case isOperator:
	case isChildOrigin:
		worker, ok, wErr := b.store.GetWorkerBySessionID(ctx, sessionID)
		if wErr != nil {
			return nil, wErr
		}
		if !ok || worker.RunID != runID {
			return nil, Errorf(ErrorCodeWorkerNotBound, "child session is not bound to command run %q", runID)
		}
		if worker.Role == cc.WorkerRoleVerifier {
			return nil, Errorf(ErrorCodePermissionDenied, "verifier workers cannot access the coordination board")
		}
	default:
		if sessionID == "" || sessionID != run.SessionID {
			return nil, Errorf(ErrorCodePermissionDenied, "session does not own command run %q", runID)
		}
	}
	return b.store.ListMessages(ctx, runID, sinceSeq, limit)
}

func resolveOutboxTargets(senderName string, mentions []string, workers []WorkerRecord) []OutboxTarget {
	if len(mentions) == 0 {
		return nil
	}
	workerByName := make(map[string]WorkerRecord, len(workers))
	for i := range workers {
		workerByName[workers[i].WorkerName] = workers[i]
	}
	seen := make(map[string]struct{})
	var targets []OutboxTarget
	add := func(kind, name string) {
		if name == senderName {
			return
		}
		key := kind + ":" + name
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		targets = append(targets, OutboxTarget{Kind: kind, Name: name})
	}
	for _, m := range mentions {
		switch m {
		case "coordinator":
			add("coordinator", "coordinator")
		case "all":
			add("coordinator", "coordinator")
			for i := range workers {
				if workers[i].Role != cc.WorkerRoleVerifier && !isTerminalWorkerState(workers[i].State) {
					add("worker", workers[i].WorkerName)
				}
			}
		default:
			if w, ok := workerByName[m]; ok && w.Role != cc.WorkerRoleVerifier && !isTerminalWorkerState(w.State) {
				add("worker", w.WorkerName)
			}
		}
	}
	return targets
}

func isTerminalWorkerState(state string) bool {
	switch state {
	case "succeeded", "failed", "cancelled", "deadline_exceeded", "interrupted":
		return true
	default:
		return false
	}
}
