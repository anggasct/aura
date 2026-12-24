import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { PasskeyModal } from '../components/PasskeyModal';
import { SplitPaneHandle } from '../components/SplitPaneHandle';
import { ChatWorkspace } from '../features/chat/ChatWorkspace';
import { CANONICAL_REASONING_EFFORTS, Composer } from '../features/chat/Composer';
import { ChannelsScreen } from '../features/settings/ChannelsScreen';
import { CodingWorkbench } from '../features/workbench/CodingWorkbench';
import type { AuraWorkspaceClient } from '../api/client';
import type { ConfigDocumentResponse, ProjectView } from '../api/types';

async function loadGoldenEffortLabels(): Promise<string[]> {
  const fsSpec = 'node:' + 'fs';
  const pathSpec = 'node:' + 'path';
  const fsMod = (await import(/* @vite-ignore */ fsSpec)) as {
    readFileSync: (p: string, enc: 'utf8') => string;
  };
  const pathMod = (await import(/* @vite-ignore */ pathSpec)) as {
    resolve: (...parts: string[]) => string;
  };
  const proc = (globalThis as { process?: { cwd: () => string } }).process;
  const raw = fsMod.readFileSync(pathMod.resolve(proc ? proc.cwd() : '.', '../../testdata/golden/app-contracts.json'), 'utf8');
  const parsed = JSON.parse(raw) as {
    surface_ia: { reasoning_efforts: Array<{ label: string }> };
  };
  return parsed.surface_ia.reasoning_efforts.map((e) => e.label);
}

afterEach(() => {
  cleanup();
});

describe('Wave 2 Craft, Resizable Split Panes, Markdown Preview/Raw & End-User Parity', () => {
  it('supports keyboard, double-click reset, and pointer drag resizing in SplitPaneHandle', () => {
    const onChange = vi.fn();
    const onCommit = vi.fn();
    render(
      <SplitPaneHandle
        side="left"
        label="Resize navigation sidebar"
        value={256}
        min={200}
        max={420}
        defaultValue={256}
        testId="left-resizer"
        onChange={onChange}
        onCommit={onCommit}
      />,
    );

    const handle = screen.getByTestId('left-resizer');
    expect(handle).toHaveAttribute('role', 'separator');
    expect(handle).toHaveAttribute('aria-valuenow', '256');

    fireEvent.keyDown(handle, { key: 'ArrowRight' });
    expect(onChange).toHaveBeenLastCalledWith(272);
    expect(onCommit).toHaveBeenLastCalledWith(272);

    fireEvent.keyDown(handle, { key: 'Home' });
    expect(onChange).toHaveBeenLastCalledWith(200);

    fireEvent.keyDown(handle, { key: 'End' });
    expect(onChange).toHaveBeenLastCalledWith(420);

    fireEvent.doubleClick(handle);
    expect(onChange).toHaveBeenLastCalledWith(256);

    fireEvent(handle, new MouseEvent('pointerdown', { bubbles: true, button: 0, clientX: 256 }));
    fireEvent(handle, new MouseEvent('pointermove', { bubbles: true, clientX: 310 }));
    expect(onChange).toHaveBeenLastCalledWith(310);
    fireEvent(handle, new MouseEvent('pointerup', { bubbles: true, clientX: 310 }));
    expect(onCommit).toHaveBeenLastCalledWith(310);
  });

  it('defaults Markdown files to Preview mode in CodingWorkbench and toggles to Raw cleanly', async () => {
    const project: ProjectView = {
      id: 'proj_docs',
      slug: 'docs',
      name: 'Docs Project',
      instructions: '',
      color: 'cobalt',
      icon: 'book',
      online: true,
      manifest_drift: false,
      session_count: 1,
      host_kind: 'station',
      folders: [
        {
          id: 'f1',
          alias: 'docs',
          location: 'station',
          read_only: false,
          is_primary: true,
          sort_order: 0,
          sandbox_posture: 'linux_landlock',
          online: true,
          manifest_drift: false,
          created_at: '2026-12-22T00:00:00Z',
          updated_at: '2026-12-22T00:00:00Z',
        },
      ],
      archived: false,
      pinned: false,
      created_at: '2026-12-22T00:00:00Z',
      updated_at: '2026-12-22T00:00:00Z',
    };

    const client = {
      getWorkspaceTree: vi.fn().mockResolvedValue({
        path: '',
        entries: [
          { name: 'README.md', path: 'README.md', is_dir: false, size_bytes: 42 },
          { name: 'main.go', path: 'main.go', is_dir: false, size_bytes: 20 },
        ],
      }),
      getWorkspaceFile: vi.fn().mockImplementation(async (path: string) => {
        if (path === 'README.md') {
          return {
            path: 'README.md',
            content: '# Welcome to Aura\n\n**Private** assistant.',
            binary: false,
            truncated: false,
            size_bytes: 42,
          };
        }
        return {
          path: 'main.go',
          content: 'package main\n',
          binary: false,
          truncated: false,
          size_bytes: 20,
        };
      }),
      getWorkspaceDiff: vi.fn(),
      listWorkspaceCheckpoints: vi.fn(),
      previewOperation: vi.fn(),
    } as unknown as AuraWorkspaceClient;

    render(
      <CodingWorkbench
        client={client}
        sessionId="sess_1"
        activeProject={project}
        toolLogs={[]}
        onConfirmRewind={vi.fn()}
      />,
    );

    await waitFor(() => expect(screen.getByText('README.md')).toBeInTheDocument());
    fireEvent.click(screen.getByText('README.md'));

    await waitFor(() => expect(screen.getByTestId('workbench-markdown-preview')).toBeInTheDocument(), { timeout: 4000 });
    expect(screen.getByTestId('workbench-md-mode-toggle')).toBeInTheDocument();
    expect(screen.getByTestId('workbench-markdown-preview')).toHaveTextContent('Welcome to Aura');

    fireEvent.click(screen.getByRole('button', { name: 'Raw' }));
    await waitFor(() => expect(screen.getByTestId('workbench-raw-viewer')).toHaveTextContent('# Welcome to Aura'), { timeout: 4000 });

    fireEvent.click(screen.getByText('main.go'));
    await waitFor(() => expect(screen.getByTestId('workbench-raw-viewer')).toHaveTextContent('package main'), { timeout: 4000 });
    expect(screen.queryByTestId('workbench-md-mode-toggle')).not.toBeInTheDocument();
  });

  it('exposes canonical Tune 6-level Reasoning Efforts matching app-contracts.json, Use default reset, and SkillPicker', async () => {
    const expectedLabels = await loadGoldenEffortLabels();
    expect(CANONICAL_REASONING_EFFORTS.map((e) => e.label)).toEqual(expectedLabels);

    const onChangeDeliveryMode = vi.fn().mockResolvedValue(undefined);
    const onSubmit = vi.fn().mockResolvedValue(undefined);

    render(
      <Composer
        sessionId="sess_1"
        turnActive={false}
        deliveryMode="steer"
        deliveryModeOverride="steer"
        catalog={{ commands: [], groups: [] }}
        availableSkills={[
          { name: 'code-review', description: 'Review PR diffs carefully' },
          { name: 'daily-brief', description: 'Summarize morning updates' },
        ]}
        projects={[]}
        activeProject={null}
        nodeTargets={[]}
        onChangeProject={vi.fn()}
        onOpenNewProject={vi.fn()}
        onCheckNode={vi.fn()}
        onChangeDeliveryMode={onChangeDeliveryMode}
        onUploadAttachment={vi.fn()}
        onSubmit={onSubmit}
        onCancelTurn={vi.fn()}
        onOpenRewind={vi.fn()}
        onToggleTalk={vi.fn()}
      />,
    );

    fireEvent.click(screen.getByRole('button', { name: 'Tune' }));
    expect(screen.getByTestId('tune-popover')).toBeInTheDocument();
    const effortGroup = screen.getByRole('group', { name: 'Reasoning Effort' });
    for (const label of expectedLabels) {
      expect(within(effortGroup).getByRole('button', { name: label })).toBeInTheDocument();
    }

    fireEvent.click(within(effortGroup).getByRole('button', { name: 'Max' }));
    fireEvent.click(screen.getByTestId('tune-delivery-use-default'));
    expect(onChangeDeliveryMode).toHaveBeenCalledWith('default');

    fireEvent.change(screen.getByLabelText('Search installed skills'), { target: { value: 'review' } });
    fireEvent.click(screen.getByRole('option', { name: /code-review/i }));

    fireEvent.change(screen.getByLabelText('Message Aura'), { target: { value: 'Check this PR' } });
    fireEvent.click(screen.getByRole('button', { name: 'Send message' }));

    await waitFor(() =>
      expect(onSubmit).toHaveBeenCalledWith(
        expect.objectContaining({
          effortHint: 'max',
          skill: 'code-review',
        }),
      ),
    );
  });

  it('renders missing-capability CTA card, Retry action, cross-channel Continue in App, and plain External content notice', () => {
    const onRetry = vi.fn();
    const onOpenCaps = vi.fn();
    const onContinue = vi.fn();

    render(
      <ChatWorkspace
        sessionId="sess_1"
        sessionTitle="Web Research"
        personaName="Aura"
        items={[
          { id: 'u1', role: 'user', content: 'Search latest news' },
          {
            id: 'a0',
            role: 'assistant',
            content: 'In Aura documentation, workspace-read is used to read files.',
          },
          {
            id: 'a1',
            role: 'assistant',
            content: 'Unable to run web_search (requires provider-search).',
          },
        ]}
        turnActive={false}
        deliveryMode="queue"
        catalog={{ commands: [], groups: [] }}
        projects={[]}
        activeProject={null}
        nodeTargets={[]}
        onChangeProject={vi.fn()}
        onOpenNewProject={vi.fn()}
        onCheckNode={vi.fn()}
        approvals={[]}
        clarifications={[]}
        talkOpen={false}
        talkTranscripts={[]}
        inboundAudioFrame={null}
        transport={null}
        onChangeDeliveryMode={vi.fn()}
        onUploadAttachment={vi.fn()}
        onSubmit={vi.fn()}
        onRetryLastTurn={onRetry}
        onOpenCapabilitiesSettings={onOpenCaps}
        isCrossChannelReadOnly
        onContinueInApp={onContinue}
        isTainted
        onCancelTurn={vi.fn()}
        onResolveApproval={vi.fn()}
        onAnswerClarification={vi.fn()}
        onOpenRewind={vi.fn()}
        onToggleTalk={vi.fn()}
        onCloseTalk={vi.fn()}
      />,
    );

    expect(screen.getByTestId('cross-channel-readonly-banner')).toBeInTheDocument();
    expect(screen.getByTestId('cross-channel-composer-lock')).toBeInTheDocument();
    expect(screen.queryByLabelText('Message Aura')).not.toBeInTheDocument();
    fireEvent.click(screen.getAllByRole('button', { name: 'Continue in App' })[0]);
    expect(onContinue).toHaveBeenCalledTimes(1);

    expect(screen.getByTestId('external-content-notice')).toHaveTextContent(/External content/i);
    const capabilityCtas = screen.getAllByTestId('missing-capability-cta');
    expect(capabilityCtas).toHaveLength(1);
    expect(capabilityCtas[0]).toHaveTextContent(/Web Search/i);
    expect(capabilityCtas[0]).not.toHaveTextContent(/provider-search/i);
    fireEvent.click(screen.getByRole('button', { name: 'Open Capabilities Settings' }));
    expect(onOpenCaps).toHaveBeenCalledTimes(1);

    fireEvent.click(screen.getByTestId('retry-msg-a1'));
    expect(onRetry).toHaveBeenCalledTimes(1);
  });

  it('supports inline secret creation and persona dropdown picker in ChannelsScreen, and tucks jargon in PasskeyModal', async () => {
    const onPutSecret = vi.fn().mockResolvedValue(undefined);
    const onApplyPatch = vi.fn().mockResolvedValue(true);
    const doc: ConfigDocumentResponse = {
      active_revision: 2,
      global_revision: 2,
      node_local_revision: 0,
      config_mode: 'station',
      safe_mode: false,
      etag: '"rev-2"',
      config: { channels: {} },
      provenance: {},
      pending_restart: false,
      pending_restart_fields: [],
    };

    render(
      <>
        <ChannelsScreen
          doc={doc}
          secrets={[]}
          personas={[
            { id: 'main', name: 'Aura', is_default: true },
            { id: 'coder', name: 'Code Reviewer', is_default: false },
          ]}
          onApplyPatch={onApplyPatch}
          onPutSecret={onPutSecret}
          onTestConnection={vi.fn()}
        />
        <PasskeyModal
          open
          title="Save Capabilities"
          description="Confirm enabling web search."
          diffs={[
            {
              path: 'capabilities.enabled',
              pointer: '/capabilities/enabled',
              before: [],
              after: ['provider-search'],
              tier: 2,
              biometric: 'always',
              reload: 'restart',
            },
          ]}
          onConfirm={vi.fn().mockResolvedValue(undefined)}
          onCancel={vi.fn()}
        />
      </>,
    );

    fireEvent.click(screen.getByTestId('discord-ref-new-secret-toggle'));
    fireEvent.change(screen.getByLabelText('Bot Token secret name'), { target: { value: 'discord_main_bot' } });
    fireEvent.change(screen.getByLabelText('Bot Token secret value'), { target: { value: 'secret-token-123' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save to Vault' }));
    await waitFor(() => expect(onPutSecret).toHaveBeenCalledWith('discord_main_bot', 'secret-token-123'));

    expect(screen.getByRole('option', { name: 'Code Reviewer' })).toBeInTheDocument();
    expect(screen.getByTestId('trusted-passkey-modal')).toHaveTextContent('Confirm Change');
    expect(screen.getByTestId('passkey-technical-details')).toHaveTextContent('Technical details');
  });
});
