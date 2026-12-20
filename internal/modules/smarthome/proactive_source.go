package smarthome

import (
	"context"
	"fmt"
	"strings"
	"time"
)

const maxProactiveObservations = 16

type ProactiveObservation struct {
	Source     string         `json:"source"`
	ExternalID string         `json:"external_id"`
	Category   string         `json:"category"`
	StateKey   string         `json:"state_key,omitempty"`
	Priority   string         `json:"priority"`
	Title      string         `json:"title"`
	Summary    string         `json:"summary"`
	Attributes map[string]any `json:"attributes,omitempty"`
	OccurredAt time.Time      `json:"occurred_at"`
	Untrusted  bool           `json:"untrusted"`
}

func (s *Service) ProactiveObservations(ctx context.Context, _ time.Time) ([]ProactiveObservation, error) {
	if s == nil || s.store == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "smarthome service is not initialized")
	}
	now := s.now().UTC()
	out := make([]ProactiveObservation, 0, maxProactiveObservations)
	add := func(obs ProactiveObservation) {
		if len(out) >= maxProactiveObservations {
			return
		}
		obs.Source = "smart_home"
		obs.Untrusted = true
		if obs.OccurredAt.IsZero() {
			obs.OccurredAt = now
		}
		out = append(out, obs)
	}

	status := s.BridgeStatus()
	if !status.Online {
		add(ProactiveObservation{
			ExternalID: "bridge:offline",
			Category:   "bridge_health",
			StateKey:   "offline",
			Priority:   PriorityWarning,
			Title:      "Home Assistant offline",
			Summary:    "Smart home bridge is offline; live device states are unavailable.",
			Attributes: map[string]any{"online": false, "reason": status.Reason},
			OccurredAt: status.OfflineSince,
		})
		return out, nil
	}

	entities, err := s.store.ListEntities(ctx, &EntityListFilter{Limit: 200})
	if err != nil {
		return out, err
	}
	for i := range entities {
		ent := &entities[i]
		name := ent.FriendlyName
		if name == "" {
			name = ent.EntityID
		}
		switch {
		case ent.Domain == "lock" && strings.EqualFold(ent.LastState, "unlocked"):
			add(ProactiveObservation{
				ExternalID: "unlocked:" + ent.EntityID,
				Category:   "security",
				StateKey:   ent.LastState,
				Priority:   PriorityWarning,
				Title:      "Unlocked: " + name,
				Summary:    fmt.Sprintf("Lock %s is unlocked.", name),
				Attributes: map[string]any{"entity_id": ent.EntityID, "state": ent.LastState},
				OccurredAt: ent.LastChangedAt,
			})
		case ent.Domain == "cover" && IsHighHazard(ent.HazardClass) && strings.EqualFold(ent.LastState, "open"):
			add(ProactiveObservation{
				ExternalID: "open_cover:" + ent.EntityID,
				Category:   "security",
				StateKey:   ent.LastState,
				Priority:   PriorityWarning,
				Title:      "Open: " + name,
				Summary:    fmt.Sprintf("Entry cover %s is open.", name),
				Attributes: map[string]any{"entity_id": ent.EntityID, "state": ent.LastState},
				OccurredAt: ent.LastChangedAt,
			})
		case ent.Domain == "alarm_control_panel" && strings.EqualFold(ent.LastState, "triggered"):
			add(ProactiveObservation{
				ExternalID: "alarm:" + ent.EntityID,
				Category:   "security",
				StateKey:   ent.LastState,
				Priority:   PriorityUrgent,
				Title:      "Alarm triggered: " + name,
				Summary:    fmt.Sprintf("Alarm panel %s is triggered.", name),
				Attributes: map[string]any{"entity_id": ent.EntityID, "state": ent.LastState},
				OccurredAt: ent.LastChangedAt,
			})
		case ent.Domain == "sensor" && strings.EqualFold(ent.DeviceClass, "battery"):
			if lvl, ok := extractFloat(ent.LastState); ok && lvl < 15.0 {
				add(ProactiveObservation{
					ExternalID: "battery:" + ent.EntityID,
					Category:   "battery",
					StateKey:   ent.LastState,
					Priority:   PriorityInfo,
					Title:      "Low battery: " + name,
					Summary:    fmt.Sprintf("Sensor %s battery is at %.0f%%.", name, lvl),
					Attributes: map[string]any{"entity_id": ent.EntityID, "battery": lvl},
					OccurredAt: ent.LastChangedAt,
				})
			}
		case ent.Domain == "sensor" && strings.EqualFold(ent.DeviceClass, "energy"):
			add(ProactiveObservation{
				ExternalID: "energy:" + ent.EntityID,
				Category:   "energy",
				StateKey:   ent.LastState,
				Priority:   PriorityInfo,
				Title:      "Energy: " + name,
				Summary:    fmt.Sprintf("Energy sensor %s reports %s.", name, ent.LastState),
				Attributes: map[string]any{"entity_id": ent.EntityID, "state": ent.LastState},
				OccurredAt: ent.LastChangedAt,
			})
		}
	}
	return out, nil
}
