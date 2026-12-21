import type {
  ClientErrorBreadcrumb,
  ClientErrorKind,
  ClientErrorPlatform,
  ClientErrorReport,
  ClientErrorSeverity,
  PendingDesktopCrash,
} from '../api/types';

const MAX_BREADCRUMBS = 15;
const MAX_BATCH_EVENTS = 10;
const DEDUPE_WINDOW_MS = 10_000;
const MAX_DEDUPE_ENTRIES = 100;
const MAX_TITLE_LEN = 240;
const MAX_MESSAGE_LEN = 1024;
const MAX_STACK_LEN = 8192;
const MAX_BREADCRUMB_MSG_LEN = 200;

interface TelemetryTransport {
  reportClientErrors(events: ClientErrorReport[]): Promise<unknown>;
  bridge?: {
    mode: 'web' | 'tauri';
    peekPendingCrash?: () => Promise<PendingDesktopCrash | null>;
    clearPendingCrash?: () => Promise<void>;
  };
}

let activeTransport: TelemetryTransport | null = null;
const breadcrumbs: ClientErrorBreadcrumb[] = [];
const dedupeTimestamps = new Map<string, number>();

export function detectClientPlatform(): ClientErrorPlatform {
  if (typeof window !== 'undefined') {
    const win = window as unknown as { __TAURI_INTERNALS__?: unknown };
    if (win.__TAURI_INTERNALS__) {
      return 'desktop';
    }
  }
  return 'web';
}

export function scrubTelemetryText(input: string, maxLen = MAX_MESSAGE_LEN): string {
  if (!input) return '';
  let out = input.replace(/[\u0000-\u0008\u000B\u000C\u000E-\u001F\u007F\u202A-\u202E\u2066-\u2069]/g, '');
  out = out.replace(
    /(authorization|cookie|set-cookie|x-api-key|x-goog-api-key|x-aura-csrf)\s*[:=]\s*\S+(?:\s+\S+)?/gi,
    '$1: [REDACTED]',
  );
  out = out.replace(/\b(Bearer|Bot)\s+[A-Za-z0-9._~+/-]{8,}=*/gi, '$1 [REDACTED]');
  out = out.replace(/\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b/g, '[REDACTED_JWT]');
  out = out.replace(/\b(sk-[A-Za-z0-9_-]{16,}|gh[pousr]_[A-Za-z0-9]{20,}|AIza[0-9A-Za-z_-]{20,}|xox[baprs]-[0-9A-Za-z-]{16,}|AKIA[0-9A-Z]{16})\b/g, '[REDACTED_KEY]');
  out = out.replace(/([?&](?:token|access_token|api_key|key|secret|password|auth|sig|signature)=)[^&\s]+/gi, '$1[REDACTED]');
  out = out.replace(/[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}/g, '[email]');
  out = out.replace(/\/home\/[^/\s]+\//g, '/home/[user]/');
  out = out.replace(/\/Users\/[^/\s]+\//g, '/Users/[user]/');
  out = out.replace(/C:\\Users\\[^\\\s]+\\/gi, 'C:\\Users\\[user]\\');
  if (out.length > maxLen) {
    out = out.slice(0, maxLen);
  }
  return out;
}

export function scrubRoutePath(raw?: string): string {
  if (!raw) return '';
  const withoutQuery = raw.split(/[?#]/)[0] || '';
  return scrubTelemetryText(withoutQuery, 160);
}

export function addTelemetryBreadcrumb(category: string, message: string): void {
  const entry: ClientErrorBreadcrumb = {
    ts: new Date().toISOString(),
    category: scrubTelemetryText(category, 32) || 'ui',
    message: scrubTelemetryText(message, MAX_BREADCRUMB_MSG_LEN),
  };
  breadcrumbs.push(entry);
  if (breadcrumbs.length > MAX_BREADCRUMBS) {
    breadcrumbs.splice(0, breadcrumbs.length - MAX_BREADCRUMBS);
  }
}

export function getTelemetryBreadcrumbs(): ClientErrorBreadcrumb[] {
  return breadcrumbs.slice();
}

export function resetTelemetryStateForTests(): void {
  breadcrumbs.length = 0;
  dedupeTimestamps.clear();
  activeTransport = null;
}

export function attachTelemetryClient(client: TelemetryTransport | null): void {
  activeTransport = client;
}

function buildClientDedupeKey(report: ClientErrorReport): string {
  return [
    report.client_platform,
    report.kind,
    report.component || '',
    report.error_code || '',
    report.title.slice(0, 120),
  ].join('|');
}

function isDuplicateEvent(key: string, nowMs: number): boolean {
  const prev = dedupeTimestamps.get(key);
  if (prev !== undefined && nowMs - prev < DEDUPE_WINDOW_MS) {
    return true;
  }
  if (dedupeTimestamps.size >= MAX_DEDUPE_ENTRIES) {
    const oldestKey = dedupeTimestamps.keys().next().value;
    if (oldestKey !== undefined) {
      dedupeTimestamps.delete(oldestKey);
    }
  }
  dedupeTimestamps.set(key, nowMs);
  return false;
}

export function buildScrubbedReport(input: {
  kind: ClientErrorKind;
  severity: ClientErrorSeverity;
  title: string;
  message: string;
  component?: string;
  error_code?: string;
  route_or_screen?: string;
  http_status?: number;
  operation_id?: string;
  stack_trace?: string;
  request_id?: string;
  client_platform?: ClientErrorPlatform;
  app_version?: string;
  os_version?: string;
}): ClientErrorReport {
  const currentRoute =
    input.route_or_screen ?? (typeof window !== 'undefined' ? window.location.pathname : '');
  const title = scrubTelemetryText(input.title || 'Client Error', MAX_TITLE_LEN) || 'Client Error';
  const message = scrubTelemetryText(input.message || title, MAX_MESSAGE_LEN);
  const stack = input.stack_trace ? scrubTelemetryText(input.stack_trace, MAX_STACK_LEN) : undefined;
  return {
    client_platform: input.client_platform || detectClientPlatform(),
    kind: input.kind,
    severity: input.severity,
    title,
    message,
    component: input.component ? scrubTelemetryText(input.component, 128) : undefined,
    error_code: input.error_code ? scrubTelemetryText(input.error_code, 64) : undefined,
    route_or_screen: scrubRoutePath(currentRoute),
    app_version: input.app_version ? scrubTelemetryText(input.app_version, 64) : undefined,
    os_version: input.os_version ? scrubTelemetryText(input.os_version, 64) : undefined,
    http_status: input.http_status,
    operation_id: input.operation_id ? scrubTelemetryText(input.operation_id, 128) : undefined,
    stack_trace: stack,
    breadcrumbs: getTelemetryBreadcrumbs(),
    request_id: input.request_id ? scrubTelemetryText(input.request_id, 64) : undefined,
  };
}

export async function reportClientError(
  input: Parameters<typeof buildScrubbedReport>[0],
  opts?: { bypassDedupe?: boolean; nowMs?: number },
): Promise<boolean> {
  const report = buildScrubbedReport(input);
  const nowMs = opts?.nowMs ?? Date.now();
  const dedupeKey = buildClientDedupeKey(report);
  if (!opts?.bypassDedupe && isDuplicateEvent(dedupeKey, nowMs)) {
    return false;
  }

  try {
    if (activeTransport) {
      await activeTransport.reportClientErrors([report].slice(0, MAX_BATCH_EVENTS));
      return true;
    }
    if (typeof fetch === 'function') {
      await fetch('/v1/app/diagnostics/client-errors', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        credentials: 'include',
        keepalive: true,
        body: JSON.stringify({ events: [report] }),
      });
      return true;
    }
  } catch {
    return false;
  }
  return false;
}

export function reportApiFailure(params: {
  path: string;
  status: number;
  code: string;
  message: string;
  operationId?: string;
}): void {
  if (params.path.startsWith('/v1/app/diagnostics/client-errors')) {
    return;
  }
  if (params.status < 500 && !params.operationId) {
    return;
  }
  const cleanPath = scrubRoutePath(params.path);
  void reportClientError({
    kind: params.operationId ? 'operation_error' : 'api_error',
    severity: params.status >= 500 ? 'error' : 'warn',
    title: `${params.operationId ? 'Operation' : 'API'} ${params.status} ${cleanPath}`,
    message: params.message,
    component: params.operationId || cleanPath,
    error_code: params.code,
    http_status: params.status,
    operation_id: params.operationId,
  });
}

export async function flushPendingDesktopCrash(client: TelemetryTransport): Promise<boolean> {
  const bridgePeek = client.bridge?.peekPendingCrash;
  const bridgeClear = client.bridge?.clearPendingCrash;
  const win =
    typeof window !== 'undefined'
      ? (window as unknown as {
          __TAURI_INTERNALS__?: { invoke: <T>(cmd: string, args?: Record<string, unknown>) => Promise<T> };
        })
      : null;
  const tauriInternals = win?.__TAURI_INTERNALS__;
  if (!bridgePeek && !tauriInternals) return false;
  try {
    const crash = bridgePeek
      ? await bridgePeek()
      : tauriInternals
        ? await tauriInternals.invoke<PendingDesktopCrash | null>('diagnostics_peek_pending_crash')
        : null;
    if (!crash || !crash.title) {
      return false;
    }
    const report = buildScrubbedReport({
      client_platform: 'desktop',
      kind: 'rust_panic',
      severity: 'fatal',
      title: crash.title,
      message: crash.message || crash.title,
      component: crash.component || 'desktop_shell',
      app_version: crash.app_version,
      os_version: crash.os_version,
      stack_trace: crash.stack_trace,
    });
    await client.reportClientErrors([report]);
    if (bridgeClear) {
      await bridgeClear();
    } else if (tauriInternals) {
      await tauriInternals.invoke('diagnostics_clear_pending_crash');
    }
    return true;
  } catch {
    return false;
  }
}

export function installGlobalTelemetry(client: TelemetryTransport): () => void {
  attachTelemetryClient(client);
  void flushPendingDesktopCrash(client);

  if (typeof window === 'undefined') {
    return () => undefined;
  }

  const onWindowError = (event: ErrorEvent) => {
    const err = event.error instanceof Error ? event.error : null;
    void reportClientError({
      kind: 'uncaught_exception',
      severity: 'fatal',
      title: err?.name ? `${err.name}: ${event.message || err.message}` : event.message || 'Uncaught window error',
      message: err?.message || event.message || 'Uncaught runtime exception',
      component: event.filename ? scrubRoutePath(event.filename) : 'window',
      stack_trace: err?.stack,
    });
  };

  const onUnhandledRejection = (event: PromiseRejectionEvent) => {
    const reason = event.reason;
    const isErr = reason instanceof Error;
    const msg = isErr ? reason.message : typeof reason === 'string' ? reason : 'Unhandled promise rejection';
    void reportClientError({
      kind: 'uncaught_exception',
      severity: 'error',
      title: isErr && reason.name ? `${reason.name}: ${msg}` : msg,
      message: msg,
      component: 'promise_rejection',
      stack_trace: isErr ? reason.stack : undefined,
    });
  };

  window.addEventListener('error', onWindowError);
  window.addEventListener('unhandledrejection', onUnhandledRejection);

  return () => {
    window.removeEventListener('error', onWindowError);
    window.removeEventListener('unhandledrejection', onUnhandledRejection);
  };
}
