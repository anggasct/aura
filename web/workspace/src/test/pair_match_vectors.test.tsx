import { act, fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { AuraWorkspaceClient } from '../api/client';
import type { ApprovalCard } from '../api/types';
import { TrustedApprovalOverlay } from '../components/TrustedApprovalOverlay';
import { DesktopProfileConnectScreen } from '../features/auth/DesktopProfileConnectScreen';
import { computePairMatchNumber } from '../platform/crypto';
import { MockRuntimeBridge } from './mockBridge';

interface NodeFsMinimal {
  readFileSync(filePath: string, encoding: 'utf8'): string;
}

interface NodePathMinimal {
  resolve(...segments: string[]): string;
}

interface NodeProcessMinimal {
  cwd(): string;
}

interface PairMatchVectorFile {
  version: number;
  domain: string;
  vectors: Array<{
    name: string;
    request_id: string;
    key_alg: string;
    encoding: string;
    public_key_b64: string;
    server_fingerprint: string;
    expected_sha256_hex: string;
    expected_number: string;
  }>;
}

async function loadPairMatchVectors(): Promise<PairMatchVectorFile> {
  const fsModName = 'node:fs';
  const pathModName = 'node:path';
  const fs = (await import(fsModName)) as NodeFsMinimal;
  const pathMod = (await import(pathModName)) as NodePathMinimal;
  const proc = (globalThis as unknown as { process?: NodeProcessMinimal }).process;
  const cwd = proc ? proc.cwd() : '.';
  const vectorPath = pathMod.resolve(cwd, '../../testdata/golden/pair-match-vectors.json');
  return JSON.parse(fs.readFileSync(vectorPath, 'utf8')) as PairMatchVectorFile;
}

describe('computePairMatchNumber shared golden vectors', () => {
  it('matches every Go/Kotlin/Rust test vector including SPKI DER and high-bit uint64', async () => {
    const parsed = await loadPairMatchVectors();
    expect(parsed.version).toBe(1);
    expect(parsed.domain).toBe('aura-pair-match-v1');
    expect(parsed.vectors.length).toBeGreaterThanOrEqual(6);

    for (const vec of parsed.vectors) {
      const got = await computePairMatchNumber({
        requestId: vec.request_id,
        keyAlg: vec.key_alg,
        publicKeyB64: vec.public_key_b64,
        serverFingerprint: vec.server_fingerprint,
      });
      expect(got, `vector ${vec.name}`).toBe(vec.expected_number);
    }
  });
});

describe('DesktopProfileConnectScreen split remote pairing shows match number', () => {
  it('calls pairRemoteStationStart, displays match number while waiting, then finishes via pairRemoteStationWait', async () => {
    let resolveWait!: (value: {
      profile_id: string;
      device_id: string;
      server_fingerprint: string;
      paired: boolean;
    }) => void;
    const waitPromise = new Promise<{
      profile_id: string;
      device_id: string;
      server_fingerprint: string;
      paired: boolean;
    }>((res) => {
      resolveWait = res;
    });

    const bridge = new MockRuntimeBridge(() => ({}));
    bridge.listProfiles = vi.fn(async () => []);
    bridge.upsertProfile = vi.fn(async (input) => ({
      ...input,
      created_at: '2026-12-25T00:00:00Z',
      updated_at: '2026-12-25T00:00:00Z',
    }));
    bridge.switchProfile = vi.fn(async () => undefined);
    bridge.pairRemoteStationStart = vi.fn(async () => ({
      profile_id: 'remote-aura-example-com',
      request_id: 'pair_desk_1',
      server_fingerprint: 'sha256:0123456789abcdef',
      match_number: '68',
      expires_at: '2026-12-25T00:10:00Z',
    }));
    bridge.pairRemoteStationWait = vi.fn(() => waitPromise);
    bridge.pairRemoteStationCancel = vi.fn(async () => undefined);

    const onConnected = vi.fn(async () => undefined);
    render(<DesktopProfileConnectScreen client={new AuraWorkspaceClient(bridge)} onConnected={onConnected} />);

    await act(async () => {
      await Promise.resolve();
    });

    fireEvent.click(screen.getByTestId('toggle-desktop-pair-btn'));
    fireEvent.change(screen.getByLabelText('Station URL'), { target: { value: 'https://aura.example.com' } });
    fireEvent.change(screen.getByLabelText('Pairing Setup Code'), { target: { value: 'abcd1234-efgh5678ijkl9012' } });

    await act(async () => {
      fireEvent.submit(screen.getByTestId('desktop-pair-form'));
      await Promise.resolve();
    });

    expect(screen.getByTestId('desktop-pair-match-number')).toHaveTextContent('68');
    expect(bridge.pairRemoteStationStart).toHaveBeenCalledTimes(1);
    expect(bridge.pairRemoteStationWait).toHaveBeenCalledWith({
      request_id: 'pair_desk_1',
      poll_timeout_secs: 300,
      poll_interval_ms: 1000,
    });

    await act(async () => {
      resolveWait({
        profile_id: 'remote-aura-example-com',
        device_id: 'dev_desk_1',
        server_fingerprint: 'sha256:0123456789abcdef',
        paired: true,
      });
      await waitPromise;
    });

    expect(onConnected).toHaveBeenCalledTimes(1);
  });

  it('suppresses error banner on user Cancel and cancels pending pairing on unmount', async () => {
    let rejectWait!: (err: Error) => void;
    const waitPromise = new Promise<{
      profile_id: string;
      device_id: string;
      server_fingerprint: string;
      paired: boolean;
    }>((_, rej) => {
      rejectWait = rej;
    });

    const bridge = new MockRuntimeBridge(() => ({}));
    bridge.listProfiles = vi.fn(async () => []);
    bridge.upsertProfile = vi.fn(async (input) => ({
      ...input,
      created_at: '2026-12-25T00:00:00Z',
      updated_at: '2026-12-25T00:00:00Z',
    }));
    bridge.pairRemoteStationStart = vi.fn(async () => ({
      profile_id: 'remote-aura-example-com',
      request_id: 'pair_desk_cancel_1',
      server_fingerprint: 'sha256:0123456789abcdef',
      match_number: '31',
      expires_at: '2026-12-25T00:10:00Z',
    }));
    bridge.pairRemoteStationWait = vi.fn(() => waitPromise);
    bridge.pairRemoteStationCancel = vi.fn(async () => undefined);

    const { unmount } = render(
      <DesktopProfileConnectScreen client={new AuraWorkspaceClient(bridge)} onConnected={vi.fn(async () => undefined)} />,
    );
    await act(async () => {
      await Promise.resolve();
    });

    fireEvent.click(screen.getByTestId('toggle-desktop-pair-btn'));
    fireEvent.change(screen.getByLabelText('Station URL'), { target: { value: 'https://aura.example.com' } });
    fireEvent.change(screen.getByLabelText('Pairing Setup Code'), { target: { value: 'abcd1234-efgh5678ijkl9012' } });
    await act(async () => {
      fireEvent.submit(screen.getByTestId('desktop-pair-form'));
      await Promise.resolve();
    });

    expect(screen.getByTestId('desktop-pair-match-number')).toHaveTextContent('31');

    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
      rejectWait(new Error('pairing request was cancelled'));
      await Promise.resolve();
    });

    expect(bridge.pairRemoteStationCancel).toHaveBeenCalledWith('pair_desk_cancel_1');
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();

    bridge.pairRemoteStationStart = vi.fn(async () => ({
      profile_id: 'remote-aura-example-com',
      request_id: 'pair_desk_unmount_2',
      server_fingerprint: 'sha256:0123456789abcdef',
      match_number: '42',
      expires_at: '2026-12-25T00:10:00Z',
    }));
    bridge.pairRemoteStationWait = vi.fn(
      () =>
        new Promise<{
          profile_id: string;
          device_id: string;
          server_fingerprint: string;
          paired: boolean;
        }>(() => undefined),
    );

    await act(async () => {
      fireEvent.submit(screen.getByTestId('desktop-pair-form'));
      await Promise.resolve();
    });

    expect(screen.getByTestId('desktop-pair-match-number')).toHaveTextContent('42');
    unmount();
    expect(bridge.pairRemoteStationCancel).toHaveBeenCalledWith('pair_desk_unmount_2');
  });
});

describe('TrustedApprovalOverlay pairing card formatting', () => {
  const baseCard: ApprovalCard = {
    token_id: 'apr_pair_1',
    approval_id: 'pairing:pair_1',
    kind: 'pairing',
    risk_class: 'trust_grant',
    fresh_approval: true,
    unlock_required: true,
    session_id: 'system/pairing/pair_1',
    turn_id: 'pair_1',
    tool_name: 'devices.pair',
    tool_version: 'v1',
    arguments_digest: 'a'.repeat(64),
    card_text: 'fallback',
    standing_allowed: false,
    state: 'pending',
    created_at: '2026-12-25T00:00:00Z',
    expires_at: '2026-12-25T00:10:00Z',
  };

  it('renders phone match number and plain-word abilities', () => {
    render(
      <TrustedApprovalOverlay
        approvals={[
          {
            ...baseCard,
            pairing: {
              code_id: 'abcd1234',
              device_name: 'Pixel 9',
              platform: 'android',
              role: 'companion',
              match_number: '47',
              via: 'relay',
              abilities: ['Chat and see your history', 'Answer questions and permissions'],
            },
          },
        ]}
        clarifications={[]}
        onResolveApproval={vi.fn(async () => undefined)}
        onAnswerClarification={vi.fn(async () => undefined)}
      />,
    );

    expect(screen.getByText('Is this your phone?')).toBeInTheDocument();
    expect(screen.getByTestId('approval-match-number-apr_pair_1')).toHaveTextContent('47');
    expect(screen.getByText('Chat and see your history')).toBeInTheDocument();
    expect(screen.getByText('Answer questions and permissions')).toBeInTheDocument();
  });

  it('renders computer title, plain-word role, and mesh details under Technical details', () => {
    render(
      <TrustedApprovalOverlay
        approvals={[
          {
            ...baseCard,
            token_id: 'apr_mesh_1',
            pairing: {
              code_id: 'abcd1234',
              device_name: 'Studio Linux',
              platform: 'linux',
              role: 'standalone',
              role_label: 'Standalone Aura computer (standby sync)',
              match_number: '31',
              via: 'local',
              abilities: ['Use Screen control and phone sensors, only after you turn them on'],
              mesh: {
                node_id: 'node-studio-1',
                mesh_role: 'standby',
                sig_alg: 'ed25519',
                sig_key_prefix: 'abcd1234',
                kem_alg: 'x25519',
                kem_key_prefix: 'ef567890',
                leader_notice: 'Single-leader fencing remains active for cron and bots.',
              },
            },
          },
        ]}
        clarifications={[]}
        onResolveApproval={vi.fn(async () => undefined)}
        onAnswerClarification={vi.fn(async () => undefined)}
      />,
    );

    expect(screen.getByText('Connect this computer to your Aura?')).toBeInTheDocument();
    expect(screen.getByText('Standalone Aura computer (standby sync)')).toBeInTheDocument();
    expect(screen.getByText('The other device must show the same number.')).toBeInTheDocument();
    expect(screen.getByText('Technical details')).toBeInTheDocument();
    expect(screen.getByText(/Single-leader fencing remains active/)).toBeInTheDocument();
  });
});
