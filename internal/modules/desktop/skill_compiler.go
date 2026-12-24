package desktop

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/secret"
)

const (
	astralWorkflowSchemaVersion = "astral.workflow.v1"
	maxAXLabelRunes             = 80
	maxSkillDescriptionRunes    = 256
	skillOriginDesktopSession   = "desktop_session"
)

var validSkillSlugRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,62}[a-z0-9])?$`)

type CompiledWorkflowStep struct {
	StepIndex              int    `json:"step_index"`
	AppID                  string `json:"app_id,omitempty"`
	Role                   string `json:"role,omitempty"`
	Name                   string `json:"name,omitempty"`
	ActionKind             string `json:"action_kind"`
	KeyCombo               string `json:"key_combo,omitempty"`
	ScrollDX               int    `json:"scroll_dx,omitempty"`
	ScrollDY               int    `json:"scroll_dy,omitempty"`
	ParamName              string `json:"param_name,omitempty"`
	VaultRef               string `json:"vault_ref,omitempty"`
	Tier3Grounded          bool   `json:"tier3_grounded,omitempty"`
	RequiresCommitApproval bool   `json:"requires_commit_approval"`
}

type AstralWorkflowManifest struct {
	Schema              string                 `json:"schema"`
	SkillName           string                 `json:"skill_name"`
	SourceSessionID     string                 `json:"source_session_id"`
	ParameterizedInputs []string               `json:"parameterized_inputs"`
	RequiresCommitSteps bool                   `json:"requires_commit_steps"`
	Steps               []CompiledWorkflowStep `json:"steps"`
}

func IsValidSkillSlug(slug string) bool {
	if !validSkillSlugRe.MatchString(slug) {
		return false
	}
	return !strings.Contains(slug, "--")
}

func sanitizeInlineText(raw string) string {
	if raw == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			b.WriteByte(' ')
			continue
		}
		b.WriteRune(r)
	}
	cleaned := b.String()
	replacer := strings.NewReplacer(
		"```", " ",
		"~~~", " ",
		"---", " ",
		"{{", " ",
		"}}", " ",
		"#", " ",
	)
	cleaned = replacer.Replace(cleaned)
	return strings.Join(strings.Fields(cleaned), " ")
}

func SanitizeAXLabel(raw string) string {
	cleaned := sanitizeInlineText(raw)
	if utf8.RuneCountInString(cleaned) > maxAXLabelRunes {
		runes := []rune(cleaned)
		cleaned = strings.TrimSpace(string(runes[:maxAXLabelRunes]))
	}
	return cleaned
}

func sanitizeVaultRef(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	ref, err := secret.ParseRef(trimmed)
	if err != nil {
		return ""
	}
	if _, ok := ref.VaultName(); !ok {
		return ""
	}
	return trimmed
}

func compiledSkillMatchesSlug(compiledID, skillName string) bool {
	if compiledID == skillName {
		return true
	}
	rest := compiledID
	if idx := strings.LastIndexByte(rest, '/'); idx >= 0 {
		rest = rest[idx+1:]
	}
	if idx := strings.IndexByte(rest, '@'); idx >= 0 {
		rest = rest[:idx]
	}
	return rest == skillName
}

func SanitizeParamName(label string, fallbackIdx int) string {
	cleaned := strings.ToLower(SanitizeAXLabel(label))
	var b strings.Builder
	lastUnderscore := false
	for _, r := range cleaned {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			lastUnderscore = false
		default:
			if b.Len() > 0 && !lastUnderscore {
				b.WriteByte('_')
				lastUnderscore = true
			}
		}
		if b.Len() >= 48 {
			break
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" || (out[0] >= '0' && out[0] <= '9') {
		return fmt.Sprintf("input_%d", fallbackIdx)
	}
	return out
}

func BuildStepLocator(actionKind string, req *ActionRequest, snap *AccessibilitySnapshot, tier3 bool, vaultRef string) StepLocator {
	loc := StepLocator{
		ActionKind:    strings.ToLower(strings.TrimSpace(actionKind)),
		Tier3Grounded: tier3,
	}
	if req != nil {
		loc.KeyCombo = SanitizeAXLabel(req.KeyCombo)
		loc.ScrollDX = req.ScrollDeltaX
		loc.ScrollDY = req.ScrollDeltaY
	}
	var matchedNode *A11yNode
	if snap != nil {
		if req != nil && strings.TrimSpace(req.NodeRefID) != "" {
			if n, ok := findA11yNode(snap.Nodes, req.NodeRefID); ok {
				cp := n
				matchedNode = &cp
			}
		}
		loc.AppID = SanitizeAXLabel(snap.FocusedAppID)
	}
	if matchedNode != nil {
		if matchedNode.AppID != "" {
			loc.AppID = SanitizeAXLabel(matchedNode.AppID)
		}
		loc.Role = SanitizeAXLabel(matchedNode.Role)
		loc.Name = SanitizeAXLabel(matchedNode.Name)
	}
	if loc.ActionKind == "type" {
		hintSource := loc.Name
		if hintSource == "" {
			hintSource = loc.Role
		}
		loc.InputParamHint = SanitizeParamName(hintSource, 1)
	}
	if validVault := sanitizeVaultRef(vaultRef); validVault != "" {
		loc.VaultRef = validVault
	}
	return loc
}

func marshalStepLocator(loc *StepLocator) string {
	if loc == nil {
		return "{}"
	}
	raw, err := json.Marshal(loc)
	if err != nil || len(raw) == 0 {
		return "{}"
	}
	return string(raw)
}

func parseAuditStepLocator(entry *ActionAuditEntry) StepLocator {
	if entry == nil {
		return StepLocator{}
	}
	var loc StepLocator
	if trimmed := strings.TrimSpace(entry.StepLocatorJSON); trimmed != "" && trimmed != "{}" {
		_ = json.Unmarshal([]byte(trimmed), &loc)
	}
	loc.ActionKind = strings.ToLower(SanitizeAXLabel(loc.ActionKind))
	if loc.ActionKind == "" {
		loc.ActionKind = strings.ToLower(SanitizeAXLabel(entry.ActionKind))
	}
	if loc.AppID == "" {
		loc.AppID = SanitizeAXLabel(entry.TargetAppID)
	} else {
		loc.AppID = SanitizeAXLabel(loc.AppID)
	}
	loc.Role = SanitizeAXLabel(loc.Role)
	loc.Name = SanitizeAXLabel(loc.Name)
	loc.KeyCombo = SanitizeAXLabel(loc.KeyCombo)
	loc.VaultRef = sanitizeVaultRef(loc.VaultRef)
	return loc
}

func buildCompiledWorkflow(skillName, sessionID string, entries []ActionAuditEntry) (manifest AstralWorkflowManifest, capabilities []string) {
	steps := make([]CompiledWorkflowStep, 0, len(entries))
	paramCounts := make(map[string]int)
	var params []string
	requiresCommit := false
	capsSet := map[string]struct{}{
		OpSessionStart: {},
		OpSessionStop:  {},
		OpInspect:      {},
	}
	hasNonCommit := false
	hasSecretStep := false

	for i := range entries {
		e := &entries[i]
		if e.Outcome != OutcomeSucceeded || e.CommitClass == CommitClassRead {
			continue
		}
		loc := parseAuditStepLocator(e)
		if loc.ActionKind == "" {
			continue
		}
		isCommit := e.CommitClass == CommitClassCommit || e.OperationID == OpCommit
		isSecret := e.CommitClass == CommitClassSecretInject || e.OperationID == OpTypeSecret || loc.VaultRef != ""
		if isCommit {
			requiresCommit = true
			capsSet[OpCommit] = struct{}{}
		}
		if isSecret {
			requiresCommit = true
			hasSecretStep = true
			capsSet[OpTypeSecret] = struct{}{}
		}
		if !isCommit && !isSecret {
			hasNonCommit = true
		}

		paramName := ""
		if loc.ActionKind == "type" && !isSecret {
			base := SanitizeParamName(loc.InputParamHint, len(steps)+1)
			if base == "" {
				base = SanitizeParamName(loc.Name, len(steps)+1)
			}
			paramCounts[base]++
			if paramCounts[base] == 1 {
				paramName = base
			} else {
				paramName = fmt.Sprintf("%s_%d", base, paramCounts[base])
			}
			params = append(params, paramName)
		}

		steps = append(steps, CompiledWorkflowStep{
			StepIndex:              len(steps) + 1,
			AppID:                  loc.AppID,
			Role:                   loc.Role,
			Name:                   loc.Name,
			ActionKind:             loc.ActionKind,
			KeyCombo:               loc.KeyCombo,
			ScrollDX:               loc.ScrollDX,
			ScrollDY:               loc.ScrollDY,
			ParamName:              paramName,
			VaultRef:               loc.VaultRef,
			Tier3Grounded:          loc.Tier3Grounded,
			RequiresCommitApproval: isCommit || isSecret,
		})
	}
	if hasNonCommit {
		capsSet[OpActBatch] = struct{}{}
		capsSet[OpNavigate] = struct{}{}
	}
	if hasSecretStep {
		capsSet[OpTypeSecret] = struct{}{}
	}
	if params == nil {
		params = []string{}
	}
	caps := make([]string, 0, len(capsSet))
	for c := range capsSet {
		caps = append(caps, c)
	}
	slices.Sort(caps)

	return AstralWorkflowManifest{
		Schema:              astralWorkflowSchemaVersion,
		SkillName:           skillName,
		SourceSessionID:     sessionID,
		ParameterizedInputs: params,
		RequiresCommitSteps: requiresCommit,
		Steps:               steps,
	}, caps
}

func renderCompiledSkillInstructions(manifest *AstralWorkflowManifest, description string) string {
	var b strings.Builder
	b.WriteString("Replay the audited desktop workflow defined in references/workflow.json.\n\n")
	if trimmed := sanitizeInlineText(description); trimmed != "" {
		b.WriteString("Goal: ")
		b.WriteString(trimmed)
		b.WriteString("\n\n")
	}
	if len(manifest.ParameterizedInputs) > 0 {
		b.WriteString("Required owner-supplied inputs before replay:\n")
		for _, p := range manifest.ParameterizedInputs {
			b.WriteString("- ")
			b.WriteString(p)
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
	b.WriteString("Execution rules:\n")
	b.WriteString("1. Load references/workflow.json and inspect the live accessibility tree before acting.\n")
	b.WriteString("2. Group contiguous non-commit steps into desktop.act-batch (max 5 steps per batch), re-resolving each app_id, role, and name against live accessibility nodes; if UI labels drifted, fall back to live grounding.\n")
	b.WriteString("3. Never bypass owner approval on steps with requires_commit_approval=true: execute commit steps via desktop.commit and vault credentials via desktop.type-secret.\n\n")
	b.WriteString("Steps summary:\n")
	for i := range manifest.Steps {
		s := &manifest.Steps[i]
		fmt.Fprintf(&b, "%d. %s", s.StepIndex, s.ActionKind)
		if s.AppID != "" {
			fmt.Fprintf(&b, " in %s", s.AppID)
		}
		if s.Role != "" || s.Name != "" {
			fmt.Fprintf(&b, " [%s %s]", s.Role, s.Name)
		}
		if s.ParamName != "" {
			fmt.Fprintf(&b, " using parameter %s", s.ParamName)
		}
		if s.VaultRef != "" {
			fmt.Fprintf(&b, " using %s", s.VaultRef)
		}
		if s.RequiresCommitApproval {
			b.WriteString(" (requires fresh owner approval)")
		}
		b.WriteString("\n")
	}
	return b.String()
}

func (s *Service) CompileSkill(ctx context.Context, in *CompileSkillInput) (CompileSkillResult, error) {
	if s == nil || s.store == nil {
		return CompileSkillResult{}, Errorf(ErrorCodeCapabilityUnavailable, "desktop service unavailable")
	}
	if in == nil || strings.TrimSpace(in.SessionID) == "" {
		return CompileSkillResult{}, Errorf(ErrorCodeInvalidArgument, "session_id is required")
	}
	skillName := strings.TrimSpace(in.SkillName)
	if !IsValidSkillSlug(skillName) {
		return CompileSkillResult{}, Errorf(ErrorCodeInvalidArgument, "skill_name must be a valid lowercase slug without consecutive hyphens")
	}
	description := sanitizeInlineText(in.Description)
	if description == "" {
		description = "Compiled desktop workflow " + skillName
	}
	if utf8.RuneCountInString(description) > maxSkillDescriptionRunes {
		return CompileSkillResult{}, Errorf(ErrorCodeInvalidArgument, "description exceeds %d characters", maxSkillDescriptionRunes)
	}

	rec, found, err := s.store.GetSession(ctx, in.SessionID)
	if err != nil {
		return CompileSkillResult{}, err
	}
	if !found {
		return CompileSkillResult{}, Errorf(ErrorCodeSessionNotFound, "desktop session not found")
	}
	ownerID := strings.TrimSpace(in.OwnerID)
	if ownerID == "" || rec.OwnerID != ownerID {
		return CompileSkillResult{}, Errorf(ErrorCodePolicyDenied, "desktop session belongs to a different owner")
	}
	if rec.State != StateCompleted {
		return CompileSkillResult{}, Errorf(ErrorCodeSessionNotCompleted, "desktop session must be completed before compiling into a skill (current state: %s)", rec.State)
	}

	entries, err := s.store.ListAudit(ctx, rec.ID, maxAuditListLimit)
	if err != nil {
		return CompileSkillResult{}, err
	}
	manifest, caps := buildCompiledWorkflow(skillName, rec.ID, entries)
	if len(manifest.Steps) == 0 {
		return CompileSkillResult{}, Errorf(ErrorCodeSessionNotCompleted, "desktop session has no succeeded steps to compile")
	}

	if rec.CompiledSkillID != "" && !in.ForceNew {
		if compiledSkillMatchesSlug(rec.CompiledSkillID, skillName) {
			return CompileSkillResult{
				SkillID:             rec.CompiledSkillID,
				QuarantineStatus:    "quarantined",
				StepCount:           len(manifest.Steps),
				ParameterizedInputs: manifest.ParameterizedInputs,
				RequiresCommitSteps: manifest.RequiresCommitSteps,
				AlreadyCompiled:     true,
			}, nil
		}
		return CompileSkillResult{}, Errorf(ErrorCodeAlreadyCompiled, "desktop session was already compiled as skill %q", rec.CompiledSkillID)
	}

	if s.skillStager == nil {
		return CompileSkillResult{}, Errorf(ErrorCodeCapabilityUnavailable, "skill compiler staging port is unavailable")
	}

	workflowJSON, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return CompileSkillResult{}, Wrapf(ErrorCodeInvalidArgument, err, "marshal compiled workflow manifest")
	}
	instructions := renderCompiledSkillInstructions(&manifest, description)

	var screen secret.Screen
	if s.secretSource != nil {
		snap, sErr := s.secretSource.Snapshot(ctx)
		if sErr != nil {
			return CompileSkillResult{}, Wrapf(ErrorCodeBackendFailed, sErr, "load secret screen")
		}
		screen = snap
	}
	if _, matched := secret.MatchSensitive(instructions, screen); matched {
		return CompileSkillResult{}, Errorf(ErrorCodeSecretInPlaintext, "compiled skill instructions matched a screened secret")
	}
	if _, matched := secret.MatchSensitive(string(workflowJSON), screen); matched {
		return CompileSkillResult{}, Errorf(ErrorCodeSecretInPlaintext, "compiled workflow manifest matched a screened secret")
	}

	staged, err := s.skillStager.StageDesktopSkillDraft(ctx, &SkillDraftInput{
		Name:                  skillName,
		Description:           description,
		Instructions:          instructions,
		RequestedCapabilities: caps,
		References: []SkillDraftFile{
			{
				Path:    "references/workflow.json",
				Content: string(workflowJSON),
			},
		},
		AuthoredTaintSource: skillOriginDesktopSession,
	})
	if err != nil {
		return CompileSkillResult{}, err
	}
	stagedID := strings.TrimSpace(staged.SkillID)
	if stagedID == "" {
		stagedID = skillName
	}
	if err := s.store.UpdateSessionCompiledSkillID(ctx, rec.ID, stagedID, s.now().UTC()); err != nil {
		return CompileSkillResult{}, err
	}
	return CompileSkillResult{
		SkillID:             stagedID,
		QuarantineStatus:    "quarantined",
		StepCount:           len(manifest.Steps),
		ParameterizedInputs: manifest.ParameterizedInputs,
		RequiresCommitSteps: manifest.RequiresCommitSteps,
		AlreadyCompiled:     false,
	}, nil
}
