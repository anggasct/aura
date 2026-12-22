export type OpsTab =
  | 'schedules'
  | 'workflows'
  | 'handoffs'
  | 'goals'
  | 'memory_vault'
  | 'active_nodes'
  | 'health_evolution';

export const OPERATIONS_TABS: ReadonlyArray<{ id: OpsTab; label: string }> = [
  { id: 'schedules', label: 'Schedules' },
  { id: 'workflows', label: 'Workflows' },
  { id: 'handoffs', label: 'Handoffs' },
  { id: 'goals', label: 'Goals' },
  { id: 'memory_vault', label: 'Memory & Vault' },
  { id: 'active_nodes', label: 'Active Nodes' },
  { id: 'health_evolution', label: 'Health & Evolution' },
];

export function normalizeOpsTab(raw?: string): OpsTab {
  switch ((raw || '').trim().toLowerCase()) {
    case 'schedules':
      return 'schedules';
    case 'workflows':
      return 'workflows';
    case 'handoffs':
      return 'handoffs';
    case 'goals':
      return 'goals';
    case 'memory_vault':
    case 'memory':
      return 'memory_vault';
    case 'active_nodes':
    case 'nodes':
    case 'panic':
      return 'active_nodes';
    case 'health_evolution':
    case 'health':
    case 'diagnostics':
      return 'health_evolution';
    default:
      return 'schedules';
  }
}

export interface CronJobView {
  id: string;
  name: string;
  schedule: string;
  timezone: string;
  state: string;
  paused: boolean;
  tainted: boolean;
  nextFire: string;
  lastRunAt: string;
  prompt: string;
}

export interface CronRunView {
  id: string;
  jobId: string;
  status: string;
  scheduledFor: string;
  finishedAt: string;
  summary: string;
  error: string;
}

export interface WorkflowRunView {
  id: string;
  workflowName: string;
  status: string;
  currentStep: string;
  awaitingStepKind: string;
  waitingApproval: boolean;
  createdAt: string;
  updatedAt: string;
  summary: string;
}

export interface WorkflowProposalView {
  id: string;
  name: string;
  summary: string;
  status: string;
  risk: string;
  createdAt: string;
}

export interface HandoffView {
  id: string;
  session: string;
  principal: string;
  persona: string;
  channel: string;
  summary: string;
  reason: string;
  state: string;
  createdAt: string;
}

export interface GoalView {
  id: string;
  title: string;
  intent: string;
  status: string;
  budgetMicros: number;
  budgetUsedMicros: number;
  activePlanRevision: number;
  pendingPlanDigest: string;
  deadlineAt: string;
  summary: string;
  pauseReason: string;
  taintedExternal: boolean;
}

export interface BroadcastItemView {
  id: string;
  producer: string;
  priority: string;
  destination: string;
  state: string;
  text: string;
  tainted: boolean;
  createdAt: string;
  age: string;
}

export interface MemoryEntryView {
  id: string;
  kind: string;
  content: string;
  source: string;
  score: string;
  createdAt: string;
}

export interface ProfileFactView {
  id: string;
  key: string;
  value: string;
  status: string;
  conflict: boolean;
  confidence: string;
  source: string;
  updatedAt: string;
}

export interface PlaybookView {
  id: string;
  title: string;
  status: string;
  summary: string;
  updatedAt: string;
}

export interface GraphEntityView {
  id: string;
  label: string;
  kind: string;
  summary: string;
}

export interface ReviewerRuleView {
  id: string;
  name: string;
  description: string;
  effect: string;
  enabled: boolean;
  createdAt: string;
}

export interface ReviewerSuggestionView {
  id: string;
  title: string;
  summary: string;
  effect: string;
  status: string;
}

export interface ReviewerDecisionView {
  id: string;
  toolName: string;
  verdict: string;
  reason: string;
  createdAt: string;
}

export interface PluginView {
  id: string;
  name: string;
  version: string;
  digest: string;
  status: string;
  summary: string;
  pendingApproval: boolean;
  enabled: boolean;
}

export interface McpServerView {
  name: string;
  transport: string;
  trustState: string;
  digestPrefix: string;
  pinnedToolCount: number;
  status: string;
}

export interface FederationPeerView {
  id: string;
  name: string;
  endpoint: string;
  status: string;
}

export interface FederationTaskView {
  id: string;
  peerId: string;
  summary: string;
  status: string;
}

export interface DelegationGrantView {
  id: string;
  grantee: string;
  scope: string;
  status: string;
  expiresAt: string;
}

export interface DelegationReceiptView {
  id: string;
  grantId: string;
  action: string;
  outcome: string;
  createdAt: string;
}

export interface LimitationView {
  id: string;
  title: string;
  category: string;
  severity: string;
  status: string;
  summary: string;
  createdAt: string;
}

export interface ImproveProposalView {
  id: string;
  title: string;
  zone: string;
  status: string;
  summary: string;
  createdAt: string;
}

export interface EvalCaseView {
  id: string;
  name: string;
  status: string;
  lastScore: string;
  summary: string;
}

export interface TrustStatusRowView {
  operationClass: string;
  effectiveLevel: string;
  nextTargetLevel: 'L1' | 'L2' | null;
  summary: string;
}

export interface SmartHomeDeviceView {
  id: string;
  name: string;
  domain: string;
  state: string;
  allowed: boolean;
  area: string;
}

export interface AmbientNodeView {
  id: string;
  name: string;
  status: string;
  room: string;
  lastSeen: string;
}

type Rec = Record<string, unknown>;

function asRec(v: unknown): Rec | null {
  return v && typeof v === 'object' && !Array.isArray(v) ? (v as Rec) : null;
}

function pickStr(obj: Rec, ...keys: string[]): string {
  for (const key of keys) {
    const val = obj[key];
    if (typeof val === 'string' && val.trim()) {
      return val.trim();
    }
    if (typeof val === 'number' && Number.isFinite(val)) {
      return String(val);
    }
  }
  return '';
}

function pickBool(obj: Rec, ...keys: string[]): boolean | undefined {
  for (const key of keys) {
    const val = obj[key];
    if (typeof val === 'boolean') return val;
  }
  return undefined;
}

function pickNum(obj: Rec, ...keys: string[]): number {
  for (const key of keys) {
    const val = obj[key];
    if (typeof val === 'number' && Number.isFinite(val)) return val;
    if (typeof val === 'string' && val.trim()) {
      const parsed = Number(val);
      if (Number.isFinite(parsed)) return parsed;
    }
  }
  return 0;
}

export function extractRows(data: unknown, ...keys: string[]): Rec[] {
  if (Array.isArray(data)) {
    return data.map(asRec).filter((item): item is Rec => item !== null);
  }
  const root = asRec(data);
  if (!root) return [];
  for (const key of [...keys, 'rows', 'items']) {
    const arr = root[key];
    if (Array.isArray(arr)) {
      return arr.map(asRec).filter((item): item is Rec => item !== null);
    }
  }
  return [];
}

function extractBroadcastText(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) return '';
  if (!trimmed.startsWith('{') && !trimmed.startsWith('[')) return trimmed;
  try {
    const parsed = JSON.parse(trimmed) as unknown;
    if (typeof parsed === 'string') return parsed.trim();
    const rec = asRec(parsed);
    if (rec) {
      const direct = pickStr(rec, 'text', 'summary', 'message', 'title');
      if (direct) return direct;
      if (Array.isArray(rec.items)) {
        const lines = rec.items
          .map((item) => {
            const r = asRec(item);
            return r ? pickStr(r, 'text', 'summary', 'title') : typeof item === 'string' ? item : '';
          })
          .filter(Boolean);
        if (lines.length > 0) return lines.join(' · ');
      }
    }
  } catch {
    return trimmed;
  }
  return trimmed;
}

export function parseCronJobs(data: unknown): CronJobView[] {
  return extractRows(data, 'jobs', 'schedules')
    .map((row) => {
      const id = pickStr(row, 'id', 'job_id', 'name');
      if (!id) return null;
      const state = pickStr(row, 'state', 'status');
      const paused = pickBool(row, 'paused') ?? state.toLowerCase() === 'paused';
      return {
        id,
        name: pickStr(row, 'name', 'title') || id,
        schedule: pickStr(row, 'schedule', 'cron', 'expr'),
        timezone: pickStr(row, 'timezone', 'tz'),
        state: state || (paused ? 'paused' : 'active'),
        paused,
        tainted: pickBool(row, 'tainted', 'needs_confirmation') ?? state.toLowerCase().includes('taint'),
        nextFire: pickStr(row, 'next_fire', 'next_run_at', 'next_run'),
        lastRunAt: pickStr(row, 'last_run_at', 'last_run'),
        prompt: pickStr(row, 'prompt', 'summary', 'task'),
      };
    })
    .filter((item): item is CronJobView => item !== null);
}

export function parseCronRuns(data: unknown): CronRunView[] {
  return extractRows(data, 'runs', 'history')
    .map((row) => {
      const id = pickStr(row, 'id', 'run_id');
      if (!id) return null;
      return {
        id,
        jobId: pickStr(row, 'job_id', 'job'),
        status: pickStr(row, 'state', 'status', 'outcome') || 'completed',
        scheduledFor: pickStr(row, 'scheduled_for', 'started_at', 'created_at'),
        finishedAt: pickStr(row, 'finished_at', 'completed_at'),
        summary: pickStr(row, 'summary', 'output'),
        error: pickStr(row, 'error', 'error_code'),
      };
    })
    .filter((item): item is CronRunView => item !== null);
}

export function parseWorkflowRuns(data: unknown): WorkflowRunView[] {
  return extractRows(data, 'runs', 'workflows')
    .map((row) => {
      const id = pickStr(row, 'id', 'run_id');
      if (!id) return null;
      const status = pickStr(row, 'status', 'state');
      const awaitingStepKind = pickStr(row, 'awaiting_step_kind');
      const explicitWaiting = pickBool(row, 'waiting_approval', 'needs_approval');
      const lowerStatus = status.toLowerCase();
      const waitingApproval =
        explicitWaiting ??
        (awaitingStepKind
          ? awaitingStepKind.toLowerCase() === 'approval'
          : lowerStatus === 'suspended' || lowerStatus.includes('approval') || lowerStatus === 'waiting');
      return {
        id,
        workflowName: pickStr(row, 'definition', 'workflow_name', 'workflow', 'name') || id,
        status: status || 'running',
        currentStep: pickStr(row, 'awaiting_step_id', 'current_step', 'step', 'active_step'),
        awaitingStepKind,
        waitingApproval,
        createdAt: pickStr(row, 'created_at', 'started_at', 'created'),
        updatedAt: pickStr(row, 'updated_at', 'finished_at'),
        summary: pickStr(row, 'goal', 'summary', 'detail', 'error'),
      };
    })
    .filter((item): item is WorkflowRunView => item !== null);
}

export function parseWorkflowWaitingStep(data: unknown): string {
  const root = asRec(data);
  if (!root) return '';
  const direct = pickStr(root, 'awaiting_step_id');
  const directKind = pickStr(root, 'awaiting_step_kind').toLowerCase();
  if (direct && (!directKind || directKind === 'approval')) {
    return direct;
  }
  const steps = extractRows(data, 'steps');
  const terminal = new Set(['succeeded', 'failed', 'skipped', 'cancelled', 'completed']);
  for (const step of steps) {
    const kind = pickStr(step, 'kind').toLowerCase();
    const st = pickStr(step, 'status', 'state').toLowerCase();
    if (kind === 'approval' && !terminal.has(st)) {
      return pickStr(step, 'id', 'step_id', 'step');
    }
  }
  for (const step of steps) {
    const st = pickStr(step, 'status', 'state').toLowerCase();
    if (st.includes('approval') || st.includes('waiting') || st === 'suspended') {
      return pickStr(step, 'id', 'step_id', 'step');
    }
  }
  return '';
}

export function parseWorkflowProposals(data: unknown): WorkflowProposalView[] {
  return extractRows(data, 'proposals')
    .map((row) => {
      const id = pickStr(row, 'id', 'proposal_id');
      if (!id) return null;
      return {
        id,
        name: pickStr(row, 'name', 'workflow_name', 'title') || id,
        summary: pickStr(row, 'goal', 'summary', 'description', 'rationale'),
        status: pickStr(row, 'status', 'state') || 'pending',
        risk: pickStr(row, 'risk', 'risk_class'),
        createdAt: pickStr(row, 'created', 'created_at', 'updated_at'),
      };
    })
    .filter((item): item is WorkflowProposalView => item !== null);
}

export function parseHandoffs(data: unknown): HandoffView[] {
  return extractRows(data, 'handoffs')
    .map((row) => {
      const session = pickStr(row, 'session', 'session_id', 'conversation_key', 'id', 'handoff_id');
      if (!session) return null;
      const reason = pickStr(row, 'reason', 'kind');
      return {
        id: session,
        session,
        principal: pickStr(row, 'principal', 'principal_id'),
        persona: pickStr(row, 'persona', 'agent_id'),
        channel: pickStr(row, 'channel', 'origin') || pickStr(row, 'persona', 'agent_id'),
        summary: pickStr(row, 'summary', 'message', 'note') || reason,
        reason,
        state: pickStr(row, 'state', 'status') || 'open',
        createdAt: pickStr(row, 'opened', 'created_at', 'updated_at'),
      };
    })
    .filter((item): item is HandoffView => item !== null);
}

export function parseGoals(data: unknown): GoalView[] {
  return extractRows(data, 'goals')
    .map((row) => {
      const id = pickStr(row, 'id', 'goal_id');
      if (!id) return null;
      return {
        id,
        title: pickStr(row, 'title', 'name') || id,
        intent: pickStr(row, 'intent', 'description'),
        status: pickStr(row, 'status', 'state') || 'active',
        budgetMicros: pickNum(row, 'budget_micros'),
        budgetUsedMicros: pickNum(row, 'budget_used_micros'),
        activePlanRevision: pickNum(row, 'active_plan_revision'),
        pendingPlanDigest: pickStr(row, 'pending_plan_digest'),
        deadlineAt: pickStr(row, 'deadline_at', 'deadline'),
        summary: pickStr(row, 'summary'),
        pauseReason: pickStr(row, 'pause_reason'),
        taintedExternal: pickBool(row, 'tainted_external') ?? false,
      };
    })
    .filter((item): item is GoalView => item !== null);
}

export function parseBroadcastItems(data: unknown): BroadcastItemView[] {
  return extractRows(data, 'broadcasts', 'deliveries', 'notices')
    .map((row) => {
      const id = pickStr(row, 'id', 'item_id');
      if (!id) return null;
      const rawContent = pickStr(row, 'content', 'text', 'message', 'summary');
      return {
        id,
        producer: pickStr(row, 'producer'),
        priority: pickStr(row, 'priority') || 'info',
        destination: pickStr(row, 'destination', 'destination_alias'),
        state: pickStr(row, 'state', 'status') || 'succeeded',
        text: extractBroadcastText(rawContent),
        tainted: pickBool(row, 'tainted') ?? false,
        createdAt: pickStr(row, 'created_at', 'delivered_at', 'not_before'),
        age: pickStr(row, 'age'),
      };
    })
    .filter((item): item is BroadcastItemView => item !== null);
}

export function parseMemoryEntries(data: unknown): MemoryEntryView[] {
  return extractRows(data, 'entries', 'memories', 'results')
    .map((row) => {
      const id = pickStr(row, 'id', 'memory_id');
      if (!id) return null;
      return {
        id,
        kind: pickStr(row, 'kind', 'type') || 'note',
        content: pickStr(row, 'content', 'text', 'summary'),
        source: pickStr(row, 'source', 'session_id'),
        score: pickStr(row, 'score', 'relevance'),
        createdAt: pickStr(row, 'created_at', 'updated_at'),
      };
    })
    .filter((item): item is MemoryEntryView => item !== null);
}

export function parseProfileFacts(data: unknown): ProfileFactView[] {
  return extractRows(data, 'facts', 'profile', 'candidates')
    .map((row) => {
      const id = pickStr(row, 'id', 'fact_id', 'key');
      if (!id) return null;
      return {
        id,
        key: pickStr(row, 'key', 'attribute', 'name') || id,
        value: pickStr(row, 'value', 'content', 'summary'),
        status: pickStr(row, 'status', 'state') || 'active',
        conflict: pickBool(row, 'conflict', 'has_conflict') ?? false,
        confidence: pickStr(row, 'confidence'),
        source: pickStr(row, 'source', 'provenance'),
        updatedAt: pickStr(row, 'updated_at', 'created_at'),
      };
    })
    .filter((item): item is ProfileFactView => item !== null);
}

export function parsePlaybooks(data: unknown): PlaybookView[] {
  return extractRows(data, 'playbooks')
    .map((row) => {
      const id = pickStr(row, 'id', 'playbook_id');
      if (!id) return null;
      return {
        id,
        title: pickStr(row, 'title', 'name') || id,
        status: pickStr(row, 'status', 'state') || 'candidate',
        summary: pickStr(row, 'summary', 'description', 'guidance'),
        updatedAt: pickStr(row, 'updated_at', 'created_at'),
      };
    })
    .filter((item): item is PlaybookView => item !== null);
}

export function parseGraphEntities(data: unknown): GraphEntityView[] {
  return extractRows(data, 'entities', 'nodes', 'matches')
    .map((row) => {
      const id = pickStr(row, 'id', 'entity_id', 'name');
      if (!id) return null;
      return {
        id,
        label: pickStr(row, 'name', 'label', 'title') || id,
        kind: pickStr(row, 'kind', 'type') || 'entity',
        summary: pickStr(row, 'summary', 'description', 'relation'),
      };
    })
    .filter((item): item is GraphEntityView => item !== null);
}

export function parseReviewerRules(data: unknown): ReviewerRuleView[] {
  return extractRows(data, 'rules')
    .map((row) => {
      const id = pickStr(row, 'id', 'rule_id');
      if (!id) return null;
      return {
        id,
        name: pickStr(row, 'name', 'title') || id,
        description: pickStr(row, 'description', 'summary', 'match'),
        effect: pickStr(row, 'effect', 'action') || 'allow',
        enabled: pickBool(row, 'enabled') ?? true,
        createdAt: pickStr(row, 'created_at', 'updated_at'),
      };
    })
    .filter((item): item is ReviewerRuleView => item !== null);
}

export function parseReviewerSuggestions(data: unknown): ReviewerSuggestionView[] {
  return extractRows(data, 'suggestions')
    .map((row) => {
      const id = pickStr(row, 'id', 'suggestion_id');
      if (!id) return null;
      return {
        id,
        title: pickStr(row, 'draft_name', 'name', 'title', 'tool_name') || id,
        summary: pickStr(row, 'summary', 'description', 'reason'),
        effect: pickStr(row, 'draft_effect', 'effect', 'recommended_effect') || 'allow',
        status: pickStr(row, 'status', 'state') || 'pending',
      };
    })
    .filter((item): item is ReviewerSuggestionView => item !== null);
}

export function parseReviewerDecisions(data: unknown): ReviewerDecisionView[] {
  return extractRows(data, 'decisions')
    .map((row) => {
      const id = pickStr(row, 'id', 'decision_id', 'token_id') || `${pickStr(row, 'tool_name')}-${pickStr(row, 'created_at')}`;
      if (!id) return null;
      return {
        id,
        toolName: pickStr(row, 'tool_name', 'tool', 'action') || 'tool',
        verdict: pickStr(row, 'verdict', 'decision', 'effect') || 'recorded',
        reason: pickStr(row, 'reason', 'summary'),
        createdAt: pickStr(row, 'created_at', 'decided_at'),
      };
    })
    .filter((item): item is ReviewerDecisionView => item !== null);
}

export function parsePlugins(data: unknown): PluginView[] {
  return extractRows(data, 'plugins')
    .map((row) => {
      const id = pickStr(row, 'id', 'plugin_id', 'name');
      if (!id) return null;
      const status = pickStr(row, 'status', 'state') || 'installed';
      return {
        id,
        name: pickStr(row, 'name', 'title') || id,
        version: pickStr(row, 'version'),
        digest: pickStr(row, 'digest', 'digest_prefix'),
        status,
        summary: pickStr(row, 'summary', 'description'),
        pendingApproval: pickBool(row, 'pending_approval') ?? status.toLowerCase().includes('pending'),
        enabled: pickBool(row, 'enabled') ?? status.toLowerCase() !== 'disabled',
      };
    })
    .filter((item): item is PluginView => item !== null);
}

export function parseMcpServers(data: unknown): McpServerView[] {
  return extractRows(data, 'servers', 'mcp_servers')
    .map((row) => {
      const name = pickStr(row, 'server', 'name', 'id');
      if (!name) return null;
      let pinnedCount = pickNum(row, 'pinned_tool_count', 'tool_count', 'tools_count');
      if (pinnedCount === 0) {
        if (Array.isArray(row.tools)) {
          pinnedCount = row.tools.length;
        } else if (typeof row.tools === 'string') {
          const cleaned = row.tools.trim();
          if (cleaned && cleaned !== '-') {
            pinnedCount = cleaned.split(',').filter((part) => part.trim().length > 0).length;
          }
        }
      }
      return {
        name,
        transport: pickStr(row, 'transport', 'kind', 'protocol') || 'stdio',
        trustState: pickStr(row, 'trust_state', 'trust', 'state', 'status') || 'untrusted',
        digestPrefix: pickStr(row, 'digest_prefix', 'digest', 'manifest_digest'),
        pinnedToolCount: pinnedCount,
        status: pickStr(row, 'status', 'health') || 'configured',
      };
    })
    .filter((item): item is McpServerView => item !== null);
}

export function parseFederationPeers(data: unknown): FederationPeerView[] {
  return extractRows(data, 'peers')
    .map((row) => {
      const id = pickStr(row, 'id', 'peer_id', 'name');
      if (!id) return null;
      return {
        id,
        name: pickStr(row, 'name', 'display_name') || id,
        endpoint: pickStr(row, 'card_url', 'endpoint', 'url', 'address'),
        status: pickStr(row, 'status', 'state') || 'pending',
      };
    })
    .filter((item): item is FederationPeerView => item !== null);
}

export function parseFederationTasks(data: unknown): FederationTaskView[] {
  return extractRows(data, 'tasks')
    .map((row) => {
      const id = pickStr(row, 'id', 'task_id');
      if (!id) return null;
      const direction = pickStr(row, 'direction');
      const persona = pickStr(row, 'persona_id', 'persona');
      const fallbackLabel = [direction, persona].filter(Boolean).join(' · ');
      return {
        id,
        peerId: pickStr(row, 'peer_id', 'peer'),
        summary: pickStr(row, 'summary', 'description', 'intent') || fallbackLabel || id,
        status: pickStr(row, 'status', 'state') || 'running',
      };
    })
    .filter((item): item is FederationTaskView => item !== null);
}

export function parseDelegationGrants(data: unknown): DelegationGrantView[] {
  return extractRows(data, 'grants')
    .map((row) => {
      const id = pickStr(row, 'grant_id', 'id');
      if (!id) return null;
      const scopeVal = Array.isArray(row.scopes)
        ? row.scopes.map((s) => String(s)).filter(Boolean).join(', ')
        : pickStr(row, 'scopes', 'scope', 'capabilities', 'summary');
      const revokedAt = pickStr(row, 'revoked_at');
      return {
        id,
        grantee: pickStr(row, 'actor_id', 'audience', 'grantee', 'subject', 'agent_id', 'principal') || 'delegate',
        scope: scopeVal,
        status: revokedAt ? 'revoked' : pickStr(row, 'status', 'state') || 'active',
        expiresAt: pickStr(row, 'expires_at', 'expires'),
      };
    })
    .filter((item): item is DelegationGrantView => item !== null);
}

export function parseDelegationReceipts(data: unknown): DelegationReceiptView[] {
  return extractRows(data, 'receipts')
    .map((row) => {
      const id = pickStr(row, 'receipt_id', 'id', 'effect_intent_id');
      if (!id) return null;
      return {
        id,
        grantId: pickStr(row, 'grant_id'),
        action: pickStr(row, 'action', 'operation', 'tool_name', 'effect_intent_id') || 'action',
        outcome: pickStr(row, 'outcome', 'status') || 'verified',
        createdAt: pickStr(row, 'settled_at', 'created_at', 'recorded_at'),
      };
    })
    .filter((item): item is DelegationReceiptView => item !== null);
}

export function parseTrustStatusRows(data: unknown): TrustStatusRowView[] {
  return extractRows(data, 'classes', 'trust_classes')
    .map((row) => {
      const operationClass = pickStr(row, 'operation_class', 'class', 'name');
      if (!operationClass) return null;
      const level = pickStr(row, 'effective_level', 'level', 'current_level') || 'L0';
      const upper = level.toUpperCase();
      const nextTargetLevel: 'L1' | 'L2' | null =
        upper === 'L0' ? 'L1' : upper === 'L1' ? 'L2' : null;
      return {
        operationClass,
        effectiveLevel: level,
        nextTargetLevel,
        summary: pickStr(row, 'summary', 'reason', 'eligibility'),
      };
    })
    .filter((item): item is TrustStatusRowView => item !== null);
}

export function parseLimitations(data: unknown): LimitationView[] {
  return extractRows(data, 'limitations', 'entries')
    .map((row) => {
      const id = pickStr(row, 'id', 'entry_id');
      if (!id) return null;
      return {
        id,
        title: pickStr(row, 'title', 'summary', 'symptom') || id,
        category: pickStr(row, 'category', 'kind') || 'runtime',
        severity: pickStr(row, 'severity') || 'medium',
        status: pickStr(row, 'status', 'state') || 'open',
        summary: pickStr(row, 'detail', 'description', 'summary'),
        createdAt: pickStr(row, 'created_at', 'updated_at'),
      };
    })
    .filter((item): item is LimitationView => item !== null);
}

export function parseImproveProposals(data: unknown): ImproveProposalView[] {
  return extractRows(data, 'proposals')
    .map((row) => {
      const id = pickStr(row, 'id', 'proposal_id');
      if (!id) return null;
      return {
        id,
        title: pickStr(row, 'title', 'summary', 'target') || id,
        zone: pickStr(row, 'zone', 'risk_zone') || 'zone_1',
        status: pickStr(row, 'status', 'state') || 'pending',
        summary: pickStr(row, 'rationale', 'description', 'summary'),
        createdAt: pickStr(row, 'created_at', 'updated_at'),
      };
    })
    .filter((item): item is ImproveProposalView => item !== null);
}

export function parseEvals(data: unknown): EvalCaseView[] {
  return extractRows(data, 'evals', 'cases', 'suites')
    .map((row) => {
      const id = pickStr(row, 'id', 'eval_id', 'name');
      if (!id) return null;
      return {
        id,
        name: pickStr(row, 'name', 'title') || id,
        status: pickStr(row, 'status', 'state') || 'active',
        lastScore: pickStr(row, 'last_score', 'score', 'pass_rate'),
        summary: pickStr(row, 'summary', 'description'),
      };
    })
    .filter((item): item is EvalCaseView => item !== null);
}

export function parseSmartHomeDevices(data: unknown): SmartHomeDeviceView[] {
  return extractRows(data, 'devices', 'entities')
    .map((row) => {
      const id = pickStr(row, 'entity_id', 'id', 'device_id');
      if (!id) return null;
      const status = pickStr(row, 'status', 'state') || 'unknown';
      const accessMode = pickStr(row, 'access_mode').toLowerCase();
      const explicitAllowed = pickBool(row, 'allowed', 'allowlisted');
      const allowed =
        explicitAllowed ??
        (status.toLowerCase() !== 'pending' &&
          status.toLowerCase() !== 'revoked' &&
          accessMode !== '' &&
          accessMode !== 'none' &&
          accessMode !== 'denied');
      return {
        id,
        name: pickStr(row, 'name', 'friendly_name') || id,
        domain: pickStr(row, 'domain', 'kind') || 'device',
        state: status,
        allowed,
        area: pickStr(row, 'area_name', 'area', 'room'),
      };
    })
    .filter((item): item is SmartHomeDeviceView => item !== null);
}

export function parseAmbientNodes(data: unknown): AmbientNodeView[] {
  return extractRows(data, 'nodes', 'sensors')
    .map((row) => {
      const id = pickStr(row, 'id', 'node_id');
      if (!id) return null;
      return {
        id,
        name: pickStr(row, 'name', 'label') || id,
        status: pickStr(row, 'status', 'state') || 'online',
        room: pickStr(row, 'room', 'location', 'zone'),
        lastSeen: pickStr(row, 'last_seen_at', 'updated_at'),
      };
    })
    .filter((item): item is AmbientNodeView => item !== null);
}
