import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { AuraWorkspaceClient } from '../api/client';
import { SetupWizard } from '../features/auth/SetupWizard';
import { SettingsHub } from '../features/settings/SettingsHub';
import { MockRuntimeBridge } from './mockBridge';

describe('Live Provider Model Discovery (Web Workspace)', () => {
  it('fetches live models in ModelsScreen, filters, and auto-populates model ID and context_tokens', async () => {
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
      if (path === '/v1/app/config/revisions?limit=50') return { revisions: [] };
      if (path === '/v1/app/webauthn/credentials') return { credentials: [] };
      if (path === '/v1/app/config/discover-models' && method === 'POST') {
        return {
          ok: true,
          latency_ms: 42,
          status: 200,
          models: [
            { id: 'anthropic/claude-sonnet-4-5', display_name: 'Claude Sonnet 4.5', context_tokens: 200000, owned_by: 'anthropic' },
            { id: 'openai/gpt-5', display_name: 'GPT-5', context_tokens: 256000, owned_by: 'openai' },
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

    await waitFor(() => expect(screen.getByTestId('models-screen')).toBeInTheDocument());

    fireEvent.click(screen.getByRole('button', { name: /Add Model/i }));
    fireEvent.change(screen.getByLabelText('Definition Key'), { target: { value: 'router_fast' } });
    fireEvent.change(screen.getByLabelText('Provider'), { target: { value: 'router9' } });
    fireEvent.change(screen.getByLabelText(/API Key Reference/i), { target: { value: 'vault://router9_key' } });

    fireEvent.click(screen.getByTestId('fetch-models-button'));

    await waitFor(() => expect(screen.getByTestId('discovered-models-list')).toBeInTheDocument());
    expect(screen.getByTestId('discovered-model-anthropic/claude-sonnet-4-5')).toBeInTheDocument();
    expect(screen.getByTestId('discovered-model-openai/gpt-5')).toBeInTheDocument();

    const discoverCall = bridge.calls.find((c) => c.path === '/v1/app/config/discover-models');
    expect(discoverCall?.body).toMatchObject({
      provider: 'router9',
      credential_ref: 'vault://router9_key',
    });

    fireEvent.change(screen.getByLabelText('Filter discovered models'), { target: { value: 'gpt-5' } });
    expect(screen.queryByTestId('discovered-model-anthropic/claude-sonnet-4-5')).not.toBeInTheDocument();

    fireEvent.click(screen.getByTestId('discovered-model-openai/gpt-5'));
    expect((screen.getByLabelText('Model Identifier') as HTMLInputElement).value).toBe('openai/gpt-5');
    expect((screen.getByLabelText('Context Tokens (optional)') as HTMLInputElement).value).toBe('256000');

    fireEvent.click(screen.getByRole('button', { name: 'Apply Model Draft' }));
    fireEvent.click(screen.getByRole('button', { name: /Save Models & Budget/i }));

    await waitFor(() => expect(bridge.calls.some((c) => c.path === '/v1/app/config/apply')).toBe(true));
    const applyCall = bridge.calls.find((c) => c.path === '/v1/app/config/apply');
    expect(applyCall?.body).toMatchObject({
      patch: {
        models: {
          definitions: {
            router_fast: {
              provider: 'router9',
              model: 'openai/gpt-5',
              api_key_ref: 'vault://router9_key',
              capabilities: { context_tokens: 256000 },
            },
          },
        },
      },
    });
  });

  it('shows sanitized error banner when model discovery fails', async () => {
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
      if (path === '/v1/app/config/discover-models' && method === 'POST') {
        return { ok: false, models: [], latency_ms: 15, status: 401, error: 'Invalid API key [redacted]' };
      }
      return {};
    });

    const client = new AuraWorkspaceClient(bridge);
    render(<SettingsHub client={client} initialSection="models" />);
    await waitFor(() => expect(screen.getByTestId('models-screen')).toBeInTheDocument());

    fireEvent.click(screen.getByRole('button', { name: /Add Model/i }));
    fireEvent.click(screen.getByTestId('fetch-models-button'));

    await waitFor(() => expect(screen.getByTestId('discover-models-error')).toHaveTextContent('Invalid API key [redacted]'));
  });

  it('fetches live models during SetupWizard Step 2 using transient API key', async () => {
    const bridge = new MockRuntimeBridge((path, method) => {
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
      if (path === '/v1/app/config/discover-models' && method === 'POST') {
        return {
          ok: true,
          latency_ms: 33,
          status: 200,
          models: [
            { id: 'gemini-2.5-pro', display_name: 'Gemini 2.5 Pro', context_tokens: 1048576, owned_by: 'google' },
            { id: 'gemini-2.5-flash', display_name: 'Gemini 2.5 Flash', context_tokens: 1048576, owned_by: 'google' },
          ],
        };
      }
      return {};
    });

    const client = new AuraWorkspaceClient(bridge);
    render(<SetupWizard client={client} onComplete={vi.fn(async () => undefined)} onAlreadyClaimed={vi.fn()} />);

    await waitFor(() => expect(screen.getByLabelText('Single-Use Setup Token')).toBeInTheDocument());
    fireEvent.change(screen.getByLabelText('Single-Use Setup Token'), { target: { value: 'setup-tok-123' } });
    fireEvent.click(screen.getByRole('button', { name: /Claim Owner Device/i }));

    await waitFor(() => expect(screen.getByLabelText('Provider Preset')).toBeInTheDocument());
    fireEvent.change(screen.getByLabelText('Provider Preset'), { target: { value: 'gemini' } });
    fireEvent.change(screen.getByLabelText(/API Key/i), { target: { value: 'AIza-live-key' } });

    fireEvent.click(screen.getByTestId('fetch-models-button'));

    await waitFor(() => expect(screen.getByTestId('discovered-model-gemini-2.5-flash')).toBeInTheDocument());
    const discoverCall = bridge.calls.find((c) => c.path === '/v1/app/config/discover-models');
    expect(discoverCall?.body).toMatchObject({
      provider: 'gemini',
      transient_credential: 'AIza-live-key',
    });

    fireEvent.click(screen.getByTestId('discovered-model-gemini-2.5-flash'));
    expect((screen.getByLabelText('Primary Model ID') as HTMLInputElement).value).toBe('gemini-2.5-flash');
  });
});
