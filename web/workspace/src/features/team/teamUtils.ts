import { AuraApiError } from '../../platform/bridge';
import type {
  ClarificationItem,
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

export const TEAM_FINISHED_COLLAPSED_LIMIT = 5;
export const TEAM_RECENT_SERVER_LIMIT = 100;

export const BANNED_EVERYDAY_RE =
  /command center|command runs|live agents|delegated?|\bstaff\b|sub-?agent|worktree|child_run|staff_group|\bsteer\b/i;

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

const RFC3339_RE =
  /^(\d{4})-(\d{2})-(\d{2})[Tt ](\d{2}):(\d{2}):(\d{2})(?:\.(\d+))?(?:([Zz])|([+-])(\d{2}):?(\d{2}))$/;

function parseRfc3339(raw?: string | null): ParsedTimestamp | null {
  if (!raw || typeof raw !== 'string') return null;
  const trimmed = raw.trim();
  if (!trimmed) return null;
  const m = RFC3339_RE.exec(trimmed);
  if (m) {
    const year = Number.parseInt(m[1], 10);
    const month = Number.parseInt(m[2], 10);
    const day = Number.parseInt(m[3], 10);
    const hour = Number.parseInt(m[4], 10);
    const minute = Number.parseInt(m[5], 10);
    const second = Number.parseInt(m[6], 10);
    const frac = m[7] ? m[7].slice(0, 9).padEnd(9, '0') : '000000000';
    const msPart = Number.parseInt(frac.slice(0, 3), 10) || 0;
    const subMsNanos = Number.parseInt(frac.slice(3), 10) || 0;
    let offsetMs = 0;
    if (!m[8] && m[9]) {
      const sign = m[9] === '+' ? 1 : -1;
      const offH = Number.parseInt(m[10], 10) || 0;
      const offM = Number.parseInt(m[11], 10) || 0;
      offsetMs = sign * (offH * 60 + offM) * 60_000;
    }
    const ms = Date.UTC(year, month - 1, day, hour, minute, second, msPart) - offsetMs;
    if (!Number.isFinite(ms)) return null;
    return { ms, subMsNanos };
  }
  const ms = Date.parse(trimmed);
  if (!Number.isFinite(ms)) return null;
  return { ms, subMsNanos: 0 };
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

export function teamGroupFinishedTimestamp(group: TeamGroup): string {
  const completed = (group.completed_at || '').trim();
  if (completed) return completed;
  return (group.updated_at || '').trim();
}

export function sortFinishedTeamGroups(groups: readonly TeamGroup[]): TeamGroup[] {
  return [...groups].sort((a, b) => {
    const cmp = compareRfc3339(teamGroupFinishedTimestamp(b), teamGroupFinishedTimestamp(a));
    if (cmp !== 0) return cmp;
    const updCmp = compareRfc3339(b.updated_at, a.updated_at);
    if (updCmp !== 0) return updCmp;
    return b.id.localeCompare(a.id);
  });
}

const LOCAL_TZ_CACHE_KEY = '__local__';
const calendarDateFormatterCache = new Map<string, Intl.DateTimeFormat>();
const clockTimeFormatterCache = new Map<string, Intl.DateTimeFormat>();

function getCalendarDateFormatter(timeZone?: string): Intl.DateTimeFormat {
  const cacheKey = timeZone || LOCAL_TZ_CACHE_KEY;
  const cached = calendarDateFormatterCache.get(cacheKey);
  if (cached) return cached;
  const opts: Intl.DateTimeFormatOptions = {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
  };
  if (timeZone) opts.timeZone = timeZone;
  const fmt = new Intl.DateTimeFormat('en-CA', opts);
  calendarDateFormatterCache.set(cacheKey, fmt);
  return fmt;
}

export function resolveOwnerTimeZone(ownerTimezone?: string | null): string | undefined {
  const trimmed = (ownerTimezone || '').trim();
  if (!trimmed) return undefined;
  try {
    getCalendarDateFormatter(trimmed).format(new Date(0));
    return trimmed;
  } catch {
    return undefined;
  }
}

export function calendarDateKeyInTimeZone(ms: number, ownerTimezone?: string | null): string {
  const tz = resolveOwnerTimeZone(ownerTimezone);
  const parts = getCalendarDateFormatter(tz).formatToParts(new Date(ms));
  let year = '';
  let month = '';
  let day = '';
  for (const part of parts) {
    if (part.type === 'year') year = part.value;
    else if (part.type === 'month') month = part.value;
    else if (part.type === 'day') day = part.value;
  }
  return `${year}-${month}-${day}`;
}

export function isTeamGroupFinishedToday(
  group: TeamGroup,
  ownerTimezone?: string | null,
  nowMs: number = Date.now(),
): boolean {
  const parsed = parseRfc3339(teamGroupFinishedTimestamp(group));
  if (!parsed) return false;
  const tz = resolveOwnerTimeZone(ownerTimezone);
  return calendarDateKeyInTimeZone(parsed.ms, tz) === calendarDateKeyInTimeZone(nowMs, tz);
}

export function msUntilNextOwnerMidnight(
  nowMs: number = Date.now(),
  ownerTimezone?: string | null,
): number {
  const tz = resolveOwnerTimeZone(ownerTimezone);
  const todayKey = calendarDateKeyInTimeZone(nowMs, tz);
  const maxWindowMs = 26 * 3_600_000;
  const stepMs = 3_600_000;
  let hi = nowMs + stepMs;
  while (hi - nowMs < maxWindowMs && calendarDateKeyInTimeZone(hi, tz) === todayKey) {
    hi += stepMs;
  }
  if (calendarDateKeyInTimeZone(hi, tz) === todayKey) {
    return maxWindowMs;
  }
  let lo = Math.max(nowMs, hi - stepMs);
  while (hi - lo > 1_000) {
    const mid = lo + Math.floor((hi - lo) / 2);
    if (calendarDateKeyInTimeZone(mid, tz) === todayKey) {
      lo = mid;
    } else {
      hi = mid;
    }
  }
  return Math.min(maxWindowMs, Math.max(1_000, hi - nowMs + 1_000));
}

/**
 * Compares the questions of a group's workers with the worker questions on screen:
 * which are new, and which have been answered, expired or withdrawn.
 */
export function workerQuestionChanges(
  group: TeamGroup,
  shown: readonly Pick<ClarificationItem, 'kind' | 'token_id' | 'child_id'>[],
): { opened: TeamTask[]; closed: string[] } {
  const tasks = group.tasks || [];
  const open = new Map<string, TeamTask>();
  for (const task of tasks) {
    if (task.question?.token_id) open.set(task.question.token_id, task);
  }
  const children = new Set(tasks.map((t) => t.child_id).filter(Boolean));
  const closed = shown
    .filter((c) => c.kind === 'staff' && c.child_id && children.has(c.child_id) && !open.has(c.token_id))
    .map((c) => c.token_id);
  for (const c of shown) open.delete(c.token_id);
  return { opened: Array.from(open.values()), closed };
}

/** Builds the question from the group itself, for when the server cannot be asked. */
export function workerQuestionItem(group: TeamGroup, task: TeamTask): ClarificationItem | null {
  if (!task.question?.token_id) return null;
  return {
    kind: 'staff',
    token_id: task.question.token_id,
    clarification_id: task.question.token_id,
    session_id: group.session_id,
    parent_session_id: group.session_id,
    child_id: task.child_id,
    specialist_id: task.persona.id,
    specialist_name: task.persona.name,
    questions: [{ question: task.question.text, options: [], allow_other: true }],
    current_index: 0,
    awaiting_free_text: true,
    state: 'pending',
    created_at: group.updated_at,
    expires_at: task.question.expires_at,
  };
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

export function reconcileTeamGroups(
  prev: readonly TeamGroup[],
  authoritative: readonly TeamGroup[],
  retainedIds?: ReadonlySet<string>,
): TeamGroup[] {
  const prevById = new Map<string, TeamGroup>();
  for (const g of prev) {
    if (g && g.id) prevById.set(g.id, g);
  }
  const nextById = new Map<string, TeamGroup>();
  for (const g of authoritative) {
    if (!g || !g.id) continue;
    const existing = prevById.get(g.id);
    if (existing && compareRfc3339(g.updated_at, existing.updated_at) < 0) {
      nextById.set(g.id, existing);
    } else {
      nextById.set(g.id, g);
    }
  }
  if (retainedIds && retainedIds.size > 0) {
    for (const id of retainedIds) {
      if (!nextById.has(id)) {
        const existing = prevById.get(id);
        if (existing) nextById.set(id, existing);
      }
    }
  }
  return sortTeamGroups(Array.from(nextById.values()));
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

export function formatTeamClockTime(
  iso?: string | null,
  ownerTimezone?: string | null,
): string {
  const parsed = parseRfc3339(iso);
  if (!parsed) return '';
  const tz = resolveOwnerTimeZone(ownerTimezone);
  if (tz) {
    let fmt = clockTimeFormatterCache.get(tz);
    if (!fmt) {
      fmt = new Intl.DateTimeFormat('en-GB', {
        timeZone: tz,
        hour: '2-digit',
        minute: '2-digit',
        hourCycle: 'h23',
      });
      clockTimeFormatterCache.set(tz, fmt);
    }
    const parts = fmt.formatToParts(new Date(parsed.ms));
    let hh = '';
    let mm = '';
    for (const part of parts) {
      if (part.type === 'hour') hh = part.value === '24' ? '00' : part.value;
      else if (part.type === 'minute') mm = part.value;
    }
    if (hh && mm) return `${hh.padStart(2, '0')}:${mm.padStart(2, '0')}`;
  }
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

export interface FormattedTeamActionError {
  userMessage: string;
  rawDetail: string;
}

export function formatTeamActionError(err: unknown): FormattedTeamActionError {
  if (err instanceof AuraApiError) {
    const code = (err.code || '').trim().toLowerCase();
    const rawDetail = [err.code, err.message].filter(Boolean).join(': ');
    let userMessage = 'Something went wrong. Try again.';
    switch (code) {
      case 'staff_group_paused':
        userMessage = 'Paused at its limit. Allow more or finish first.';
        break;
      case 'staff_group_closed':
        userMessage = 'This work has already finished.';
        break;
      case 'staff_task_not_messageable':
        userMessage = 'This part cannot take new notes.';
        break;
      case 'staff_check_required':
        userMessage = 'Changes need a check first.';
        break;
      case 'approval_expired':
      case 'clarification_expired':
        userMessage = 'That request expired.';
        break;
      case 'rate_limited':
        userMessage = 'Too many requests. Try again in a moment.';
        break;
      case 'unauthorized':
        userMessage = 'Sign in again to continue.';
        break;
      case 'staff_unavailable':
      case 'operation_not_exposed':
      case 'unavailable':
        userMessage = 'Not available right now.';
        break;
      case 'staff_permission_denied':
        userMessage = 'Not allowed.';
        break;
      case 'staff_group_not_found':
      case 'staff_not_found':
      case 'not_found':
        userMessage = 'No longer available.';
        break;
      case 'conflict':
        userMessage = 'Already updated. Try again.';
        break;
      default:
        if (err.status === 409) userMessage = 'Already updated. Try again.';
        else if (err.status === 404) userMessage = 'No longer available.';
        else if (err.status === 401 || err.status === 403) userMessage = 'Not allowed.';
        break;
    }
    return { userMessage, rawDetail };
  }
  return {
    userMessage: 'Something went wrong. Try again.',
    rawDetail: err instanceof Error ? err.message.trim() : 'unknown error',
  };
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
