package handoff

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	ActionReply   = "handoff_reply"
	ActionRelease = "handoff_release"
)

type OperationDeps struct {
	Store         Store
	Deliver       func(ctx context.Context, handoff *Handoff, text string) error
	PersonaAuthor func(agentID string) string
	ClosedMessage func(agentID string) string
	AppendReply   func(ctx context.Context, handoff *Handoff, author, text string, at time.Time) error
	RecordAction  func(ctx context.Context, action string, handoff *Handoff, eventID string, at time.Time) error
	OnChanged     func(ctx context.Context)
	Logger        *slog.Logger
	Now           func() time.Time
}

type Operations struct {
	store         Store
	deliver       func(ctx context.Context, handoff *Handoff, text string) error
	personaAuthor func(agentID string) string
	closedMessage func(agentID string) string
	appendReply   func(ctx context.Context, handoff *Handoff, author, text string, at time.Time) error
	recordAction  func(ctx context.Context, action string, handoff *Handoff, eventID string, at time.Time) error
	onChanged     func(ctx context.Context)
	logger        *slog.Logger
	now           func() time.Time
}

func NewOperations(deps *OperationDeps) (*Operations, error) {
	if deps == nil || deps.Store == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "handoff operation deps need a store")
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	return &Operations{
		store:         deps.Store,
		deliver:       deps.Deliver,
		personaAuthor: deps.PersonaAuthor,
		closedMessage: deps.ClosedMessage,
		appendReply:   deps.AppendReply,
		recordAction:  deps.RecordAction,
		onChanged:     deps.OnChanged,
		logger:        logger,
		now:           now,
	}, nil
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationList, Handle: o.list},
		{ID: operationRelease, Handle: o.release},
		{ID: operationReply, Handle: o.reply},
	}
}

func moduleFailure(err error) error {
	return operation.ModuleFailure[ErrorCode](err)
}

func notPerformedModule(code ErrorCode, err error) error {
	return operation.NotPerformed(code, operation.RenderedOnce[ErrorCode](err))
}

func usage(detail string) error {
	return operation.NewError(operation.ErrorCodeInputInvalid, detail)
}

func openHandoffRecord(ctx context.Context, store Store, sessionID string) (Handoff, error) {
	if store == nil {
		return Handoff{}, fault.New(ErrorCodeInvalidArgument, "handoff store must not be nil")
	}
	handoff, found, err := store.Get(ctx, sessionID)
	if err != nil {
		return Handoff{}, err
	}
	if !found || !handoff.ReleasedAt.IsZero() {
		return Handoff{}, fault.New(ErrorCodeNotOpen, "this session has no open handoff")
	}
	return handoff, nil
}

type listRow struct {
	Session   string `json:"session"`
	Principal string `json:"principal"`
	Persona   string `json:"persona"`
	Opened    string `json:"opened"`
	Reason    string `json:"reason"`
}

func (o *Operations) list(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct{}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	openHandoffs, err := o.store.ListOpen(ctx)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := make([]listRow, 0, len(openHandoffs))
	for i := range openHandoffs {
		h := &openHandoffs[i]
		rows = append(rows, listRow{
			Session:   h.SessionID,
			Principal: h.PrincipalID,
			Persona:   h.AgentID,
			Opened:    h.OpenedAt.UTC().Format(time.RFC3339),
			Reason:    h.Reason,
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

type releaseInput struct {
	Session string `json:"session"`
}

func (o *Operations) release(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in releaseInput
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	session := strings.TrimSpace(in.Session)
	if session == "" {
		return operation.Result{}, usage("session id must not be blank")
	}
	var committed Handoff
	var didCommit bool
	var acknowledged bool
	result, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		existing, found, gErr := o.store.Get(ctx, session)
		if gErr != nil {
			return operation.Result{}, gErr
		}
		if !found {
			return operation.Result{}, fault.New(ErrorCodeNotOpen, "this session has no open handoff")
		}
		now := o.now().UTC()
		if !existing.ReleasedAt.IsZero() {
			if existing.ReleaseReason == ReleaseReasonTimeout && existing.TimeoutAcknowledgedAt.IsZero() {
				ackOK, ackErr := o.store.AcknowledgeTimeout(ctx, session, now)
				if ackErr != nil {
					return operation.Result{}, ackErr
				}
				if ackOK {
					acknowledged = true
					return operation.JSONResult(map[string]any{"released": session, "acknowledged": true})
				}
			}
			return operation.Result{}, fault.New(ErrorCodeNotOpen, "this session has no open handoff")
		}
		releasedHandoff, released, err := o.store.Release(ctx, session, now)
		if err != nil {
			return operation.Result{}, err
		}
		if !released {
			return operation.Result{}, fault.New(ErrorCodeNotOpen, "this session has no open handoff")
		}
		if o.recordAction != nil {
			if err := o.recordAction(ctx, ActionRelease, &releasedHandoff, "release-"+releasedHandoff.SessionID+"-"+now.Format(time.RFC3339Nano), now); err != nil {
				return operation.Result{}, err
			}
		}
		committed = releasedHandoff
		didCommit = true
		return operation.JSONResult(map[string]any{"released": releasedHandoff.SessionID})
	})
	if err != nil {
		return result, moduleFailure(err)
	}
	if didCommit && o.deliver != nil && o.closedMessage != nil {
		if err := o.deliver(ctx, &committed, o.closedMessage(committed.AgentID)); err != nil {
			o.logger.WarnContext(ctx, "handoff release notice failed", "component", "access")
		}
	}
	if (didCommit || acknowledged) && o.onChanged != nil {
		o.onChanged(ctx)
	}
	return result, nil
}

type replyInput struct {
	Session string `json:"session"`
	Text    string `json:"text"`
}

func (o *Operations) reply(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in replyInput
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	session := strings.TrimSpace(in.Session)
	if session == "" {
		return operation.Result{}, usage("session id must not be blank")
	}
	text := strings.TrimSpace(in.Text)
	if text == "" {
		return operation.Result{}, usage("reply text must not be empty")
	}
	handoff, err := openHandoffRecord(ctx, o.store, session)
	if err != nil {
		if code, ok := fault.CodeOf[ErrorCode](err); ok {
			return operation.Result{}, notPerformedModule(code, err)
		}
		return operation.Result{}, notPerformedModule(ErrorCodeUnavailable, fault.Wrap(ErrorCodeUnavailable, "handoff lookup failed", err))
	}
	if o.deliver != nil {
		if err := o.deliver(ctx, &handoff, text); err != nil {
			if fault.HasCode(err, ErrorCodeUnavailable) {
				return operation.Result{}, notPerformedModule(ErrorCodeUnavailable, err)
			}
			return operation.Result{}, moduleFailure(err)
		}
	}
	now := o.now().UTC()
	author := "aura"
	if o.personaAuthor != nil {
		if resolved := o.personaAuthor(handoff.AgentID); resolved != "" {
			author = resolved
		}
	}
	if o.appendReply != nil {
		if err := o.appendReply(ctx, &handoff, author, text, now); err != nil {
			return operation.Result{}, err
		}
	}
	if o.recordAction != nil {
		if err := o.recordAction(ctx, ActionReply, &handoff, "reply-"+handoff.SessionID+"-"+now.Format(time.RFC3339Nano), now); err != nil {
			return operation.Result{}, err
		}
	}
	if o.onChanged != nil {
		o.onChanged(ctx)
	}
	return operation.JSONResult(map[string]any{"replied": handoff.SessionID})
}
