import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { AuraWorkspaceClient } from '../api/client';
import type { PersonaSummary, PluginsCatalogResponse } from '../api/types';
import { PluginsHubScreen } from '../features/plugins/PluginsHubScreen';

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

const SAMPLE_PERSONAS: PersonaSummary[] = [
  {
    id: 'main',
    name: 'Aura',
    is_default: true,
    is_builtin: true,
    enabled: true,
    show_in_chat: true,
    audience: 'owner',
    tools: ['read_file', 'web_search'],
  },
];

function sampleCatalog(): PluginsCatalogResponse {
  return {
    google_oauth_configured: false,
    registry_status: {
      enabled: true,
      reachable: false,
      error_hint: 'Curated registry is currently unreachable; showing built-in catalog entries.',
    },
    installed: {
      plugins: [
        {
          id: 'gmail',
          name: 'Gmail',
          version: '0.1.0',
          description: 'Search, read, draft, and send Gmail messages.',
          state: 'quarantined',
          enabled: false,
          pending_approval: true,
          digest: 'abcdef1234567890',
          auth_kind: 'oauth2',
          auth_status: 'needs_credentials',
          required_secrets: [
            {
              name: 'client_id',
              label: 'Google OAuth Client ID',
              ref: 'env://AURA_GMAIL_CLIENT_ID',
              vault_name: 'aura_google_client_id',
              configured: false,
              secret: false,
            },
            {
              name: 'client_secret',
              label: 'Google OAuth Client Secret',
              ref: 'env://AURA_GMAIL_CLIENT_SECRET',
              vault_name: 'aura_google_client_secret',
              configured: false,
              secret: true,
            },
          ],
          egress: ['gmail.googleapis.com', 'oauth2.googleapis.com'],
          tools: [
            { id: 'plugin_gmail_search', name: 'search', label: 'Search', description: 'Search mailbox', tier: 'read' },
            { id: 'plugin_gmail_send', name: 'send', label: 'Send', description: 'Send email', tier: 'effect' },
          ],
          enabled_personas: [],
        },
        {
          id: 'github',
          name: 'GitHub',
          version: '0.1.0',
          description: 'Inspect PRs, issues, and CI.',
          state: 'active',
          enabled: true,
          pending_approval: false,
          digest: '1234567890abcdef',
          auth_kind: 'static_secret',
          auth_status: 'needs_credentials',
          required_secrets: [
            {
              name: 'token',
              label: 'GitHub Personal Access Token',
              ref: 'env://AURA_GITHUB_TOKEN',
              vault_name: 'aura_github_token',
              configured: false,
              secret: true,
            },
          ],
          egress: ['api.github.com'],
          tools: [
            { id: 'plugin_github_list_prs', name: 'list_prs', label: 'List PRs', description: 'List PRs', tier: 'read' },
          ],
          enabled_personas: ['main'],
        },
      ],
      mcp_servers: [
        {
          name: 'playwright',
          entry: 'mcp_playwright',
          transport: 'stdio',
          target_summary: 'npx -y @playwright/mcp@latest',
          trust_state: 'trusted',
          trusted: true,
          pinned_tool_count: 3,
          tools: ['navigate', 'click', 'snapshot'],
          enabled_personas: ['main'],
        },
      ],
      skills: [
        {
          id: 'skill-code-review',
          name: 'Code Review',
          description: 'Structured code review checklist',
          origin: 'local',
          state: 'active',
          enabled: true,
        },
      ],
    },
    discover: [
      {
        id: 'gmail',
        kind: 'connector',
        category: 'google_workspace',
        category_label: 'Google Workspace',
        name: 'Gmail',
        description: 'Search, read, draft, and send emails.',
        icon_key: 'mail',
        auth_kind: 'oauth2',
        install_source: 'registry',
        registry_ref: 'gmail',
        installed: true,
        required_secrets: [],
        egress: ['gmail.googleapis.com'],
        tools_preview: ['Search', 'Read', 'Send'],
      },
      {
        id: 'context7',
        kind: 'mcp_preset',
        category: 'curated_mcp',
        category_label: 'Curated MCP Presets',
        name: 'Context7',
        description: 'Pull up-to-date library documentation.',
        icon_key: 'book',
        auth_kind: 'none',
        install_source: 'mcp_preset',
        installed: false,
        mcp_preset: {
          name: 'context7',
          transport: 'stdio',
          command: '/usr/local/bin/npx',
          args: ['-y', '@upstash/context7-mcp'],
          requires_local_runtime: true,
        },
        required_secrets: [],
        egress: [],
        tools_preview: ['Resolve Library ID', 'Get Library Docs'],
      },
      {
        id: 'supabase',
        kind: 'mcp_preset',
        category: 'curated_mcp',
        category_label: 'Curated MCP Presets',
        name: 'Supabase',
        description: 'Run SQL and inspect Supabase projects.',
        icon_key: 'database',
        auth_kind: 'static_secret',
        install_source: 'mcp_preset',
        installed: false,
        mcp_preset: {
          name: 'supabase',
          transport: 'stdio',
          command: '/usr/local/bin/npx',
          args: ['-y', '@supabase/mcp-server-supabase@latest'],
          requires_local_runtime: true,
          env_placeholders: [
            {
              key: 'SUPABASE_ACCESS_TOKEN',
              label: 'Supabase Access Token',
              vault_name: 'aura_mcp_supabase_token',
              placeholder: 'sbp_...',
              required: true,
            },
          ],
        },
        required_secrets: [],
        egress: [],
        tools_preview: ['List Tables', 'Execute SQL'],
      },
      {
        id: 'code-audit',
        kind: 'skill',
        category: 'skills',
        category_label: 'Skills',
        name: 'Code Audit',
        description: 'Audits diffs for security regressions.',
        icon_key: 'sparkles',
        auth_kind: 'none',
        install_source: 'registry',
        registry_ref: 'code-audit',
        installed: false,
        required_secrets: [],
        egress: [],
        tools_preview: [],
      },
    ],
  };
}

function makeMockClient(catalog = sampleCatalog()) {
  const applyPatch = vi.fn().mockResolvedValue({ applied: true });
  const putSecret = vi.fn().mockResolvedValue({ name: 'aura_github_token' });
  const executeUnlockedOperation = vi.fn().mockResolvedValue({ data: { id: 'gmail', state: 'active' } });
  const executeOperation = vi.fn().mockResolvedValue({ data: {} });
  const challengeAppConnect = vi.fn().mockResolvedValue({
    nonce: 'op-n1',
    device_id: 'dev-1',
    expires_at: '2026-12-26T13:00:00Z',
  });
  const connectApp = vi.fn().mockResolvedValue({
    app: { id: 'google-drive', kind: 'builtin', name: 'Google Drive', state: 'connected' },
    state: { app_id: 'google-drive', state: 'connected', granted_scopes: [] },
  });
  const startPluginOAuth = vi.fn().mockResolvedValue({
    status: 'ready',
    authorize_url: 'https://accounts.google.com/o/oauth2/v2/auth?state=st-1',
    state: 'st-1',
    redirect_uri: 'http://127.0.0.1:53682/callback',
    mode: 'paste',
  });
  const completePluginOAuth = vi.fn().mockResolvedValue({ plugin_id: 'gmail', connected: true, reloaded: true });

  const client = {
    bridge: {
      signUnlockChallenge: vi.fn().mockResolvedValue({ nonce: 'n1', sig_format: 'ed25519', signature: 'sig' }),
    },
    getPluginsCatalog: vi.fn().mockResolvedValue(catalog),
    getConfig: vi.fn().mockResolvedValue({
      active_revision: 7,
      config: { mcp: { servers: [] }, agents: { definitions: [] } },
      provenance: {},
    }),
    validatePatch: vi.fn().mockResolvedValue({
      valid: true,
      biometric_required: false,
      canonical_patch_sha256: 'abc',
      diff: [],
    }),
    issueChallenge: vi.fn().mockResolvedValue({
      nonce: 'n1',
      device_id: 'dev-1',
      base_revision: 7,
      payload_sha256: 'abc',
    }),
    challengeAppConnect,
    connectApp,
    applyPatch,
    putSecret,
    executeOperation,
    executeUnlockedOperation,
    startPluginOAuth,
    completePluginOAuth,
  } as unknown as AuraWorkspaceClient;

  return {
    client,
    applyPatch,
    putSecret,
    challengeAppConnect,
    connectApp,
    executeOperation,
    executeUnlockedOperation,
    startPluginOAuth,
    completePluginOAuth,
  };
}

describe('PluginsHubScreen', () => {
  it('renders Your Plugins, categorized Discover shelves, search, and filters', async () => {
    const { client } = makeMockClient();
    render(<PluginsHubScreen client={client} personas={SAMPLE_PERSONAS} deviceId="dev-1" />);

    await waitFor(() => expect(screen.getByTestId('your-plugins-section')).toBeTruthy());
    expect(screen.getByTestId('installed-plugin-row-gmail')).toBeTruthy();
    expect(screen.getByTestId('installed-mcp-row-playwright')).toBeTruthy();
    expect(screen.getByTestId('installed-skill-row-skill-code-review')).toBeTruthy();
    expect(screen.getByTestId('discover-shelf-google_workspace')).toBeTruthy();
    expect(screen.getByTestId('discover-shelf-curated_mcp')).toBeTruthy();
    expect(screen.getByTestId('plugins-registry-offline-hint')).toBeTruthy();

    fireEvent.click(screen.getByTestId('plugins-filter-mcp'));
    expect(screen.queryByTestId('installed-plugin-row-gmail')).toBeNull();
    expect(screen.getByTestId('installed-mcp-row-playwright')).toBeTruthy();
    expect(screen.getByTestId('discover-card-context7')).toBeTruthy();

    fireEvent.click(screen.getByTestId('plugins-filter-all'));
    fireEvent.change(screen.getByTestId('plugins-search-input'), { target: { value: 'context7' } });
    expect(screen.getByTestId('discover-card-context7')).toBeTruthy();
    expect(screen.queryByTestId('discover-card-gmail')).toBeNull();
  });

  it('approves quarantined plugin and enables it for Aura by default in Details drawer', async () => {
    const { client, executeUnlockedOperation, applyPatch } = makeMockClient();
    render(<PluginsHubScreen client={client} personas={SAMPLE_PERSONAS} deviceId="dev-1" />);

    await waitFor(() => expect(screen.getByTestId('installed-plugin-approve-gmail')).toBeTruthy());
    fireEvent.click(screen.getByTestId('installed-plugin-approve-gmail'));

    expect(screen.getByTestId('plugin-review-approve-card')).toBeTruthy();
    const checkbox = screen.getByTestId('approve-enable-for-aura-checkbox') as HTMLInputElement;
    expect(checkbox.checked).toBe(true);

    fireEvent.click(screen.getByTestId('drawer-approve-plugin-btn'));
    await waitFor(() =>
      expect(executeUnlockedOperation).toHaveBeenCalledWith(
        'plugin.approve',
        { id: 'gmail', digest: 'abcdef1234567890' },
        { deviceId: 'dev-1' },
      ),
    );
    await waitFor(() => expect(applyPatch).toHaveBeenCalledTimes(1));
    const patchArg = applyPatch.mock.calls[0][0].patch as {
      agents: { definitions: Array<{ id: string; plugins: string[] }> };
    };
    expect(patchArg.agents.definitions[0]).toEqual({ id: 'main', plugins: ['gmail'] });
  });

  it('connects static_secret plugin by storing Vault secret and triggering plugin.reload', async () => {
    const { client, putSecret, executeOperation } = makeMockClient();
    render(<PluginsHubScreen client={client} personas={SAMPLE_PERSONAS} deviceId="dev-1" />);

    await waitFor(() => expect(screen.getByTestId('installed-plugin-connect-github')).toBeTruthy());
    fireEvent.click(screen.getByTestId('installed-plugin-connect-github'));

    fireEvent.change(screen.getByTestId('plugin-secret-input-aura_github_token'), {
      target: { value: 'ghp_test_token_123' },
    });
    fireEvent.click(screen.getByTestId('plugin-connect-save-secrets-btn'));

    await waitFor(() =>
      expect(putSecret).toHaveBeenCalledWith(
        expect.objectContaining({
          name: 'aura_github_token',
          value: 'ghp_test_token_123',
          meshScope: 'global',
        }),
      ),
    );
    expect(executeOperation).toHaveBeenCalledWith('plugin.reload', { input: {} });
  });

  it('adds curated MCP preset with Enable for Aura enabled by default', async () => {
    const { client, applyPatch } = makeMockClient();
    render(<PluginsHubScreen client={client} personas={SAMPLE_PERSONAS} deviceId="dev-1" />);

    await waitFor(() => expect(screen.getByTestId('discover-add-context7')).toBeTruthy());
    fireEvent.click(screen.getByTestId('discover-add-context7'));

    expect(screen.getByTestId('add-mcp-modal')).toBeTruthy();
    expect((screen.getByTestId('mcp-name-input') as HTMLInputElement).value).toBe('context7');
    fireEvent.click(screen.getByTestId('add-mcp-submit-btn'));

    await waitFor(() => expect(applyPatch).toHaveBeenCalledTimes(1));
    const patchArg = applyPatch.mock.calls[0][0].patch as {
      mcp: { servers: Array<{ name: string; transport: string; command: string; args: string[] }> };
      agents: { definitions: Array<{ id: string; tools: string[] }> };
    };
    expect(patchArg.mcp.servers).toEqual([
      {
        name: 'context7',
        transport: 'stdio',
        command: '/usr/local/bin/npx',
        args: ['-y', '@upstash/context7-mcp'],
      },
    ]);
    expect(patchArg.agents.definitions[0].tools).toContain('mcp_context7');
  });

  it('wires stdio MCP Vault secret into environment and installs Discover skills via skills.install', async () => {
    const { client, putSecret, applyPatch, executeOperation } = makeMockClient();
    render(<PluginsHubScreen client={client} personas={SAMPLE_PERSONAS} deviceId="dev-1" />);

    await waitFor(() => expect(screen.getByTestId('discover-add-supabase')).toBeTruthy());
    fireEvent.click(screen.getByTestId('discover-add-supabase'));
    fireEvent.change(screen.getByTestId('mcp-secret-input-aura_mcp_supabase_token'), {
      target: { value: 'sbp_live_123' },
    });
    fireEvent.click(screen.getByTestId('add-mcp-submit-btn'));

    await waitFor(() => expect(putSecret).toHaveBeenCalledWith(expect.objectContaining({ name: 'aura_mcp_supabase_token' })));
    await waitFor(() => expect(applyPatch).toHaveBeenCalledTimes(1));
    const patchArg = applyPatch.mock.calls[0][0].patch as {
      mcp: { servers: Array<{ name: string; environment?: Record<string, string> }> };
    };
    expect(patchArg.mcp.servers[0].environment).toEqual({
      SUPABASE_ACCESS_TOKEN: 'vault://aura_mcp_supabase_token',
    });

    fireEvent.click(screen.getByTestId('discover-add-code-audit'));
    await waitFor(() =>
      expect(executeOperation).toHaveBeenCalledWith('skills.install', { input: { ref: 'code-audit' } }),
    );
  });

  it('transitions OAuth Connect modal from missing credentials directly to browser sign-in step', async () => {
    const cat = sampleCatalog();
    cat.installed.plugins[0].state = 'active';
    cat.installed.plugins[0].enabled = true;
    cat.installed.plugins[0].pending_approval = false;
    const openSpy = vi.spyOn(window, 'open').mockReturnValue(null);
    const { client, startPluginOAuth } = makeMockClient(cat);
    render(<PluginsHubScreen client={client} personas={SAMPLE_PERSONAS} deviceId="dev-1" />);

    await waitFor(() => expect(screen.getByTestId('installed-plugin-connect-gmail')).toBeTruthy());
    fireEvent.click(screen.getByTestId('installed-plugin-connect-gmail'));

    fireEvent.change(screen.getByTestId('plugin-secret-input-aura_google_client_id'), {
      target: { value: '123456-test.apps.googleusercontent.com' },
    });
    fireEvent.change(screen.getByTestId('plugin-secret-input-aura_google_client_secret'), {
      target: { value: 'GOCSPX-test-secret-12345' },
    });
    fireEvent.click(screen.getByTestId('plugin-connect-save-secrets-btn'));

    await waitFor(() => expect(startPluginOAuth).toHaveBeenCalledWith('gmail'));
    await waitFor(() => expect(screen.getByTestId('plugin-oauth-open-link')).toBeTruthy());
    expect(screen.getByTestId('plugin-oauth-paste-input')).toBeTruthy();
    expect(openSpy).toHaveBeenCalled();
  });

  it('shows 4-step Google guided setup, validates Client ID syntax, and renders availability and override badges', async () => {
    const cat = sampleCatalog();
    cat.installed.plugins[1].manual_override = true;
    cat.installed.plugins[0].state = 'active';
    cat.installed.plugins[0].enabled = true;
    cat.installed.plugins[0].pending_approval = false;
    cat.installed.plugins[0].grant_status = 'partial';
    cat.discover.push({
      id: 'google-calendar',
      kind: 'connector',
      category: 'google_workspace',
      category_label: 'Google Workspace',
      name: 'Google Calendar',
      description: 'Read and create calendar events.',
      icon_key: 'calendar',
      auth_kind: 'oauth2',
      install_source: 'builtin',
      installed: false,
      built_in: true,
      available: false,
      unavailable_reason: 'needs_linux',
      required_secrets: [],
      egress: ['www.googleapis.com'],
      tools_preview: ['List Events'],
    });
    cat.discover[1].requires_managed_node = true;
    cat.discover[1].helper_runtime_mb = 35;

    const { client, putSecret } = makeMockClient(cat);
    render(<PluginsHubScreen client={client} personas={SAMPLE_PERSONAS} deviceId="dev-1" />);

    await waitFor(() => expect(screen.getByTestId('installed-plugin-override-github')).toBeTruthy());
    expect(screen.getByText('Your own version')).toBeTruthy();
    expect(screen.getByText('Rights not all given')).toBeTruthy();
    expect(screen.getByTestId('discover-unavailable-google-calendar').textContent).toBe('Needs Linux');
    expect(screen.getByTestId('discover-helper-runtime-context7').textContent).toContain('Helper runtime needed (35 MB)');

    fireEvent.click(screen.getByTestId('discover-show-how-google-calendar'));
    const howText = screen.getByTestId('discover-how-panel-google-calendar').textContent || '';
    expect(howText).not.toMatch(/Landlock|browser-linux|x86_64|ARM64/);

    fireEvent.click(screen.getByTestId('google-oauth-setup-btn'));
    expect(screen.getByTestId('google-guided-setup')).toBeTruthy();
    fireEvent.click(screen.getByTestId('google-setup-step-3'));
    expect(screen.getByTestId('google-copy-redirect-btn')).toBeTruthy();
    fireEvent.click(screen.getByTestId('google-setup-step-4'));
    expect(screen.getByText(/In production/)).toBeTruthy();

    fireEvent.change(screen.getByTestId('plugin-secret-input-aura_google_client_id'), {
      target: { value: 'not-a-google-id' },
    });
    fireEvent.change(screen.getByTestId('plugin-secret-input-aura_google_client_secret'), {
      target: { value: 'GOCSPX-valid-secret-999' },
    });
    fireEvent.click(screen.getByTestId('plugin-connect-save-secrets-btn'));
    await waitFor(() => expect(screen.getByTestId('plugin-connect-error')).toBeTruthy());
    expect(putSecret).not.toHaveBeenCalled();
  });

  it('adds built-in official apps offline via /v1/app/apps/connect and supports switching back with Use Aura version', async () => {
    const cat = sampleCatalog();
    cat.registry_status = { enabled: false, reachable: false };
    cat.installed.plugins[1].manual_override = true;
    cat.discover.push(
      {
        id: 'google-drive',
        kind: 'connector',
        category: 'google_workspace',
        category_label: 'Google Workspace',
        name: 'Google Drive',
        description: 'Search and read Google Drive files.',
        icon_key: 'folder',
        auth_kind: 'oauth2',
        install_source: 'builtin',
        installed: false,
        built_in: true,
        available: true,
        required_secrets: [],
        egress: ['www.googleapis.com'],
        tools_preview: ['Search', 'Read'],
      },
      {
        id: 'playwright',
        kind: 'mcp_preset',
        category: 'curated_mcp',
        category_label: 'Curated MCP Presets',
        name: 'Playwright',
        description: 'Automate a headless browser.',
        icon_key: 'globe',
        auth_kind: 'none',
        install_source: 'mcp_preset',
        installed: false,
        available: false,
        unavailable_reason: 'needs_browser_capability',
        required_secrets: [],
        egress: [],
        tools_preview: ['Navigate'],
      },
    );

    const { client, connectApp, challengeAppConnect, executeOperation } = makeMockClient(cat);
    render(<PluginsHubScreen client={client} personas={SAMPLE_PERSONAS} deviceId="dev-1" />);

    await waitFor(() => expect(screen.getByTestId('discover-add-google-drive')).toBeTruthy());
    fireEvent.click(screen.getByTestId('discover-add-google-drive'));

    await waitFor(() => expect(connectApp).toHaveBeenCalledTimes(1));
    expect(challengeAppConnect).toHaveBeenCalledWith(expect.any(String));
    expect(connectApp).toHaveBeenCalledWith(
      expect.objectContaining({
        app_id: 'google-drive',
        kind: 'builtin',
        enable_personas: ['main'],
        unlock_proof: expect.objectContaining({ nonce: 'n1' }),
      }),
    );
    expect(executeOperation).not.toHaveBeenCalledWith('plugin.install', expect.anything());

    fireEvent.click(screen.getByTestId('installed-plugin-use-builtin-github'));
    await waitFor(() => expect(connectApp).toHaveBeenCalledTimes(2));
    expect(connectApp).toHaveBeenLastCalledWith(
      expect.objectContaining({
        app_id: 'github',
        kind: 'builtin',
        use_builtin: true,
        unlock_proof: expect.objectContaining({ nonce: 'n1' }),
      }),
    );

    fireEvent.click(screen.getByTestId('discover-show-how-playwright'));
    const pwHowText = screen.getByTestId('discover-how-panel-playwright').textContent || '';
    expect(pwHowText).toContain('Settings → Capabilities');
    expect(pwHowText).not.toContain('browser-linux');
  });
});
