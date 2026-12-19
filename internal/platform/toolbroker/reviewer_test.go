package toolbroker

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolcall"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type stubActionReviewer struct {
	mu           sync.Mutex
	calls        int
	advisoryOnly []bool
	reviewFn     func(ctx context.Context, req *ReviewRequest) (ReviewResult, error)
	linked       map[string]string
	observed     []bool
}

func (s *stubActionReviewer) Review(ctx context.Context, req *ReviewRequest) (ReviewResult, error) {
	s.mu.Lock()
	s.calls++
	s.advisoryOnly = append(s.advisoryOnly, req.AdvisoryOnly)
	fn := s.reviewFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return ReviewResult{
		DecisionID:    "dec-1",
		Verdict:       ReviewerApprove,
		RuleID:        "rule-1",
		RuleVersion:   1,
		RequestDigest: req.Request.RequestDigest,
		ArgumentsHash: approval.HashArguments(req.Request.Arguments),
		SessionID:     req.Request.SessionID,
		ExpiresAt:     req.ExpiresAt,
	}, nil
}

func (s *stubActionReviewer) LinkEffectIntent(_ context.Context, decisionID, effectIntentID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.linked == nil {
		s.linked = map[string]string{}
	}
	s.linked[decisionID] = effectIntentID
	return nil
}

func (s *stubActionReviewer) ObserveOwnerDecision(_ context.Context, _ *ApprovalPrompt, approved bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.observed = append(s.observed, approved)
}

func (s *stubActionReviewer) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

type stubPreGate struct {
	decision PreGateDecision
	err      error
}

func (g *stubPreGate) EvaluatePreGate(_ context.Context, _ *ToolRequest, _ *tools.Definition) (PreGateDecision, error) {
	return g.decision, g.err
}

func newReviewerTestBroker(t *testing.T, reviewer ActionReviewer, preGate PolicyPreGate, decider ApprovalDecider) (*Broker, *effect.Journal) {
	t.Helper()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), effect.Schema())
	turns := turnstore.NewTurnStore(db)
	if err := turnstore.NewSessionService(db).Create(t.Context(), &turn.Session{
		ID:        "sess-1",
		OwnerID:   "owner-1",
		CreatedAt: time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC),
		UpdatedAt: time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	journal, err := effect.NewJournal(db, effect.Options{Turns: turns})
	if err != nil {
		t.Fatalf("NewJournal: %v", err)
	}
	executor, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	broker, err := New(&Options{
		Effects:         executor,
		ApprovalDecider: decider,
		ApprovalReachable: func(string) bool {
			return true
		},
		PolicyPreGate:  preGate,
		ActionReviewer: reviewer,
		Clock:          durabletest.NewManualClock(now),
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	return broker, journal
}

func registerTestTool(t *testing.T, broker *Broker, def tools.Definition, preview Previewer) {
	t.Helper()
	if def.Version == "" {
		def.Version = tools.Version
	}
	if len(def.Schema) == 0 {
		def.Schema = json.RawMessage(`{"type":"object","properties":{"item":{"type":"string"}}}`)
	}
	if def.Validator == nil {
		def.Validator = func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil }
	}
	if def.Operation != "" {
		if err := def.ApplyOperationFlags(); err != nil {
			t.Fatalf("ApplyOperationFlags(%s): %v", def.Name, err)
		}
	}
	rule := DefaultRule(&def)
	rule.RequiresApproval = def.RequiresApproval
	if err := broker.RegisterProvider(reviewerTestProvider([]ToolRegistration{{
		Definition: def,
		Rule:       rule,
		Preview:    preview,
		Adapter: func(_ context.Context, _ *ToolRequest, _ approval.Constraints) (ToolResult, error) {
			return ToolResult{Class: ResultOK, Output: json.RawMessage(`{"ok":true}`)}, nil
		},
	}})); err != nil {
		t.Fatalf("RegisterProvider(%s): %v", def.Name, err)
	}
}

type reviewerTestProvider []ToolRegistration

func (p reviewerTestProvider) Tools() []ToolRegistration { return p }

func makeTestRequest(toolName string, origin turn.Origin, tainted bool) *ToolRequest {
	return &ToolRequest{
		RequestID:             "req-" + toolName,
		TurnID:                "turn-1",
		SessionID:             "sess-1",
		PrincipalID:           "owner-1",
		PrincipalClass:        principal.ClassOwner,
		AgentID:               "default",
		ToolName:              toolName,
		ToolVersion:           tools.Version,
		Arguments:             json.RawMessage(`{"item":"standup"}`),
		Trust:                 approval.TrustOwnerInput,
		IdempotencyKey:        "idem-" + toolName,
		AllocateEventSequence: true,
		EventAuthor:           "default",
		Origin:                origin,
		Tainted:               tainted,
	}
}

func TestReviewerNeverApprovesTrustGrantDestructivePurchaseOutboundCall(t *testing.T) {
	t.Parallel()
	previewer := func(_ context.Context, _ *ToolRequest) (Preview, error) {
		return Preview{Lines: []string{"preview line"}, Digest: sha256HexString("preview")}, nil
	}
	cases := []struct {
		name    string
		def     tools.Definition
		preview Previewer
	}{
		{
			name: "trust_grant",
			def: tools.Definition{
				Name:          "aura_access_grant",
				Operation:     "access.grant",
				Risk:          tools.RiskTrustGrant,
				FreshApproval: true,
			},
			preview: previewer,
		},
		{
			name: "destructive",
			def: tools.Definition{
				Name:      "aura_calendar_delete",
				Operation: "calendar.delete",
				Risk:      tools.RiskDestructive,
			},
			preview: previewer,
		},
		{
			name: "purchase",
			def: tools.Definition{
				Name:             "buy_item",
				Effectful:        true,
				RequiresApproval: true,
				ActionCategory:   tools.ActionCategoryPurchase,
			},
		},
		{
			name: "outbound_call",
			def: tools.Definition{
				Name:             "place_call",
				Effectful:        true,
				RequiresApproval: true,
				ActionCategory:   tools.ActionCategoryOutboundCall,
			},
		},
		{
			name: "exec",
			def: tools.Definition{
				Name:             "exec",
				Effectful:        true,
				RequiresApproval: true,
			},
		},
		{
			name: "code_execute",
			def: tools.Definition{
				Name:             "code_execute",
				Effectful:        true,
				RequiresApproval: true,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var ownerAsked atomic.Int32
			reviewer := &stubActionReviewer{}
			broker, _ := newReviewerTestBroker(t, reviewer, nil, func(_ context.Context, _ *ApprovalPrompt) (bool, error) {
				ownerAsked.Add(1)
				return true, nil
			})
			registerTestTool(t, broker, tc.def, tc.preview)

			res, err := broker.Execute(t.Context(), makeTestRequest(tc.def.Name, turn.OriginTerminal, false))
			if err != nil {
				t.Fatalf("Execute(%s): %v", tc.name, err)
			}
			if res.Class != ResultOK {
				t.Fatalf("Class = %s, want ok", res.Class)
			}
			if ownerAsked.Load() != 1 {
				t.Fatalf("ownerAsked = %d, want 1 (reviewer must never approve %s)", ownerAsked.Load(), tc.name)
			}
		})
	}
}

func TestReviewerNeverApprovesTaintedSink(t *testing.T) {
	t.Parallel()
	var ownerAsked atomic.Int32
	reviewer := &stubActionReviewer{}
	broker, _ := newReviewerTestBroker(t, reviewer, nil, func(_ context.Context, _ *ApprovalPrompt) (bool, error) {
		ownerAsked.Add(1)
		return true, nil
	})
	registerTestTool(t, broker, tools.Definition{
		Name:             "email_send",
		Effectful:        true,
		RequiresApproval: true,
		ExternalSink:     true,
		StateChanging:    true,
	}, nil)

	if _, err := broker.Execute(t.Context(), makeTestRequest("email_send", turn.OriginTerminal, true)); err != nil {
		t.Fatalf("Execute tainted sink: %v", err)
	}
	if ownerAsked.Load() != 1 {
		t.Fatalf("ownerAsked = %d, want 1 for tainted external sink", ownerAsked.Load())
	}
}

func TestReviewerCannotApproveOwnRuleChanges(t *testing.T) {
	t.Parallel()
	var ownerAsked atomic.Int32
	reviewer := &stubActionReviewer{}
	broker, _ := newReviewerTestBroker(t, reviewer, nil, func(_ context.Context, _ *ApprovalPrompt) (bool, error) {
		ownerAsked.Add(1)
		return true, nil
	})
	registerTestTool(t, broker, tools.Definition{
		Name:          "aura_reviewer_rule_add",
		Operation:     "reviewer.rule.add",
		Risk:          tools.RiskTrustGrant,
		FreshApproval: true,
	}, func(_ context.Context, _ *ToolRequest) (Preview, error) {
		return Preview{Lines: []string{"add rule"}, Digest: sha256HexString("add rule")}, nil
	})

	if _, err := broker.Execute(t.Context(), makeTestRequest("aura_reviewer_rule_add", turn.OriginTerminal, false)); err != nil {
		t.Fatalf("Execute reviewer.rule.add: %v", err)
	}
	if ownerAsked.Load() != 1 {
		t.Fatalf("ownerAsked = %d, want 1 for reviewer.rule.add", ownerAsked.Load())
	}
}

func TestReviewerApprovesEligibleCleanScheduleTurnAndFailsClosedOnEscalate(t *testing.T) {
	t.Parallel()
	t.Run("approved_by_reviewer", func(t *testing.T) {
		t.Parallel()
		reviewer := &stubActionReviewer{}
		broker, _ := newReviewerTestBroker(t, reviewer, nil, nil)
		registerTestTool(t, broker, tools.Definition{
			Name:      "aura_calendar_create",
			Operation: "calendar.create",
			Risk:      tools.RiskChange,
		}, nil)

		res, err := broker.Execute(t.Context(), makeTestRequest("aura_calendar_create", turn.OriginSchedule, false))
		if err != nil {
			t.Fatalf("Execute clean schedule approved: %v", err)
		}
		if res.Class != ResultOK {
			t.Fatalf("Class = %s, want ok", res.Class)
		}
		if reviewer.callCount() != 1 {
			t.Fatalf("reviewer calls = %d, want 1", reviewer.callCount())
		}
	})

	t.Run("escalated_returns_unattended_refusal", func(t *testing.T) {
		t.Parallel()
		reviewer := &stubActionReviewer{
			reviewFn: func(_ context.Context, _ *ReviewRequest) (ReviewResult, error) {
				return ReviewResult{DecisionID: "dec-esc", Verdict: ReviewerEscalate, Reason: "no schedule rule"}, nil
			},
		}
		broker, _ := newReviewerTestBroker(t, reviewer, nil, nil)
		registerTestTool(t, broker, tools.Definition{
			Name:      "aura_calendar_create",
			Operation: "calendar.create",
			Risk:      tools.RiskChange,
		}, nil)

		_, err := broker.Execute(t.Context(), makeTestRequest("aura_calendar_create", turn.OriginSchedule, false))
		if !fault.HasCode(err, ResultOwnerTurnRequired) && !fault.HasCode(err, ResultApprovalRequired) {
			t.Fatalf("Execute clean schedule escalated err = %v, want unattended refusal", err)
		}
	})
}

func TestReviewerApprovalBindsExactArgumentsSessionExpiry(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		mutate func(res *ReviewResult, now time.Time)
	}{
		{
			name: "mutated_arguments_hash",
			mutate: func(res *ReviewResult, _ time.Time) {
				res.ArgumentsHash = approval.HashArguments(json.RawMessage(`{"item":"mutated"}`))
			},
		},
		{
			name: "wrong_session_id",
			mutate: func(res *ReviewResult, _ time.Time) {
				res.SessionID = "sess-other"
			},
		},
		{
			name: "expired_grant",
			mutate: func(res *ReviewResult, now time.Time) {
				res.ExpiresAt = now.Add(-time.Second)
			},
		},
	}

	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var ownerAsked atomic.Int32
			reviewer := &stubActionReviewer{
				reviewFn: func(_ context.Context, req *ReviewRequest) (ReviewResult, error) {
					res := ReviewResult{
						DecisionID:    "dec-bind",
						Verdict:       ReviewerApprove,
						RuleID:        "rule-bind",
						RuleVersion:   1,
						RequestDigest: req.Request.RequestDigest,
						ArgumentsHash: approval.HashArguments(req.Request.Arguments),
						SessionID:     req.Request.SessionID,
						ExpiresAt:     req.ExpiresAt,
					}
					tc.mutate(&res, now)
					return res, nil
				},
			}
			broker, _ := newReviewerTestBroker(t, reviewer, nil, func(_ context.Context, _ *ApprovalPrompt) (bool, error) {
				ownerAsked.Add(1)
				return true, nil
			})
			registerTestTool(t, broker, tools.Definition{
				Name:             "calendar_create",
				Effectful:        true,
				RequiresApproval: true,
			}, nil)

			if _, err := broker.Execute(t.Context(), makeTestRequest("calendar_create", turn.OriginTerminal, false)); err != nil {
				t.Fatalf("Execute(%s): %v", tc.name, err)
			}
			if ownerAsked.Load() != 1 {
				t.Fatalf("ownerAsked = %d, want 1 when %s", ownerAsked.Load(), tc.name)
			}
		})
	}
}

func TestReviewerDurableReplayDoesNotReinvokeLLM(t *testing.T) {
	t.Parallel()
	reviewer := &stubActionReviewer{}
	broker, journal := newReviewerTestBroker(t, reviewer, nil, nil)
	registerTestTool(t, broker, tools.Definition{
		Name:             "calendar_create",
		Effectful:        true,
		RequiresApproval: true,
	}, nil)

	hosted := startHostedRuntime(t)
	hosted.run(t, func(ctx context.Context, inv durable.Invocation) error {
		scope := durable.NewTurnScope(inv)
		slot := toolcall.NewBatch(1, 1).Slot(0)
		slot.TaintRecorded()
		defer slot.Close()
		callCtx := toolcall.With(durable.WithTurnScope(ctx, scope), slot)
		if _, err := broker.Execute(callCtx, makeTestRequest("calendar_create", turn.OriginTerminal, false)); err != nil {
			return err
		}
		if reviewer.callCount() != 1 {
			t.Errorf("reviewer calls after first execute = %d, want 1", reviewer.callCount())
		}
		clk, ok := broker.clock.(*durabletest.ManualClock)
		if !ok {
			t.Fatalf("broker.clock has type %T, want *durabletest.ManualClock", broker.clock)
		}
		clk.Advance(10 * time.Minute)
		_, err := broker.Execute(callCtx, makeTestRequest("calendar_create", turn.OriginTerminal, false))
		return err
	})
	if reviewer.callCount() != 1 {
		t.Fatalf("reviewer calls after replay = %d, want 1 (must not re-invoke LLM)", reviewer.callCount())
	}

	req1 := makeTestRequest("calendar_create", turn.OriginTerminal, false)
	intent, found, err := journal.GetByKey(t.Context(), effectProvider, "calendar_create", req1.IdempotencyKey)
	if err != nil || !found {
		t.Fatalf("GetByKey = (%v, %v, %v), want found", intent, found, err)
	}
	if intent.ReviewerDecisionID != "dec-1" || intent.ReviewerRuleID != "rule-1" {
		t.Fatalf("intent reviewer fields = (%q, %q), want (dec-1, rule-1)", intent.ReviewerDecisionID, intent.ReviewerRuleID)
	}
}

func TestReviewerFailClosedOnTimeoutErrorMalformedJSON(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		reviewFn func(ctx context.Context, req *ReviewRequest) (ReviewResult, error)
	}{
		{
			name: "timeout_error",
			reviewFn: func(_ context.Context, _ *ReviewRequest) (ReviewResult, error) {
				return ReviewResult{}, context.DeadlineExceeded
			},
		},
		{
			name: "transport_error",
			reviewFn: func(_ context.Context, _ *ReviewRequest) (ReviewResult, error) {
				return ReviewResult{}, errors.New("upstream unavailable")
			},
		},
		{
			name: "error_fallback_verdict",
			reviewFn: func(_ context.Context, _ *ReviewRequest) (ReviewResult, error) {
				return ReviewResult{
					DecisionID:     "dec-fb",
					Verdict:        ReviewerErrorFallback,
					FallbackReason: "malformed_json",
				}, nil
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var ownerAsked atomic.Int32
			reviewer := &stubActionReviewer{reviewFn: tc.reviewFn}
			broker, _ := newReviewerTestBroker(t, reviewer, nil, func(_ context.Context, _ *ApprovalPrompt) (bool, error) {
				ownerAsked.Add(1)
				return true, nil
			})
			registerTestTool(t, broker, tools.Definition{
				Name:             "calendar_create",
				Effectful:        true,
				RequiresApproval: true,
			}, nil)

			if _, err := broker.Execute(t.Context(), makeTestRequest("calendar_create", turn.OriginTerminal, false)); err != nil {
				t.Fatalf("Execute(%s): %v", tc.name, err)
			}
			if ownerAsked.Load() != 1 {
				t.Fatalf("ownerAsked = %d, want 1 on %s", ownerAsked.Load(), tc.name)
			}
		})
	}
}

func TestReviewerAdvisoryTimeoutStillOpensOwnerCard(t *testing.T) {
	t.Parallel()
	var gotPrompt *ApprovalPrompt
	reviewer := &stubActionReviewer{
		reviewFn: func(_ context.Context, req *ReviewRequest) (ReviewResult, error) {
			if !req.AdvisoryOnly {
				t.Fatalf("expected AdvisoryOnly=true for L0 purchase tool")
			}
			return ReviewResult{}, context.DeadlineExceeded
		},
	}
	broker, _ := newReviewerTestBroker(t, reviewer, nil, func(_ context.Context, prompt *ApprovalPrompt) (bool, error) {
		p := *prompt
		gotPrompt = &p
		return true, nil
	})
	registerTestTool(t, broker, tools.Definition{
		Name:             "buy_item",
		Effectful:        true,
		RequiresApproval: true,
		ActionCategory:   tools.ActionCategoryPurchase,
	}, nil)

	if _, err := broker.Execute(t.Context(), makeTestRequest("buy_item", turn.OriginTerminal, false)); err != nil {
		t.Fatalf("Execute purchase with advisory timeout: %v", err)
	}
	if gotPrompt == nil {
		t.Fatalf("expected owner approval prompt to open even when advisory timed out")
	}
	if gotPrompt.ReviewerAssessment != nil {
		t.Fatalf("expected nil ReviewerAssessment on timeout, got %+v", gotPrompt.ReviewerAssessment)
	}
}

func TestReviewerDecisionRecordedInEffectJournal(t *testing.T) {
	t.Parallel()
	reviewer := &stubActionReviewer{}
	broker, journal := newReviewerTestBroker(t, reviewer, nil, nil)
	registerTestTool(t, broker, tools.Definition{
		Name:             "calendar_create",
		Effectful:        true,
		RequiresApproval: true,
	}, nil)

	req := makeTestRequest("calendar_create", turn.OriginTerminal, false)
	if _, err := broker.Execute(t.Context(), req); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	intent, found, err := journal.GetByKey(t.Context(), effectProvider, "calendar_create", req.IdempotencyKey)
	if err != nil || !found {
		t.Fatalf("GetByKey = (%v, %v, %v), want found", intent, found, err)
	}
	if intent.ReviewerDecisionID != "dec-1" || intent.ReviewerRuleID != "rule-1" {
		t.Fatalf("effect_intent reviewer columns = (%q, %q), want (dec-1, rule-1)", intent.ReviewerDecisionID, intent.ReviewerRuleID)
	}
	reviewer.mu.Lock()
	linkedID := reviewer.linked["dec-1"]
	reviewer.mu.Unlock()
	if linkedID != intent.ID {
		t.Fatalf("LinkEffectIntent recorded %q, want %q", linkedID, intent.ID)
	}
}

func TestToolBrokerPolicyPreGateBlocksOrPinsL0BeforeReviewer(t *testing.T) {
	t.Parallel()
	t.Run("deny_blocks_before_reviewer", func(t *testing.T) {
		t.Parallel()
		reviewer := &stubActionReviewer{}
		preGate := &stubPreGate{
			decision: PreGateDecision{
				Outcome:    PreGateDeny,
				ReasonCode: "constitution_halted",
				Reason:     "owner constitution halt active",
			},
		}
		broker, _ := newReviewerTestBroker(t, reviewer, preGate, nil)
		registerTestTool(t, broker, tools.Definition{
			Name:             "calendar_create",
			Effectful:        true,
			RequiresApproval: true,
		}, nil)

		_, err := broker.Execute(t.Context(), makeTestRequest("calendar_create", turn.OriginTerminal, false))
		if !fault.HasCode(err, ResultPolicyDenied) {
			t.Fatalf("Execute err = %v, want ResultPolicyDenied", err)
		}
		if reviewer.callCount() != 0 {
			t.Fatalf("reviewer calls = %d, want 0 when pre-gate denies", reviewer.callCount())
		}
	})

	t.Run("require_owner_pins_L0_before_reviewer", func(t *testing.T) {
		t.Parallel()
		var ownerAsked atomic.Int32
		reviewer := &stubActionReviewer{}
		preGate := &stubPreGate{
			decision: PreGateDecision{
				Outcome:       PreGateRequireOwner,
				MaxTrustLevel: TrustLevelL0,
				ReasonCode:    "require_fresh_biometric",
			},
		}
		broker, _ := newReviewerTestBroker(t, reviewer, preGate, func(_ context.Context, _ *ApprovalPrompt) (bool, error) {
			ownerAsked.Add(1)
			return true, nil
		})
		registerTestTool(t, broker, tools.Definition{
			Name:             "calendar_create",
			Effectful:        true,
			RequiresApproval: true,
		}, nil)

		if _, err := broker.Execute(t.Context(), makeTestRequest("calendar_create", turn.OriginTerminal, false)); err != nil {
			t.Fatalf("Execute with pre-gate require_owner: %v", err)
		}
		if ownerAsked.Load() != 1 {
			t.Fatalf("ownerAsked = %d, want 1 when pre-gate pins L0", ownerAsked.Load())
		}
	})
}
