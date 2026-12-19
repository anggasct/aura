import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { AuraControlClient } from '../api/client';
import { base64UrlToBytes, bytesToBase64Url, getWebAuthnUnlockProof } from '../api/webauthn';
import { App } from '../App';

function makeBaseDoc(pendingRestart = false) {
  return {
    active_revision: 3,
    global_revision: 2,
    node_local_revision: 3,
    config_mode: 'ui',
    safe_mode: false,
    pending_restart: pendingRestart,
    pending_restart_fields: pendingRestart ? ['channels.app.listen_address'] : [],
    etag: '"rev3"',
    config: {
      models: {
        definitions: {
          primary: { provider: 'anthropic', model: 'claude-sonnet-4-5', api_key_ref: 'vault://anthropic_api_key' },
        },
      },
      usage: { daily_budget_micros: 15_000_000, monthly_budget_micros: 150_000_000 },
      agents: {
        definitions: [
          {
            id: 'aura',
            name: 'Aura',
            soul: 'Calm operator assistant.',
            model_route: 'default',
            audience: 'owner',
            limits: { budget_tokens: 16000 },
          },
        ],
      },
      channels: {
        discord: { enabled: false, accounts: [] },
        telegram: { enabled: true, accounts: [{ name: 'primary', bot_token_ref: 'vault://telegram_bot_token' }] },
        email: { enabled: false },
      },
      security: { approval_mode: 'auto_safe', sandbox_mode: 'enforce' },
      reviewer: { enabled: true },
      access: { standing_grant_ttl: '24h' },
      broadcast: { timezone: 'Asia/Jakarta', min_dispatch_gap: '5m', max_digest_items: 10, quiet_hours: { enabled: true, start: '22:00', end: '07:00' } },
      logging: { level: 'debug', format: 'json' },
    },
    provenance: {
      '/logging/level': { source: 'sqlite', locked: false, pending_restart: false, tier: 1, mesh_scope: 'node_local', node_override: true },
      '/logging/format': { source: 'env', locked: true, pending_restart: false, tier: 1, mesh_scope: 'node_local', node_override: true },
      '/broadcast/timezone': { source: 'sqlite', locked: false, pending_restart: false, tier: 1, mesh_scope: 'global', node_override: false },
    },
  };
}

const sampleSchema = {
  type: 'object',
  properties: {
    logging: { 'x-aura-tier': 1, 'x-aura-reload': 'hot', 'x-aura-biometric': 'never', 'x-aura-mesh-scope': 'node_local', 'x-aura-group': 'operations' },
    broadcast: { 'x-aura-tier': 1, 'x-aura-reload': 'hot', 'x-aura-biometric': 'never', 'x-aura-mesh-scope': 'global', 'x-aura-group': 'broadcast' },
    security: { 'x-aura-tier': 2, 'x-aura-reload': 'restart', 'x-aura-biometric': 'always', 'x-aura-mesh-scope': 'global', 'x-aura-group': 'security' },
  },
};

describe('Aura Web Control Plane SPA', () => {
  beforeEach(() => {
    window.history.replaceState({}, '', '/');
  });

  it('hides Restart Required banner when pending_restart is false and shows it when true', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.endsWith('/v1/app/config')) {
        return new Response(JSON.stringify(makeBaseDoc(false)), { status: 200 });
      }
      if (url.endsWith('/v1/app/config/schema')) {
        return new Response(JSON.stringify(sampleSchema), { status: 200, headers: { ETag: '"schema-v1"' } });
      }
      if (url.endsWith('/v1/app/secrets')) {
        return new Response(JSON.stringify({ secrets: [] }), { status: 200 });
      }
      if (url.includes('/v1/app/config/revisions')) {
        return new Response(JSON.stringify({ revisions: [] }), { status: 200 });
      }
      if (url.endsWith('/v1/app/webauthn/credentials')) {
        return new Response(JSON.stringify({ credentials: [] }), { status: 200 });
      }
      return new Response('{}', { status: 200 });
    });
    vi.stubGlobal('fetch', fetchMock);

    const client = new AuraControlClient('test-owner-token');
    const { unmount } = render(<App initialClient={client} />);

    await waitFor(() => expect(screen.getByText('Models & Budget', { selector: 'h1' })).toBeInTheDocument());
    expect(screen.queryByTestId('restart-required-banner')).not.toBeInTheDocument();
    unmount();

    fetchMock.mockImplementation(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.endsWith('/v1/app/config')) {
        return new Response(JSON.stringify(makeBaseDoc(true)), { status: 200 });
      }
      if (url.endsWith('/v1/app/config/schema')) {
        return new Response(JSON.stringify(sampleSchema), { status: 200, headers: { ETag: '"schema-v1"' } });
      }
      return new Response(JSON.stringify({ secrets: [], revisions: [], credentials: [] }), { status: 200 });
    });

    render(<App initialClient={new AuraControlClient('test-owner-token')} />);
    await waitFor(() => expect(screen.getByTestId('restart-required-banner')).toBeInTheDocument());
    expect(screen.getByText(/Restart Required/)).toBeInTheDocument();
  });

  it('navigates all 6 curated screens and renders schema provenance locks and node override badges', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url.endsWith('/v1/app/config')) return new Response(JSON.stringify(makeBaseDoc(false)), { status: 200 });
        if (url.endsWith('/v1/app/config/schema')) {
          return new Response(JSON.stringify(sampleSchema), { status: 200, headers: { ETag: '"schema-v1"' } });
        }
        if (url.endsWith('/v1/app/secrets')) {
          return new Response(
            JSON.stringify({
              secrets: [
                {
                  name: 'anthropic_api_key',
                  configured: true,
                  fingerprint: 'sha256:a1b2c3d4',
                  key_version: 1,
                  mesh_scope: 'global',
                  updated_at: '2026-12-19T12:00:00Z',
                  updated_by: 'owner',
                },
              ],
            }),
            { status: 200 },
          );
        }
        if (url.includes('/v1/app/config/revisions')) {
          return new Response(
            JSON.stringify({
              revisions: [
                {
                  revision: 3,
                  parent_revision: 2,
                  mesh_scope: 'node_local',
                  patch_json: '{}',
                  snapshot_sha256: 'abc',
                  tier_applied: 1,
                  restart_required: false,
                  biometric_verified: false,
                  reason: 'local debug',
                  actor_principal_id: 'owner',
                  actor_device_id: 'dev-1',
                  rollback_from_revision: 0,
                  created_at: '2026-12-19T12:00:00Z',
                },
              ],
            }),
            { status: 200 },
          );
        }
        return new Response(JSON.stringify({ credentials: [] }), { status: 200 });
      }),
    );

    render(<App initialClient={new AuraControlClient('test-owner-token')} />);
    await waitFor(() => expect(screen.getByText('Models & Budget', { selector: 'h1' })).toBeInTheDocument());

    fireEvent.click(screen.getByRole('button', { name: /Personas & Staff/i }));
    expect(screen.getByLabelText(/Inline Persona Soul/i)).toHaveValue('Calm operator assistant.');
    expect(screen.getByLabelText(/Default Budget Tokens/i)).toHaveValue(16000);

    fireEvent.click(screen.getByRole('button', { name: /Secrets Vault/i }));
    expect(screen.getByText('vault://anthropic_api_key')).toBeInTheDocument();
    expect(screen.getByText('sha256:a1b2c3d4')).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: /Channels/i }));
    expect(screen.getByRole('switch', { name: 'Enable Telegram' })).toHaveAttribute('aria-checked', 'true');

    fireEvent.click(screen.getByRole('button', { name: /Security & Approvals/i }));
    expect(screen.getByLabelText(/Approval Mode/i)).toHaveValue('auto_safe');

    fireEvent.click(screen.getByRole('button', { name: /Broadcast & Quiet Hours/i }));
    expect(screen.getByLabelText(/IANA Timezone/i)).toHaveValue('Asia/Jakarta');

    fireEvent.click(screen.getByRole('button', { name: /Advanced Inspector/i }));
    fireEvent.click(screen.getByRole('button', { name: /logging/i }));
    expect(screen.getByText('Locked by ENV')).toBeInTheDocument();
    expect(screen.getAllByText('Node Override').length).toBeGreaterThan(0);

    fireEvent.click(screen.getByRole('button', { name: /Revision History/i }));
    expect(screen.getByText('#3')).toBeInTheDocument();
  });

  it('scrubs setup token from URL on /setup and completes Step 1 claim', async () => {
    window.history.replaceState({}, '', '/setup?token=setup-secret-123');
    vi.stubGlobal(
      'fetch',
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url.endsWith('/v1/app/setup/status')) {
          return new Response(
            JSON.stringify({ unclaimed: true, server_fingerprint: 'sha256:abcdef0123456789abcdef0123456789' }),
            { status: 200 },
          );
        }
        if (url.endsWith('/v1/app/setup/claim')) {
          return new Response(
            JSON.stringify({ device_id: 'dev-web-1', owner_id: 'owner', credential: 'tok-owner-new' }),
            { status: 200 },
          );
        }
        return new Response('{}', { status: 200 });
      }),
    );

    render(<App initialClient={new AuraControlClient('')} />);

    await waitFor(() => expect(screen.getByLabelText(/Single-Use Setup Token/i)).toHaveValue('setup-secret-123'));
    expect(window.location.search).toBe('');

    fireEvent.click(screen.getByRole('button', { name: /Claim Owner Device/i }));
    await waitFor(() => expect(screen.getByLabelText(/Provider Preset/i)).toBeInTheDocument());
  });

  it('encodes WebAuthn Passkey assertion into unlock_proof.webauthn', async () => {
    const raw = new Uint8Array([1, 2, 3, 250, 251, 252]);
    expect(Array.from(base64UrlToBytes(bytesToBase64Url(raw)))).toEqual(Array.from(raw));

    const credId = 'cred-passkey-1';
    vi.stubGlobal('PublicKeyCredential', function PublicKeyCredential() {});
    Object.defineProperty(navigator, 'credentials', {
      configurable: true,
      value: {
        get: vi.fn(async () => ({
          id: credId,
          rawId: new Uint8Array([9, 8, 7]).buffer,
          response: {
            clientDataJSON: new TextEncoder().encode('{"type":"webauthn.get"}').buffer,
            authenticatorData: new Uint8Array(37).buffer,
            signature: new Uint8Array([0x30, 0x06, 0x02, 0x01, 0x01, 0x02, 0x01, 0x01]).buffer,
            userHandle: null,
          },
        })),
      },
    });

    const proof = await getWebAuthnUnlockProof('nonce-hex-123', {
      challenge: bytesToBase64Url(new Uint8Array(32)),
      rpId: '127.0.0.1',
      userVerification: 'required',
      timeout: 60000,
    });

    expect(proof.nonce).toBe('nonce-hex-123');
    expect(proof.webauthn?.credential_id).toBe(credId);
    expect(proof.webauthn?.client_data_json).toBeTruthy();
    expect(proof.webauthn?.authenticator_data).toBeTruthy();
    expect(proof.webauthn?.signature).toBeTruthy();
  });
});
