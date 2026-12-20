package child

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	DeliveredModeNewGeneration  = "new_generation"
	DeliveredModeQueuedFollowup = "queued_followup"
	DeliveredModeInterrupted    = "interrupted"

	messageStateQueued     = "queued"
	messageStateDelivered  = "delivered"
	messageStateSuperseded = "superseded"
)

type MessageRequest struct {
	ChildID           string
	ParentSessionID   string
	IdempotencyKey    string
	Body              string
	Interrupt         bool
	Background        bool
	Timeout           time.Duration
	AdditionalTokens  int64
	AdditionalCost    int64
	ParentTainted     bool
	ParentTaintSource string
}

type MessageOutcome struct {
	ChildID       string
	SessionID     string
	MessageID     string
	Generation    int
	State         string
	DeliveredMode string
	Created       bool
}

type MessageServiceDeps struct {
	Store     *SQLiteStore
	Launcher  Launcher
	Canceller Canceller
	Events    EventStore
	Config    *Config
	Now       func() time.Time
}

type MessageService struct {
	store     *SQLiteStore
	launcher  Launcher
	canceller Canceller
	events    EventStore
	cfg       *Config
	now       func() time.Time
}

func NewMessageService(deps *MessageServiceDeps) (*MessageService, error) {
	if deps == nil {
		return nil, errNilArgument("deps")
	}
	if deps.Store == nil {
		return nil, errNilArgument("store")
	}
	cfg := deps.Config
	if cfg == nil {
		cfg = Default()
	}
	now := deps.Now
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &MessageService{
		store:     deps.Store,
		launcher:  deps.Launcher,
		canceller: deps.Canceller,
		events:    deps.Events,
		cfg:       cfg,
		now:       now,
	}, nil
}

func MessageDigest(body string, interrupt bool, additionalTokens, additionalCost int64) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%d:%s\x00%t\x00%d\x00%d", len(body), body, interrupt, additionalTokens, additionalCost)
	return hex.EncodeToString(h.Sum(nil))
}

func (s *MessageService) Send(ctx context.Context, req *MessageRequest) (MessageOutcome, error) {
	if s == nil || s.store == nil {
		return MessageOutcome{}, errNilArgument("store")
	}
	if ctx == nil {
		return MessageOutcome{}, Errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if req == nil {
		return MessageOutcome{}, errNilArgument("request")
	}
	childID := strings.TrimSpace(req.ChildID)
	parentSessionID := strings.TrimSpace(req.ParentSessionID)
	idemKey := strings.TrimSpace(req.IdempotencyKey)
	if childID == "" || parentSessionID == "" || idemKey == "" {
		return MessageOutcome{}, Errorf(ErrorCodeChildInvalid, "child_id, parent_session_id, and idempotency_key are required")
	}
	if utf8.RuneCountInString(idemKey) > maxIdempotencyKeyRunes {
		return MessageOutcome{}, Errorf(ErrorCodeChildInvalid, "idempotency_key length is out of range")
	}
	if strings.TrimSpace(req.Body) == "" || utf8.RuneCountInString(req.Body) > maxTaskChars {
		return MessageOutcome{}, Errorf(ErrorCodeChildInvalid, "message length is out of range")
	}
	if req.AdditionalTokens < 0 || req.AdditionalCost < 0 {
		return MessageOutcome{}, Errorf(ErrorCodeChildInvalid, "additional budget must not be negative")
	}
	if req.Timeout < 0 || (s.cfg != nil && req.Timeout > time.Duration(s.cfg.MaxTimeout)) {
		return MessageOutcome{}, Errorf(ErrorCodeInvalidArgument, "timeout exceeds configured max_timeout")
	}

	digest := MessageDigest(req.Body, req.Interrupt, req.AdditionalTokens, req.AdditionalCost)
	preRun, found, err := s.store.GetRun(ctx, childID)
	if err != nil {
		return MessageOutcome{}, err
	}
	if !found || preRun.ParentSessionID != parentSessionID {
		return MessageOutcome{}, Errorf(ErrorCodeChildNotFound, "child %q is not found", childID)
	}
	if existing, hasMsg, err := s.store.GetChildMessageByIdempotencyKey(ctx, childID, idemKey); err != nil {
		return MessageOutcome{}, err
	} else if hasMsg {
		if existing.RequestDigest != digest {
			return MessageOutcome{}, Errorf(ErrorCodeChildConflict, "message_child idempotency key conflicts with an existing message")
		}
		if err := s.healQueuedReplayStart(ctx, &preRun, &existing); err != nil {
			return MessageOutcome{}, err
		}
		return outcomeFromExisting(&preRun, &existing), nil
	}

	preWasActive := !isTerminalState(preRun.State)
	if req.Interrupt && preWasActive && s.canceller != nil && strings.TrimSpace(preRun.DurableKey) != "" {
		if cancelErr := s.canceller.CancelRun(ctx, preRun.DurableKey); cancelErr != nil && !errors.Is(cancelErr, durable.ErrUnknownRun) {
			return MessageOutcome{}, cancelErr
		}
	}

	msgID, err := newChildMessageID()
	if err != nil {
		return MessageOutcome{}, fmt.Errorf("child: generate message id: %w", err)
	}
	now := s.now().UTC()
	var outcome MessageOutcome
	var startPayload *StartPayload
	var replayHeal *ChildMessage
	var replayRun Run
	taintSource := strings.TrimSpace(req.ParentTaintSource)
	if req.ParentTainted && taintSource == "" {
		taintSource = string(turn.TaintSourceParentChild)
	}

	txErr := sqlite.RunInTx(ctx, s.store.db, func(txCtx context.Context) error {
		current, ok, err := s.store.GetRun(txCtx, childID)
		if err != nil {
			return err
		}
		if !ok || current.ParentSessionID != parentSessionID {
			return Errorf(ErrorCodeChildNotFound, "child %q is not found", childID)
		}
		if existing, hasMsg, err := s.store.GetChildMessageByIdempotencyKey(txCtx, childID, idemKey); err != nil {
			return err
		} else if hasMsg {
			if existing.RequestDigest != digest {
				return Errorf(ErrorCodeChildConflict, "message_child idempotency key conflicts with an existing message")
			}
			copied := existing
			replayHeal = &copied
			replayRun = current
			outcome = outcomeFromExisting(&current, &existing)
			return nil
		}

		currentGen := max(current.Generation, 1)
		updatedBudgetJSON, parsedBudget, err := applyAdditionalBudget(current.BudgetJSON, req.AdditionalTokens, req.AdditionalCost)
		if err != nil {
			return err
		}

		conn := sqlite.Conn(txCtx, s.store.db)
		nowFormatted := sqlite.FormatTime(now)
		parentTaintedInt := 0
		if req.ParentTainted {
			parentTaintedInt = 1
		}
		persistTaintEvent := func() error {
			if !req.ParentTainted || s.events == nil || strings.TrimSpace(current.ChildSessionID) == "" {
				return nil
			}
			payload, encErr := turn.EncodeTaintMark(turn.TaintMark{Source: turn.TaintSourceParentChild, Detail: taintSource})
			if encErr != nil {
				return fmt.Errorf("child: encode taint mark: %w", encErr)
			}
			eventID := "child-taint:" + msgID
			if _, _, upsertErr := s.events.UpsertEvent(txCtx, &turn.Event{
				ID:            eventID,
				SessionID:     current.ChildSessionID,
				TurnID:        "",
				InvocationID:  eventID,
				Author:        "system",
				Kind:          turn.EventKindSessionTainted,
				SchemaVersion: 1,
				Payload:       payload,
				CreatedAt:     now,
			}); upsertErr != nil {
				return fmt.Errorf("child: persist parent taint event: %w", upsertErr)
			}
			return nil
		}

		if !isTerminalState(current.State) && !req.Interrupt {
			nextTargetGen := currentGen + 1
			if req.AdditionalTokens > 0 || req.AdditionalCost > 0 || req.ParentTainted {
				if req.ParentTainted {
					_, err = conn.ExecContext(txCtx,
						`UPDATE child_run
						 SET budget_json = ?, parent_tainted = 1,
						     parent_taint_source = COALESCE(NULLIF(parent_taint_source, ''), ?),
						     updated_at = ?
						 WHERE id = ?`,
						updatedBudgetJSON, nullableText(taintSource), nowFormatted, current.ID,
					)
				} else {
					_, err = conn.ExecContext(txCtx,
						`UPDATE child_run SET budget_json = ?, updated_at = ? WHERE id = ?`,
						updatedBudgetJSON, nowFormatted, current.ID,
					)
				}
				if err != nil {
					return sqlite.Classify(fmt.Errorf("update child budget/taint: %w", err))
				}
			}
			if _, err := conn.ExecContext(txCtx,
				`INSERT INTO child_message (id, child_id, idempotency_key, request_digest, target_generation, body, interrupt, parent_tainted, parent_taint_source, state, created_at)
				 VALUES (?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?)`,
				msgID, current.ID, idemKey, digest, nextTargetGen, req.Body,
				parentTaintedInt, nullableText(taintSource), messageStateQueued, nowFormatted,
			); err != nil {
				return sqlite.Classify(fmt.Errorf("insert queued child message: %w", err))
			}
			if err := persistTaintEvent(); err != nil {
				return err
			}
			outcome = MessageOutcome{
				ChildID:       current.ID,
				SessionID:     current.ChildSessionID,
				MessageID:     msgID,
				Generation:    nextTargetGen,
				State:         current.State,
				DeliveredMode: DeliveredModeQueuedFollowup,
				Created:       true,
			}
			return nil
		}

		wasTerminal := isTerminalState(current.State)
		if wasTerminal {
			if s.cfg != nil && s.cfg.MaxActivePerParent > 0 {
				parentActive, err := s.store.ActiveCountForParent(txCtx, parentSessionID)
				if err != nil {
					return err
				}
				if parentActive >= s.cfg.MaxActivePerParent {
					return Errorf(ErrorCodeRuntimeOverloaded, "parent has reached the active child limit")
				}
			}
			if s.cfg != nil && s.cfg.MaxActiveGlobal > 0 {
				globalActive, err := s.store.ActiveCountGlobal(txCtx)
				if err != nil {
					return err
				}
				if globalActive >= s.cfg.MaxActiveGlobal {
					return Errorf(ErrorCodeRuntimeOverloaded, "global active child limit has been reached")
				}
			}
		}

		if req.Interrupt {
			if _, err := conn.ExecContext(txCtx,
				`UPDATE child_message SET state = ? WHERE child_id = ? AND state = ?`,
				messageStateSuperseded, current.ID, messageStateQueued,
			); err != nil {
				return sqlite.Classify(fmt.Errorf("supersede queued child messages: %w", err))
			}
			if _, err := conn.ExecContext(txCtx,
				`UPDATE child_completion_outbox SET delivered_at = COALESCE(delivered_at, ?) WHERE child_id = ? AND generation = ?`,
				nowFormatted, current.ID, currentGen,
			); err != nil {
				return sqlite.Classify(fmt.Errorf("suppress interrupted child outbox: %w", err))
			}
		}

		nextGen := currentGen + 1
		nextKey := DurableChildGenKey(current.ID, nextGen)
		timeout := req.Timeout
		if timeout <= 0 {
			timeout = parsedBudget.Timeout
		}
		if timeout <= 0 {
			timeout = time.Duration(s.cfg.DefaultTimeout)
		}
		nextDeadline := now.Add(timeout)
		bgInt := 0
		if req.Background {
			bgInt = 1
		}
		interruptInt := 0
		if req.Interrupt {
			interruptInt = 1
		}
		if req.ParentTainted {
			_, err = conn.ExecContext(txCtx,
				`UPDATE child_run
				 SET state = ?, generation = ?, durable_key = ?, budget_json = ?, deadline = ?, background = ?,
				     parent_tainted = 1, parent_taint_source = COALESCE(NULLIF(parent_taint_source, ''), ?),
				     error_code = '', error_message = '', failed_tool = '',
				     updated_at = ?
				 WHERE id = ?`,
				StatusQueued, nextGen, nextKey, updatedBudgetJSON, sqlite.FormatTime(nextDeadline), bgInt,
				nullableText(taintSource), nowFormatted, current.ID,
			)
		} else {
			_, err = conn.ExecContext(txCtx,
				`UPDATE child_run
				 SET state = ?, generation = ?, durable_key = ?, budget_json = ?, deadline = ?, background = ?,
				     error_code = '', error_message = '', failed_tool = '', updated_at = ?
				 WHERE id = ?`,
				StatusQueued, nextGen, nextKey, updatedBudgetJSON, sqlite.FormatTime(nextDeadline), bgInt,
				nowFormatted, current.ID,
			)
		}
		if err != nil {
			return sqlite.Classify(fmt.Errorf("start next child generation: %w", err))
		}
		if _, err := conn.ExecContext(txCtx,
			`INSERT INTO child_message (id, child_id, idempotency_key, request_digest, target_generation, body, interrupt, parent_tainted, parent_taint_source, state, created_at, delivered_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			msgID, current.ID, idemKey, digest, nextGen, req.Body,
			interruptInt, parentTaintedInt, nullableText(taintSource), messageStateDelivered, nowFormatted, nowFormatted,
		); err != nil {
			return sqlite.Classify(fmt.Errorf("insert delivered child message: %w", err))
		}
		if err := persistTaintEvent(); err != nil {
			return err
		}
		mode := DeliveredModeNewGeneration
		if req.Interrupt && (preWasActive || !wasTerminal) {
			mode = DeliveredModeInterrupted
		}
		startPayload = &StartPayload{
			ChildID:    current.ID,
			SessionID:  current.ChildSessionID,
			Generation: nextGen,
			Task:       req.Body,
		}
		outcome = MessageOutcome{
			ChildID:       current.ID,
			SessionID:     current.ChildSessionID,
			MessageID:     msgID,
			Generation:    nextGen,
			State:         StatusQueued,
			DeliveredMode: mode,
			Created:       true,
		}
		return nil
	})
	if txErr != nil {
		return MessageOutcome{}, txErr
	}

	if replayHeal != nil {
		if err := s.healQueuedReplayStart(ctx, &replayRun, replayHeal); err != nil {
			return MessageOutcome{}, err
		}
		return outcome, nil
	}

	if startPayload != nil && s.launcher != nil {
		encoded, err := json.Marshal(startPayload)
		if err != nil {
			return MessageOutcome{}, fmt.Errorf("child: encode start payload: %w", err)
		}
		if _, err := s.launcher.Start(ctx, StartRequest{
			Handler:    HandlerName,
			DurableKey: DurableChildGenKey(startPayload.ChildID, startPayload.Generation),
			Payload:    encoded,
		}); err != nil {
			return MessageOutcome{}, fmt.Errorf("child: start next generation: %w", err)
		}
	}
	return outcome, nil
}

func (s *MessageService) healQueuedReplayStart(ctx context.Context, run *Run, msg *ChildMessage) error {
	if s == nil {
		return errNilArgument("message service")
	}
	if s.launcher == nil || run == nil || msg == nil {
		return nil
	}
	if msg.State != messageStateDelivered || run.State != StatusQueued || max(run.Generation, 1) != msg.TargetGeneration {
		return nil
	}
	encoded, err := json.Marshal(&StartPayload{
		ChildID:    run.ID,
		SessionID:  run.ChildSessionID,
		Generation: msg.TargetGeneration,
		Task:       msg.Body,
	})
	if err != nil {
		return fmt.Errorf("child: encode replay start payload: %w", err)
	}
	if _, err := s.launcher.Start(ctx, StartRequest{
		Handler:    HandlerName,
		DurableKey: DurableChildGenKey(run.ID, msg.TargetGeneration),
		Payload:    encoded,
	}); err != nil {
		return fmt.Errorf("child: heal replay start: %w", err)
	}
	return nil
}

func outcomeFromExisting(run *Run, msg *ChildMessage) MessageOutcome {
	mode := DeliveredModeNewGeneration
	switch {
	case msg.State == messageStateQueued:
		mode = DeliveredModeQueuedFollowup
	case msg.Interrupt:
		mode = DeliveredModeInterrupted
	}
	return MessageOutcome{
		ChildID:       run.ID,
		SessionID:     run.ChildSessionID,
		MessageID:     msg.ID,
		Generation:    msg.TargetGeneration,
		State:         run.State,
		DeliveredMode: mode,
		Created:       false,
	}
}

func applyAdditionalBudget(rawJSON string, addTokens, addCost int64) (string, Budget, error) {
	var budget Budget
	if strings.TrimSpace(rawJSON) != "" {
		if err := json.Unmarshal([]byte(rawJSON), &budget); err != nil {
			return "", Budget{}, Errorf(ErrorCodeChildInvalid, "child budget is not valid JSON")
		}
	}
	if addTokens == 0 && addCost == 0 {
		return rawJSON, budget, nil
	}
	nextTokens, okT := addChecked(budget.MaxTokens, addTokens)
	if !okT || nextTokens > maxChildTokens {
		return "", Budget{}, Errorf(ErrorCodeChildInvalid, "total child token budget exceeds maximum of %d", maxChildTokens)
	}
	nextCost, okC := addChecked(budget.MaxCost, addCost)
	if !okC {
		return "", Budget{}, Errorf(ErrorCodeChildInvalid, "total child cost budget overflows")
	}
	budget.MaxTokens = nextTokens
	budget.MaxCost = nextCost
	encoded, err := json.Marshal(budget)
	if err != nil {
		return "", Budget{}, fmt.Errorf("child: encode budget: %w", err)
	}
	return string(encoded), budget, nil
}

func newChildMessageID() (string, error) {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return "cm_" + hex.EncodeToString(raw[:]), nil
}
