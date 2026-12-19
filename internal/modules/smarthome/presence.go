package smarthome

import (
	"context"
	"strings"
	"sync"
	"time"
)

type PresenceTracker struct {
	mu           sync.RWMutex
	pushed       PresenceState
	store        *SQLiteStore
	bridge       HomeBridge
	syncHAEntity string
	now          func() time.Time
}

func NewPresenceTracker(store *SQLiteStore, bridge HomeBridge, syncHAEntity string, now func() time.Time) *PresenceTracker {
	if now == nil {
		now = time.Now
	}
	return &PresenceTracker{
		store:        store,
		bridge:       bridge,
		syncHAEntity: strings.TrimSpace(syncHAEntity),
		now:          now,
	}
}

func (p *PresenceTracker) UpdatePresence(ctx context.Context, update PresenceUpdate) error {
	if p == nil {
		return errorf(ErrorCodeUnavailable, "presence tracker is unavailable")
	}
	switch update.Status {
	case PresenceHome, PresenceAway, PresenceUnknown:
	default:
		return errorf(ErrorCodeInvalidArgument, "presence status must be home, away, or unknown")
	}
	updatedAt := update.UpdatedAt.UTC()
	if updatedAt.IsZero() {
		updatedAt = p.now().UTC()
	}
	source := strings.TrimSpace(update.Source)
	if source == "" {
		source = "external"
	}

	p.mu.Lock()
	p.pushed = PresenceState{
		Status:    update.Status,
		Source:    source,
		UpdatedAt: updatedAt,
	}
	p.mu.Unlock()

	if p.syncHAEntity != "" && p.store != nil && p.bridge != nil && update.Status != PresenceUnknown {
		ent, err := p.store.GetEntity(ctx, p.syncHAEntity)
		if err != nil {
			return err
		}
		if ent.Status != EntityStatusAllowed || ent.AccessMode != AccessModeControl || ent.HazardClass != HazardReversibleEnv {
			return errorf(ErrorCodeEntityNotAllowed, "sync_presence_to_ha_entity %q must be an allowed reversible_env control entity", p.syncHAEntity)
		}
		var call *ServiceCall
		switch ent.Domain {
		case "input_boolean":
			svc := "turn_off"
			if update.Status == PresenceHome {
				svc = "turn_on"
			}
			call = &ServiceCall{Domain: "input_boolean", Service: svc, EntityID: ent.EntityID}
		case "input_select":
			call = &ServiceCall{
				Domain:   "input_select",
				Service:  "select_option",
				EntityID: ent.EntityID,
				Data:     map[string]any{"option": string(update.Status)},
			}
		}
		if call != nil {
			if _, err := p.bridge.CallService(ctx, call); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *PresenceTracker) CurrentPresence(ctx context.Context) PresenceState {
	if p == nil {
		return PresenceState{Status: PresenceUnknown, Source: "none"}
	}
	p.mu.RLock()
	pushed := p.pushed
	p.mu.RUnlock()
	if pushed.Status != "" && pushed.Status != PresenceUnknown {
		return pushed
	}
	if p.store != nil {
		entities, err := p.store.ListEntities(ctx, &EntityListFilter{Limit: 200})
		if err == nil {
			anyTracker := false
			anyHome := false
			var latest time.Time
			for i := range entities {
				ent := &entities[i]
				if ent.Domain != "person" && ent.Domain != "device_tracker" {
					continue
				}
				anyTracker = true
				if ent.UpdatedAt.After(latest) {
					latest = ent.UpdatedAt
				}
				if strings.EqualFold(strings.TrimSpace(ent.LastState), "home") {
					anyHome = true
				}
			}
			if anyTracker {
				status := PresenceAway
				if anyHome {
					status = PresenceHome
				}
				return PresenceState{
					Status:    status,
					Source:    "home_assistant",
					UpdatedAt: latest,
				}
			}
		}
	}
	if pushed.Status != "" {
		return pushed
	}
	return PresenceState{Status: PresenceUnknown, Source: "none"}
}
