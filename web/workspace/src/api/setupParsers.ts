import type {
  AICheckModelItem,
  AICheckResponse,
  AILocalModel,
  AILocalResponse,
  SetupFinishResponse,
  SetupProgressResponse,
} from './types';

function isRecord(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value);
}

function asString(value: unknown, fallback = ''): string {
  return typeof value === 'string' ? value : fallback;
}

function asBoolean(value: unknown, fallback = false): boolean {
  return typeof value === 'boolean' ? value : fallback;
}

function asNumber(value: unknown, fallback = 0): number {
  return typeof value === 'number' && Number.isFinite(value) ? value : fallback;
}

export function parseSetupProgressResponse(raw: unknown): SetupProgressResponse {
  if (!isRecord(raw)) {
    throw new Error('Malformed setup progress response');
  }
  const lockedRaw = Array.isArray(raw.locked) ? raw.locked : [];
  const locked = lockedRaw.filter((entry): entry is string => typeof entry === 'string');
  return {
    needs_ai: asBoolean(raw.needs_ai, false),
    owner_name: asString(raw.owner_name, ''),
    time_zone: asString(raw.time_zone, ''),
    approval_mode: asString(raw.approval_mode, 'auto_safe'),
    config_file: asString(raw.config_file, ''),
    locked,
  };
}

export function parseAILocalResponse(raw: unknown): AILocalResponse {
  if (!isRecord(raw)) {
    throw new Error('Malformed local AI response');
  }
  const rawModels = Array.isArray(raw.models) ? raw.models : [];
  const models: AILocalModel[] = [];
  for (const entry of rawModels) {
    if (!isRecord(entry)) continue;
    const id = asString(entry.id, '').trim();
    if (!id) continue;
    models.push({
      id,
      size_bytes: asNumber(entry.size_bytes, 0),
      tools: asBoolean(entry.tools, false),
      vision: asBoolean(entry.vision, false),
      context_max: asNumber(entry.context_max, 0),
    });
  }
  const state = asString(raw.state, 'absent');
  return {
    state,
    recommended: asString(raw.recommended, ''),
    models,
  };
}

export function parseAICheckResponse(raw: unknown): AICheckResponse {
  if (!isRecord(raw)) {
    throw new Error('Malformed AI check response');
  }
  const rawModels = Array.isArray(raw.models) ? raw.models : [];
  const models: AICheckModelItem[] = [];
  for (const entry of rawModels) {
    if (!isRecord(entry)) continue;
    const id = asString(entry.id, '').trim();
    if (!id) continue;
    const displayName = asString(entry.display_name, '').trim();
    models.push({
      id,
      ...(displayName ? { display_name: displayName } : {}),
      recommended: asBoolean(entry.recommended, false),
      price_known: asBoolean(entry.price_known, false),
    });
  }
  const contextNeeded = typeof raw.context_needed === 'number' && Number.isFinite(raw.context_needed)
    ? raw.context_needed
    : undefined;
  const canGiveMoreRoom = typeof raw.can_give_more_room === 'boolean' ? raw.can_give_more_room : undefined;
  return {
    ok: asBoolean(raw.ok, false),
    problem: asString(raw.problem, ''),
    provider_message: asString(raw.provider_message, ''),
    model: asString(raw.model, ''),
    models,
    reply: asString(raw.reply, ''),
    first_reply_ms: asNumber(raw.first_reply_ms, 0),
    tools_ok: asBoolean(raw.tools_ok, false),
    price_known: asBoolean(raw.price_known, false),
    context_tokens: asNumber(raw.context_tokens, 0),
    ...(contextNeeded !== undefined ? { context_needed: contextNeeded } : {}),
    ...(canGiveMoreRoom !== undefined ? { can_give_more_room: canGiveMoreRoom } : {}),
    local: asBoolean(raw.local, false),
  };
}

export function parseSetupFinishResponse(raw: unknown): SetupFinishResponse {
  if (!isRecord(raw)) {
    throw new Error('Malformed setup finish response');
  }
  return {
    revision: asNumber(raw.revision, 0),
    model: asString(raw.model, ''),
    restarting: asBoolean(raw.restarting, false),
  };
}
