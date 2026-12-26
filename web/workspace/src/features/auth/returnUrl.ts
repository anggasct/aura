export const PASSKEY_HINT_STORAGE_KEY = 'aura.passkey_hint';
export const PASSKEY_PROMPT_DISMISSED_STORAGE_KEY = 'aura.passkey_prompt_dismissed_at';
export const RETURN_URL_STORAGE_KEY = 'aura.return_url';
export const AUTH_NOTICE_STORAGE_KEY = 'aura.auth_notice';

const PASSKEY_PROMPT_COOLDOWN_MS = 30 * 24 * 60 * 60 * 1000;
const CONTROL_CHAR_RE = /[\u0000-\u001f\u007f]/;
const SCHEME_PREFIX_RE = /(?:^|\/)(?:https?|javascript|data|vbscript|file|blob):/i;
const BANNED_AUTH_COPY_RE =
  /\b(?:session|sessions|cookie|cookies|token|tokens|passkey|passkeys|cli|station|stations|httponly)\b/i;
const DISALLOWED_RETURN_PREFIXES = ['/login', '/pair', '/setup'];

export interface StoredAuthNotice {
  kind: 'revoked' | 'expired';
  by_device_label?: string;
  revoked_at?: string;
}

export function sanitizeReturnUrl(raw: string | null | undefined): string {
  if (!raw || typeof raw !== 'string') {
    return '/';
  }
  const trimmed = raw.trim();
  if (!trimmed || CONTROL_CHAR_RE.test(trimmed)) {
    return '/';
  }
  if (!trimmed.startsWith('/') || trimmed.startsWith('//') || trimmed.startsWith('/\\')) {
    return '/';
  }
  if (trimmed.includes('\\')) {
    return '/';
  }
  let decoded = trimmed;
  try {
    decoded = decodeURIComponent(trimmed);
  } catch {
    return '/';
  }
  if (
    CONTROL_CHAR_RE.test(decoded) ||
    decoded.includes('\\') ||
    decoded.startsWith('//') ||
    decoded.startsWith('/\\') ||
    SCHEME_PREFIX_RE.test(trimmed) ||
    SCHEME_PREFIX_RE.test(decoded)
  ) {
    return '/';
  }
  try {
    const parsed = new URL(trimmed, 'https://aura.invalid');
    if (parsed.origin !== 'https://aura.invalid') {
      return '/';
    }
    if (!parsed.pathname.startsWith('/') || parsed.pathname.startsWith('//') || parsed.pathname.includes('\\')) {
      return '/';
    }
    const lowerPath = parsed.pathname.toLowerCase();
    for (const prefix of DISALLOWED_RETURN_PREFIXES) {
      if (lowerPath === prefix || lowerPath.startsWith(`${prefix}/`)) {
        return '/';
      }
    }
    const result = `${parsed.pathname}${parsed.search}${parsed.hash}`;
    if (!result.startsWith('/') || result.startsWith('//') || result.includes('\\')) {
      return '/';
    }
    const recheck = new URL(result, 'https://aura.invalid');
    if (recheck.origin !== 'https://aura.invalid') {
      return '/';
    }
    return result;
  } catch {
    return '/';
  }
}

export function captureReturnUrlFromWindow(): string {
  if (typeof window === 'undefined') {
    return '/';
  }
  const current = `${window.location.pathname || '/'}${window.location.search || ''}${window.location.hash || ''}`;
  const safe = sanitizeReturnUrl(current);
  if (safe !== '/') {
    try {
      window.sessionStorage?.setItem(RETURN_URL_STORAGE_KEY, safe);
    } catch {
    }
  }
  return safe;
}

export function peekReturnUrl(): string {
  if (typeof window === 'undefined') {
    return '/';
  }
  try {
    return sanitizeReturnUrl(window.sessionStorage?.getItem(RETURN_URL_STORAGE_KEY));
  } catch {
    return '/';
  }
}

export function consumeReturnUrl(): string {
  const safe = peekReturnUrl();
  if (typeof window !== 'undefined') {
    try {
      window.sessionStorage?.removeItem(RETURN_URL_STORAGE_KEY);
    } catch {
    }
  }
  return safe;
}

export function hasPasskeyHint(): boolean {
  if (typeof window === 'undefined') {
    return false;
  }
  try {
    return window.localStorage?.getItem(PASSKEY_HINT_STORAGE_KEY) === '1';
  } catch {
    return false;
  }
}

export function setPasskeyHint(): void {
  if (typeof window === 'undefined') {
    return;
  }
  try {
    window.localStorage?.setItem(PASSKEY_HINT_STORAGE_KEY, '1');
  } catch {
  }
}

export function clearPasskeyHint(): void {
  if (typeof window === 'undefined') {
    return;
  }
  try {
    window.localStorage?.removeItem(PASSKEY_HINT_STORAGE_KEY);
  } catch {
  }
}

export function isPasskeyPromptDismissed(nowMs = Date.now()): boolean {
  if (typeof window === 'undefined') {
    return false;
  }
  try {
    const raw = window.localStorage?.getItem(PASSKEY_PROMPT_DISMISSED_STORAGE_KEY);
    if (!raw) {
      return false;
    }
    const parsed = Number(raw);
    if (!Number.isFinite(parsed) || parsed <= 0) {
      return false;
    }
    return nowMs - parsed < PASSKEY_PROMPT_COOLDOWN_MS;
  } catch {
    return false;
  }
}

export function dismissPasskeyPrompt(nowMs = Date.now()): void {
  if (typeof window === 'undefined') {
    return;
  }
  try {
    window.localStorage?.setItem(PASSKEY_PROMPT_DISMISSED_STORAGE_KEY, String(nowMs));
  } catch {
  }
}

export function saveAuthNotice(notice: StoredAuthNotice): void {
  if (typeof window === 'undefined') {
    return;
  }
  try {
    window.sessionStorage?.setItem(AUTH_NOTICE_STORAGE_KEY, JSON.stringify(notice));
  } catch {
  }
}

export function readAuthNotice(): StoredAuthNotice | null {
  if (typeof window === 'undefined') {
    return null;
  }
  try {
    const raw = window.sessionStorage?.getItem(AUTH_NOTICE_STORAGE_KEY);
    if (!raw) {
      return null;
    }
    const parsed = JSON.parse(raw) as Partial<StoredAuthNotice>;
    if (parsed.kind !== 'revoked' && parsed.kind !== 'expired') {
      return null;
    }
    return {
      kind: parsed.kind,
      by_device_label: typeof parsed.by_device_label === 'string' ? parsed.by_device_label : undefined,
      revoked_at: typeof parsed.revoked_at === 'string' ? parsed.revoked_at : undefined,
    };
  } catch {
    return null;
  }
}

export function clearAuthNotice(): void {
  if (typeof window === 'undefined') {
    return;
  }
  try {
    window.sessionStorage?.removeItem(AUTH_NOTICE_STORAGE_KEY);
  } catch {
  }
}

export function formatRevokedNotice(notice: StoredAuthNotice | null): string | null {
  if (!notice) {
    return null;
  }
  if (notice.kind === 'expired') {
    return 'Your sign-in ended.';
  }
  const where = notice.by_device_label?.trim();
  const when = formatNoticeTime(notice.revoked_at);
  if (where && when) {
    return `You were signed out from ${where}, ${when}.`;
  }
  if (where) {
    return `You were signed out from ${where}.`;
  }
  return 'You were signed out from another device.';
}

function formatNoticeTime(raw?: string): string {
  if (!raw) {
    return '';
  }
  const parsed = Date.parse(raw);
  if (!Number.isFinite(parsed)) {
    return '';
  }
  try {
    return new Intl.DateTimeFormat(undefined, {
      dateStyle: 'medium',
      timeStyle: 'short',
    }).format(new Date(parsed));
  } catch {
    return '';
  }
}

export function computeSkewSafeDurationSeconds(
  expiresInSeconds: number | undefined,
  expiresAt: string | undefined,
  serverTime: string | undefined,
  fallbackSeconds: number,
  nowMs = Date.now(),
): number {
  if (typeof expiresInSeconds === 'number' && Number.isFinite(expiresInSeconds) && expiresInSeconds > 0) {
    return Math.ceil(expiresInSeconds);
  }
  if (expiresAt && serverTime) {
    const expMs = Date.parse(expiresAt);
    const srvMs = Date.parse(serverTime);
    if (Number.isFinite(expMs) && Number.isFinite(srvMs)) {
      return Math.max(0, Math.ceil((expMs - srvMs) / 1000));
    }
  }
  if (expiresAt) {
    const expMs = Date.parse(expiresAt);
    if (Number.isFinite(expMs) && expMs > nowMs) {
      return Math.max(0, Math.ceil((expMs - nowMs) / 1000));
    }
  }
  return fallbackSeconds;
}

export function formatPlainWhere(whereKind: string | undefined): string {
  return whereKind === 'home' ? 'from your home network' : 'from outside your home';
}

export function formatTechnicalWhereNote(whereKind: string | undefined): string {
  switch (whereKind) {
    case 'home':
      return 'Private/local network address verified with no untrusted proxy headers.';
    case 'outside':
      return 'Public network address outside your local network.';
    default:
      return 'Network origin could not be verified as local (unverified proxy or indirect path).';
  }
}

export function formatRetryDuration(seconds: number): string {
  const clamped = Math.max(1, Math.ceil(seconds));
  if (clamped < 60) {
    return `${clamped} second${clamped === 1 ? '' : 's'}`;
  }
  const mins = Math.ceil(clamped / 60);
  return `${mins} minute${mins === 1 ? '' : 's'}`;
}

export function sanitizeAuthError(err: unknown, fallback: string): string {
  const raw = typeof err === 'string' ? err.trim() : err instanceof Error ? err.message.trim() : '';
  if (!raw) {
    return fallback;
  }
  if (/cancelled|canceled|abort/i.test(raw) && /passkey|webauthn|credential|fingerprint/i.test(raw)) {
    return 'Fingerprint confirmation was cancelled.';
  }
  if (BANNED_AUTH_COPY_RE.test(raw)) {
    return fallback;
  }
  return raw;
}
