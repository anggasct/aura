import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { AuraWorkspaceClient } from '../api/client';
import type {
  ApprovalCard,
  ConfigDocumentResponse,
  PairedAppDeviceItem,
  RelayStatusResponse,
} from '../api/types';
import { RemoteAccessSettingsPanel } from '../features/settings/RemoteAccessSettingsPanel';
import { SettingsHub } from '../features/settings/SettingsHub';
import { MockRuntimeBridge } from './mockBridge';

function makeConfigDoc(overrides?: {
  revision?: number;
  relayEnabled?: boolean;
  relayUrl?: string;
  publicBaseUrl?: string;
  phoneAddress?: string;
  configMode?: string;
}): ConfigDocumentResponse {
  const rev = overrides?.revision ?? 5;
  return {
    active_revision: rev,
    global_revision: rev,
    node_local_revision: 1,
    config_mode: overrides?.configMode ?? 'ui',
    safe_mode: false,
    pending_restart: false,
    pending_restart_fields: [],
    etag: `"rev-${rev}"`,
    config: {
      channels: {
        app: {
          enabled: true,
          public_base_url: overrides?.publicBaseUrl ?? 'http://127.0.0.1:8285',
          phone_address: overrides?.phoneAddress ?? '',
          relay: {
            enabled: overrides?.relayEnabled ?? false,
            url: overrides?.relayUrl ?? '',
          },
        },
      },
    },
    provenance: {},
  };
}

function makePhone(overrides: Partial<PairedAppDeviceItem> = {}): PairedAppDeviceItem {
  return {
    id: 'dev_phone_01',
    name: 'Pixel 9',
    platform: 'android',
    via: 'relay',
    push: { state: 'off' },
    capabilities: 'chat,approvals,config_admin,nodes',
    paired_at: '2026-12-25T10:00:00Z',
    last_seen_at: '2026-12-25T11:00:00Z',
    status: 'active',
    ...overrides,
  };
}

function makePairingApproval(overrides: {
  tokenId?: string;
  codeId: string;
  deviceName?: string;
  matchNumber?: string;
  via?: string;
}): ApprovalCard {
  const tokenId = overrides.tokenId ?? 'tok_pair_1';
  return {
    token_id: tokenId,
    approval_id: `pairing:${tokenId}`,
    kind: 'pairing',
    risk_class: 'trust_grant',
    fresh_approval: true,
    unlock_required: true,
    session_id: `system/pairing/${tokenId}`,
    turn_id: tokenId,
    tool_name: 'devices.pair',
    tool_version: 'v1',
    arguments_digest: 'a'.repeat(64),
    card_text: 'Is this your phone?',
    standing_allowed: false,
    state: 'pending',
    pairing: {
      code_id: overrides.codeId,
      device_name: overrides.deviceName ?? 'Pixel 9',
      platform: 'android',
      role: 'companion',
      match_number: overrides.matchNumber ?? '47',
      via: overrides.via ?? 'relay',
      abilities: [
        'Chat and see your history',
        'Answer questions and permissions',
        'Change settings. Asks for your fingerprint or face for sensitive ones',
        'Use Screen control and phone sensors, only after you turn them on',
      ],
    },
    created_at: '2026-12-25T12:00:00Z',
    expires_at: '2026-12-25T12:10:00Z',
  };
}

describe('Phones and computers settings & 4-step Connect a Phone flow', () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it('walks through Step 1 (official service) -> Step 2 (QR + Copy link) -> Step 3 (match number & unlock) -> Step 4 (Works outside your home)', async () => {
    let currentDoc = makeConfigDoc({ revision: 5 });
    let status: RelayStatusResponse = {
      enabled: false,
      mode: 'off',
      official_url: 'wss://aura-relay.kirana.dev',
      state: 'disabled',
      active_clients: 0,
    };
    const devices: PairedAppDeviceItem[] = [];
    let openApprovals: ApprovalCard[] = [];
    const enableRequests: Array<Record<string, unknown>> = [];
    const pairRequests: Array<Record<string, unknown>> = [];
    const resolveRequests: Array<Record<string, unknown>> = [];

    const bridge = new MockRuntimeBridge((path, method, body) => {
      if (path === '/v1/app/config' && method === 'GET') {
        return currentDoc;
      }
      if (path === '/v1/app/relay/status' && method === 'GET') {
        return status;
      }
      if (path === '/v1/app/operations/devices.list' && method === 'POST') {
        return { data: { rows: devices }, lines: [] };
      }
      if (path === '/v1/app/config/challenge' && method === 'POST') {
        return {
          nonce: 'c'.repeat(32),
          domain: 'aura-config-apply-v1',
          device_id: 'dev_web_1',
          action_kind: 'config_apply',
          base_revision: 5,
          payload_sha256: ((body as { payload_sha256?: string })?.payload_sha256) || 'e'.repeat(64),
          expires_at: new Date(Date.now() + 60_000).toISOString(),
        };
      }
      if (path === '/v1/app/relay/enable' && method === 'POST') {
        enableRequests.push((body || {}) as Record<string, unknown>);
        currentDoc = makeConfigDoc({
          revision: 6,
          relayEnabled: true,
          relayUrl: 'wss://aura-relay.kirana.dev',
        });
        status = {
          enabled: true,
          mode: 'official',
          official_url: 'wss://aura-relay.kirana.dev',
          state: 'connected',
          relay_url: 'wss://aura-relay.kirana.dev',
          route_id: 'route123',
          active_clients: 0,
        };
        return status;
      }
      if (path === '/v1/app/pair/code' && method === 'POST') {
        pairRequests.push((body || {}) as Record<string, unknown>);
        return {
          code_id: 'code_step2_1',
          code: '7492-3819',
          link: 'https://aura-relay.kirana.dev/p#v=1&code=7492-3819&name=home-server',
          uri: 'aura://pair?v=1&code=7492-3819',
          phone_ready: true,
          cli_command: "aura node pair --role companion --uri '...'",
          requested_role: 'companion',
          include_mesh: false,
          fingerprint: 'sha256:0123456789abcdef',
          expires_at: new Date(Date.now() + 300_000).toISOString(),
          relay_url: 'wss://aura-relay.kirana.dev',
          relay_route_id: 'route123',
          transport_mode: 'relay',
        };
      }
      if (path === '/v1/app/approvals' && method === 'GET') {
        return { approvals: openApprovals };
      }
      if (path === '/v1/app/approvals/tok_pair_1/challenge' && method === 'POST') {
        return {
          token_id: 'tok_pair_1',
          device_id: 'dev_web_1',
          nonce: 'a'.repeat(32),
          arguments_digest: 'a'.repeat(64),
          expires_at: new Date(Date.now() + 60_000).toISOString(),
        };
      }
      if (path === '/v1/app/approvals/tok_pair_1/resolve' && method === 'POST') {
        resolveRequests.push((body || {}) as Record<string, unknown>);
        openApprovals = [];
        devices.push(makePhone({ id: 'dev_pixel9_1', name: 'Pixel 9', via: 'relay' }));
        return { token_id: 'tok_pair_1', decision: 'approve', resolved_at: new Date().toISOString() };
      }
      return {};
    });

    const originalClipboard = Object.getOwnPropertyDescriptor(navigator, 'clipboard');
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    });

    try {
      render(
        <SettingsHub
          client={new AuraWorkspaceClient(bridge)}
          initialSection="remote_access"
          deviceId="dev_web_1"
        />,
      );

      await waitFor(() => expect(screen.getByTestId('phones-empty-state')).toBeInTheDocument());
      expect(screen.getByRole('button', { name: 'Phones and computers' })).toHaveAttribute(
        'aria-current',
        'page',
      );
      expect(screen.getByTestId('connection-summary-headline')).toHaveTextContent('Connection: Off');

      fireEvent.click(screen.getByRole('button', { name: 'Connect your phone' }));
      await waitFor(() => expect(screen.getByTestId('pair-step-1-start')).toBeInTheDocument());
      expect(screen.getByText('Works outside your home too')).toBeInTheDocument();
      expect(screen.getByText('Nobody in between can read it')).toBeInTheDocument();
      expect(screen.getByText('You can turn it off anytime')).toBeInTheDocument();

      fireEvent.click(screen.getByTestId('pair-turn-on-official-btn'));
      await waitFor(() => expect(screen.getByTestId('pair-step-2-scan')).toBeInTheDocument());

      expect(enableRequests).toHaveLength(1);
      expect(enableRequests[0]).toMatchObject({
        mode: 'official',
        base_revision: 5,
      });
      expect(pairRequests).toEqual([{ for: 'phone', requested_role: 'companion', include_mesh: false }]);

      const qrSvg = screen.getByTestId('phones-pair-qr-svg');
      expect(qrSvg).toHaveAttribute(
        'data-pair-link',
        'https://aura-relay.kirana.dev/p#v=1&code=7492-3819&name=home-server',
      );
      expect(qrSvg).toHaveAttribute('role', 'img');
      expect(screen.getByText('Waiting for your phone')).toBeInTheDocument();

      await act(async () => {
        fireEvent.click(screen.getByTestId('copy-phone-link-btn'));
        await Promise.resolve();
      });
      expect(writeText).toHaveBeenCalledWith(
        'https://aura-relay.kirana.dev/p#v=1&code=7492-3819&name=home-server',
      );
      expect(screen.getByTestId('copy-phone-link-btn')).toHaveTextContent('Link copied');

      openApprovals = [makePairingApproval({ codeId: 'code_step2_1', matchNumber: '47', via: 'relay' })];
      await waitFor(() => expect(screen.getByTestId('pair-step-3-approve')).toBeInTheDocument(), {
        timeout: 4000,
      });
      expect(screen.getByText('Is this your phone?')).toBeInTheDocument();
      expect(screen.getByText('Pixel 9 scanned the code just now.')).toBeInTheDocument();
      expect(screen.getByTestId('pair-approve-match-number')).toHaveTextContent('47');
      expect(screen.getByText('Chat and see your history')).toBeInTheDocument();
      expect(screen.getByText('Answer questions and permissions')).toBeInTheDocument();

      fireEvent.click(screen.getByTestId('pair-approve-yes-btn'));
      await waitFor(() => expect(screen.getByTestId('pair-step-4-done')).toBeInTheDocument());

      expect(resolveRequests).toHaveLength(1);
      expect(resolveRequests[0].action).toBe('approve');
      expect(resolveRequests[0].unlock_proof).toBeDefined();
      expect(screen.getByText('Pixel 9 is connected')).toBeInTheDocument();
      expect(screen.getByTestId('pair-done-outside-check')).toHaveTextContent('Works outside your home');
      expect(screen.getByTestId('pair-done-outside-check')).toHaveTextContent(
        'Tested through the encrypted relay',
      );
      expect(screen.getByTestId('pair-done-waiting-phone')).toHaveTextContent(
        'Pixel 9 is asking you about notifications',
      );

      fireEvent.click(screen.getByTestId('pair-done-skip-btn'));
      await waitFor(() => expect(screen.getByTestId('phones-and-computers-panel')).toBeInTheDocument());
      expect(screen.getByTestId('device-row-dev_pixel9_1')).toHaveTextContent('Pixel 9');
      expect(screen.getByTestId('connection-summary-headline')).toHaveTextContent(
        "Connection: On, through Aura's connection service",
      );
    } finally {
      if (originalClipboard) {
        Object.defineProperty(navigator, 'clipboard', originalClipboard);
      } else {
        Object.defineProperty(navigator, 'clipboard', { configurable: true, value: undefined });
      }
    }
  });

  it('auto-renews code before expires_at, keeps all shown codes active across overlap, ignores foreign codes, and handles No, block it', async () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2026-12-26T10:00:00.000Z'));

    let codeSeq = 0;
    const bridge = new MockRuntimeBridge((path, method, body) => {
      if (path === '/v1/app/relay/status' && method === 'GET') {
        return {
          enabled: true,
          mode: 'official',
          official_url: 'wss://aura-relay.kirana.dev',
          state: 'connected',
          relay_url: 'wss://aura-relay.kirana.dev',
          active_clients: 0,
        };
      }
      if (path === '/v1/app/operations/devices.list' && method === 'POST') {
        return { data: { rows: [] }, lines: [] };
      }
      if (path === '/v1/app/pair/code' && method === 'POST') {
        codeSeq += 1;
        return {
          code_id: `code_renew_${codeSeq}`,
          code: `1111-000${codeSeq}`,
          link: `https://aura-relay.kirana.dev/p#code=1111-000${codeSeq}`,
          uri: `aura://pair?code=1111-000${codeSeq}`,
          phone_ready: true,
          cli_command: 'aura node pair',
          requested_role: 'companion',
          include_mesh: false,
          fingerprint: 'sha256:abc',
          expires_at: new Date(Date.now() + 300_000).toISOString(),
          transport_mode: 'relay',
        };
      }
      if (path === '/v1/app/approvals' && method === 'GET') {
        return { approvals: [] };
      }
      if (path === '/v1/app/approvals/tok_overlap/resolve' && method === 'POST') {
        return { token_id: 'tok_overlap', decision: (body as { action: string }).action };
      }
      return {};
    });

    const client = new AuraWorkspaceClient(bridge);
    const foreignApproval = makePairingApproval({
      tokenId: 'tok_foreign',
      codeId: 'other_cli_code_99',
      deviceName: 'Foreign Tablet',
      matchNumber: '88',
    });

    const { rerender } = render(
      <RemoteAccessSettingsPanel
        client={client}
        doc={makeConfigDoc({ relayEnabled: true, relayUrl: 'wss://aura-relay.kirana.dev' })}
        approvals={[]}
        onApplyPatch={async () => true}
      />,
    );

    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });

    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Connect your phone' }));
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(screen.getByTestId('pair-step-2-scan')).toBeInTheDocument();
    expect(screen.getByTestId('phones-pair-qr-svg')).toHaveAttribute('data-code-id', 'code_renew_1');

    // Advance to 4m30s (30s before 5m expiry) -> auto-renews to code_renew_2
    await act(async () => {
      await vi.advanceTimersByTimeAsync(270_000);
      await Promise.resolve();
    });
    expect(screen.getByTestId('phones-pair-qr-svg')).toHaveAttribute('data-code-id', 'code_renew_2');

    // Foreign approval card must NOT move Step 2 forward
    rerender(
      <RemoteAccessSettingsPanel
        client={client}
        doc={makeConfigDoc({ relayEnabled: true, relayUrl: 'wss://aura-relay.kirana.dev' })}
        approvals={[foreignApproval]}
        onApplyPatch={async () => true}
      />,
    );
    expect(screen.getByTestId('pair-step-2-scan')).toBeInTheDocument();

    // First shown code_renew_1 redeemed right across overlap MUST move Step 2 forward
    const overlapApproval = makePairingApproval({
      tokenId: 'tok_overlap',
      codeId: 'code_renew_1',
      deviceName: 'Galaxy S25',
      matchNumber: '29',
      via: 'local',
    });
    rerender(
      <RemoteAccessSettingsPanel
        client={client}
        doc={makeConfigDoc({ relayEnabled: true, relayUrl: 'wss://aura-relay.kirana.dev' })}
        approvals={[foreignApproval, overlapApproval]}
        onApplyPatch={async () => true}
      />,
    );
    expect(screen.getByTestId('pair-step-3-approve')).toBeInTheDocument();
    expect(screen.getByTestId('pair-approve-match-number')).toHaveTextContent('29');

    // Clicking "No, block it" rejects and returns to Step 2 with a fresh code (code_renew_3)
    await act(async () => {
      fireEvent.click(screen.getByTestId('pair-approve-no-btn'));
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(screen.getByTestId('pair-step-2-scan')).toBeInTheDocument();
    expect(screen.getByTestId('phones-pair-qr-svg')).toHaveAttribute('data-code-id', 'code_renew_3');
  });

  it('starts directly at Step 2 when public_base_url is already public HTTPS and omits outside check on Step 4 for local via', async () => {
    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/relay/status' && method === 'GET') {
        return {
          enabled: false,
          mode: 'address',
          official_url: 'wss://aura-relay.kirana.dev',
          state: 'disabled',
          active_clients: 0,
        };
      }
      if (path === '/v1/app/operations/devices.list' && method === 'POST') {
        return { data: { rows: [] }, lines: [] };
      }
      if (path === '/v1/app/pair/code' && method === 'POST') {
        return {
          code_id: 'code_pub_1',
          code: '3344-5566',
          link: 'https://aura-relay.kirana.dev/p#v=1&code=3344-5566',
          uri: 'aura://pair?v=1&code=3344-5566',
          phone_ready: true,
          cli_command: 'aura node pair',
          requested_role: 'companion',
          include_mesh: false,
          fingerprint: 'sha256:abc',
          expires_at: new Date(Date.now() + 300_000).toISOString(),
          transport_mode: 'direct',
        };
      }
      if (path === '/v1/app/approvals/tok_local/resolve' && method === 'POST') {
        return { token_id: 'tok_local', decision: 'approve' };
      }
      return {};
    });

    const onResolve = vi.fn(async () => undefined);
    const { rerender } = render(
      <RemoteAccessSettingsPanel
        client={new AuraWorkspaceClient(bridge)}
        doc={makeConfigDoc({ publicBaseUrl: 'https://aura.example.com' })}
        approvals={[]}
        onResolveApproval={onResolve}
        onApplyPatch={async () => true}
      />,
    );

    await waitFor(() => expect(screen.getByTestId('connection-summary-headline')).toHaveTextContent(
      'Connection: On, through your own address',
    ));
    await waitFor(() => expect(screen.getByRole('button', { name: 'Connect your phone' })).toBeInTheDocument());

    fireEvent.click(screen.getByRole('button', { name: 'Connect your phone' }));
    await waitFor(() => expect(screen.getByTestId('pair-step-2-scan')).toBeInTheDocument());

    rerender(
      <RemoteAccessSettingsPanel
        client={new AuraWorkspaceClient(bridge)}
        doc={makeConfigDoc({ publicBaseUrl: 'https://aura.example.com' })}
        approvals={[
          makePairingApproval({
            tokenId: 'tok_local',
            codeId: 'code_pub_1',
            deviceName: 'Home Phone',
            matchNumber: '61',
            via: 'local',
          }),
        ]}
        onResolveApproval={onResolve}
        onApplyPatch={async () => true}
      />,
    );

    await waitFor(() => expect(screen.getByTestId('pair-step-3-approve')).toBeInTheDocument());
    fireEvent.click(screen.getByTestId('pair-approve-yes-btn'));
    await waitFor(() => expect(screen.getByTestId('pair-step-4-done')).toBeInTheDocument());
    expect(screen.getByText('Home Phone is connected')).toBeInTheDocument();
    expect(screen.queryByTestId('pair-done-outside-check')).not.toBeInTheDocument();
  });

  it('supports check-address (ok, no_answer, private, other_server) and custom wss:// relay flows', async () => {
    let checkResult = 'no_answer';
    const enableModes: Array<Record<string, unknown>> = [];
    const bridge = new MockRuntimeBridge((path, method, body) => {
      if (path === '/v1/app/relay/status' && method === 'GET') {
        return {
          enabled: false,
          mode: 'off',
          official_url: 'wss://aura-relay.kirana.dev',
          state: 'disabled',
          active_clients: 0,
        };
      }
      if (path === '/v1/app/operations/devices.list' && method === 'POST') {
        return { data: { rows: [] }, lines: [] };
      }
      if (path === '/v1/app/relay/check-address' && method === 'POST') {
        return { result: checkResult };
      }
      if (path === '/v1/app/config/challenge' && method === 'POST') {
        return {
          nonce: 'n'.repeat(32),
          domain: 'aura-config-apply-v1',
          device_id: 'dev_web_1',
          action_kind: 'config_apply',
          base_revision: 5,
          payload_sha256: 'e'.repeat(64),
          expires_at: new Date(Date.now() + 60_000).toISOString(),
        };
      }
      if (path === '/v1/app/relay/enable' && method === 'POST') {
        enableModes.push((body || {}) as Record<string, unknown>);
        return {
          enabled: (body as { mode?: string })?.mode === 'custom',
          mode: (body as { mode?: string })?.mode || 'address',
          official_url: 'wss://aura-relay.kirana.dev',
          state: (body as { mode?: string })?.mode === 'custom' ? 'connected' : 'disabled',
          active_clients: 0,
        };
      }
      if (path === '/v1/app/pair/code' && method === 'POST') {
        return {
          code_id: 'code_addr_1',
          code: '9988-7766',
          link: 'https://aura-relay.kirana.dev/p#v=1&code=9988-7766',
          uri: 'aura://pair?v=1&code=9988-7766',
          phone_ready: true,
          cli_command: 'aura node pair',
          requested_role: 'companion',
          include_mesh: false,
          fingerprint: 'sha256:abc',
          expires_at: new Date(Date.now() + 300_000).toISOString(),
          transport_mode: 'direct',
        };
      }
      return {};
    });

    render(
      <RemoteAccessSettingsPanel
        client={new AuraWorkspaceClient(bridge)}
        doc={makeConfigDoc()}
        onApplyPatch={async () => true}
      />,
    );

    await waitFor(() => expect(screen.getByRole('button', { name: 'Connect your phone' })).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: 'Connect your phone' }));
    await waitFor(() => expect(screen.getByTestId('pair-step-1-start')).toBeInTheDocument());

    fireEvent.click(screen.getByTestId('pair-use-own-address-btn'));
    await waitFor(() => expect(screen.getByTestId('pair-step-1-address')).toBeInTheDocument());

    fireEvent.change(screen.getByTestId('own-address-input'), {
      target: { value: 'http://aura.example.com' },
    });
    fireEvent.click(screen.getByTestId('own-address-submit-btn'));
    expect(screen.getByTestId('own-address-validation-error')).toHaveTextContent(/https:\/\//i);

    // other_server: NO "Use it anyway"
    checkResult = 'other_server';
    fireEvent.change(screen.getByTestId('own-address-input'), {
      target: { value: 'https://other.example.com' },
    });
    fireEvent.click(screen.getByTestId('own-address-submit-btn'));
    await waitFor(() => expect(screen.getByText('A different Aura answers there')).toBeInTheDocument());
    expect(screen.queryByTestId('address-use-anyway-btn')).not.toBeInTheDocument();

    // private: allows "Use it anyway"
    checkResult = 'private';
    fireEvent.change(screen.getByTestId('own-address-input'), {
      target: { value: 'https://192.168.1.50:8285' },
    });
    fireEvent.click(screen.getByTestId('own-address-submit-btn'));
    await waitFor(() => expect(screen.getByText('This address only works at home')).toBeInTheDocument());
    expect(screen.getByTestId('address-use-anyway-btn')).toBeInTheDocument();

    // no_answer: allows "Use it anyway" and proceeds to Step 2
    checkResult = 'no_answer';
    fireEvent.change(screen.getByTestId('own-address-input'), {
      target: { value: 'https://aura.example.com' },
    });
    fireEvent.click(screen.getByTestId('own-address-submit-btn'));
    await waitFor(() => expect(screen.getByText('No answer at this address')).toBeInTheDocument());
    expect(screen.getByText(/Aura asked aura\.example\.com and got no answer/)).toBeInTheDocument();

    fireEvent.click(screen.getByTestId('address-use-anyway-btn'));
    await waitFor(() => expect(screen.getByTestId('pair-step-2-scan')).toBeInTheDocument());
    expect(enableModes).toHaveLength(1);
    expect(enableModes[0]).toMatchObject({ mode: 'address', address: 'https://aura.example.com' });
  });

  it('supports Pause, Resume, Rename, Disconnect, Turn off warning naming affected phones, Technical details, and Sessions link', async () => {
    const devicesList: PairedAppDeviceItem[] = [
      makePhone({ id: 'dev_p1', name: 'Pixel 9', via: 'relay' }),
      makePhone({ id: 'dev_p2', name: 'Galaxy Tab', via: 'relay' }),
      makePhone({ id: 'dev_p3', name: 'Home Spare', via: 'local' }),
    ];
    let relayState: RelayStatusResponse['state'] = 'connected';
    const opsCalled: Array<{ op: string; input: unknown }> = [];
    const patchesApplied: Array<Record<string, unknown>> = [];

    const bridge = new MockRuntimeBridge((path, method, body) => {
      if (path === '/v1/app/config' && method === 'GET') {
        return makeConfigDoc({ relayEnabled: true, relayUrl: 'wss://aura-relay.kirana.dev' });
      }
      if (path === '/v1/app/relay/status' && method === 'GET') {
        return {
          enabled: true,
          mode: 'official',
          official_url: 'wss://aura-relay.kirana.dev',
          state: relayState,
          relay_url: 'wss://aura-relay.kirana.dev',
          route_id: 'route_xyz',
          active_clients: relayState === 'connected' ? 2 : 0,
          last_connected_at: '2026-12-25T11:30:00Z',
        };
      }
      if (path === '/v1/app/relay/disconnect' && method === 'POST') {
        relayState = 'paused';
        return { disconnected: true, state: 'paused', closed_sessions: 2 };
      }
      if (path === '/v1/app/relay/reconnect' && method === 'POST') {
        relayState = 'connected';
        return { reconnecting: true, state: 'connected' };
      }
      if (path === '/v1/app/operations/devices.list' && method === 'POST') {
        return { data: { rows: devicesList }, lines: [] };
      }
      if (path === '/v1/app/operations/devices.rename' && method === 'POST') {
        const input = (body as { input: { id: string; name: string } }).input;
        opsCalled.push({ op: 'devices.rename', input });
        return { data: input, lines: [] };
      }
      if (path === '/v1/app/operations/devices.revoke' && method === 'POST') {
        const input = (body as { input: { id: string } }).input;
        opsCalled.push({ op: 'devices.revoke', input });
        return { data: input, lines: [] };
      }
      if (path.startsWith('/v1/app/identity') && method === 'GET') {
        return {
          fingerprint: 'sha256:9988776655443322',
          public_key_ed25519: 'pub',
          public_base_url: 'http://127.0.0.1:8285',
          nonce: 'n',
          signature: 's',
        };
      }
      if (path === '/v1/app/config/validate' && method === 'POST') {
        return {
          valid: true,
          tier_required: 1,
          biometric_required: false,
          restart_required: false,
          canonical_patch_sha256: 'a'.repeat(64),
          diff: [],
        };
      }
      if (path === '/v1/app/config/apply' && method === 'POST') {
        patchesApplied.push((body as { patch: Record<string, unknown> }).patch);
        return {
          revision: 6,
          active_revision: 6,
          global_revision: 6,
          node_local_revision: 2,
          tier_applied: 1,
          restart_required: false,
          pending_restart: false,
          pending_restart_fields: [],
          biometric_verified: true,
        };
      }
      if (path === '/v1/app/web/sessions' && method === 'GET') {
        return { sessions: [] };
      }
      if (path === '/v1/app/node/targets' && method === 'GET') {
        return { targets: [] };
      }
      return {};
    });

    render(
      <SettingsHub
        client={new AuraWorkspaceClient(bridge)}
        initialSection="remote_access"
        deviceId="dev_web_1"
      />,
    );

    await waitFor(() => expect(screen.getByTestId('device-row-dev_p1')).toBeInTheDocument());
    expect(screen.getByTestId('connection-summary-headline')).toHaveTextContent(
      "Connection: On, through Aura's connection service",
    );

    // Rename Pixel 9
    fireEvent.click(screen.getByTestId('rename-device-btn-dev_p1'));
    fireEvent.change(screen.getByLabelText('New name for Pixel 9'), {
      target: { value: 'Work Pixel' },
    });
    fireEvent.click(screen.getByTestId('save-rename-btn-dev_p1'));
    await waitFor(() => expect(screen.getByTestId('device-row-dev_p1')).toHaveTextContent('Work Pixel'));
    expect(opsCalled[0]).toEqual({
      op: 'devices.rename',
      input: { id: 'dev_p1', name: 'Work Pixel' },
    });

    // Disconnect Home Spare
    fireEvent.click(screen.getByTestId('disconnect-device-btn-dev_p3'));
    await waitFor(() => expect(screen.queryByTestId('device-row-dev_p3')).not.toBeInTheDocument());
    expect(opsCalled[1]).toEqual({
      op: 'devices.revoke',
      input: { id: 'dev_p3' },
    });

    // Pause & Resume
    fireEvent.click(screen.getByTestId('connection-pause-btn'));
    await waitFor(() =>
      expect(screen.getByTestId('connection-summary-headline')).toHaveTextContent(
        "Paused. Your phones can't reach Aura.",
      ),
    );
    fireEvent.click(screen.getByTestId('connection-resume-btn'));
    await waitFor(() =>
      expect(screen.getByTestId('connection-summary-headline')).toHaveTextContent(
        "Connection: On, through Aura's connection service",
      ),
    );

    // Turn off warning names the 2 affected phones ("Work Pixel and Galaxy Tab")
    fireEvent.click(screen.getByTestId('connection-turn-off-btn'));
    await waitFor(() => expect(screen.getByTestId('turn-off-affected-warning')).toBeInTheDocument());
    expect(screen.getByTestId('turn-off-affected-warning')).toHaveTextContent('2 phones will stop working');
    expect(screen.getByTestId('turn-off-affected-warning')).toHaveTextContent('Work Pixel and Galaxy Tab');

    fireEvent.click(screen.getByTestId('keep-connection-on-btn'));
    expect(screen.queryByTestId('turn-off-affected-warning')).not.toBeInTheDocument();

    fireEvent.click(screen.getByTestId('connection-turn-off-btn'));
    await waitFor(() => expect(screen.getByTestId('confirm-turn-off-btn')).toBeInTheDocument());
    fireEvent.click(screen.getByTestId('confirm-turn-off-btn'));
    await waitFor(() => expect(patchesApplied).toHaveLength(1));
    expect(patchesApplied[0]).toEqual({
      channels: {
        app: {
          phone_address: '',
          relay: { enabled: false },
        },
      },
    });

    // Technical details collapsible
    const details = screen.getByTestId('connection-technical-details') as HTMLDetailsElement;
    expect(details.open).toBe(false);
    details.open = true;
    fireEvent(details, new Event('toggle'));
    await waitFor(() => expect(details).toHaveTextContent('sha256:9988776655443322'));

    // SessionsSettingsScreen links to Phones and computers
    fireEvent.click(screen.getByRole('button', { name: 'Active Sessions & Apps' }));
    await waitFor(() => expect(screen.getByTestId('sessions-connect-phone-btn')).toBeInTheDocument());
    fireEvent.click(screen.getByTestId('sessions-connect-phone-btn'));
    await waitFor(() => expect(screen.getByTestId('phones-and-computers-panel')).toBeInTheDocument());
  });

  it('keeps Step 3 open when 2s listApprovals poll beats WS approvals prop, and closes cleanly on external settlement', async () => {
    vi.useFakeTimers();
    try {
      const card = makePairingApproval({
        tokenId: 'tok_poll_1',
        codeId: 'code_poll_1',
        deviceName: 'Pixel Poll',
        matchNumber: '73',
      });
      const card2 = makePairingApproval({
        tokenId: 'tok_poll_2',
        codeId: 'code_poll_1',
        deviceName: 'Pixel WS Later',
        matchNumber: '19',
      });
      let pollApprovals: ApprovalCard[] = [];
      let singleApprovalState: string = 'pending';
      let devices: PairedAppDeviceItem[] = [];

      const bridge = new MockRuntimeBridge(async (path, method) => {
        if (path === '/v1/app/relay/status' && method === 'GET') {
          return {
            enabled: true,
            mode: 'official',
            official_url: 'wss://aura-relay.kirana.dev',
            state: 'connected',
            relay_url: 'wss://aura-relay.kirana.dev',
            route_id: 'route_poll',
            active_clients: 0,
            last_error: '',
          };
        }
        if (path === '/v1/app/operations/devices.list' && method === 'POST') {
          return { data: { rows: devices }, lines: [] };
        }
        if (path === '/v1/app/pair/code' && method === 'POST') {
          return {
            code_id: 'code_poll_1',
            code: '7777-8888',
            link: 'https://aura-relay.kirana.dev/p#code=7777-8888',
            uri: 'aura://pair?code=7777-8888',
            phone_ready: true,
            cli_command: 'aura node pair',
            requested_role: 'companion',
            include_mesh: false,
            fingerprint: 'sha256:poll',
            expires_at: new Date(Date.now() + 300_000).toISOString(),
            transport_mode: 'relay',
          };
        }
        if (path === '/v1/app/approvals' && method === 'GET') {
          return { approvals: pollApprovals };
        }
        if (path === '/v1/app/approvals/tok_poll_1' && method === 'GET') {
          return { ...card, state: singleApprovalState };
        }
        if (path === '/v1/app/approvals/tok_poll_2' && method === 'GET') {
          return { ...card2, state: 'pending' };
        }
        return {};
      });

      const client = new AuraWorkspaceClient(bridge);
      const { rerender } = render(
        <RemoteAccessSettingsPanel
          client={client}
          doc={makeConfigDoc({ relayEnabled: true, relayUrl: 'wss://aura-relay.kirana.dev' })}
          approvals={[]}
          onApplyPatch={async () => true}
        />,
      );

      await act(async () => {
        await Promise.resolve();
        await Promise.resolve();
      });

      await act(async () => {
        fireEvent.click(screen.getByRole('button', { name: 'Connect your phone' }));
        await Promise.resolve();
        await Promise.resolve();
      });
      expect(screen.getByTestId('pair-step-2-scan')).toBeInTheDocument();

      // Poll discovers approval while WS `approvals` prop is still `[]`
      pollApprovals = [card];
      await act(async () => {
        await vi.advanceTimersByTimeAsync(2_100);
        await Promise.resolve();
      });

      expect(screen.getByTestId('pair-step-3-approve')).toBeInTheDocument();
      expect(screen.getByTestId('pair-approve-match-number')).toHaveTextContent('73');

      // Re-rendering with stale `approvals={[]}` and advancing while pending must NOT kick back to overview
      rerender(
        <RemoteAccessSettingsPanel
          client={client}
          doc={makeConfigDoc({ relayEnabled: true, relayUrl: 'wss://aura-relay.kirana.dev' })}
          approvals={[]}
          onApplyPatch={async () => true}
        />,
      );
      await act(async () => {
        await vi.advanceTimersByTimeAsync(2_100);
        await Promise.resolve();
      });
      expect(screen.getByTestId('pair-step-3-approve')).toBeInTheDocument();

      // Case 1: Settled externally while WS stayed offline (`GET /v1/app/approvals/tok_poll_1` -> approved)
      singleApprovalState = 'approved';
      devices = [makePhone({ id: 'dev_poll_1', name: 'Pixel Poll', via: 'relay' })];
      await act(async () => {
        await vi.advanceTimersByTimeAsync(2_100);
        await Promise.resolve();
        await Promise.resolve();
      });
      expect(screen.getByTestId('phones-and-computers-panel')).toBeInTheDocument();
      expect(screen.getByTestId('device-row-dev_poll_1')).toHaveTextContent('Pixel Poll');

      // Case 2: Poll opens Step 3 first, WS catches up with `approvals={[card2]}`, then WS settles (`approvals={[]}`)
      pollApprovals = [card2];
      singleApprovalState = 'pending';
      await act(async () => {
        fireEvent.click(screen.getByRole('button', { name: 'Connect a phone' }));
        await Promise.resolve();
        await Promise.resolve();
      });
      expect(screen.getByTestId('pair-step-2-scan')).toBeInTheDocument();

      await act(async () => {
        await vi.advanceTimersByTimeAsync(2_100);
        await Promise.resolve();
      });
      expect(screen.getByTestId('pair-step-3-approve')).toBeInTheDocument();

      // WS catches up with `card2`
      rerender(
        <RemoteAccessSettingsPanel
          client={client}
          doc={makeConfigDoc({ relayEnabled: true, relayUrl: 'wss://aura-relay.kirana.dev' })}
          approvals={[card2]}
          onApplyPatch={async () => true}
        />,
      );
      expect(screen.getByTestId('pair-step-3-approve')).toBeInTheDocument();

      // WS later settles `card2` (`approvals={[]}`) -> closes back to overview
      rerender(
        <RemoteAccessSettingsPanel
          client={client}
          doc={makeConfigDoc({ relayEnabled: true, relayUrl: 'wss://aura-relay.kirana.dev' })}
          approvals={[]}
          onApplyPatch={async () => true}
        />,
      );
      await act(async () => {
        await Promise.resolve();
        await Promise.resolve();
      });
      expect(screen.getByTestId('phones-and-computers-panel')).toBeInTheDocument();
    } finally {
      vi.useRealTimers();
    }
  });
});
