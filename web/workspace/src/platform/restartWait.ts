import type { AuraWorkspaceClient } from '../api/client';
import { generateRandomHex } from './crypto';

export const RESTART_POLL_INTERVAL_MS = 2_000;
export const RESTART_TIMEOUT_MS = 60_000;
export const RESTART_LATE_MESSAGE = "Aura hasn't come back yet";

export interface RestartProbeResult {
  reachable: boolean;
  bootId: string | null;
}

export type WaitForServerRestartResult =
  | { status: 'restarted'; bootId: string | null }
  | { status: 'timed_out' }
  | { status: 'cancelled' };

export interface WaitForServerRestartOptions {
  previousBootId: string | null;
  probe: () => Promise<RestartProbeResult>;
  intervalMs?: number;
  timeoutMs?: number;
  signal?: AbortSignal;
  now?: () => number;
  sleep?: (ms: number, signal?: AbortSignal) => Promise<void>;
}

export async function fetchCurrentBootId(
  client: Pick<AuraWorkspaceClient, 'getIdentity'>,
): Promise<string | null> {
  try {
    const proof = await client.getIdentity(generateRandomHex(16));
    const trimmed = proof.boot_id?.trim() ?? '';
    return trimmed.length > 0 ? trimmed : null;
  } catch {
    return null;
  }
}

export async function probeServerBootId(
  client: Pick<AuraWorkspaceClient, 'getIdentity'>,
): Promise<RestartProbeResult> {
  try {
    const proof = await client.getIdentity(generateRandomHex(16));
    const trimmed = proof.boot_id?.trim() ?? '';
    return {
      reachable: true,
      bootId: trimmed.length > 0 ? trimmed : null,
    };
  } catch {
    return { reachable: false, bootId: null };
  }
}

function abortableSleep(ms: number, signal?: AbortSignal): Promise<void> {
  if (signal?.aborted) {
    return Promise.resolve();
  }
  return new Promise<void>((resolve) => {
    const onAbort = () => {
      clearTimeout(timer);
      resolve();
    };
    const timer = setTimeout(() => {
      signal?.removeEventListener('abort', onAbort);
      resolve();
    }, ms);
    signal?.addEventListener('abort', onAbort, { once: true });
  });
}

export async function waitForServerRestart(
  options: WaitForServerRestartOptions,
): Promise<WaitForServerRestartResult> {
  const intervalMs = options.intervalMs ?? RESTART_POLL_INTERVAL_MS;
  const timeoutMs = options.timeoutMs ?? RESTART_TIMEOUT_MS;
  const now = options.now ?? (() => Date.now());
  const sleep = options.sleep ?? abortableSleep;
  const signal = options.signal;

  const startedAt = now();
  let baselineBootId = options.previousBootId?.trim() || null;
  let sawUnreachable = false;

  while (true) {
    if (signal?.aborted) {
      return { status: 'cancelled' };
    }
    const elapsedBeforeSleep = now() - startedAt;
    if (elapsedBeforeSleep >= timeoutMs) {
      return { status: 'timed_out' };
    }
    const waitMs = Math.min(intervalMs, timeoutMs - elapsedBeforeSleep);
    await sleep(waitMs, signal);
    if (signal?.aborted) {
      return { status: 'cancelled' };
    }

    let result: RestartProbeResult;
    try {
      result = await options.probe();
    } catch {
      result = { reachable: false, bootId: null };
    }

    if (signal?.aborted) {
      return { status: 'cancelled' };
    }

    if (!result.reachable) {
      sawUnreachable = true;
    } else if (baselineBootId !== null) {
      if (result.bootId !== null && result.bootId !== baselineBootId) {
        return { status: 'restarted', bootId: result.bootId };
      }
    } else if (sawUnreachable) {
      return { status: 'restarted', bootId: result.bootId };
    } else if (result.bootId !== null) {
      baselineBootId = result.bootId;
    }

    if (now() - startedAt >= timeoutMs) {
      return { status: 'timed_out' };
    }
  }
}
