import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { AuraApiError, AuraWorkspaceClient } from '../api/client';
import {
  parseApprovalCardResponse,
  parseDevicePushChangedPayload,
  parsePairCodeResponse,
  parsePairedDeviceRows,
  parsePushResultPayload,
  parseRelayCheckAddressResponse,
  parseRelayStatusResponse,
} from '../api/relayParsers';
import type { ApprovalCard, ConfigDocumentResponse, HubFrame, PairedAppDeviceItem } from '../api/types';
import { RemoteAccessSettingsPanel } from '../features/settings/RemoteAccessSettingsPanel';
import { MockRuntimeBridge } from './mockBridge';

interface DirectoryEntry {
  name: string;
  isDirectory: () => boolean;
}

interface NodeFsMinimal {
  existsSync(filePath: string): boolean;
  readdirSync(path: string, options: { withFileTypes: true }): DirectoryEntry[];
  readFileSync(filePath: string, encoding: 'utf8'): string;
}

interface NodePathMinimal {
  resolve(...segments: string[]): string;
}

function makeDoc(overrides?: {
  revision?: number;
  relayEnabled?: boolean;
  relayUrl?: string;
  publicBaseUrl?: string;
  phoneAddress?: string;
  gatewayAllowed?: boolean;
  configMode?: string;
}): ConfigDocumentResponse {
  const rev = overrides?.revision ?? 3;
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
          push: {
            gateway_allowed: overrides?.gatewayAllowed ?? true,
          },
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

function collectVisibleTextOutsideTechnicalDetails(root: HTMLElement): string {
  const clone = root.cloneNode(true) as HTMLElement;
  for (const details of clone.querySelectorAll('details')) {
    details.remove();
  }
  return clone.textContent || '';
}

function assertNoForbiddenWizardWords(root: HTMLElement) {
  const text = collectVisibleTextOutsideTechnicalDetails(root);
  for (const pattern of [
    /\bpairing uri\b/i,
    /\bendpoint\b/i,
    /\btoken\b/i,
    /\bcapability\b/i,
    /\bcapabilities\b/i,
    /\bnode\b/i,
    /\bserver pin\b/i,
  ]) {
    expect(text).not.toMatch(pattern);
  }
  const withoutBiometricPhrase = text.replace(/fingerprint or face/gi, '');
  expect(withoutBiometricPhrase).not.toMatch(/\bfingerprint\b/i);
}

describe('Phones and computers: AC-04, AC-18, AC-19, State Matrix, and Accessibility', () => {
  afterEach(() => {
    document.documentElement.removeAttribute('data-theme');
    document.documentElement.removeAttribute('data-palette');
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it('AC-04: web and desktop production sources contain zero VITE_AURA_PUBLIC_RELAY_* and zero relay addresses of their own', async () => {
    const fsModName = 'node:fs';
    const pathModName = 'node:path';
    const fs = (await import(/* @vite-ignore */ fsModName)) as NodeFsMinimal;
    const pathMod = (await import(/* @vite-ignore */ pathModName)) as NodePathMinimal;

    const collectFiles = (dir: string, exts: readonly string[], skipDirs: ReadonlySet<string>): string[] => {
      if (!fs.existsSync(dir)) return [];
      return fs.readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
        const full = pathMod.resolve(dir, entry.name);
        if (entry.isDirectory()) {
          return skipDirs.has(entry.name) ? [] : collectFiles(full, exts, skipDirs);
        }
        return exts.some((ext) => entry.name.endsWith(ext)) ? [full] : [];
      });
    };

    const webFiles = collectFiles(
      pathMod.resolve('src'),
      ['.ts', '.tsx', '.js', '.css'],
      new Set(['test', 'node_modules', 'dist']),
    );
    const desktopFiles = [
      ...collectFiles(
        pathMod.resolve('..', '..', 'clients', 'desktop', 'src-tauri', 'src'),
        ['.rs'],
        new Set(['target']),
      ),
      ...collectFiles(
        pathMod.resolve('..', '..', 'clients', 'desktop', 'crates'),
        ['.rs'],
        new Set(['target']),
      ),
      pathMod.resolve('..', '..', 'clients', 'desktop', 'package.json'),
      pathMod.resolve('package.json'),
    ].filter((f) => fs.existsSync(f));

    const allFiles = [...webFiles, ...desktopFiles];
    expect(allFiles.length).toBeGreaterThan(30);

    const violations: string[] = [];
    for (const file of allFiles) {
      const src = fs.readFileSync(file, 'utf8');
      if (src.includes('VITE_AURA_PUBLIC_RELAY_')) {
        violations.push(`${file}: contains VITE_AURA_PUBLIC_RELAY_`);
      }
      if (/aura-relay\.kirana\.dev/i.test(src)) {
        violations.push(`${file}: contains hardcoded official relay address`);
      }
    }
    expect(violations).toEqual([]);
  });

  it('AC-19: parses real-server fixtures matching every response field in testdata/golden/app-contracts.json', async () => {
    const fsModName = 'node:fs';
    const pathModName = 'node:path';
    const fs = (await import(/* @vite-ignore */ fsModName)) as NodeFsMinimal;
    const pathMod = (await import(/* @vite-ignore */ pathModName)) as NodePathMinimal;
    const manifest = JSON.parse(
      fs.readFileSync(pathMod.resolve('..', '..', 'testdata', 'golden', 'app-contracts.json'), 'utf8'),
    ) as {
      rest_endpoints: Array<{ method: string; path: string; response_fields?: string[] }>;
      operations: Array<{ id: string; output: { fields?: string[] } }>;
    };

    const relayStatusEp = manifest.rest_endpoints.find(
      (e) => e.method === 'GET' && e.path === '/v1/app/relay/status',
    );
    const checkAddressEp = manifest.rest_endpoints.find(
      (e) => e.method === 'POST' && e.path === '/v1/app/relay/check-address',
    );
    const pairCodeEp = manifest.rest_endpoints.find(
      (e) => e.method === 'POST' && e.path === '/v1/app/pair/code',
    );
    const approvalGetEp = manifest.rest_endpoints.find(
      (e) => e.method === 'GET' && e.path === '/v1/app/approvals/:token_id',
    );
    const devicesListOp = manifest.operations.find((o) => o.id === 'devices.list');

    expect(relayStatusEp?.response_fields).toEqual(
      expect.arrayContaining(['enabled', 'mode', 'official_url', 'state', 'relay_url', 'route_id', 'active_clients']),
    );
    expect(checkAddressEp?.response_fields).toEqual(['result']);
    expect(pairCodeEp?.response_fields).toEqual(
      expect.arrayContaining(['code_id', 'code', 'link', 'uri', 'phone_ready', 'expires_at']),
    );
    expect(approvalGetEp?.response_fields).toContain('pairing');
    expect(devicesListOp?.output.fields).toEqual(
      expect.arrayContaining(['id', 'name', 'platform', 'via', 'push', 'status']),
    );

    const parsedStatus = parseRelayStatusResponse({
      enabled: true,
      mode: 'official',
      official_url: 'wss://aura-relay.kirana.dev',
      state: 'connected',
      relay_url: 'wss://aura-relay.kirana.dev',
      route_id: 'route_golden_1',
      active_clients: 1,
      last_connected_at: '2026-12-26T00:00:00Z',
      last_error: '',
    });
    expect(parsedStatus.mode).toBe('official');
    expect(parsedStatus.official_url).toBe('wss://aura-relay.kirana.dev');

    const parsedCheck = parseRelayCheckAddressResponse({ result: 'ok' });
    expect(parsedCheck.result).toBe('ok');

    const parsedCode = parsePairCodeResponse({
      code_id: 'cid_golden_1',
      code: '1234-5678',
      link: 'https://aura-relay.kirana.dev/p#v=1&code=1234-5678',
      uri: 'aura://pair?v=1&code=1234-5678',
      phone_ready: true,
      cli_command: 'aura node pair',
      requested_role: 'companion',
      include_mesh: false,
      fingerprint: 'sha256:abc',
      expires_at: '2026-12-26T00:05:00Z',
      relay_url: 'wss://aura-relay.kirana.dev',
      relay_route_id: 'route_golden_1',
      transport_mode: 'relay',
    });
    expect(parsedCode.code_id).toBe('cid_golden_1');
    expect(parsedCode.phone_ready).toBe(true);

    const parsedRows = parsePairedDeviceRows({
      rows: [
        {
          id: 'dev_golden_01',
          name: 'Pixel 9',
          platform: 'android',
          via: 'relay',
          push: { state: 'off' },
          capabilities: 'chat,approvals',
          paired_at: '2026-12-26T00:00:00Z',
          last_seen_at: '2026-12-26T00:01:00Z',
          status: 'active',
        },
      ],
    });
    expect(parsedRows[0].via).toBe('relay');

    const parsedCard = parseApprovalCardResponse({
      token_id: 'tok_golden_1',
      approval_id: 'apr_1',
      kind: 'pairing',
      risk_class: 'trust_grant',
      fresh_approval: true,
      unlock_required: true,
      session_id: 'sys/pair',
      turn_id: 'pair_1',
      tool_name: 'devices.pair',
      tool_version: 'v1',
      arguments_digest: 'a'.repeat(64),
      card_text: 'Is this your phone?',
      standing_allowed: false,
      state: 'pending',
      pairing: {
        code_id: 'cid_golden_1',
        device_name: 'Pixel 9',
        platform: 'android',
        role: 'companion',
        match_number: '47',
        via: 'relay',
        abilities: ['Chat and see your history'],
      },
      created_at: '2026-12-26T00:00:00Z',
      expires_at: '2026-12-26T00:10:00Z',
    });
    expect(parsedCard.pairing?.code_id).toBe('cid_golden_1');
    expect(parsedCard.pairing?.match_number).toBe('47');
  });

  it('State Matrix: turning on + Cancel, service not reachable reuses proof within 60s, and settings managed by a file', async () => {
    let resolveEnable!: () => void;
    let enableAttempt = 0;
    let challengeCount = 0;
    let lockedMode = false;

    const bridge = new MockRuntimeBridge((path, method) => {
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
      if (path === '/v1/app/config/challenge' && method === 'POST') {
        challengeCount += 1;
        return {
          nonce: `nonce_${challengeCount}`,
          domain: 'aura-config-apply-v1',
          device_id: 'dev_web_1',
          action_kind: 'config_apply',
          base_revision: 3,
          payload_sha256: 'e'.repeat(64),
          expires_at: new Date(Date.now() + 60_000).toISOString(),
        };
      }
      if (path === '/v1/app/relay/enable' && method === 'POST') {
        enableAttempt += 1;
        if (lockedMode) {
          return new AuraApiError(409, 'config_locked', 'locked by file', {
            file: '/etc/aura/config.yaml',
          });
        }
        if (enableAttempt === 1) {
          return new Promise((res) => {
            resolveEnable = () =>
              res(new AuraApiError(502, 'relay_unreachable', 'relay server is unreachable'));
          });
        }
        if (enableAttempt === 2) {
          return new AuraApiError(502, 'relay_unreachable', 'relay server is unreachable');
        }
        return {
          enabled: true,
          mode: 'official',
          official_url: 'wss://aura-relay.kirana.dev',
          state: 'connected',
          relay_url: 'wss://aura-relay.kirana.dev',
          active_clients: 0,
        };
      }
      if (path === '/v1/app/pair/code' && method === 'POST') {
        return {
          code_id: 'code_retry_ok',
          code: '5544-3322',
          link: 'https://aura-relay.kirana.dev/p#v=1&code=5544-3322',
          uri: 'aura://pair?v=1&code=5544-3322',
          phone_ready: true,
          cli_command: 'aura node pair',
          requested_role: 'companion',
          include_mesh: false,
          fingerprint: 'sha256:abc',
          expires_at: new Date(Date.now() + 300_000).toISOString(),
          transport_mode: 'relay',
        };
      }
      return {};
    });

    const { container } = render(
      <RemoteAccessSettingsPanel
        client={new AuraWorkspaceClient(bridge)}
        doc={makeDoc()}
        onApplyPatch={async () => true}
      />,
    );

    await waitFor(() => expect(screen.getByRole('button', { name: 'Connect your phone' })).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: 'Connect your phone' }));
    await waitFor(() => expect(screen.getByTestId('pair-step-1-start')).toBeInTheDocument());
    assertNoForbiddenWizardWords(container);

    // Computer: turning on + Cancel
    fireEvent.click(screen.getByTestId('pair-turn-on-official-btn'));
    await waitFor(() => expect(screen.getByTestId('pair-turn-on-official-btn')).toHaveTextContent('Turning on'));
    expect(screen.getByTestId('pair-turn-on-official-btn')).toHaveAttribute('aria-busy', 'true');
    expect(screen.getByTestId('pair-turn-on-cancel-btn')).toBeInTheDocument();
    // The request is sent after the passkey step: cancel one that is under way.
    await waitFor(() => expect(enableAttempt).toBe(1));
    fireEvent.click(screen.getByTestId('pair-turn-on-cancel-btn'));
    resolveEnable();
    await waitFor(() => expect(screen.getByTestId('pair-turn-on-official-btn')).toHaveTextContent(
      'Turn on and show the code',
    ));

    // Computer: service not reachable -> Try again reuses cached proof (same challengeCount!)
    fireEvent.click(screen.getByTestId('pair-turn-on-official-btn'));
    await waitFor(() => expect(screen.getByText("Couldn't turn this on")).toBeInTheDocument());
    expect(
      screen.getByText(
        "Aura can't reach the connection service. Check this computer's internet. Nothing was changed.",
      ),
    ).toBeInTheDocument();
    const challengesAfterFirst = challengeCount;

    fireEvent.click(screen.getByTestId('relay-unreachable-retry-btn'));
    await waitFor(() => expect(screen.getByTestId('pair-step-2-scan')).toBeInTheDocument());
    expect(challengeCount).toBe(challengesAfterFirst);

    // Computer: settings managed by a file
    lockedMode = true;
    fireEvent.click(screen.getByTestId('pair-step2-cancel-btn'));
    await waitFor(() => expect(screen.getByTestId('connection-turn-on-btn')).toBeInTheDocument());
    fireEvent.click(screen.getByTestId('connection-turn-on-btn'));
    await waitFor(() => expect(screen.getByTestId('pair-turn-on-official-btn')).toBeInTheDocument());
    fireEvent.click(screen.getByTestId('pair-turn-on-official-btn'));

    await waitFor(() => expect(screen.getByText('Your settings are managed by a file')).toBeInTheDocument());
    expect(screen.getByText(/\/etc\/aura\/config\.yaml/)).toBeInTheDocument();
    fireEvent.click(screen.getByTestId('config-locked-show-how-btn'));
    expect(screen.getByTestId('config-locked-instructions')).toHaveTextContent('enabled: true');
  });

  it('State Matrix: 16 devices already before showing code, and service lost later without pop-up', async () => {
    vi.useFakeTimers();
    const sixteenDevices: PairedAppDeviceItem[] = Array.from({ length: 16 }, (_, idx) => ({
      id: `dev_16_${idx}`,
      name: `Phone ${idx + 1}`,
      platform: 'android',
      via: 'relay',
      capabilities: 'chat',
      paired_at: '2026-12-25T10:00:00Z',
      last_seen_at: '2026-12-25T11:00:00Z',
      status: 'active',
    }));
    let pairCodeCalls = 0;

    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/relay/status' && method === 'GET') {
        return {
          enabled: true,
          mode: 'official',
          official_url: 'wss://aura-relay.kirana.dev',
          state: 'reconnecting',
          relay_url: 'wss://aura-relay.kirana.dev',
          active_clients: 0,
          last_connected_at: '2026-12-25T11:00:00Z',
          last_error: 'dial tcp: connection refused',
        };
      }
      if (path === '/v1/app/operations/devices.list' && method === 'POST') {
        return { data: { rows: sixteenDevices }, lines: [] };
      }
      if (path === '/v1/app/pair/code' && method === 'POST') {
        pairCodeCalls += 1;
        return {};
      }
      return {};
    });

    render(
      <RemoteAccessSettingsPanel
        client={new AuraWorkspaceClient(bridge)}
        doc={makeDoc({ relayEnabled: true, relayUrl: 'wss://aura-relay.kirana.dev' })}
        onApplyPatch={async () => true}
      />,
    );

    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });

    // Service lost later: Connection line says since when; no pop-up
    expect(screen.getByTestId('connection-summary-headline')).toHaveTextContent(/Service lost since/i);
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();

    // 16 devices already: appears BEFORE calling /v1/app/pair/code
    await act(async () => {
      fireEvent.click(screen.getByTestId('connect-phone-btn'));
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(screen.getByTestId('phones-device-limit-view')).toBeInTheDocument();
    expect(screen.getByText('You have 16 devices')).toBeInTheDocument();
    expect(screen.getByText('That is the most Aura allows. Disconnect one you no longer use.')).toBeInTheDocument();
    expect(pairCodeCalls).toBe(0);

    fireEvent.click(screen.getByTestId('device-limit-show-btn'));
    expect(screen.getByTestId('phones-and-computers-panel')).toBeInTheDocument();
  });

  it('AC-18 & Accessibility: renders cleanly in light and dark themes with zero forbidden words and keyboard/SR semantics', async () => {
    const bridge = new MockRuntimeBridge((path, method) => {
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
      return {};
    });

    for (const theme of ['light', 'dark'] as const) {
      document.documentElement.setAttribute('data-theme', theme);
      document.documentElement.setAttribute('data-palette', 'graphite');
      const { container, unmount } = render(
        <RemoteAccessSettingsPanel
          client={new AuraWorkspaceClient(bridge)}
          doc={makeDoc()}
          onApplyPatch={async () => true}
        />,
      );

      await waitFor(() => expect(screen.getByTestId('phones-empty-state')).toBeInTheDocument());
      assertNoForbiddenWizardWords(container);

      expect(screen.getByRole('region', { name: 'Phones' })).toBeInTheDocument();
      expect(screen.getByRole('region', { name: 'From outside your home' })).toBeInTheDocument();

      fireEvent.click(screen.getByRole('button', { name: 'Connect your phone' }));
      await waitFor(() => expect(screen.getByTestId('pair-step-1-start')).toBeInTheDocument());
      assertNoForbiddenWizardWords(container);
      unmount();
    }
  });

  it('auto-runs push test after pairing on device.push.changed, confirms arrival on push.result, and handles 30s timeout', async () => {
    vi.useFakeTimers();
    const devices: PairedAppDeviceItem[] = [];
    const testCalls: string[] = [];
    let testSeq = 0;

    const bridge = new MockRuntimeBridge((path, method) => {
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
        return { data: { rows: devices }, lines: [] };
      }
      if (path === '/v1/app/pair/code' && method === 'POST') {
        return {
          code_id: 'code_push_1',
          code: '1234-9876',
          link: 'https://aura-relay.kirana.dev/p#v=1&code=1234-9876',
          uri: 'aura://pair?v=1&code=1234-9876',
          phone_ready: true,
          cli_command: 'aura node pair',
          requested_role: 'companion',
          include_mesh: false,
          fingerprint: 'sha256:abc',
          expires_at: new Date(Date.now() + 300_000).toISOString(),
          transport_mode: 'relay',
        };
      }
      if (path === '/v1/app/approvals/tok_push_1/resolve' && method === 'POST') {
        devices.push({
          id: 'dev_pixel_push',
          name: 'Pixel 9',
          platform: 'android',
          via: 'relay',
          push: { state: 'off' },
          capabilities: 'chat,approvals,notifications',
          paired_at: '2026-12-26T10:00:00Z',
          last_seen_at: '2026-12-26T10:00:00Z',
          status: 'active',
        });
        return { token_id: 'tok_push_1', decision: 'approve' };
      }
      if (path === '/v1/app/devices/dev_pixel_push/push/test' && method === 'POST') {
        testSeq += 1;
        testCalls.push(`dlv_test_${testSeq}`);
        return { delivery_id: `dlv_test_${testSeq}` };
      }
      return {};
    });

    const client = new AuraWorkspaceClient(bridge);
    const approvalCard: ApprovalCard = {
      token_id: 'tok_push_1',
      approval_id: 'apr_push_1',
      kind: 'pairing',
      risk_class: 'trust_grant',
      fresh_approval: true,
      unlock_required: false,
      session_id: 'sys/pair',
      turn_id: 'pair_1',
      tool_name: 'devices.pair',
      tool_version: 'v1',
      arguments_digest: 'a'.repeat(64),
      card_text: 'Is this your phone?',
      standing_allowed: false,
      state: 'pending',
      pairing: {
        code_id: 'code_push_1',
        device_name: 'Pixel 9',
        platform: 'android',
        role: 'companion',
        match_number: '42',
        via: 'relay',
        abilities: ['Chat and see your history'],
      },
      created_at: '2026-12-26T10:00:00Z',
      expires_at: '2026-12-26T10:10:00Z',
    };

    const { container, rerender } = render(
      <RemoteAccessSettingsPanel
        client={client}
        doc={makeDoc({ relayEnabled: true, relayUrl: 'wss://aura-relay.kirana.dev' })}
        approvals={[]}
        latestPushFrame={null}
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

    rerender(
      <RemoteAccessSettingsPanel
        client={client}
        doc={makeDoc({ relayEnabled: true, relayUrl: 'wss://aura-relay.kirana.dev' })}
        approvals={[approvalCard]}
        latestPushFrame={null}
        onApplyPatch={async () => true}
      />,
    );
    expect(screen.getByTestId('pair-step-3-approve')).toBeInTheDocument();

    await act(async () => {
      fireEvent.click(screen.getByTestId('pair-approve-yes-btn'));
      await Promise.resolve();
      await Promise.resolve();
    });

    // Waiting for the phone's answer
    expect(screen.getByTestId('pair-step-4-done')).toBeInTheDocument();
    expect(screen.getByTestId('pair-done-waiting-phone')).toHaveTextContent(
      'Pixel 9 is asking you about notifications',
    );
    expect(screen.getByTestId('pair-done-skip-btn')).toHaveTextContent('Skip');
    expect(testCalls).toHaveLength(0);
    assertNoForbiddenWizardWords(container);

    // Phone registers notifications -> device.push.changed auto-triggers POST /v1/app/devices/dev_pixel_push/push/test
    const pushChangedFrame: HubFrame = {
      type: 'device.push.changed',
      stream: 'system',
      payload: { device_id: 'dev_pixel_push', state: 'on', provider: 'gateway' },
    };
    await act(async () => {
      rerender(
        <RemoteAccessSettingsPanel
          client={client}
          doc={makeDoc({ relayEnabled: true, relayUrl: 'wss://aura-relay.kirana.dev' })}
          approvals={[]}
          latestPushFrame={pushChangedFrame}
          onApplyPatch={async () => true}
        />,
      );
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(testCalls).toEqual(['dlv_test_1']);
    expect(screen.getByTestId('pair-done-sending-test')).toHaveTextContent('Sending a test');
    assertNoForbiddenWizardWords(container);

    // 30s passes with no ack -> "The test hasn't arrived yet" with Send another test + Skip
    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_000);
      await Promise.resolve();
    });
    expect(screen.getByTestId('pair-done-test-not-arrived')).toHaveTextContent("The test hasn't arrived yet");
    expect(screen.getByTestId('pair-done-retry-test-btn')).toHaveTextContent('Send another test');
    expect(screen.getByTestId('pair-done-skip-btn')).toHaveTextContent('Skip');
    assertNoForbiddenWizardWords(container);

    // Retry test -> push.result arrives after 2000ms -> "Test notification arrived" + Done
    await act(async () => {
      fireEvent.click(screen.getByTestId('pair-done-retry-test-btn'));
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(testCalls).toEqual(['dlv_test_1', 'dlv_test_2']);
    expect(screen.getByTestId('pair-done-sending-test')).toHaveTextContent('Sending a test');

    const pushResultFrame: HubFrame = {
      type: 'push.result',
      stream: 'system',
      payload: {
        device_id: 'dev_pixel_push',
        delivery_id: 'dlv_test_2',
        result: 'arrived',
        after_ms: 2000,
      },
    };
    await act(async () => {
      rerender(
        <RemoteAccessSettingsPanel
          client={client}
          doc={makeDoc({ relayEnabled: true, relayUrl: 'wss://aura-relay.kirana.dev' })}
          approvals={[]}
          latestPushFrame={pushResultFrame}
          onApplyPatch={async () => true}
        />,
      );
      await Promise.resolve();
    });

    expect(screen.getByTestId('pair-done-test-arrived')).toHaveTextContent('Test notification arrived');
    expect(screen.getByTestId('pair-done-test-arrived')).toHaveTextContent('2 seconds after I sent it');
    expect(screen.getByTestId('pair-done-btn')).toHaveTextContent('Done');
    assertNoForbiddenWizardWords(container);
  });

  it('survives reload from devices.list for arrived, unreachable, and off states, turns off push without disconnecting, and toggles gateway_allowed', async () => {
    const clearPushCalls: string[] = [];
    const testCalls: string[] = [];
    const appliedPatches: Array<Record<string, unknown>> = [];

    const persistedPhones: PairedAppDeviceItem[] = [
      {
        id: 'dev_arrived',
        name: 'Pixel Arrived',
        platform: 'android',
        via: 'relay',
        push: {
          state: 'on',
          provider: 'gateway',
          checked_at: '2026-12-26T10:00:00Z',
          check_result: 'arrived',
        },
        capabilities: 'chat,approvals,notifications',
        paired_at: '2026-12-25T10:00:00Z',
        last_seen_at: '2026-12-26T10:00:00Z',
        status: 'active',
      },
      {
        id: 'dev_lost',
        name: 'Pixel Lost',
        platform: 'android',
        via: 'relay',
        push: { state: 'unreachable' },
        capabilities: 'chat,approvals,notifications',
        paired_at: '2026-12-25T10:00:00Z',
        last_seen_at: '2026-12-26T09:00:00Z',
        status: 'active',
      },
      {
        id: 'dev_off',
        name: 'Pixel Off',
        platform: 'android',
        via: 'local',
        push: { state: 'off' },
        capabilities: 'chat,approvals,notifications',
        paired_at: '2026-12-25T10:00:00Z',
        last_seen_at: '2026-12-26T08:00:00Z',
        status: 'active',
      },
    ];

    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/relay/status' && method === 'GET') {
        return {
          enabled: true,
          mode: 'official',
          official_url: 'wss://aura-relay.kirana.dev',
          state: 'connected',
          relay_url: 'wss://aura-relay.kirana.dev',
          active_clients: 1,
        };
      }
      if (path === '/v1/app/operations/devices.list' && method === 'POST') {
        return { data: { rows: persistedPhones }, lines: [] };
      }
      if (path === '/v1/app/devices/dev_arrived/push' && method === 'DELETE') {
        clearPushCalls.push('dev_arrived');
        return undefined;
      }
      if (path === '/v1/app/devices/dev_lost/push/test' && method === 'POST') {
        testCalls.push('dev_lost');
        return { delivery_id: 'dlv_retry_lost' };
      }
      return {};
    });

    const { container } = render(
      <RemoteAccessSettingsPanel
        client={new AuraWorkspaceClient(bridge)}
        doc={makeDoc({ relayEnabled: true, relayUrl: 'wss://aura-relay.kirana.dev', gatewayAllowed: true })}
        onApplyPatch={async (patch) => {
          appliedPatches.push(patch);
          return true;
        }}
      />,
    );

    await waitFor(() => expect(screen.getByTestId('device-row-dev_arrived')).toBeInTheDocument());
    assertNoForbiddenWizardWords(container);

    // Reloaded status lines match devices.list push state
    expect(screen.getByTestId('device-push-status-dev_arrived')).toHaveTextContent('Test notification arrived');
    expect(screen.getByTestId('device-push-status-dev_lost')).toHaveTextContent(
      "Notifications don't reach this phone",
    );
    expect(screen.getByTestId('send-push-test-btn-dev_lost')).toHaveTextContent('Send a test');
    expect(screen.getByTestId('device-push-status-dev_off')).toHaveTextContent('Off. Questions wait in Inbox.');
    expect(screen.getByTestId('turn-on-push-btn-dev_off')).toHaveTextContent('Turn on');

    // Turning off notifications on dev_arrived calls DELETE /v1/app/devices/dev_arrived/push and keeps phone connected
    fireEvent.click(screen.getByTestId('turn-off-push-btn-dev_arrived'));
    await waitFor(() => expect(clearPushCalls).toEqual(['dev_arrived']));
    expect(screen.getByTestId('device-row-dev_arrived')).toBeInTheDocument();
    expect(screen.getByTestId('device-push-status-dev_arrived')).toHaveTextContent(
      'Off. Questions wait in Inbox.',
    );

    // Clicking Send a test on unreachable phone dispatches POST /v1/app/devices/dev_lost/push/test
    fireEvent.click(screen.getByTestId('send-push-test-btn-dev_lost'));
    await waitFor(() => expect(testCalls).toEqual(['dev_lost']));

    // Notifications global toggle & Learn more privacy disclosure
    const toggle = screen.getByTestId('gateway-allowed-toggle') as HTMLInputElement;
    expect(toggle.checked).toBe(true);
    expect(screen.getByTestId('phones-notifications-section')).toHaveTextContent(
      "Use Aura's service for notifications",
    );
    expect(screen.getByTestId('phones-notifications-section')).toHaveTextContent(
      "Messages pass through Aura's service and Google. Only your phone can read them.",
    );
    const learnMore = screen.getByTestId('notifications-learn-more') as HTMLDetailsElement;
    expect(learnMore).toHaveTextContent(/Neither sees title, text, event type, or reference/i);

    fireEvent.click(toggle);
    await waitFor(() => expect(appliedPatches).toHaveLength(1));
    expect(appliedPatches[0]).toEqual({
      channels: {
        app: {
          push: {
            gateway_allowed: false,
          },
        },
      },
    });
  });

  it('parses real-server push endpoints and system frames matching testdata/golden/app-contracts.json', async () => {
    const fsModName = 'node:fs';
    const pathModName = 'node:path';
    const fs = (await import(/* @vite-ignore */ fsModName)) as NodeFsMinimal;
    const pathMod = (await import(/* @vite-ignore */ pathModName)) as NodePathMinimal;
    const manifest = JSON.parse(
      fs.readFileSync(pathMod.resolve('..', '..', 'testdata', 'golden', 'app-contracts.json'), 'utf8'),
    ) as {
      rest_endpoints: Array<{
        method: string;
        path: string;
        auth?: string;
        request_fields?: string[];
        response_fields?: string[];
      }>;
    };

    const pushTestEp = manifest.rest_endpoints.find(
      (e) => e.method === 'POST' && e.path === '/v1/app/devices/:id/push/test',
    );
    const pushDeleteEp = manifest.rest_endpoints.find(
      (e) => e.method === 'DELETE' && e.path === '/v1/app/devices/:id/push',
    );
    const pushOptionsEp = manifest.rest_endpoints.find(
      (e) => e.method === 'GET' && e.path === '/v1/app/device/push/options',
    );
    const pushAckEp = manifest.rest_endpoints.find(
      (e) => e.method === 'POST' && e.path === '/v1/app/device/push/ack',
    );

    expect(pushTestEp?.response_fields).toContain('delivery_id');
    expect(pushDeleteEp).toEqual({
      method: 'DELETE',
      path: '/v1/app/devices/:id/push',
      auth: 'owner',
    });
    expect(pushOptionsEp?.response_fields).toEqual(
      expect.arrayContaining(['providers', 'gateway_url', 'fcm_project_id', 'vapid_public_key']),
    );
    expect(pushAckEp?.request_fields).toEqual(expect.arrayContaining(['delivery_id', 'shown']));

    const changed = parseDevicePushChangedPayload({
      device_id: 'dev_golden_01',
      state: 'on',
      provider: 'gateway',
    });
    expect(changed).toEqual({
      device_id: 'dev_golden_01',
      state: 'on',
      provider: 'gateway',
    });

    const result = parsePushResultPayload({
      device_id: 'dev_golden_01',
      delivery_id: 'dlv_golden_01',
      result: 'arrived',
      after_ms: 1850,
    });
    expect(result).toEqual({
      device_id: 'dev_golden_01',
      delivery_id: 'dlv_golden_01',
      result: 'arrived',
      after_ms: 1850,
    });
  });

  it('preserves fast push.result arriving before sendPushTest resolves and refreshes devices for unknown device_id and on Done', async () => {
    vi.useFakeTimers();
    let resolveTestHttp!: (val: { delivery_id: string }) => void;
    let devicesListCalls = 0;
    const rows: PairedAppDeviceItem[] = [
      {
        id: 'dev_fast',
        name: 'Fast Pixel',
        platform: 'android',
        via: 'relay',
        push: { state: 'on', provider: 'gateway' },
        capabilities: 'chat,notifications',
        paired_at: '2026-12-26T10:00:00Z',
        last_seen_at: '2026-12-26T10:00:00Z',
        status: 'active',
      },
    ];

    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/relay/status' && method === 'GET') {
        return {
          enabled: true,
          mode: 'official',
          official_url: 'wss://aura-relay.kirana.dev',
          state: 'connected',
          relay_url: 'wss://aura-relay.kirana.dev',
          active_clients: 1,
        };
      }
      if (path === '/v1/app/operations/devices.list' && method === 'POST') {
        devicesListCalls += 1;
        return { data: { rows: [...rows] }, lines: [] };
      }
      if (path === '/v1/app/devices/dev_fast/push/test' && method === 'POST') {
        return new Promise((resolve) => {
          resolveTestHttp = resolve;
        });
      }
      return {};
    });

    const client = new AuraWorkspaceClient(bridge);
    const { rerender } = render(
      <RemoteAccessSettingsPanel
        client={client}
        doc={makeDoc({ relayEnabled: true, relayUrl: 'wss://aura-relay.kirana.dev' })}
        latestPushFrame={null}
        onApplyPatch={async () => true}
      />,
    );

    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(screen.getByTestId('device-row-dev_fast')).toBeInTheDocument();

    // Start test (HTTP POST stays pending)
    await act(async () => {
      fireEvent.click(screen.getByTestId('send-push-test-btn-dev_fast'));
      await Promise.resolve();
    });
    expect(screen.getByTestId('device-push-status-dev_fast')).toHaveTextContent('Sending a test');

    // Fast WS push.result arrives BEFORE HTTP POST 202 resolves
    const fastResultFrame: HubFrame = {
      type: 'push.result',
      stream: 'system',
      payload: {
        device_id: 'dev_fast',
        delivery_id: 'dlv_fast_1',
        result: 'arrived',
        after_ms: 450,
      },
    };
    await act(async () => {
      rerender(
        <RemoteAccessSettingsPanel
          client={client}
          doc={makeDoc({ relayEnabled: true, relayUrl: 'wss://aura-relay.kirana.dev' })}
          latestPushFrame={fastResultFrame}
          onApplyPatch={async () => true}
        />,
      );
      await Promise.resolve();
    });
    expect(screen.getByTestId('device-push-status-dev_fast')).toHaveTextContent('Test notification arrived');

    // Now the HTTP 202 resolves with the same delivery_id -> must stay arrived and never time out after 30s
    await act(async () => {
      resolveTestHttp({ delivery_id: 'dlv_fast_1' });
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(screen.getByTestId('device-push-status-dev_fast')).toHaveTextContent('Test notification arrived');

    await act(async () => {
      await vi.advanceTimersByTimeAsync(35_000);
      await Promise.resolve();
    });
    expect(screen.getByTestId('device-push-status-dev_fast')).toHaveTextContent('Test notification arrived');

    // device.push.changed for a device_id not yet in devices triggers refreshDevices()
    const callsBeforeUnknown = devicesListCalls;
    rows.push({
      id: 'dev_newly_paired',
      name: 'New Pixel',
      platform: 'android',
      via: 'relay',
      push: { state: 'on', provider: 'gateway' },
      capabilities: 'chat,notifications',
      paired_at: '2026-12-26T10:05:00Z',
      last_seen_at: '2026-12-26T10:05:00Z',
      status: 'active',
    });
    const unknownDeviceFrame: HubFrame = {
      type: 'device.push.changed',
      stream: 'system',
      payload: {
        device_id: 'dev_newly_paired',
        state: 'on',
        provider: 'gateway',
      },
    };
    await act(async () => {
      rerender(
        <RemoteAccessSettingsPanel
          client={client}
          doc={makeDoc({ relayEnabled: true, relayUrl: 'wss://aura-relay.kirana.dev' })}
          latestPushFrame={unknownDeviceFrame}
          onApplyPatch={async () => true}
        />,
      );
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(devicesListCalls).toBeGreaterThan(callsBeforeUnknown);
    expect(screen.getByTestId('device-row-dev_newly_paired')).toBeInTheDocument();
  });
});
