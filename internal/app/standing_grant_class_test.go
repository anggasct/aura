package app

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/toolbroker/ask"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestDurableApprovalBridgeStandingGrantOnlyForClassTrustedAndPersistsAskJSON(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	clock := durabletest.NewManualClock(time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC))
	store := durablesqlite.NewApprovalCardStore(db)
	hub := turn.NewSessionHub(turn.SessionHubOptions{
		RingSize:         16,
		RingTTL:          5 * time.Minute,
		SubscriberBuffer: 16,
		Clock:            clock.Now,
	})
	sub := hub.Subscribe(ctx, principal.OwnerID, "", 0)
	defer sub.Close()

	runKey := "turn:standing-test"
	if _, err := db.ExecContext(ctx, `
		INSERT INTO durable_run (key, handler, payload, state, created_at, updated_at)
		VALUES (?, 'turn', X'7B7D', 'running', ?, ?)`,
		runKey, clock.Now().Format(time.RFC3339Nano), clock.Now().Format(time.RFC3339Nano),
	); err != nil {
		t.Fatalf("seed durable_run: %v", err)
	}

	accessCfg := principal.Default()
	bridge := &durableApprovalBridge{
		store:      store,
		clock:      clock,
		hub:        hub,
		access:     &accessCfg,
		appEnabled: true,
	}

	ownerRes, err := bridge.OpenCard(ctx, &toolbroker.DurableApprovalOpenRequest{
		ApprovalID:     "appr-owner-1",
		RunKey:         runKey,
		SignalName:     "sig-owner",
		RequesterClass: principal.ClassOwner,
		AgentID:        "aura",
		Origin:         turn.OriginApp,
		OpenedAt:       clock.Now(),
		ExpiresAt:      clock.Now().Add(5 * time.Minute),
		Prompt: &toolbroker.ApprovalPrompt{
			ToolName:             "exec",
			ToolVersion:          "v1",
			SessionID:            "sess-owner",
			TurnID:               "turn-1",
			PrincipalID:          principal.OwnerID,
			Arguments:            `{"command":"ls"}`,
			ArgumentsDigest:      strings.Repeat("1", 64),
			StandingGrantAllowed: true,
			ScopedGrantKey:       "exec:ls",
			ScopedGrantLabel:     "ls in workspace",
			Ask: &ask.Card{
				Title:  "Run a command on this computer?",
				Detail: "command: ls",
				Every:  "stale standing text that must be cleared for owner",
			},
		},
	})
	if err != nil {
		t.Fatalf("OpenCard owner: %v", err)
	}
	ownerCard, found, err := store.GetCardByToken(ctx, ownerRes.TokenID)
	if err != nil || !found {
		t.Fatalf("GetCardByToken owner: found=%v err=%v", found, err)
	}
	if ownerCard.StandingAllowed {
		t.Fatal("owner card must never set StandingAllowed=true")
	}
	if ownerCard.ScopedGrantLabel != "ls in workspace" {
		t.Errorf("owner ScopedGrantLabel = %q, want %q", ownerCard.ScopedGrantLabel, "ls in workspace")
	}
	if !strings.Contains(ownerCard.AskJSON, "Run a command on this computer?") {
		t.Errorf("owner AskJSON = %q, want ask title", ownerCard.AskJSON)
	}
	if strings.Contains(ownerCard.AskJSON, "stale standing text") {
		t.Errorf("owner AskJSON leaked Every when standingAllowed=false: %q", ownerCard.AskJSON)
	}

	ownerNoScopeRes, err := bridge.OpenCard(ctx, &toolbroker.DurableApprovalOpenRequest{
		ApprovalID:     "appr-owner-noscope",
		RunKey:         runKey,
		SignalName:     "sig-owner-noscope",
		RequesterClass: principal.ClassOwner,
		AgentID:        "aura",
		Origin:         turn.OriginApp,
		OpenedAt:       clock.Now(),
		ExpiresAt:      clock.Now().Add(5 * time.Minute),
		Prompt: &toolbroker.ApprovalPrompt{
			ToolName:             "exec",
			ToolVersion:          "v1",
			SessionID:            "sess-owner",
			TurnID:               "turn-2",
			PrincipalID:          principal.OwnerID,
			Arguments:            `{"command":"pwd"}`,
			ArgumentsDigest:      strings.Repeat("2", 64),
			StandingGrantAllowed: true,
		},
	})
	if err != nil {
		t.Fatalf("OpenCard owner no scope: %v", err)
	}
	ownerNoScopeCard, found, err := store.GetCardByToken(ctx, ownerNoScopeRes.TokenID)
	if err != nil || !found {
		t.Fatalf("GetCardByToken owner no scope: found=%v err=%v", found, err)
	}
	if ownerNoScopeCard.StandingAllowed || ownerNoScopeCard.StandingTTL != 0 {
		t.Fatalf("owner card without scoped grant must not offer standing grant: allowed=%v ttl=%v", ownerNoScopeCard.StandingAllowed, ownerNoScopeCard.StandingTTL)
	}

	trustedRes, err := bridge.OpenCard(ctx, &toolbroker.DurableApprovalOpenRequest{
		ApprovalID:     "appr-trusted-1",
		RunKey:         runKey,
		SignalName:     "sig-trusted",
		RequesterClass: principal.ClassTrusted,
		AgentID:        "helper",
		Origin:         turn.OriginApp,
		OpenedAt:       clock.Now(),
		ExpiresAt:      clock.Now().Add(5 * time.Minute),
		Prompt: &toolbroker.ApprovalPrompt{
			ToolName:             "exec",
			ToolVersion:          "v1",
			SessionID:            "sess-trusted",
			TurnID:               "turn-3",
			PrincipalID:          "discord:42",
			Arguments:            `{"command":"ls"}`,
			ArgumentsDigest:      strings.Repeat("3", 64),
			StandingGrantAllowed: true,
			Ask: &ask.Card{
				Title:  "Run a command on this computer?",
				Detail: "command: ls",
				Every:  "Let discord:42 use exec with helper without asking for 7 days",
			},
		},
	})
	if err != nil {
		t.Fatalf("OpenCard trusted: %v", err)
	}
	trustedCard, found, err := store.GetCardByToken(ctx, trustedRes.TokenID)
	if err != nil || !found {
		t.Fatalf("GetCardByToken trusted: found=%v err=%v", found, err)
	}
	if !trustedCard.StandingAllowed || trustedCard.StandingTTL != 7*24*time.Hour {
		t.Fatalf("trusted card standing = (%v, %v), want (true, 168h)", trustedCard.StandingAllowed, trustedCard.StandingTTL)
	}

	var sawTrustedAsk bool
	var sawFallbackAsk bool
	deadline := time.After(10 * time.Second)
	for !sawTrustedAsk || !sawFallbackAsk {
		select {
		case frame, open := <-sub.Frames():
			if !open {
				t.Fatal("the subscription ended before both approval cards arrived")
			}
			if frame.Type == "approval.opened" {
				var payload struct {
					TokenID string          `json:"token_id"`
					Ask     json.RawMessage `json:"ask"`
				}
				if json.Unmarshal(frame.Payload, &payload) == nil {
					if payload.TokenID == trustedRes.TokenID && strings.Contains(string(payload.Ask), "Let discord:42 use exec with helper without asking for 7 days") {
						sawTrustedAsk = true
					}
					if payload.TokenID == ownerNoScopeRes.TokenID && strings.Contains(string(payload.Ask), "Run a command on this computer?") {
						sawFallbackAsk = true
					}
				}
			}
		case <-deadline:
			t.Fatalf("approval.opened with its ask payload: trusted card %v, fallback card %v", sawTrustedAsk, sawFallbackAsk)
		}
	}

	_ = durable.ApprovalKindTurn
}
