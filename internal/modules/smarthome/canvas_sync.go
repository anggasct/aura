package smarthome

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const HomeCanvasPanelID = "pnl_smarthome_status"

type CanvasMetric struct {
	Label string `json:"label"`
	Value string `json:"value"`
	Tone  string `json:"tone,omitempty"`
}

type CanvasTableRow struct {
	EntityID string `json:"entity_id"`
	Name     string `json:"name"`
	Area     string `json:"area"`
	State    string `json:"state"`
}

type CanvasPanelSnapshot struct {
	PanelID     string           `json:"panel_id"`
	Kind        string           `json:"kind"`
	Scope       string           `json:"scope"`
	Title       string           `json:"title"`
	Subtitle    string           `json:"subtitle"`
	Status      string           `json:"status"`
	Online      bool             `json:"online"`
	CalloutText string           `json:"callout_text,omitempty"`
	CalloutTone string           `json:"callout_tone,omitempty"`
	Metrics     []CanvasMetric   `json:"metrics"`
	Devices     []CanvasTableRow `json:"devices"`
	UpdatedAt   time.Time        `json:"updated_at"`
}

type CanvasPresenter interface {
	PresentHomePanel(ctx context.Context, snapshot *CanvasPanelSnapshot) error
}

func (s *Service) RefreshCanvas(ctx context.Context, force bool) error {
	if s == nil {
		return errorf(ErrorCodeInvalidArgument, "smarthome service is not initialized")
	}
	if s.canvas == nil || !s.cfg.CanvasPanelEnabled {
		return nil
	}
	now := s.now().UTC()
	minInterval := time.Duration(s.cfg.CanvasRefreshMinInterval)
	if minInterval <= 0 {
		minInterval = 5 * time.Second
	}

	s.canvasMu.Lock()
	if !force && !s.lastCanvasSync.IsZero() && now.Sub(s.lastCanvasSync) < minInterval {
		s.canvasMu.Unlock()
		return nil
	}
	s.lastCanvasSync = now
	s.canvasMu.Unlock()

	snap, err := s.BuildCanvasSnapshot(ctx)
	if err != nil {
		return err
	}
	return s.canvas.PresentHomePanel(ctx, &snap)
}

func (s *Service) BuildCanvasSnapshot(ctx context.Context) (CanvasPanelSnapshot, error) {
	now := s.now().UTC()
	bridgeStatus := s.BridgeStatus()
	presence := s.CurrentPresence(ctx)
	entities, err := s.store.ListEntities(ctx, &EntityListFilter{Limit: 200})
	if err != nil {
		return CanvasPanelSnapshot{}, err
	}

	securityStatus := "Secure"
	securityTone := "ok"
	climateValue := "—"
	openDoors := 0
	energyValue := "—"
	rows := make([]CanvasTableRow, 0, min(len(entities), 12))

	for i := range entities {
		ent := &entities[i]
		switch {
		case ent.Domain == "alarm_control_panel" && strings.EqualFold(ent.LastState, "triggered"):
			securityStatus = "Alarm Triggered"
			securityTone = "danger"
		case ent.Domain == "lock" && strings.EqualFold(ent.LastState, "unlocked") && securityTone != "danger":
			securityStatus = "Unlocked"
			securityTone = "warn"
		case ent.Domain == "cover" && IsHighHazard(ent.HazardClass) && strings.EqualFold(ent.LastState, "open"):
			openDoors++
		case ent.Domain == "binary_sensor" && (ent.DeviceClass == "door" || ent.DeviceClass == "window" || ent.DeviceClass == "garage_door") && strings.EqualFold(ent.LastState, "on"):
			openDoors++
		case ent.Domain == "climate" && climateValue == "—":
			if temp, ok := ent.LastAttributes["current_temperature"]; ok {
				climateValue = fmt.Sprintf("%v°C", temp)
			} else if ent.LastState != "" {
				climateValue = ent.LastState
			}
		case ent.Domain == "sensor" && ent.DeviceClass == "energy" && energyValue == "—":
			if unit, ok := ent.LastAttributes["unit_of_measurement"].(string); ok && unit != "" {
				energyValue = ent.LastState + " " + unit
			} else {
				energyValue = ent.LastState
			}
		}

		if len(rows) < 12 {
			rows = append(rows, CanvasTableRow{
				EntityID: ent.EntityID,
				Name:     SanitizeUntrustedText(ent.FriendlyName, 64),
				Area:     SanitizeUntrustedText(ent.AreaName, 48),
				State:    SanitizeUntrustedText(ent.LastState, 32),
			})
		}
	}

	panelStatus := "active"
	calloutText := ""
	calloutTone := ""
	if !bridgeStatus.Online {
		panelStatus = "warning"
		calloutText = "Home Assistant bridge is offline. States shown may be stale."
		calloutTone = "warn"
	} else if securityTone == "danger" {
		panelStatus = "error"
		calloutText = "Security alert active in Home Assistant."
		calloutTone = "danger"
	}

	doorsTone := "ok"
	if openDoors > 0 {
		doorsTone = "warn"
	}

	return CanvasPanelSnapshot{
		PanelID:     HomeCanvasPanelID,
		Kind:        "dashboard",
		Scope:       "global",
		Title:       "Home",
		Subtitle:    fmt.Sprintf("Presence: %s", presence.Status),
		Status:      panelStatus,
		Online:      bridgeStatus.Online,
		CalloutText: calloutText,
		CalloutTone: calloutTone,
		Metrics: []CanvasMetric{
			{Label: "Security", Value: securityStatus, Tone: securityTone},
			{Label: "Climate", Value: climateValue, Tone: "neutral"},
			{Label: "Open Doors", Value: strconv.Itoa(openDoors), Tone: doorsTone},
			{Label: "Energy", Value: energyValue, Tone: "neutral"},
		},
		Devices:   rows,
		UpdatedAt: now,
	}, nil
}
