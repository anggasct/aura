package turnops

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"

	"github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/workspace"
)

const (
	EventKindSessionRewound = "session.rewound.v1"

	RewindModeBoth      = "both"
	RewindModeChat      = "chat"
	RewindModeWorkspace = "workspace"
)

type sessionRewoundPayload struct {
	CheckpointID       string `json:"checkpoint_id"`
	SourceSessionID    string `json:"source_session_id"`
	NewSessionID       string `json:"new_session_id,omitempty"`
	ForkID             string `json:"fork_id,omitempty"`
	SafetyCheckpointID string `json:"safety_checkpoint_id,omitempty"`
	Mode               string `json:"mode"`
	EventSequence      uint64 `json:"event_sequence"`
	RestoredFileCount  int    `json:"restored_file_count"`
	DeletedFileCount   int    `json:"deleted_file_count"`
	Tainted            bool   `json:"tainted"`
}

type RewindCheckpointSummary struct {
	ID            string `json:"id"`
	Kind          string `json:"kind"`
	TurnID        string `json:"turn_id,omitempty"`
	EventSequence uint64 `json:"event_sequence"`
	FileCount     int    `json:"file_count"`
	Label         string `json:"label,omitempty"`
	CreatedAt     string `json:"created_at"`
}

type RewindResult struct {
	SessionID          string                    `json:"session_id"`
	Mode               string                    `json:"mode"`
	DryRun             bool                      `json:"dry_run"`
	CheckpointID       string                    `json:"checkpoint_id,omitempty"`
	EventSequence      uint64                    `json:"event_sequence,omitempty"`
	NewSessionID       string                    `json:"new_session_id,omitempty"`
	ForkID             string                    `json:"fork_id,omitempty"`
	SafetyCheckpointID string                    `json:"safety_checkpoint_id,omitempty"`
	RestoredFiles      []string                  `json:"restored_files,omitempty"`
	DeletedFiles       []string                  `json:"deleted_files,omitempty"`
	Tainted            bool                      `json:"tainted"`
	WorkspaceDiff      *workspace.CheckpointDiff `json:"workspace_diff,omitempty"`
	Checkpoints        []RewindCheckpointSummary `json:"checkpoints,omitempty"`
}

func (o *Operations) handleRewind(ctx context.Context, call *operation.Call) (operation.Result, error) {
	started := o.clock.Now()
	ctx, span := otel.Tracer(tracerName).Start(ctx, OperationRewind)
	defer span.End()

	var in struct {
		Target  string `json:"target"`
		Session string `json:"session"`
		Mode    string `json:"mode"`
		DryRun  bool   `json:"dry_run"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	sessionID := strings.TrimSpace(in.Session)
	if sessionID == "" {
		sessionID = strings.TrimSpace(call.Caller.SessionID)
	}
	if sessionID == "" {
		return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "session id is required")
	}
	if turn.IsReservedSessionID(sessionID) {
		return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "internal run sessions cannot be rewound")
	}
	if call.Caller.Class != "" && call.Caller.Class != principal.ClassOwner {
		return operation.Result{}, moduleFailure(fault.New(turnstore.ErrorCodePolicyDenied, "session access denied"))
	}
	callerPrincipal := strings.TrimSpace(call.Caller.PrincipalID)
	if o.db == nil || callerPrincipal == "" {
		return operation.Result{}, moduleFailure(fault.New(turnstore.ErrorCodePolicyDenied, "session access denied"))
	}
	if o.checkpoints == nil || !o.checkpoints.Enabled() {
		return operation.Result{}, moduleFailure(errorf(ErrorCodeRewindUnavailable, "workspace checkpoints are unavailable"))
	}

	mode := strings.TrimSpace(in.Mode)
	if mode == "" {
		mode = RewindModeBoth
	}
	switch mode {
	case RewindModeBoth, RewindModeChat, RewindModeWorkspace:
	default:
		return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "mode must be both, chat, or workspace")
	}

	sess, err := turnstore.NewSessionService(o.db).Get(ctx, sessionID)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if sess.OwnerID != callerPrincipal {
		return operation.Result{}, moduleFailure(fault.New(turnstore.ErrorCodePolicyDenied, "session access denied"))
	}

	target := strings.TrimSpace(in.Target)
	if target == "" {
		return call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
			list, listErr := o.checkpoints.List(txCtx, sessionID, 0)
			if listErr != nil {
				return operation.Result{}, moduleFailure(listErr)
			}
			summaries := make([]RewindCheckpointSummary, 0, len(list))
			for i := range list {
				c := &list[i]
				summaries = append(summaries, RewindCheckpointSummary{
					ID:            c.ID,
					Kind:          string(c.Kind),
					TurnID:        c.TurnID,
					EventSequence: c.EventSequence,
					FileCount:     c.FileCount,
					Label:         c.Label,
					CreatedAt:     c.CreatedAt.UTC().Format(time.RFC3339),
				})
			}
			return operation.JSONResult(RewindResult{
				SessionID:   sessionID,
				Mode:        mode,
				DryRun:      in.DryRun,
				Checkpoints: summaries,
			})
		})
	}

	busy, busyErr := o.sessionHasActiveTurn(ctx, sessionID)
	if busyErr != nil {
		return operation.Result{}, moduleFailure(busyErr)
	}
	if busy {
		return operation.Result{}, moduleFailure(errorf(ErrorCodeRewindConflict, "cannot rewind a session with an active or queued turn"))
	}

	chk, err := o.checkpoints.ResolveTarget(ctx, sessionID, target)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if (mode == RewindModeBoth || mode == RewindModeChat) && chk.EventSequence == 0 {
		return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "checkpoint has no chat event sequence; use --mode workspace")
	}

	if in.DryRun {
		var diffPtr *workspace.CheckpointDiff
		if mode == RewindModeBoth || mode == RewindModeWorkspace {
			diff, diffErr := o.checkpoints.Diff(ctx, chk.ID)
			if diffErr != nil {
				return operation.Result{}, moduleFailure(diffErr)
			}
			diffPtr = &diff
		}
		return call.Commit(ctx, func(_ context.Context) (operation.Result, error) {
			return operation.JSONResult(RewindResult{
				SessionID:     sessionID,
				Mode:          mode,
				DryRun:        true,
				CheckpointID:  chk.ID,
				EventSequence: chk.EventSequence,
				Tainted:       chk.Tainted,
				WorkspaceDiff: diffPtr,
			})
		})
	}

	var restoreRes workspace.RestoreResult
	if mode == RewindModeBoth || mode == RewindModeWorkspace {
		var restoreErr error
		restoreRes, restoreErr = o.checkpoints.Restore(ctx, chk.ID)
		if restoreErr != nil {
			return operation.Result{}, moduleFailure(restoreErr)
		}
	}

	var out RewindResult
	res, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		now := o.clock.Now().UTC()
		resultSessionID := sessionID
		tainted := restoreRes.Tainted
		var forkID string
		var newSessionID string

		if mode == RewindModeBoth || mode == RewindModeChat {
			targetSeq := chk.EventSequence
			if chk.Kind == workspace.CheckpointKindPreTurn && targetSeq > 1 {
				targetSeq--
			}
			forkRes, forkErr := turnstore.ForkSessionInTx(txCtx, dbsqlite.Conn(txCtx, o.db), &turnstore.ForkRequest{
				SourceSessionID: sessionID,
				SourceSequence:  targetSeq,
				CallerOwnerID:   callerPrincipal,
				IdempotencyKey:  call.IdempotencyKey,
				MaxEvents:       o.cfg.MaxEvents,
				Now:             now,
			})
			if forkErr != nil {
				return operation.Result{}, moduleFailure(forkErr)
			}
			if repointErr := turnstore.RepointConversationSessions(txCtx, o.db, sessionID, forkRes.ChildSessionID, now); repointErr != nil {
				return operation.Result{}, moduleFailure(repointErr)
			}
			resultSessionID = forkRes.ChildSessionID
			newSessionID = forkRes.ChildSessionID
			forkID = forkRes.ForkID
			tainted = tainted || forkRes.Tainted
		}

		payloadBytes, marshalErr := json.Marshal(sessionRewoundPayload{
			CheckpointID:       chk.ID,
			SourceSessionID:    sessionID,
			NewSessionID:       newSessionID,
			ForkID:             forkID,
			SafetyCheckpointID: restoreRes.SafetyCheckpointID,
			Mode:               mode,
			EventSequence:      chk.EventSequence,
			RestoredFileCount:  len(restoreRes.RestoredFiles),
			DeletedFileCount:   len(restoreRes.DeletedFiles),
			Tainted:            tainted,
		})
		if marshalErr != nil {
			return operation.Result{}, fmt.Errorf("encode session.rewound.v1 payload: %w", marshalErr)
		}
		evID, idErr := newRewindEventID()
		if idErr != nil {
			return operation.Result{}, idErr
		}
		if _, appendErr := turnstore.NewEventStore(o.db).AppendSequenced(txCtx, resultSessionID, &turn.Event{
			ID:            evID,
			SessionID:     resultSessionID,
			Author:        "system",
			Kind:          EventKindSessionRewound,
			SchemaVersion: 1,
			Payload:       payloadBytes,
			CreatedAt:     now,
		}); appendErr != nil {
			return operation.Result{}, moduleFailure(appendErr)
		}

		out = RewindResult{
			SessionID:          sessionID,
			Mode:               mode,
			DryRun:             false,
			CheckpointID:       chk.ID,
			EventSequence:      chk.EventSequence,
			NewSessionID:       newSessionID,
			ForkID:             forkID,
			SafetyCheckpointID: restoreRes.SafetyCheckpointID,
			RestoredFiles:      restoreRes.RestoredFiles,
			DeletedFiles:       restoreRes.DeletedFiles,
			Tainted:            tainted,
		}
		return operation.JSONResult(out)
	})
	if err != nil {
		return operation.Result{}, err
	}

	durationMS := o.clock.Now().Sub(started).Milliseconds()
	span.SetAttributes(
		attribute.String("component", componentName),
		attribute.String("session_id", sessionID),
		attribute.String("checkpoint_id", chk.ID),
		attribute.String("mode", mode),
		attribute.Int64("duration_ms", durationMS),
	)
	o.logger.InfoContext(ctx, OperationRewind,
		"component", componentName,
		"session_id", sessionID,
		"checkpoint_id", chk.ID,
		"new_session_id", out.NewSessionID,
		"safety_checkpoint_id", out.SafetyCheckpointID,
		"mode", mode,
		"duration_ms", durationMS,
	)
	return res, nil
}

func (o *Operations) sessionHasActiveTurn(ctx context.Context, sessionID string) (bool, error) {
	if o.hasActiveTurn != nil {
		return o.hasActiveTurn(ctx, sessionID)
	}
	if o.db == nil {
		return false, nil
	}
	store, err := sqlite.NewSessionStore(&sqlite.SessionStoreOptions{DB: o.db})
	if err != nil {
		return false, err
	}
	status, err := store.Status(ctx, sessionID)
	if err != nil {
		return false, err
	}
	return status.ActiveTurnID != "" || status.QueueDepth > 0, nil
}

func newRewindEventID() (string, error) {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate rewind event id: %w", err)
	}
	return "ev_" + hex.EncodeToString(raw[:]), nil
}
