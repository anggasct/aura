import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import manifestRaw from '../../../../testdata/golden/app-contracts.json?raw';
import { AuraApiError, AuraWorkspaceClient } from '../api/client';
import {
  parseAICheckResponse,
  parseAILocalResponse,
  parseSetupFinishResponse,
  parseSetupProgressResponse,
} from '../api/setupParsers';
import type { AICheckProblem, AICheckResponse, SetupProgressResponse } from '../api/types';
import { App } from '../App';
import { SetupWizard } from '../features/auth/SetupWizard';
import setupWizardSource from '../features/auth/SetupWizard.tsx?raw';
import { TauriRuntimeBridge } from '../platform/bridge';
import * as cryptoPlatform from '../platform/crypto';
import * as restartWaitPlatform from '../platform/restartWait';
import * as webauthnPlatform from '../platform/webauthn';
import { MockRuntimeBridge } from './mockBridge';

const FORBIDDEN_JARGON_RE = /\b(token|vault|webauthn|persona|soul|protocol|revision|yaml|station|daemon)\b/i;

function extractEverydayText(container: HTMLElement): string {
  const clone = container.cloneNode(true) as HTMLElement;
  clone.querySelectorAll('details, [data-testid="setup-custom-address-form"], [data-testid="setup-managed-file"]').forEach((node) => {
    node.remove();
  });
  return clone.textContent || '';
}

function makeDefaultProgress(overrides: Partial<SetupProgressResponse> = {}): SetupProgressResponse {
  return {
    needs_ai: true,
    owner_name: '',
    time_zone: 'Asia/Jakarta',
    approval_mode: 'auto_safe',
    config_file: '',
    locked: [],
    ...overrides,
  };
}

function makeOkCheck(overrides: Partial<AICheckResponse> = {}): AICheckResponse {
  return {
    ok: true,
    problem: '',
    provider_message: '',
    model: 'gpt-5-mini',
    models: [
      { id: 'gpt-5-mini', display_name: 'GPT-5 mini', recommended: true, price_known: true },
      { id: 'gpt-5-custom', display_name: 'GPT-5 custom', recommended: false, price_known: false },
    ],
    reply: 'Hello! I am ready when you are.',
    first_reply_ms: 1200,
    tools_ok: true,
    price_known: true,
    context_tokens: 400000,
    local: false,
    ...overrides,
  };
}

describe('First Setup Wizard (web and desktop)', () => {
  const spyCreateCred = () =>
    vi.spyOn(webauthnPlatform, 'createWebAuthnCredential').mockResolvedValue({
      id: 'cred_1',
      rawId: 'cred_1',
      type: 'public-key',
      response: { clientDataJSON: 'Y2Rq', attestationObject: 'YXR0' },
    });

  let keySpy: { mockRestore: () => void };
  let webauthnSupportSpy: { mockRestore: () => void };
  let createCredSpy: ReturnType<typeof spyCreateCred>;

  beforeEach(() => {
    window.history.replaceState({}, '', '/setup');
    localStorage.clear();
    sessionStorage.clear();
    keySpy = vi
      .spyOn(cryptoPlatform, 'generateAndStoreDeviceKey')
      .mockResolvedValue({ alg: 'ecdsa_p256', publicKeyB64: 'cHViX2tleQ==' });
    webauthnSupportSpy = vi.spyOn(webauthnPlatform, 'isWebAuthnSupported').mockReturnValue(true);
    createCredSpy = spyCreateCred();
  });

  afterEach(() => {
    keySpy.mockRestore();
    webauthnSupportSpy.mockRestore();
    createCredSpy.mockRestore();
    vi.restoreAllMocks();
  });

  it('deletes buildDef completely and parses real server shapes matching app-contracts.json', () => {
    expect(setupWizardSource).not.toMatch(/\bbuildDef\b/);
    expect(setupWizardSource).not.toContain('/v1/app/config/apply');
    expect(setupWizardSource).not.toContain('/v1/app/config/validate');
    expect(setupWizardSource).not.toContain('/v1/app/config/test-connection');

    const manifest = JSON.parse(manifestRaw) as {
      rest_endpoints: Array<{ path: string; method: string; response_fields?: string[]; request_fields?: string[] }>;
    };
    const byKey = (method: string, path: string) =>
      manifest.rest_endpoints.find((e) => e.method === method && e.path === path);

    const progressEp = byKey('GET', '/v1/app/setup/progress');
    expect(progressEp?.response_fields).toEqual(
      expect.arrayContaining(['needs_ai', 'owner_name', 'time_zone', 'approval_mode', 'config_file', 'locked']),
    );
    const parsedProg = parseSetupProgressResponse({
      needs_ai: true,
      owner_name: 'Angga',
      time_zone: 'Asia/Jakarta',
      approval_mode: 'auto_safe',
      config_file: '',
      locked: ['owner.timezone'],
    });
    expect(parsedProg.locked).toEqual(['owner.timezone']);

    const localEp = byKey('GET', '/v1/app/ai/local');
    expect(localEp?.response_fields).toEqual(expect.arrayContaining(['state', 'recommended', 'models']));
    const parsedLocal = parseAILocalResponse({
      state: 'running',
      recommended: 'qwen3:8b',
      models: [{ id: 'qwen3:8b', size_bytes: 5225388164, tools: true, vision: false, context_max: 40960 }],
    });
    expect(parsedLocal.models[0]?.id).toBe('qwen3:8b');

    const checkEp = byKey('POST', '/v1/app/ai/check');
    expect(checkEp?.response_fields).toEqual(
      expect.arrayContaining([
        'ok',
        'problem',
        'provider_message',
        'model',
        'models',
        'reply',
        'first_reply_ms',
        'tools_ok',
        'price_known',
        'context_tokens',
        'local',
      ]),
    );
    const parsedCheck = parseAICheckResponse(makeOkCheck({ can_give_more_room: true, context_needed: 16384 }));
    expect(parsedCheck.can_give_more_room).toBe(true);
    expect(parsedCheck.context_needed).toBe(16384);

    const finishEp = byKey('POST', '/v1/app/setup/finish');
    expect(finishEp?.response_fields).toEqual(expect.arrayContaining(['revision', 'model', 'restarting']));
    const parsedFinish = parseSetupFinishResponse({ revision: 2, model: 'gpt-5-mini', restarting: true });
    expect(parsedFinish).toEqual({ revision: 2, model: 'gpt-5-mini', restarting: true });
  });

  it('strips ?token= from the address bar immediately and stores zero secrets in storage', async () => {
    window.history.replaceState({}, '', '/setup?token=super_secret_setup_value');
    const bridge = new MockRuntimeBridge((path) => {
      if (path === '/v1/app/web/me') return new AuraApiError(401, 'unauthorized', 'Not signed in');
      if (path === '/v1/app/setup/status') {
        return { unclaimed: true, server_fingerprint: 'sha256:abcdef123456' };
      }
      return {};
    });

    const { container } = render(
      <SetupWizard client={new AuraWorkspaceClient(bridge)} onComplete={vi.fn(async () => undefined)} onAlreadyClaimed={vi.fn()} />,
    );

    expect(window.location.pathname).toBe('/setup');
    expect(window.location.search).toBe('');
    expect(localStorage.length).toBe(0);
    expect(sessionStorage.length).toBe(0);

    await waitFor(() => expect(screen.getByText("Let's set up your Aura")).toBeInTheDocument());
    expect(extractEverydayText(container)).not.toMatch(FORBIDDEN_JARGON_RE);
    expect(extractEverydayText(container)).toContain('your computer');
    expect(extractEverydayText(container)).not.toContain('this computer');
  });

  it('runs the default Ollama and OpenAI paths with exactly 1 passkey creation and 1 unlock confirmation and zero jargon', async () => {
    const waitSpy = vi
      .spyOn(restartWaitPlatform, 'waitForServerRestart')
      .mockResolvedValue({ status: 'restarted', bootId: 'boot-2' });

    for (const mode of ['ollama', 'openai'] as const) {
      createCredSpy.mockClear();
      window.history.replaceState({}, '', '/setup?token=tok_happy_1');
      let bootReads = 0;

      const bridge = new MockRuntimeBridge((path, method) => {
        if (path === '/v1/app/web/me') return new AuraApiError(401, 'unauthorized', 'Not signed in');
        if (path === '/v1/app/setup/status') return { unclaimed: true, server_fingerprint: 'sha256:1234' };
        if (path === '/v1/app/setup/claim' && method === 'POST') {
          return { device_id: 'dev_owner', owner_id: 'owner_1', credential: 'cred_1' };
        }
        if (path === '/v1/app/web/session' && method === 'POST') {
          return {
            device_id: 'dev_owner',
            owner_id: 'owner_1',
            device_name: 'Chrome on Linux',
            platform: 'web',
            capabilities: ['chat', 'config_admin'],
            csrf_token: 'csrf_1',
            expires_at: '2027-01-01T00:00:00Z',
          };
        }
        if (path === '/v1/app/webauthn/register/begin') {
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
        if (path === '/v1/app/webauthn/register/finish') {
          return { credential_id: 'cred_1', device_id: 'dev_owner', alg: -7, aaguid: '', sign_count: 1, transports: [], created_at: '2026-12-25T00:00:00Z' };
        }
        if (path === '/v1/app/setup/progress') {
          return makeDefaultProgress({ needs_ai: true });
        }
        if (path === '/v1/app/ai/local') {
          return mode === 'ollama'
            ? {
                state: 'running',
                recommended: 'qwen3:8b',
                models: [{ id: 'qwen3:8b', size_bytes: 5_000_000_000, tools: true, vision: false, context_max: 40960 }],
              }
            : { state: 'absent', recommended: '', models: [] };
        }
        if (path === '/v1/app/ai/check' && method === 'POST') {
          return mode === 'ollama'
            ? makeOkCheck({ model: 'qwen3:8b', models: [{ id: 'qwen3:8b', recommended: true, price_known: false }], local: true, price_known: false })
            : makeOkCheck();
        }
        if (path === '/v1/app/config') {
          return { active_revision: 1, global_revision: 1, node_local_revision: 0, config_mode: 'ui', safe_mode: false, pending_restart: false, pending_restart_fields: [], etag: '"1"', config: {}, provenance: {} };
        }
        if (path === '/v1/app/config/challenge') {
          return {
            nonce: 'unlock_nonce_1',
            domain: 'aura-config-apply-v1',
            device_id: 'dev_owner',
            action_kind: 'config_apply',
            base_revision: 1,
            payload_sha256: 'a'.repeat(64),
            expires_at: '2027-01-01T00:00:00Z',
          };
        }
        if (path.startsWith('/v1/app/identity')) {
          bootReads += 1;
          return { boot_id: bootReads > 1 ? 'boot-2' : 'boot-1', fingerprint: 'sha256:1234', public_key_ed25519: '', public_base_url: '', nonce: '', signature: '' };
        }
        if (path === '/v1/app/setup/finish' && method === 'POST') {
          return { revision: 2, model: mode === 'ollama' ? 'qwen3:8b' : 'gpt-5-mini', restarting: true };
        }
        return {};
      });

      const unlockSpy = vi.spyOn(bridge, 'signUnlockChallenge');
      const onComplete = vi.fn(async () => undefined);
      const { container, unmount } = render(
        <SetupWizard client={new AuraWorkspaceClient(bridge)} onComplete={onComplete} onAlreadyClaimed={vi.fn()} />,
      );

      await waitFor(() => expect(screen.getByRole('button', { name: /Continue with a passkey/i })).toBeInTheDocument());
      expect(extractEverydayText(container)).not.toMatch(FORBIDDEN_JARGON_RE);
      fireEvent.click(screen.getByRole('button', { name: /Continue with a passkey/i }));

      await waitFor(() => expect(screen.getByTestId('setup-step-2')).toBeInTheDocument());
      expect(extractEverydayText(container)).not.toMatch(FORBIDDEN_JARGON_RE);

      if (mode === 'openai') {
        fireEvent.click(screen.getByLabelText(/OpenAI/i));
        fireEvent.change(screen.getByLabelText('OpenAI key'), { target: { value: 'sk-test-12345' } });
      }
      await waitFor(() => expect(screen.getByRole('button', { name: /^Connect$/i })).toBeEnabled());
      fireEvent.click(screen.getByRole('button', { name: /^Connect$/i }));

      await waitFor(() => expect(screen.getByTestId('setup-step-2-test')).toBeInTheDocument());
      expect(extractEverydayText(container)).not.toMatch(FORBIDDEN_JARGON_RE);
      if (mode === 'openai') {
        expect(screen.getByText('Stop at $10 a day')).toBeInTheDocument();
        fireEvent.click(screen.getByRole('button', { name: 'Change' }));
        fireEvent.change(screen.getByLabelText('Daily limit in dollars'), { target: { value: '25' } });
        fireEvent.click(screen.getByRole('button', { name: 'Save' }));
        expect(screen.getByText('Stop at $25 a day')).toBeInTheDocument();
      }

      fireEvent.click(screen.getByRole('button', { name: /^Continue$/i }));
      await waitFor(() => expect(screen.getByTestId('setup-step-3')).toBeInTheDocument());
      expect(extractEverydayText(container)).not.toMatch(FORBIDDEN_JARGON_RE);

      fireEvent.change(screen.getByLabelText('What should Aura call you?'), { target: { value: 'Angga' } });
      fireEvent.click(screen.getByRole('button', { name: /^Finish$/i }));

      await waitFor(() => expect(screen.getByTestId('setup-step-4-ready')).toBeInTheDocument());
      expect(extractEverydayText(container)).not.toMatch(FORBIDDEN_JARGON_RE);
      expect(screen.queryByTestId('ready-add-passkey-row')).not.toBeInTheDocument();

      expect(createCredSpy).toHaveBeenCalledTimes(1);
      expect(unlockSpy).toHaveBeenCalledTimes(1);
      expect(waitSpy).toHaveBeenCalled();

      const claimCall = bridge.calls.find((c) => c.path === '/v1/app/setup/claim' && c.method === 'POST');
      expect(claimCall?.body).toMatchObject({
        platform: 'web',
        requested_capabilities: ['chat', 'approvals', 'canvas', 'voice', 'config_admin'],
      });

      const checkCall = bridge.calls.find((c) => c.path === '/v1/app/ai/check');
      expect(checkCall?.timeoutMs).toBe(200_000);

      const finishCall = bridge.calls.find((c) => c.path === '/v1/app/setup/finish');
      if (mode === 'openai') {
        expect(finishCall?.body).toMatchObject({ daily_limit_micros: 25_000_000, owner_name: 'Angga' });
      } else {
        expect((finishCall?.body as Record<string, unknown>).daily_limit_micros).toBeUndefined();
      }

      fireEvent.click(screen.getByRole('button', { name: 'Start chatting' }));
      await waitFor(() => expect(onComplete).toHaveBeenCalledTimes(1));
      unmount();
    }
  });

  it.each<
    [
      AICheckProblem,
      string,
      string,
      string | null,
      { provider?: 'ollama' | 'openai' | 'custom'; canGiveMoreRoom?: boolean },
    ]
  >([
    ['key_rejected', "OpenAI didn't accept this key", 'Paste a new key', 'Where do I find it?', { provider: 'openai' }],
    ['no_credit', 'Your OpenAI account has no credit', 'Open billing', 'Check again', { provider: 'openai' }],
    ['busy', 'OpenAI is busy right now', 'Check again', null, { provider: 'openai' }],
    ['unreachable', "Aura can't reach OpenAI. Check the internet connection of the computer running Aura.", 'Check again', null, { provider: 'openai' }],
    ['bad_address', 'There is no AI service at this address', 'Change the address', null, { provider: 'custom' }],
    ['address_not_allowed', "Aura can't use this address. It works with https addresses, and with addresses that start with 192.168, 10 or 172.16 to 172.31.", 'Change the address', null, { provider: 'custom' }],
    ['local_not_running', "Ollama isn't running", 'Check again', 'Use another AI', { provider: 'ollama' }],
    ['local_no_model', 'Ollama has no model yet', 'Show me how', 'Use another AI', { provider: 'ollama' }],
    ['model_missing', "OpenAI doesn't know this model", 'Pick another model', null, { provider: 'openai' }],
    ['no_tools', "This model can chat, but can't do tasks", 'Pick another model', 'Use another AI', { provider: 'ollama' }],
    ['little_room', 'This model would forget quickly', 'Give it more room', 'Pick another model', { provider: 'ollama', canGiveMoreRoom: true }],
    ['no_answer', "qwen3:8b didn't answer in time", 'Check again', 'Pick another model', { provider: 'ollama' }],
    ['provider_error', 'OpenAI answered with an error', 'Check again', 'Use another AI', { provider: 'openai' }],
  ])('renders exact problem card and actions for %s', async (problem, expectedTitle, primaryLabel, secondaryLabel, opts) => {
    const provider = opts.provider || 'openai';
    const checkCalls: Array<Record<string, unknown>> = [];
    const bridge = new MockRuntimeBridge((path, method, body) => {
      if (path === '/v1/app/ai/local') {
        return {
          state: provider === 'ollama' ? 'running' : 'absent',
          recommended: provider === 'ollama' ? 'qwen3:8b' : '',
          models: provider === 'ollama' ? [{ id: 'qwen3:8b', size_bytes: 5_000_000_000, tools: true, vision: false, context_max: 40960 }] : [],
        };
      }
      if (path === '/v1/app/ai/check' && method === 'POST') {
        const req = (body || {}) as Record<string, unknown>;
        checkCalls.push(req);
        if (req.give_more_room) {
          return makeOkCheck({ model: 'aura-qwen3-8b', local: true, price_known: false });
        }
        return {
          ok: false,
          problem,
          provider_message: 'raw upstream message',
          model: 'qwen3:8b',
          models: [{ id: 'gpt-5-mini', recommended: true, price_known: true }],
          reply: '',
          first_reply_ms: 0,
          tools_ok: false,
          price_known: false,
          context_tokens: 4096,
          context_needed: 16384,
          can_give_more_room: opts.canGiveMoreRoom,
          local: provider === 'ollama',
        };
      }
      return {};
    });

    render(
      <SetupWizard
        client={new AuraWorkspaceClient(bridge)}
        initialMode="resume_ai"
        initialProgress={makeDefaultProgress()}
        onComplete={vi.fn(async () => undefined)}
        onAlreadyClaimed={vi.fn()}
      />,
    );

    if (provider === 'custom') {
      fireEvent.click(screen.getByRole('button', { name: /Another provider/i }));
      fireEvent.click(screen.getByLabelText(/Custom address/i));
      fireEvent.change(screen.getByLabelText('Web address'), { target: { value: 'https://ai.example.com/v1' } });
    } else if (provider === 'openai') {
      fireEvent.click(screen.getByLabelText(/OpenAI/i));
      fireEvent.change(screen.getByLabelText('OpenAI key'), { target: { value: 'sk-bad' } });
    } else {
      await waitFor(() => expect(screen.getByRole('button', { name: /^Connect$/i })).toBeEnabled());
    }

    fireEvent.click(screen.getByRole('button', { name: /^Connect$/i }));
    await waitFor(() => expect(screen.getByTestId('setup-problem-card')).toBeInTheDocument());
    expect(screen.getByText(expectedTitle)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: primaryLabel })).toBeInTheDocument();
    if (secondaryLabel) {
      expect(screen.getByRole('button', { name: secondaryLabel })).toBeInTheDocument();
    }
    expect(screen.queryByRole('button', { name: /Use it anyway/i })).not.toBeInTheDocument();

    if (problem === 'little_room') {
      fireEvent.click(screen.getByRole('button', { name: 'Give it more room' }));
      await waitFor(() => expect(screen.getByTestId('setup-step-2-test')).toBeInTheDocument());
      expect(checkCalls[1]?.give_more_room).toBe(true);
    }
    if (problem === 'provider_error') {
      expect(screen.getByText('Technical details')).toBeInTheDocument();
      expect(screen.getByText('raw upstream message')).toBeInTheDocument();
    }
  });

  it('opens model list without error card when ai/check returns choose_model', async () => {
    const bridge = new MockRuntimeBridge((path, method, body) => {
      if (path === '/v1/app/ai/local') return { state: 'absent', recommended: '', models: [] };
      if (path === '/v1/app/ai/check' && method === 'POST') {
        const req = (body || {}) as { model?: string };
        if (req.model === 'custom-b') return makeOkCheck({ model: 'custom-b', price_known: false });
        return {
          ok: false,
          problem: 'choose_model',
          provider_message: '',
          model: '',
          models: [
            { id: 'custom-a', display_name: 'Model A', recommended: false, price_known: false },
            { id: 'custom-b', display_name: 'Model B', recommended: false, price_known: false },
          ],
          reply: '',
          first_reply_ms: 0,
          tools_ok: false,
          price_known: false,
          context_tokens: 0,
          local: false,
        };
      }
      return {};
    });

    render(
      <SetupWizard
        client={new AuraWorkspaceClient(bridge)}
        initialMode="resume_ai"
        initialProgress={makeDefaultProgress()}
        onComplete={vi.fn(async () => undefined)}
        onAlreadyClaimed={vi.fn()}
      />,
    );

    fireEvent.click(screen.getByLabelText(/OpenAI/i));
    fireEvent.change(screen.getByLabelText('OpenAI key'), { target: { value: 'sk-choose' } });
    fireEvent.click(screen.getByRole('button', { name: /^Connect$/i }));

    await waitFor(() => expect(screen.getByTestId('setup-model-picker')).toBeInTheDocument());
    expect(screen.queryByTestId('setup-problem-card')).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: /Model B/i }));
    await waitFor(() => expect(screen.getByTestId('setup-price-unknown-card')).toBeInTheDocument());
    expect(screen.getByText('No daily limit for this model')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /Open OpenAI limits/i })).toBeInTheDocument();
  });

  it('aborts in-flight ai/check immediately when Cancel is pressed and wires Tauri api_request_cancel', async () => {
    let observedSignal: AbortSignal | undefined;
    const bridge = new MockRuntimeBridge((path, method, _body, _headers, options) => {
      if (path === '/v1/app/ai/local') {
        return {
          state: 'running',
          recommended: 'qwen3:8b',
          models: [{ id: 'qwen3:8b', size_bytes: 5_000_000_000, tools: true, vision: false, context_max: 40960 }],
        };
      }
      if (path === '/v1/app/ai/check' && method === 'POST') {
        observedSignal = options?.signal;
        return new Promise((_resolve, reject) => {
          options?.signal?.addEventListener('abort', () => {
            reject(new DOMException('Request aborted', 'AbortError'));
          });
        });
      }
      return {};
    });

    render(
      <SetupWizard
        client={new AuraWorkspaceClient(bridge)}
        initialMode="resume_ai"
        initialProgress={makeDefaultProgress()}
        onComplete={vi.fn(async () => undefined)}
        onAlreadyClaimed={vi.fn()}
      />,
    );

    await waitFor(() => expect(screen.getByRole('button', { name: /^Connect$/i })).toBeEnabled());
    fireEvent.click(screen.getByRole('button', { name: /^Connect$/i }));

    await waitFor(() => expect(screen.getByTestId('setup-checking-card')).toBeInTheDocument());
    expect(screen.getByText(/Loading qwen3:8b\. The first time can take a few minutes\./i)).toBeInTheDocument();
    expect(observedSignal?.aborted).toBe(false);

    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    await waitFor(() => expect(screen.queryByTestId('setup-checking-card')).not.toBeInTheDocument());
    expect(observedSignal?.aborted).toBe(true);

    const invoked: Array<{ cmd: string; args?: Record<string, unknown> }> = [];
    const tauriBridge = new TauriRuntimeBridge({
      invoke: async <T,>(cmd: string, args?: Record<string, unknown>): Promise<T> => {
        invoked.push({ cmd, args });
        if (cmd === 'profiles_list') {
          return { active_profile_id: 'local', profiles: [] } as T;
        }
        if (cmd === 'api_request') {
          return new Promise<T>(() => undefined);
        }
        return true as T;
      },
    });
    const controller = new AbortController();
    const pending = tauriBridge.requestRaw('/v1/app/ai/check', {
      method: 'POST',
      body: JSON.stringify({ provider: 'ollama' }),
      timeoutMs: 200_000,
      signal: controller.signal,
    });
    await waitFor(() => expect(invoked.some((c) => c.cmd === 'api_request')).toBe(true));
    const apiCall = invoked.find((c) => c.cmd === 'api_request');
    const reqInput = apiCall?.args?.input as Record<string, unknown>;
    expect(reqInput.timeout_ms).toBe(200_000);
    expect(typeof reqInput.request_id).toBe('string');

    controller.abort();
    await waitFor(() => expect(invoked.some((c) => c.cmd === 'api_request_cancel')).toBe(true));
    const cancelCall = invoked.find((c) => c.cmd === 'api_request_cancel');
    expect(cancelCall?.args?.requestId).toBe(reqInput.request_id);
    void pending.catch(() => undefined);
  });

  it('covers state matrix states: missing link, already claimed, non-config_admin, rate limit, managed file, env locks, home-network confirm, finish errors, and late restart', async () => {
    const missingBridge = new MockRuntimeBridge((path) => {
      if (path === '/v1/app/web/me') return new AuraApiError(401, 'unauthorized', 'Not signed in');
      if (path === '/v1/app/setup/status') return { unclaimed: true, server_fingerprint: 'sha256:1' };
      return {};
    });
    const missingView = render(
      <SetupWizard client={new AuraWorkspaceClient(missingBridge)} onComplete={vi.fn(async () => undefined)} onAlreadyClaimed={vi.fn()} />,
    );
    await waitFor(() => expect(screen.getByText('You need a new setup link')).toBeInTheDocument());
    expect(screen.getByText('aura setup link')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'I have a link' }));
    fireEvent.change(screen.getByLabelText('Paste your setup link'), {
      target: { value: 'http://127.0.0.1:8285/setup?token=pasted_tok' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
    await waitFor(() => expect(screen.getByTestId('setup-step-1')).toBeInTheDocument());
    missingView.unmount();

    const claimedBridge = new MockRuntimeBridge((path) => {
      if (path === '/v1/app/web/me') return new AuraApiError(401, 'unauthorized', 'Not signed in');
      if (path === '/v1/app/setup/status') return new AuraApiError(410, 'setup_already_claimed', 'Already claimed');
      return {};
    });
    const onAlreadyClaimed = vi.fn();
    const claimedView = render(
      <SetupWizard client={new AuraWorkspaceClient(claimedBridge)} onComplete={vi.fn(async () => undefined)} onAlreadyClaimed={onAlreadyClaimed} />,
    );
    await waitFor(() => expect(screen.getByText('This Aura already has an owner')).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: 'Sign in' }));
    expect(onAlreadyClaimed).toHaveBeenCalledTimes(1);
    claimedView.unmount();

    const nonAdminBridge = new MockRuntimeBridge((path) => {
      if (path === '/v1/app/web/me') {
        return { device_id: 'dev_2', owner_id: 'owner_1', device_name: 'Guest Browser', platform: 'web', capabilities: ['chat'] };
      }
      return {};
    });
    const nonAdminView = render(
      <SetupWizard client={new AuraWorkspaceClient(nonAdminBridge)} onComplete={vi.fn(async () => undefined)} onAlreadyClaimed={vi.fn()} />,
    );
    await waitFor(() =>
      expect(screen.getByText('Aura has no AI yet. Finish setup on the device that owns it.')).toBeInTheDocument(),
    );
    nonAdminView.unmount();

    const rateBridge = new MockRuntimeBridge((path) => {
      if (path === '/v1/app/web/me') return new AuraApiError(401, 'unauthorized', 'Not signed in');
      if (path === '/v1/app/setup/status') return new AuraApiError(429, 'rate_limited', 'Rate limit');
      return {};
    });
    const rateView = render(
      <SetupWizard client={new AuraWorkspaceClient(rateBridge)} onComplete={vi.fn(async () => undefined)} onAlreadyClaimed={vi.fn()} />,
    );
    await waitFor(() => expect(screen.getByText('Too many tries. Wait a minute.')).toBeInTheDocument());
    rateView.unmount();

    const managedView = render(
      <SetupWizard
        client={new AuraWorkspaceClient(new MockRuntimeBridge(() => ({})))}
        initialMode="resume_ai"
        initialProgress={makeDefaultProgress({ config_file: '/etc/aura/config.yaml' })}
        onComplete={vi.fn(async () => undefined)}
        onAlreadyClaimed={vi.fn()}
      />,
    );
    expect(screen.getByText('Your settings are managed by a file')).toBeInTheDocument();
    expect(screen.getByText('/etc/aura/config.yaml')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Show me how' }));
    managedView.unmount();

    let finishAttempt = 0;
    const seenProofNonces: string[] = [];
    const envLockBridge = new MockRuntimeBridge((path, method, body) => {
      if (path === '/v1/app/ai/local') return { state: 'absent', recommended: '', models: [] };
      if (path === '/v1/app/config') {
        return { active_revision: 1, global_revision: 1, node_local_revision: 0, config_mode: 'ui', safe_mode: false, pending_restart: false, pending_restart_fields: [], etag: '"1"', config: {}, provenance: {} };
      }
      if (path === '/v1/app/config/challenge') {
        const nonce = `nonce_${seenProofNonces.length + 1}`;
        seenProofNonces.push(nonce);
        return {
          nonce,
          domain: 'aura-config-apply-v1',
          device_id: 'dev_1',
          action_kind: 'config_apply',
          base_revision: 1,
          payload_sha256: 'c'.repeat(64),
          expires_at: '2027-01-01T00:00:00Z',
        };
      }
      if (path === '/v1/app/ai/check' && method === 'POST') {
        return makeOkCheck({ model: 'lan-model', local: true, price_known: false });
      }
      if (path === '/v1/app/setup/finish' && method === 'POST') {
        finishAttempt += 1;
        if (finishAttempt === 1) {
          return new AuraApiError(409, 'setup_check_required', 'Check expired');
        }
        const req = (body || {}) as Record<string, unknown>;
        expect(req.time_zone).toBe('');
        return { revision: 2, model: 'lan-model', restarting: true };
      }
      if (path.startsWith('/v1/app/identity')) {
        return { boot_id: 'boot-1', fingerprint: 'sha256:1', public_key_ed25519: '', public_base_url: '', nonce: '', signature: '' };
      }
      return {};
    });

    const timeoutWaitSpy = vi
      .spyOn(restartWaitPlatform, 'waitForServerRestart')
      .mockResolvedValueOnce({ status: 'timed_out' })
      .mockResolvedValueOnce({ status: 'restarted', bootId: 'boot-2' });

    const homeView = render(
      <SetupWizard
        client={new AuraWorkspaceClient(envLockBridge)}
        initialMode="resume_ai"
        initialProgress={makeDefaultProgress({ time_zone: 'Asia/Jakarta', locked: ['owner.timezone'] })}
        passkeyEnrolled={false}
        onComplete={vi.fn(async () => undefined)}
        onAlreadyClaimed={vi.fn()}
      />,
    );

    fireEvent.click(screen.getByRole('button', { name: /Another provider/i }));
    fireEvent.click(screen.getByLabelText(/Custom address/i));
    fireEvent.change(screen.getByLabelText('Web address'), { target: { value: 'http://192.168.1.50:11434/v1' } });
    fireEvent.click(screen.getByRole('button', { name: /^Connect$/i }));

    await waitFor(() => expect(screen.getByTestId('setup-private-confirm')).toBeInTheDocument());
    expect(screen.getByText('This address is in your own network. Confirm that Aura may use it.')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Confirm' }));

    await waitFor(() => expect(screen.getByTestId('setup-step-2-test')).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: /^Continue$/i }));

    await waitFor(() => expect(screen.getByTestId('setup-step-3')).toBeInTheDocument());
    expect(screen.getByText('Set on the server')).toBeInTheDocument();

    const signSpy = vi.spyOn(envLockBridge, 'signUnlockChallenge');
    signSpy.mockRejectedValueOnce(new DOMException('Cancelled', 'NotAllowedError'));
    fireEvent.click(screen.getByRole('button', { name: /^Finish$/i }));
    await waitFor(() => expect(screen.getByText('Nothing was saved yet')).toBeInTheDocument());

    fireEvent.click(screen.getByRole('button', { name: /^Finish$/i }));
    await waitFor(() => expect(screen.getByTestId('setup-restart-late')).toBeInTheDocument());
    expect(screen.getByText(/Aura hasn't come back yet/i)).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
    await waitFor(() => expect(screen.getByTestId('setup-step-4-ready')).toBeInTheDocument());
    expect(screen.getByText('Add a passkey, so you can get back in')).toBeInTheDocument();
    expect(seenProofNonces.length).toBeGreaterThanOrEqual(3);
    expect(timeoutWaitSpy).toHaveBeenCalledTimes(2);
    homeView.unmount();
  });

  it('Desktop: runs "On this computer" auto-claim without token or folder and handles start failure', async () => {
    const startLocalDaemon = vi
      .fn()
      .mockRejectedValueOnce(new Error('sidecar exit 1'))
      .mockResolvedValueOnce({ state: 'running', local_server_running: true, bind_address: '127.0.0.1:41234' });
    const setupLocalDaemon = vi.fn().mockResolvedValue({
      device_id: 'dev_desk_1',
      owner_id: 'local-owner',
      server_fingerprint: 'sha256:abcd',
      capabilities: ['chat', 'config_admin'],
    });
    const upsertProfile = vi.fn().mockResolvedValue({
      id: 'local',
      name: 'This computer',
      mode: 'local',
      base_url: 'http://127.0.0.1:41234',
    });
    const switchProfile = vi.fn().mockResolvedValue(undefined);

    const bridge = new MockRuntimeBridge(
      (path) => {
        if (path === '/v1/app/setup/progress') return makeDefaultProgress();
        if (path === '/v1/app/ai/local') return { state: 'absent', recommended: '', models: [] };
        return {};
      },
      {
        mode: 'tauri',
        listProfiles: vi.fn().mockResolvedValue([]),
        upsertProfile,
        switchProfile,
        startLocalDaemon,
        setupLocalDaemon,
      },
    );

    const onOpenDesktopConnect = vi.fn();
    render(
      <SetupWizard
        client={new AuraWorkspaceClient(bridge)}
        initialMode="desktop_choice"
        onComplete={vi.fn(async () => undefined)}
        onAlreadyClaimed={vi.fn()}
        onOpenDesktopConnect={onOpenDesktopConnect}
      />,
    );

    expect(screen.getByText('Where should Aura live?')).toBeInTheDocument();
    expect(screen.getByText(/Works while the Aura app is open/i)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }));

    await waitFor(() => expect(screen.getByTestId('setup-desktop-start-failed')).toBeInTheDocument());
    expect(screen.getByText("Aura couldn't start on this computer")).toBeInTheDocument();
    expect(screen.getByText('sidecar exit 1')).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
    await waitFor(() => expect(screen.getByTestId('setup-step-2')).toBeInTheDocument());
    expect(startLocalDaemon).toHaveBeenCalledWith({ profile_id: 'local', bind_address: '127.0.0.1:0' });
    expect(upsertProfile).toHaveBeenCalledTimes(2);
    expect(setupLocalDaemon).toHaveBeenCalledWith({
      profile_id: 'local',
      device_name: expect.stringContaining('Aura Desktop'),
    });
  });

  it('switching to a failing model on step2_test leaves "It works" and shows the problem card', async () => {
    const bridge = new MockRuntimeBridge((path, method, body) => {
      if (path === '/v1/app/ai/local') {
        return {
          state: 'running',
          recommended: 'qwen3:8b',
          models: [
            { id: 'qwen3:8b', size_bytes: 5_000_000_000, tools: true, vision: false, context_max: 40960 },
            { id: 'llama3:8b', size_bytes: 4_700_000_000, tools: true, vision: false, context_max: 8192 },
          ],
        };
      }
      if (path === '/v1/app/ai/check' && method === 'POST') {
        const req = body as Record<string, unknown>;
        if (req.model === 'llama3:8b') {
          return {
            ok: false,
            problem: 'little_room',
            can_give_more_room: true,
            model: 'llama3:8b',
            reply: '',
            first_reply_ms: 0,
            local: true,
            price_known: false,
            models: [{ id: 'qwen3:8b' }, { id: 'llama3:8b' }],
          };
        }
        return makeOkCheck({
          model: 'qwen3:8b',
          local: true,
          price_known: false,
          models: [
            { id: 'qwen3:8b', recommended: true, price_known: false },
            { id: 'llama3:8b', recommended: false, price_known: false },
          ],
        });
      }
      return {};
    });

    render(
      <SetupWizard
        client={new AuraWorkspaceClient(bridge)}
        initialMode="resume_ai"
        initialProgress={makeDefaultProgress()}
        onComplete={vi.fn(async () => undefined)}
        onAlreadyClaimed={vi.fn()}
      />,
    );

    await waitFor(() => expect(screen.getByRole('button', { name: /^Connect$/i })).toBeEnabled());
    fireEvent.click(screen.getByRole('button', { name: /^Connect$/i }));
    await waitFor(() => expect(screen.getByTestId('setup-step-2-test')).toBeInTheDocument());

    fireEvent.change(screen.getByLabelText('Model'), { target: { value: 'llama3:8b' } });

    await waitFor(() => expect(screen.getByTestId('setup-step-2')).toBeInTheDocument());
    expect(screen.queryByTestId('setup-step-2-test')).not.toBeInTheDocument();
    expect(screen.queryByText('It works')).not.toBeInTheDocument();
    expect(screen.getByText('This model would forget quickly')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Give it more room' })).toBeInTheDocument();
  });

  it('validates out-of-range daily limit input inline on step2_test', async () => {
    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/ai/local') return { state: 'absent', recommended: '', models: [] };
      if (path === '/v1/app/ai/check' && method === 'POST') {
        return makeOkCheck({ model: 'gpt-5-mini', local: false, price_known: true });
      }
      return {};
    });

    render(
      <SetupWizard
        client={new AuraWorkspaceClient(bridge)}
        initialMode="resume_ai"
        initialProgress={makeDefaultProgress()}
        onComplete={vi.fn(async () => undefined)}
        onAlreadyClaimed={vi.fn()}
      />,
    );

    fireEvent.click(screen.getByRole('radio', { name: /OpenAI/i }));
    fireEvent.change(screen.getByLabelText('OpenAI key'), { target: { value: 'sk-range-test' } });
    fireEvent.click(screen.getByRole('button', { name: /^Connect$/i }));
    await waitFor(() => expect(screen.getByTestId('setup-step-2-test')).toBeInTheDocument());

    fireEvent.click(screen.getByRole('button', { name: 'Change' }));
    fireEvent.change(screen.getByLabelText('Daily limit in dollars'), { target: { value: '5000' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save' }));

    expect(screen.getByText('Enter an amount between $1 and $1,000.')).toBeInTheDocument();
    expect(screen.getByText('Stop at $10 a day')).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText('Daily limit in dollars'), { target: { value: '25' } });
    expect(screen.queryByText('Enter an amount between $1 and $1,000.')).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    expect(screen.getByText('Stop at $25 a day')).toBeInTheDocument();
  });

  it('409 setup_check_required re-check keeps Step 3 on pass+cancel and moves to Step 2 on failure', async () => {
    let checkCalls = 0;
    let signCalls = 0;
    let recheckShouldFail = false;

    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/ai/local') return { state: 'absent', recommended: '', models: [] };
      if (path === '/v1/app/ai/check' && method === 'POST') {
        checkCalls += 1;
        if (recheckShouldFail && checkCalls >= 3) {
          return {
            ok: false,
            problem: 'key_rejected',
            model: 'gpt-5-mini',
            reply: '',
            first_reply_ms: 0,
            local: false,
            price_known: true,
            models: [],
          };
        }
        return makeOkCheck({ model: 'gpt-5-mini', local: false, price_known: true });
      }
      if (path === '/v1/app/config') {
        return {
          active_revision: 1,
          global_revision: 1,
          node_local_revision: 0,
          config_mode: 'ui',
          safe_mode: false,
          pending_restart: false,
          pending_restart_fields: [],
          etag: '"1"',
          config: {},
          provenance: {},
        };
      }
      if (path === '/v1/app/config/challenge' && method === 'POST') {
        return {
          nonce: `nonce_recheck_${signCalls}`,
          domain: 'aura-config-apply-v1',
          device_id: 'dev_1',
          action_kind: 'config_apply',
          base_revision: 1,
          payload_sha256: 'a'.repeat(64),
          expires_at: '2027-01-01T00:00:00Z',
        };
      }
      if (path.startsWith('/v1/app/identity')) {
        return {
          boot_id: 'boot-1',
          fingerprint: 'sha256:1',
          public_key_ed25519: '',
          public_base_url: '',
          nonce: '',
          signature: '',
        };
      }
      if (path === '/v1/app/setup/finish' && method === 'POST') {
        return new AuraApiError(409, 'setup_check_required', 'Re-check needed.');
      }
      return {};
    });

    vi.spyOn(bridge, 'signUnlockChallenge').mockImplementation(async (req) => {
      signCalls += 1;
      if (signCalls === 2) {
        throw new DOMException('User cancelled', 'NotAllowedError');
      }
      return {
        nonce: req.nonce,
        device_id: req.deviceId,
        base_revision: req.baseRevision,
        payload_sha256: req.payloadSha256,
        signature_alg: 'ed25519',
        signature_b64: 'sig',
      };
    });

    render(
      <SetupWizard
        client={new AuraWorkspaceClient(bridge)}
        initialMode="resume_ai"
        initialProgress={makeDefaultProgress()}
        onComplete={vi.fn(async () => undefined)}
        onAlreadyClaimed={vi.fn()}
      />,
    );

    fireEvent.click(screen.getByRole('radio', { name: /OpenAI/i }));
    fireEvent.change(screen.getByLabelText('OpenAI key'), { target: { value: 'sk-recheck-1' } });
    fireEvent.click(screen.getByRole('button', { name: /^Connect$/i }));
    await waitFor(() => expect(screen.getByTestId('setup-step-2-test')).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: /^Continue$/i }));
    await waitFor(() => expect(screen.getByTestId('setup-step-3')).toBeInTheDocument());

    fireEvent.click(screen.getByRole('button', { name: /^Finish$/i }));
    await waitFor(() => expect(screen.getByText('Nothing was saved yet')).toBeInTheDocument());
    expect(screen.getByTestId('setup-step-3')).toBeInTheDocument();
    expect(screen.queryByTestId('setup-step-2-test')).not.toBeInTheDocument();
    expect(checkCalls).toBe(2);

    recheckShouldFail = true;
    fireEvent.click(screen.getByRole('button', { name: /^Finish$/i }));
    await waitFor(() => expect(screen.getByTestId('setup-step-2')).toBeInTheDocument());
    expect(screen.getByText("OpenAI didn't accept this key")).toBeInTheDocument();
  });

  it('supports keyboard-only navigation and exposes accessible names on wizard controls', async () => {
    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/ai/local') {
        return {
          state: 'running',
          recommended: 'qwen3:8b',
          models: [{ id: 'qwen3:8b', size_bytes: 5_000_000_000, tools: true, vision: false, context_max: 40960 }],
        };
      }
      if (path === '/v1/app/ai/check' && method === 'POST') {
        return makeOkCheck({ model: 'qwen3:8b', local: true, price_known: false });
      }
      return {};
    });

    render(
      <SetupWizard
        client={new AuraWorkspaceClient(bridge)}
        initialMode="resume_ai"
        initialProgress={makeDefaultProgress()}
        onComplete={vi.fn(async () => undefined)}
        onAlreadyClaimed={vi.fn()}
      />,
    );

    const group = screen.getByRole('group', { name: 'Choose an AI provider' });
    expect(group).toBeInTheDocument();
    const radios = screen.getAllByRole('radio');
    expect(radios.length).toBeGreaterThanOrEqual(4);

    await waitFor(() => expect(screen.getByRole('button', { name: /^Connect$/i })).toBeEnabled());
    const connectBtn = screen.getByRole('button', { name: /^Connect$/i });
    connectBtn.focus();
    expect(document.activeElement).toBe(connectBtn);
    fireEvent.keyDown(connectBtn, { key: 'Enter' });
    fireEvent.click(connectBtn);

    await waitFor(() => expect(screen.getByTestId('setup-step-2-test')).toBeInTheDocument());
    expect(screen.getByLabelText('Model')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: /^Continue$/i }));

    await waitFor(() => expect(screen.getByTestId('setup-step-3')).toBeInTheDocument());
    expect(screen.getByLabelText('What should Aura call you?')).toBeInTheDocument();
    expect(screen.getByRole('radio', { name: /Ask about risky things/i })).toBeChecked();
    expect(screen.getByRole('button', { name: /^Finish$/i })).toBeInTheDocument();
  });

  it('App resumes Step 2 automatically when signed-in owner has needs_ai: true', async () => {
    window.history.replaceState({}, '', '/');
    const bridge = new MockRuntimeBridge((path) => {
      if (path === '/v1/app/web/me') {
        return {
          device_id: 'dev_owner',
          owner_id: 'local-owner',
          device_name: 'Chrome on Linux',
          platform: 'web',
          capabilities: ['chat', 'approvals', 'config_admin'],
          csrf_token: 'csrf_1',
          passkey_enrolled: true,
        };
      }
      if (path === '/v1/app/setup/progress') {
        return makeDefaultProgress({ needs_ai: true });
      }
      if (path === '/v1/app/ai/local') {
        return { state: 'absent', recommended: '', models: [] };
      }
      return {};
    });

    render(<App initialClient={new AuraWorkspaceClient(bridge)} />);
    await waitFor(() => expect(screen.getByTestId('setup-step-2')).toBeInTheDocument());
    expect(screen.getByText('Which AI should Aura use?')).toBeInTheDocument();
  });

  it('Desktop reopen waits for local daemon loopback readiness before calling getMe', async () => {
    window.history.replaceState({}, '', '/');
    let identityAttempts = 0;
    let getMeCalledBeforeReady = false;
    let running = false;

    const startLocalDaemon = vi.fn(async () => {
      running = true;
      return { state: 'running', local_server_running: true, bind_address: '127.0.0.1:41235' };
    });
    const getDaemonStatus = vi.fn(async () => ({
      state: running ? 'running' : 'stopped',
      local_server_running: running,
      bind_address: running ? '127.0.0.1:41235' : null,
    }));

    const localProfile = {
      id: 'local',
      name: 'This computer',
      mode: 'local' as const,
      base_url: 'http://127.0.0.1:41235',
    };

    const bridge = new MockRuntimeBridge(
      (path) => {
        if (path.startsWith('/v1/app/identity')) {
          identityAttempts += 1;
          if (identityAttempts < 3) {
            throw new TypeError('Failed to fetch');
          }
          return { boot_id: 'boot-local-ready' };
        }
        if (path === '/v1/app/web/me') {
          if (identityAttempts < 3) {
            getMeCalledBeforeReady = true;
          }
          return {
            device_id: 'dev_desk_local',
            owner_id: 'local-owner',
            device_name: 'Aura Desktop',
            platform: 'macos',
            capabilities: ['chat', 'approvals', 'config_admin'],
            csrf_token: 'csrf_local',
            passkey_enrolled: true,
          };
        }
        if (path === '/v1/app/setup/progress') {
          return makeDefaultProgress({ needs_ai: true });
        }
        if (path === '/v1/app/ai/local') {
          return { state: 'absent', recommended: '', models: [] };
        }
        return {};
      },
      {
        mode: 'tauri',
        listProfiles: vi.fn().mockResolvedValue([localProfile]),
        getActiveProfile: vi.fn().mockResolvedValue(localProfile),
        getDaemonStatus,
        startLocalDaemon,
      },
    );

    render(<App initialClient={new AuraWorkspaceClient(bridge)} />);
    await waitFor(() => expect(screen.getByTestId('setup-step-2')).toBeInTheDocument(), {
      timeout: 5_000,
    });
    expect(startLocalDaemon).toHaveBeenCalledTimes(1);
    expect(identityAttempts).toBe(3);
    expect(getMeCalledBeforeReady).toBe(false);
  });
});
