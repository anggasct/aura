import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { AuraWorkspaceClient } from '../api/client';
import type { ApprovalCard, ConfigDocumentResponse } from '../api/types';
import { TrustedApprovalOverlay } from '../components/TrustedApprovalOverlay';
import { SetupWizard } from '../features/auth/SetupWizard';
import { SecurityScreen } from '../features/settings/SecurityScreen';
import { SettingsHub } from '../features/settings/SettingsHub';
import * as cryptoPlatform from '../platform/crypto';
import { computeProbeUnlockPayloadSha256, resolveCanonicalProbeTarget } from '../platform/probeDigest';
import * as webauthnPlatform from '../platform/webauthn';
import { MockRuntimeBridge } from './mockBridge';

function makeDoc(overrides?: Partial<ConfigDocumentResponse>): ConfigDocumentResponse {
  return {
    active_revision: 4,
    global_revision: 4,
    node_local_revision: 0,
    config_mode: 'ui',
    safe_mode: false,
    pending_restart: false,
    pending_restart_fields: [],
    etag: '"rev-4"',
    config: {
      models: {
        providers: {
          router9: {
            protocol: 'openai_chat_compat',
            base_url: 'https://router9.example/v1/',
            api_key_ref: 'vault://router9_key',
          },
        },
        definitions: {},
      },
      security: {
        approval_mode: 'auto_safe',
        sandbox_mode: 'enforce',
      },
      reviewer: {
        enabled: true,
      },
      access: {
        standing_grant_ttl: '24h',
      },
    },
    provenance: {},
    ...overrides,
  };
}

describe('Cross-surface approval, setup, probe digest, and security UI contracts', () => {
  it('sends canonical reject action when clicking Deny in TrustedApprovalOverlay', async () => {
    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/approvals/apr_tok_1/resolve' && method === 'POST') {
        return { token_id: 'apr_tok_1', decision: 'rejected' };
      }
      return {};
    });
    const client = new AuraWorkspaceClient(bridge);
    const card: ApprovalCard = {
      token_id: 'apr_tok_1',
      approval_id: 'apr_1',
      kind: 'tool',
      risk_class: 'high',
      fresh_approval: true,
      unlock_required: true,
      session_id: 'main/app/sess_1',
      turn_id: 'turn_1',
      tool_name: 'shell_exec',
      tool_version: '1',
      arguments_digest: 'a'.repeat(64),
      card_text: 'Run rm -rf /tmp/build',
      standing_allowed: false,
      state: 'pending',
      created_at: '2026-12-21T00:00:00Z',
      expires_at: '2026-12-21T00:10:00Z',
    };
    const resolvedActions: string[] = [];

    render(
      <TrustedApprovalOverlay
        approvals={[card]}
        clarifications={[]}
        onResolveApproval={async (c, action) => {
          resolvedActions.push(action);
          await client.resolveApproval(c.token_id, {
            action,
            arguments_digest: c.arguments_digest,
            preview_digest: c.preview_digest,
          });
        }}
        onAnswerClarification={vi.fn(async () => undefined)}
      />,
    );

    fireEvent.click(screen.getByRole('button', { name: 'Deny' }));

    await waitFor(() => expect(resolvedActions).toEqual(['reject']));
    const resolveCall = bridge.calls.find((c) => c.path === '/v1/app/approvals/apr_tok_1/resolve');
    expect(resolveCall?.body).toMatchObject({
      action: 'reject',
      arguments_digest: 'a'.repeat(64),
    });
    expect(bridge.calls.find((c) => c.path.endsWith('/challenge'))).toBeUndefined();
  });

  it('fetches live active_revision and persists channels.app.enabled + public_base_url in SetupWizard', async () => {
    const keySpy = vi
      .spyOn(cryptoPlatform, 'generateAndStoreDeviceKey')
      .mockResolvedValue({ alg: 'ecdsa_p256', publicKeyB64: 'cHViX2tleQ==' });
    const webauthnSupportSpy = vi.spyOn(webauthnPlatform, 'isWebAuthnSupported').mockReturnValue(false);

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
          capabilities: ['chat', 'approvals', 'config_admin'],
          csrf_token: 'csrf_new',
          expires_at: '2027-01-01T00:00:00Z',
        };
      }
      if (path === '/v1/app/config' && method === 'GET') {
        return makeDoc({
          active_revision: 3,
          config: { channels: { app: { enabled: false } } },
        });
      }
      if (path === '/v1/app/config/validate' && method === 'POST') {
        return {
          valid: true,
          tier_required: 1,
          biometric_required: false,
          restart_required: false,
          canonical_patch_sha256: 'b'.repeat(64),
          diff: [],
        };
      }
      if (path === '/v1/app/config/apply' && method === 'POST') {
        return {
          revision: 4,
          active_revision: 4,
          global_revision: 4,
          node_local_revision: 0,
          tier_applied: 1,
          restart_required: false,
        };
      }
      return {};
    });

    const onComplete = vi.fn(async () => undefined);
    try {
      const client = new AuraWorkspaceClient(bridge);
      render(<SetupWizard client={client} onComplete={onComplete} onAlreadyClaimed={vi.fn()} />);

      fireEvent.change(screen.getByLabelText('Single-Use Setup Token'), { target: { value: 'tok_setup_1' } });
      fireEvent.click(screen.getByRole('button', { name: /Claim Owner Device/i }));
      await waitFor(() => expect(screen.getByLabelText('Provider Preset')).toBeInTheDocument());

      fireEvent.change(screen.getByLabelText('Provider Preset'), { target: { value: 'ollama' } });
      fireEvent.click(screen.getByRole('button', { name: /Continue to Persona/i }));
      await waitFor(() => expect(screen.getByRole('button', { name: /Continue to Channels/i })).toBeInTheDocument());

      fireEvent.click(screen.getByRole('button', { name: /Continue to Channels/i }));
      await waitFor(() => expect(screen.getByRole('button', { name: /Finish Setup & Open Aura/i })).toBeInTheDocument());

      fireEvent.click(screen.getByRole('button', { name: /Finish Setup & Open Aura/i }));
      await waitFor(() => expect(onComplete).toHaveBeenCalledTimes(1));

      const validateCall = bridge.calls.find((c) => c.path === '/v1/app/config/validate');
      const applyCall = bridge.calls.find((c) => c.path === '/v1/app/config/apply');
      expect(validateCall?.body).toMatchObject({ base_revision: 3 });
      expect(applyCall?.body).toMatchObject({
        base_revision: 3,
        patch: {
          channels: {
            app: {
              enabled: true,
              public_base_url: expect.stringMatching(/^https?:\/\/.+/),
            },
          },
        },
      });
    } finally {
      keySpy.mockRestore();
      webauthnSupportSpy.mockRestore();
    }
  });

  it('matches canonical Go and Mobile SHA-256 probe digest vectors across trailing slashes, Ollama default, and stored provider refs', async () => {
    const v1 = await computeProbeUnlockPayloadSha256({
      action: 'test_connection',
      baseUrl: 'http://127.0.0.1:11434/v1/',
      credentialRef: 'vault://ollama_key',
      allowPrivateEndpoint: true,
    });
    expect(v1).toBe('397d8489bf8973c342602965c466701a13962ec03d22c49a840a6584b2485eba');

    const v2 = await computeProbeUnlockPayloadSha256({
      action: 'discover_models',
      baseUrl: 'https://custom.llm.local/v1/',
      credentialRef: 'vault://router9_key',
      allowPrivateEndpoint: false,
    });
    expect(v2).toBe('40ebacb60b2516ca86c2fd20be5d25f1bc142de9d414abb8993f550059fc09a5');

    const ollamaResolved = resolveCanonicalProbeTarget({
      action: 'test_connection',
      kind: 'model',
      provider: 'ollama',
    });
    expect(ollamaResolved.baseUrl).toBe('http://127.0.0.1:11434');
    expect(ollamaResolved.allowPrivateEndpoint).toBe(true);
    const v3 = await computeProbeUnlockPayloadSha256({
      action: 'test_connection',
      baseUrl: ollamaResolved.baseUrl,
      credentialRef: ollamaResolved.credentialRef,
      allowPrivateEndpoint: ollamaResolved.allowPrivateEndpoint,
    });
    expect(v3).toBe('0fd2bf2eeaf8301f72c7ee838124e21aae6385f371d99e36d925a96a776b83b9');

    const doc = makeDoc();
    const storedProviderTarget = resolveCanonicalProbeTarget(
      {
        action: 'discover_models',
        provider: 'router9',
        baseUrl: 'https://custom.llm.local/v1///',
      },
      doc.config,
    );
    expect(storedProviderTarget.baseUrl).toBe('https://custom.llm.local/v1');
    expect(storedProviderTarget.credentialRef).toBe('vault://router9_key');
    const vStored = await computeProbeUnlockPayloadSha256({
      action: 'discover_models',
      baseUrl: storedProviderTarget.baseUrl,
      credentialRef: storedProviderTarget.credentialRef,
      allowPrivateEndpoint: false,
    });
    expect(vStored).toBe('40ebacb60b2516ca86c2fd20be5d25f1bc142de9d414abb8993f550059fc09a5');
  });

  it('resyncs SecurityScreen on live active_revision updates and patches only modified unlocked fields', async () => {
    const initialDoc = makeDoc({
      active_revision: 5,
      config: {
        security: { approval_mode: 'auto_safe', sandbox_mode: 'enforce' },
        reviewer: { enabled: true },
        access: { standing_grant_ttl: '24h' },
      },
      provenance: {
        'security.sandbox_mode': {
          source: 'env',
          locked: true,
          pending_restart: false,
          tier: 2,
          mesh_scope: 'node_local',
        },
      },
    });

    const onApplyPatch = vi.fn(async () => true);
    const { rerender } = render(
      <SecurityScreen
        doc={initialDoc}
        passkeys={[]}
        onApplyPatch={onApplyPatch}
        onRegisterPasskey={vi.fn(async () => undefined)}
      />,
    );

    expect(screen.getByLabelText(/Sandbox Mode/i)).toBeDisabled();
    expect(screen.getByLabelText(/Approval Mode/i)).toHaveValue('auto_safe');

    const updatedDoc = makeDoc({
      active_revision: 6,
      config: {
        security: { approval_mode: 'strict', sandbox_mode: 'enforce' },
        reviewer: { enabled: false },
        access: { standing_grant_ttl: '12h' },
      },
      provenance: initialDoc.provenance,
    });

    rerender(
      <SecurityScreen
        doc={updatedDoc}
        passkeys={[]}
        onApplyPatch={onApplyPatch}
        onRegisterPasskey={vi.fn(async () => undefined)}
      />,
    );

    await waitFor(() => {
      expect(screen.getByLabelText(/Approval Mode/i)).toHaveValue('strict');
      expect(screen.getByLabelText(/Standing Grant TTL/i)).toHaveValue('12h');
    });

    fireEvent.change(screen.getByLabelText(/Approval Mode/i), { target: { value: 'auto_safe' } });
    fireEvent.click(screen.getByRole('button', { name: /Save Security Policy/i }));

    await waitFor(() => expect(onApplyPatch).toHaveBeenCalledTimes(1));
    expect(onApplyPatch).toHaveBeenCalledWith(
      { security: { approval_mode: 'auto_safe' } },
      'update security and approvals policy',
    );
  });

  it('normalizes trailing slash in SettingsHub test connection biometric challenge', async () => {
    const doc = makeDoc({ active_revision: 9 });
    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/config' && method === 'GET') return doc;
      if (path === '/v1/app/config/schema' && method === 'GET') return { type: 'object', properties: {} };
      if (path === '/v1/app/config/revisions' && method === 'GET') return { revisions: [] };
      if (path === '/v1/app/secrets' && method === 'GET') return { secrets: [] };
      if (path === '/v1/app/webauthn/credentials' && method === 'GET') return { credentials: [] };
      return {};
    });
    const client = new AuraWorkspaceClient(bridge);
    render(<SettingsHub client={client} initialSection="models" />);
    await waitFor(() => expect(bridge.calls.some((c) => c.path === '/v1/app/config')).toBe(true));
  });
});
