import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { AuraApiError, AuraWorkspaceClient } from '../api/client';
import { SetupWizard } from '../features/auth/SetupWizard';
import { SettingsHub } from '../features/settings/SettingsHub';
import { MockRuntimeBridge } from './mockBridge';

describe('Live Provider Model Discovery (Web Workspace)', () => {
  it('auto-discovers enriched models on Connect & Discover in ModelsScreen and wires 1-tap Primary role', async () => {
    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/config') {
        return {
          active_revision: 2,
          global_revision: 2,
          node_local_revision: 0,
          config_mode: 'ui',
          safe_mode: false,
          pending_restart: false,
          pending_restart_fields: [],
          etag: '"rev-2"',
          config: {
            models: {
              providers: {
                router9: {
                  protocol: 'openai_chat_compat',
                  base_url: 'https://router9.example/v1',
                  api_key_ref: 'vault://router9_key',
                  auth_scheme: 'bearer',
                  session_behavior: 'none',
                },
              },
              definitions: {
                primary: { provider: 'router9', model: 'gpt-4.1', api_key_ref: 'vault://router9_key' },
              },
            },
            model_routes: {
              default: { candidates: ['primary'] },
              auxiliary: { candidates: ['primary'] },
            },
            usage: { daily_budget_micros: 10_000_000, monthly_budget_micros: 100_000_000 },
          },
          provenance: {},
        };
      }
      if (path === '/v1/app/config/schema') return { properties: {} };
      if (path === '/v1/app/secrets') {
        return {
          secrets: [
            {
              name: 'router9_key',
              configured: true,
              fingerprint: 'fp_r9',
              key_version: 1,
              mesh_scope: 'global',
              updated_at: '2026-12-20T08:00:00Z',
              updated_by: 'owner',
            },
          ],
        };
      }
      if (path === '/v1/app/config/challenge' && method === 'POST') {
        return {
          nonce: 'nonce_r9',
          domain: 'aura-config-apply-v1',
          device_id: 'dev_owner',
          action_kind: 'config_apply',
          base_revision: 2,
          payload_sha256: 'a'.repeat(64),
          expires_at: '2027-01-01T00:00:00Z',
        };
      }
      if (path === '/v1/app/config/test-connection' && method === 'POST') {
        return {
          ok: true,
          latency_ms: 42,
          status: 200,
          discovery_supported: true,
          discovered_models: [
            {
              id: 'anthropic/claude-sonnet-4-5',
              display_name: 'Claude Sonnet 4.5',
              context_tokens: 200000,
              owned_by: 'anthropic',
              capabilities: {
                streaming: true,
                tools: true,
                structured_output: true,
                vision: true,
                reasoning: true,
                tokenizer: 'cl100k_base',
                egress_zone: 'cloud',
              },
            },
            {
              id: 'openai/gpt-5',
              display_name: 'GPT-5',
              context_tokens: 256000,
              owned_by: 'openai',
              capabilities: {
                streaming: true,
                tools: true,
                structured_output: true,
                vision: true,
                reasoning: true,
                tokenizer: 'o200k_base',
                egress_zone: 'cloud',
              },
            },
          ],
        };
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
          revision: 3,
          active_revision: 3,
          global_revision: 3,
          node_local_revision: 0,
          tier_applied: 1,
          restart_required: false,
          pending_restart: false,
          pending_restart_fields: [],
          biometric_verified: false,
          reloaded_subsystems: ['models'],
        };
      }
      return {};
    });

    const client = new AuraWorkspaceClient(bridge);
    render(<SettingsHub client={client} initialSection="models" />);

    await waitFor(() => expect(screen.getByTestId('provider-card-router9')).toBeInTheDocument());

    fireEvent.click(screen.getByTestId('connect-discover-router9'));
    await waitFor(() => expect(screen.getByTestId('trusted-passkey-modal')).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: /Verify & Confirm/i }));

    await waitFor(() => expect(screen.getByTestId('provider-model-row-openai/gpt-5')).toBeInTheDocument());
    expect(screen.getByTestId('provider-model-row-anthropic/claude-sonnet-4-5')).toBeInTheDocument();

    fireEvent.click(screen.getByTestId('role-primary-openai/gpt-5'));

    await waitFor(() => expect(bridge.calls.some((c) => c.path === '/v1/app/config/apply')).toBe(true));
    const applyCall = bridge.calls.find((c) => c.path === '/v1/app/config/apply');
    expect(applyCall?.body).toMatchObject({
      patch: {
        models: {
          providers: {
            router9: expect.objectContaining({ api_key_ref: 'vault://router9_key' }),
          },
          definitions: {
            router9_openai_gpt_5: expect.objectContaining({
              provider: 'router9',
              model: 'openai/gpt-5',
              capabilities: expect.objectContaining({ context_tokens: 256000, vision: true, reasoning: true }),
            }),
          },
        },
        model_routes: {
          default: { candidates: ['router9_openai_gpt_5', 'primary'] },
        },
      },
    });
  });

  it('shows sanitized error banner and custom model fallback when provider discovery fails', async () => {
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
          config: {
            models: { definitions: { primary: { provider: 'openai', model: 'gpt-4.1' } } },
            model_routes: { default: { candidates: ['primary'] }, auxiliary: { candidates: ['primary'] } },
          },
          provenance: {},
        };
      }
      if (path === '/v1/app/config/test-connection' && method === 'POST') {
        return {
          ok: false,
          latency_ms: 15,
          status: 401,
          message: 'Invalid API key [redacted]',
          discovery_supported: false,
          discovered_models: [],
        };
      }
      return {};
    });

    const client = new AuraWorkspaceClient(bridge);
    render(<SettingsHub client={client} initialSection="models" />);
    await waitFor(() => expect(screen.getByTestId('provider-card-openai')).toBeInTheDocument());

    fireEvent.click(screen.getByTestId('connect-discover-openai'));

    await waitFor(() =>
      expect(screen.getByTestId('provider-error-openai')).toHaveTextContent('Invalid API key [redacted]'),
    );
    expect(screen.getByTestId('custom-model-fallback-openai')).toBeInTheDocument();
  });

  it('verifies a live AI answer and switches models via /v1/app/ai/check during SetupWizard Step 2', async () => {
    window.history.replaceState({}, '', '/setup?token=setup-tok-123');
    const bridge = new MockRuntimeBridge((path, method, body) => {
      if (path === '/v1/app/web/me') {
        return new AuraApiError(401, 'unauthorized', 'Not signed in');
      }
      if (path === '/v1/app/setup/status') {
        return { unclaimed: true, server_fingerprint: 'fp_setup_123' };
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
          csrf_token: 'csrf_123',
          expires_at: '2026-12-21T00:00:00Z',
          passkey_enrolled: false,
        };
      }
      if (path === '/v1/app/setup/progress') {
        return {
          needs_ai: true,
          owner_name: '',
          time_zone: 'UTC',
          approval_mode: 'auto_safe',
          config_file: '',
          locked: [],
        };
      }
      if (path === '/v1/app/ai/local') {
        return { state: 'absent', recommended: '', models: [] };
      }
      if (path === '/v1/app/ai/check' && method === 'POST') {
        const req = (body || {}) as { model?: string };
        const chosen = req.model || 'gemini-2.5-pro';
        return {
          ok: true,
          problem: '',
          provider_message: '',
          model: chosen,
          models: [
            { id: 'gemini-2.5-pro', display_name: 'Gemini 2.5 Pro', recommended: true, price_known: true },
            { id: 'gemini-2.5-flash', display_name: 'Gemini 2.5 Flash', recommended: false, price_known: true },
          ],
          reply: `Hello from ${chosen}!`,
          first_reply_ms: 900,
          tools_ok: true,
          price_known: true,
          context_tokens: 1048576,
          local: false,
        };
      }
      return {};
    });

    const client = new AuraWorkspaceClient(bridge);
    render(<SetupWizard client={client} onComplete={vi.fn(async () => undefined)} onAlreadyClaimed={vi.fn()} />);

    await waitFor(() => expect(screen.getByRole('button', { name: /Continue/i })).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: /Continue/i }));

    await waitFor(() => expect(screen.getByLabelText(/Google Gemini/i)).toBeInTheDocument());
    fireEvent.click(screen.getByLabelText(/Google Gemini/i));
    fireEvent.change(screen.getByLabelText(/Google Gemini key/i), { target: { value: 'AIza-live-key' } });
    fireEvent.click(screen.getByRole('button', { name: /^Connect$/i }));

    await waitFor(() => expect(screen.getByText('Hello from gemini-2.5-pro!')).toBeInTheDocument());
    const checkCalls = bridge.calls.filter((c) => c.path === '/v1/app/ai/check');
    expect(checkCalls[0]?.body).toMatchObject({
      provider: 'gemini',
      api_key: 'AIza-live-key',
    });

    fireEvent.change(screen.getByLabelText('Model'), { target: { value: 'gemini-2.5-flash' } });
    await waitFor(() => expect(screen.getByText('Hello from gemini-2.5-flash!')).toBeInTheDocument());
  });
});
