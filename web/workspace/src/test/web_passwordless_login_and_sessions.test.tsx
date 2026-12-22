import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { App } from '../App';
import { AuraApiError, AuraWorkspaceClient } from '../api/client';
import type { ActiveWebSessionItem, NodeTarget } from '../api/types';
import { LoginScreen } from '../features/auth/LoginScreen';
import { NodesSettingsScreen } from '../features/settings/NodesSettingsScreen';
import { SessionsSettingsScreen } from '../features/settings/SessionsSettingsScreen';
import { SettingsHub } from '../features/settings/SettingsHub';
import { MockRuntimeBridge } from './mockBridge';

function installMockWebAuthn(opts?: {
  conditionalAvailable?: boolean;
  onGet?: (req?: CredentialRequestOptions) => Promise<PublicKeyCredential | null>;
  onCreate?: (req?: CredentialCreationOptions) => Promise<PublicKeyCredential | null>;
}) {
  const bytes = (text: string) => new TextEncoder().encode(text).buffer;
  const mockCreate = vi.fn(
    opts?.onCreate ||
      (async () =>
        ({
          id: 'cred_new_1',
          rawId: bytes('cred_new_1'),
          type: 'public-key',
          response: {
            clientDataJSON: bytes('{"type":"webauthn.create"}'),
            attestationObject: bytes('attestation'),
            getTransports: () => ['internal'],
          },
        }) as unknown as PublicKeyCredential),
  );
  const mockGet = vi.fn(
    opts?.onGet ||
      (async () =>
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
        }) as unknown as PublicKeyCredential),
  );

  class MockPublicKeyCredential {
    static isConditionalMediationAvailable = vi.fn(async () => Boolean(opts?.conditionalAvailable));
  }

  vi.stubGlobal('PublicKeyCredential', MockPublicKeyCredential);
  Object.defineProperty(navigator, 'credentials', {
    configurable: true,
    value: {
      create: mockCreate,
      get: mockGet,
    },
  });

  return { mockCreate, mockGet, MockPublicKeyCredential };
}

function clearMockWebAuthn() {
  vi.unstubAllGlobals();
  try {
    delete (window as unknown as { PublicKeyCredential?: unknown }).PublicKeyCredential;
  } catch {
    return;
  }
}

function buildQrRoutes(options: {
  startCounter?: { count: number };
  expiresAtMs: () => number;
  pollResponse: () => Record<string, unknown>;
  cliRedeemResponse?: (code: string) => unknown;
}) {
  const counter = options.startCounter || { count: 0 };
  return (path: string, method: string, body: unknown) => {
    if (path === '/v1/app/web/qr-login/start' && method === 'POST') {
      counter.count += 1;
      return {
        login_id: `qr_login_${counter.count}`,
        poll_token: `poll_secret_${counter.count}`,
        qr_uri: `aura://web-login?fp=sha256:0123456789abcdef0123456789abcdef&id=qr_login_${counter.count}`,
        verification_code: counter.count === 1 ? '4821' : '9035',
        expires_at: new Date(options.expiresAtMs()).toISOString(),
      };
    }
    if (path.startsWith('/v1/app/web/qr-login/') && path.endsWith('/status') && method === 'GET') {
      return options.pollResponse();
    }
    if (path.startsWith('/v1/app/web/qr-login/') && path.endsWith('/cancel') && method === 'POST') {
      return {
        login_id: `qr_login_${counter.count}`,
        state: 'cancelled',
      };
    }
    if (path === '/v1/app/web/cli-login/redeem' && method === 'POST') {
      const code = (body as { code?: string })?.code || '';
      if (options.cliRedeemResponse) {
        return options.cliRedeemResponse(code);
      }
      return {
        session_id: 'sess_cli_1',
        device_id: 'dev_web_cli_1',
        owner_id: 'owner_1',
        device_name: 'Chrome on Linux',
        platform: 'web',
        capabilities: ['chat', 'approvals', 'canvas', 'voice', 'config_admin'],
        csrf_token: 'csrf_cli_tok',
        expires_at: new Date(Date.now() + 86_400_000).toISOString(),
        passkey_enrolled: false,
      };
    }
    if (path === '/v1/app/webauthn/register/begin' && method === 'POST') {
      return {
        rp: { id: 'localhost', name: 'Aura' },
        user: { id: 'b3duZXJfMQ', name: 'owner', displayName: 'Owner' },
        challenge: 'Y2hhbGxlbmdlXzE',
        pubKeyCredParams: [{ type: 'public-key', alg: -7 }],
        authenticatorSelection: { userVerification: 'required', residentKey: 'required' },
        attestation: 'none',
        timeout: 60000,
      };
    }
    if (path === '/v1/app/webauthn/register/finish' && method === 'POST') {
      return {
        credential_id: 'cred_new_1',
        device_id: 'dev_web_qr_1',
        alg: -7,
        aaguid: '00000000-0000-0000-0000-000000000000',
        sign_count: 1,
        transports: ['internal'],
        created_at: new Date().toISOString(),
      };
    }
    if (path === '/v1/app/web/auth/login/begin' && method === 'POST') {
      return {
        challenge: 'Y2hhbF9jb25kXzE',
        rpId: 'localhost',
        userVerification: 'required',
        timeout: 120000,
      };
    }
    if (path === '/v1/app/web/auth/login/finish' && method === 'POST') {
      return {
        session_id: 'sess_passkey_1',
        device_id: 'dev_web_pk_1',
        owner_id: 'owner_1',
        device_name: 'Chrome on macOS',
        platform: 'web',
        capabilities: ['chat', 'approvals'],
        csrf_token: 'csrf_pk_tok',
        expires_at: new Date(Date.now() + 86_400_000).toISOString(),
        passkey_enrolled: true,
      };
    }
    return {};
  };
}

describe('LoginScreen passwordless QR login, Conditional UI, and CLI recovery drawer', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2026-12-21T12:00:00.000Z'));
    window.history.replaceState({}, '', '/login');
    clearMockWebAuthn();
  });

  afterEach(() => {
    vi.useRealTimers();
    clearMockWebAuthn();
  });

  it('renders offline inline SVG QR code, 4-digit verification code, live countdown, polls every 1.5s, and transitions to Passkey enrollment prompt on approval', async () => {
    const { mockCreate } = installMockWebAuthn({ conditionalAvailable: false });
    const startMs = Date.now();
    let pollCount = 0;

    const bridge = new MockRuntimeBridge(
      buildQrRoutes({
        expiresAtMs: () => startMs + 180_000,
        pollResponse: () => {
          pollCount += 1;
          if (pollCount >= 2) {
            return {
              login_id: 'qr_login_1',
              state: 'claimed',
              expires_at: new Date(startMs + 180_000).toISOString(),
              session: {
                session_id: 'sess_qr_1',
                device_id: 'dev_web_qr_1',
                owner_id: 'owner_1',
                device_name: 'Chrome on macOS',
                platform: 'web',
                capabilities: ['chat', 'approvals', 'canvas', 'voice', 'config_admin'],
                csrf_token: 'csrf_from_qr',
                expires_at: new Date(startMs + 86_400_000).toISOString(),
                passkey_enrolled: false,
              },
            };
          }
          return {
            login_id: 'qr_login_1',
            state: 'pending',
            expires_at: new Date(startMs + 180_000).toISOString(),
          };
        },
      }),
    );
    const client = new AuraWorkspaceClient(bridge);
    const onAuthenticated = vi.fn(async () => undefined);

    const { container } = render(
      <LoginScreen client={client} onAuthenticated={onAuthenticated} onNavigate={vi.fn()} />,
    );

    await act(async () => {
      await Promise.resolve();
    });

    const svg = screen.getByTestId('login-qr-svg');
    expect(svg.tagName.toLowerCase()).toBe('svg');
    expect(screen.getByTestId('copy-qr-uri-btn')).toBeInTheDocument();
    expect(Number(svg.getAttribute('data-qr-size'))).toBeGreaterThanOrEqual(21);
    expect(container.querySelectorAll('img')).toHaveLength(0);
    expect(screen.getByTestId('qr-verification-code')).toHaveTextContent('4821');
    expect(screen.getByText(/confirm this code matches on Aura Mobile/i)).toBeInTheDocument();
    expect(screen.getByTestId('qr-login-countdown')).toHaveTextContent('3:00');
    expect(screen.queryByRole('button', { name: /Pair This Browser/i })).not.toBeInTheDocument();

    await act(async () => {
      await vi.advanceTimersByTimeAsync(1_500);
    });

    const firstPoll = bridge.calls.find((c) => c.path === '/v1/app/web/qr-login/qr_login_1/status');
    expect(firstPoll).toBeDefined();
    expect(firstPoll?.headers.Authorization).toBe('Bearer poll_secret_1');
    expect(screen.getByTestId('qr-login-countdown')).toHaveTextContent('2:59');

    await act(async () => {
      await vi.advanceTimersByTimeAsync(1_500);
    });

    expect(screen.getByTestId('post-login-passkey-prompt')).toBeInTheDocument();
    expect(screen.getByText('Enable Passkey on this device')).toBeInTheDocument();
    expect(bridge.getCsrfToken()).toBe('csrf_from_qr');
    expect(bridge.calls.some((c) => c.path.endsWith('/cancel'))).toBe(false);

    await act(async () => {
      fireEvent.click(screen.getByTestId('enable-passkey-btn'));
      await Promise.resolve();
    });

    expect(mockCreate).toHaveBeenCalledTimes(1);
    expect(bridge.calls.some((c) => c.path === '/v1/app/webauthn/register/begin')).toBe(true);
    expect(bridge.calls.some((c) => c.path === '/v1/app/webauthn/register/finish')).toBe(true);
    expect(onAuthenticated).toHaveBeenCalledTimes(1);
  });

  it('cancels pending QR challenge with keepalive on Cancel, unmount, pagehide (without duplicating), and timeout', async () => {
    const startMs = Date.now();
    const bridge = new MockRuntimeBridge(
      buildQrRoutes({
        expiresAtMs: () => startMs + 10_000,
        pollResponse: () => ({ login_id: 'qr_login_1', state: 'pending' }),
      }),
    );
    const client = new AuraWorkspaceClient(bridge);

    const { unmount } = render(
      <LoginScreen client={client} onAuthenticated={vi.fn(async () => undefined)} onNavigate={vi.fn()} />,
    );

    await act(async () => {
      await Promise.resolve();
    });

    expect(screen.getByTestId('qr-login-countdown')).toHaveTextContent('0:10');

    await act(async () => {
      await vi.advanceTimersByTimeAsync(10_000);
    });

    const timeoutCancels = bridge.calls.filter(
      (c) => c.path === '/v1/app/web/qr-login/qr_login_1/cancel' && c.method === 'POST',
    );
    expect(timeoutCancels).toHaveLength(1);
    expect(timeoutCancels[0].keepalive).toBe(true);
    expect(timeoutCancels[0].headers.Authorization).toBe('Bearer poll_secret_1');
    expect(screen.getByTestId('refresh-qr-btn')).toBeInTheDocument();

    await act(async () => {
      fireEvent.click(screen.getByTestId('refresh-qr-btn'));
      await Promise.resolve();
    });

    expect(screen.getByTestId('qr-verification-code')).toHaveTextContent('9035');

    await act(async () => {
      window.dispatchEvent(new Event('pagehide'));
      await Promise.resolve();
    });
    unmount();

    const secondCancels = bridge.calls.filter(
      (c) => c.path === '/v1/app/web/qr-login/qr_login_2/cancel' && c.method === 'POST',
    );
    expect(secondCancels).toHaveLength(1);
    expect(secondCancels[0].keepalive).toBe(true);
  });

  it('cancels pending QR challenge with keepalive on unmount alone and stops polling', async () => {
    const startMs = Date.now();
    const bridge = new MockRuntimeBridge(
      buildQrRoutes({
        expiresAtMs: () => startMs + 180_000,
        pollResponse: () => ({ login_id: 'qr_login_1', state: 'pending' }),
      }),
    );
    const client = new AuraWorkspaceClient(bridge);

    const { unmount } = render(
      <LoginScreen client={client} onAuthenticated={vi.fn(async () => undefined)} onNavigate={vi.fn()} />,
    );

    await act(async () => {
      await Promise.resolve();
    });

    unmount();

    await act(async () => {
      await vi.advanceTimersByTimeAsync(10_000);
    });

    expect(bridge.calls.filter((c) => c.path === '/v1/app/web/qr-login/qr_login_1/status')).toHaveLength(0);
    const cancels = bridge.calls.filter(
      (c) => c.path === '/v1/app/web/qr-login/qr_login_1/cancel' && c.method === 'POST',
    );
    expect(cancels).toHaveLength(1);
    expect(cancels[0].keepalive).toBe(true);
  });

  it('starts WebAuthn Conditional UI when available and aborts it cleanly on unmount', async () => {
    let capturedSignal: AbortSignal | undefined;
    const { mockGet } = installMockWebAuthn({
      conditionalAvailable: true,
      onGet: (req) =>
        new Promise((_resolve, reject) => {
          capturedSignal = req?.signal;
          req?.signal?.addEventListener('abort', () => {
            reject(new DOMException('Aborted', 'AbortError'));
          });
        }),
    });

    const startMs = Date.now();
    const bridge = new MockRuntimeBridge(
      buildQrRoutes({
        expiresAtMs: () => startMs + 180_000,
        pollResponse: () => ({ login_id: 'qr_login_1', state: 'pending' }),
      }),
    );
    const client = new AuraWorkspaceClient(bridge);

    const { unmount } = render(
      <LoginScreen client={client} onAuthenticated={vi.fn(async () => undefined)} onNavigate={vi.fn()} />,
    );

    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(mockGet).toHaveBeenCalledTimes(1);
    expect(mockGet.mock.calls[0][0]?.mediation).toBe('conditional');
    expect(capturedSignal?.aborted).toBe(false);

    unmount();
    expect(capturedSignal?.aborted).toBe(true);
  });

  it('does not restart QR challenge or abort Conditional UI when parent re-renders with new callback identities', async () => {
    let capturedSignal: AbortSignal | undefined;
    const { mockGet } = installMockWebAuthn({
      conditionalAvailable: true,
      onGet: (req) =>
        new Promise((_resolve, reject) => {
          capturedSignal = req?.signal;
          req?.signal?.addEventListener('abort', () => {
            reject(new DOMException('Aborted', 'AbortError'));
          });
        }),
    });

    const startMs = Date.now();
    const bridge = new MockRuntimeBridge(
      buildQrRoutes({
        expiresAtMs: () => startMs + 180_000,
        pollResponse: () => ({ login_id: 'qr_login_1', state: 'pending' }),
      }),
    );
    const client = new AuraWorkspaceClient(bridge);

    const { rerender, unmount } = render(
      <LoginScreen client={client} onAuthenticated={async () => undefined} onNavigate={() => undefined} />,
    );

    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(screen.getByTestId('qr-verification-code')).toHaveTextContent('4821');
    expect(bridge.calls.filter((c) => c.path === '/v1/app/web/qr-login/start')).toHaveLength(1);
    expect(bridge.calls.filter((c) => c.path.endsWith('/cancel'))).toHaveLength(0);
    expect(mockGet).toHaveBeenCalledTimes(1);
    expect(capturedSignal?.aborted).toBe(false);

    rerender(<LoginScreen client={client} onAuthenticated={async () => undefined} onNavigate={() => undefined} />);
    rerender(<LoginScreen client={client} onAuthenticated={async () => undefined} onNavigate={() => undefined} />);

    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(screen.getByTestId('qr-verification-code')).toHaveTextContent('4821');
    expect(bridge.calls.filter((c) => c.path === '/v1/app/web/qr-login/start')).toHaveLength(1);
    expect(bridge.calls.filter((c) => c.path.endsWith('/cancel'))).toHaveLength(0);
    expect(mockGet).toHaveBeenCalledTimes(1);
    expect(capturedSignal?.aborted).toBe(false);

    unmount();
  });

  it('auto-opens recovery code drawer for ?mode=recovery, surfaces 429 lockout without clearing input, and redeems valid code', async () => {
    window.history.replaceState({}, '', '/login?mode=recovery');
    const startMs = Date.now();
    const bridge = new MockRuntimeBridge(
      buildQrRoutes({
        expiresAtMs: () => startMs + 180_000,
        pollResponse: () => ({ login_id: 'qr_login_1', state: 'pending' }),
        cliRedeemResponse: (code) => {
          if (code === 'BAD00000-LOCKED99') {
            return new AuraApiError(429, 'cli_login_locked', 'Too many attempts');
          }
          return {
            session_id: 'sess_cli_ok',
            device_id: 'dev_web_cli_ok',
            owner_id: 'owner_1',
            device_name: 'Firefox on Linux',
            platform: 'web',
            capabilities: ['chat', 'approvals'],
            csrf_token: 'csrf_cli_valid',
            expires_at: new Date(startMs + 86_400_000).toISOString(),
            passkey_enrolled: false,
          };
        },
      }),
    );
    const client = new AuraWorkspaceClient(bridge);
    const onAuthenticated = vi.fn(async () => undefined);

    render(<LoginScreen client={client} onAuthenticated={onAuthenticated} onNavigate={vi.fn()} />);

    await act(async () => {
      await Promise.resolve();
    });

    expect(screen.getByTestId('recovery-code-drawer')).toBeInTheDocument();
    const input = screen.getByLabelText('Station CLI Recovery Code') as HTMLInputElement;

    fireEvent.change(input, { target: { value: 'BAD00000-LOCKED99' } });
    await act(async () => {
      fireEvent.click(screen.getByTestId('redeem-recovery-btn'));
      await Promise.resolve();
    });

    expect(screen.getByRole('alert')).toHaveTextContent(/Too many failed recovery attempts/i);
    expect(input.value).toBe('BAD00000-LOCKED99');
    expect(input).toHaveAttribute('aria-invalid', 'true');
    expect(onAuthenticated).not.toHaveBeenCalled();

    fireEvent.change(input, { target: { value: 'ABCD1234-EFGH5678' } });
    await act(async () => {
      fireEvent.click(screen.getByTestId('redeem-recovery-btn'));
      await Promise.resolve();
    });

    expect(bridge.getCsrfToken()).toBe('csrf_cli_valid');
    expect(onAuthenticated).toHaveBeenCalledTimes(1);
    expect(bridge.calls.some((c) => c.path === '/v1/app/web/qr-login/qr_login_1/cancel')).toBe(true);
  });

  it('cancels on Cancel button click with keepalive, handles Mobile rejection without calling cancel, and allows skipping post-login Passkey prompt', async () => {
    installMockWebAuthn({ conditionalAvailable: false });
    const startMs = Date.now();
    let mode: 'pending' | 'rejected' | 'claimed' = 'pending';
    const bridge = new MockRuntimeBridge(
      buildQrRoutes({
        expiresAtMs: () => startMs + 180_000,
        pollResponse: () => {
          if (mode === 'rejected') {
            return { login_id: 'qr_login_2', state: 'rejected' };
          }
          if (mode === 'claimed') {
            return {
              login_id: 'qr_login_3',
              state: 'claimed',
              session: {
                session_id: 'sess_skip_1',
                device_id: 'dev_web_skip_1',
                owner_id: 'owner_1',
                device_name: 'Edge on Windows',
                platform: 'web',
                capabilities: ['chat'],
                csrf_token: 'csrf_skip_1',
                expires_at: new Date(startMs + 86_400_000).toISOString(),
                passkey_enrolled: false,
              },
            };
          }
          return { login_id: 'qr_login_1', state: 'pending' };
        },
      }),
    );
    const client = new AuraWorkspaceClient(bridge);
    const onAuthenticated = vi.fn(async () => undefined);

    render(<LoginScreen client={client} onAuthenticated={onAuthenticated} onNavigate={vi.fn()} />);

    await act(async () => {
      await Promise.resolve();
    });

    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
      await Promise.resolve();
    });

    const cancelCall = bridge.calls.find((c) => c.path === '/v1/app/web/qr-login/qr_login_1/cancel');
    expect(cancelCall?.keepalive).toBe(true);
    expect(screen.getByText('QR sign-in cancelled.')).toBeInTheDocument();

    mode = 'rejected';
    await act(async () => {
      fireEvent.click(screen.getByTestId('refresh-qr-btn'));
      await Promise.resolve();
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1_500);
    });

    expect(screen.getByRole('alert')).toHaveTextContent(/rejected on Aura Mobile/i);
    expect(bridge.calls.some((c) => c.path === '/v1/app/web/qr-login/qr_login_2/cancel')).toBe(false);

    mode = 'claimed';
    await act(async () => {
      fireEvent.click(screen.getByTestId('refresh-qr-btn'));
      await Promise.resolve();
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1_500);
    });

    expect(screen.getByTestId('post-login-passkey-prompt')).toBeInTheDocument();
    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: /Skip & Open Workspace/i }));
      await Promise.resolve();
    });

    expect(onAuthenticated).toHaveBeenCalledTimes(1);
    expect(bridge.calls.some((c) => c.path === '/v1/app/webauthn/register/begin')).toBe(false);
  });

  it('copies aura://web-login QR URI, clears copied state on refresh, and reveals selectable fallback when clipboard fails or is unavailable', async () => {
    const originalClipboard = Object.getOwnPropertyDescriptor(navigator, 'clipboard');
    try {
      const writeText = vi.fn().mockResolvedValueOnce(undefined).mockRejectedValueOnce(new Error('denied'));
      Object.defineProperty(navigator, 'clipboard', {
        configurable: true,
        value: { writeText },
      });

      const startMs = Date.now();
      const bridge = new MockRuntimeBridge(
        buildQrRoutes({
          expiresAtMs: () => startMs + 180_000,
          pollResponse: () => ({
            login_id: 'qr_login_1',
            state: 'pending',
            expires_at: new Date(startMs + 180_000).toISOString(),
          }),
        }),
      );
      const client = new AuraWorkspaceClient(bridge);
      render(<LoginScreen client={client} onAuthenticated={vi.fn(async () => undefined)} onNavigate={vi.fn()} />);

      await act(async () => {
        await Promise.resolve();
      });

      const copyBtn = screen.getByTestId('copy-qr-uri-btn');
      await act(async () => {
        fireEvent.click(copyBtn);
        await Promise.resolve();
      });
      expect(screen.getByTestId('copy-qr-uri-btn')).toHaveTextContent('Copied URI');
      expect(writeText).toHaveBeenCalledWith(
        'aura://web-login?fp=sha256:0123456789abcdef0123456789abcdef&id=qr_login_1',
      );

      // Refreshing QR clears copied state & pending timer
      await act(async () => {
        fireEvent.click(screen.getByRole('button', { name: 'Refresh QR' }));
        await Promise.resolve();
      });
      expect(screen.getByTestId('copy-qr-uri-btn')).toHaveTextContent('Copy QR URI');

      // Rejected clipboard write reveals selectable fallback input
      await act(async () => {
        fireEvent.click(screen.getByTestId('copy-qr-uri-btn'));
        await Promise.resolve();
      });
      expect(screen.getByTestId('qr-uri-fallback-input')).toBeInTheDocument();
      expect((screen.getByTestId('qr-uri-fallback-input') as HTMLInputElement).value).toBe(
        'aura://web-login?fp=sha256:0123456789abcdef0123456789abcdef&id=qr_login_2',
      );

      // Missing navigator.clipboard also reveals fallback input on refresh + click
      Object.defineProperty(navigator, 'clipboard', {
        configurable: true,
        value: undefined,
      });
      await act(async () => {
        fireEvent.click(screen.getByRole('button', { name: 'Refresh QR' }));
        await Promise.resolve();
      });
      expect(screen.queryByTestId('qr-uri-fallback-input')).not.toBeInTheDocument();
      await act(async () => {
        fireEvent.click(screen.getByTestId('copy-qr-uri-btn'));
        await Promise.resolve();
      });
      expect(screen.getByTestId('qr-uri-fallback-input')).toBeInTheDocument();
    } finally {
      if (originalClipboard) {
        Object.defineProperty(navigator, 'clipboard', originalClipboard);
      } else {
        Object.defineProperty(navigator, 'clipboard', { configurable: true, value: undefined });
      }
    }
  });
});

describe('/pair redirect and post-login Passkey banner in App', () => {
  afterEach(() => {
    clearMockWebAuthn();
  });

  it('redirects /pair cleanly to /login and starts QR login exactly once across App boot re-renders', async () => {
    window.history.replaceState({}, '', '/pair');
    let startCount = 0;
    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/web/qr-login/start' && method === 'POST') {
        startCount += 1;
        return {
          login_id: `qr_redir_${startCount}`,
          poll_token: `poll_redir_${startCount}`,
          qr_uri: `aura://web-login?fp=sha256:abcd&id=qr_redir_${startCount}`,
          verification_code: startCount === 1 ? '1357' : '9999',
          expires_at: new Date(Date.now() + 180_000).toISOString(),
        };
      }
      if (path.endsWith('/cancel') && method === 'POST') {
        return { login_id: `qr_redir_${startCount}`, state: 'cancelled' };
      }
      return {};
    });
    const client = new AuraWorkspaceClient(bridge);

    const { unmount } = render(<App initialClient={client} />);

    await waitFor(() => expect(screen.getByTestId('login-screen')).toBeInTheDocument());
    expect(window.location.pathname).toBe('/login');
    await waitFor(() => expect(screen.getByTestId('qr-verification-code')).toHaveTextContent('1357'));
    expect(bridge.calls.filter((c) => c.path === '/v1/app/web/qr-login/start')).toHaveLength(1);
    expect(bridge.calls.filter((c) => c.path.endsWith('/cancel'))).toHaveLength(0);
    unmount();
  });

  it('shows dismissible 1-tap Passkey prompt banner inside Workspace when passkey_enrolled is false', async () => {
    installMockWebAuthn({ conditionalAvailable: false });
    window.history.replaceState({}, '', '/');

    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/web/me') {
        return {
          session_id: 'sess_me_1',
          device_id: 'dev_web_me_1',
          owner_id: 'owner_1',
          device_name: 'Chrome on macOS',
          platform: 'web',
          capabilities: ['chat', 'approvals'],
          csrf_token: 'csrf_me_1',
          passkey_enrolled: false,
        };
      }
      if (path === '/v1/app/personas') {
        return { default_agent_id: 'main', personas: [{ id: 'main', name: 'Aura', is_default: true }] };
      }
      if (path.startsWith('/v1/app/sessions') && method === 'GET' && !path.includes('/events')) {
        return { sessions: [], has_more: false };
      }
      if (path.includes('/events')) {
        return { session_id: 's1', events: [], has_more_before: false, oldest_seq: 0, latest_seq: 0 };
      }
      if (path === '/v1/app/commands') return { commands: [], groups: [] };
      if (path === '/v1/app/approvals') return { approvals: [] };
      if (path === '/v1/app/clarifications') return { clarifications: [] };
      if (path === '/v1/app/canvas/panels') return { panels: [] };
      if (path === '/v1/app/node/targets') return { targets: [] };
      if (path.startsWith('/v1/app/projects')) return { projects: [], general_session_count: 0 };
      if (path.startsWith('/v1/app/workspace/tree')) {
        return { root_label: 'aura', path: '', entries: [], truncated: false };
      }
      if (path === '/v1/app/webauthn/register/begin' && method === 'POST') {
        return {
          rp: { id: 'localhost', name: 'Aura' },
          user: { id: 'b3duZXJfMQ', name: 'owner', displayName: 'Owner' },
          challenge: 'Y2hhbGxlbmdlXzI',
          pubKeyCredParams: [{ type: 'public-key', alg: -7 }],
          authenticatorSelection: { userVerification: 'required', residentKey: 'required' },
          attestation: 'none',
          timeout: 60000,
        };
      }
      if (path === '/v1/app/webauthn/register/finish' && method === 'POST') {
        return {
          credential_id: 'cred_ws_1',
          device_id: 'dev_web_me_1',
          alg: -7,
          aaguid: '00000000-0000-0000-0000-000000000000',
          sign_count: 1,
          transports: ['internal'],
          created_at: new Date().toISOString(),
        };
      }
      return {};
    });
    const client = new AuraWorkspaceClient(bridge);

    render(<App initialClient={client} />);

    await waitFor(() => expect(screen.getByTestId('workspace-passkey-prompt-banner')).toBeInTheDocument());
    fireEvent.click(screen.getByTestId('workspace-enable-passkey-btn'));

    await waitFor(() => expect(screen.queryByTestId('workspace-passkey-prompt-banner')).not.toBeInTheDocument());
    expect(bridge.calls.some((c) => c.path === '/v1/app/webauthn/register/finish')).toBe(true);
  });
});

describe('Separated NodesSettingsScreen vs SessionsSettingsScreen', () => {
  it('excludes web browsers and companion entries from NodesSettingsScreen and keeps compute nodes only', async () => {
    const mixedTargets: NodeTarget[] = [
      {
        device_id: 'dev_exec_1',
        name: 'MacBook Pro Executor',
        device_role: 'executor',
        os_platform: 'macos',
        online: true,
        remote_exec_enabled: true,
        panic_halted: false,
        sandbox_posture: 'host_os_core',
        workspaces: [],
      },
      {
        device_id: 'dev_mesh_1',
        name: 'Home Linux Mesh',
        device_role: 'standalone',
        os_platform: 'linux',
        online: true,
        remote_exec_enabled: true,
        panic_halted: false,
        sandbox_posture: 'linux_landlock',
        workspaces: [],
      },
      {
        device_id: 'dev_web_leak',
        name: 'Chrome on macOS',
        device_role: 'executor',
        os_platform: 'web',
        online: true,
        remote_exec_enabled: false,
        panic_halted: false,
        sandbox_posture: 'host_os_core',
        workspaces: [],
      },
      {
        device_id: 'dev_phone_comp',
        name: 'Pixel 9 Pro',
        device_role: 'companion',
        os_platform: 'android',
        online: true,
        remote_exec_enabled: false,
        panic_halted: false,
        sandbox_posture: 'host_os_core',
        workspaces: [],
      },
    ];

    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/node/targets' && method === 'GET') {
        return { targets: mixedTargets };
      }
      return {};
    });
    const client = new AuraWorkspaceClient(bridge);

    render(<NodesSettingsScreen client={client} />);

    await waitFor(() => expect(screen.getByTestId('settings-node-dev_exec_1')).toBeInTheDocument());
    expect(screen.getByTestId('settings-node-dev_mesh_1')).toBeInTheDocument();
    expect(screen.queryByTestId('settings-node-dev_web_leak')).not.toBeInTheDocument();
    expect(screen.queryByTestId('settings-node-dev_phone_comp')).not.toBeInTheDocument();
  });

  it('lists Active Web Sessions with This Session badge, supports single and all-other Sign Out with CSRF, and separates Paired Apps from web and compute nodes', async () => {
    const activeSessions: ActiveWebSessionItem[] = [
      {
        session_id: 'ws_curr_1',
        device_id: 'dev_web_1',
        browser_label: 'Chrome on macOS',
        client_ip_prefix: '192.168.1.0/24',
        login_method: 'passkey',
        passkey_enrolled: true,
        created_at: '2026-12-21T08:00:00Z',
        last_seen_at: '2026-12-21T12:00:00Z',
        expires_at: '2026-12-28T08:00:00Z',
        is_current: true,
      },
      {
        session_id: 'ws_other_qr',
        device_id: 'dev_web_2',
        browser_label: 'Firefox on Linux',
        client_ip_prefix: '10.0.4.0/24',
        login_method: 'qr',
        passkey_enrolled: false,
        created_at: '2026-12-21T09:00:00Z',
        last_seen_at: '2026-12-21T11:30:00Z',
        expires_at: '2026-12-28T09:00:00Z',
        is_current: false,
      },
      {
        session_id: 'ws_other_cli',
        device_id: 'dev_web_3',
        browser_label: 'Safari on macOS',
        client_ip_prefix: 'loopback',
        login_method: 'cli',
        passkey_enrolled: false,
        created_at: '2026-12-21T10:00:00Z',
        last_seen_at: '2026-12-21T11:45:00Z',
        expires_at: '2026-12-28T10:00:00Z',
        is_current: false,
      },
    ];

    const computeNodes: NodeTarget[] = [
      {
        device_id: 'dev_exec_node',
        name: 'Executor Laptop',
        device_role: 'executor',
        os_platform: 'macos',
        online: true,
        remote_exec_enabled: true,
        panic_halted: false,
        sandbox_posture: 'host_os_core',
        workspaces: [],
      },
    ];

    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/web/sessions' && method === 'GET') {
        return { sessions: activeSessions };
      }
      if (path === '/v1/app/web/sessions/ws_other_qr' && method === 'DELETE') {
        return { revoked: true, session_id: 'ws_other_qr' };
      }
      if (path === '/v1/app/web/sessions' && method === 'DELETE') {
        return { revoked_count: 1, revoked_session_ids: ['ws_other_cli'] };
      }
      if (path === '/v1/app/operations/devices.list' && method === 'POST') {
        return {
          kind: 'operation',
          operation_id: 'devices.list',
          lines: [],
          untrusted_output: false,
          request_digest: 'd'.repeat(64),
          performed: true,
          data: {
            rows: [
              {
                id: 'dev_android_1',
                name: 'Pixel 9 Pro',
                platform: 'android',
                capabilities: 'chat,approvals,notifications',
                paired_at: '2026-12-10T00:00:00Z',
                last_seen_at: '2026-12-21T11:55:00Z',
                status: 'active',
              },
              {
                id: 'dev_web_1',
                name: 'Chrome on macOS',
                platform: 'web',
                capabilities: 'chat,approvals',
                paired_at: '2026-12-21T08:00:00Z',
                last_seen_at: '2026-12-21T12:00:00Z',
                status: 'active',
              },
              {
                id: 'dev_exec_node',
                name: 'Executor Laptop',
                platform: 'macos',
                capabilities: 'nodes',
                paired_at: '2026-12-15T00:00:00Z',
                last_seen_at: '2026-12-21T11:59:00Z',
                status: 'active',
              },
            ],
          },
        };
      }
      return {};
    });
    const client = new AuraWorkspaceClient(bridge);

    render(<SessionsSettingsScreen client={client} currentDeviceId="dev_web_1" nodeTargets={computeNodes} />);

    await waitFor(() => expect(screen.getByTestId('web-session-row-ws_curr_1')).toBeInTheDocument());
    expect(screen.getByTestId('current-session-badge')).toHaveTextContent('This Session');
    expect(screen.getByTestId('web-session-row-ws_curr_1')).toHaveTextContent('Chrome on macOS');
    expect(screen.getByTestId('web-session-row-ws_curr_1')).toHaveTextContent('192.168.1.0/24');
    expect(screen.getByTestId('web-session-row-ws_other_qr')).toHaveTextContent('QR');
    expect(screen.getByTestId('web-session-row-ws_other_cli')).toHaveTextContent('CLI');

    expect(screen.getByTestId('paired-app-row-dev_android_1')).toHaveTextContent('Pixel 9 Pro');
    expect(screen.queryByTestId('paired-app-row-dev_web_1')).not.toBeInTheDocument();
    expect(screen.queryByTestId('paired-app-row-dev_exec_node')).not.toBeInTheDocument();

    fireEvent.click(screen.getByTestId('sign-out-session-ws_other_qr'));
    await waitFor(() => expect(screen.queryByTestId('web-session-row-ws_other_qr')).not.toBeInTheDocument());

    const deleteSingleCall = bridge.calls.find(
      (c) => c.path === '/v1/app/web/sessions/ws_other_qr' && c.method === 'DELETE',
    );
    expect(deleteSingleCall?.headers['X-Aura-CSRF']).toBe('csrf_test_token');

    fireEvent.click(screen.getByTestId('sign-out-other-sessions-btn'));
    await waitFor(() => expect(screen.queryByTestId('web-session-row-ws_other_cli')).not.toBeInTheDocument());
    expect(screen.getByTestId('web-session-row-ws_curr_1')).toBeInTheDocument();

    const deleteAllOtherCall = bridge.calls.find(
      (c) => c.path === '/v1/app/web/sessions' && c.method === 'DELETE',
    );
    expect(deleteAllOtherCall?.headers['X-Aura-CSRF']).toBe('csrf_test_token');
  });

  it('wires Active Sessions & Apps tab cleanly inside SettingsHub', async () => {
    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/config') {
        return {
          active_revision: 1,
          global_revision: 1,
          node_local_revision: 0,
          config_mode: 'ui',
          safe_mode: false,
          pending_restart: false,
          pending_restart_fields: [],
          etag: '"rev-1"',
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
      if (path === '/v1/app/web/sessions' && method === 'GET') {
        return { sessions: [] };
      }
      if (path === '/v1/app/operations/devices.list' && method === 'POST') {
        return {
          kind: 'operation',
          operation_id: 'devices.list',
          lines: [],
          untrusted_output: false,
          request_digest: 'e'.repeat(64),
          performed: true,
          data: { rows: [] },
        };
      }
      return {};
    });
    const client = new AuraWorkspaceClient(bridge);

    render(<SettingsHub client={client} initialSection="sessions" deviceId="dev_web_1" />);

    await waitFor(() => expect(screen.getByTestId('settings-sessions-screen')).toBeInTheDocument());
    expect(screen.getByRole('button', { name: 'Active Sessions & Apps' })).toHaveAttribute('aria-current', 'page');
    expect(screen.getByRole('button', { name: 'Nodes' })).toBeInTheDocument();
  });

  it('surfaces error with retry on sessions fetch failure, protects current device from self-revoke, and calls onSignedOutCurrent on self sign-out', async () => {
    let failFirst = true;
    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/web/sessions' && method === 'GET') {
        if (failFirst) {
          failFirst = false;
          return new AuraApiError(500, 'unavailable', 'Session store temporarily unavailable');
        }
        return {
          sessions: [
            {
              session_id: 'ws_self_1',
              device_id: 'dev_desktop_self',
              browser_label: 'Chrome on Linux',
              client_ip_prefix: 'loopback',
              login_method: 'passkey',
              passkey_enrolled: true,
              created_at: '2026-12-21T08:00:00Z',
              last_seen_at: '2026-12-21T12:00:00Z',
              expires_at: '2026-12-28T08:00:00Z',
              is_current: true,
            },
          ],
        };
      }
      if (path === '/v1/app/web/sessions/ws_self_1' && method === 'DELETE') {
        return { revoked: true, session_id: 'ws_self_1' };
      }
      if (path === '/v1/app/operations/devices.list' && method === 'POST') {
        return {
          kind: 'operation',
          operation_id: 'devices.list',
          lines: [],
          untrusted_output: false,
          request_digest: 'f'.repeat(64),
          performed: true,
          data: {
            rows: [
              {
                id: 'dev_desktop_self',
                name: 'This Mac App',
                platform: 'macos',
                capabilities: 'chat,approvals',
                paired_at: '2026-12-10T00:00:00Z',
                last_seen_at: '2026-12-21T12:00:00Z',
                status: 'active',
              },
              {
                id: 'dev_old_phone',
                name: 'Old Pixel',
                platform: 'android',
                capabilities: 'chat',
                paired_at: '2026-12-01T00:00:00Z',
                last_seen_at: '2026-12-12T10:00:00Z',
                status: 'active',
              },
            ],
          },
        };
      }
      if (path === '/v1/app/operations/devices.revoke' && method === 'POST') {
        return {
          kind: 'operation',
          operation_id: 'devices.revoke',
          lines: [],
          untrusted_output: false,
          request_digest: 'a'.repeat(64),
          performed: true,
          data: { id: 'dev_old_phone', name: 'Old Pixel', revoked_at: '2026-12-21T12:05:00Z' },
        };
      }
      return {};
    });
    const client = new AuraWorkspaceClient(bridge);
    const onSignedOutCurrent = vi.fn();

    render(
      <SessionsSettingsScreen
        client={client}
        currentDeviceId="dev_desktop_self"
        onSignedOutCurrent={onSignedOutCurrent}
      />,
    );

    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('Session store temporarily unavailable'));
    expect(screen.getByTestId('paired-app-row-dev_desktop_self')).toHaveTextContent('This Device');
    expect(screen.queryByTestId('revoke-paired-app-dev_desktop_self')).not.toBeInTheDocument();
    expect(screen.getByTestId('revoke-paired-app-dev_old_phone')).toBeInTheDocument();

    fireEvent.click(screen.getByTestId('revoke-paired-app-dev_old_phone'));
    await waitFor(() => expect(screen.queryByTestId('paired-app-row-dev_old_phone')).not.toBeInTheDocument());

    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    await waitFor(() => expect(screen.getByTestId('web-session-row-ws_self_1')).toBeInTheDocument());

    fireEvent.click(screen.getByTestId('sign-out-session-ws_self_1'));
    await waitFor(() => expect(onSignedOutCurrent).toHaveBeenCalledTimes(1));
  });
});
