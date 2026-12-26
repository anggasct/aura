package turnops

import (
	"context"
	"database/sql"
	"log/slog"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/workspace"
)

const (
	componentName = "session_replay"
	tracerName    = "github.com/anggasct/aura/internal/platform/turn/ops"
)

type OperationDeps struct {
	DB                     *sql.DB
	Config                 *Config
	DefaultDeliveryMode    turn.DeliveryMode
	Vault                  *secret.Vault
	Effects                EffectStateReader
	Compactor              SessionCompactor
	Checkpoints            *workspace.CheckpointManager
	HasActiveTurn          func(ctx context.Context, sessionID string) (bool, error)
	HasActiveWorkspaceTurn func(ctx context.Context, workspaceRoot, projectID string) (bool, error)
	Logger                 *slog.Logger
	Clock                  durable.Clock
}

type Operations struct {
	db                     *sql.DB
	cfg                    Config
	defaultDeliveryMode    turn.DeliveryMode
	vault                  *secret.Vault
	effects                EffectStateReader
	compactor              SessionCompactor
	checkpoints            *workspace.CheckpointManager
	hasActiveTurn          func(ctx context.Context, sessionID string) (bool, error)
	hasActiveWorkspaceTurn func(ctx context.Context, workspaceRoot, projectID string) (bool, error)
	logger                 *slog.Logger
	clock                  durable.Clock
}

func NewOperations(deps *OperationDeps) *Operations {
	cfg := DefaultConfig()
	defaultMode := turn.DeliveryModeQueue
	var db *sql.DB
	var vault *secret.Vault
	var effects EffectStateReader
	var compactor SessionCompactor
	var checkpoints *workspace.CheckpointManager
	var hasActiveTurn func(ctx context.Context, sessionID string) (bool, error)
	var hasActiveWorkspaceTurn func(ctx context.Context, workspaceRoot, projectID string) (bool, error)
	var logger *slog.Logger
	var clock durable.Clock
	if deps != nil {
		db = deps.DB
		if deps.Config != nil {
			cfg = *deps.Config
		}
		if turn.IsValidDeliveryMode(deps.DefaultDeliveryMode) {
			defaultMode = deps.DefaultDeliveryMode
		}
		vault = deps.Vault
		effects = deps.Effects
		compactor = deps.Compactor
		checkpoints = deps.Checkpoints
		hasActiveTurn = deps.HasActiveTurn
		hasActiveWorkspaceTurn = deps.HasActiveWorkspaceTurn
		logger = deps.Logger
		clock = deps.Clock
	}
	if effects == nil && db != nil {
		effects = NewSQLiteEffectStateReader(db)
	}
	if logger == nil {
		logger = slog.Default()
	}
	if clock == nil {
		clock = durable.RealClock()
	}
	return &Operations{
		db:                     db,
		cfg:                    cfg,
		defaultDeliveryMode:    defaultMode,
		vault:                  vault,
		effects:                effects,
		compactor:              compactor,
		checkpoints:            checkpoints,
		hasActiveTurn:          hasActiveTurn,
		hasActiveWorkspaceTurn: hasActiveWorkspaceTurn,
		logger:                 logger,
		clock:                  clock,
	}
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: OperationFork, Handle: o.handleFork},
		{ID: OperationReplay, Handle: o.handleReplay},
		{ID: OperationTranscript, Handle: o.handleTranscript},
		{ID: OperationExport, Handle: o.handleExport},
		{ID: OperationCompact, Handle: o.handleCompact},
		{ID: OperationMode, Handle: o.handleMode},
		{ID: OperationRewind, Handle: o.handleRewind, LivePreview: o.previewRewind},
	}
}

func moduleFailure(err error) error {
	if fault.HasCode(err, turnstore.ErrorCodePolicyDenied) {
		return fault.New(operation.ErrorCodePolicyDenied, "session access denied")
	}
	if fault.HasCode(err, ErrorCodeInvalidArgument) || fault.HasCode(err, turnstore.ErrorCodeInvalidArgument) {
		return operation.NewError(operation.ErrorCodeInputInvalid, err.Error())
	}
	if _, ok := fault.CodeOf[ErrorCode](err); ok {
		return operation.ModuleFailure[ErrorCode](err)
	}
	if _, ok := fault.CodeOf[turnstore.ErrorCode](err); ok {
		return operation.ModuleFailure[turnstore.ErrorCode](err)
	}
	if _, ok := fault.CodeOf[workspace.ErrorCode](err); ok {
		return operation.ModuleFailure[workspace.ErrorCode](err)
	}
	return err
}

func errorCodeString(err error) string {
	if err == nil {
		return "ok"
	}
	if code, ok := fault.CodeOf[ErrorCode](err); ok {
		return string(code)
	}
	if code, ok := fault.CodeOf[turnstore.ErrorCode](err); ok {
		return string(code)
	}
	if code, ok := fault.CodeOf[operation.ErrorCode](err); ok {
		return string(code)
	}
	return "error"
}

func nonNegativeSeq(v int64) (uint64, error) {
	if v < 0 {
		return 0, fault.New(turnstore.ErrorCodeEventBoundaryInvalid, "sequence must not be negative")
	}
	return uint64(v), nil
}

func (o *Operations) handleFork(ctx context.Context, call *operation.Call) (operation.Result, error) {
	started := o.clock.Now()
	ctx, span := otel.Tracer(tracerName).Start(ctx, OperationFork)
	defer span.End()

	var in struct {
		Source         string `json:"source"`
		At             int64  `json:"at"`
		Digest         string `json:"digest"`
		IdempotencyKey string `json:"idempotency_key"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	atSeq, err := nonNegativeSeq(in.At)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	idempKey := in.IdempotencyKey
	if idempKey == "" {
		idempKey = call.IdempotencyKey
	}
	forkReq := &turnstore.ForkRequest{
		SourceSessionID: in.Source,
		SourceSequence:  atSeq,
		CallerOwnerID:   call.Caller.PrincipalID,
		ExpectedDigest:  in.Digest,
		IdempotencyKey:  idempKey,
		MaxEvents:       o.cfg.MaxEvents,
		Now:             o.clock.Now(),
	}

	var forkRes *turnstore.ForkResult
	res, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		var txErr error
		forkRes, txErr = turnstore.ForkSessionInTx(txCtx, sqlite.Conn(txCtx, o.db), forkReq)
		if txErr != nil {
			return operation.Result{}, moduleFailure(txErr)
		}
		return operation.JSONResult(map[string]any{
			"fork_id":             forkRes.ForkID,
			"source_session_id":   forkRes.SourceSessionID,
			"child_session_id":    forkRes.ChildSessionID,
			"source_sequence":     forkRes.SourceSequence,
			"source_event_digest": forkRes.SourceEventDigest,
			"tainted":             forkRes.Tainted,
		})
	})

	durationMS := o.clock.Now().Sub(started).Milliseconds()
	code := errorCodeString(err)
	attrs := []attribute.KeyValue{
		attribute.String("component", componentName),
		attribute.String("source_session_id", in.Source),
		attribute.Int64("to_sequence", in.At),
		attribute.Int64("duration_ms", durationMS),
		attribute.String("result_code", code),
	}
	logArgs := []any{
		"component", componentName,
		"source_session_id", in.Source,
		"to_sequence", in.At,
		"duration_ms", durationMS,
		"result_code", code,
	}
	if forkRes != nil {
		attrs = append(attrs,
			attribute.String("child_session_id", forkRes.ChildSessionID),
			attribute.String("source_digest", forkRes.SourceEventDigest),
		)
		logArgs = append(logArgs,
			"child_session_id", forkRes.ChildSessionID,
			"source_digest", forkRes.SourceEventDigest,
		)
	}
	span.SetAttributes(attrs...)
	o.logger.InfoContext(ctx, OperationFork, logArgs...)
	return res, err
}

func (o *Operations) handleReplay(ctx context.Context, call *operation.Call) (operation.Result, error) {
	started := o.clock.Now()
	ctx, span := otel.Tracer(tracerName).Start(ctx, OperationReplay)
	defer span.End()

	var in struct {
		Session string `json:"session"`
		From    int64  `json:"from"`
		To      int64  `json:"to"`
		Digest  string `json:"digest"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	fromSeq, err := nonNegativeSeq(in.From)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	toSeq, err := nonNegativeSeq(in.To)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}

	replayRes, err := ReplaySession(ctx, o.db, o.effects, &ReplayRequest{
		SessionID:      in.Session,
		CallerOwnerID:  call.Caller.PrincipalID,
		FromSequence:   fromSeq,
		ToSequence:     toSeq,
		ExpectedDigest: in.Digest,
		Mode:           ReplayModeProviderFree,
		MaxEvents:      o.cfg.MaxEvents,
		PolicyVersion:  DefaultPolicyVersion,
	})

	durationMS := o.clock.Now().Sub(started).Milliseconds()
	code := errorCodeString(err)
	attrs := []attribute.KeyValue{
		attribute.String("component", componentName),
		attribute.String("source_session_id", in.Session),
		attribute.Int64("duration_ms", durationMS),
		attribute.String("result_code", code),
	}
	logArgs := []any{
		"component", componentName,
		"source_session_id", in.Session,
		"duration_ms", durationMS,
		"result_code", code,
	}
	if replayRes != nil {
		attrs = append(attrs,
			attribute.Int64("from_sequence", int64FromUint64Clamped(replayRes.FromSequence)),
			attribute.Int64("to_sequence", int64FromUint64Clamped(replayRes.ToSequence)),
			attribute.Int("event_count", replayRes.EventCount),
			attribute.Int("unrecognized_event_count", replayRes.UnrecognizedEventCount),
			attribute.String("source_digest", replayRes.SourceDigest),
			attribute.String("result_digest", replayRes.ResultDigest),
		)
		logArgs = append(logArgs,
			"from_sequence", replayRes.FromSequence,
			"to_sequence", replayRes.ToSequence,
			"event_count", replayRes.EventCount,
			"unrecognized_event_count", replayRes.UnrecognizedEventCount,
			"source_digest", replayRes.SourceDigest,
			"result_digest", replayRes.ResultDigest,
		)
	}
	span.SetAttributes(attrs...)
	o.logger.InfoContext(ctx, OperationReplay, logArgs...)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(replayRes)
}

func (o *Operations) handleTranscript(ctx context.Context, call *operation.Call) (operation.Result, error) {
	started := o.clock.Now()
	ctx, span := otel.Tracer(tracerName).Start(ctx, OperationTranscript)
	defer span.End()

	var in struct {
		Session string `json:"session"`
		From    int64  `json:"from"`
		To      int64  `json:"to"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	fromSeq, err := nonNegativeSeq(in.From)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	toSeq, err := nonNegativeSeq(in.To)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}

	tableRes, err := TranscriptTable(ctx, o.db, o.vault, &TranscriptRequest{
		SessionID:          in.Session,
		CallerOwnerID:      call.Caller.PrincipalID,
		FromSequence:       fromSeq,
		ToSequence:         toSeq,
		MaxEvents:          o.cfg.MaxEvents,
		MaxTranscriptBytes: int64(o.cfg.MaxTranscriptBytes),
	})

	durationMS := o.clock.Now().Sub(started).Milliseconds()
	code := errorCodeString(err)
	attrs := []attribute.KeyValue{
		attribute.String("component", componentName),
		attribute.String("source_session_id", in.Session),
		attribute.Int64("duration_ms", durationMS),
		attribute.String("result_code", code),
	}
	logArgs := []any{
		"component", componentName,
		"source_session_id", in.Session,
		"duration_ms", durationMS,
		"result_code", code,
	}
	if tableRes != nil {
		attrs = append(attrs,
			attribute.Int("event_count", len(tableRes.Rows)),
			attribute.String("source_digest", tableRes.SourceDigest),
		)
		logArgs = append(logArgs,
			"event_count", len(tableRes.Rows),
			"source_digest", tableRes.SourceDigest,
		)
	}
	span.SetAttributes(attrs...)
	o.logger.InfoContext(ctx, OperationTranscript, logArgs...)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(map[string]any{"rows": tableRes.Rows})
}

func (o *Operations) handleExport(ctx context.Context, call *operation.Call) (operation.Result, error) {
	started := o.clock.Now()
	ctx, span := otel.Tracer(tracerName).Start(ctx, OperationExport)
	defer span.End()

	var in struct {
		Session   string `json:"session"`
		Out       string `json:"out"`
		Format    string `json:"format"`
		From      int64  `json:"from"`
		To        int64  `json:"to"`
		Overwrite bool   `json:"overwrite"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	fromSeq, err := nonNegativeSeq(in.From)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	toSeq, err := nonNegativeSeq(in.To)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}

	exportRes, err := ExportTranscript(ctx, o.db, o.vault, &ExportRequest{
		SessionID:          in.Session,
		CallerOwnerID:      call.Caller.PrincipalID,
		OutPath:            in.Out,
		Format:             in.Format,
		FromSequence:       fromSeq,
		ToSequence:         toSeq,
		Overwrite:          in.Overwrite,
		MaxEvents:          o.cfg.MaxEvents,
		MaxTranscriptBytes: int64(o.cfg.MaxTranscriptBytes),
	})

	durationMS := o.clock.Now().Sub(started).Milliseconds()
	code := errorCodeString(err)
	attrs := []attribute.KeyValue{
		attribute.String("component", componentName),
		attribute.String("source_session_id", in.Session),
		attribute.Int64("duration_ms", durationMS),
		attribute.String("result_code", code),
	}
	logArgs := []any{
		"component", componentName,
		"source_session_id", in.Session,
		"duration_ms", durationMS,
		"result_code", code,
	}
	if exportRes != nil {
		attrs = append(attrs,
			attribute.Int("event_count", exportRes.EventCount),
			attribute.String("source_digest", exportRes.SourceDigest),
		)
		logArgs = append(logArgs,
			"event_count", exportRes.EventCount,
			"source_digest", exportRes.SourceDigest,
		)
	}
	span.SetAttributes(attrs...)
	o.logger.InfoContext(ctx, OperationExport, logArgs...)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(exportRes)
}

func int64FromUint64Clamped(v uint64) int64 {
	const maxInt64 = uint64(1<<63 - 1)
	if v > maxInt64 {
		return int64(maxInt64)
	}
	return int64(v)
}
