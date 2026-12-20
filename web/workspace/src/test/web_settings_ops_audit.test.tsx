import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { AuraApiError, AuraWorkspaceClient } from '../api/client';
import type { CanvasInteractResponse, CanvasPanel, ConfigDocumentResponse, PatchPlan, WebMeResponse } from '../api/types';
import { PasskeyModal } from '../components/PasskeyModal';
import { PairScreen } from '../features/auth/PairScreen';
import { SetupWizard } from '../features/auth/SetupWizard';
import { A2UIRenderer } from '../features/canvas/A2UIRenderer';
import { OperationsHubScreen } from '../features/ops/OperationsHubScreen';
import { AdvancedInspectorScreen } from '../features/settings/AdvancedInspectorScreen';
import { BroadcastScreen } from '../features/settings/BroadcastScreen';
import { ChannelsScreen } from '../features/settings/ChannelsScreen';
import { MeshSettingsScreen } from '../features/settings/MeshSettingsScreen';
import { NodesSettingsScreen } from '../features/settings/NodesSettingsScreen';
import { SecurityScreen } from '../features/settings/SecurityScreen';
import { SettingsHub } from '../features/settings/SettingsHub';
import * as cryptoPlatform from '../platform/crypto';
import * as webauthnPlatform from '../platform/webauthn';
import { MockRuntimeBridge } from './mockBridge';

const BASE_ME: WebMeResponse = {
  device_id: 'dev_owner_1',
  owner_id: 'owner_1',
  device_name: 'Operator Browser',
  platform: 'web',
  capabilities: ['chat', 'approvals', 'desktop_use', 'config_admin'],
};

function makeBaseDoc(overrides?: Partial<ConfigDocumentResponse>): ConfigDocumentResponse {
  return {
    active_revision: 4,
    global_revision: 3,
    node_local_revision: 1,
    config_mode: 'ui',
    safe_mode: false,
    pending_restart: false,
    pending_restart_fields: [],
    etag: '"rev-4"',
    config: {
      models: {
        definitions: {
          primary: {
            provider: 'anthropic',
            model: 'claude-sonnet-4-5',
            api_key_ref: 'vault://anthropic_api_key',
          },
          local_ollama: {
            protocol: 'openai_chat_compat',
            model: 'llama3.3',
            base_url: 'http://127.0.0.1:11434/v1',
            capabilities: { egress_zone: 'local', context_tokens: 131072, tokenizer: 'heuristic' },
          },
          custom_proxy: {
            protocol: 'openai_chat_compat',
            model: 'gpt-4.1',
            base_url: 'https://proxy.example.com/v1/models',
            api_key_ref: 'vault://openai_api_key',
          },
        },
      },
      model_routes: {
        default: { candidates: ['primary', 'local_ollama'] },
        auxiliary: { candidates: ['primary'] },
      },
      usage: { daily_budget_micros: 10_000_000, monthly_budget_micros: 100_000_000 },
      agents: {
        definitions: [
          {
            id: 'aura',
            name: 'Aura',
            soul: 'Calm assistant',
            model_route: 'default',
            audience: 'owner',
            tools: ['read_file'],
            limits: { budget_tokens: 16000 },
          },
          {
            id: 'coder',
            name: 'Coder',
            soul: 'Focused engineer',
            model_route: 'default',
            audience: 'owner',
            tools: ['read_file'],
            limits: { budget_tokens: 24000 },
          },
        ],
      },
      channels: {
        discord: {
          enabled: true,
          accounts: [
            { name: 'primary', bot_token_ref: 'vault://discord_primary' },
            { name: 'secondary_bot', bot_token_ref: 'vault://discord_secondary', guild_id: 'g_2' },
          ],
        },
        telegram: {
          enabled: true,
          accounts: [
            { name: 'primary', bot_token_ref: 'vault://tg_primary' },
            { name: 'ops_bot', bot_token_ref: 'vault://tg_ops' },
          ],
        },
        email: { enabled: false },
      },
      security: { approval_mode: 'auto_safe', sandbox_mode: 'enforce' },
      reviewer: { enabled: true },
      access: { standing_grant_ttl: '24h' },
      broadcast: {
        timezone: 'UTC',
        min_dispatch_gap: '5m',
        max_digest_items: 10,
        quiet_hours: { enabled: false, start: '22:00', end: '07:00' },
      },
    },
    provenance: {},
    ...overrides,
  };
}

describe('OperationsHubScreen desktop panic and reviewer status', () => {
  it('avoids slash-delimited chat session pre-fill, handles desktop pause/resume errors, and loads reviewer status', async () => {
    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/operations/reviewer.status' && method === 'POST') {
        return {
          kind: 'operation',
          operation_id: 'reviewer.status',
          data: { enabled: true, paused: true },
          lines: ['paused: true'],
          untrusted_output: false,
          request_digest: 'req_1',
          performed: true,
        };
      }
      if (path === '/v1/app/desktop/sessions/desktop_active/pause' && method === 'POST') {
        return new AuraApiError(404, 'not_found', 'desktop session not active');
      }
      if (path === '/v1/app/desktop/sessions/desktop_active/resume' && method === 'POST') {
        return { session_id: 'desktop_active', state: 'running' };
      }
      return {};
    });

    const client = new AuraWorkspaceClient(bridge);
    const onPanic = vi.fn(async () => undefined);

    render(
      <OperationsHubScreen
        client={client}
        me={BASE_ME}
        initialTab="reviewer"
        approvals={[]}
        clarifications={[]}
        activeSessionId="main/app/chat_session_123"
        onResolveApproval={vi.fn(async () => undefined)}
        onAnswerClarification={vi.fn(async () => undefined)}
        onDesktopPanic={onPanic}
      />,
    );

    await waitFor(() => expect(screen.getByText('Paused')).toBeInTheDocument());

    fireEvent.click(screen.getByRole('button', { name: 'Desktop Panic' }));
    const input = screen.getByLabelText('Target Desktop Session ID') as HTMLInputElement;
    expect(input.value).toBe('desktop_active');

    fireEvent.click(screen.getByRole('button', { name: 'Pause Desktop Session' }));
    await waitFor(() => expect(screen.getByText('desktop session not active')).toBeInTheDocument());

    fireEvent.click(screen.getByRole('button', { name: 'Resume Desktop Session' }));
    await waitFor(() => expect(screen.getByText('Desktop session desktop_active resumed.')).toBeInTheDocument());

    fireEvent.change(input, { target: { value: 'main/app/bad' } });
    fireEvent.click(screen.getByRole('button', { name: 'Pause Desktop Session' }));
    await waitFor(() => expect(screen.getByText(/must not contain "\/"/i)).toBeInTheDocument());
    expect(bridge.calls.some((c) => c.path.includes('main%2Fapp%2Fbad'))).toBe(false);
  });
});

describe('SetupWizard passkey fallback and Ollama probe', () => {
  it('advances to Step 2 with a non-blocking warning when passkey enrollment fails after claim, and probes Ollama with private endpoint proof', async () => {
    const keySpy = vi
      .spyOn(cryptoPlatform, 'generateAndStoreDeviceKey')
      .mockResolvedValue({ alg: 'ecdsa_p256', publicKeyB64: 'cHViX2tleQ==' });
    const webauthnSupportSpy = vi.spyOn(webauthnPlatform, 'isWebAuthnSupported').mockReturnValue(true);
    const createCredSpy = vi
      .spyOn(webauthnPlatform, 'createWebAuthnCredential')
      .mockRejectedValue(new Error('User cancelled passkey prompt'));

    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/setup/status' && method === 'GET') {
        return { unclaimed: true, server_fingerprint: 'sha256:1234567890abcdef' };
      }
      if (path === '/v1/app/setup/claim' && method === 'POST') {
        return { device_id: 'dev_owner', owner_id: 'owner_1', credential: 'one_time_cred' };
      }
      if (path === '/v1/app/web/session' && method === 'POST') {
        return {
          device_id: 'dev_owner',
          owner_id: 'owner_1',
          device_name: 'Operator Browser',
          platform: 'web',
          capabilities: ['chat', 'config_admin'],
          csrf_token: 'csrf_new',
          expires_at: '2027-01-01T00:00:00Z',
        };
      }
      if (path === '/v1/app/webauthn/register/begin' && method === 'POST') {
        return {
          rp: { id: 'localhost', name: 'Aura' },
          user: { id: 'u1', name: 'owner', displayName: 'Owner' },
          challenge: 'chal_1',
          pubKeyCredParams: [{ type: 'public-key', alg: -7 }],
          authenticatorSelection: { userVerification: 'required' },
          attestation: 'none',
          timeout: 60000,
        };
      }
      if (path === '/v1/app/config/challenge' && method === 'POST') {
        return {
          nonce: 'nonce_ollama',
          domain: 'aura-config-apply-v1',
          device_id: 'dev_owner',
          action_kind: 'config_apply',
          base_revision: 0,
          payload_sha256: 'a'.repeat(64),
          expires_at: '2027-01-01T00:00:00Z',
        };
      }
      if (path === '/v1/app/config/test-connection' && method === 'POST') {
        return { ok: true, status: 200, latency_ms: 12 };
      }
      return {};
    });

    try {
      const client = new AuraWorkspaceClient(bridge);
      render(
        <SetupWizard
          client={client}
          onComplete={vi.fn(async () => undefined)}
          onAlreadyClaimed={vi.fn()}
        />,
      );

      fireEvent.change(screen.getByLabelText('Single-Use Setup Token'), { target: { value: 'tok_single_use' } });
      fireEvent.click(screen.getByRole('button', { name: /Claim Owner Device/i }));

      await waitFor(() => expect(screen.getByTestId('setup-passkey-warning')).toBeInTheDocument());
      expect(screen.getByTestId('setup-passkey-warning')).toHaveTextContent(/User cancelled passkey prompt/i);
      expect(screen.getByLabelText('Provider Preset')).toBeInTheDocument();

      fireEvent.change(screen.getByLabelText('Provider Preset'), { target: { value: 'ollama' } });
      fireEvent.click(screen.getByRole('button', { name: 'Test Connection' }));

      await waitFor(() => expect(screen.getByText(/Connection verified/i)).toBeInTheDocument());
      const probeCall = bridge.calls.find((c) => c.path === '/v1/app/config/test-connection');
      expect(probeCall?.body).toMatchObject({
        kind: 'model',
        provider: 'ollama',
        base_url: 'http://127.0.0.1:11434/api/tags',
        allow_private_endpoint: true,
        unlock_proof: expect.objectContaining({ nonce: 'nonce_ollama' }),
      });
    } finally {
      keySpy.mockRestore();
      webauthnSupportSpy.mockRestore();
      createCredSpy.mockRestore();
    }
  });
});

describe('PersonasScreen avatar loading, preservation, and passkey commit gating', () => {
  it('loads saved avatar profiles on mount and persona switch, skips unchanged avatar writes, and gates avatar updates on passkey commit', async () => {
    let revision = 4;
    let requireBiometric = false;
    const profiles = [
      {
        agent_id: 'aura',
        preset_id: 'cyan_prism',
        display_scope: 'talk_only',
        render_quality: 'standard',
        accent_token: 'emerald_pulse',
      },
      {
        agent_id: 'coder',
        preset_id: 'tactical_halo',
        display_scope: 'talk_and_home',
        render_quality: 'minimal',
        accent_token: 'violet_prism',
      },
    ];

    const bridge = new MockRuntimeBridge((path, method, body) => {
      if (path === '/v1/app/config' && method === 'GET') {
        return makeBaseDoc({ active_revision: revision });
      }
      if (path === '/v1/app/avatars/profiles' && method === 'GET') {
        return { profiles };
      }
      if (path.startsWith('/v1/app/avatars/profiles/') && method === 'PUT') {
        return { profile: body };
      }
      if (path === '/v1/app/config/validate' && method === 'POST') {
        return {
          valid: true,
          tier_required: requireBiometric ? 2 : 1,
          biometric_required: requireBiometric,
          biometric_reasons: requireBiometric ? ['persona_tools_change'] : [],
          restart_required: false,
          canonical_patch_sha256: 'b'.repeat(64),
          diff: [],
        };
      }
      if (path === '/v1/app/config/challenge' && method === 'POST') {
        return {
          nonce: 'nonce_persona',
          domain: 'aura-config-apply-v1',
          device_id: 'dev_owner_1',
          action_kind: 'config_apply',
          base_revision: revision,
          payload_sha256: 'b'.repeat(64),
          expires_at: '2027-01-01T00:00:00Z',
        };
      }
      if (path === '/v1/app/config/apply' && method === 'POST') {
        revision += 1;
        return {
          revision,
          active_revision: revision,
          global_revision: revision,
          node_local_revision: 1,
          tier_applied: requireBiometric ? 2 : 1,
          restart_required: false,
          pending_restart: false,
          pending_restart_fields: [],
          biometric_verified: requireBiometric,
          reloaded_subsystems: ['agents'],
        };
      }
      return {};
    });

    const client = new AuraWorkspaceClient(bridge);
    render(<SettingsHub client={client} initialSection="personas" />);

    await waitFor(() =>
      expect((screen.getByLabelText('Avatar Presence Preset') as HTMLSelectElement).value).toBe('cyan_prism'),
    );
    expect((screen.getByLabelText('Avatar Surface Scope') as HTMLSelectElement).value).toBe('talk_only');
    expect((screen.getByLabelText('Avatar Render Quality') as HTMLSelectElement).value).toBe('standard');
    expect((screen.getByLabelText('Avatar Accent Token') as HTMLSelectElement).value).toBe('emerald_pulse');

    fireEvent.click(screen.getByRole('button', { name: 'Coder' }));
    expect((screen.getByLabelText('Avatar Presence Preset') as HTMLSelectElement).value).toBe('tactical_halo');
    expect((screen.getByLabelText('Avatar Render Quality') as HTMLSelectElement).value).toBe('minimal');

    fireEvent.change(screen.getByLabelText('Display Name'), { target: { value: 'Coder Prime' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save Persona' }));

    await waitFor(() => expect(bridge.calls.some((c) => c.path === '/v1/app/config/apply')).toBe(true));
    expect(bridge.calls.some((c) => c.path.startsWith('/v1/app/avatars/profiles/') && c.method === 'PUT')).toBe(false);

    requireBiometric = true;
    fireEvent.change(screen.getByLabelText(/Allowed Tools/i), { target: { value: 'read_file, web_search' } });
    fireEvent.change(screen.getByLabelText('Avatar Presence Preset'), { target: { value: 'geometric_glyph' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save Persona' }));

    await waitFor(() => expect(screen.getByTestId('trusted-passkey-modal')).toBeInTheDocument());
    expect(bridge.calls.some((c) => c.path.startsWith('/v1/app/avatars/profiles/') && c.method === 'PUT')).toBe(false);

    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    await waitFor(() => expect(screen.queryByTestId('trusted-passkey-modal')).not.toBeInTheDocument());
    expect(bridge.calls.some((c) => c.path.startsWith('/v1/app/avatars/profiles/') && c.method === 'PUT')).toBe(false);

    fireEvent.click(screen.getByRole('button', { name: 'Save Persona' }));
    await waitFor(() => expect(screen.getByTestId('trusted-passkey-modal')).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: /Verify & Confirm/i }));

    await waitFor(() =>
      expect(bridge.calls.some((c) => c.path === '/v1/app/avatars/profiles/aura' && c.method === 'PUT')).toBe(true),
    );
    let applyIdx = -1;
    let avatarPutIdx = -1;
    bridge.calls.forEach((c, idx) => {
      if (c.path === '/v1/app/config/apply') applyIdx = idx;
      if (c.path === '/v1/app/avatars/profiles/aura' && c.method === 'PUT') avatarPutIdx = idx;
    });
    expect(avatarPutIdx).toBeGreaterThan(applyIdx);
  });
});

describe('Settings error handling, ModelsScreen rename & private/custom probes, and ChannelsScreen secondary accounts', () => {
  it('remaps default and auxiliary route candidates when renaming a model key and surfaces apply errors', async () => {
    let failNextValidate = false;
    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/config') return makeBaseDoc();
      if (path === '/v1/app/config/validate' && method === 'POST') {
        if (failNextValidate) {
          return new AuraApiError(409, 'revision_conflict', 'Configuration revision conflict');
        }
        return {
          valid: true,
          tier_required: 1,
          biometric_required: false,
          restart_required: false,
          canonical_patch_sha256: 'c'.repeat(64),
          diff: [],
        };
      }
      if (path === '/v1/app/config/apply' && method === 'POST') {
        return {
          revision: 5,
          active_revision: 5,
          global_revision: 4,
          node_local_revision: 1,
          tier_applied: 1,
          restart_required: false,
          pending_restart: false,
          pending_restart_fields: [],
          biometric_verified: false,
        };
      }
      return {};
    });

    const client = new AuraWorkspaceClient(bridge);
    render(<SettingsHub client={client} initialSection="models" />);

    await waitFor(() => expect(screen.getByTestId('models-screen')).toBeInTheDocument());

    fireEvent.click(screen.getByRole('button', { name: 'Edit model primary' }));
    fireEvent.change(screen.getByLabelText('Definition Key'), { target: { value: 'claude_main' } });
    fireEvent.click(screen.getByRole('button', { name: 'Apply Model Draft' }));

    fireEvent.click(screen.getByRole('button', { name: 'Save Models & Budget' }));
    await waitFor(() => expect(bridge.calls.some((c) => c.path === '/v1/app/config/apply')).toBe(true));

    const applyCall = bridge.calls.find((c) => c.path === '/v1/app/config/apply');
    expect(applyCall?.body).toMatchObject({
      patch: {
        models: {
          definitions: {
            claude_main: expect.objectContaining({ provider: 'anthropic' }),
            primary: null,
          },
        },
        model_routes: {
          default: { candidates: ['claude_main', 'local_ollama'] },
          auxiliary: { candidates: ['claude_main'] },
        },
      },
    });

    failNextValidate = true;
    fireEvent.click(screen.getByRole('button', { name: 'Save Models & Budget' }));
    await waitFor(() => expect(screen.getByText('Configuration revision conflict')).toBeInTheDocument());
  });

  it('probes Ollama and custom vault-credential hosts through Passkey verification with allow_private_endpoint', async () => {
    let failCustomProbe = false;
    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/config') return makeBaseDoc();
      if (path === '/v1/app/config/challenge' && method === 'POST') {
        return {
          nonce: 'nonce_probe',
          domain: 'aura-config-apply-v1',
          device_id: 'dev_owner_1',
          action_kind: 'config_apply',
          base_revision: 4,
          payload_sha256: 'd'.repeat(64),
          expires_at: '2027-01-01T00:00:00Z',
        };
      }
      if (path === '/v1/app/config/test-connection' && method === 'POST') {
        if (failCustomProbe) {
          return new AuraApiError(400, 'invalid_argument', 'Egress rejected probe target');
        }
        return { ok: true, status: 200, latency_ms: 19 };
      }
      return {};
    });

    const client = new AuraWorkspaceClient(bridge);
    render(<SettingsHub client={client} initialSection="models" />);
    await waitFor(() => expect(screen.getByTestId('models-screen')).toBeInTheDocument());

    const testButtons = screen.getAllByRole('button', { name: 'Test Connection' });
    fireEvent.click(testButtons[1]);

    await waitFor(() => expect(screen.getByTestId('trusted-passkey-modal')).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: /Verify & Confirm/i }));

    await waitFor(() => expect(screen.getByText(/Provider reachable/i)).toBeInTheDocument());
    const ollamaProbe = bridge.calls.find((c) => c.path === '/v1/app/config/test-connection');
    expect(ollamaProbe?.body).toMatchObject({
      kind: 'model',
      provider: 'ollama',
      base_url: 'http://127.0.0.1:11434/v1',
      allow_private_endpoint: true,
      unlock_proof: expect.objectContaining({ nonce: 'nonce_probe' }),
    });

    failCustomProbe = true;
    fireEvent.click(testButtons[2]);
    await waitFor(() => expect(screen.getByTestId('trusted-passkey-modal')).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: /Verify & Confirm/i }));

    await waitFor(() => expect(screen.getByText('Egress rejected probe target')).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    await waitFor(() => expect(screen.getByText('Passkey verification cancelled.')).toBeInTheDocument());
  });

  it('preserves secondary Discord and Telegram accounts in ChannelsScreen and surfaces save/probe errors', async () => {
    const onApplyPatch = vi.fn(async () => undefined);
    const onTestConnection = vi.fn(async () => {
      throw new Error('Telegram API unreachable');
    });

    render(
      <ChannelsScreen
        doc={makeBaseDoc()}
        secrets={[
          {
            name: 'discord_primary',
            configured: true,
            fingerprint: 'fp1',
            key_version: 1,
            mesh_scope: 'global',
            updated_at: '2026-12-20T00:00:00Z',
            updated_by: 'owner',
          },
          {
            name: 'tg_primary',
            configured: true,
            fingerprint: 'fp2',
            key_version: 1,
            mesh_scope: 'global',
            updated_at: '2026-12-20T00:00:00Z',
            updated_by: 'owner',
          },
        ]}
        onApplyPatch={onApplyPatch}
        onTestConnection={onTestConnection}
      />,
    );

    fireEvent.click(screen.getByRole('button', { name: 'Save Channels' }));
    await waitFor(() => expect(onApplyPatch).toHaveBeenCalledTimes(1));

    const [patch] = onApplyPatch.mock.calls[0] as unknown as [Record<string, unknown>];
    expect(patch).toMatchObject({
      channels: {
        discord: {
          enabled: true,
          accounts: [
            { name: 'primary', bot_token_ref: 'vault://discord_primary' },
            { name: 'secondary_bot', bot_token_ref: 'vault://discord_secondary', guild_id: 'g_2' },
          ],
        },
        telegram: {
          enabled: true,
          accounts: [
            { name: 'primary', bot_token_ref: 'vault://tg_primary' },
            { name: 'ops_bot', bot_token_ref: 'vault://tg_ops' },
          ],
        },
      },
    });

    fireEvent.click(screen.getByRole('button', { name: 'Test Telegram Connection' }));
    await waitFor(() => expect(screen.getByText('Telegram API unreachable')).toBeInTheDocument());
  });

  it('surfaces errors in SecurityScreen and BroadcastScreen instead of swallowing rejections', async () => {
    const doc = makeBaseDoc();
    render(
      <>
        <SecurityScreen
          doc={doc}
          passkeys={[]}
          onApplyPatch={async () => {
            throw new Error('Security save rejected');
          }}
          onRegisterPasskey={async () => {
            throw new Error('Passkey register rejected');
          }}
        />
        <BroadcastScreen
          doc={doc}
          onApplyPatch={async () => {
            throw new Error('Broadcast save rejected');
          }}
        />
      </>,
    );

    fireEvent.click(screen.getByRole('button', { name: /Save Security Policy/i }));
    await waitFor(() => expect(screen.getByText('Security save rejected')).toBeInTheDocument());

    fireEvent.click(screen.getByRole('button', { name: /Save Broadcast Policy/i }));
    await waitFor(() => expect(screen.getByText('Broadcast save rejected')).toBeInTheDocument());
  });
});

describe('Settings, Auth, PasskeyModal, Mesh/Nodes, and Canvas UI contract fixes', () => {
  it('clears SecretsScreen inputs only after Passkey commit succeeds', async () => {
    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/config') return makeBaseDoc();
      if (path === '/v1/app/secrets' && method === 'GET') return { secrets: [] };
      if (path === '/v1/app/config/challenge' && method === 'POST') {
        return {
          nonce: 'nonce_sec',
          domain: 'aura-config-apply-v1',
          device_id: 'dev_owner_1',
          action_kind: 'secret_write',
          base_revision: 4,
          payload_sha256: 'e'.repeat(64),
          expires_at: '2027-01-01T00:00:00Z',
        };
      }
      if (path === '/v1/app/secrets' && method === 'POST') {
        return {
          name: 'openai_key',
          configured: true,
          fingerprint: 'fp_openai',
          key_version: 1,
          mesh_scope: 'global',
          updated_at: '2026-12-20T00:00:00Z',
          updated_by: 'owner',
        };
      }
      return {};
    });

    const client = new AuraWorkspaceClient(bridge);
    render(<SettingsHub client={client} initialSection="secrets" />);

    await waitFor(() => expect(screen.getByLabelText('Secret Name')).toBeInTheDocument());

    const nameInput = screen.getByLabelText('Secret Name') as HTMLInputElement;
    const valueInput = screen.getByLabelText('Secret Value (Write-Only)') as HTMLInputElement;

    fireEvent.change(nameInput, { target: { value: 'openai_key' } });
    fireEvent.change(valueInput, { target: { value: 'sk-secret-123' } });
    fireEvent.click(screen.getByRole('button', { name: /Add \/ Rotate Secret/i }));

    await waitFor(() => expect(screen.getByTestId('trusted-passkey-modal')).toBeInTheDocument());
    expect(nameInput.value).toBe('openai_key');
    expect(valueInput.value).toBe('sk-secret-123');

    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    await waitFor(() => expect(screen.queryByTestId('trusted-passkey-modal')).not.toBeInTheDocument());
    expect(nameInput.value).toBe('openai_key');
    expect(valueInput.value).toBe('sk-secret-123');

    fireEvent.click(screen.getByRole('button', { name: /Add \/ Rotate Secret/i }));
    await waitFor(() => expect(screen.getByTestId('trusted-passkey-modal')).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: /Verify & Confirm/i }));

    await waitFor(() => expect(nameInput.value).toBe(''));
    expect(valueInput.value).toBe('');
  });

  it('resets PasskeyModal error state when re-opened', async () => {
    const onConfirm = vi.fn(async () => {
      throw new Error('Touch ID failed');
    });
    const onCancel = vi.fn();

    const { rerender } = render(
      <PasskeyModal
        open
        title="Verify Action"
        description="Confirm with passkey"
        onConfirm={onConfirm}
        onCancel={onCancel}
      />,
    );

    fireEvent.click(screen.getByRole('button', { name: /Verify & Confirm/i }));
    await waitFor(() => expect(screen.getByText('Touch ID failed')).toBeInTheDocument());

    rerender(
      <PasskeyModal
        open={false}
        title="Verify Action"
        description="Confirm with passkey"
        onConfirm={onConfirm}
        onCancel={onCancel}
      />,
    );
    rerender(
      <PasskeyModal
        open
        title="Verify Action"
        description="Confirm with passkey"
        onConfirm={onConfirm}
        onCancel={onCancel}
      />,
    );

    expect(screen.queryByText('Touch ID failed')).not.toBeInTheDocument();
  });

  it('submits the displayed section JSON in AdvancedInspectorScreen on Dry-Run and Apply without prior edits', async () => {
    const onValidatePatch = vi.fn(
      async (_patch: Record<string, unknown>, _meshScope?: 'global' | 'node_local'): Promise<PatchPlan> => ({
        valid: true,
        tier_required: 1,
        biometric_required: false,
        restart_required: false,
        canonical_patch_sha256: 'f'.repeat(64),
        diff: [],
      }),
    );
    const onApplyPatch = vi.fn(
      async (
        _patch: Record<string, unknown>,
        _reason: string,
        _meshScope?: 'global' | 'node_local',
      ): Promise<boolean> => true,
    );

    render(
      <AdvancedInspectorScreen
        doc={makeBaseDoc()}
        schema={{
          properties: {
            broadcast: { 'x-aura-tier': 1, 'x-aura-group': 'broadcast' },
          },
        }}
        schemaETag='"etag-1"'
        onValidatePatch={onValidatePatch}
        onApplyPatch={onApplyPatch}
        onExportYAML={async () => ''}
        onImportYAML={async () => undefined}
      />,
    );

    fireEvent.click(screen.getByRole('button', { name: 'Dry-Run Diff Preview' }));
    await waitFor(() => expect(onValidatePatch).toHaveBeenCalledTimes(1));
    expect(onValidatePatch.mock.calls[0][0]).toMatchObject({
      broadcast: { timezone: 'UTC', min_dispatch_gap: '5m' },
    });

    fireEvent.click(screen.getByRole('button', { name: 'Apply Patch' }));
    await waitFor(() => expect(onApplyPatch).toHaveBeenCalledTimes(1));
    expect(onApplyPatch.mock.calls[0][0]).toMatchObject({
      broadcast: { timezone: 'UTC', min_dispatch_gap: '5m' },
    });
  });

  it('parses aura://pair URIs in PairScreen in addition to JSON payloads', () => {
    const bridge = new MockRuntimeBridge(() => ({}));
    const client = new AuraWorkspaceClient(bridge);

    render(
      <PairScreen
        client={client}
        onAuthenticated={vi.fn(async () => undefined)}
        onNavigate={vi.fn()}
      />,
    );

    const codeInput = screen.getByLabelText(/Pairing Setup Code/i) as HTMLInputElement;
    const fpInput = screen.getByLabelText(/Expected Fingerprint/i) as HTMLInputElement;

    fireEvent.change(codeInput, {
      target: {
        value: 'aura://pair?url=https%3A%2F%2Faura.example.com&code=PAIR-4422&fp=sha256:deadbeef1234',
      },
    });

    expect(codeInput.value).toBe('PAIR-4422');
    expect(fpInput.value).toBe('sha256:deadbeef1234');
  });

  it('renders accurate single-node copy in MeshSettingsScreen and removes duplicate plus prefix on Add / Pair Node buttons', async () => {
    const bridge = new MockRuntimeBridge(() => ({ targets: [] }));
    const client = new AuraWorkspaceClient(bridge);

    render(
      <>
        <MeshSettingsScreen
          client={client}
          meshStatus={{
            enabled: false,
            role: 'primary',
            node_name: 'local-host',
            is_leader: false,
            fencing_epoch: 0,
            peer_count: 0,
          }}
        />
        <NodesSettingsScreen client={client} initialTargets={[]} />
      </>,
    );

    await waitFor(() =>
      expect(bridge.calls.filter((c) => c.path === '/v1/app/node/targets').length).toBeGreaterThanOrEqual(2),
    );

    expect(screen.getByText('Standalone Single Node (Mesh Sync Disabled)')).toBeInTheDocument();
    expect(screen.queryByText(/Standby Fenced/i)).not.toBeInTheDocument();
    expect(screen.getByTestId('open-pair-mesh-modal-btn')).toHaveTextContent('Add / Pair Node');
    expect(screen.getByTestId('open-pair-mesh-modal-btn')).not.toHaveTextContent('+ Add / Pair Node');
    expect(screen.getByTestId('open-add-node-modal-btn')).toHaveTextContent('Add / Pair Node');
    expect(screen.getByTestId('open-add-node-modal-btn')).not.toHaveTextContent('+ Add / Pair Node');
  });

  it('preserves empty string when clearing numeric inputs in A2UIRenderer instead of coercing to 0', async () => {
    const panel: CanvasPanel = {
      id: 'p1',
      session_id: 's1',
      schema_version: 'a2ui.v1',
      title: 'Form',
      kind: 'a2ui',
      status: 'active',
      version: 1,
    };
    const onInteract = vi.fn(
      async (
        _panel: CanvasPanel,
        _actionId: string,
        _payload: Record<string, unknown>,
        _operationId?: string,
      ): Promise<CanvasInteractResponse> => ({
        interaction_id: 'int_1',
        panel,
        panel_version: 1,
        action_id: 'save_qty',
        submitted_turn: false,
        session_id: 's1',
        tainted: false,
        created_at: '2026-12-20T00:00:00Z',
      }),
    );

    render(
      <A2UIRenderer
        panel={panel}
        blueprint={{
          schema_version: 'a2ui.v1',
          root: {
            type: 'form',
            id: 'qty_form',
            action_id: 'save_qty',
            submit_label: 'Save',
            children: [
              {
                type: 'input',
                name: 'quantity',
                label: 'Quantity',
                input_kind: 'number',
                default_value: 5,
              },
            ],
          },
        }}
        onInteract={onInteract}
      />,
    );

    const qtyInput = screen.getByLabelText('Quantity') as HTMLInputElement;
    expect(qtyInput.value).toBe('5');

    fireEvent.change(qtyInput, { target: { value: '' } });
    expect(qtyInput.value).toBe('');

    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(onInteract).toHaveBeenCalledTimes(1));
    expect(onInteract.mock.calls[0][2]).toEqual({ quantity: '' });
  });
});
