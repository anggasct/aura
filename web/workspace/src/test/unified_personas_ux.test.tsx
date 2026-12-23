import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import type { ConfigDocumentResponse, PersonaSummary } from '../api/types';
import { PersonasScreen } from '../features/settings/PersonasScreen';
import {
  filterVisibleChatPersonas,
  mergeRuntimeAndConfigPersonas,
} from '../features/settings/personaUtils';

function makeDoc(definitions?: Array<Record<string, unknown>>): ConfigDocumentResponse {
  return {
    active_revision: 1,
    global_revision: 1,
    node_local_revision: 0,
    config_mode: 'ui',
    safe_mode: false,
    pending_restart: false,
    pending_restart_fields: [],
    etag: '"rev-1"',
    config: definitions ? { agents: { definitions } } : {},
    provenance: {},
  };
}

const RUNTIME_BUILTINS: PersonaSummary[] = [
  {
    id: 'main',
    name: 'Aura',
    description: 'Default personal assistant',
    is_default: true,
    is_builtin: true,
    is_customized: false,
    enabled: true,
    show_in_chat: true,
    model_route: 'default',
    audience: 'owner',
    budget_tokens: 16000,
  },
  {
    id: 'engineer',
    name: 'Engineer',
    description: 'Code implementation specialist',
    is_default: false,
    is_builtin: true,
    is_customized: false,
    enabled: true,
    show_in_chat: false,
    model_route: 'default',
    audience: 'owner',
    budget_tokens: 32000,
    tools: ['read_file', 'write_file'],
  },
  {
    id: 'researcher',
    name: 'Researcher',
    description: 'Research and synthesis specialist',
    is_default: false,
    is_builtin: true,
    is_customized: false,
    enabled: true,
    show_in_chat: false,
    model_route: 'default',
    audience: 'owner',
    budget_tokens: 24000,
  },
];

describe('Unified Personas UX', () => {
  it('filters chat switcher personas by enabled and show_in_chat while keeping default, active, and existing-session personas', () => {
    const personas: PersonaSummary[] = [
      ...RUNTIME_BUILTINS,
      {
        id: 'writer',
        name: 'Writer',
        is_default: false,
        is_builtin: false,
        enabled: true,
        show_in_chat: true,
      },
      {
        id: 'paused',
        name: 'Paused',
        is_default: false,
        is_builtin: false,
        enabled: false,
        show_in_chat: true,
      },
    ];

    expect(filterVisibleChatPersonas(personas).map((p) => p.id)).toEqual(['main', 'writer']);
    expect(filterVisibleChatPersonas(personas, 'engineer').map((p) => p.id)).toEqual([
      'main',
      'engineer',
      'writer',
    ]);
    expect(filterVisibleChatPersonas(personas, undefined, new Set(['researcher', 'paused'])).map((p) => p.id)).toEqual([
      'main',
      'researcher',
      'writer',
    ]);
  });

  it('falls back to canonical main persona id when both runtime personas and config definitions are empty', () => {
    const merged = mergeRuntimeAndConfigPersonas([], []);
    expect(merged).toHaveLength(1);
    expect(merged[0].id).toBe('main');
    expect(merged[0].name).toBe('Aura');
    expect(merged[0].is_default).toBe(true);
  });

  it('merges built-ins in Settings, edits a single built-in without duplicating siblings, locks main switches, and supports reset', async () => {
    const patches: Array<Record<string, unknown>> = [];
    const onApplyPatch = vi.fn(async (patch: Record<string, unknown>) => {
      patches.push(patch);
      return true;
    });

    const { rerender } = render(
      <PersonasScreen doc={makeDoc()} personas={RUNTIME_BUILTINS} onApplyPatch={onApplyPatch} />,
    );

    expect(screen.getByTestId('persona-tab-main')).toBeInTheDocument();
    expect(screen.getByTestId('persona-tab-engineer')).toBeInTheDocument();
    expect(screen.getByTestId('persona-tab-researcher')).toBeInTheDocument();
    expect(screen.getByTestId('persona-enabled-switch')).toBeDisabled();
    expect(screen.getByTestId('persona-show-in-chat-switch')).toBeDisabled();

    fireEvent.click(screen.getByTestId('persona-tab-engineer'));
    expect(screen.getByTestId('persona-enabled-switch')).toHaveAttribute('aria-checked', 'true');
    expect(screen.getByTestId('persona-show-in-chat-switch')).toHaveAttribute('aria-checked', 'false');

    fireEvent.click(screen.getByTestId('persona-show-in-chat-switch'));
    fireEvent.change(screen.getByLabelText('Display Name'), { target: { value: 'Staff Engineer' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save Persona' }));

    await waitFor(() => expect(patches).toHaveLength(1));
    const savedDefs = (patches[0].agents as { definitions: Array<Record<string, unknown>> }).definitions;
    expect(savedDefs).toHaveLength(1);
    expect(savedDefs[0]).toMatchObject({
      id: 'engineer',
      name: 'Staff Engineer',
      show_in_chat: true,
    });
    expect(savedDefs[0].tools).toBeUndefined();
    expect(savedDefs[0].instructions).toBeUndefined();
    expect(savedDefs[0].model_route).toBeUndefined();

    const customizedBuiltins = RUNTIME_BUILTINS.map((p) =>
      p.id === 'engineer' ? { ...p, name: 'Staff Engineer', is_customized: true, show_in_chat: true } : p,
    );
    rerender(
      <PersonasScreen
        doc={makeDoc(savedDefs)}
        personas={customizedBuiltins}
        onApplyPatch={onApplyPatch}
      />,
    );

    fireEvent.click(screen.getByTestId('reset-persona-btn'));
    await waitFor(() => expect(patches).toHaveLength(2));
    expect((patches[1].agents as { definitions: Array<Record<string, unknown>> }).definitions).toEqual([]);
  });

  it('creates a custom persona from a starter template and deletes custom personas with inline confirmation', async () => {
    const patches: Array<Record<string, unknown>> = [];
    const onApplyPatch = vi.fn(async (patch: Record<string, unknown>) => {
      patches.push(patch);
      return true;
    });

    const { rerender } = render(
      <PersonasScreen doc={makeDoc()} personas={RUNTIME_BUILTINS} onApplyPatch={onApplyPatch} />,
    );

    fireEvent.click(screen.getByTestId('new-persona-btn'));
    fireEvent.click(screen.getByTestId('persona-template-writer'));
    fireEvent.click(screen.getByTestId('create-persona-submit'));

    await waitFor(() => expect(patches).toHaveLength(1));
    const createdDefs = (patches[0].agents as { definitions: Array<Record<string, unknown>> }).definitions;
    expect(createdDefs).toHaveLength(1);
    expect(createdDefs[0]).toMatchObject({
      id: 'writer',
      name: 'Writer & Editor',
      enabled: true,
      show_in_chat: true,
    });
    expect(createdDefs[0].model_route).toBeUndefined();

    const withWriter: PersonaSummary[] = [
      ...RUNTIME_BUILTINS,
      {
        id: 'writer',
        name: 'Writer & Editor',
        is_default: false,
        is_builtin: false,
        enabled: true,
        show_in_chat: true,
      },
    ];
    rerender(
      <PersonasScreen doc={makeDoc(createdDefs)} personas={withWriter} onApplyPatch={onApplyPatch} />,
    );

    fireEvent.click(screen.getByTestId('persona-tab-writer'));
    fireEvent.click(screen.getByTestId('delete-persona-btn'));
    expect(screen.getByTestId('confirm-delete-persona-bar')).toBeInTheDocument();
    fireEvent.click(screen.getByTestId('confirm-delete-persona-btn'));

    await waitFor(() => expect(patches).toHaveLength(2));
    expect((patches[1].agents as { definitions: Array<Record<string, unknown>> }).definitions).toEqual([]);
  });

  it('rejects leading-digit IDs and empty Blank template submissions before patching', async () => {
    const onApplyPatch = vi.fn(async () => true);
    render(<PersonasScreen doc={makeDoc()} personas={RUNTIME_BUILTINS} onApplyPatch={onApplyPatch} />);

    fireEvent.click(screen.getByTestId('new-persona-btn'));
    fireEvent.click(screen.getByTestId('persona-template-blank'));
    fireEvent.change(screen.getByLabelText('Persona ID'), { target: { value: '1helper' } });
    fireEvent.click(screen.getByTestId('create-persona-submit'));
    expect(screen.getByRole('alert')).toHaveTextContent(/lowercase letter/i);
    expect(onApplyPatch).not.toHaveBeenCalled();

    fireEvent.change(screen.getByLabelText('Persona ID'), { target: { value: 'helper' } });
    fireEvent.click(screen.getByTestId('create-persona-submit'));
    expect(screen.getByRole('alert')).toHaveTextContent(/short description and instructions/i);
    expect(onApplyPatch).not.toHaveBeenCalled();
  });
});
