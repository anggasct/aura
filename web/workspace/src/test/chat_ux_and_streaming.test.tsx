import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { App } from '../App';
import { AuraWorkspaceClient } from '../api/client';
import { ChatWorkspace, formatHumanToolName, type ChatTimelineItem } from '../features/chat/ChatWorkspace';
import { MockRuntimeBridge } from './mockBridge';

async function loadTokensCss(): Promise<string> {
  const fsSpec = 'node:' + 'fs';
  const pathSpec = 'node:' + 'path';
  const fsMod = (await import(/* @vite-ignore */ fsSpec)) as {
    readFileSync: (p: string, enc: 'utf8') => string;
  };
  const pathMod = (await import(/* @vite-ignore */ pathSpec)) as {
    resolve: (...parts: string[]) => string;
    dirname: (p: string) => string;
  };
  const tokensPath = pathMod.resolve('src/styles/tokens.css');
  const raw = fsMod.readFileSync(tokensPath, 'utf8');
  const generated = fsMod.readFileSync(pathMod.resolve(pathMod.dirname(tokensPath), 'tokens.generated.css'), 'utf8');
  return raw.replace(/@import\s+['"]\.\/tokens\.generated\.css['"]\s*;/, generated);
}

function makeBaseChatProps(items: ChatTimelineItem[], overrides: Partial<Parameters<typeof ChatWorkspace>[0]> = {}) {
  return {
    sessionId: 'main/app/sess_ux_1',
    sessionTitle: 'Daily Chat',
    personaName: 'Aura',
    items,
    turnActive: false,
    deliveryMode: 'queue' as const,
    catalog: { commands: [], groups: [] },
    projects: [],
    activeProject: null,
    nodeTargets: [],
    onChangeProject: vi.fn(),
    onOpenNewProject: vi.fn(),
    onCheckNode: vi.fn(),
    approvals: [],
    clarifications: [],
    talkOpen: false,
    talkTranscripts: [],
    inboundAudioFrame: null,
    transport: null,
    onChangeDeliveryMode: vi.fn(async () => undefined),
    onUploadAttachment: vi.fn(async () => ({ primary_artifact_id: 'art_1', sha256: 'a'.repeat(64), kind: 'document' })),
    onSubmit: vi.fn(async () => undefined),
    onCancelTurn: vi.fn(async () => undefined),
    onResolveApproval: vi.fn(async () => undefined),
    onAnswerClarification: vi.fn(async () => undefined),
    onOpenRewind: vi.fn(),
    onToggleTalk: vi.fn(),
    onCloseTalk: vi.fn(),
    ...overrides,
  };
}

describe('Web Chat UX: Full-Width Scroll, Collapsed Tool Calls & Smooth Streaming', () => {
  it('enforces full-width .chat-scroll, forbids nested vertical scroll traps, and ensures every CSS var() in tokens.css is defined', async () => {
    const css = await loadTokensCss();
    expect(css.length).toBeGreaterThan(1000);

    const definedVars = new Set<string>();
    for (const match of css.matchAll(/(--[a-z0-9-]+)\s*:/gi)) {
      definedVars.add(match[1]);
    }
    const undefinedRefs: string[] = [];
    for (const match of css.matchAll(/var\(\s*(--[a-z0-9-]+)\s*\)/gi)) {
      if (!definedVars.has(match[1])) {
        undefinedRefs.push(match[1]);
      }
    }
    expect(undefinedRefs).toEqual([]);

    const chatScrollBlock = css.match(/\.chat-scroll\s*\{[^}]*\}/)?.[0] || '';
    expect(chatScrollBlock).toContain('width: 100%');
    expect(chatScrollBlock).toContain('overflow-y: auto');

    const chatStreamBlock = css.match(/\.chat-stream\s*\{[^}]*\}/)?.[0] || '';
    expect(chatStreamBlock).toContain('max-width: 788px');
    expect(chatStreamBlock).not.toContain('overflow-y: auto');

    const toolPayloadBlock = css.match(/\.tool-payload-pre\s*\{[^}]*\}/)?.[0] || '';
    expect(toolPayloadBlock).toContain('overflow-x: auto');
    expect(toolPayloadBlock).not.toContain('overflow-y: auto');
    expect(toolPayloadBlock).not.toContain('max-height');
  });

  it('groups and collapses tool calls by default, pairs parallel calls by id/FIFO, keeps turns separate, and supports bounded preview + full output toggle', () => {
    const longOutput = Array.from({ length: 24 }, (_, idx) => `result line ${idx + 1}`).join('\n');
    const items: ChatTimelineItem[] = [
      { id: 'u1', role: 'user', content: 'Find promo' },
      // Interleaved parallel tool calls in turn_1
      { id: 't1', role: 'tool', turnId: 'turn_1', toolCallId: 'c1', toolName: 'web_search', toolKind: 'call', content: '{\n  "query": "sport station"\n}' },
      { id: 't2', role: 'tool', turnId: 'turn_1', toolCallId: 'c2', toolName: 'web_fetch', toolKind: 'call', content: '{\n  "url": "https://example.com"\n}' },
      { id: 't3', role: 'tool', turnId: 'turn_1', toolCallId: 'c1', toolName: 'web_search', toolKind: 'response', content: longOutput },
      { id: 't4', role: 'tool', turnId: 'turn_1', toolCallId: 'c2', toolName: 'web_fetch', toolKind: 'response', content: 'Promo 30% off' },
      // Separate turn_2 tool item must not merge with turn_1
      { id: 't5', role: 'tool', turnId: 'turn_2', toolCallId: 'c3', toolName: 'read_file', toolKind: 'call', content: '{"path":"README.md"}' },
      { id: 'a1', role: 'assistant', content: 'Here are the latest promos.' },
    ];

    render(<ChatWorkspace {...makeBaseChatProps(items)} />);

    expect(screen.getByTestId('chat-scroll-container')).toBeInTheDocument();
    const toggles = screen.getAllByTestId('tool-activity-toggle');
    expect(toggles).toHaveLength(2);
    expect(toggles[0]).toHaveTextContent('Used 2 tools · Web search, Read webpage');
    expect(toggles[1]).toHaveTextContent('Used 1 tool · Read file');
    expect(screen.queryByText(/"query": "sport station"/)).not.toBeInTheDocument();
    expect(screen.queryByText(/result line 1/)).not.toBeInTheDocument();

    fireEvent.click(toggles[0]);
    expect(screen.getByTestId('tool-step-web_search')).toBeInTheDocument();
    expect(screen.getByTestId('tool-step-web_fetch')).toBeInTheDocument();

    fireEvent.click(screen.getByTestId('tool-step-web_search').querySelector('button')!);
    expect(screen.getByText(/"query": "sport station"/)).toBeInTheDocument();
    expect(screen.getByText(/result line 16/)).toBeInTheDocument();
    expect(screen.queryByText(/result line 24/)).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: /Show full \(24 lines\)/i }));
    expect(screen.getByText(/result line 24/)).toBeInTheDocument();
    expect(formatHumanToolName('mcp_github_list_issues')).toBe('List issues');
  });

  it('tracks WorkingActivityIndicator active tool only while in-flight and reverts when response arrives', () => {
    const runningItems: ChatTimelineItem[] = [
      { id: 'u1', role: 'user', content: 'Search web' },
      { id: 't1', role: 'tool', turnId: 'turn_1', toolCallId: 'c1', toolName: 'web_search', toolKind: 'call', content: '{"query":"aura"}' },
    ];
    const { rerender } = render(<ChatWorkspace {...makeBaseChatProps(runningItems, { turnActive: true })} />);
    expect(screen.getByRole('status')).toHaveTextContent('Using Web search...');

    const completedItems: ChatTimelineItem[] = [
      ...runningItems,
      { id: 't2', role: 'tool', turnId: 'turn_1', toolCallId: 'c1', toolName: 'web_search', toolKind: 'response', content: 'ok' },
    ];
    rerender(<ChatWorkspace {...makeBaseChatProps(completedItems, { turnActive: true })} />);
    expect(screen.getByRole('status')).toHaveTextContent('Working on your reply...');
  });

  it('shows Latest scroll-to-bottom button when scrolled up and hides it without flicker on click', () => {
    const items: ChatTimelineItem[] = [
      { id: 'u1', role: 'user', content: 'Hi' },
      { id: 'a1', role: 'assistant', content: 'Hello there' },
    ];
    render(<ChatWorkspace {...makeBaseChatProps(items)} />);
    const scrollEl = screen.getByTestId('chat-scroll-container');
    const scrollToSpy = vi.fn();
    Object.defineProperty(scrollEl, 'scrollHeight', { value: 1200, configurable: true });
    Object.defineProperty(scrollEl, 'clientHeight', { value: 400, configurable: true });
    Object.defineProperty(scrollEl, 'scrollTop', { value: 100, writable: true, configurable: true });
    scrollEl.scrollTo = scrollToSpy;

    fireEvent.scroll(scrollEl);
    const fab = screen.getByTestId('scroll-to-bottom-btn');
    expect(fab).toBeInTheDocument();

    fireEvent.click(fab);
    expect(scrollToSpy).toHaveBeenCalledWith({ top: 1200, behavior: 'smooth' });
    expect(screen.queryByTestId('scroll-to-bottom-btn')).not.toBeInTheDocument();

    // Mid-animation scroll event far from bottom must not re-show the FAB
    fireEvent.scroll(scrollEl);
    expect(screen.queryByTestId('scroll-to-bottom-btn')).not.toBeInTheDocument();
  });

  it('handles Copy button gracefully on both clipboard success and rejection, and shows plain-language Tune controls', async () => {
    const writeText = vi.fn().mockRejectedValueOnce(new Error('denied')).mockResolvedValueOnce(undefined);
    const origClipboard = navigator.clipboard;
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true });

    try {
      const items: ChatTimelineItem[] = [{ id: 'a1', role: 'assistant', content: 'Copyable answer' }];
      render(<ChatWorkspace {...makeBaseChatProps(items)} />);

      fireEvent.click(screen.getByTestId('copy-msg-a1'));
      await waitFor(() => expect(screen.getByTestId('copy-msg-a1')).toHaveTextContent(/Copy failed|Copied/));

      fireEvent.click(screen.getByTestId('copy-msg-a1'));
      await waitFor(() => expect(screen.getByTestId('copy-msg-a1')).toHaveTextContent('Copied'));

      fireEvent.click(screen.getByRole('button', { name: 'Tune' }));
      expect(screen.getByText(/Waits until the current reply finishes/i)).toBeInTheDocument();
      expect(screen.getByRole('button', { name: 'Checkpoints' })).toBeInTheDocument();
      expect(screen.queryByText(/\/rewind/)).not.toBeInTheDocument();
    } finally {
      Object.defineProperty(navigator, 'clipboard', { value: origClipboard, configurable: true });
    }
  });

  it('populates the composer when clicking an empty-state starter prompt', () => {
    render(<ChatWorkspace {...makeBaseChatProps([])} />);
    const starters = screen.getAllByTestId('chat-starter-btn');
    expect(starters.length).toBeGreaterThanOrEqual(3);

    fireEvent.click(starters[0]);
    expect((screen.getByLabelText('Message Aura') as HTMLTextAreaElement).value).toContain('summary');
  });

  it('coalesces rapid model.delta bursts via requestAnimationFrame, enforces 60fps cooldown, and isolates cross-session switches', async () => {
    window.history.replaceState({}, '', '/');
    const rafQueue: FrameRequestCallback[] = [];
    const origRaf = globalThis.requestAnimationFrame;
    const origCancelRaf = globalThis.cancelAnimationFrame;
    globalThis.requestAnimationFrame = ((cb: FrameRequestCallback) => {
      rafQueue.push(cb);
      return rafQueue.length;
    }) as typeof requestAnimationFrame;
    globalThis.cancelAnimationFrame = (() => undefined) as typeof cancelAnimationFrame;

    try {
      const sidA = 'main/app/sess_raf_a';
      const sidB = 'main/app/sess_raf_b';
      const bridge = new MockRuntimeBridge((path) => {
        if (path === '/v1/app/web/me') {
          return {
            device_id: 'dev_web_1',
            owner_id: 'owner_1',
            device_name: 'Operator Browser',
            platform: 'web',
            capabilities: ['chat', 'approvals', 'canvas', 'voice', 'config_admin'],
            csrf_token: 'csrf_tok',
          };
        }
        if (path === '/v1/app/personas') {
          return { default_agent_id: 'main', personas: [{ id: 'main', name: 'Aura', is_default: true }] };
        }
        if (path.startsWith('/v1/app/sessions') && !path.includes('/events')) {
          return {
            sessions: [
              {
                id: sidA,
                agent_id: 'main',
                origin: 'app',
                title: 'Session A',
                created_at: '2026-12-22T08:00:00Z',
                updated_at: '2026-12-22T08:01:00Z',
                delivery_mode: 'queue',
              },
              {
                id: sidB,
                agent_id: 'main',
                origin: 'app',
                title: 'Session B',
                created_at: '2026-12-22T08:00:00Z',
                updated_at: '2026-12-22T08:00:00Z',
                delivery_mode: 'queue',
              },
            ],
            has_more: false,
          };
        }
        if (path.includes('/events')) {
          return { session_id: path.includes(encodeURIComponent(sidB)) ? sidB : sidA, events: [], has_more_before: false, oldest_seq: 0, latest_seq: 0 };
        }
        if (path === '/v1/app/commands') return { commands: [], groups: [] };
        if (path === '/v1/app/approvals') return { approvals: [] };
        if (path === '/v1/app/clarifications') return { clarifications: [] };
        if (path === '/v1/app/canvas/panels') return { panels: [] };
        return {};
      });

      render(<App initialClient={new AuraWorkspaceClient(bridge)} />);
      await waitFor(() => expect(screen.getByTestId('chat-workspace')).toBeInTheDocument());
      await waitFor(() => expect(bridge.listeners).not.toBeNull());

      // Workbench starts collapsed on General chat
      expect(screen.queryByTestId('coding-workbench')).not.toBeInTheDocument();

      act(() => {
        bridge.emitFrame({ ws_seq: 1, hub_epoch: 'e1', stream: 'chat', type: 'model.delta', session_id: sidA, turn_id: 't1', payload: { text: 'Hello' } });
        bridge.emitFrame({ ws_seq: 2, hub_epoch: 'e1', stream: 'chat', type: 'model.delta', session_id: sidA, turn_id: 't1', payload: { text: ' ' } });
        bridge.emitFrame({ ws_seq: 3, hub_epoch: 'e1', stream: 'chat', type: 'model.delta', session_id: sidA, turn_id: 't1', payload: { text: 'world!' } });
      });

      expect(screen.getByText('Hello')).toBeInTheDocument();
      expect(rafQueue.length).toBe(1);

      act(() => {
        const cb = rafQueue.shift();
        cb?.(16);
      });
      expect(screen.getByText('Hello world!')).toBeInTheDocument();
      // Cooldown frame armed to prevent 2x/frame double-commits
      expect(rafQueue.length).toBe(1);

      // Buffer more deltas for Session A, then switch to Session B before rAF fires
      act(() => {
        bridge.emitFrame({ ws_seq: 4, hub_epoch: 'e1', stream: 'chat', type: 'model.delta', session_id: sidA, turn_id: 't1', payload: { text: ' LEAK_SHOULD_NOT_APPEAR' } });
      });
      fireEvent.click(screen.getByText('Session B'));
      act(() => {
        while (rafQueue.length > 0) {
          rafQueue.shift()?.(32);
        }
      });
      await waitFor(() => expect(screen.queryByText(/LEAK_SHOULD_NOT_APPEAR/)).not.toBeInTheDocument());
    } finally {
      globalThis.requestAnimationFrame = origRaf;
      globalThis.cancelAnimationFrame = origCancelRaf;
    }
  });
});
