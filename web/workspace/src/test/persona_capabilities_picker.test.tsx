import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import type { ConfigDocumentResponse, PersonaCapabilitiesCatalog, PersonaSummary } from '../api/types';
import { PersonasScreen } from '../features/settings/PersonasScreen';

function makeDoc(defs: Array<Record<string, unknown>> = []): ConfigDocumentResponse {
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
      agents: {
        definitions: defs,
      },
    },
    provenance: {},
  };
}

const SAMPLE_CATALOG: PersonaCapabilitiesCatalog = {
  tools: [
    {
      name: 'web_search',
      label: 'Web Search',
      description: 'Search the web for current information.',
      category: 'web',
      category_label: 'Web & Research',
      risk: 'read',
      opt_in: false,
      owner_only: false,
      required_capabilities: ['provider-search'],
      missing_capabilities: [],
      available: true,
      allow_trusted: true,
      allow_public: true,
    },
    {
      name: 'web_fetch',
      label: 'Web Page Reading',
      description: 'Fetch and read public web pages.',
      category: 'web',
      category_label: 'Web & Research',
      risk: 'read',
      opt_in: false,
      owner_only: false,
      required_capabilities: ['public-web'],
      missing_capabilities: [],
      available: true,
      allow_trusted: true,
      allow_public: true,
    },
    {
      name: 'read_file',
      label: 'Read Project Files',
      description: 'Read files inside attached project folders.',
      category: 'files',
      category_label: 'Project Files',
      risk: 'read',
      opt_in: false,
      owner_only: false,
      required_capabilities: ['workspace-read'],
      missing_capabilities: ['workspace-read'],
      available: false,
      allow_trusted: true,
      allow_public: false,
    },
    {
      name: 'exec',
      label: 'Sandboxed Shell Commands',
      description: 'Run bounded shell commands inside the Linux OS sandbox.',
      category: 'execution',
      category_label: 'Shell & Code Runner',
      risk: 'effect',
      opt_in: false,
      owner_only: false,
      required_capabilities: ['exec-linux'],
      missing_capabilities: ['exec-linux'],
      available: false,
      allow_trusted: true,
      allow_public: false,
    },
    {
      name: 'aura_operation_search',
      label: 'Aura Operations Discovery',
      description: 'Discover and run built-in Aura operations.',
      category: 'operations',
      category_label: 'Aura Operations',
      risk: 'read',
      opt_in: true,
      owner_only: true,
      required_capabilities: [],
      missing_capabilities: [],
      available: true,
      allow_trusted: false,
      allow_public: false,
    },
  ],
  plugins: [
    {
      id: 'gmail',
      name: 'Gmail',
      description: 'Read and send Gmail messages.',
      state: 'active',
      enabled: true,
      tools: ['plugin_gmail_search'],
    },
  ],
  mcp_servers: [
    {
      name: 'context7',
      entry: 'mcp_context7',
      transport: 'streamable_http',
      trusted: true,
      tools: ['mcp_context7_query'],
    },
  ],
  knowledge_collections: [
    {
      id: 'notes',
      name: 'notes',
      trusted: true,
    },
  ],
};

const RUNTIME_PERSONAS: PersonaSummary[] = [
  {
    id: 'main',
    name: 'Aura',
    is_default: true,
    is_builtin: true,
    enabled: true,
    show_in_chat: true,
    tools_inherited: true,
    audience: 'owner',
    tools: ['web_search', 'web_fetch', 'read_file', 'exec', 'aura_operation_search'],
    plugins: [],
    knowledge: [],
  },
];

describe('PersonasScreen visual Capabilities & Tools Picker', () => {
  it('replaces manual tool textbox with live grouped picker on Create & Edit and emits valid patches', async () => {
    const patches: Array<Record<string, unknown>> = [];
    const onApplyPatch = vi.fn(async (patch: Record<string, unknown>) => {
      patches.push(patch);
      return true;
    });

    render(
      <PersonasScreen
        doc={makeDoc()}
        personas={RUNTIME_PERSONAS}
        loadCapabilitiesCatalog={async () => SAMPLE_CATALOG}
        onApplyPatch={onApplyPatch}
      />,
    );

    await waitFor(() => {
      expect(screen.getByTestId('edit-persona-cap-tool-web_search')).toBeInTheDocument();
    });

    expect(screen.queryByPlaceholderText(/Leave blank to inherit defaults/i)).not.toBeInTheDocument();
    expect(screen.getByTestId('edit-persona-cap-preset-all')).toHaveAttribute('aria-pressed', 'true');
    expect(screen.getByTestId('edit-persona-cap-tool-read_file')).toHaveTextContent('Off on host');

    fireEvent.click(screen.getByTestId('edit-persona-cap-plugin-gmail'));
    fireEvent.click(screen.getByTestId('edit-persona-cap-kb-notes'));
    fireEvent.click(screen.getByRole('button', { name: 'Save Persona' }));

    await waitFor(() => expect(patches.length).toBe(1));
    const savedDefs = ((patches[0].agents as { definitions: Array<Record<string, unknown>> }).definitions);
    expect(savedDefs[0]).toMatchObject({
      id: 'main',
      plugins: ['gmail'],
      knowledge: ['notes'],
    });
    expect(savedDefs[0].tools).toBeUndefined();

    fireEvent.click(screen.getByTestId('new-persona-btn'));
    fireEvent.click(screen.getByTestId('persona-template-research_analyst'));
    expect(screen.getByTestId('new-persona-cap-preset-research')).toHaveAttribute('aria-pressed', 'true');
    fireEvent.click(screen.getByTestId('new-persona-cap-plugin-gmail'));
    fireEvent.click(screen.getByTestId('new-persona-cap-mcp-context7'));
    fireEvent.click(screen.getByTestId('create-persona-submit'));

    await waitFor(() => expect(patches.length).toBe(2));
    const createdDefs = ((patches[1].agents as { definitions: Array<Record<string, unknown>> }).definitions);
    const created = createdDefs[createdDefs.length - 1];
    expect(created).toMatchObject({
      id: 'research-analyst',
      plugins: ['gmail'],
    });
    expect(created.tools).toEqual(expect.arrayContaining(['web_search', 'web_fetch', 'read_file', 'mcp_context7']));
  });

  it('enforces audience guardrails for public personas', async () => {
    const patches: Array<Record<string, unknown>> = [];
    render(
      <PersonasScreen
        doc={makeDoc()}
        personas={RUNTIME_PERSONAS}
        loadCapabilitiesCatalog={async () => SAMPLE_CATALOG}
        onApplyPatch={async (patch) => {
          patches.push(patch);
          return true;
        }}
      />,
    );

    await waitFor(() => {
      expect(screen.getByTestId('edit-persona-cap-tool-web_search')).toBeInTheDocument();
    });

    fireEvent.change(screen.getByLabelText(/Audience/i), { target: { value: 'public' } });

    expect(screen.getByTestId('edit-persona-cap-tool-aura_operation_search')).toBeDisabled();
    expect(screen.getByTestId('edit-persona-cap-tool-exec')).toBeDisabled();
    expect(screen.getByTestId('edit-persona-cap-tool-web_search')).not.toBeDisabled();
    expect(screen.getByText(/Plugins cannot be attached to public personas/i)).toBeInTheDocument();
    expect(screen.getByText(/MCP servers cannot be attached to public personas/i)).toBeInTheDocument();

    fireEvent.click(screen.getByTestId('edit-persona-cap-tool-web_search'));
    fireEvent.click(screen.getByRole('button', { name: 'Save Persona' }));

    await waitFor(() => expect(patches.length).toBe(1));
    const savedDefs = ((patches[0].agents as { definitions: Array<Record<string, unknown>> }).definitions);
    expect(savedDefs[0]).toMatchObject({
      id: 'main',
      audience: 'public',
      public_tools: ['web_search'],
    });
    expect(savedDefs[0].tools).not.toContain('aura_operation_search');
  });

  it('keeps built-in specialist Reviewer scoped to its curated tools without escalating privileges on toggle', async () => {
    const patches: Array<Record<string, unknown>> = [];
    const personasWithReviewer: PersonaSummary[] = [
      ...RUNTIME_PERSONAS,
      {
        id: 'reviewer',
        name: 'Reviewer',
        is_default: false,
        is_builtin: true,
        enabled: true,
        show_in_chat: false,
        tools_inherited: true,
        audience: 'owner',
        tools: ['read_file'],
      },
    ];

    render(
      <PersonasScreen
        doc={makeDoc()}
        personas={personasWithReviewer}
        loadCapabilitiesCatalog={async () => SAMPLE_CATALOG}
        onApplyPatch={async (patch) => {
          patches.push(patch);
          return true;
        }}
      />,
    );

    await waitFor(() => {
      expect(screen.getByTestId('persona-tab-reviewer')).toBeInTheDocument();
    });
    fireEvent.click(screen.getByTestId('persona-tab-reviewer'));

    expect(screen.queryByTestId('edit-persona-cap-all-banner')).not.toBeInTheDocument();
    expect(screen.getByTestId('edit-persona-cap-builtin-specialist-banner')).toBeInTheDocument();
    expect(screen.getByTestId('edit-persona-cap-tool-read_file')).toHaveAttribute('aria-pressed', 'true');
    expect(screen.getByTestId('edit-persona-cap-tool-exec')).toHaveAttribute('aria-pressed', 'false');

    fireEvent.click(screen.getByTestId('edit-persona-cap-tool-web_search'));
    fireEvent.click(screen.getByRole('button', { name: 'Save Persona' }));

    await waitFor(() => expect(patches.length).toBe(1));
    const savedDefs = ((patches[0].agents as { definitions: Array<Record<string, unknown>> }).definitions);
    const reviewer = savedDefs.find((d) => d.id === 'reviewer');
    expect(reviewer?.tools).toEqual(['read_file', 'web_search']);
  });

  it('syncs tools ceiling, plugin entries, and strips aura_* when saving a trusted persona with MCP and plugins', async () => {
    const patches: Array<Record<string, unknown>> = [];
    render(
      <PersonasScreen
        doc={makeDoc()}
        personas={RUNTIME_PERSONAS}
        loadCapabilitiesCatalog={async () => SAMPLE_CATALOG}
        onApplyPatch={async (patch) => {
          patches.push(patch);
          return true;
        }}
      />,
    );

    await waitFor(() => {
      expect(screen.getByTestId('edit-persona-cap-tool-web_search')).toBeInTheDocument();
    });

    fireEvent.change(screen.getByLabelText(/Audience/i), { target: { value: 'trusted' } });
    fireEvent.click(screen.getByTestId('edit-persona-cap-tool-web_search'));
    fireEvent.click(screen.getByTestId('edit-persona-cap-mcp-context7'));
    fireEvent.click(screen.getByTestId('edit-persona-cap-plugin-gmail'));
    fireEvent.click(screen.getByRole('button', { name: 'Save Persona' }));

    await waitFor(() => expect(patches.length).toBe(1));
    const savedDefs = ((patches[0].agents as { definitions: Array<Record<string, unknown>> }).definitions);
    expect(savedDefs[0]).toMatchObject({
      id: 'main',
      audience: 'trusted',
      plugins: ['gmail'],
    });
    expect(savedDefs[0].principal_tools).toEqual(expect.arrayContaining(['web_search', 'mcp_context7', 'plugin_gmail']));
    expect(savedDefs[0].tools).toEqual(expect.arrayContaining(['web_search', 'mcp_context7']));
    expect(savedDefs[0].tools).not.toContain('aura_operation_search');
  });
});
