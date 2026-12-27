package child

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	aurausage "github.com/anggasct/aura/internal/platform/usage"
	"github.com/anggasct/aura/internal/platform/workspace"
)

const (
	spawnToolDescription   = "Delegate a bounded task to an isolated subagent child session. Specify optional tools as allowlisted tool names from the intersection of the parent and target persona tools (not host capability names). Supports synchronous execution (background: false, default) or parallel background fan-out (background: true, collect with wait_children). Keep task concise when operating on a tainted conversation where approval applies."
	waitToolDescription    = "Wait for one or more spawned child subagents owned by this session to settle and return their results."
	messageToolDescription = "Send follow-up instructions or a mid-flight revision (interrupt: true) to an existing child subagent owned by this session, continuing on the same child session without widening grants. Keep message concise when operating on a tainted conversation where approval applies."

	childToolRuleMaxOutputBytes = 64 * 1024
	childToolRuleTimeout        = 30 * time.Minute
	maxListedAllowedTools       = 24
)

type TaintReader interface {
	SessionTaint(ctx context.Context, sessionID, branch, skipTurnID string) (turn.TaintMark, bool, error)
}

type AgentToolResolver interface {
	EffectiveOwnerTools(agentID string) (toolNames []string, ok bool)
	EffectiveDelegatedTools(parentAgentID, targetAgentID string) (toolNames []string, allowed bool)
}

type ToolProviderDeps struct {
	Store           *SQLiteStore
	Registry        *StoreRegistry
	Launcher        Launcher
	Messages        *MessageService
	Config          *Config
	Bus             *SettlementBus
	TaintReader     TaintReader
	AgentTools      AgentToolResolver
	ExtraChildTools []string
	Vault           *secret.Vault
	Logger          *slog.Logger
	Now             func() time.Time
	Worktrees       *WorktreeManager
	Unconfined      UnconfinedFunc
}

type toolProvider struct {
	deps    *ToolProviderDeps
	starter *Starter
}

func ToolDefinitions() []tools.Definition {
	return []tools.Definition{
		{
			Name:          SpawnToolName,
			Version:       tools.Version,
			Schema:        json.RawMessage(spawnToolSchema),
			Description:   spawnToolDescription,
			OptIn:         true,
			OwnerOptIn:    true,
			Orchestration: true,
			ExternalSink:  true,
			ExactDisplay:  true,
			SafetyGroup:   tools.SafetyGroupCommands,
			Display:       []string{"agent_id", "background", "workspace_mode", "repo_path", "base_ref", "tools", "budget_tokens", "timeout_seconds", "task"},
			OutputTaint:   spawnOutputTaints,
			Validator:     validateSpawnArgs,
		},
		{
			Name:          WaitToolName,
			Version:       tools.Version,
			Schema:        json.RawMessage(waitToolSchema),
			Description:   waitToolDescription,
			OptIn:         true,
			OwnerOptIn:    true,
			Orchestration: true,
			OutputTaint:   waitOutputTaints,
			Validator:     validateWaitArgs,
		},
		{
			Name:          MessageToolName,
			Version:       tools.Version,
			Schema:        json.RawMessage(messageToolSchema),
			Description:   messageToolDescription,
			OptIn:         true,
			OwnerOptIn:    true,
			Orchestration: true,
			ExternalSink:  true,
			ExactDisplay:  true,
			SafetyGroup:   tools.SafetyGroupCommands,
			Display:       []string{"child_id", "interrupt", "background", "additional_tokens", "message"},
			OutputTaint:   spawnOutputTaints,
			Validator:     validateMessageArgs,
		},
	}
}

func ToolRules() []approval.Rule {
	defs := ToolDefinitions()
	rules := make([]approval.Rule, 0, len(defs))
	for i := range defs {
		rules = append(rules, approval.Rule{
			ToolName:    defs[i].Name,
			ToolVersion: defs[i].Version,
			AllowedTrust: []approval.TrustLabel{
				approval.TrustOwnerInput,
				approval.TrustTrustedConfiguration,
				approval.TrustDerivedUntrusted,
			},
			Constraints: approval.Constraints{
				MaxOutputBytes: childToolRuleMaxOutputBytes,
				Timeout:        childToolRuleTimeout,
			},
		})
	}
	return rules
}

func NewToolProvider(deps *ToolProviderDeps) (toolbroker.ToolProvider, error) {
	if deps == nil {
		return &toolProvider{}, nil
	}
	var starter *Starter
	if deps.Registry != nil && deps.Launcher != nil {
		svc, err := NewService(deps.Registry)
		if err != nil {
			return nil, err
		}
		starter, err = NewStarter(svc, deps.Launcher, nil)
		if err != nil {
			return nil, err
		}
	}
	copied := *deps
	if copied.Config == nil {
		copied.Config = Default()
	}
	if copied.Now == nil {
		copied.Now = func() time.Time { return time.Now().UTC() }
	}
	return &toolProvider{deps: &copied, starter: starter}, nil
}

func (p *toolProvider) Tools() []toolbroker.ToolRegistration {
	defs := ToolDefinitions()
	rules := ToolRules()
	adapters := map[string]toolbroker.Adapter{
		SpawnToolName:   p.handleSpawn,
		WaitToolName:    p.handleWait,
		MessageToolName: p.handleMessage,
	}
	registrations := make([]toolbroker.ToolRegistration, 0, len(defs))
	for i := range defs {
		registrations = append(registrations, toolbroker.ToolRegistration{
			Definition: defs[i],
			Adapter:    adapters[defs[i].Name],
			Rule:       rules[i],
		})
	}
	return registrations
}

type spawnBackgroundOutput struct {
	ChildID        string `json:"child_id"`
	SessionID      string `json:"session_id"`
	AgentID        string `json:"agent_id"`
	Generation     int    `json:"generation"`
	State          string `json:"state"`
	DurableKey     string `json:"durable_key"`
	Deadline       string `json:"deadline"`
	Tainted        bool   `json:"tainted"`
	WorkspaceRoot  string `json:"workspace_root,omitempty"`
	WorktreeBranch string `json:"worktree_branch,omitempty"`
}

type spawnOutput struct {
	ChildID        string   `json:"child_id"`
	SessionID      string   `json:"session_id"`
	AgentID        string   `json:"agent_id"`
	Generation     int      `json:"generation"`
	State          string   `json:"state"`
	Status         string   `json:"status,omitempty"`
	Output         string   `json:"output,omitempty"`
	Artifacts      []string `json:"artifacts,omitempty"`
	TokensUsed     int64    `json:"tokens_used"`
	CostMicros     int64    `json:"cost_micros"`
	TimedOut       bool     `json:"timed_out,omitempty"`
	Tainted        bool     `json:"tainted"`
	Trust          string   `json:"trust,omitempty"`
	WorkspaceRoot  string   `json:"workspace_root,omitempty"`
	WorktreeBranch string   `json:"worktree_branch,omitempty"`
	ChangedFiles   []string `json:"changed_files,omitempty"`
	CommitsAhead   int      `json:"commits_ahead,omitempty"`
	Dirty          bool     `json:"dirty,omitempty"`
	DiffStat       string   `json:"diff_stat,omitempty"`
}

type waitChildEntry struct {
	ChildID        string   `json:"child_id"`
	SessionID      string   `json:"session_id"`
	AgentID        string   `json:"agent_id"`
	Generation     int      `json:"generation"`
	State          string   `json:"state"`
	Status         string   `json:"status,omitempty"`
	Output         string   `json:"output,omitempty"`
	TokensUsed     int64    `json:"tokens_used"`
	CostMicros     int64    `json:"cost_micros"`
	Tainted        bool     `json:"tainted"`
	WorkspaceRoot  string   `json:"workspace_root,omitempty"`
	WorktreeBranch string   `json:"worktree_branch,omitempty"`
	ChangedFiles   []string `json:"changed_files,omitempty"`
	CommitsAhead   int      `json:"commits_ahead,omitempty"`
	Dirty          bool     `json:"dirty,omitempty"`
	DiffStat       string   `json:"diff_stat,omitempty"`
}

type waitOutput struct {
	Children []waitChildEntry `json:"children"`
	TimedOut bool             `json:"timed_out"`
	Tainted  bool             `json:"tainted"`
}

type messageOutput struct {
	ChildID       string `json:"child_id"`
	SessionID     string `json:"session_id"`
	Generation    int    `json:"generation"`
	State         string `json:"state"`
	DeliveredMode string `json:"delivered_mode"`
	Status        string `json:"status,omitempty"`
	Output        string `json:"output,omitempty"`
	TokensUsed    int64  `json:"tokens_used"`
	CostMicros    int64  `json:"cost_micros"`
	TimedOut      bool   `json:"timed_out,omitempty"`
	Tainted       bool   `json:"tainted"`
}

func (p *toolProvider) handleSpawn(ctx context.Context, request *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
	if p == nil || p.deps == nil || p.deps.Store == nil || p.starter == nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "child tool provider is not configured")
	}
	if err := checkChildToolCaller(request, p.deps.Config); err != nil {
		return toolbroker.ToolResult{}, err
	}
	args, err := ParseSpawnArgs(request.Arguments)
	if err != nil {
		return toolbroker.ToolResult{}, mapChildToolError(err)
	}
	if args.Background && request.WakeupDepth >= maxChildWakeupDepth {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "%s: background child spawn is not permitted at wakeup depth %d", ErrorCodeChildSpawnDenied, request.WakeupDepth)
	}
	cfg := p.deps.Config
	timeout := time.Duration(cfg.DefaultTimeout)
	if args.TimeoutSeconds > 0 {
		timeout = time.Duration(args.TimeoutSeconds) * time.Second
	}
	if timeout <= 0 || timeout > time.Duration(cfg.MaxTimeout) {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "%s: timeout_seconds exceeds configured max_timeout", ErrorCodeInvalidArgument)
	}
	budgetTokens := args.BudgetTokens
	if budgetTokens == 0 {
		budgetTokens = defaultChildTokens
	}
	budgetTools := args.BudgetTools
	if budgetTools == 0 {
		budgetTools = defaultChildTools
	}
	parentAgent := strings.TrimSpace(request.AgentID)
	targetAgent := strings.TrimSpace(args.AgentID)
	if targetAgent == "" {
		targetAgent = parentAgent
	}
	parentGrants, err := p.resolveAllowedGrants(parentAgent, targetAgent, args.Tools)
	if err != nil {
		return toolbroker.ToolResult{}, mapChildToolError(err)
	}
	requestedGrants := make([]Grant, 0, len(args.Tools)+len(p.deps.ExtraChildTools))
	for _, toolName := range args.Tools {
		requestedGrants = append(requestedGrants, Grant{Capability: strings.TrimSpace(toolName)})
	}
	for _, extraTool := range p.deps.ExtraChildTools {
		trimmed := strings.TrimSpace(extraTool)
		if trimmed == "" || isForbiddenChildCapability(trimmed) {
			continue
		}
		if !hasGrant(parentGrants, trimmed) {
			parentGrants = append(parentGrants, Grant{Capability: trimmed})
		}
		if !hasGrant(requestedGrants, trimmed) {
			requestedGrants = append(requestedGrants, Grant{Capability: trimmed})
		}
	}
	parentInvocation := strings.TrimSpace(request.TurnID)
	if parentInvocation == "" {
		parentInvocation = strings.TrimSpace(request.RequestID)
	}
	parentTurnID := cmp.Or(strings.TrimSpace(request.TurnID), parentInvocation)
	ownerID := strings.TrimSpace(request.PrincipalID)
	if ownerID == "" {
		ownerID = principal.OwnerID
	}
	childID, err := newChildID()
	if err != nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "generate child id: %v", err)
	}
	taintSource := strings.TrimSpace(request.TaintSource)
	if taintSource == "" && request.TaintMark.Source != "" {
		taintSource = string(request.TaintMark.Source)
	}
	if request.Tainted && taintSource == "" {
		taintSource = string(turn.TaintSourceParentChild)
	}

	now := p.deps.Now().UTC()
	replyCtxJSON := normalizeReplyContextJSON(request.ReplyContext)
	budget := Budget{MaxTokens: budgetTokens, MaxCost: args.BudgetCost, MaxTools: budgetTools, Timeout: timeout}
	if attr, ok := aurausage.AttributionFromContext(ctx); ok {
		budget.BudgetPool = attr.BudgetPool
		budget.BudgetScopeKey = attr.ScopeKey
	}
	if restriction := turn.ToolRestrictionFrom(ctx); restriction != nil {
		budget.AllowedRecipients = slices.Clone(restriction.AllowedRecipients)
		budget.AllowedDomains = slices.Clone(restriction.AllowedDomains)
		budget.DenyDestructive = restriction.DenyDestructive
		budget.DenyTrustGrant = restriction.DenyTrustGrant
	}
	if request.ExecutionTarget != nil {
		budget.ExecutionTarget = request.ExecutionTarget.Clone()
	} else if request.Delegation != nil && request.Delegation.ExecutionTarget != nil {
		budget.ExecutionTarget = request.Delegation.ExecutionTarget.Clone()
	}
	var wtInfo workspace.WorktreeInfo
	if strings.TrimSpace(args.WorkspaceMode) == WorkspaceModeWorktree {
		if p.deps.Worktrees == nil || !p.deps.Worktrees.Enabled() {
			return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "%s: worktree isolation is unavailable", ErrorCodeChildUnavailable)
		}
		wtRoot := ""
		repoArg := args.RepoPath
		if request.ExecutionTarget != nil && request.ExecutionTarget.HasFolders() {
			folder, _, fErr := toolbroker.ResolveStationFolder(request, "", args.RepoPath)
			if fErr != nil {
				return toolbroker.ToolResult{}, fErr
			}
			if folder.ReadOnly {
				return toolbroker.ToolResult{}, toolbroker.NotPerformed(toolbroker.ErrorCodeProjectReadOnly, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "project folder %q is read-only", folder.Alias))
			}
			wtRoot = folder.RootPath
			if rel, rErr := toolbroker.RelativePathInFolder(folder.RootPath, args.RepoPath); rErr == nil {
				repoArg = rel
			}
		}
		var wtErr error
		wtInfo, wtErr = p.deps.Worktrees.Provision(ctx, childID, WorktreeRequest{
			WorkspaceMode: args.WorkspaceMode,
			WorkspaceRoot: wtRoot,
			RepoPath:      repoArg,
			BaseRef:       args.BaseRef,
			Unconfined:    wtRoot == "" && AllowWorktreeUnconfined(ctx, p.deps.Unconfined, request.PrincipalClass, request.Origin),
		})
		if wtErr != nil {
			return toolbroker.ToolResult{}, mapChildToolError(wtErr)
		}
	}

	spec := &Spec{
		ID:                     childID,
		IdempotencyKey:         strings.TrimSpace(args.IdempotencyKey),
		ParentSessionID:        strings.TrimSpace(request.SessionID),
		ParentTurnID:           parentTurnID,
		ParentInvocation:       parentInvocation,
		OwnerID:                ownerID,
		ChildSessionID:         "child:" + childID,
		ParentDepth:            0,
		ParentGrants:           parentGrants,
		Task:                   args.Task,
		References:             args.References,
		RequestedGrants:        requestedGrants,
		AgentID:                targetAgent,
		Budget:                 budget,
		Background:             args.Background,
		ParentOrigin:           string(request.Origin),
		ParentReplyContextJSON: replyCtxJSON,
		ParentWakeupDepth:      request.WakeupDepth,
		ParentTainted:          request.Tainted,
		ParentTaintSource:      taintSource,
		ParentAgentID:          parentAgent,
		TaskSummary:            SummarizeTask(args.Task, p.deps.Vault),
		WorkspaceRoot:          wtInfo.Path,
		WorktreeBranch:         wtInfo.Branch,
		WorktreeRepo:           wtInfo.RepoRoot,
		WorktreeBaseCommit:     wtInfo.BaseCommit,
	}

	spawn, created, err := p.starter.StartChild(ctx, spec, now)
	if err != nil {
		if wtInfo.Path != "" {
			_ = workspace.RemoveWorktree(context.WithoutCancel(ctx), wtInfo.RepoRoot, wtInfo.Path, wtInfo.Branch, true)
		}
		return toolbroker.ToolResult{}, mapChildToolError(err)
	}
	if !created && wtInfo.Path != "" {
		_ = workspace.RemoveWorktree(context.WithoutCancel(ctx), wtInfo.RepoRoot, wtInfo.Path, wtInfo.Branch, true)
	}

	if args.Background {
		out := spawnBackgroundOutput{
			ChildID:        spawn.ID,
			SessionID:      spawn.SessionID,
			AgentID:        cmp.Or(spawn.AgentID, targetAgent),
			Generation:     max(spawn.Generation, 1),
			State:          StatusQueued,
			DurableKey:     spawn.DurableKey,
			Deadline:       spawn.Deadline.UTC().Format(time.RFC3339),
			Tainted:        false,
			WorkspaceRoot:  spawn.WorkspaceRoot,
			WorktreeBranch: spawn.WorktreeBranch,
		}
		if !created {
			if run, found, getErr := p.deps.Store.GetRun(ctx, spawn.ID); getErr == nil && found {
				out.State = run.State
				out.Generation = max(run.Generation, 1)
				out.WorkspaceRoot = run.WorkspaceRoot
				out.WorktreeBranch = run.WorktreeBranch
				if isTerminalState(run.State) {
					out.Tainted = run.ParentTainted || p.sessionTainted(ctx, run.ChildSessionID)
				}
			}
		}
		return marshalToolOutput(out)
	}

	waitDeadline := spawn.Deadline
	if !request.Deadline.IsZero() && (waitDeadline.IsZero() || request.Deadline.Before(waitDeadline)) {
		waitDeadline = request.Deadline
	}
	runs, timedOut, err := waitForChildren(ctx, p.deps.Store, p.deps.Bus, []string{spawn.ID}, waitDeadline, p.deps.Now)
	if err != nil {
		return toolbroker.ToolResult{}, mapChildToolError(err)
	}
	run := runs[0]
	tainted := run.ParentTainted || p.sessionTainted(ctx, run.ChildSessionID)
	out := spawnOutput{
		ChildID:        run.ID,
		SessionID:      run.ChildSessionID,
		AgentID:        cmp.Or(run.AgentID, targetAgent),
		Generation:     max(run.Generation, 1),
		State:          run.State,
		Status:         run.ResultStatus,
		Output:         run.ResultOutput,
		Artifacts:      decodeArtifacts(run.ResultArtifactsJSON),
		TokensUsed:     run.TokensUsed,
		CostMicros:     run.CostMicros,
		TimedOut:       timedOut,
		Tainted:        tainted,
		Trust:          run.ResultTrust,
		WorkspaceRoot:  run.WorkspaceRoot,
		WorktreeBranch: run.WorktreeBranch,
	}
	if summary := p.deps.Worktrees.Inspect(ctx, &run); summary != nil {
		out.ChangedFiles = summary.ChangedFiles
		out.CommitsAhead = summary.CommitsAhead
		out.Dirty = summary.Dirty
		out.DiffStat = summary.DiffStat
	}
	return marshalToolOutput(out)
}

func (p *toolProvider) handleWait(ctx context.Context, request *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
	if p == nil || p.deps == nil || p.deps.Store == nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "child tool provider is not configured")
	}
	if err := checkChildToolCaller(request, p.deps.Config); err != nil {
		return toolbroker.ToolResult{}, err
	}
	args, err := ParseWaitArgs(request.Arguments)
	if err != nil {
		return toolbroker.ToolResult{}, mapChildToolError(err)
	}
	cfg := p.deps.Config
	timeout := time.Duration(cfg.DefaultTimeout)
	if args.TimeoutSeconds != nil {
		timeout = time.Duration(*args.TimeoutSeconds) * time.Second
	}
	if timeout <= 0 || timeout > time.Duration(cfg.MaxTimeout) {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "%s: timeout_seconds exceeds configured max_timeout", ErrorCodeInvalidArgument)
	}
	parentSessionID := strings.TrimSpace(request.SessionID)
	for _, id := range args.ChildIDs {
		run, found, err := p.deps.Store.GetRun(ctx, id)
		if err != nil {
			return toolbroker.ToolResult{}, mapChildToolError(err)
		}
		if !found || run.ParentSessionID != parentSessionID {
			return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "%s: child %q is not found", ErrorCodeChildNotFound, id)
		}
	}

	waitDeadline := p.deps.Now().UTC().Add(timeout)
	if !request.Deadline.IsZero() && request.Deadline.Before(waitDeadline) {
		waitDeadline = request.Deadline
	}
	runs, timedOut, err := waitForChildren(ctx, p.deps.Store, p.deps.Bus, args.ChildIDs, waitDeadline, p.deps.Now)
	if err != nil {
		return toolbroker.ToolResult{}, mapChildToolError(err)
	}

	now := p.deps.Now().UTC()
	entries := make([]waitChildEntry, 0, len(runs))
	anyTainted := false
	for i := range runs {
		run := &runs[i]
		gen := max(run.Generation, 1)
		if isTerminalState(run.State) {
			if markErr := p.deps.Store.MarkOutboxDelivered(ctx, run.ID, gen, now); markErr != nil {
				p.logger().WarnContext(ctx, "mark child completion outbox delivered", "component", "child", "child_id", run.ID, "generation", gen, "error", markErr)
			}
		}
		tainted := run.ParentTainted || p.sessionTainted(ctx, run.ChildSessionID)
		if tainted {
			anyTainted = true
		}
		entry := waitChildEntry{
			ChildID:        run.ID,
			SessionID:      run.ChildSessionID,
			AgentID:        run.AgentID,
			Generation:     gen,
			State:          run.State,
			Status:         run.ResultStatus,
			Output:         run.ResultOutput,
			TokensUsed:     run.TokensUsed,
			CostMicros:     run.CostMicros,
			Tainted:        tainted,
			WorkspaceRoot:  run.WorkspaceRoot,
			WorktreeBranch: run.WorktreeBranch,
		}
		if isTerminalState(run.State) {
			if summary := p.deps.Worktrees.Inspect(ctx, run); summary != nil {
				entry.ChangedFiles = summary.ChangedFiles
				entry.CommitsAhead = summary.CommitsAhead
				entry.Dirty = summary.Dirty
				entry.DiffStat = summary.DiffStat
			}
		}
		entries = append(entries, entry)
	}
	return marshalToolOutput(waitOutput{
		Children: entries,
		TimedOut: timedOut,
		Tainted:  anyTainted,
	})
}

func (p *toolProvider) handleMessage(ctx context.Context, request *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
	if p == nil || p.deps == nil || p.deps.Store == nil || p.deps.Messages == nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "child message service is not configured")
	}
	if err := checkChildToolCaller(request, p.deps.Config); err != nil {
		return toolbroker.ToolResult{}, err
	}
	args, err := ParseMessageArgs(request.Arguments)
	if err != nil {
		return toolbroker.ToolResult{}, mapChildToolError(err)
	}
	if args.Background && request.WakeupDepth >= maxChildWakeupDepth {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "%s: background child message is not permitted at wakeup depth %d", ErrorCodeChildSpawnDenied, request.WakeupDepth)
	}
	cfg := p.deps.Config
	var timeout time.Duration
	if args.TimeoutSeconds > 0 {
		timeout = time.Duration(args.TimeoutSeconds) * time.Second
		if timeout > time.Duration(cfg.MaxTimeout) {
			return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "%s: timeout_seconds exceeds configured max_timeout", ErrorCodeInvalidArgument)
		}
	}
	taintSource := strings.TrimSpace(request.TaintSource)
	if taintSource == "" && request.TaintMark.Source != "" {
		taintSource = string(request.TaintMark.Source)
	}
	if request.Tainted && taintSource == "" {
		taintSource = string(turn.TaintSourceParentChild)
	}
	outcome, err := p.deps.Messages.Send(ctx, &MessageRequest{
		ChildID:           args.ChildID,
		ParentSessionID:   strings.TrimSpace(request.SessionID),
		IdempotencyKey:    args.IdempotencyKey,
		Body:              args.Message,
		Interrupt:         args.Interrupt,
		Background:        args.Background,
		Timeout:           timeout,
		AdditionalTokens:  args.AdditionalTokens,
		AdditionalCost:    args.AdditionalCost,
		ParentTainted:     request.Tainted,
		ParentTaintSource: taintSource,
	})
	if err != nil {
		return toolbroker.ToolResult{}, mapChildToolError(err)
	}

	if args.Background {
		tainted := false
		if run, found, getErr := p.deps.Store.GetRun(ctx, outcome.ChildID); getErr == nil && found && isTerminalState(run.State) {
			tainted = run.ParentTainted || p.sessionTainted(ctx, run.ChildSessionID)
		}
		return marshalToolOutput(messageOutput{
			ChildID:       outcome.ChildID,
			SessionID:     outcome.SessionID,
			Generation:    outcome.Generation,
			State:         outcome.State,
			DeliveredMode: outcome.DeliveredMode,
			Tainted:       tainted,
		})
	}

	waitTimeout := timeout
	if waitTimeout <= 0 {
		waitTimeout = time.Duration(cfg.DefaultTimeout)
	}
	waitDeadline := p.deps.Now().UTC().Add(waitTimeout)
	if !request.Deadline.IsZero() && request.Deadline.Before(waitDeadline) {
		waitDeadline = request.Deadline
	}

	var run Run
	var timedOut bool
	if outcome.DeliveredMode == DeliveredModeQueuedFollowup {
		run, timedOut, err = waitForQueuedMessage(ctx, p.deps.Store, p.deps.Bus, outcome.ChildID, outcome.MessageID, waitDeadline, p.deps.Now)
	} else {
		run, timedOut, err = waitForChildGeneration(ctx, p.deps.Store, p.deps.Bus, outcome.ChildID, outcome.Generation, waitDeadline, p.deps.Now)
	}
	if err != nil {
		return toolbroker.ToolResult{}, mapChildToolError(err)
	}
	gen := max(run.Generation, 1)
	if isTerminalState(run.State) {
		if markErr := p.deps.Store.MarkOutboxDelivered(ctx, run.ID, gen, p.deps.Now().UTC()); markErr != nil {
			p.logger().WarnContext(ctx, "mark child completion outbox delivered", "component", "child", "child_id", run.ID, "generation", gen, "error", markErr)
		}
	}
	tainted := run.ParentTainted || p.sessionTainted(ctx, run.ChildSessionID)
	return marshalToolOutput(messageOutput{
		ChildID:       run.ID,
		SessionID:     run.ChildSessionID,
		Generation:    gen,
		State:         run.State,
		DeliveredMode: outcome.DeliveredMode,
		Status:        run.ResultStatus,
		Output:        run.ResultOutput,
		TokensUsed:    run.TokensUsed,
		CostMicros:    run.CostMicros,
		TimedOut:      timedOut,
		Tainted:       tainted,
	})
}

func normalizeReplyContextJSON(raw json.RawMessage) string {
	if trimmed := strings.TrimSpace(string(raw)); trimmed != "" && json.Valid([]byte(trimmed)) {
		return trimmed
	}
	return ""
}

func hasGrant(grants []Grant, capability string) bool {
	for i := range grants {
		if strings.EqualFold(grants[i].Capability, capability) {
			return true
		}
	}
	return false
}

func (p *toolProvider) resolveAllowedGrants(parentAgent, targetAgent string, requested []string) ([]Grant, error) {
	if p.deps.AgentTools == nil {
		if len(requested) == 0 {
			return nil, nil
		}
		return nil, Errorf(ErrorCodeChildSpawnDenied, "child tool resolver is not configured")
	}
	delegatedTools, allowedOK := p.deps.AgentTools.EffectiveDelegatedTools(parentAgent, targetAgent)
	if !allowedOK {
		return nil, Errorf(ErrorCodeChildSpawnDenied, "delegation from parent %q to target %q is not permitted", parentAgent, targetAgent)
	}
	allowed := make([]Grant, 0, len(delegatedTools))
	seen := make(map[string]struct{}, len(delegatedTools))
	for _, name := range delegatedTools {
		trimmed := strings.TrimSpace(name)
		lower := strings.ToLower(trimmed)
		if lower == "" || isForbiddenChildCapability(lower) {
			continue
		}
		if _, dup := seen[lower]; dup {
			continue
		}
		seen[lower] = struct{}{}
		allowed = append(allowed, Grant{Capability: trimmed})
	}
	slices.SortFunc(allowed, func(a, b Grant) int {
		return strings.Compare(a.Capability, b.Capability)
	})
	for _, req := range requested {
		lower := strings.ToLower(strings.TrimSpace(req))
		if _, ok := seen[lower]; !ok {
			return nil, Errorf(ErrorCodeChildSpawnDenied, "requested tool %q is not allowed for parent %q and target %q (%s)", req, parentAgent, targetAgent, formatAllowedGrantTools(allowed))
		}
	}
	return allowed, nil
}

func formatAllowedGrantTools(allowed []Grant) string {
	if len(allowed) == 0 {
		return "allowed tools: none"
	}
	limit := min(len(allowed), maxListedAllowedTools)
	names := make([]string, limit)
	for i := range limit {
		names[i] = allowed[i].Capability
	}
	if len(allowed) <= maxListedAllowedTools {
		return "allowed tools: " + strings.Join(names, ", ")
	}
	return fmt.Sprintf("allowed tools: %s, ... (%d total)", strings.Join(names, ", "), len(allowed))
}

func (p *toolProvider) logger() *slog.Logger {
	if p != nil && p.deps != nil && p.deps.Logger != nil {
		return p.deps.Logger
	}
	return slog.Default()
}

func (p *toolProvider) sessionTainted(ctx context.Context, sessionID string) bool {
	if p == nil || p.deps == nil || p.deps.TaintReader == nil {
		return true
	}
	readCtx := ctx
	if readCtx.Err() != nil {
		var cancel context.CancelFunc
		readCtx, cancel = context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
	}
	_, tainted, err := p.deps.TaintReader.SessionTaint(readCtx, sessionID, "", "")
	if err != nil {
		return true
	}
	return tainted
}

func checkChildToolCaller(request *toolbroker.ToolRequest, cfg *Config) error {
	if request == nil {
		return toolbroker.Errorf(toolbroker.ResultInvalidArgument, "request must not be nil")
	}
	if cfg != nil && !cfg.Enabled {
		return toolbroker.Errorf(toolbroker.ResultPolicyDenied, "%s: child subagents are disabled", ErrorCodeChildSpawnDenied)
	}
	if request.PrincipalClass != principal.ClassOwner {
		return toolbroker.Errorf(toolbroker.ResultPolicyDenied, "%s: child tools are restricted to owner sessions", ErrorCodeChildSpawnDenied)
	}
	if request.Origin == turn.OriginChild {
		return toolbroker.Errorf(toolbroker.ResultPolicyDenied, "%s: child depth exceeds the maximum of one", ErrorCodeChildDepthExceeded)
	}
	if request.Origin == turn.OriginWorkflow {
		return toolbroker.Errorf(toolbroker.ResultPolicyDenied, "%s: child tools are not available inside workflows", ErrorCodeChildSpawnDenied)
	}
	if strings.TrimSpace(request.SessionID) == "" {
		return toolbroker.Errorf(toolbroker.ResultInvalidArgument, "session id must not be empty")
	}
	return nil
}

func mapChildToolError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case fault.HasCode(err, ErrorCodeChildDepthExceeded),
		fault.HasCode(err, ErrorCodeChildSpawnDenied),
		fault.HasCode(err, ErrorCodeChildForbidden):
		return toolbroker.Errorf(toolbroker.ResultPolicyDenied, "%s", SpawnArgsErrorDetail(err))
	case fault.HasCode(err, ErrorCodeChildConflict),
		fault.HasCode(err, ErrorCodeChildNotFound),
		fault.HasCode(err, ErrorCodeChildInvalid),
		fault.HasCode(err, ErrorCodeInvalidArgument):
		return toolbroker.Errorf(toolbroker.ResultInvalidArgument, "%s", SpawnArgsErrorDetail(err))
	case errors.Is(err, context.Canceled):
		return toolbroker.Errorf(toolbroker.ResultExecutionFailed, "child tool cancelled: %v", err)
	default:
		return toolbroker.Errorf(toolbroker.ResultExecutionFailed, "%s", SpawnArgsErrorDetail(err))
	}
}

func marshalToolOutput(v any) (toolbroker.ToolResult, error) {
	encoded, err := json.Marshal(v)
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: encoded}, nil
}

func decodeArtifacts(raw string) []string {
	if strings.TrimSpace(raw) == "" || raw == "[]" {
		return nil
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	return out
}

func newChildID() (string, error) {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return "ch_" + hex.EncodeToString(raw[:]), nil
}

func spawnOutputTaints(raw json.RawMessage) bool {
	var parsed struct {
		Tainted *bool `json:"tainted"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || parsed.Tainted == nil {
		return true
	}
	return *parsed.Tainted
}

func waitOutputTaints(raw json.RawMessage) bool {
	var parsed struct {
		Tainted  *bool `json:"tainted"`
		Children []struct {
			Tainted *bool `json:"tainted"`
		} `json:"children"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || parsed.Tainted == nil || parsed.Children == nil {
		return true
	}
	if *parsed.Tainted {
		return true
	}
	for i := range parsed.Children {
		if parsed.Children[i].Tainted == nil || *parsed.Children[i].Tainted {
			return true
		}
	}
	return false
}

func validateSpawnArgs(raw json.RawMessage) (json.RawMessage, error) {
	args, err := ParseSpawnArgs(raw)
	if err != nil {
		return nil, err
	}
	return json.Marshal(args)
}

func validateWaitArgs(raw json.RawMessage) (json.RawMessage, error) {
	args, err := ParseWaitArgs(raw)
	if err != nil {
		return nil, err
	}
	return json.Marshal(args)
}

func validateMessageArgs(raw json.RawMessage) (json.RawMessage, error) {
	args, err := ParseMessageArgs(raw)
	if err != nil {
		return nil, err
	}
	return json.Marshal(args)
}
