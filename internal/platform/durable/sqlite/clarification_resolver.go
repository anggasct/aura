package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
)

type ClarificationResolver struct {
	db     *sql.DB
	store  *ClarificationStore
	rt     durable.Runtime
	clock  durable.Clock
	editor durable.ClarificationEditor
	closer durable.ClarificationCloser
}

func NewClarificationResolver(
	db *sql.DB,
	rt durable.Runtime,
	clock durable.Clock,
	editor durable.ClarificationEditor,
	closer durable.ClarificationCloser,
) *ClarificationResolver {
	if clock == nil {
		clock = durable.RealClock()
	}
	return &ClarificationResolver{
		db:     db,
		store:  NewClarificationStore(db),
		rt:     rt,
		clock:  clock,
		editor: editor,
		closer: closer,
	}
}

func (r *ClarificationResolver) Store() *ClarificationStore {
	if r == nil {
		return nil
	}
	return r.store
}

type draftAnswer struct {
	Selected  []string `json:"selected,omitempty"`
	OtherText string   `json:"other_text,omitempty"`
}

func (r *ClarificationResolver) checkChannelAuthTx(txCtx context.Context, rec *durable.PendingClarification, channel, accountName, actor string, scope [2]string) (bool, error) {
	matched, err := r.store.hasAuthorizedDelivery(txCtx, rec.TokenID, channel, accountName, actor, scope[0], scope[1])
	if err != nil {
		return false, err
	}
	if matched {
		return true, nil
	}
	return rec.Channel == channel &&
		rec.AccountName == accountName &&
		rec.OwnerActor == actor &&
		rec.ScopeA == scope[0] &&
		rec.ScopeB == scope[1], nil
}

func (r *ClarificationResolver) HandleCallback(ctx context.Context, req *durable.HandleClarificationCallbackRequest) (durable.ClarificationActionResult, error) {
	if r == nil || r.db == nil || r.rt == nil {
		return durable.ClarificationActionResult{}, invalidArgument("clarification resolver is not configured")
	}
	if req == nil || req.TokenID == "" {
		return durable.ClarificationActionResult{}, fault.New(ErrorCodeClarificationNotFound, "clarification token is required")
	}

	var result durable.ClarificationActionResult
	var terminalErr error
	txErr := dbsqlite.RunInTx(ctx, r.db, func(txCtx context.Context) error {
		rec, found, err := r.store.GetByToken(txCtx, req.TokenID)
		if err != nil {
			return err
		}
		if !found {
			return fault.New(ErrorCodeClarificationNotFound, "clarification not found")
		}
		if req.CheckChannelAuth {
			ok, authErr := r.checkChannelAuthTx(txCtx, rec, req.Channel, req.AccountName, req.Actor, req.Scope)
			if authErr != nil {
				return authErr
			}
			if !ok {
				return fault.New(ErrorCodeClarificationDenied, "clarification action denied")
			}
		}
		now := r.clock.Now().UTC()
		if term, checkErr := r.checkLiveTx(ctx, txCtx, rec, now); checkErr != nil {
			if term {
				terminalErr = checkErr
				return nil
			}
			return checkErr
		}

		questions, drafts, err := decodeQuestionsAndDrafts(rec)
		if err != nil {
			return err
		}
		resolvedBy := req.ResolvedBy
		if resolvedBy == "" {
			resolvedBy = req.Actor
		}
		surface := req.Channel
		if surface == "" {
			surface = rec.Channel
		}

		switch req.Op {
		case durable.ClarificationOpCancel:
			res := durable.ClarificationResolution{
				Status:     durable.ClarificationStateCancelled,
				Answers:    []durable.ClarificationAnswer{},
				ResolvedBy: resolvedBy,
				ResolvedAt: now,
			}
			return r.finalizeTx(ctx, txCtx, rec, req.DeliveryMessageID, surface, req.DeviceLabel, &res, &result)

		case durable.ClarificationOpSelect:
			if req.QuestionIndex != rec.CurrentIndex || req.QuestionIndex < 0 || req.QuestionIndex >= len(questions) {
				return invalidArgument("question index out of range")
			}
			q := questions[req.QuestionIndex]
			if q.MultiSelect {
				return invalidArgument("single-select op is invalid for multi-select question")
			}
			if req.OptionIndex < 0 || req.OptionIndex >= len(q.Options) {
				return invalidArgument("option index out of range")
			}
			drafts[q.ID] = draftAnswer{Selected: []string{q.Options[req.OptionIndex].Label}}
			return r.advanceOrFinalizeTx(ctx, txCtx, rec, questions, drafts, req.DeliveryMessageID, resolvedBy, surface, req.DeviceLabel, now, &result)

		case durable.ClarificationOpToggle:
			if req.QuestionIndex != rec.CurrentIndex || req.QuestionIndex < 0 || req.QuestionIndex >= len(questions) {
				return invalidArgument("question index out of range")
			}
			q := questions[req.QuestionIndex]
			if !q.MultiSelect {
				return invalidArgument("toggle op is only valid for multi-select question")
			}
			if req.OptionIndex < 0 || req.OptionIndex >= len(q.Options) {
				return invalidArgument("option index out of range")
			}
			label := q.Options[req.OptionIndex].Label
			cur := drafts[q.ID]
			if idx := slices.Index(cur.Selected, label); idx >= 0 {
				cur.Selected = slices.Delete(cur.Selected, idx, idx+1)
			} else {
				cur.Selected = append(cur.Selected, label)
			}
			cur.OtherText = ""
			drafts[q.ID] = cur
			return r.updateProgressTx(ctx, txCtx, rec, drafts, rec.CurrentIndex, false, req.DeliveryMessageID, &result)

		case durable.ClarificationOpDone:
			if req.QuestionIndex != rec.CurrentIndex || req.QuestionIndex < 0 || req.QuestionIndex >= len(questions) {
				return invalidArgument("question index out of range")
			}
			q := questions[req.QuestionIndex]
			if !q.MultiSelect {
				return invalidArgument("done op is only valid for multi-select question")
			}
			cur := drafts[q.ID]
			if len(cur.Selected) == 0 && strings.TrimSpace(cur.OtherText) == "" {
				return invalidArgument("select at least one option before continuing")
			}
			return r.advanceOrFinalizeTx(ctx, txCtx, rec, questions, drafts, req.DeliveryMessageID, resolvedBy, surface, req.DeviceLabel, now, &result)

		case durable.ClarificationOpOther:
			if req.QuestionIndex != rec.CurrentIndex || req.QuestionIndex < 0 || req.QuestionIndex >= len(questions) {
				return invalidArgument("question index out of range")
			}
			return r.updateProgressTx(ctx, txCtx, rec, drafts, rec.CurrentIndex, true, req.DeliveryMessageID, &result)

		default:
			return invalidArgument("unsupported clarification callback op")
		}
	})
	if txErr != nil {
		return durable.ClarificationActionResult{}, txErr
	}
	if terminalErr != nil {
		return durable.ClarificationActionResult{}, terminalErr
	}
	return result, nil
}

func (r *ClarificationResolver) AnswerFreeText(ctx context.Context, req *durable.AnswerClarificationFreeTextRequest) (durable.ClarificationActionResult, error) {
	if r == nil || r.db == nil || r.rt == nil {
		return durable.ClarificationActionResult{}, invalidArgument("clarification resolver is not configured")
	}
	if req == nil || req.SessionID == "" {
		return durable.ClarificationActionResult{}, fault.New(ErrorCodeClarificationNotFound, "session_id is required")
	}
	trimmed := trimFreeText(req.Text)
	if trimmed == "" {
		return durable.ClarificationActionResult{}, invalidArgument("free text answer must not be empty")
	}

	var result durable.ClarificationActionResult
	var terminalErr error
	txErr := dbsqlite.RunInTx(ctx, r.db, func(txCtx context.Context) error {
		rec, found, err := r.store.GetActiveBySession(txCtx, req.SessionID)
		if err != nil {
			return err
		}
		if !found {
			return fault.New(ErrorCodeClarificationNotFound, "no active clarification for session")
		}
		if req.CheckChannelAuth {
			ok, authErr := r.checkChannelAuthTx(txCtx, rec, req.Channel, req.AccountName, req.Actor, req.Scope)
			if authErr != nil {
				return authErr
			}
			if !ok {
				return fault.New(ErrorCodeClarificationDenied, "clarification free-text answer denied")
			}
		}
		now := r.clock.Now().UTC()
		if term, checkErr := r.checkLiveTx(ctx, txCtx, rec, now); checkErr != nil {
			if term {
				terminalErr = checkErr
				return nil
			}
			return checkErr
		}
		resolvedBy := req.ResolvedBy
		if resolvedBy == "" {
			resolvedBy = req.Actor
		}
		if resolvedBy == "" {
			return invalidArgument("resolved_by is required")
		}
		surface := req.Channel
		if surface == "" {
			surface = rec.Channel
		}
		if rec.AwaitingFreeText {
			questions, drafts, err := decodeQuestionsAndDrafts(rec)
			if err != nil {
				return err
			}
			if rec.CurrentIndex < 0 || rec.CurrentIndex >= len(questions) {
				return invalidArgument("question index out of range")
			}
			q := questions[rec.CurrentIndex]
			drafts[q.ID] = draftAnswer{OtherText: trimmed}
			return r.advanceOrFinalizeTx(ctx, txCtx, rec, questions, drafts, "", resolvedBy, surface, req.DeviceLabel, now, &result)
		}
		res := durable.ClarificationResolution{
			Status:     durable.ClarificationStateFreeText,
			Answers:    []durable.ClarificationAnswer{},
			FreeText:   trimmed,
			ResolvedBy: resolvedBy,
			ResolvedAt: now,
		}
		return r.finalizeTx(ctx, txCtx, rec, "", surface, req.DeviceLabel, &res, &result)
	})
	if txErr != nil {
		return durable.ClarificationActionResult{}, txErr
	}
	if terminalErr != nil {
		return durable.ClarificationActionResult{}, terminalErr
	}
	return result, nil
}

func (r *ClarificationResolver) ResolveComplete(ctx context.Context, req *durable.ResolveClarificationRequest) (durable.ClarificationActionResult, error) {
	if r == nil || r.db == nil || r.rt == nil {
		return durable.ClarificationActionResult{}, invalidArgument("clarification resolver is not configured")
	}
	if req == nil || req.TokenID == "" {
		return durable.ClarificationActionResult{}, fault.New(ErrorCodeClarificationNotFound, "clarification token is required")
	}

	var result durable.ClarificationActionResult
	var terminalErr error
	txErr := dbsqlite.RunInTx(ctx, r.db, func(txCtx context.Context) error {
		rec, found, err := r.store.GetByToken(txCtx, req.TokenID)
		if err != nil {
			return err
		}
		if !found {
			return fault.New(ErrorCodeClarificationNotFound, "clarification not found")
		}
		now := r.clock.Now().UTC()
		if term, checkErr := r.checkLiveTx(ctx, txCtx, rec, now); checkErr != nil {
			if term {
				terminalErr = checkErr
				return nil
			}
			return checkErr
		}
		questions, _, err := decodeQuestionsAndDrafts(rec)
		if err != nil {
			return err
		}
		surface := req.Surface
		if surface == "" {
			surface = rec.Channel
		}

		switch req.Status {
		case durable.ClarificationStateCancelled:
			res := durable.ClarificationResolution{
				Status:     durable.ClarificationStateCancelled,
				Answers:    []durable.ClarificationAnswer{},
				ResolvedBy: req.ResolvedBy,
				ResolvedAt: now,
			}
			return r.finalizeTx(ctx, txCtx, rec, "", surface, req.DeviceLabel, &res, &result)

		case durable.ClarificationStateFreeText:
			if req.ResolvedBy == "" {
				return invalidArgument("resolved_by is required")
			}
			trimmed := strings.TrimSpace(req.FreeText)
			if trimmed == "" || utf8.RuneCountInString(trimmed) > durable.MaxClarificationFreeTextRunes {
				return invalidArgument("free_text must be between 1 and 2000 runes")
			}
			res := durable.ClarificationResolution{
				Status:     durable.ClarificationStateFreeText,
				Answers:    []durable.ClarificationAnswer{},
				FreeText:   trimmed,
				ResolvedBy: req.ResolvedBy,
				ResolvedAt: now,
			}
			return r.finalizeTx(ctx, txCtx, rec, "", surface, req.DeviceLabel, &res, &result)

		case durable.ClarificationStateAnswered:
			if req.ResolvedBy == "" {
				return invalidArgument("resolved_by is required")
			}
			normalized, valErr := validateCompleteAnswers(questions, req.Answers)
			if valErr != nil {
				return valErr
			}
			res := durable.ClarificationResolution{
				Status:     durable.ClarificationStateAnswered,
				Answers:    normalized,
				ResolvedBy: req.ResolvedBy,
				ResolvedAt: now,
			}
			return r.finalizeTx(ctx, txCtx, rec, "", surface, req.DeviceLabel, &res, &result)

		default:
			return invalidArgument("status must be answered, free_text, or cancelled")
		}
	})
	if txErr != nil {
		return durable.ClarificationActionResult{}, txErr
	}
	if terminalErr != nil {
		return durable.ClarificationActionResult{}, terminalErr
	}
	return result, nil
}

func (r *ClarificationResolver) checkLiveTx(outerCtx, txCtx context.Context, rec *durable.PendingClarification, now time.Time) (committed bool, err error) {
	switch rec.State {
	case durable.ClarificationStateAnswered, durable.ClarificationStateFreeText:
		return false, fault.New(ErrorCodeClarificationConsumed, "clarification was already answered")
	case durable.ClarificationStateExpired:
		return false, fault.New(ErrorCodeClarificationExpired, "clarification has expired")
	case durable.ClarificationStateCancelled:
		return false, fault.New(ErrorCodeRunTerminal, "clarification was cancelled")
	}
	if !now.Before(rec.ExpiresAt) {
		if markErr := r.markTerminalTx(outerCtx, txCtx, rec, durable.ClarificationStateExpired, now); markErr != nil {
			return false, markErr
		}
		return true, fault.New(ErrorCodeClarificationExpired, "clarification has expired")
	}
	var runState string
	var cancelRequested int
	err = dbsqlite.Conn(txCtx, r.db).QueryRowContext(txCtx,
		`SELECT state, cancel_requested FROM durable_run WHERE key = ?`, rec.RunKey).
		Scan(&runState, &cancelRequested)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (durable.RunState(runState) != durable.RunRunning || cancelRequested != 0)) {
		if markErr := r.markTerminalTx(outerCtx, txCtx, rec, durable.ClarificationStateCancelled, now); markErr != nil {
			return false, markErr
		}
		return true, fault.New(ErrorCodeRunTerminal, "clarification run is no longer active")
	}
	if err != nil {
		return false, fmt.Errorf("read durable_run for clarification: %w", err)
	}
	var waitOutcome string
	err = dbsqlite.Conn(txCtx, r.db).QueryRowContext(txCtx,
		`SELECT outcome FROM durable_wait WHERE run_key = ? AND name = ? AND seq = 0`,
		rec.RunKey, rec.SignalName).Scan(&waitOutcome)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("read durable_wait for clarification: %w", err)
	}
	if err == nil {
		switch waitOutcome {
		case waitTimedOut:
			if markErr := r.markTerminalTx(outerCtx, txCtx, rec, durable.ClarificationStateExpired, now); markErr != nil {
				return false, markErr
			}
			return true, fault.New(ErrorCodeClarificationExpired, "clarification wait has timed out")
		case waitSignalled:
			return false, fault.New(ErrorCodeClarificationConsumed, "clarification wait was already signalled")
		}
	}
	return false, nil
}

func (r *ClarificationResolver) markTerminalTx(outerCtx, txCtx context.Context, rec *durable.PendingClarification, state string, now time.Time) error {
	hasUnclosed, err := r.store.HasUnclosedDeliveries(txCtx, rec.TokenID)
	if err != nil {
		return err
	}
	needsClose := rec.DeliveryMessageID != "" || hasUnclosed
	closedVal := 1
	if needsClose {
		closedVal = 0
	}
	_, err = dbsqlite.Conn(txCtx, r.db).ExecContext(txCtx, `
		UPDATE pending_clarification
		SET state = ?,
		    resolved_by = '',
		    resolved_at = ?,
		    awaiting_free_text = 0,
		    delivery_closed = ?
		WHERE token_id = ? AND state IN ('opening', 'pending')`,
		state, now.UTC().Format(time.RFC3339Nano), closedVal, rec.TokenID)
	if err != nil {
		return fmt.Errorf("mark clarification %s: %w", state, err)
	}
	if r.closer != nil && needsClose {
		snapshot := *rec
		snapshot.State = state
		snapshot.ResolvedBy = ""
		snapshot.ResolvedAt = now.UTC()
		snapshot.AwaitingFreeText = false
		snapshot.DeliveryClosed = false
		dbsqlite.AfterCommit(txCtx, r.db, func() {
			closeCtx, cancel := context.WithTimeout(context.WithoutCancel(outerCtx), 10*time.Second)
			defer cancel()
			if closeErr := r.closer.ClosePrompt(closeCtx, &snapshot); closeErr == nil {
				_ = r.store.MarkDeliveryClosed(closeCtx, snapshot.TokenID)
			}
		})
	}
	return nil
}

func (r *ClarificationResolver) advanceOrFinalizeTx(
	outerCtx context.Context,
	txCtx context.Context,
	rec *durable.PendingClarification,
	questions []durable.ClarificationQuestion,
	drafts map[string]draftAnswer,
	deliveryMessageID string,
	resolvedBy string,
	surface string,
	deviceLabel string,
	now time.Time,
	out *durable.ClarificationActionResult,
) error {
	nextIndex := rec.CurrentIndex + 1
	if nextIndex < len(questions) {
		return r.updateProgressTx(outerCtx, txCtx, rec, drafts, nextIndex, false, deliveryMessageID, out)
	}
	if resolvedBy == "" {
		return invalidArgument("resolved_by is required")
	}
	answers := make([]durable.ClarificationAnswer, 0, len(questions))
	for _, q := range questions {
		d := drafts[q.ID]
		selected := d.Selected
		if selected == nil {
			selected = []string{}
		}
		answers = append(answers, durable.ClarificationAnswer{
			ID:        q.ID,
			Prompt:    q.Prompt,
			Selected:  selected,
			OtherText: d.OtherText,
		})
	}
	res := durable.ClarificationResolution{
		Status:     durable.ClarificationStateAnswered,
		Answers:    answers,
		ResolvedBy: resolvedBy,
		ResolvedAt: now,
	}
	return r.finalizeTx(outerCtx, txCtx, rec, deliveryMessageID, surface, deviceLabel, &res, out)
}

func (r *ClarificationResolver) updateProgressTx(
	outerCtx context.Context,
	txCtx context.Context,
	rec *durable.PendingClarification,
	drafts map[string]draftAnswer,
	nextIndex int,
	awaitingFreeText bool,
	deliveryMessageID string,
	out *durable.ClarificationActionResult,
) error {
	draftRaw, err := json.Marshal(drafts)
	if err != nil {
		return fmt.Errorf("encode draft answers: %w", err)
	}
	if len(draftRaw) > durable.MaxClarificationDraftBytes {
		return invalidArgument("draft answers exceed size limit")
	}
	res, err := dbsqlite.Conn(txCtx, r.db).ExecContext(txCtx, `
		UPDATE pending_clarification
		SET draft_answers_json = ?,
		    current_index = ?,
		    awaiting_free_text = ?,
		    delivery_message_id = COALESCE(NULLIF(delivery_message_id, ''), ?)
		WHERE token_id = ? AND state IN ('opening', 'pending')`,
		string(draftRaw), nextIndex, boolToInt(awaitingFreeText), deliveryMessageID, rec.TokenID)
	if err != nil {
		return fmt.Errorf("update clarification progress: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("clarification progress rows affected: %w", err)
	}
	if affected == 0 {
		return fault.New(ErrorCodeClarificationConsumed, "clarification was already resolved")
	}
	hasDeliveries, err := r.store.HasUnclosedDeliveries(txCtx, rec.TokenID)
	if err != nil {
		return err
	}
	updated := *rec
	updated.DraftAnswersJSON = string(draftRaw)
	updated.CurrentIndex = nextIndex
	updated.AwaitingFreeText = awaitingFreeText
	if updated.DeliveryMessageID == "" && deliveryMessageID != "" {
		updated.DeliveryMessageID = deliveryMessageID
	}
	*out = durable.ClarificationActionResult{Record: &updated}
	if r.editor != nil && (updated.DeliveryMessageID != "" || hasDeliveries) {
		snapshot := updated
		dbsqlite.AfterCommit(txCtx, r.db, func() {
			editCtx, cancel := context.WithTimeout(context.WithoutCancel(outerCtx), 10*time.Second)
			defer cancel()
			_ = r.editor.EditPrompt(editCtx, &snapshot)
		})
	}
	return nil
}

func (r *ClarificationResolver) finalizeTx(
	outerCtx context.Context,
	txCtx context.Context,
	rec *durable.PendingClarification,
	deliveryMessageID string,
	surface string,
	deviceLabel string,
	resolution *durable.ClarificationResolution,
	out *durable.ClarificationActionResult,
) error {
	payload, err := resolution.Encode()
	if err != nil {
		return fmt.Errorf("encode clarification resolution: %w", err)
	}
	resolutionJSON := ""
	if resolution.Status == durable.ClarificationStateAnswered || resolution.Status == durable.ClarificationStateFreeText {
		resolutionJSON = string(payload)
	}
	hasUnclosed, err := r.store.HasUnclosedDeliveries(txCtx, rec.TokenID)
	if err != nil {
		return err
	}
	effectiveMsgID := rec.DeliveryMessageID
	if effectiveMsgID == "" {
		effectiveMsgID = deliveryMessageID
	}
	needsClose := effectiveMsgID != "" || hasUnclosed
	closedVal := 1
	if needsClose {
		closedVal = 0
	}
	res, err := dbsqlite.Conn(txCtx, r.db).ExecContext(txCtx, `
		UPDATE pending_clarification
		SET state = ?,
		    resolution_json = ?,
		    resolved_by = ?,
		    resolved_surface = ?,
		    resolved_device_label = ?,
		    resolved_at = ?,
		    awaiting_free_text = 0,
		    delivery_message_id = COALESCE(NULLIF(delivery_message_id, ''), ?),
		    delivery_closed = ?
		WHERE token_id = ? AND state IN ('opening', 'pending')`,
		resolution.Status, resolutionJSON, resolution.ResolvedBy, surface, deviceLabel,
		resolution.ResolvedAt.UTC().Format(time.RFC3339Nano), deliveryMessageID, closedVal, rec.TokenID)
	if err != nil {
		return fmt.Errorf("finalize clarification: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("finalize clarification rows affected: %w", err)
	}
	if affected == 0 {
		return fault.New(ErrorCodeClarificationConsumed, "clarification was already resolved")
	}
	if err := r.rt.Signal(txCtx, durable.RunRef{Key: rec.RunKey}, rec.SignalName, payload); err != nil {
		return err
	}
	updated := *rec
	updated.State = resolution.Status
	updated.ResolutionJSON = resolutionJSON
	updated.ResolvedBy = resolution.ResolvedBy
	updated.ResolvedSurface = surface
	updated.ResolvedDeviceLabel = deviceLabel
	updated.ResolvedAt = resolution.ResolvedAt.UTC()
	updated.AwaitingFreeText = false
	if updated.DeliveryMessageID == "" && deliveryMessageID != "" {
		updated.DeliveryMessageID = deliveryMessageID
	}
	updated.DeliveryClosed = !needsClose
	resCopy := *resolution
	*out = durable.ClarificationActionResult{
		Record:     &updated,
		Terminal:   true,
		Resolution: &resCopy,
	}
	if r.closer != nil && needsClose {
		snapshot := updated
		dbsqlite.AfterCommit(txCtx, r.db, func() {
			closeCtx, cancel := context.WithTimeout(context.WithoutCancel(outerCtx), 10*time.Second)
			defer cancel()
			if err := r.closer.ClosePrompt(closeCtx, &snapshot); err == nil {
				_ = r.store.MarkDeliveryClosed(closeCtx, snapshot.TokenID)
			}
		})
	}
	return nil
}

func decodeQuestionsAndDrafts(rec *durable.PendingClarification) ([]durable.ClarificationQuestion, map[string]draftAnswer, error) {
	var questions []durable.ClarificationQuestion
	if err := json.Unmarshal([]byte(rec.QuestionsJSON), &questions); err != nil {
		return nil, nil, fmt.Errorf("decode clarification questions: %w", err)
	}
	drafts := map[string]draftAnswer{}
	if rec.DraftAnswersJSON != "" && rec.DraftAnswersJSON != "{}" {
		if err := json.Unmarshal([]byte(rec.DraftAnswersJSON), &drafts); err != nil {
			return nil, nil, fmt.Errorf("decode clarification drafts: %w", err)
		}
	}
	return questions, drafts, nil
}

func validateCompleteAnswers(questions []durable.ClarificationQuestion, answers []durable.ClarificationAnswer) ([]durable.ClarificationAnswer, error) {
	byID := make(map[string]durable.ClarificationAnswer, len(answers))
	for _, a := range answers {
		if a.ID == "" {
			return nil, invalidArgument("answer id is required")
		}
		if _, dup := byID[a.ID]; dup {
			return nil, invalidArgument("duplicate answer id " + a.ID)
		}
		byID[a.ID] = a
	}
	if len(byID) != len(questions) {
		return nil, invalidArgument("every question must be answered")
	}
	normalized := make([]durable.ClarificationAnswer, 0, len(questions))
	for _, q := range questions {
		a, ok := byID[q.ID]
		if !ok {
			return nil, invalidArgument("missing answer for question " + q.ID)
		}
		other := strings.TrimSpace(a.OtherText)
		if utf8.RuneCountInString(other) > durable.MaxClarificationFreeTextRunes {
			return nil, invalidArgument("other_text exceeds 2000 runes")
		}
		if len(a.Selected) == 0 && other == "" {
			return nil, invalidArgument("question " + q.ID + " requires selected option(s) or other_text")
		}
		if !q.MultiSelect && len(a.Selected) > 1 {
			return nil, invalidArgument("single-select question " + q.ID + " allows at most one selection")
		}
		validLabels := make(map[string]bool, len(q.Options))
		for _, opt := range q.Options {
			validLabels[opt.Label] = true
		}
		seen := make(map[string]bool, len(a.Selected))
		selected := make([]string, 0, len(a.Selected))
		for _, sel := range a.Selected {
			if !validLabels[sel] {
				return nil, invalidArgument("unknown option " + sel + " for question " + q.ID)
			}
			if seen[sel] {
				return nil, invalidArgument("duplicate option " + sel + " for question " + q.ID)
			}
			seen[sel] = true
			selected = append(selected, sel)
		}
		normalized = append(normalized, durable.ClarificationAnswer{
			ID:        q.ID,
			Prompt:    q.Prompt,
			Selected:  selected,
			OtherText: other,
		})
	}
	return normalized, nil
}

func trimFreeText(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ""
	}
	if utf8.RuneCountInString(trimmed) <= durable.MaxClarificationFreeTextRunes {
		return trimmed
	}
	runes := []rune(trimmed)
	return string(runes[:durable.MaxClarificationFreeTextRunes])
}
