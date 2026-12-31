package smarthome

import (
	"context"
	"log/slog"
	"testing"
	"time"
)

type stoppedGate struct{}

func (stoppedGate) IsHalted(context.Context, string) (bool, error) { return true, nil }

func TestHomeRulesDuringAPause(t *testing.T) {
	t.Parallel()
	for name, keep := range map[string]bool{"kept by the owner": true, "not kept": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			store, exec, sessions := openTestSmartHomeWithEffects(t)
			now := time.Date(2027, 1, 4, 23, 30, 0, 0, time.UTC)
			bridge := newStubBridge(EntitySnapshot{EntityID: "light.hallway", Domain: "light", FriendlyName: "Hallway Light", State: "off"})
			svc, err := NewService(&ServiceDeps{
				Config: Default(), Store: store, Bridge: bridge, Effects: exec, Sessions: sessions,
				Notifier: &stubNotifier{}, OwnerDest: stubOwnerDest{alias: "owner"}, Escalator: &stubEscalator{},
				Logger: slog.New(slog.DiscardHandler), Now: func() time.Time { return now },
				HaltGate:             stoppedGate{},
				KeepRulesWhilePaused: func(context.Context) bool { return keep },
			})
			if err != nil {
				t.Fatalf("NewService: %v", err)
			}
			if _, _, _, err := svc.SyncDevices(t.Context()); err != nil {
				t.Fatalf("SyncDevices: %v", err)
			}
			if _, err := store.AllowEntity(t.Context(), "light.hallway", AccessModeControl, "", "owner", now); err != nil {
				t.Fatalf("AllowEntity: %v", err)
			}
			if _, err := store.UpsertRule(t.Context(), &RuleRecord{
				ID: "rule_light", OwnerID: "owner", Name: "Light on", Priority: 1,
				EntityFilter: RuleEntityFilter{EntityIDs: []string{"light.hallway"}},
				ActionKind:   ActionKindDirectActuate,
				ActionConfig: RuleActionConfig{TargetEntityID: "light.hallway", Domain: "light", Service: "turn_on"},
				Enabled:      true,
			}, now); err != nil {
				t.Fatalf("UpsertRule: %v", err)
			}
			outcome, _ := svc.HandleStateChange(t.Context(), &StateChangeEvent{
				EntityID:   "light.hallway",
				OldState:   &EntitySnapshot{EntityID: "light.hallway", State: "off"},
				NewState:   &EntitySnapshot{EntityID: "light.hallway", State: "on"},
				OccurredAt: now,
			})
			if acted := bridge.callCount.Load() == 1; acted != keep {
				t.Fatalf("outcome %s, actuated = %v, want %v", outcome, acted, keep)
			}
			if _, err := svc.DispatchUICommand(t.Context(), "light.hallway", "power", true, "k1", "owner"); err == nil {
				t.Fatal("a command from the app ran while Aura was stopped")
			}
		})
	}
}
