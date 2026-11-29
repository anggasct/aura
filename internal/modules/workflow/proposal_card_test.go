package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type scriptedOfferer struct {
	name   string
	serves bool
	err    error
	tried  *[]string
	cards  []ProposalCard
	decide func(ctx context.Context, approved bool) (ProposalDecision, error)
}

func (o *scriptedOfferer) OfferProposal(_ context.Context, card ProposalCard, decide func(ctx context.Context, approved bool) (ProposalDecision, error)) error {
	if o.tried != nil {
		*o.tried = append(*o.tried, o.name)
	}
	o.cards = append(o.cards, card)
	o.decide = decide
	return o.err
}

func (o *scriptedOfferer) ServesSession(string) bool {
	return o.serves
}

type recordedWarnings struct {
	mu      sync.Mutex
	records []slog.Record
}

func (r *recordedWarnings) Enabled(context.Context, slog.Level) bool { return true }

func (r *recordedWarnings) Handle(_ context.Context, record slog.Record) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.records = append(r.records, record)
	return nil
}

func (r *recordedWarnings) WithAttrs([]slog.Attr) slog.Handler { return r }

func (r *recordedWarnings) WithGroup(string) slog.Handler { return r }

func attrOf(record slog.Record, key string) (slog.Value, bool) {
	var found slog.Value
	var ok bool
	record.Attrs(func(attr slog.Attr) bool {
		if attr.Key == key {
			found, ok = attr.Value, true
			return false
		}
		return true
	})
	return found, ok
}

func TestProposalCardTriesTheServingChannelThenTheOthers(t *testing.T) {
	discordDown := errors.New("discord card unavailable")
	telegramDown := errors.New("telegram card unavailable")
	ambiguous := fmt.Errorf("card send outcome is unknown: %w", runtimechannelhost.ErrDeliveryAmbiguous)
	cases := []struct {
		name          string
		offerers      []scriptedOfferer
		wantTried     []string
		wantAmbiguous bool
		wantWarning   bool
		wantJoined    []string
	}{
		{
			name:      "the serving offerer delivers and is the only one tried",
			offerers:  []scriptedOfferer{{name: "discord"}, {name: "telegram", serves: true}},
			wantTried: []string{"telegram"},
		},
		{
			name:      "a serving offerer that is unavailable falls through in channel order",
			offerers:  []scriptedOfferer{{name: "discord"}, {name: "telegram", serves: true, err: telegramDown}, {name: "email"}},
			wantTried: []string{"telegram", "discord"},
		},
		{
			name:      "without a serving offerer the first success stops the search",
			offerers:  []scriptedOfferer{{name: "discord", err: discordDown}, {name: "telegram"}, {name: "email"}},
			wantTried: []string{"discord", "telegram"},
		},
		{
			name:          "an ambiguous send stops the search before the later offerers",
			offerers:      []scriptedOfferer{{name: "discord", serves: true, err: ambiguous}, {name: "telegram"}},
			wantTried:     []string{"discord"},
			wantAmbiguous: true,
			wantWarning:   true,
			wantJoined:    []string{"discord"},
		},
		{
			name:        "when every offerer fails one warning carries every error",
			offerers:    []scriptedOfferer{{name: "discord", err: discordDown}, {name: "telegram", serves: true, err: telegramDown}},
			wantTried:   []string{"telegram", "discord"},
			wantWarning: true,
			wantJoined:  []string{"telegram", "discord"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var tried []string
			errs := map[string]error{}
			offerers := make([]ProposalOfferer, len(tc.offerers))
			for i := range tc.offerers {
				tc.offerers[i].tried = &tried
				errs[tc.offerers[i].name] = tc.offerers[i].err
				offerers[i] = &tc.offerers[i]
			}
			warnings := &recordedWarnings{}
			controller := &Controller{cards: &proposalCards{offerers: offerers, logger: slog.New(warnings)}}
			controller.deliverProposalCard(t.Context(), &proposalOffer{sessionID: "ops/session", card: ProposalCard{ID: "prop_1", Plan: "Plan: x"}})
			if !slices.Equal(tried, tc.wantTried) {
				t.Fatalf("offerers tried = %v, want %v", tried, tc.wantTried)
			}
			if !tc.wantWarning {
				if len(warnings.records) != 0 {
					t.Fatalf("warnings = %d, want none after a delivered card", len(warnings.records))
				}
				return
			}
			if len(warnings.records) != 1 || warnings.records[0].Message != "proposal card unavailable" {
				t.Fatalf("warnings = %v, want one proposal card unavailable", warnings.records)
			}
			joined, _ := attrOf(warnings.records[0], "error")
			joinedErr, _ := joined.Any().(error)
			for _, name := range tc.wantJoined {
				if !errors.Is(joinedErr, errs[name]) {
					t.Errorf("logged error does not carry the %s failure", name)
				}
			}
			flag, _ := attrOf(warnings.records[0], "ambiguous")
			if flag.Bool() != tc.wantAmbiguous {
				t.Errorf("ambiguous = %v, want %v", flag.Bool(), tc.wantAmbiguous)
			}
		})
	}
}

func TestProposalCardQueueFullWarningCarriesTheAmbiguousAttribute(t *testing.T) {
	warnings := &recordedWarnings{}
	controller := &Controller{cards: &proposalCards{
		logger:   slog.New(warnings),
		requests: make(chan proposalOffer, 1),
	}}
	controller.cards.requests <- proposalOffer{}
	controller.offerProposal(t.Context(), "ops/session", ProposalCard{ID: "prop_1"})
	if len(warnings.records) != 1 || warnings.records[0].Message != "proposal card unavailable" {
		t.Fatalf("warnings = %v, want one proposal card unavailable", warnings.records)
	}
	flag, ok := attrOf(warnings.records[0], "ambiguous")
	if !ok || flag.Bool() {
		t.Fatalf("ambiguous = (%v, %v), want present and false", flag.Bool(), ok)
	}
}

func TestProposalDecisionIsStructured(t *testing.T) {
	tools := &stepCallTools{}
	interpreter, _, disk := driverTestSetup(t, tools, DriverConcurrent)
	registry, err := auraagent.Build([]auraagent.Persona{{
		ID:           "ops",
		Name:         "Ops",
		Description:  "ops",
		Instructions: "ops",
		Tools:        []string{"read_file"},
	}}, []string{"read_file"}, nil, []string{"primary"}, "en")
	if err != nil {
		t.Fatalf("agent.Build: %v", err)
	}
	deps := testValidationDeps()
	deps.Agents = registry
	if err := interpreter.LoadAll(t.Context(), nil, deps); err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	offerer := &scriptedOfferer{name: "telegram", serves: true}
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	controller, err := NewController(&ControllerDeps{
		Interpreter: interpreter,
		Runs:        disk,
		Registry:    registry,
		Offerers:    []ProposalOfferer{offerer},
		ShowCall:    func(tool string, args json.RawMessage) (string, error) { return tool + " " + string(args), nil },
		Logger:      slog.New(slog.DiscardHandler),
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}

	caller := &Caller{
		SessionID:      "ops/telegram:bot/chat:42",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "ops",
	}
	proposalSession(t, disk, caller.SessionID)
	rawSpec := json.RawMessage(`{"goal":"Read the note","steps":[{"id":"read","executor":{"kind":"tool","tool":"read_file","args":{"path":"a.txt"}},"timeout":60000000000}]}`)

	first, err := controller.Propose(t.Context(), caller, rawSpec)
	if err != nil {
		t.Fatalf("Propose(approve): %v", err)
	}
	offer := <-controller.cards.requests
	controller.deliverProposalCard(t.Context(), &offer)
	if len(offerer.cards) != 1 || offerer.cards[0].ID != first.ProposalID || offerer.cards[0].AgentID != "ops" {
		t.Fatalf("offered cards = %+v, want id %q and agent %q", offerer.cards, first.ProposalID, "ops")
	}
	approvedDecision, err := offerer.decide(t.Context(), true)
	if err != nil {
		t.Fatalf("decide(true): %v", err)
	}
	if !approvedDecision.Approved || approvedDecision.RunID == "" {
		t.Fatalf("decide(true) = %+v, want Approved=true and non-empty RunID", approvedDecision)
	}
	storedApproved, err := disk.Proposal(t.Context(), first.ProposalID, now)
	if err != nil || storedApproved.Status != ProposalApproved || storedApproved.RunID != approvedDecision.RunID {
		t.Fatalf("stored approved proposal = %+v, %v", storedApproved, err)
	}

	second, err := controller.Propose(t.Context(), caller, rawSpec)
	if err != nil {
		t.Fatalf("Propose(reject): %v", err)
	}
	offer = <-controller.cards.requests
	controller.deliverProposalCard(t.Context(), &offer)
	rejectedDecision, err := offerer.decide(t.Context(), false)
	if err != nil {
		t.Fatalf("decide(false): %v", err)
	}
	if rejectedDecision.Approved || rejectedDecision.RunID != "" {
		t.Fatalf("decide(false) = %+v, want Approved=false and empty RunID", rejectedDecision)
	}
	storedRejected, err := disk.Proposal(t.Context(), second.ProposalID, now)
	if err != nil || storedRejected.Status != ProposalRejected {
		t.Fatalf("stored rejected proposal = %+v, %v", storedRejected, err)
	}

	ops, err := NewOperations(&OperationDeps{
		Store:       disk,
		Interpreter: interpreter,
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	journal, err := effect.NewJournal(disk.db, effect.Options{Logger: slog.New(slog.DiscardHandler), Turns: turnstore.NewTurnStore(disk.db)})
	if err != nil {
		t.Fatalf("effect.NewJournal: %v", err)
	}
	effectsExec, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("effect.NewExecutor: %v", err)
	}
	lookup, err := toolbroker.New(&toolbroker.Options{Effects: effectsExec})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	toolProvider, err := NewToolProvider(controller)
	if err != nil {
		t.Fatalf("NewToolProvider: %v", err)
	}
	if err := lookup.RegisterProvider(toolProvider); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}
	opRegistry, err := operation.NewRegistry([]operation.Catalog{Catalog()}, ops.Bindings(), &operation.Deps{
		DB:      disk.db,
		Effects: effectsExec,
		Tools:   lookup,
		Logger:  slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("operation.NewRegistry: %v", err)
	}
	runCLI := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		cmds, err := operation.Commands([]operation.Catalog{Catalog()}, func(cmd *cobra.Command, _ *operation.Descriptor, run func(context.Context, operation.Invoker) error) error {
			return run(cmd.Context(), opRegistry)
		})
		if err != nil {
			t.Fatalf("operation.Commands: %v", err)
		}
		cmd := cmds[0]
		cmd.SetOut(&out)
		cmd.SetErr(&bytes.Buffer{})
		cmd.SetArgs(args)
		if err := cmd.ExecuteContext(t.Context()); err != nil {
			t.Fatalf("cli %v: %v", args, err)
		}
		return out.String()
	}

	third, err := controller.Propose(t.Context(), caller, rawSpec)
	if err != nil {
		t.Fatalf("Propose(cli approve): %v", err)
	}
	<-controller.cards.requests
	approveOut := runCLI("proposal", "approve", third.ProposalID)
	cliApproved, err := disk.Proposal(t.Context(), third.ProposalID, now)
	if err != nil {
		t.Fatalf("Proposal(cli approve): %v", err)
	}
	wantApproveOut := "approved: " + third.ProposalID + "\nrun_id: " + cliApproved.RunID + "\n"
	if approveOut != wantApproveOut {
		t.Fatalf("cli approve output = %q, want %q", approveOut, wantApproveOut)
	}

	fourth, err := controller.Propose(t.Context(), caller, rawSpec)
	if err != nil {
		t.Fatalf("Propose(cli reject): %v", err)
	}
	<-controller.cards.requests
	rejectOut := runCLI("proposal", "reject", fourth.ProposalID)
	if wantRejectOut := "rejected: " + fourth.ProposalID + "\n"; rejectOut != wantRejectOut {
		t.Fatalf("cli reject output = %q, want %q", rejectOut, wantRejectOut)
	}
	if !strings.HasPrefix(cliApproved.RunID, "run-") {
		t.Fatalf("cli approved run id = %q, want run- prefix", cliApproved.RunID)
	}
}
