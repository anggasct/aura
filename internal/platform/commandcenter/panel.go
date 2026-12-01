package commandcenter

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/secret"
)

type PanelComponentKind string

const (
	ComponentHeader            PanelComponentKind = "header"
	ComponentChecklist         PanelComponentKind = "checklist"
	ComponentWorkerRoster      PanelComponentKind = "worker_roster"
	ComponentVerificationBadge PanelComponentKind = "verification_badge"
	ComponentActivityFeed      PanelComponentKind = "activity_feed"
	ComponentActionBar         PanelComponentKind = "action_bar"
)

const (
	PanelKindDashboard      = "command_center.dashboard"
	defaultFallbackMaxRunes = 2000
)

type PanelComponent struct {
	ID    string             `json:"id"`
	Kind  PanelComponentKind `json:"kind"`
	Props map[string]any     `json:"props"`
}

type PanelPayload struct {
	SchemaVersion int              `json:"schema_version"`
	Kind          string           `json:"kind"`
	RunID         string           `json:"run_id"`
	Components    []PanelComponent `json:"components"`
	TextFallback  string           `json:"text_fallback"`
}

func (k PanelComponentKind) Valid() bool {
	switch k {
	case ComponentHeader, ComponentChecklist, ComponentWorkerRoster, ComponentVerificationBadge, ComponentActivityFeed, ComponentActionBar:
		return true
	default:
		return false
	}
}

func ValidatePanel(panel *PanelPayload) error {
	if panel == nil {
		return errors.New("panel must not be nil")
	}
	if panel.SchemaVersion != PanelSchemaVersion {
		return fmt.Errorf("unsupported panel schema version %d", panel.SchemaVersion)
	}
	if panel.Kind != PanelKindDashboard {
		return fmt.Errorf("unsupported panel kind %q", panel.Kind)
	}
	if strings.TrimSpace(panel.RunID) == "" {
		return errors.New("panel run_id is required")
	}
	seenIDs := make(map[string]struct{}, len(panel.Components))
	for i := range panel.Components {
		c := &panel.Components[i]
		if strings.TrimSpace(c.ID) == "" {
			return fmt.Errorf("component %d missing id", i)
		}
		if _, dup := seenIDs[c.ID]; dup {
			return fmt.Errorf("duplicate component id %q", c.ID)
		}
		seenIDs[c.ID] = struct{}{}
		if !c.Kind.Valid() {
			return fmt.Errorf("unsupported component kind %q", c.Kind)
		}
	}
	return nil
}

func BuildPanel(snap *CommandCenterSnapshot, recentMessages []BoardMessage, vault *secret.Vault) *PanelPayload {
	if snap == nil {
		return nil
	}
	components := make([]PanelComponent, 0, 6)
	components = append(components, PanelComponent{
		ID:   "header",
		Kind: ComponentHeader,
		Props: map[string]any{
			"title":   secret.RedactSensitive(snap.Title, vault),
			"focus":   secret.RedactSensitive(snap.Focus, vault),
			"state":   string(snap.State),
			"tainted": snap.Tainted,
		},
	})

	steps := make([]map[string]any, 0, len(snap.Steps))
	for i := range snap.Steps {
		step := &snap.Steps[i]
		item := map[string]any{
			"position": step.Position,
			"title":    secret.RedactSensitive(step.Title, vault),
			"status":   string(step.Status),
		}
		if step.OwnerWorker != "" {
			item["owner_worker"] = step.OwnerWorker
		}
		steps = append(steps, item)
	}
	components = append(components, PanelComponent{
		ID:    "checklist",
		Kind:  ComponentChecklist,
		Props: map[string]any{"steps": steps},
	})

	workers := make([]map[string]any, 0, len(snap.Workers))
	for i := range snap.Workers {
		w := &snap.Workers[i]
		workers = append(workers, map[string]any{
			"name":        w.Name,
			"role":        string(w.Role),
			"state":       w.State,
			"tainted":     w.Tainted,
			"tokens_used": w.TokensUsed,
			"cost_micros": w.CostMicros,
		})
	}
	components = append(components, PanelComponent{
		ID:    "worker_roster",
		Kind:  ComponentWorkerRoster,
		Props: map[string]any{"workers": workers},
	})

	if snap.Verification != nil {
		components = append(components, PanelComponent{
			ID:   "verification_badge",
			Kind: ComponentVerificationBadge,
			Props: map[string]any{
				"round":         snap.Verification.Round,
				"status":        string(snap.Verification.Status),
				"summary":       secret.RedactSensitive(snap.Verification.Summary, vault),
				"finding_count": len(snap.Verification.Findings),
			},
		})
	}

	feed := make([]map[string]any, 0, len(recentMessages))
	for i := range recentMessages {
		m := &recentMessages[i]
		feed = append(feed, map[string]any{
			"seq":         m.Seq,
			"sender_role": m.SenderRole,
			"sender_name": m.SenderName,
			"body":        secret.RedactSensitive(m.Body, vault),
			"tainted":     m.Tainted,
		})
	}
	components = append(components, PanelComponent{
		ID:    "activity_feed",
		Kind:  ComponentActivityFeed,
		Props: map[string]any{"messages": feed, "total": snap.MessageCount},
	})

	actions := []string{}
	if !snap.State.IsTerminal() {
		actions = append(actions, "steer", "cancel")
	}
	actionProps := map[string]any{"actions": actions}
	if snap.PendingAction != nil {
		actionProps["pending_kind"] = snap.PendingAction.Kind
		actionProps["pending_action_id"] = snap.PendingAction.ActionID
		actionProps["pending_summary"] = secret.RedactSensitive(snap.PendingAction.Summary, vault)
	}
	components = append(components, PanelComponent{
		ID:    "action_bar",
		Kind:  ComponentActionBar,
		Props: actionProps,
	})

	return &PanelPayload{
		SchemaVersion: PanelSchemaVersion,
		Kind:          PanelKindDashboard,
		RunID:         snap.RunID,
		Components:    components,
		TextFallback:  RenderTextFallback(snap, defaultFallbackMaxRunes, vault),
	}
}

func RenderTextFallback(snap *CommandCenterSnapshot, maxRunes int, vault *secret.Vault) string {
	if snap == nil {
		return ""
	}
	var b strings.Builder
	title := secret.RedactSensitive(strings.TrimSpace(snap.Title), vault)
	if title == "" {
		title = snap.RunID
	}
	fmt.Fprintf(&b, "%s [%s]", title, snap.State)
	if focus := secret.RedactSensitive(strings.TrimSpace(snap.Focus), vault); focus != "" {
		fmt.Fprintf(&b, "\nFocus: %s", focus)
	}
	for i := range snap.Steps {
		step := &snap.Steps[i]
		fmt.Fprintf(&b, "\n%s %s", stepGlyph(step.Status), secret.RedactSensitive(step.Title, vault))
		if step.OwnerWorker != "" {
			fmt.Fprintf(&b, " (%s)", step.OwnerWorker)
		}
	}
	activeWorkers := 0
	for i := range snap.Workers {
		if snap.Workers[i].State == "running" || snap.Workers[i].State == "queued" {
			activeWorkers++
		}
	}
	if len(snap.Workers) > 0 {
		fmt.Fprintf(&b, "\nWorkers: %d active / %d total", activeWorkers, len(snap.Workers))
	}
	if snap.Verification != nil && snap.Verification.Status != VerdictPending {
		fmt.Fprintf(&b, "\nVerification: %s (round %d)", strings.ToUpper(string(snap.Verification.Status)), snap.Verification.Round)
	}
	if snap.PendingAction != nil {
		fmt.Fprintf(&b, "\nPending %s: %s", snap.PendingAction.Kind, secret.RedactSensitive(snap.PendingAction.Summary, vault))
	}
	return clampRunes(b.String(), maxRunes)
}

func stepGlyph(status StepStatus) string {
	switch status {
	case StepInProgress:
		return "⏳"
	case StepDone:
		return "✓"
	case StepFailed:
		return "✗"
	case StepSkipped:
		return "⊘"
	default:
		return "○"
	}
}

func clampRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	if maxRunes == 1 {
		return "…"
	}
	var b strings.Builder
	count := 0
	for _, r := range s {
		if count >= maxRunes-1 {
			break
		}
		b.WriteRune(r)
		count++
	}
	b.WriteRune('…')
	return b.String()
}
