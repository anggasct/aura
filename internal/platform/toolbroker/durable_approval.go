package toolbroker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/turn"
)

const defaultDurableApprovalTimeout = 30 * time.Minute

type ParkedApprovalCounter interface {
	CountPendingOwnerCards(ctx context.Context, ownerID string) (int, error)
}

type DurableApprovalOpenRequest struct {
	ApprovalID            string
	RunKey                string
	SignalName            string
	Prompt                *ApprovalPrompt
	RequesterClass        principal.Class
	AgentID               string
	Origin                turn.Origin
	ReplyContext          json.RawMessage
	OpenedAt              time.Time
	ExpiresAt             time.Time
	MaxParkedRunsPerOwner int
}

type DurableApprovalOpenResult struct {
	TokenID    string
	ApprovalID string
	SignalName string
	OpenedAt   time.Time
	ExpiresAt  time.Time
}

type DurableApprovalBridge interface {
	Reachable(sessionID string, origin turn.Origin, replyContext json.RawMessage, delegation *turn.DelegationContext) bool
	FullViewLimit(sessionID string, origin turn.Origin, replyContext json.RawMessage, delegation *turn.DelegationContext) int
	ApprovalTimeout(agentID string) time.Duration
	OpenCard(ctx context.Context, req *DurableApprovalOpenRequest) (DurableApprovalOpenResult, error)
	ExpireCard(ctx context.Context, tokenID string, now time.Time) error
	CancelCard(ctx context.Context, tokenID string, now time.Time) error
	EmitApprovalRequired(ctx context.Context, req *DurableApprovalOpenRequest, open *DurableApprovalOpenResult) error
}

type durableApprovalOpenRecord struct {
	Refused    bool             `json:"refused,omitempty"`
	Failure    *recordedFailure `json:"failure,omitempty"`
	TokenID    string           `json:"token_id,omitempty"`
	ApprovalID string           `json:"approval_id,omitempty"`
	SignalName string           `json:"signal_name,omitempty"`
	OpenedAt   time.Time        `json:"opened_at,omitempty"`
	ExpiresAt  time.Time        `json:"expires_at,omitempty"`
	ArgsDigest string           `json:"args_digest,omitempty"`
	PrevDigest string           `json:"preview_digest,omitempty"`
}

type durableWaitOutcome struct {
	Approved     bool
	Decision     string
	Failure      *recordedFailure
	WaitOpenedAt time.Time
	WaitEndedAt  time.Time
}

type durableApprovalParams struct {
	request       *ToolRequest
	openActionKey string
	slotKey       string
	buildPrompt   func(ctx context.Context) (*ApprovalPrompt, error)
}

func decodeDurableApprovalOpen(raw []byte) (durableApprovalOpenRecord, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var rec durableApprovalOpenRecord
	if err := decoder.Decode(&rec); err != nil {
		return durableApprovalOpenRecord{}, false
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return durableApprovalOpenRecord{}, false
	}
	if rec.Refused {
		return rec, rec.Failure != nil && recordableClass(rec.Failure.Class)
	}
	if rec.TokenID == "" || rec.ApprovalID == "" || rec.SignalName == "" || len(rec.ArgsDigest) != 64 || rec.ExpiresAt.IsZero() {
		return durableApprovalOpenRecord{}, false
	}
	return rec, true
}

func sha256HexString(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func (b *Broker) screenApprovalText(toolName string, prompt *ApprovalPrompt) error {
	secrets := b.secretValues()
	forms := secretForms(secrets)
	fields := []string{prompt.Arguments, prompt.FullArguments}
	if prompt.Delegation != nil {
		fields = append(fields, prompt.Delegation.TaskSummary, prompt.Delegation.SpecialistName)
	}
	if prompt.Ask != nil {
		fields = append(fields, prompt.Ask.Title, prompt.Ask.Detail, prompt.Ask.More, prompt.Ask.Says, prompt.Ask.From, prompt.Ask.Every)
	}
	for _, text := range fields {
		if text == "" {
			continue
		}
		if _, matched := secret.MatchSensitive(text, nil); matched {
			return errorf(ResultPolicyDenied, "tool %q approval display holds sensitive content and failed closed", toolName)
		}
		if len(forms) > 0 && containsForm([]byte(text), forms) {
			return errorf(ResultPolicyDenied, "tool %q approval display holds a configured secret and failed closed", toolName)
		}
	}
	return nil
}

func (b *Broker) waitDurableApproval(ctx context.Context, scope *durable.TurnScope, params durableApprovalParams) (durableWaitOutcome, error) {
	inv := scope.Invocation()
	req := params.request
	key := toolKey(req)

	openRaw, err := inv.RunAction(ctx, params.openActionKey, func(actionCtx context.Context) ([]byte, error) {
		prompt, promptErr := params.buildPrompt(actionCtx)
		if promptErr != nil {
			var refusal *fault.Error[ResultClass]
			if actionCtx.Err() != nil || !errors.As(promptErr, &refusal) || !recordableClass(refusal.Code) {
				return nil, b.redactedAuthorizationError(promptErr)
			}
			return json.Marshal(durableApprovalOpenRecord{
				Refused: true,
				Failure: &recordedFailure{Class: refusal.Code, Detail: string(redact([]byte(refusal.Detail), b.secretValues()))},
			})
		}
		if screenErr := b.screenApprovalText(req.ToolName, prompt); screenErr != nil {
			var refusal *fault.Error[ResultClass]
			if errors.As(screenErr, &refusal) {
				return json.Marshal(durableApprovalOpenRecord{
					Refused: true,
					Failure: &recordedFailure{Class: refusal.Code, Detail: string(redact([]byte(refusal.Detail), b.secretValues()))},
				})
			}
			return nil, screenErr
		}

		signal := scope.ApprovalSignal(params.slotKey)
		approvalID := durable.FormatApprovalAddr(inv.Run().Key, signal)
		now := b.clock.Now().UTC()
		ttl := b.durableApprovals.ApprovalTimeout(req.AgentID)
		if ttl <= 0 {
			ttl = defaultDurableApprovalTimeout
		}
		expiresAt := now.Add(ttl)
		restriction := turn.ToolRestrictionFrom(actionCtx)
		maxParked := 0
		if restriction != nil && restriction.AccessAsk {
			if restriction.MaxParkedRunsPerOwner > 0 {
				maxParked = restriction.MaxParkedRunsPerOwner
			}
			if !restriction.ParkedWaitUntil.IsZero() {
				if !restriction.ParkedWaitUntil.After(now) {
					return json.Marshal(durableApprovalOpenRecord{
						Refused: true,
						Failure: &recordedFailure{
							Class:  ResultDeadlineExceeded,
							Detail: "not enough time before next scheduled run to wait for approval",
						},
					})
				}
				expiresAt = restriction.ParkedWaitUntil.UTC()
			}
		} else if ctrl := turn.DeadlineControllerFrom(actionCtx); ctrl != nil && !ctrl.ExplicitDeadline().IsZero() && ctrl.ExplicitDeadline().Before(expiresAt) {
			expiresAt = ctrl.ExplicitDeadline()
		}
		prompt.ExpiresAt = expiresAt
		prompt.ReplyContext = slices.Clone(req.ReplyContext)

		openReq := DurableApprovalOpenRequest{
			ApprovalID:            approvalID,
			RunKey:                inv.Run().Key,
			SignalName:            signal,
			Prompt:                prompt,
			RequesterClass:        requestClass(req),
			AgentID:               req.AgentID,
			Origin:                req.Origin,
			ReplyContext:          slices.Clone(req.ReplyContext),
			OpenedAt:              now,
			ExpiresAt:             expiresAt,
			MaxParkedRunsPerOwner: maxParked,
		}
		openRes, openErr := b.durableApprovals.OpenCard(actionCtx, &openReq)
		if openErr != nil {
			var refusal *fault.Error[ResultClass]
			if actionCtx.Err() == nil && errors.As(openErr, &refusal) && recordableClass(refusal.Code) {
				return json.Marshal(durableApprovalOpenRecord{
					Refused: true,
					Failure: &recordedFailure{Class: refusal.Code, Detail: string(redact([]byte(refusal.Detail), b.secretValues()))},
				})
			}
			return nil, openErr
		}
		if openRes.OpenedAt.IsZero() {
			openRes.OpenedAt = now
		}
		if openRes.ExpiresAt.IsZero() {
			openRes.ExpiresAt = expiresAt
		}
		if openRes.SignalName == "" {
			openRes.SignalName = signal
		}
		if openRes.ApprovalID == "" {
			openRes.ApprovalID = approvalID
		}
		_ = b.durableApprovals.EmitApprovalRequired(actionCtx, &openReq, &openRes)
		return json.Marshal(durableApprovalOpenRecord{
			TokenID:    openRes.TokenID,
			ApprovalID: openRes.ApprovalID,
			SignalName: openRes.SignalName,
			OpenedAt:   openRes.OpenedAt.UTC(),
			ExpiresAt:  openRes.ExpiresAt.UTC(),
			ArgsDigest: prompt.ArgumentsDigest,
			PrevDigest: prompt.PreviewDigest,
		})
	})
	if err != nil {
		return durableWaitOutcome{}, b.unrecordedAuthorization(req, err)
	}
	openRec, valid := decodeDurableApprovalOpen(openRaw)
	if !valid {
		return durableWaitOutcome{}, errorf(ResultPolicyDenied, "tool %q has an unreadable approval-open record", key)
	}
	if openRec.Refused {
		return durableWaitOutcome{Failure: openRec.Failure}, nil
	}

	ctrl := turn.DeadlineControllerFrom(ctx)
	waitCtx := ctx
	var cleanupWait func()
	if ctrl != nil {
		waitCtx, cleanupWait = ctrl.PauseForApproval(ctx)
		defer cleanupWait()
	}
	payload, timedOut, ok := inv.WaitUntil(waitCtx, openRec.SignalName, openRec.ExpiresAt)
	endedAt := b.clock.Now().UTC()
	if !ok {
		preempted := durable.Preempted(waitCtx) || durable.Preempted(ctx)
		if !preempted {
			_ = b.durableApprovals.CancelCard(context.WithoutCancel(ctx), openRec.TokenID, endedAt)
		}
		if ctrl != nil {
			ctrl.ResumeAfterApproval(time.Time{}, time.Time{})
		}
		if durable.Preempted(waitCtx) {
			return durableWaitOutcome{}, context.Cause(waitCtx)
		}
		if durable.Preempted(ctx) {
			return durableWaitOutcome{}, context.Cause(ctx)
		}
		if waitCtx.Err() != nil {
			return durableWaitOutcome{}, waitCtx.Err()
		}
		return durableWaitOutcome{}, context.Canceled
	}
	if timedOut {
		waitEnd := openRec.ExpiresAt.UTC()
		_ = b.durableApprovals.ExpireCard(context.WithoutCancel(ctx), openRec.TokenID, waitEnd)
		if ctrl != nil {
			ctrl.ResumeAfterApproval(openRec.OpenedAt, waitEnd)
		}
		return durableWaitOutcome{
			Failure: &recordedFailure{
				Class:  ResultPolicyDenied,
				Detail: "tool " + `"` + key + `"` + " approval failed closed: approval_timeout: owner did not answer the approval in time",
			},
			WaitOpenedAt: openRec.OpenedAt,
			WaitEndedAt:  waitEnd,
		}, nil
	}

	decision, validDecision := durable.DecodeApprovalDecisionPayload(payload)
	if !validDecision || decision.ArgumentsDigest != openRec.ArgsDigest || decision.PreviewDigest != openRec.PrevDigest {
		waitEnd := endedAt
		if !openRec.ExpiresAt.IsZero() && waitEnd.After(openRec.ExpiresAt.UTC()) {
			waitEnd = openRec.ExpiresAt.UTC()
		}
		if ctrl != nil {
			ctrl.ResumeAfterApproval(openRec.OpenedAt, waitEnd)
		}
		return durableWaitOutcome{
			Failure: &recordedFailure{
				Class:  ResultPolicyDenied,
				Detail: "tool " + `"` + key + `"` + " approval decision payload failed verification",
			},
			WaitOpenedAt: openRec.OpenedAt,
			WaitEndedAt:  waitEnd,
		}, nil
	}
	waitEnd := decision.ResolvedAt.UTC()
	if waitEnd.IsZero() {
		waitEnd = endedAt
	}
	if ctrl != nil {
		ctrl.ResumeAfterApproval(openRec.OpenedAt, waitEnd)
	}
	if !durable.IsApprovedDecision(decision.Decision) {
		detail := "tool " + `"` + key + `"` + " approval was rejected"
		if note := strings.TrimSpace(decision.Note); note != "" {
			detail += "; owner instruction: " + note
		}
		return durableWaitOutcome{
			Approved: false,
			Decision: decision.Decision,
			Failure: &recordedFailure{
				Class:  ResultApprovalRequired,
				Detail: detail,
			},
			WaitOpenedAt: openRec.OpenedAt,
			WaitEndedAt:  waitEnd,
		}, nil
	}
	return durableWaitOutcome{
		Approved:     true,
		Decision:     decision.Decision,
		WaitOpenedAt: openRec.OpenedAt,
		WaitEndedAt:  waitEnd,
	}, nil
}
