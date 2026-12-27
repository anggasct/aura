import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { AuraApiError, AuraWorkspaceClient } from '../api/client';
import type { JsonSchemaNode } from '../api/types';
import { SchemaFormRenderer } from '../components/SchemaFormRenderer';
import { SetupWizard } from '../features/auth/SetupWizard';
import { INBOX_TABS } from '../features/inbox/InboxScreen';
import { OPERATIONS_TABS } from '../features/ops/OperationsHubScreen';
import {
  SETTINGS_DOMAIN_GROUPS,
  SETTINGS_DOMAINS,
} from '../features/settings/configDomains';
import { SettingsHub } from '../features/settings/SettingsHub';
import { MockRuntimeBridge } from './mockBridge';

interface SurfaceIAContract {
  version: number;
  top_destinations: Array<{ id: string; label: string }>;
  inbox_tabs: Array<{ id: string; label: string }>;
  operations_tabs: Array<{ id: string; label: string }>;
  live_agent_kinds?: Array<{ id: string; label: string }>;
  settings_groups: Array<{ id: string; label: string; scope: string }>;
  settings_domains: Array<{ id: string; group: string; label: string; config_sections: string[] }>;
  palettes: Array<{ id: string; label: string }>;
  theme_modes: string[];
}

async function loadGoldenSurfaceIA(): Promise<SurfaceIAContract> {
  const fsSpec = 'node:' + 'fs';
  const pathSpec = 'node:' + 'path';
  const fsMod = (await import(/* @vite-ignore */ fsSpec)) as {
    readFileSync: (p: string, enc: 'utf8') => string;
  };
  const pathMod = (await import(/* @vite-ignore */ pathSpec)) as {
    resolve: (...parts: string[]) => string;
  };
  const raw = fsMod.readFileSync(pathMod.resolve('../../testdata/golden/app-contracts.json'), 'utf8');
  const parsed = JSON.parse(raw) as { surface_ia: SurfaceIAContract };
  return parsed.surface_ia;
}

describe('Cross-Surface IA Parity Gate & End-User UX P0 (B1-B4, H3)', () => {
  it('matches testdata/golden/app-contracts.json surface_ia Settings groups, domains, labels, and config_sections 1:1', async () => {
    const ia = await loadGoldenSurfaceIA();
    expect(ia.version).toBe(2);

    const expectedGroupLabels = ia.settings_groups.map((g) => g.label);
    expect([...SETTINGS_DOMAIN_GROUPS]).toEqual(expectedGroupLabels);

    const groupIdToLabel = Object.fromEntries(ia.settings_groups.map((g) => [g.id, g.label]));
    const serverDomains = SETTINGS_DOMAINS.filter((d) => d.scope === 'server');
    expect(serverDomains.map((d) => d.id)).toEqual(ia.settings_domains.map((d) => d.id));

    for (const expected of ia.settings_domains) {
      const actual = serverDomains.find((d) => d.id === expected.id);
      expect(actual, `missing domain ${expected.id}`).toBeDefined();
      expect(actual?.label).toBe(expected.label);
      expect(actual?.group).toBe(groupIdToLabel[expected.group]);
      expect([...(actual?.configSections || [])].sort()).toEqual([...expected.config_sections].sort());
    }
  });

  it('renders items.enum as multi-select toggle chips instead of blind free-text input in SchemaFormRenderer (B3)', () => {
    const onChange = vi.fn();
    const schema: JsonSchemaNode = {
      type: 'array',
      'x-aura-label': 'Enabled Capabilities',
      'x-aura-widget': 'string_list',
      items: {
        type: 'string',
        enum: ['provider-search', 'public-web', 'workspace-read'],
      },
    };

    render(
      <SchemaFormRenderer
        schema={schema}
        value={['provider-search']}
        pointerPrefix="/capabilities/enabled"
        secrets={[]}
        onChange={onChange}
      />,
    );

    expect(screen.queryByPlaceholderText('Add item...')).not.toBeInTheDocument();
    expect(screen.getByTestId('enum-chip-/capabilities/enabled-provider-search')).toHaveAttribute('aria-pressed', 'true');
    const webChip = screen.getByTestId('enum-chip-/capabilities/enabled-public-web');
    expect(webChip).toHaveAttribute('aria-pressed', 'false');
    fireEvent.click(webChip);
    expect(onChange).toHaveBeenCalledWith(['provider-search', 'public-web']);
  });

  it('offers Host Capabilities Checklist and single-Passkey Save & Restart in SettingsHub (B2, H3)', async () => {
    const applyBodies: Array<Record<string, unknown>> = [];
    const bridge = new MockRuntimeBridge((path, method, body) => {
      if (path === '/v1/app/config' && method === 'GET') {
        return {
          active_revision: 6,
          global_revision: 6,
          node_local_revision: 0,
          config_mode: 'ui',
          safe_mode: false,
          pending_restart: false,
          pending_restart_fields: [],
          etag: '"rev-6"',
          config: {
            security: { approval_mode: 'auto_safe', sandbox_mode: 'enforce' },
            capabilities: { enabled: [] },
          },
          provenance: {},
          host_capabilities: [
            {
              id: 'provider-search',
              label: 'Web Search',
              description: 'Search the web with DuckDuckGo.',
              category: 'web',
              compiled: true,
              available: true,
              enabled: false,
              active: false,
              effectful: false,
            },
            {
              id: 'public-web',
              label: 'Web Reading',
              description: 'Read public web pages.',
              category: 'web',
              compiled: true,
              available: true,
              enabled: false,
              active: false,
              effectful: false,
            },
          ],
        };
      }
      if (path === '/v1/app/config/schema') return { type: 'object', properties: {} };
      if (path === '/v1/app/secrets') return { secrets: [] };
      if (path === '/v1/app/secrets/legacy') return { count: 0, items: [] };
      if (path === '/v1/app/config/revisions?limit=50') return { revisions: [] };
      if (path === '/v1/app/auth/webauthn/credentials') return { credentials: [] };
      if (path === '/v1/app/config/validate' && method === 'POST') {
        return {
          valid: true,
          tier_required: 2,
          biometric_required: true,
          biometric_reasons: ['capabilities.enabled'],
          restart_required: true,
          restart_fields: ['capabilities.enabled'],
          canonical_patch_sha256: 'c'.repeat(64),
          diff: [
            {
              path: 'capabilities.enabled',
              pointer: '/capabilities/enabled',
              before: [],
              after: ['provider-search'],
              tier: 2,
              biometric: 'always',
              reload: 'restart',
            },
          ],
        };
      }
      if (path === '/v1/app/config/challenge' && method === 'POST') {
        return {
          nonce: 'n'.repeat(32),
          domain: 'aura-config-apply-v1',
          device_id: 'dev_web_1',
          action_kind: 'config_apply',
          base_revision: 6,
          payload_sha256: 'c'.repeat(64),
          expires_at: '2026-12-22T15:00:00Z',
        };
      }
      if (path === '/v1/app/config/apply' && method === 'POST') {
        applyBodies.push((body || {}) as Record<string, unknown>);
        return {
          revision: 7,
          active_revision: 7,
          global_revision: 7,
          node_local_revision: 0,
          tier_applied: 2,
          restart_required: true,
          pending_restart: true,
          pending_restart_fields: ['capabilities.enabled'],
          biometric_verified: true,
          restarting: true,
        };
      }
      return {};
    });

    render(<SettingsHub client={new AuraWorkspaceClient(bridge)} initialSection="security_reviewer" deviceId="dev_web_1" />);

    await waitFor(() => expect(screen.getByTestId('host-capabilities-card')).toBeInTheDocument());
    expect(screen.getByTestId('enable-all-capabilities-btn')).toBeInTheDocument();
    fireEvent.click(screen.getByTestId('host-cap-toggle-provider-search'));
    fireEvent.click(screen.getByTestId('save-capabilities-btn'));

    await waitFor(() => expect(screen.getByTestId('trusted-passkey-modal')).toBeInTheDocument());
    expect(screen.getByRole('button', { name: 'Save Only' })).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Save & Restart' }));

    await waitFor(() => expect(applyBodies).toHaveLength(1));
    expect(applyBodies[0].restart_after_apply).toBe(true);
    expect(applyBodies[0].patch).toEqual({ capabilities: { enabled: ['provider-search'] } });
    await waitFor(() => expect(screen.getByText(/Aura is restarting/i)).toBeInTheDocument());
  });

  it('uses server-owned /v1/app/setup/finish without client-side model patches in SetupWizard', async () => {
    const finishRequests: Array<Record<string, unknown>> = [];
    window.history.replaceState({}, '', '/setup?token=tok_123');
    const bridge = new MockRuntimeBridge((path, method, body) => {
      if (path === '/v1/app/web/me') {
        return new AuraApiError(401, 'unauthorized', 'Not signed in');
      }
      if (path === '/v1/app/setup/status') {
        return { unclaimed: true, server_fingerprint: 'sha256:abc' };
      }
      if (path === '/v1/app/setup/claim' && method === 'POST') {
        return { device_id: 'dev_1', owner_id: 'local-owner', credential: 'cred_1' };
      }
      if (path === '/v1/app/web/session' && method === 'POST') {
        return {
          device_id: 'dev_1',
          owner_id: 'local-owner',
          device_name: 'Chrome on Linux',
          platform: 'web',
          capabilities: ['chat', 'config_admin'],
          csrf_token: 'csrf_1',
          expires_at: '2027-01-01T00:00:00Z',
        };
      }
      if (path === '/v1/app/setup/progress' && method === 'GET') {
        return {
          needs_ai: true,
          owner_name: '',
          time_zone: 'UTC',
          approval_mode: 'auto_safe',
          config_file: '',
          locked: [],
        };
      }
      if (path === '/v1/app/ai/local' && method === 'GET') {
        return {
          state: 'running',
          recommended: 'qwen3:8b',
          models: [{ id: 'qwen3:8b', size_bytes: 5_000_000_000, tools: true, vision: false, context_max: 40960 }],
        };
      }
      if (path === '/v1/app/ai/check' && method === 'POST') {
        return {
          ok: true,
          problem: '',
          provider_message: '',
          model: 'qwen3:8b',
          models: [{ id: 'qwen3:8b', recommended: true, price_known: false }],
          reply: 'Hello!',
          first_reply_ms: 400,
          tools_ok: true,
          price_known: false,
          context_tokens: 32768,
          local: true,
        };
      }
      if (path === '/v1/app/config' && method === 'GET') {
        return {
          active_revision: 0,
          global_revision: 0,
          node_local_revision: 0,
          config_mode: 'ui',
          safe_mode: false,
          pending_restart: false,
          pending_restart_fields: [],
          etag: '"rev-0"',
          config: {},
          provenance: {},
        };
      }
      if (path === '/v1/app/config/challenge' && method === 'POST') {
        return {
          nonce: 'setup_nonce_1',
          domain: 'aura-config-apply-v1',
          device_id: 'dev_1',
          action_kind: 'config_apply',
          base_revision: 0,
          payload_sha256: 'a'.repeat(64),
          expires_at: '2026-12-22T15:00:00Z',
        };
      }
      if (path === '/v1/app/setup/finish' && method === 'POST') {
        finishRequests.push((body || {}) as Record<string, unknown>);
        return {
          revision: 1,
          model: 'qwen3:8b',
          restarting: false,
        };
      }
      return {};
    });

    const onComplete = vi.fn(async () => undefined);
    render(<SetupWizard client={new AuraWorkspaceClient(bridge)} onComplete={onComplete} onAlreadyClaimed={vi.fn()} />);

    await waitFor(() => expect(screen.getByRole('button', { name: /Continue/i })).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: /Continue/i }));

    await waitFor(() => expect(screen.getByRole('button', { name: /^Connect$/i })).toBeEnabled());
    fireEvent.click(screen.getByRole('button', { name: /^Connect$/i }));

    await waitFor(() => expect(screen.getByText('It works')).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: /^Continue$/i }));

    await waitFor(() => expect(screen.getByRole('button', { name: /^Finish$/i })).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: /^Finish$/i }));

    await waitFor(() => expect(screen.getByText('Aura is ready')).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: /Start chatting/i }));
    await waitFor(() => expect(onComplete).toHaveBeenCalledTimes(1));

    expect(finishRequests).toHaveLength(1);
    expect(finishRequests[0].provider).toBe('ollama');
    expect(finishRequests[0].model).toBe('qwen3:8b');
    expect(bridge.calls.find((c) => c.path === '/v1/app/config/apply')).toBeUndefined();
  });

  it('matches canonical top destinations (Team), Inbox tabs, and 7 Operations tabs from app-contracts.json', async () => {
    const surfaceIa = await loadGoldenSurfaceIA();
    expect(surfaceIa.top_destinations).toContainEqual({ id: 'team', label: 'Team' });
    expect(surfaceIa.top_destinations.some((d) => d.id === 'live_agents')).toBe(false);
    expect(surfaceIa.live_agent_kinds).toBeUndefined();
    expect(INBOX_TABS.map((t) => ({ id: t.id, label: t.label }))).toEqual(surfaceIa.inbox_tabs);
    expect(OPERATIONS_TABS.map((t) => ({ id: t.id, label: t.label }))).toEqual(surfaceIa.operations_tabs);
  });
});
