import type {
  SessionListItem,
  SessionTeamCounts,
  TeamCheck,
  TeamGroup,
  TeamTask,
  TeamTaskError,
} from '../../api/types';
import type { WorkCardCheckStatus, WorkCardState, WorkTaskState } from '../../components/ui';

const SETTLED_GROUP_STATES = new Set(['done', 'partial', 'failed', 'cancelled']);
const ACTIVE_GROUP_STATES = new Set(['working', 'checking', 'paused_limit']);

const BANNED_EVERYDAY_RE = /command center|command runs|live agents|delegated|\bstaff\b|sub-?agent/i;

export const TEAM_FOCUS_TOOL_LABELS: Record<string, string> = {
  web_search: 'Web search',
  web_fetch: 'Read webpage',
  read_file: 'Read file',
  write_file: 'Write file',
  edit_file: 'Edit file',
  multi_edit: 'Edit files',
  delete_file: 'Delete file',
  move_file: 'Move file',
  list_dir: 'List folder',
  grep_search: 'Search files',
  find_files: 'Find files',
  exec: 'Run command',
  shell_exec: 'Run command',
  code_execute: 'Run code',
  code_mode_run: 'Run code',
  memory_search: 'Search memory',
  memory_save: 'Save memory',
  kb_search: 'Search knowledge',
  inspect_image: 'Inspect image',
  browser_navigate: 'Open webpage',
  browser_snapshot: 'Inspect webpage',
  browser_click: 'Interact with page',
  todo_update: 'Update checklist',
  plan_submit: 'Create plan',
  plan_step: 'Update plan',
  aura_operation_search: 'Check Aura tools',
};

export const KNOWN_TEAM_ERROR_MESSAGES: Record<string, string> = {
  budget_exceeded: 'Ran out of its token limit.',
  group_budget_exceeded: 'Reached the spending limit.',
  tool_budget_exceeded: 'Reached its step limit.',
  deadline_exceeded: 'Ran out of time.',
  provider_rate_limited: 'The AI service was busy.',
  provider_error: 'Lost connection to the AI model.',
  model_unavailable: 'The AI model is unavailable right now.',
  tool_denied: 'Blocked by your safety settings.',
  approval_denied: 'You did not allow that step.',
  cancelled: 'Stopped before finishing.',
  interrupted: 'Interrupted before finishing.',
  spawn_failed: 'Could not start this part.',
  file_not_found: 'Could not open a required file.',
  permission_denied: 'Not allowed to do that.',
  network_error: 'Could not reach that site.',
  timeout: 'Timed out before finishing.',
};

interface ParsedTimestamp {
  ms: number;
  subMsNanos: number;
}

function parseRfc3339(raw?: string | null): ParsedTimestamp | null {
  if (!raw || typeof raw !== 'string') return null;
  const trimmed = raw.trim();
  if (!trimmed) return null;
  const ms = Date.parse(trimmed);
  if (!Number.isFinite(ms)) return null;
  const fracMatch = /\.(\d+)/.exec(trimmed);
  let subMsNanos = 0;
  if (fracMatch) {
    const padded = fracMatch[1].slice(0, 9).padEnd(9, '0');
    subMsNanos = Number.parseInt(padded.slice(3), 10) || 0;
  }
  return { ms, subMsNanos };
}

export function compareRfc3339(a?: string | null, b?: string | null): number {
  const pa = parseRfc3339(a);
  const pb = parseRfc3339(b);
  if (!pa && !pb) return 0;
  if (!pa) return -1;
  if (!pb) return 1;
  if (pa.ms !== pb.ms) return pa.ms < pb.ms ? -1 : 1;
  if (pa.subMsNanos !== pb.subMsNanos) return pa.subMsNanos < pb.subMsNanos ? -1 : 1;
  return 0;
}

export function sortTeamGroups(groups: readonly TeamGroup[]): TeamGroup[] {
  return [...groups].sort((a, b) => {
    const cmp = compareRfc3339(b.updated_at, a.updated_at);
    if (cmp !== 0) return cmp;
    return b.id.localeCompare(a.id);
  });
}

export function mergeTeamGroup(prev: readonly TeamGroup[], incoming: TeamGroup): TeamGroup[] {
  if (!incoming || !incoming.id) return [...prev];
  const idx = prev.findIndex((g) => g.id === incoming.id);
  if (idx >= 0) {
    const existing = prev[idx];
    if (compareRfc3339(incoming.updated_at, existing.updated_at) < 0) {
      return [...prev];
    }
    const next = [...prev];
    next[idx] = incoming;
    return sortTeamGroups(next);
  }
  return sortTeamGroups([incoming, ...prev]);
}

export function mergeTeamGroups(
  prev: readonly TeamGroup[],
  incoming: readonly TeamGroup[],
): TeamGroup[] {
  const byId = new Map<string, TeamGroup>();
  for (const g of prev) {
    if (g && g.id) byId.set(g.id, g);
  }
  for (const g of incoming) {
    if (!g || !g.id) continue;
    const existing = byId.get(g.id);
    if (existing && compareRfc3339(g.updated_at, existing.updated_at) < 0) {
      continue;
    }
    byId.set(g.id, g);
  }
  return sortTeamGroups(Array.from(byId.values()));
}

export function isSettledTeamGroup(group: TeamGroup): boolean {
  return SETTLED_GROUP_STATES.has((group.state || '').toLowerCase());
}

export function isActiveTeamGroup(group: TeamGroup): boolean {
  return ACTIVE_GROUP_STATES.has((group.state || '').toLowerCase());
}

export function isSyntheticChildGroup(groupId: string): boolean {
  return groupId.startsWith('child:');
}

export function extractChildIdFromSyntheticGroup(groupId: string): string | null {
  if (!isSyntheticChildGroup(groupId)) return null;
  const id = groupId.slice('child:'.length).trim();
  return id || null;
}

export function visibleTaskPersonaName(task: TeamTask): string | undefined {
  if (!task.persona || task.persona.is_builtin) return undefined;
  const name = (task.persona.name || '').trim();
  if (!name || BANNED_EVERYDAY_RE.test(name)) return undefined;
  return name;
}

export function formatTeamFocusTool(focusTool?: string | null): string {
  const cleaned = (focusTool || '').trim();
  if (!cleaned) return 'Working';
  return TEAM_FOCUS_TOOL_LABELS[cleaned] || 'Working';
}

export function formatMicrosUsd(micros: number): string {
  if (!Number.isFinite(micros) || micros <= 0) return '$0.00';
  if (micros < 10_000) return '<$0.01';
  return `$${(micros / 1_000_000).toFixed(2)}`;
}

export function formatTeamDuration(
  startedAt?: string | null,
  completedAt?: string | null,
  nowMs: number = Date.now(),
): string {
  const start = parseRfc3339(startedAt);
  if (!start) return '';
  const end = parseRfc3339(completedAt);
  const diffSec = Math.max(0, Math.floor(((end ? end.ms : nowMs) - start.ms) / 1000));
  if (diffSec < 60) return `${Math.max(1, diffSec)}s`;
  const diffMin = Math.floor(diffSec / 60);
  if (diffMin < 60) return `${diffMin} min`;
  const diffHr = Math.floor(diffMin / 60);
  const remMin = diffMin % 60;
  return remMin > 0 ? `${diffHr}h ${remMin}m` : `${diffHr}h`;
}

export function formatTeamClockTime(iso?: string | null): string {
  const parsed = parseRfc3339(iso);
  if (!parsed) return '';
  const d = new Date(parsed.ms);
  const hh = String(d.getHours()).padStart(2, '0');
  const mm = String(d.getMinutes()).padStart(2, '0');
  return `${hh}:${mm}`;
}

export function formatTeamErrorMessage(err?: TeamTaskError | null): {
  text: string;
  isUnknownCode: boolean;
} {
  if (!err) return { text: '', isUnknownCode: false };
  const code = (err.code || '').trim().toLowerCase();
  const knownFallback = KNOWN_TEAM_ERROR_MESSAGES[code];
  if (!knownFallback) {
    return { text: 'Something went wrong', isUnknownCode: true };
  }
  const msg = (err.message || '').trim();
  if (msg && !BANNED_EVERYDAY_RE.test(msg)) {
    return { text: msg, isUnknownCode: false };
  }
  return { text: knownFallback, isUnknownCode: false };
}

export function formatTeamCheckStatus(
  check: TeamCheck | null | undefined,
  settled: boolean,
): WorkCardCheckStatus | undefined {
  const state = (check?.state || '').toLowerCase();
  if (state === 'approved' || state === 'passed') return 'approved';
  if (state === 'changes_requested') return 'changes_requested';
  if (state === 'unavailable') return 'unavailable';
  if (state === 'skipped' && settled) return 'unavailable';
  return undefined;
}

export function mapTeamTaskState(task: TeamTask): WorkTaskState {
  if (task.question || task.approval) return 'needs_you';
  switch ((task.state || '').toLowerCase()) {
    case 'waiting':
      return 'waiting';
    case 'starting':
      return 'starting';
    case 'running':
      return 'running';
    case 'paused':
      return 'paused';
    case 'done':
      return 'done';
    case 'failed':
      return 'failed';
    case 'cancelled':
      return 'cancelled';
    case 'skipped':
      return 'skipped';
    default:
      return 'running';
  }
}

export interface TeamGroupPresentation {
  cardState: WorkCardState;
  stateLabel: string;
  headline: string;
  summary: string;
  hasUnknownError: boolean;
}

export function describeTeamGroup(group: TeamGroup): TeamGroupPresentation {
  const tasks = group.tasks || [];
  const total = group.counts?.total || tasks.length;
  const done = group.counts?.done ?? tasks.filter((t) => t.state === 'done').length;
  const state = (group.state || '').toLowerCase();
  const hasUnknownError = tasks.some((t) => t.error && formatTeamErrorMessage(t.error).isUnknownCode);

  if ((state === 'working' || state === 'checking') && group.queued) {
    return {
      cardState: 'queued',
      stateLabel: 'Starts in a moment',
      headline: 'Starts in a moment',
      summary: 'Other work is still running. This starts by itself.',
      hasUnknownError,
    };
  }

  if (state === 'paused_limit') {
    const limitLabel = formatMicrosUsd(group.max_cost_micros || group.spent_micros);
    const remaining = Math.max(0, total - done);
    const summary =
      done > 0
        ? `${done} of ${total} parts are done. ${remaining} left.`
        : `${remaining} ${remaining === 1 ? 'part is' : 'parts are'} waiting.`;
    return {
      cardState: 'paused_limit',
      stateLabel: `Paused at ${limitLabel}`,
      headline: `Paused at ${limitLabel}`,
      summary,
      hasUnknownError,
    };
  }

  if (state === 'checking') {
    return {
      cardState: 'checking',
      stateLabel: 'Checking the result',
      headline: 'Checking the result',
      summary: 'You get the answer when the check is finished.',
      hasUnknownError,
    };
  }

  if (state === 'working') {
    const workLabel = total === 1 ? 'Working on 1 thing' : `Working on ${total} things`;
    if (group.needs_you) {
      return {
        cardState: 'needs_you',
        stateLabel: 'Needs you',
        headline: workLabel,
        summary: '',
        hasUnknownError,
      };
    }
    return {
      cardState: 'working',
      stateLabel: workLabel,
      headline: workLabel,
      summary: '',
      hasUnknownError,
    };
  }

  if (state === 'partial') {
    const unfinished = tasks
      .filter((t) => t.state !== 'done')
      .map((t) => {
        if (t.error) return `${t.title}: ${formatTeamErrorMessage(t.error).text}`;
        if (t.state === 'skipped') return `${t.title}: skipped after an earlier step stopped.`;
        if (t.state === 'cancelled') return `${t.title}: stopped before finishing.`;
        return `${t.title}: did not finish.`;
      });
    const label = `${done} of ${total} parts are ready`;
    return {
      cardState: 'partial',
      stateLabel: label,
      headline: label,
      summary: unfinished.join(' '),
      hasUnknownError,
    };
  }

  if (state === 'failed') {
    const reasons = tasks
      .filter((t) => t.error || t.state === 'failed')
      .map((t) => {
        const msg = t.error ? formatTeamErrorMessage(t.error).text : 'Something went wrong';
        return tasks.length > 1 ? `${t.title}: ${msg}` : msg;
      });
    return {
      cardState: 'failed',
      stateLabel: "This didn't work out",
      headline: "This didn't work out",
      summary: reasons.length > 0 ? reasons.join(' ') : 'Something went wrong.',
      hasUnknownError,
    };
  }

  if (state === 'cancelled') {
    const kept = tasks.filter((t) => t.state === 'done').map((t) => t.title);
    const summary =
      kept.length > 0
        ? `Kept: ${kept.join(', ')}.`
        : 'Nothing was kept from this job.';
    return {
      cardState: 'cancelled',
      stateLabel: 'Stopped',
      headline: 'Stopped',
      summary,
      hasUnknownError,
    };
  }

  const readyChanges = tasks.filter((t) => t.changes?.state === 'ready');
  if (readyChanges.length > 0) {
    const totalFiles = readyChanges.reduce((sum, t) => sum + (t.changes?.files || 0), 0);
    return {
      cardState: 'changes_ready',
      stateLabel: 'Changes ready',
      headline: 'Changes ready',
      summary:
        totalFiles > 0
          ? `${totalFiles} ${totalFiles === 1 ? 'file' : 'files'} changed, in a separate copy.`
          : 'Changes are ready in a separate copy.',
      hasUnknownError,
    };
  }

  return {
    cardState: 'done',
    stateLabel: 'Done',
    headline: 'Done',
    summary: '',
    hasUnknownError,
  };
}

export interface GroupAttentionSummary {
  kind: 'question' | 'approval' | 'limit';
  prompt: string;
  personaName?: string;
  taskPosition: number;
  tokenId?: string;
}

export function findGroupAttention(group: TeamGroup): GroupAttentionSummary | null {
  for (const task of group.tasks || []) {
    if (task.question) {
      return {
        kind: 'question',
        prompt: task.question.text,
        personaName: visibleTaskPersonaName(task),
        taskPosition: task.position,
        tokenId: task.question.token_id,
      };
    }
    if (task.approval) {
      return {
        kind: 'approval',
        prompt: task.approval.summary,
        personaName: visibleTaskPersonaName(task),
        taskPosition: task.position,
        tokenId: task.approval.token_id,
      };
    }
  }
  if ((group.state || '').toLowerCase() === 'paused_limit') {
    const limitLabel = formatMicrosUsd(group.max_cost_micros || group.spent_micros);
    const firstPos = group.tasks?.[0]?.position ?? 1;
    return {
      kind: 'limit',
      prompt: `Paused at ${limitLabel}`,
      taskPosition: firstPos,
    };
  }
  return null;
}

export function computeSessionTeamCounts(
  groups: readonly TeamGroup[],
  sessionId: string,
  serverCounts?: SessionTeamCounts,
): SessionTeamCounts {
  const sessionGroups = groups.filter((g) => g.session_id === sessionId);
  if (sessionGroups.length === 0) {
    return {
      working: serverCounts?.working ?? 0,
      needs_you: serverCounts?.needs_you ?? 0,
    };
  }
  let working = 0;
  let needsYou = 0;
  for (const g of sessionGroups) {
    const st = (g.state || '').toLowerCase();
    if (st === 'working' || st === 'checking') {
      working += 1;
    }
    if (g.needs_you) {
      needsYou += 1;
    }
  }
  return { working, needs_you: needsYou };
}

export function resolveSessionTitle(
  sessionId: string,
  groupSessionTitle: string | undefined,
  sessions: readonly SessionListItem[],
): string {
  if (groupSessionTitle && groupSessionTitle.trim()) return groupSessionTitle.trim();
  const found = sessions.find((s) => s.id === sessionId);
  if (found?.title && found.title.trim()) return found.title.trim();
  if (found?.preview && found.preview.trim()) return found.preview.trim();
  return 'another chat';
}

export function extractDelegatedGroupId(obj?: Record<string, unknown> | null): string | undefined {
  if (!obj || typeof obj !== 'object') return undefined;
  if (typeof obj.group_id === 'string' && obj.group_id.trim()) {
    return obj.group_id.trim();
  }
  const nestedData = obj.data;
  if (nestedData && typeof nestedData === 'object') {
    const gid = (nestedData as Record<string, unknown>).group_id;
    if (typeof gid === 'string' && gid.trim()) return gid.trim();
  }
  const nestedResult = obj.result;
  if (nestedResult && typeof nestedResult === 'object') {
    const gid = (nestedResult as Record<string, unknown>).group_id;
    if (typeof gid === 'string' && gid.trim()) return gid.trim();
  }
  for (const field of ['output', 'result'] as const) {
    const raw = obj[field];
    if (typeof raw === 'string' && raw.trim().startsWith('{')) {
      try {
        const parsed = JSON.parse(raw) as Record<string, unknown>;
        if (typeof parsed.group_id === 'string' && parsed.group_id.trim()) {
          return parsed.group_id.trim();
        }
      } catch {
      }
    }
  }
  return undefined;
}
