import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { App } from '../App';
import { AuraApiError, AuraWorkspaceClient } from '../api/client';
import type { DesktopProfile, WebBrowserLoginPendingPayload } from '../api/types';
import { BrowserLoginApprovalModal } from '../features/auth/BrowserLoginModal';
import { DesktopProfileConnectScreen } from '../features/auth/DesktopProfileConnectScreen';
import { LoginScreen } from '../features/auth/LoginScreen';
import {
  clearAllEncryptedDrafts,
  clearEncryptedDraft,
  clearInMemoryDraftKey,
  hasStoredEncryptedDraft,
  loadEncryptedDraft,
  saveEncryptedDraft,
  setInMemoryDraftKey,
} from '../features/auth/draftStorage';
import {
  PASSKEY_HINT_STORAGE_KEY,
  PASSKEY_PROMPT_DISMISSED_STORAGE_KEY,
  clearAuthNotice,
  dismissPasskeyPrompt,
  isPasskeyPromptDismissed,
  sanitizeAuthError,
  sanitizeReturnUrl,
  saveAuthNotice,
} from '../features/auth/returnUrl';
import { SessionsSettingsScreen } from '../features/settings/SessionsSettingsScreen';
import { MockRuntimeBridge } from './mockBridge';

const BANNED_COPY_RE = /\b(?:session|sessions|cookie|cookies|token|tokens|passkey|passkeys|cli|station|stations|httponly)\b/i;

function visibleTextOutsideDetails(root: HTMLElement): string {
  const clone = root.cloneNode(true) as HTMLElement;
  for (const details of Array.from(clone.querySelectorAll('details'))) {
    const summary = details.querySelector('summary');
    const summaryText = summary?.textContent || '';
    details.replaceWith(document.createTextNode(summaryText));
  }
  return (clone.textContent || '').replace(/\s+/g, ' ').trim();
}

function assertCopyBanClean(root: HTMLElement, label: string) {
  const text = visibleTextOutsideDetails(root);
  const match = text.match(BANNED_COPY_RE);
  expect(match, `${label} leaked banned word "${match?.[0] || ''}" in: ${text}`).toBeNull();
}

function installMockWebAuthn(opts?: { conditionalAvailable?: boolean }) {
  const bytes = (text: string) => new TextEncoder().encode(text).buffer;
  const mockCreate = vi.fn(
    async () =>
      ({
        id: 'cred_new_1',
        rawId: bytes('cred_new_1'),
        type: 'public-key',
        response: {
          clientDataJSON: bytes('{"type":"webauthn.create"}'),
          attestationObject: bytes('attestation'),
          getTransports: () => ['internal'],
        },
      }) as unknown as PublicKeyCredential,
  );
  const mockGet = vi.fn(
    async () =>
      ({
        id: 'cred_existing_1',
        rawId: bytes('cred_existing_1'),
        type: 'public-key',
        response: {
          clientDataJSON: bytes('{"challenge":"chal_1"}'),
          authenticatorData: bytes('auth_data'),
          signature: bytes('sig_bytes'),
          userHandle: bytes('owner_1'),
        },
      }) as unknown as PublicKeyCredential,
  );

  class MockPublicKeyCredential {
    static isConditionalMediationAvailable = vi.fn(async () => Boolean(opts?.conditionalAvailable));
  }

  vi.stubGlobal('PublicKeyCredential', MockPublicKeyCredential);
  Object.defineProperty(navigator, 'credentials', {
    configurable: true,
    value: { create: mockCreate, get: mockGet },
  });
  return { mockCreate, mockGet };
}

function clearMockWebAuthn() {
  vi.unstubAllGlobals();
  try {
    delete (window as unknown as { PublicKeyCredential?: unknown }).PublicKeyCredential;
  } catch {
    return;
  }
}

const TEST_DRAFT_KEY_B64 = 'AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyA=';

function baseWorkspaceRoutes(overrides?: (path: string, method: string, body: unknown) => unknown) {
  return (path: string, method: string, body: unknown) => {
    const custom = overrides?.(path, method, body);
    if (custom !== undefined) {
      return custom;
    }
    if (path === '/v1/app/web/login-options' && method === 'GET') {
      return {
        initialized: true,
        fingerprint_possible: true,
        stay_days: 30,
        max_days: 180,
        server_time: new Date().toISOString(),
      };
    }
    if (path === '/v1/app/web/draft-key' && method === 'GET') {
      return { key_b64: TEST_DRAFT_KEY_B64, key_version: 1 };
    }
    if (path === '/v1/app/personas') {
      return { default_agent_id: 'main', personas: [{ id: 'main', name: 'Aura', is_default: true }] };
    }
    if (path.startsWith('/v1/app/sessions') && method === 'GET' && !path.includes('/events')) {
      return {
        sessions: [
          {
            id: 'chat_sess_1',
            agent_id: 'main',
            title: 'Test Chat',
            origin: 'app',
            delivery_mode: 'queue',
            created_at: new Date().toISOString(),
            updated_at: new Date().toISOString(),
          },
        ],
        has_more: false,
      };
    }
    if (path.includes('/events')) {
      return { session_id: 'chat_sess_1', events: [], has_more_before: false, oldest_seq: 0, latest_seq: 0 };
    }
    if (path === '/v1/app/commands') return { commands: [], groups: [] };
    if (path === '/v1/app/approvals') return { approvals: [] };
    if (path === '/v1/app/clarifications') return { clarifications: [] };
    if (path === '/v1/app/canvas/panels') return { panels: [] };
    if (path === '/v1/app/node/targets' || path === '/v1/app/nodes/targets') return { targets: [] };
    if (path.startsWith('/v1/app/projects')) return { projects: [], general_session_count: 0 };
    if (path.startsWith('/v1/app/inbox')) return { items: [], needs: 0 };
    if (path.startsWith('/v1/app/workspace/tree')) {
      return { root_label: 'aura', path: '', entries: [], truncated: false };
    }
    return {};
  };
}

describe('Return URL sanitization (open-redirect matrix)', () => {
  it('preserves valid same-origin paths with query and #anchor and rejects open redirects or auth routes', () => {
    expect(sanitizeReturnUrl('/chat/sess_42?tab=diff#line-19')).toBe('/chat/sess_42?tab=diff#line-19');
    expect(sanitizeReturnUrl('/settings/models?view=caps#budget')).toBe('/settings/models?view=caps#budget');
    expect(sanitizeReturnUrl('/inbox/updates')).toBe('/inbox/updates');

    const rejected = [
      '',
      null,
      undefined,
      'https://evil.example/steal',
      'http://evil.example/steal',
      '//evil.example/steal',
      '/\\evil.example/steal',
      '/.//evil.example/steal',
      '/a/..//evil.example/steal',
      '/%2e//evil.example/steal',
      '/%5cevil.example/steal',
      '/chat\\evil',
      '/%2f%2fevil.example/steal',
      'javascript:alert(1)',
      '/javascript:alert(1)',
      'data:text/html,<script>alert(1)</script>',
      '/chat/foo\r\nSet-Cookie: a=1',
      '/chat/foo\tbar',
      '/login',
      '/login?help',
      '/login/extra',
      '/pair',
      '/setup',
      '/setup/step2',
    ];
    for (const payload of rejected) {
      expect(sanitizeReturnUrl(payload), `payload ${String(payload)}`).toBe('/');
    }
  });
});

describe('Encrypted draft storage (AES-256-GCM sessionStorage vs localStorage)', () => {
  beforeEach(() => {
    window.localStorage.clear();
    window.sessionStorage.clear();
    clearInMemoryDraftKey();
  });

  afterEach(() => {
    clearAllEncryptedDrafts();
    window.localStorage.clear();
    window.sessionStorage.clear();
  });

  it('stores ciphertext in sessionStorage only when stay=false, blocks unauthenticated decryption, and restores after key re-import', async () => {
    const imported = await setInMemoryDraftKey('owner_1', TEST_DRAFT_KEY_B64, 1);
    expect(imported).toBe(true);

    const secretText = 'Draft message that must stay encrypted in storage';
    const saved = await saveEncryptedDraft({
      ownerId: 'owner_1',
      chatSessionId: 'chat_1',
      text: secretText,
      stay: false,
      nowMs: 1_700_000_000_000,
    });
    expect(saved).toBe(true);

    const rawSession = window.sessionStorage.getItem('aura.enc_draft.v1:chat_1');
    expect(rawSession).not.toBeNull();
    expect(rawSession).not.toContain(secretText);
    expect(window.localStorage.getItem('aura.enc_draft.v1:chat_1')).toBeNull();
    expect(hasStoredEncryptedDraft(1_700_000_000_000)).toBe(true);

    // Unauthenticated reader (in-memory key cleared) cannot decrypt
    clearInMemoryDraftKey();
    expect(await loadEncryptedDraft({ ownerId: 'owner_1', chatSessionId: 'chat_1' })).toBeNull();
    // Ciphertext remains preserved for post-login recovery
    expect(window.sessionStorage.getItem('aura.enc_draft.v1:chat_1')).not.toBeNull();

    // After re-login with same owner key, draft decrypts cleanly
    await setInMemoryDraftKey('owner_1', TEST_DRAFT_KEY_B64, 1);
    expect(await loadEncryptedDraft({ ownerId: 'owner_1', chatSessionId: 'chat_1' })).toBe(secretText);

    // AAD binds to chatSessionId: copying ciphertext under another chat ID fails decryption and purges
    window.sessionStorage.setItem('aura.enc_draft.v1:chat_other', rawSession!);
    expect(await loadEncryptedDraft({ ownerId: 'owner_1', chatSessionId: 'chat_other' })).toBeNull();
    expect(window.sessionStorage.getItem('aura.enc_draft.v1:chat_other')).toBeNull();
  });

  it('stores ciphertext in localStorage with 24h TTL when stay=true and wipes everything on Sign Out', async () => {
    await setInMemoryDraftKey('owner_1', TEST_DRAFT_KEY_B64, 1);
    const t0 = 1_700_000_000_000;
    const saved = await saveEncryptedDraft({
      ownerId: 'owner_1',
      chatSessionId: 'chat_stay',
      text: 'Longer draft for own computer',
      stay: true,
      nowMs: t0,
    });
    expect(saved).toBe(true);
    expect(window.localStorage.getItem('aura.enc_draft.v1:chat_stay')).not.toBeNull();
    expect(window.sessionStorage.getItem('aura.enc_draft.v1:chat_stay')).toBeNull();

    // Valid before 24h
    expect(
      await loadEncryptedDraft({
        ownerId: 'owner_1',
        chatSessionId: 'chat_stay',
        nowMs: t0 + 23 * 3_600_000,
      }),
    ).toBe('Longer draft for own computer');

    // Expired after 24h
    expect(
      await loadEncryptedDraft({
        ownerId: 'owner_1',
        chatSessionId: 'chat_stay',
        nowMs: t0 + 24 * 3_600_000 + 1,
      }),
    ).toBeNull();
    expect(window.localStorage.getItem('aura.enc_draft.v1:chat_stay')).toBeNull();

    // Re-save and verify Sign Out wipe
    await saveEncryptedDraft({
      ownerId: 'owner_1',
      chatSessionId: 'chat_wipe',
      text: 'Must disappear on sign out',
      stay: true,
      nowMs: t0,
    });
    clearAllEncryptedDrafts();
    expect(window.localStorage.getItem('aura.enc_draft.v1:chat_wipe')).toBeNull();
    expect(hasStoredEncryptedDraft(t0)).toBe(false);
  });
});

describe('LoginScreen v2 states, ordering, mobile web, renewal cap, clock skew, and copy ban', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2026-12-26T12:00:00.000Z'));
    window.history.replaceState({}, '', '/login');
    window.localStorage.clear();
    window.sessionStorage.clear();
    clearAuthNotice();
    clearAllEncryptedDrafts();
    clearMockWebAuthn();
  });

  afterEach(() => {
    vi.useRealTimers();
    window.localStorage.clear();
    window.sessionStorage.clear();
    clearAuthNotice();
    clearAllEncryptedDrafts();
    clearMockWebAuthn();
  });

  it('omits Fingerprint button when fingerprint_possible is false and shows plain insecure-origin guidance', async () => {
    installMockWebAuthn({ conditionalAvailable: false });
    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/web/login-options') {
        return {
          initialized: true,
          fingerprint_possible: false,
          stay_days: 30,
          max_days: 180,
          server_time: new Date().toISOString(),
        };
      }
      if (path === '/v1/app/web/qr-login/start' && method === 'POST') {
        return {
          login_id: 'qr_insec_1',
          poll_token: 'poll_insec_1',
          qr_uri: 'https://go.aura.sh/p#mode=web-login&id=qr_insec_1&fp=sha256:abcd',
          verification_code: '47',
          expires_at: new Date(Date.now() + 180_000).toISOString(),
          expires_in_seconds: 180,
          server_time: new Date().toISOString(),
        };
      }
      return {};
    });

    const { container } = render(
      <LoginScreen
        client={new AuraWorkspaceClient(bridge)}
        onAuthenticated={vi.fn(async () => undefined)}
        onNavigate={vi.fn()}
      />,
    );

    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(screen.queryByTestId('fingerprint-login-btn')).not.toBeInTheDocument();
    expect(screen.getByTestId('insecure-origin-notice')).toBeInTheDocument();
    fireEvent.click(screen.getByTestId('insecure-show-me-how-btn'));
    expect(screen.getByText(/HTTPS or directly on this computer/i)).toBeInTheDocument();
    assertCopyBanClean(container, 'LoginScreen insecure origin');
  });

  it('orders Fingerprint first when aura.passkey_hint=1 and QR first otherwise', async () => {
    installMockWebAuthn({ conditionalAvailable: false });
    const makeBridge = () =>
      new MockRuntimeBridge((path, method) => {
        if (path === '/v1/app/web/login-options') {
          return {
            initialized: true,
            fingerprint_possible: true,
            stay_days: 30,
            max_days: 180,
            server_time: new Date().toISOString(),
          };
        }
        if (path === '/v1/app/web/qr-login/start' && method === 'POST') {
          return {
            login_id: 'qr_ord_1',
            poll_token: 'poll_ord_1',
            qr_uri: 'aura://web-login?id=qr_ord_1&fp=sha256:abcd',
            verification_code: '29',
            expires_at: new Date(Date.now() + 180_000).toISOString(),
            expires_in_seconds: 180,
            server_time: new Date().toISOString(),
          };
        }
        return {};
      });

    // Without hint: QR first, stay unchecked by default
    const first = render(
      <LoginScreen
        client={new AuraWorkspaceClient(makeBridge())}
        onAuthenticated={vi.fn(async () => undefined)}
        onNavigate={vi.fn()}
      />,
    );
    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });
    const qrPanel1 = screen.getByTestId('login-qr-panel');
    const fpBlock1 = screen.getByTestId('fingerprint-login-block');
    expect(Boolean(qrPanel1.compareDocumentPosition(fpBlock1) & Node.DOCUMENT_POSITION_FOLLOWING)).toBe(true);
    expect((screen.getByTestId('stay-signed-in-checkbox') as HTMLInputElement).checked).toBe(false);
    assertCopyBanClean(first.container, 'LoginScreen QR-first');
    first.unmount();

    // With hint: Fingerprint first, stay checked by default
    window.localStorage.setItem(PASSKEY_HINT_STORAGE_KEY, '1');
    const second = render(
      <LoginScreen
        client={new AuraWorkspaceClient(makeBridge())}
        onAuthenticated={vi.fn(async () => undefined)}
        onNavigate={vi.fn()}
      />,
    );
    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });
    const qrPanel2 = screen.getByTestId('login-qr-panel');
    const fpBlock2 = screen.getByTestId('fingerprint-login-block');
    expect(Boolean(fpBlock2.compareDocumentPosition(qrPanel2) & Node.DOCUMENT_POSITION_FOLLOWING)).toBe(true);
    expect((screen.getByTestId('stay-signed-in-checkbox') as HTMLInputElement).checked).toBe(true);
    assertCopyBanClean(second.container, 'LoginScreen Fingerprint-first');
    second.unmount();
  });

  it('renders mobile web app-first SignInHp view without starting self-QR and lets user sign in inline', async () => {
    installMockWebAuthn({ conditionalAvailable: false });
    const bridge = new MockRuntimeBridge((path) => {
      if (path === '/v1/app/web/login-options') {
        return {
          initialized: true,
          fingerprint_possible: true,
          stay_days: 30,
          max_days: 180,
          server_time: new Date().toISOString(),
        };
      }
      return {};
    });

    const { container } = render(
      <LoginScreen
        client={new AuraWorkspaceClient(bridge)}
        onAuthenticated={vi.fn(async () => undefined)}
        onNavigate={vi.fn()}
        mobileViewportOverride
      />,
    );
    await act(async () => {
      await Promise.resolve();
    });

    expect(screen.getByTestId('login-mobile-browser-screen')).toBeInTheDocument();
    expect(screen.getByTestId('open-aura-app-btn')).toBeInTheDocument();
    expect(screen.getByTestId('get-aura-app-link')).toBeInTheDocument();
    expect(bridge.calls.some((c) => c.path === '/v1/app/web/qr-login/start')).toBe(false);

    fireEvent.click(screen.getByTestId('mobile-signin-here-btn'));
    expect(screen.getByTestId('mobile-inline-signin')).toBeInTheDocument();
    expect(screen.getByTestId('fingerprint-login-btn')).toBeInTheDocument();
    assertCopyBanClean(container, 'SignInHp mobile web');
  });

  it('auto-renews QR up to 10 times with 15s overlap polling and pauses with Show a new code', async () => {
    let starts = 0;
    let approveOutgoing = false;
    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/web/login-options') {
        return {
          initialized: true,
          fingerprint_possible: false,
          stay_days: 30,
          max_days: 180,
          server_time: new Date().toISOString(),
        };
      }
      if (path === '/v1/app/web/qr-login/start' && method === 'POST') {
        starts += 1;
        return {
          login_id: `qr_ren_${starts}`,
          poll_token: `poll_ren_${starts}`,
          qr_uri: `aura://web-login?id=qr_ren_${starts}&fp=sha256:abcd`,
          verification_code: String(10 + starts),
          expires_at: new Date(Date.now() + 30_000).toISOString(),
          expires_in_seconds: 30,
          server_time: new Date().toISOString(),
        };
      }
      if (path.endsWith('/status')) {
        if (approveOutgoing && path.includes('qr_ren_1')) {
          return {
            login_id: 'qr_ren_1',
            state: 'claimed',
            session: {
              session_id: 'sess_overlap',
              device_id: 'dev_overlap',
              owner_id: 'owner_1',
              device_name: 'Chrome',
              platform: 'web',
              capabilities: ['chat'],
              csrf_token: 'csrf_ov',
              stay: false,
              passkey_enrolled: false,
            },
          };
        }
        return { state: 'pending' };
      }
      return {};
    });

    const onAuthenticated = vi.fn(async () => undefined);
    const { container, unmount } = render(
      <LoginScreen
        client={new AuraWorkspaceClient(bridge)}
        onAuthenticated={onAuthenticated}
        onNavigate={vi.fn()}
      />,
    );

    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(starts).toBe(1);

    // Advance 21s (past renewAtMs = 20s for 30s TTL): renewal #1 starts while qr_ren_1 is still in 10s overlap
    await act(async () => {
      await vi.advanceTimersByTimeAsync(21_000);
    });
    expect(starts).toBe(2);

    // Outgoing qr_ren_1 is still polled during overlap grace
    approveOutgoing = true;
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1_500);
    });
    expect(onAuthenticated).toHaveBeenCalledTimes(1);
    unmount();

    // Now test hitting the 10-renewal cap -> paused state
    starts = 0;
    approveOutgoing = false;
    const pausedView = render(
      <LoginScreen
        client={new AuraWorkspaceClient(bridge)}
        onAuthenticated={vi.fn(async () => undefined)}
        onNavigate={vi.fn()}
      />,
    );
    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });

    // Advance enough time for 10 auto-renewals (each renews at 20s) + expiry of the 11th (30s)
    for (let step = 0; step < 12; step += 1) {
      await act(async () => {
        await vi.advanceTimersByTimeAsync(21_000);
      });
    }
    await act(async () => {
      await vi.advanceTimersByTimeAsync(15_000);
    });

    expect(starts).toBe(11); // 1 initial + 10 auto renewals
    expect(screen.getByTestId('qr-paused-state')).toBeInTheDocument();
    expect(screen.getByTestId('show-new-code-btn')).toBeInTheDocument();
    assertCopyBanClean(pausedView.container, 'LoginScreen paused after 10 renewals');

    // Clicking Show a new code resets counter and fetches attempt #12
    await act(async () => {
      fireEvent.click(screen.getByTestId('show-new-code-btn'));
      await Promise.resolve();
    });
    expect(starts).toBe(12);
    expect(screen.getByTestId('qr-verification-code')).toBeInTheDocument();
    assertCopyBanClean(container, 'LoginScreen base');
    pausedView.unmount();
  });

  it('keeps countdown accurate under a 2-hour skewed client clock and guards post-login fingerprint prompt for stay=false and 30d cooldown', async () => {
    installMockWebAuthn({ conditionalAvailable: false });
    // Client clock is 2 hours ahead of server_time
    const serverNow = new Date('2026-12-26T10:00:00.000Z');
    const serverExpires = new Date('2026-12-26T10:03:00.000Z');
    let claimedStay = false;

    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/web/login-options') {
        return {
          initialized: true,
          fingerprint_possible: true,
          stay_days: 30,
          max_days: 180,
          server_time: serverNow.toISOString(),
        };
      }
      if (path === '/v1/app/web/qr-login/start' && method === 'POST') {
        return {
          login_id: 'qr_skew_1',
          poll_token: 'poll_skew_1',
          qr_uri: 'aura://web-login?id=qr_skew_1&fp=sha256:abcd',
          verification_code: '64',
          expires_at: serverExpires.toISOString(),
          expires_in_seconds: 180,
          server_time: serverNow.toISOString(),
        };
      }
      if (path.endsWith('/status')) {
        return {
          login_id: 'qr_skew_1',
          state: 'claimed',
          session: {
            session_id: 'sess_skew',
            device_id: 'dev_skew',
            owner_id: 'owner_1',
            device_name: 'Chrome',
            platform: 'web',
            capabilities: ['chat'],
            csrf_token: 'csrf_skew',
            stay: claimedStay,
            passkey_enrolled: false,
          },
        };
      }
      return {};
    });

    const onAuthenticated = vi.fn(async () => undefined);
    const { unmount } = render(
      <LoginScreen
        client={new AuraWorkspaceClient(bridge)}
        onAuthenticated={onAuthenticated}
        onNavigate={vi.fn()}
      />,
    );
    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });

    // Skewed client clock still renders 3:00 (not 0:00!)
    expect(screen.getByTestId('qr-login-countdown')).toHaveTextContent('3:00');

    // When stay=false, post-login fingerprint prompt is NEVER shown
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1_500);
    });
    expect(screen.queryByTestId('post-login-fingerprint-prompt')).not.toBeInTheDocument();
    expect(onAuthenticated).toHaveBeenCalledTimes(1);
    unmount();

    // 30-day dismissal guard
    const nowMs = Date.now();
    dismissPasskeyPrompt(nowMs);
    expect(isPasskeyPromptDismissed(nowMs + 29 * 86_400_000)).toBe(true);
    expect(isPasskeyPromptDismissed(nowMs + 30 * 86_400_000 + 1)).toBe(false);

    // Even when stay=true, dismissed within 30d suppresses /login?key
    claimedStay = true;
    const onAuth2 = vi.fn(async () => undefined);
    const second = render(
      <LoginScreen
        client={new AuraWorkspaceClient(bridge)}
        onAuthenticated={onAuth2}
        onNavigate={vi.fn()}
      />,
    );
    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1_500);
    });
    expect(screen.queryByTestId('post-login-fingerprint-prompt')).not.toBeInTheDocument();
    expect(onAuth2).toHaveBeenCalledTimes(1);
    second.unmount();
    expect(window.localStorage.getItem(PASSKEY_PROMPT_DISMISSED_STORAGE_KEY)).toBe(String(nowMs));
  });

  it('shows Aura is away with 5s auto-retry and Nobody owns this Aura yet -> /setup, both copy-ban clean', async () => {
    let failCount = 0;
    const bridge = new MockRuntimeBridge((path) => {
      if (path === '/v1/app/web/login-options') {
        failCount += 1;
        if (failCount === 1) {
          return new AuraApiError(503, 'unavailable', 'Server offline');
        }
        return {
          initialized: false,
          fingerprint_possible: true,
          stay_days: 30,
          max_days: 180,
          server_time: new Date().toISOString(),
        };
      }
      return {};
    });

    const onNavigate = vi.fn();
    const { container } = render(
      <LoginScreen
        client={new AuraWorkspaceClient(bridge)}
        onAuthenticated={vi.fn(async () => undefined)}
        onNavigate={onNavigate}
      />,
    );

    await act(async () => {
      await Promise.resolve();
    });
    expect(screen.getByTestId('login-server-away')).toBeInTheDocument();
    assertCopyBanClean(container, 'LoginScreen server away');

    await act(async () => {
      await vi.advanceTimersByTimeAsync(5_000);
      await Promise.resolve();
    });
    expect(screen.getByTestId('login-uninitialized')).toBeInTheDocument();
    assertCopyBanClean(container, 'LoginScreen uninitialized');

    fireEvent.click(screen.getByTestId('login-open-setup-btn'));
    expect(onNavigate).toHaveBeenCalledWith('/setup');
  });
});

describe('2-step Let another browser in, WS approval modal, live revocation, and Desktop Other Auras', () => {
  beforeEach(() => {
    window.localStorage.clear();
    window.sessionStorage.clear();
    clearAuthNotice();
    clearAllEncryptedDrafts();
    clearMockWebAuthn();
  });

  afterEach(() => {
    window.localStorage.clear();
    window.sessionStorage.clear();
    clearAuthNotice();
    clearAllEncryptedDrafts();
    clearMockWebAuthn();
    vi.useRealTimers();
  });

  it('mints 8-char code via WebAuthn challenge in SessionsSettingsScreen and handles 3-choice WS approval modal (including wrong_choice & reject)', async () => {
    installMockWebAuthn({ conditionalAvailable: false });
    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/web/sessions' && method === 'GET') {
        return {
          sessions: [
            {
              session_id: 'ws_1',
              device_id: 'dev_1',
              browser_label: 'Chrome on Linux',
              login_method: 'browser',
              passkey_enrolled: true,
              created_at: '2026-12-26T10:00:00Z',
              last_seen_at: '2026-12-26T11:00:00Z',
              expires_at: '2027-01-25T10:00:00Z',
              is_current: true,
            },
          ],
        };
      }
      if (path === '/v1/app/operations/devices.list') {
        return { kind: 'operation', performed: true, data: { rows: [] } };
      }
      if (path === '/v1/app/web/browser-login/challenge' && method === 'POST') {
        return {
          challenge: 'chal_browser_1',
          expires_at: new Date(Date.now() + 60_000).toISOString(),
          expires_in_seconds: 60,
          server_time: new Date().toISOString(),
          webauthn_options: {
            challenge: 'Y2hhbF9icm93c2VyXzE',
            rpId: 'localhost',
            userVerification: 'required',
            timeout: 60000,
          },
        };
      }
      if (path === '/v1/app/web/browser-login/start' && method === 'POST') {
        return {
          code_id: 'bc_1',
          code: 'ABCD-2345',
          expires_at: new Date(Date.now() + 120_000).toISOString(),
          expires_in_seconds: 120,
          server_time: new Date().toISOString(),
        };
      }
      if (path === '/v1/app/web/browser-login/bl_1/approve' && method === 'POST') {
        return new AuraApiError(409, 'wrong_choice', 'Wrong number');
      }
      if (path === '/v1/app/web/browser-login/bl_2/reject' && method === 'POST') {
        return { login_id: 'bl_2', state: 'rejected' };
      }
      return {};
    });
    const client = new AuraWorkspaceClient(bridge);

    render(<SessionsSettingsScreen client={client} currentDeviceId="dev_1" canLetBrowserIn />);
    await waitFor(() => expect(screen.getByTestId('web-session-row-ws_1')).toBeInTheDocument());
    expect(screen.getByTestId('web-session-row-ws_1')).toHaveTextContent('Browser');

    fireEvent.click(screen.getByTestId('let-another-browser-in-btn'));
    expect(screen.getByTestId('let-another-browser-in-modal')).toBeInTheDocument();

    fireEvent.click(screen.getByTestId('browser-login-confirm-btn'));
    await waitFor(() => expect(screen.getByTestId('browser-login-minted-code')).toHaveTextContent('ABCD-2345'));
    expect(screen.getByTestId('browser-login-code-countdown')).toHaveTextContent(/2:00|1:59/);

    // Test BrowserLoginApprovalModal wrong_choice + Technical details + copy ban
    const pendingWrong: WebBrowserLoginPendingPayload = {
      login_id: 'bl_1',
      browser_label: 'Firefox on macOS',
      where_kind: 'unknown',
      client_ip_prefix: '203.0.113.0/24',
      stay: false,
      choices: ['19', '47', '83'],
      expires_at: new Date(Date.now() + 120_000).toISOString(),
      expires_in_seconds: 120,
      server_time: new Date().toISOString(),
    };
    const wrongView = render(
      <BrowserLoginApprovalModal client={client} pending={pendingWrong} onClose={vi.fn()} />,
    );
    expect(screen.getByText(/Firefox on macOS, from outside your home/i)).toBeInTheDocument();
    assertCopyBanClean(wrongView.container, 'BrowserLoginApprovalModal pending');

    fireEvent.click(screen.getByTestId('browser-approve-choice-19'));
    await waitFor(() => expect(screen.getByTestId('browser-approve-wrong-choice')).toBeInTheDocument());
    assertCopyBanClean(wrongView.container, 'BrowserLoginApprovalModal wrong_choice');
    wrongView.unmount();

    // Test "It's not me" rejection
    const pendingReject: WebBrowserLoginPendingPayload = {
      login_id: 'bl_2',
      browser_label: 'Safari on iOS',
      where_kind: 'home',
      stay: true,
      choices: ['12', '55', '89'],
      expires_at: new Date(Date.now() + 120_000).toISOString(),
      expires_in_seconds: 120,
      server_time: new Date().toISOString(),
    };
    const rejectView = render(
      <BrowserLoginApprovalModal client={client} pending={pendingReject} onClose={vi.fn()} />,
    );
    expect(screen.getByText(/from your home network/i)).toBeInTheDocument();
    fireEvent.click(screen.getByTestId('browser-approve-reject-btn'));
    await waitFor(() => expect(screen.getByTestId('browser-approve-rejected')).toBeInTheDocument());
    assertCopyBanClean(rejectView.container, 'BrowserLoginApprovalModal rejected');
    rejectView.unmount();
  });

  it('redeems an 8-char browser code on /login?help (202 browser_pending), shows 2-digit match number, and claims once approved', async () => {
    vi.useFakeTimers();
    window.history.replaceState({}, '', '/login?help');
    let pollCalls = 0;
    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/web/login-options') {
        return {
          initialized: true,
          fingerprint_possible: false,
          stay_days: 30,
          max_days: 180,
          server_time: new Date().toISOString(),
        };
      }
      if (path === '/v1/app/web/cli-login/redeem' && method === 'POST') {
        return {
          kind: 'browser_pending',
          login_id: 'bl_pending_1',
          poll_token: 'bl_poll_1',
          verification_code: '73',
          stay: false,
          expires_in_seconds: 120,
          server_time: new Date().toISOString(),
        };
      }
      if (path === '/v1/app/web/qr-login/bl_pending_1/status' && method === 'GET') {
        pollCalls += 1;
        if (pollCalls >= 1) {
          return {
            login_id: 'bl_pending_1',
            state: 'claimed',
            session: {
              session_id: 'sess_b2b_1',
              device_id: 'dev_b2b_1',
              owner_id: 'owner_1',
              device_name: 'Chrome',
              platform: 'web',
              capabilities: ['chat'],
              csrf_token: 'csrf_b2b',
              stay: false,
              passkey_enrolled: false,
            },
          };
        }
        return { state: 'pending' };
      }
      return {};
    });

    const onAuthenticated = vi.fn(async () => undefined);
    const { container } = render(
      <LoginScreen
        client={new AuraWorkspaceClient(bridge)}
        onAuthenticated={onAuthenticated}
        onNavigate={vi.fn()}
      />,
    );
    await act(async () => {
      await Promise.resolve();
    });
    assertCopyBanClean(container, 'LoginScreen /login?help');

    fireEvent.change(screen.getByTestId('help-signin-code-input'), { target: { value: 'ABCD-2345' } });
    await act(async () => {
      fireEvent.click(screen.getByTestId('help-code-submit-btn'));
      await Promise.resolve();
    });

    expect(screen.getByTestId('browser-login-pending-panel')).toBeInTheDocument();
    expect(screen.getByTestId('browser-pending-number')).toHaveTextContent('73');
    assertCopyBanClean(container, 'LoginScreen browser_pending');

    await act(async () => {
      await vi.advanceTimersByTimeAsync(1_500);
    });
    expect(onAuthenticated).toHaveBeenCalledTimes(1);
  });

  it('preserves return URL with query and #anchor across /login and surfaces live WS session.revoked + draft survival in App', async () => {
    window.history.replaceState({}, '', '/settings/models?view=caps#budget');
    let authed = false;
    const bridge = new MockRuntimeBridge(
      baseWorkspaceRoutes((path, method) => {
        if (path === '/v1/app/web/me' && method === 'GET') {
          if (!authed) {
            return new AuraApiError(401, 'unauthorized', 'Sign in required');
          }
          return {
            session_id: 'sess_ret_1',
            device_id: 'dev_ret_1',
            owner_id: 'owner_1',
            device_name: 'Chrome on Linux',
            platform: 'web',
            capabilities: ['chat', 'approvals', 'config_admin'],
            csrf_token: 'csrf_ret_1',
            stay: false,
            passkey_enrolled: true,
          };
        }
        if (path === '/v1/app/setup/status') {
          return { unclaimed: false };
        }
        if (path === '/v1/app/web/qr-login/start' && method === 'POST') {
          return {
            login_id: 'qr_ret_1',
            poll_token: 'poll_ret_1',
            qr_uri: 'aura://web-login?id=qr_ret_1&fp=sha256:abcd',
            verification_code: '58',
            expires_in_seconds: 180,
            server_time: new Date().toISOString(),
          };
        }
        if (path === '/v1/app/web/cli-login/redeem' && method === 'POST') {
          authed = true;
          return {
            kind: 'cli_session',
            session: {
              session_id: 'sess_ret_1',
              device_id: 'dev_ret_1',
              owner_id: 'owner_1',
              device_name: 'Chrome on Linux',
              platform: 'web',
              capabilities: ['chat', 'approvals', 'config_admin'],
              csrf_token: 'csrf_ret_1',
              stay: false,
              passkey_enrolled: true,
            },
          };
        }
        if (path === '/v1/app/config') {
          return {
            active_revision: 1,
            global_revision: 1,
            node_local_revision: 0,
            config_mode: 'ui',
            safe_mode: false,
            pending_restart: false,
            pending_restart_fields: [],
            etag: '"r1"',
            config: {},
            provenance: {},
          };
        }
        if (path === '/v1/app/config/schema') return { properties: {} };
        if (path === '/v1/app/secrets') return { secrets: [] };
        if (path === '/v1/app/secrets/legacy') return { count: 0, items: [] };
        if (path.startsWith('/v1/app/config/revisions')) return { revisions: [] };
        if (path === '/v1/app/webauthn/credentials') return { credentials: [] };
        if (path === '/v1/app/avatars/profiles') return { profiles: [] };
        return undefined;
      }),
    );

    render(<App initialClient={new AuraWorkspaceClient(bridge)} />);

    await waitFor(() => expect(screen.getByTestId('login-screen')).toBeInTheDocument());
    expect(window.location.pathname).toBe('/login');

    // Sign in via /login?help code and verify return URL (with query + #anchor) is restored!
    fireEvent.click(screen.getByTestId('cant-sign-in-btn'));
    fireEvent.change(await screen.findByTestId('help-signin-code-input'), {
      target: { value: 'AAAA1111-BBBB2222' },
    });
    fireEvent.click(screen.getByTestId('help-code-submit-btn'));

    await waitFor(() => expect(screen.getByTestId('workspace-shell')).toBeInTheDocument());
    expect(`${window.location.pathname}${window.location.search}${window.location.hash}`).toBe(
      '/settings/models?view=caps#budget',
    );

    // Wait for realtime effect to attach before pushing WS session.revoked frame
    await waitFor(() => expect(bridge.listeners).not.toBeNull());
    act(() => {
      bridge.listeners?.onFrame?.({
        stream: 'system',
        type: 'session.revoked',
        ws_seq: 1,
        hub_epoch: 'ep1',
        payload: {
          by_device_label: 'Pixel 9',
          revoked_at: '2026-12-26T12:15:00Z',
        },
      });
      bridge.listeners?.onStatusChange?.('revoked');
    });
    expect(window.location.pathname).toBe('/login');

    await waitFor(() => expect(screen.getByTestId('login-auth-notice')).toBeInTheDocument());
    expect(screen.getByTestId('login-auth-notice')).toHaveTextContent(/Signed out from Pixel 9/i);
  });

  it('renders Desktop Other Auras with 5s auto-retry, revocation banner, and zero banned jargon', async () => {
    vi.useFakeTimers();
    const profiles: DesktopProfile[] = [
      { id: 'home', name: 'Home Aura', mode: 'remote', base_url: 'https://aura.example.com' },
    ];
    let reachable = false;
    const bridge = new MockRuntimeBridge(
      (path) => {
        if (path === '/v1/app/web/me') {
          if (!reachable) {
            return new AuraApiError(503, 'unavailable', 'Offline');
          }
          return { device_id: 'dev_d1', owner_id: 'owner_1', device_name: 'Laptop', platform: 'linux', capabilities: ['chat'] };
        }
        return {};
      },
      {
        mode: 'tauri',
        listProfiles: async () => profiles,
      },
    );
    const onConnected = vi.fn(async () => undefined);
    const { container, unmount } = render(
      <DesktopProfileConnectScreen
        client={new AuraWorkspaceClient(bridge)}
        reason="Could not reach your Aura."
        onConnected={onConnected}
      />,
    );

    await act(async () => {
      await Promise.resolve();
    });
    expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent('Other Auras');
    assertCopyBanClean(container, 'DesktopProfileConnectScreen unreachable');

    reachable = true;
    await act(async () => {
      await vi.advanceTimersByTimeAsync(5_000);
      await Promise.resolve();
    });
    expect(onConnected).toHaveBeenCalledTimes(1);
    unmount();

    // Now render revoked state with actor metadata
    saveAuthNotice({ kind: 'revoked', by_device_label: 'Pixel 9', revoked_at: '2026-12-26T12:15:00Z' });
    const revokedView = render(
      <DesktopProfileConnectScreen
        client={new AuraWorkspaceClient(bridge)}
        revoked
        onConnected={vi.fn(async () => undefined)}
      />,
    );
    await act(async () => {
      await Promise.resolve();
    });
    expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent('Signed out from elsewhere');
    expect(screen.getByTestId('desktop-revocation-banner')).toHaveTextContent(/Signed out from Pixel 9/i);
    assertCopyBanClean(revokedView.container, 'DesktopProfileConnectScreen revoked');
    revokedView.unmount();
  });

  it('persists encrypted chat draft in Composer across session expiry/re-login and wipes it on explicit Sign Out', async () => {
    window.history.replaceState({}, '', '/chat/chat_sess_1');
    let authed = true;
    const bridge = new MockRuntimeBridge(
      baseWorkspaceRoutes((path, method) => {
        if (path === '/v1/app/web/me' && method === 'GET') {
          if (!authed) {
            return new AuraApiError(401, 'device_idle_expired', 'Device session expired');
          }
          return {
            session_id: 'sess_draft_1',
            device_id: 'dev_draft_1',
            owner_id: 'owner_1',
            device_name: 'Chrome on Linux',
            platform: 'web',
            capabilities: ['chat', 'approvals'],
            csrf_token: 'csrf_draft_1',
            stay: false,
            passkey_enrolled: true,
          };
        }
        if (path === '/v1/app/web/logout' && method === 'POST') {
          authed = false;
          // Simulate real Go server synchronously emitting WS session.revoked + 4001 before HTTP 200
          bridge.listeners?.onFrame?.({
            stream: 'system',
            type: 'session.revoked',
            ws_seq: 9,
            hub_epoch: 'ep1',
            payload: { by_device_label: 'Chrome on Linux', revoked_at: '2026-12-26T12:20:00Z' },
          });
          bridge.listeners?.onStatusChange?.('revoked');
          return { ok: true };
        }
        if (path === '/v1/app/web/qr-login/start' && method === 'POST') {
          return {
            login_id: 'qr_dr_1',
            poll_token: 'poll_dr_1',
            qr_uri: 'aura://web-login?id=qr_dr_1&fp=sha256:abcd',
            verification_code: '61',
            expires_in_seconds: 180,
            server_time: new Date().toISOString(),
          };
        }
        if (path === '/v1/app/web/cli-login/redeem' && method === 'POST') {
          authed = true;
          return {
            kind: 'cli_session',
            session: {
              session_id: 'sess_draft_2',
              device_id: 'dev_draft_2',
              owner_id: 'owner_1',
              device_name: 'Chrome on Linux',
              platform: 'web',
              capabilities: ['chat', 'approvals'],
              csrf_token: 'csrf_draft_2',
              stay: false,
              passkey_enrolled: true,
            },
          };
        }
        return undefined;
      }),
    );

    render(<App initialClient={new AuraWorkspaceClient(bridge)} />);
    const composer = (await screen.findByLabelText('Message Aura')) as HTMLTextAreaElement;

    // Wait for draft key fetch to finish before typing
    await waitFor(() => expect(bridge.calls.some((c) => c.path === '/v1/app/web/draft-key')).toBe(true));
    fireEvent.change(composer, { target: { value: 'Unsent important note' } });

    await waitFor(() => {
      const stored = window.sessionStorage.getItem('aura.enc_draft.v1:chat_sess_1');
      expect(stored).not.toBeNull();
      expect(stored).not.toContain('Unsent important note');
    });
    expect(window.localStorage.getItem('aura.enc_draft.v1:chat_sess_1')).toBeNull();

    // Simulate real server idle expiry WS 4001 close with web_session_ended reason -> "Your sign-in ended." + draft kept
    await waitFor(() => expect(bridge.listeners).not.toBeNull());
    authed = false;
    act(() => {
      bridge.listeners?.onStatusChange?.('revoked', 'web_session_ended');
    });
    await waitFor(() => expect(screen.getByTestId('login-draft-kept-notice')).toBeInTheDocument());
    expect(screen.getByTestId('login-auth-notice')).toHaveTextContent('Your sign-in ended.');

    // Sign back in -> draft is decrypted and restored in Composer!
    fireEvent.click(screen.getByTestId('cant-sign-in-btn'));
    fireEvent.change(await screen.findByTestId('help-signin-code-input'), {
      target: { value: 'AAAA1111-BBBB2222' },
    });
    fireEvent.click(screen.getByTestId('help-code-submit-btn'));

    const restoredComposer = (await screen.findByLabelText('Message Aura')) as HTMLTextAreaElement;
    await waitFor(() => expect(restoredComposer.value).toBe('Unsent important note'));

    // Explicit Sign Out wipes encrypted drafts BEFORE HTTP logout and never displays false revoked/kept notices
    fireEvent.click(screen.getByRole('button', { name: 'Sign out' }));
    await waitFor(() => expect(screen.getByTestId('login-screen')).toBeInTheDocument());
    expect(window.sessionStorage.getItem('aura.enc_draft.v1:chat_sess_1')).toBeNull();
    expect(screen.queryByTestId('login-draft-kept-notice')).not.toBeInTheDocument();
    expect(screen.queryByTestId('login-auth-notice')).not.toBeInTheDocument();
  });

  it('prevents in-flight async saveEncryptedDraft from resurrecting cleared or signed-out drafts', async () => {
    await setInMemoryDraftKey('owner_1', TEST_DRAFT_KEY_B64, 1);
    const pendingSave = saveEncryptedDraft({
      ownerId: 'owner_1',
      chatSessionId: 'chat_race',
      text: 'Must not reappear after clear',
      stay: false,
    });
    // Clear synchronously before subtle.encrypt resolves
    clearEncryptedDraft('chat_race');
    const saved = await pendingSave;
    expect(saved).toBe(false);
    expect(window.sessionStorage.getItem('aura.enc_draft.v1:chat_race')).toBeNull();

    const pendingSignOut = saveEncryptedDraft({
      ownerId: 'owner_1',
      chatSessionId: 'chat_race_2',
      text: 'Must not reappear after sign out',
      stay: true,
    });
    clearAllEncryptedDrafts();
    expect(await pendingSignOut).toBe(false);
    expect(window.localStorage.getItem('aura.enc_draft.v1:chat_race_2')).toBeNull();
  });

  it('pauses QR polling when tab is hidden, recovers immediately on visibility return after expiry, and normalizes stray /login?key', async () => {
    vi.useFakeTimers();
    const originalVisibility = Object.getOwnPropertyDescriptor(document, 'visibilityState');
    let visibility: DocumentVisibilityState = 'visible';
    Object.defineProperty(document, 'visibilityState', {
      configurable: true,
      get: () => visibility,
    });

    try {
      window.history.replaceState({}, '', '/login?key');
      let starts = 0;
      const bridge = new MockRuntimeBridge((path, method) => {
        if (path === '/v1/app/web/login-options') {
          return {
            initialized: true,
            fingerprint_possible: false,
            stay_days: 30,
            max_days: 180,
            server_time: new Date().toISOString(),
          };
        }
        if (path === '/v1/app/web/qr-login/start' && method === 'POST') {
          starts += 1;
          return {
            login_id: `qr_vis_${starts}`,
            poll_token: `poll_vis_${starts}`,
            qr_uri: `aura://web-login?id=qr_vis_${starts}&fp=sha256:abcd`,
            verification_code: String(30 + starts),
            expires_in_seconds: 10,
            server_time: new Date().toISOString(),
          };
        }
        if (path.endsWith('/status')) {
          return { state: 'pending' };
        }
        return {};
      });

      const { unmount } = render(
        <LoginScreen
          client={new AuraWorkspaceClient(bridge)}
          onAuthenticated={vi.fn(async () => undefined)}
          onNavigate={vi.fn()}
        />,
      );

      await act(async () => {
        await Promise.resolve();
        await Promise.resolve();
      });
      // Stray /login?key normalized cleanly to /login with active QR
      expect(window.location.search).toBe('');
      expect(starts).toBe(1);

      // Hide tab and let code expire while hidden: no polling and no auto-renewal while hidden
      visibility = 'hidden';
      const pollsBeforeHide = bridge.calls.filter((c) => c.path.endsWith('/status')).length;
      await act(async () => {
        await vi.advanceTimersByTimeAsync(12_000);
      });
      expect(bridge.calls.filter((c) => c.path.endsWith('/status')).length).toBe(pollsBeforeHide);
      expect(starts).toBe(1);
      expect(screen.getByTestId('qr-expired-state')).toBeInTheDocument();

      // Returning to visible immediately fetches a fresh QR
      visibility = 'visible';
      await act(async () => {
        document.dispatchEvent(new Event('visibilitychange'));
        await Promise.resolve();
      });
      expect(starts).toBe(2);
      expect(screen.getByTestId('qr-verification-code')).toHaveTextContent('32');
      unmount();
    } finally {
      if (originalVisibility) {
        Object.defineProperty(document, 'visibilityState', originalVisibility);
      } else {
        Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'visible' });
      }
    }
  });

  it('suppresses workspace fingerprint banner in the same App instance after Not now on /login?key, does not auto-retry manual Desktop disconnect, and strips copy-banned error text', async () => {
    installMockWebAuthn({ conditionalAvailable: false });
    expect(sanitizeAuthError(new Error('Passkey creation was cancelled'), 'Fallback')).toBe(
      'Fingerprint confirmation was cancelled.',
    );
    expect(sanitizeAuthError(new Error('cookie-authenticated web session is required'), 'Plain fallback')).toBe(
      'Plain fallback',
    );

    // 1. Clicking Not now on /login?key must suppress workspace-passkey-prompt-banner in same App instance
    window.history.replaceState({}, '', '/login');
    const webBridge = new MockRuntimeBridge(
      baseWorkspaceRoutes((path, method) => {
        if (path === '/v1/app/web/qr-login/start' && method === 'POST') {
          return {
            login_id: 'qr_notnow_1',
            poll_token: 'poll_notnow_1',
            qr_uri: 'aura://web-login?id=qr_notnow_1&fp=sha256:abcd',
            verification_code: '52',
            expires_in_seconds: 180,
            server_time: new Date().toISOString(),
          };
        }
        if (path === '/v1/app/web/cli-login/redeem' && method === 'POST') {
          return {
            kind: 'cli_session',
            session: {
              session_id: 'sess_nn_1',
              device_id: 'dev_nn_1',
              owner_id: 'owner_1',
              device_name: 'Chrome',
              platform: 'web',
              capabilities: ['chat'],
              csrf_token: 'csrf_nn_1',
              stay: true,
              passkey_enrolled: false,
            },
          };
        }
        if (path === '/v1/app/web/me') {
          return {
            session_id: 'sess_nn_1',
            device_id: 'dev_nn_1',
            owner_id: 'owner_1',
            device_name: 'Chrome',
            platform: 'web',
            capabilities: ['chat'],
            csrf_token: 'csrf_nn_1',
            stay: true,
            passkey_enrolled: false,
          };
        }
        return undefined;
      }),
    );

    const appView = render(<App initialClient={new AuraWorkspaceClient(webBridge)} />);
    await waitFor(() => expect(screen.getByTestId('cant-sign-in-btn')).toBeInTheDocument());
    fireEvent.click(screen.getByTestId('cant-sign-in-btn'));
    fireEvent.change(await screen.findByTestId('help-signin-code-input'), { target: { value: 'AAAA1111-BBBB2222' } });
    fireEvent.click(screen.getByTestId('help-code-submit-btn'));

    await waitFor(() => expect(screen.getByTestId('post-login-fingerprint-prompt')).toBeInTheDocument());
    fireEvent.click(screen.getByTestId('skip-fingerprint-btn'));

    await waitFor(() => expect(screen.getByTestId('workspace-shell')).toBeInTheDocument());
    expect(screen.queryByTestId('workspace-passkey-prompt-banner')).not.toBeInTheDocument();
    appView.unmount();

    // 2. Manual Desktop disconnect (autoRetry=false) does NOT auto-reconnect after 5s
    vi.useFakeTimers();
    const onConnected = vi.fn(async () => undefined);
    const deskBridge = new MockRuntimeBridge(
      (path) => (path === '/v1/app/web/me' ? { device_id: 'd1', owner_id: 'o1' } : {}),
      { mode: 'tauri', listProfiles: async () => [] },
    );
    const deskView = render(
      <DesktopProfileConnectScreen
        client={new AuraWorkspaceClient(deskBridge)}
        reason="Disconnected from Aura. Pick an Aura below or reconnect."
        autoRetry={false}
        onConnected={onConnected}
      />,
    );
    await act(async () => {
      await Promise.resolve();
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(15_000);
    });
    expect(onConnected).not.toHaveBeenCalled();
    expect(deskBridge.calls.some((c) => c.path === '/v1/app/web/me')).toBe(false);
    deskView.unmount();
  });
});
