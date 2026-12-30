import { act, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { AuraWorkspaceClient } from '../api/client';
import { PairScreen } from '../features/auth/PairScreen';
import { MockRuntimeBridge } from './mockBridge';

const TEST_P256_RAW_B64 =
  'BEBkftPV3zvjUuI0oiqndHieQffXL5C8Fh3ItAuxbeRNMwtjjMQCQSXdOnt4qvsKTvXp6C1f0xa8Xy8v/lWsBAA=';

vi.mock('../platform/crypto', async () => {
  const actual = await vi.importActual<typeof import('../platform/crypto')>('../platform/crypto');
  return {
    ...actual,
    generateRandomHex: vi.fn(() => '00112233445566778899aabbccddeeff'),
    verifyServerIdentityProof: vi.fn(async () => true),
    generateAndStoreDeviceKey: vi.fn(async () => ({
      alg: 'ecdsa_p256' as const,
      publicKeyB64: TEST_P256_RAW_B64,
    })),
  };
});

function buildPairRoutes(options: {
  expiresAtMs: () => number;
  pollResponse: () => { state: string; credential?: string };
  apiLevel?: number;
}) {
  return (path: string, method: string) => {
    if (path.startsWith('/v1/app/identity') && method === 'GET') {
      return {
        fingerprint: 'sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef',
        public_key_ed25519: 'ed25519pubkey',
        public_base_url: 'https://aura.example.com',
        nonce: '00112233445566778899aabbccddeeff',
        signature: 'sig',
        api_level: options.apiLevel ?? 2,
      };
    }
    if (path === '/v1/app/pair/redeem' && method === 'POST') {
      return {
        request_id: 'pair_req_p256_01',
        poll_token: 'poll_tok_1',
        expires_at: new Date(options.expiresAtMs()).toISOString(),
      };
    }
    if (path === '/v1/app/pair/status/pair_req_p256_01' && method === 'GET') {
      return options.pollResponse();
    }
    if (path === '/v1/app/pair/pair_req_p256_01/cancel' && method === 'POST') {
      return {
        request_id: 'pair_req_p256_01',
        state: 'expired',
      };
    }
    if (path === '/v1/app/web/session' && method === 'POST') {
      return {
        device_id: 'dev_web_1',
        owner_id: 'owner_1',
        device_name: 'Operator Browser',
        platform: 'web',
        capabilities: ['chat', 'approvals'],
        csrf_token: 'csrf_new',
        expires_at: new Date(Date.now() + 86_400_000).toISOString(),
      };
    }
    return {};
  };
}

// Kept from before the timers are faked. Pairing hashes with WebCrypto, which
// finishes on the real event loop, not after any fixed number of microtasks.
const realSetTimeout = globalThis.setTimeout;

async function startPairing(reached: () => boolean) {
  await act(async () => {
    fireEvent.click(screen.getByRole('button', { name: /Verify Identity & Pair/i }));
  });
  for (let turn = 0; turn < 1000 && !reached(); turn += 1) {
    await act(async () => {
      await new Promise((resolve) => realSetTimeout(resolve, 1));
    });
  }
  expect(reached()).toBe(true);
}

const showsMatchNumber = () => screen.queryByTestId('pair-match-number') !== null;
const polls = (bridge: MockRuntimeBridge) =>
  bridge.calls.filter((c) => c.path === '/v1/app/pair/status/pair_req_p256_01').length;

describe('PairScreen pairing approval polling and cancellation', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2026-12-21T12:00:00.000Z'));
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it('displays accurate Companion and CLI pairing guidance in the subtitle', () => {
    const bridge = new MockRuntimeBridge(() => ({}));
    const client = new AuraWorkspaceClient(bridge);

    render(
      <PairScreen
        client={client}
        onAuthenticated={vi.fn(async () => undefined)}
        onNavigate={vi.fn()}
      />,
    );

    expect(
      screen.getByText(
        'Generate a pairing code in Mobile Settings → Devices & Nodes (Companion) or run aura devices pair',
      ),
    ).toBeInTheDocument();
  });

  it('succeeds when owner approves after 18 seconds and shows live remaining countdown', async () => {
    const startMs = Date.now();
    const bridge = new MockRuntimeBridge(
      buildPairRoutes({
        expiresAtMs: () => startMs + 300_000,
        pollResponse: () => {
          if (Date.now() - startMs >= 18_000) {
            return { state: 'approved', credential: 'one_time_cred_18s' };
          }
          return { state: 'pending' };
        },
      }),
    );
    const client = new AuraWorkspaceClient(bridge);

    render(
      <PairScreen
        client={client}
        onAuthenticated={vi.fn(async () => undefined)}
        onNavigate={vi.fn()}
      />,
    );

    fireEvent.change(screen.getByLabelText(/Pairing Setup Code/i), {
      target: { value: 'PAIR-1234-5678' },
    });

    await startPairing(showsMatchNumber);

    expect(
      screen.getByText('Waiting for owner approval on your phone or terminal (5:00 remaining)...'),
    ).toBeInTheDocument();
    expect(screen.getByTestId('pair-match-number')).toHaveTextContent('12');
    const redeemCall = bridge.calls.find((c) => c.path === '/v1/app/pair/redeem');
    expect((redeemCall?.body as { match?: number } | undefined)?.match).toBe(1);
    expect(screen.getByRole('button', { name: 'Cancel' })).toBeInTheDocument();

    await act(async () => {
      await vi.advanceTimersByTimeAsync(15_000);
    });

    expect(
      screen.getByText('Waiting for owner approval on your phone or terminal (4:45 remaining)...'),
    ).toBeInTheDocument();

    await act(async () => {
      await vi.advanceTimersByTimeAsync(4_000);
    });

    expect(
      screen.getByText('Browser paired cleanly with HttpOnly cookie session.'),
    ).toBeInTheDocument();
    expect(bridge.calls.some((c) => c.path === '/v1/app/web/session')).toBe(true);
    expect(bridge.calls.some((c) => c.path === '/v1/app/pair/pair_req_p256_01/cancel')).toBe(false);
  });

  it('cancels the server pairing request and stops polling when the user clicks Cancel', async () => {
    const startMs = Date.now();
    const bridge = new MockRuntimeBridge(
      buildPairRoutes({
        expiresAtMs: () => startMs + 180_000,
        pollResponse: () => ({ state: 'pending' }),
      }),
    );
    const client = new AuraWorkspaceClient(bridge);

    render(
      <PairScreen
        client={client}
        onAuthenticated={vi.fn(async () => undefined)}
        onNavigate={vi.fn()}
      />,
    );

    fireEvent.change(screen.getByLabelText(/Pairing Setup Code/i), {
      target: { value: 'PAIR-CANCEL-1' },
    });

    await startPairing(showsMatchNumber);

    const cancelButton = screen.getByRole('button', { name: 'Cancel' });
    await act(async () => {
      fireEvent.click(cancelButton);
      await Promise.resolve();
    });

    const pollsAfterCancel = bridge.calls.filter(
      (c) => c.path === '/v1/app/pair/status/pair_req_p256_01',
    ).length;

    await act(async () => {
      await vi.advanceTimersByTimeAsync(60_000);
    });

    expect(
      bridge.calls.filter((c) => c.path === '/v1/app/pair/status/pair_req_p256_01').length,
    ).toBe(pollsAfterCancel);
    const cancelCalls = bridge.calls.filter(
      (c) => c.path === '/v1/app/pair/pair_req_p256_01/cancel' && c.method === 'POST',
    );
    expect(cancelCalls).toHaveLength(1);
    expect(cancelCalls[0].keepalive).toBe(true);
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Cancel' })).not.toBeInTheDocument();
    expect(bridge.calls.some((c) => c.path === '/v1/app/web/session')).toBe(false);
  });

  it('cancels with keepalive and stops polling cleanly on unmount', async () => {
    const startMs = Date.now();
    const bridge = new MockRuntimeBridge(
      buildPairRoutes({
        expiresAtMs: () => startMs + 180_000,
        pollResponse: () => ({ state: 'pending' }),
      }),
    );
    const client = new AuraWorkspaceClient(bridge);

    const { unmount } = render(
      <PairScreen
        client={client}
        onAuthenticated={vi.fn(async () => undefined)}
        onNavigate={vi.fn()}
      />,
    );

    fireEvent.change(screen.getByLabelText(/Pairing Setup Code/i), {
      target: { value: 'PAIR-UNMOUNT-1' },
    });

    await startPairing(() => polls(bridge) > 0);

    const pollsBeforeUnmount = bridge.calls.filter(
      (c) => c.path === '/v1/app/pair/status/pair_req_p256_01',
    ).length;

    unmount();

    await act(async () => {
      await vi.advanceTimersByTimeAsync(60_000);
    });

    expect(
      bridge.calls.filter((c) => c.path === '/v1/app/pair/status/pair_req_p256_01').length,
    ).toBe(pollsBeforeUnmount);
    const cancelCalls = bridge.calls.filter(
      (c) => c.path === '/v1/app/pair/pair_req_p256_01/cancel' && c.method === 'POST',
    );
    expect(cancelCalls).toHaveLength(1);
    expect(cancelCalls[0].keepalive).toBe(true);
  });

  it('cancels with keepalive once on pagehide and does not duplicate on subsequent unmount', async () => {
    const startMs = Date.now();
    const bridge = new MockRuntimeBridge(
      buildPairRoutes({
        expiresAtMs: () => startMs + 180_000,
        pollResponse: () => ({ state: 'pending' }),
      }),
    );
    const client = new AuraWorkspaceClient(bridge);

    const { unmount } = render(
      <PairScreen
        client={client}
        onAuthenticated={vi.fn(async () => undefined)}
        onNavigate={vi.fn()}
      />,
    );

    fireEvent.change(screen.getByLabelText(/Pairing Setup Code/i), {
      target: { value: 'PAIR-PAGEHIDE-1' },
    });

    await startPairing(() => polls(bridge) > 0);

    await act(async () => {
      window.dispatchEvent(new Event('pagehide'));
      await Promise.resolve();
    });
    unmount();

    const cancelCalls = bridge.calls.filter(
      (c) => c.path === '/v1/app/pair/pair_req_p256_01/cancel' && c.method === 'POST',
    );
    expect(cancelCalls).toHaveLength(1);
    expect(cancelCalls[0].keepalive).toBe(true);
  });

  it.each(['rejected', 'expired'] as const)(
    'surfaces %s state immediately without waiting for timeout or issuing cancel',
    async (terminalState) => {
      const startMs = Date.now();
      const bridge = new MockRuntimeBridge(
        buildPairRoutes({
          expiresAtMs: () => startMs + 180_000,
          pollResponse: () => ({ state: terminalState }),
        }),
      );
      const client = new AuraWorkspaceClient(bridge);

      render(
        <PairScreen
          client={client}
          onAuthenticated={vi.fn(async () => undefined)}
          onNavigate={vi.fn()}
        />,
      );

      fireEvent.change(screen.getByLabelText(/Pairing Setup Code/i), {
        target: { value: 'PAIR-TERM-1' },
      });

      await startPairing(() => screen.queryByRole('alert') !== null);

      expect(screen.getByRole('alert')).toHaveTextContent(`Pairing request was ${terminalState}`);
      expect(
        bridge.calls.filter((c) => c.path === '/v1/app/pair/status/pair_req_p256_01').length,
      ).toBe(1);
      expect(bridge.calls.some((c) => c.path === '/v1/app/pair/pair_req_p256_01/cancel')).toBe(false);
    },
  );

  it('respects redeemed expires_at deadline, cancels on timeout, and surfaces timeout error', async () => {
    const startMs = Date.now();
    const bridge = new MockRuntimeBridge(
      buildPairRoutes({
        expiresAtMs: () => startMs + 30_000,
        pollResponse: () => ({ state: 'pending' }),
      }),
    );
    const client = new AuraWorkspaceClient(bridge);

    render(
      <PairScreen
        client={client}
        onAuthenticated={vi.fn(async () => undefined)}
        onNavigate={vi.fn()}
      />,
    );

    fireEvent.change(screen.getByLabelText(/Pairing Setup Code/i), {
      target: { value: 'PAIR-EXPIRY-1' },
    });

    await startPairing(showsMatchNumber);

    expect(
      screen.getByText('Waiting for owner approval on your phone or terminal (0:30 remaining)...'),
    ).toBeInTheDocument();

    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_000);
    });

    expect(screen.getByRole('alert')).toHaveTextContent('Pairing approval timed out');
    const cancelCalls = bridge.calls.filter(
      (c) => c.path === '/v1/app/pair/pair_req_p256_01/cancel' && c.method === 'POST',
    );
    expect(cancelCalls).toHaveLength(1);
  });

  it('omits match field when server api_level is below 2 while still showing match number', async () => {
    const startMs = Date.now();
    const bridge = new MockRuntimeBridge(
      buildPairRoutes({
        expiresAtMs: () => startMs + 60_000,
        pollResponse: () => ({ state: 'pending' }),
        apiLevel: 1,
      }),
    );
    const client = new AuraWorkspaceClient(bridge);

    render(
      <PairScreen
        client={client}
        onAuthenticated={vi.fn(async () => undefined)}
        onNavigate={vi.fn()}
      />,
    );

    fireEvent.change(screen.getByLabelText(/Pairing Setup Code/i), {
      target: { value: 'PAIR-LEGACY-1' },
    });

    await startPairing(showsMatchNumber);

    expect(screen.getByTestId('pair-match-number')).toHaveTextContent('12');
    const redeemCall = bridge.calls.find((c) => c.path === '/v1/app/pair/redeem');
    expect((redeemCall?.body as { match?: number } | undefined)?.match).toBeUndefined();
  });
});
