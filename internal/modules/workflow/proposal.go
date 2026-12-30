package workflow

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/tools"
)

const (
	ProposalProposed = "proposed"
	ProposalApproved = "approved"
	ProposalRejected = "rejected"
	ProposalExpired  = "expired"

	ProposalTTL = 7 * 24 * time.Hour
)

type Proposal struct {
	ID          string
	SessionID   string
	AgentID     string
	PrincipalID string
	Reply       ReplyTarget
	Tainted     bool
	Spec        *Spec
	PlanText    string
	Digest      string
	Status      string
	DecidedAt   time.Time
	RunID       string
	CreatedAt   time.Time
}

func NewProposalID() string {
	return "prop-" + strings.ToLower(rand.Text())
}

func NormalizeProposal(spec *Spec, proposalID string) *Spec {
	normalized := *spec
	normalized.ID = "gen_" + proposalID
	normalized.Name = ""
	normalized.Version = 1
	normalized.Source = SourceGenerated
	normalized.Steps = slices.Clone(spec.Steps)
	return &normalized
}

func Digest(spec *Spec) (string, error) {
	encoded, err := specJSON(spec)
	if err != nil {
		return "", err
	}
	return sha256Hex(encoded), nil
}

const emailSendToolName = "email_send"

type emailSendArgs struct {
	Account string `json:"account"`
	To      string `json:"to"`
}

func checkEmailStepAccess(stepID string, rawArgs json.RawMessage, agentID string, class principal.Class, lookup EmailAccountLookup) error {
	if class == principal.ClassPublic {
		return codedError(ErrorCodeNotPermitted, fmt.Sprintf("step %q uses %s, which is not permitted for public runs", stepID, emailSendToolName))
	}
	var args emailSendArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil || strings.TrimSpace(args.Account) == "" {
		return codedError(ErrorCodeExecutorInvalid, fmt.Sprintf("step %q requires an explicit email account", stepID))
	}
	if lookup == nil {
		return codedError(ErrorCodeCapabilityUnavailable, fmt.Sprintf("step %q references email account %q, but no email accounts are available", stepID, args.Account))
	}
	info, ok := lookup(args.Account)
	if !ok {
		return codedError(ErrorCodeCapabilityUnavailable, fmt.Sprintf("step %q references email account %q, which is not configured", stepID, args.Account))
	}
	if class == principal.ClassTrusted && info.Persona != agentID {
		return codedError(ErrorCodeNotPermitted, fmt.Sprintf("step %q uses email account %q, which belongs to another persona", stepID, args.Account))
	}
	if strings.EqualFold(strings.TrimSpace(args.To), strings.TrimSpace(info.Address)) {
		return codedError(ErrorCodeExecutorInvalid, fmt.Sprintf("step %q cannot send email to the sending account's own address", stepID))
	}
	return nil
}

func CheckCeiling(spec *Spec, agentID string, class principal.Class, deps *ValidationDeps) error {
	for index := range spec.Steps {
		step := &spec.Steps[index]
		if step.Executor.Kind == KindTool && step.Executor.ToolID != nil {
			toolID := *step.Executor.ToolID
			if toolID == emailSendToolName && class == principal.ClassPublic {
				return codedError(ErrorCodeNotPermitted, fmt.Sprintf("step %q uses %s, which is not permitted for public runs", step.ID, emailSendToolName))
			}
			if err := checkStepTool(step, agentID, class, toolID, deps); err != nil {
				return err
			}
			if toolID == emailSendToolName {
				if err := checkEmailStepAccess(step.ID, step.Executor.ToolArgs, agentID, class, deps.EmailAccount); err != nil {
					return err
				}
			}
		}
		if step.Executor.Kind == KindAgent {
			if err := checkAgentStepCeiling(step, agentID, class, deps); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkAgentStepCeiling(step *StepSpec, runAgentID string, class principal.Class, deps *ValidationDeps) error {
	stepAgentID := deref(step.Executor.AgentID)
	if err := checkPersona(deps, stepAgentID, class); err != nil {
		return err
	}
	for _, toolID := range step.Executor.Tools {
		if err := checkStepTool(step, runAgentID, class, toolID, deps); err != nil {
			return err
		}
		if err := checkStepTool(step, stepAgentID, class, toolID, deps); err != nil {
			return err
		}
	}
	return nil
}

func checkStepTool(step *StepSpec, agentID string, class principal.Class, toolID string, deps *ValidationDeps) error {
	if deps.StepAllowed == nil {
		return codedError(ErrorCodeCapabilityExceeded, fmt.Sprintf("step %q cannot be checked: no tool ceiling is configured", step.ID))
	}
	allowed, known := deps.StepAllowed(agentID, class, toolID)
	if !known {
		return codedError(ErrorCodePersonaMissing, fmt.Sprintf("persona %q is not configured", agentID))
	}
	if !allowed {
		return codedError(ErrorCodeCapabilityExceeded, fmt.Sprintf("step %q uses tool %q, which persona %q does not allow for %s runs", step.ID, toolID, agentID, class))
	}
	return nil
}

type ToolCallText func(toolID string, args json.RawMessage) (string, error)

func RenderPlan(spec *Spec, graph *Graph, show ToolCallText) (string, error) {
	lines := make([]string, 0, 1+len(graph.Order))
	lines = append(lines, "Plan: "+tools.EscapeDisplayText(spec.Goal))
	for index, stepID := range graph.Order {
		step := graph.ByStep[stepID]
		line := fmt.Sprintf("%d. %s — ", index+1, tools.EscapeDisplayText(step.ID))
		var call string
		var detail []string
		switch step.Executor.Kind {
		case KindTool:
			line += "run tool " + tools.EscapeDisplayText(deref(step.Executor.ToolID))
			text, err := showToolCall(step, show)
			if err != nil {
				return "", err
			}
			call = text
		case KindAgent:
			line += "ask agent " + tools.EscapeDisplayText(deref(step.Executor.AgentID))
			detail = agentPlanLines(step)
		case KindWait:
			line += "wait for " + tools.EscapeDisplayText(deref(step.Executor.Event))
		case KindApproval:
			line += "owner approval"
		case KindWorkflow:
			line += "run workflow " + tools.EscapeDisplayText(deref(step.Executor.WorkflowID))
		default:
			line += tools.EscapeDisplayText(string(step.Executor.Kind))
		}
		if len(step.DependsOn) > 0 {
			line += " (after " + tools.EscapeDisplayText(strings.Join(step.DependsOn, ", ")) + ")"
		}
		if step.Condition != nil {
			line += " if " + tools.EscapeDisplayText(*step.Condition)
		}
		lines = append(lines, line)
		if call != "" {
			for _, callLine := range strings.Split(call, "\n") {
				lines = append(lines, "    "+callLine)
			}
		}
		lines = append(lines, detail...)
	}
	return strings.Join(lines, "\n"), nil
}

func agentPlanLines(step *StepSpec) []string {
	toolList, reads := "none", "none"
	if len(step.Executor.Tools) > 0 {
		toolList = strings.Join(step.Executor.Tools, ", ")
	}
	if len(step.DependsOn) > 0 {
		reads = strings.Join(step.DependsOn, ", ")
	}
	promptLines := strings.Split(step.Executor.Prompt, "\n")
	lines := make([]string, 0, 5+len(promptLines))
	lines = append(lines,
		"    tools: "+tools.EscapeDisplayText(toolList),
		"    reads: "+tools.EscapeDisplayText(reads),
		"    output: "+tools.EscapeDisplayText(step.Executor.OutputMode()),
		fmt.Sprintf("    budget: %d tokens", step.Executor.TokenBudget()),
		"    prompt:")
	for _, promptLine := range promptLines {
		lines = append(lines, "        "+tools.EscapeDisplayText(promptLine))
	}
	return lines
}

func showToolCall(step *StepSpec, show ToolCallText) (string, error) {
	if show == nil {
		return "", codedError(ErrorCodePlanUnshowable, "step \""+tools.EscapeDisplayText(step.ID)+"\": no tool display is available to show the call")
	}
	text, err := show(deref(step.Executor.ToolID), toolArguments(step))
	if err != nil {
		return "", codedError(ErrorCodePlanUnshowable, "step \""+tools.EscapeDisplayText(step.ID)+"\": the call of tool \""+tools.EscapeDisplayText(deref(step.Executor.ToolID))+"\" cannot be shown: "+err.Error())
	}
	return text, nil
}

func deref(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func (s *Store) CreateProposal(ctx context.Context, proposal *Proposal) error {
	if err := proposal.Reply.Validate(); err != nil {
		return err
	}
	encoded, err := specJSON(proposal.Spec)
	if err != nil {
		return err
	}
	_, err = sqlite.Conn(ctx, s.db).ExecContext(ctx, `INSERT INTO workflow_proposal (id, session_id, agent_id, principal_id, spec_json, spec_sha256, status, created_at, tainted, plan_text, reply_channel, reply_account, reply_channel_id, reply_thread_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		proposal.ID, proposal.SessionID, proposal.AgentID, proposal.PrincipalID, string(encoded), proposal.Digest, ProposalProposed, proposal.CreatedAt.UTC().Format(time.RFC3339Nano), proposal.Tainted, proposal.PlanText,
		nullable(proposal.Reply.Channel), nullable(proposal.Reply.Account), nullable(proposal.Reply.ChannelID), nullable(proposal.Reply.ThreadID))
	if err != nil {
		return sqlite.Classify(fmt.Errorf("insert proposal: %w", err))
	}
	return nil
}

const proposalColumns = `id, session_id, agent_id, principal_id, spec_json, spec_sha256, status, COALESCE(decided_at, ''), COALESCE(run_id, ''), created_at, tainted, plan_text, COALESCE(reply_channel, ''), COALESCE(reply_account, ''), COALESCE(reply_channel_id, ''), COALESCE(reply_thread_id, '')`

func (s *Store) Proposal(ctx context.Context, id string, now time.Time) (*Proposal, error) {
	if err := s.expireProposals(ctx, now); err != nil {
		return nil, err
	}
	proposal, err := scanProposal(sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `SELECT `+proposalColumns+` FROM workflow_proposal WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, codedError(ErrorCodeProposalNotFound, "proposal "+id+" does not exist")
	}
	if err != nil {
		return nil, sqlite.Classify(err)
	}
	return proposal, nil
}

func (s *Store) Proposals(ctx context.Context, status string, now time.Time) ([]*Proposal, error) {
	if err := s.expireProposals(ctx, now); err != nil {
		return nil, err
	}
	query := `SELECT ` + proposalColumns + ` FROM workflow_proposal`
	args := []any{}
	if status != "" {
		query += ` WHERE status = ?`
		args = append(args, status)
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, query+` ORDER BY created_at, id`, args...)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list proposals: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var proposals []*Proposal
	for rows.Next() {
		proposal, err := scanProposal(rows)
		if err != nil {
			return nil, sqlite.Classify(err)
		}
		proposals = append(proposals, proposal)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("iterate proposals: %w", err))
	}
	return proposals, nil
}

func (s *Store) DecideProposal(ctx context.Context, id, status, runID string, at time.Time) error {
	result, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `UPDATE workflow_proposal SET status = ?, decided_at = ?, run_id = ? WHERE id = ? AND status = ?`,
		status, at.UTC().Format(time.RFC3339Nano), nullable(runID), id, ProposalProposed)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("decide proposal: %w", err))
	}
	if changed, err := result.RowsAffected(); err != nil || changed != 1 {
		if err != nil {
			return sqlite.Classify(fmt.Errorf("decide proposal: %w", err))
		}
		return codedError(ErrorCodeProposalDecided, "proposal "+id+" is not awaiting a decision")
	}
	return nil
}

func (s *Store) expireProposals(ctx context.Context, now time.Time) error {
	cutoff := now.Add(-ProposalTTL).UTC().Format(time.RFC3339Nano)
	// Listing is polled, so take the write lock only when something is due.
	var due bool
	if err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM workflow_proposal WHERE status = ? AND created_at < ?)`,
		ProposalProposed, cutoff).Scan(&due); err != nil {
		return sqlite.Classify(fmt.Errorf("expire proposals: %w", err))
	}
	if !due {
		return nil
	}
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `UPDATE workflow_proposal SET status = ? WHERE status = ? AND created_at < ?`,
		ProposalExpired, ProposalProposed, cutoff); err != nil {
		return sqlite.Classify(fmt.Errorf("expire proposals: %w", err))
	}
	return nil
}

type proposalRow interface {
	Scan(dest ...any) error
}

func scanProposal(row proposalRow) (*Proposal, error) {
	var proposal Proposal
	var specJSON, decidedAt, createdAt string
	if err := row.Scan(&proposal.ID, &proposal.SessionID, &proposal.AgentID, &proposal.PrincipalID, &specJSON, &proposal.Digest, &proposal.Status, &decidedAt, &proposal.RunID, &createdAt, &proposal.Tainted, &proposal.PlanText,
		&proposal.Reply.Channel, &proposal.Reply.Account, &proposal.Reply.ChannelID, &proposal.Reply.ThreadID); err != nil {
		return nil, err
	}
	proposal.Spec = &Spec{}
	if err := json.Unmarshal([]byte(specJSON), proposal.Spec); err != nil {
		return nil, codedError(ErrorCodeSpecInvalid, "decode proposal spec: "+err.Error())
	}
	proposal.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdAt)
	if decidedAt != "" {
		proposal.DecidedAt, _ = time.Parse(time.RFC3339Nano, decidedAt)
	}
	return &proposal, nil
}

func (i *Interpreter) CompileProposal(spec *Spec, agentID string) (*Graph, error) {
	if spec.RunAs != "" {
		return nil, codedError(ErrorCodeSpecInvalid, "a proposal cannot set run_as; the proposing persona runs it")
	}
	deps := i.ValidationDeps()
	graph, err := Compile(spec, deps)
	if err != nil {
		return nil, err
	}
	if err := ValidateComposition(spec, i.Spec); err != nil {
		return nil, err
	}
	if err := checkPersona(deps, agentID, principal.ClassOwner); err != nil {
		return nil, err
	}
	if err := CheckCeiling(spec, agentID, principal.ClassOwner, deps); err != nil {
		return nil, err
	}
	if err := checkStepBudget(spec, i.options.GeneratedBudget); err != nil {
		return nil, err
	}
	return graph, nil
}

func (i *Interpreter) ValidationDeps() *ValidationDeps {
	i.depsMu.Lock()
	defer i.depsMu.Unlock()
	deps := i.deps
	return &deps
}

func (i *Interpreter) setDeps(deps *ValidationDeps) {
	i.depsMu.Lock()
	defer i.depsMu.Unlock()
	i.deps = *deps
}
