package app

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/goals"
	"github.com/anggasct/aura/internal/modules/inbox"
	"github.com/anggasct/aura/internal/modules/selfimprove"
	"github.com/anggasct/aura/internal/modules/workflow"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/principal"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

// Each step writes the way its real writer does, without telling the Inbox.
func TestAppInboxAnnouncesChangesNoWriterReports(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "inbox_announce.db")
	sqlitetest.Seed(t, dbPath, Schemas()...)
	db, err := dbsqlite.Open(ctx, dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	base := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	var elapsed atomic.Int64
	clock := func() time.Time { return base.Add(time.Duration(elapsed.Load())) }
	pass := func(d time.Duration) { elapsed.Add(int64(d)) }

	sessions := turnstore.NewSessionService(db)
	turns := turnstore.NewTurnStore(db)
	session := &turn.Session{ID: "sess-announce", OwnerID: principal.OwnerID, AgentID: "main", Origin: "app", Title: "Announce"}
	if err := sessions.Create(ctx, session); err != nil {
		t.Fatalf("create session: %v", err)
	}
	updates, err := inbox.NewUpdateStore(db, clock)
	if err != nil {
		t.Fatalf("update store: %v", err)
	}
	pairings, err := principal.NewPairingStore(db, turns)
	if err != nil {
		t.Fatalf("pairing store: %v", err)
	}
	workflows, err := workflow.NewStore(db, turns)
	if err != nil {
		t.Fatalf("workflow store: %v", err)
	}
	goalStore, err := goals.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("goals store: %v", err)
	}
	improvements, err := selfimprove.NewSQLiteStore(db, nil, clock)
	if err != nil {
		t.Fatalf("selfimprove store: %v", err)
	}
	journal, err := effect.NewJournal(db, effect.Options{Turns: turns, Clock: inboxClockAdapter{fn: clock}})
	if err != nil {
		t.Fatalf("effect journal: %v", err)
	}

	svc, _, cleanup, err := buildAppInbox(&inboxWiringDeps{
		db:            db,
		updateStore:   updates,
		clock:         clock,
		watchInterval: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("buildAppInbox: %v", err)
	}
	t.Cleanup(cleanup)

	announced := make(chan struct{}, 1)
	t.Cleanup(svc.Subscribe(func(ownerID string) {
		if ownerID != principal.OwnerID {
			return
		}
		select {
		case announced <- struct{}{}:
		default:
		}
	}))
	drain := func() {
		select {
		case <-announced:
		default:
		}
	}
	expectAnnouncement := func(what string, change func() error) {
		t.Helper()
		drain()
		if err := change(); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		select {
		case <-announced:
		case <-time.After(3 * time.Second):
			t.Errorf("no inbox.changed after %s", what)
		}
		time.Sleep(100 * time.Millisecond)
		drain()
		select {
		case <-announced:
			t.Fatalf("inbox.changed kept firing with nothing new after %s", what)
		case <-time.After(100 * time.Millisecond):
		}
	}

	digest := strings.Repeat("a", 64)

	expectAnnouncement("a guest asks to pair", func() error {
		_, err := pairings.Issue(ctx, &principal.PairingIssue{
			CodeSHA256:    strings.Repeat("b", 64),
			PrincipalID:   "guest-discord-7",
			Account:       "discord:sam",
			Now:           clock(),
			TTL:           time.Hour,
			Cooldown:      time.Second,
			MaxPerAccount: 5,
		})
		return err
	})
	expectAnnouncement("the pairing request expires", func() error {
		pass(2 * time.Hour)
		return nil
	})

	expectAnnouncement("a routine is proposed", func() error {
		return workflows.CreateProposal(ctx, &workflow.Proposal{
			ID:          "wf-prop-announce",
			SessionID:   session.ID,
			AgentID:     "main",
			PrincipalID: principal.OwnerID,
			Spec:        &workflow.Spec{ID: "wf-announce", Name: "Daily triage", Goal: "Summarize emails", Version: 1, Source: workflow.SourceGenerated, Steps: []workflow.StepSpec{{ID: "s1", Executor: workflow.ExecutorSpec{Kind: workflow.KindAgent, Prompt: "go"}}}},
			PlanText:    "Run every morning",
			Digest:      digest,
			Status:      workflow.ProposalProposed,
			CreatedAt:   clock(),
		})
	})
	expectAnnouncement("the routine proposal is declined", func() error {
		return workflows.DecideProposal(ctx, "wf-prop-announce", workflow.ProposalRejected, "", clock())
	})

	expectAnnouncement("a goal plan waits for review", func() error {
		return goalStore.CreateGoal(ctx, &goals.Goal{
			ID:              "goal-announce",
			OwnerID:         principal.OwnerID,
			AgentID:         "main",
			Title:           "Ship report",
			Intent:          "Compile slides",
			BudgetMicros:    1_000_000,
			Status:          goals.StatusPendingApproval,
			OriginSessionID: session.ID,
			CreatedAt:       clock(),
			UpdatedAt:       clock(),
		})
	})

	expectAnnouncement("an improvement is suggested", func() error {
		_, err := improvements.CreateProposal(ctx, &selfimprove.Proposal{
			ID:                    "si-announce",
			Kind:                  selfimprove.KindSkillCreate,
			Zone:                  selfimprove.ZoneSkills,
			Status:                selfimprove.StatusAwaitingApproval,
			Origin:                selfimprove.OriginScheduled,
			TargetKey:             "skill:git-helper",
			IdeaFingerprint:       digest,
			Title:                 "Add git helper skill",
			Rationale:             "Repeated git queries",
			ArtifactJSON:          json.RawMessage(`{"name":"git-helper"}`),
			ArtifactDigest:        digest,
			RequiresOwnerApproval: true,
			CreatedAt:             clock(),
			UpdatedAt:             clock(),
		}, principal.OwnerID, "app", "proposed")
		return err
	})

	intent, err := journal.Prepare(ctx, &effect.PrepareRequest{
		SessionID:      session.ID,
		TurnID:         "turn-announce",
		EventSequence:  1,
		ToolCallID:     "tc-announce",
		IdempotencyKey: "idem-announce",
		Provider:       "github",
		Operation:      "issue.create",
		Classification: effect.ClassificationEffectful,
		Request:        json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("prepare effect: %v", err)
	}
	started, err := journal.Start(ctx, intent.ID)
	if err != nil {
		t.Fatalf("start effect: %v", err)
	}
	if _, err := journal.MarkUnknown(ctx, started.ID, started.LeaseToken); err != nil {
		t.Fatalf("mark effect unknown: %v", err)
	}
	expectAnnouncement("an action stays unconfirmed long enough to ask about it", func() error {
		pass(inbox.UnsureStuckAfter + time.Minute)
		return nil
	})
	expectAnnouncement("the unconfirmed action is settled from another surface", func() error {
		_, err := journal.ResolveByOperator(context.WithoutCancel(ctx), &effect.OperatorResolutionRequest{
			IntentID:  intent.ID,
			Succeeded: true,
			OwnerID:   principal.OwnerID,
			Reason:    "owner checked",
		})
		return err
	})

	grants := principal.NewStandingGrantStore(db)
	var grant principal.StandingGrant
	expectAnnouncement("a standing permission is given", func() error {
		var err error
		grant, err = grants.Grant(ctx, &principal.StandingGrant{
			PrincipalID: principal.OwnerID,
			AgentID:     "main",
			ToolName:    "files.write",
			GrantedBy:   principal.OwnerID,
			GrantedAt:   clock(),
			ExpiresAt:   clock().Add(24 * time.Hour),
		})
		return err
	})
	expectAnnouncement("the standing permission is revoked from the terminal", func() error {
		_, err := grants.Revoke(ctx, grant.ID, clock())
		return err
	})

	limits := &appConstitutionLimitsNotifier{inboxUpdates: updates, now: clock}
	expectAnnouncement("a spending limit notice is written", func() error {
		return limits.dispatch(ctx, principal.OwnerID, "limits:announce", "daily", "Daily limit reached", "Aura paused paid work.", false, "reached")
	})
	expectAnnouncement("the notice is read on another device", func() error {
		_, err := updates.MarkSeenBefore(ctx, principal.OwnerID, clock().Add(time.Minute), clock())
		return err
	})
}
