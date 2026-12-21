import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { App } from '../App';
import { AuraWorkspaceClient } from '../api/client';
import type { HubFrame } from '../api/types';
import { TalkDrawer, type TalkSpeakTextEvent, type TalkStartedEvent, type TalkTranscriptEntry } from '../components/TalkDrawer';
import type { RealtimeTransport } from '../platform/ws';
import { MockRuntimeBridge } from './mockBridge';

function stubAudioGlobals(getUserMediaImpl?: () => Promise<{ getTracks: () => Array<{ stop: ReturnType<typeof vi.fn> }> }>) {
  const fakeTrack = { stop: vi.fn() };
  const getUserMedia = vi.fn(
    getUserMediaImpl || (async () => ({ getTracks: () => [fakeTrack] })),
  );
  Object.defineProperty(navigator, 'mediaDevices', {
    configurable: true,
    value: { getUserMedia },
  });
  class FakeAudioContext {
    currentTime = 0;
    destination = {};
    createMediaStreamSource() {
      return { connect: vi.fn() };
    }
    close = vi.fn(async () => undefined);
  }
  vi.stubGlobal('AudioContext', FakeAudioContext);
  return { getUserMedia, fakeTrack };
}

function createTransportStub() {
  const sentFrames: Array<Omit<HubFrame, 'ws_seq' | 'hub_epoch'>> = [];
  const sentBinary: Uint8Array[] = [];
  const transport: RealtimeTransport = {
    sendFrame: (frame) => sentFrames.push(frame),
    sendBinary: (data) => sentBinary.push(data),
    close: vi.fn(),
    getResumeState: () => ({ hubEpoch: 'ep-1', lastWSSeq: 1 }),
  };
  return { transport, sentFrames, sentBinary };
}

function createWorkspaceRoutes(sessionId: string) {
  return (path: string, method: string) => {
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
    if (path.startsWith('/v1/app/sessions') && method === 'GET' && !path.includes('/events')) {
      return {
        sessions: [
          {
            id: sessionId,
            agent_id: 'main',
            origin: 'app',
            title: 'Voice Session',
            created_at: '2026-12-21T08:00:00Z',
            updated_at: '2026-12-21T08:00:00Z',
            delivery_mode: 'queue',
          },
        ],
        has_more: false,
      };
    }
    if (path.includes('/events')) {
      return { session_id: sessionId, events: [], has_more_before: false, oldest_seq: 0, latest_seq: 0 };
    }
    if (path.startsWith('/v1/app/projects')) return { projects: [], general_session_count: 1 };
    if (path === '/v1/app/commands') return { commands: [], groups: [] };
    if (path === '/v1/app/approvals') return { approvals: [] };
    if (path === '/v1/app/clarifications') return { clarifications: [] };
    if (path === '/v1/app/canvas/panels') return { panels: [] };
    if (path === '/v1/app/node/targets') return { targets: [] };
    if (path.startsWith('/v1/app/workspace/tree')) return { root_label: 'aura', path: '', entries: [], truncated: false };
    return {};
  };
}

describe('Talk Mode Handshake, Fallback & Browser Speech Lifecycle', () => {
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it('gates start on WS connected state and starts mic capture only after talk.started with effective_stt=server', async () => {
    const { getUserMedia } = stubAudioGlobals();
    const { transport, sentFrames, sentBinary } = createTransportStub();

    const { rerender } = render(
      <TalkDrawer
        open
        sessionId="main/app/abcdefghijklmnop2345672345"
        projectId="proj_1"
        wsStatus="connecting"
        transport={transport}
        transcripts={[]}
        inboundAudioFrame={null}
        onClose={vi.fn()}
      />,
    );

    const startBtn = screen.getByRole('button', { name: /Start Talk Session/i });
    expect(startBtn).toBeDisabled();
    fireEvent.click(startBtn);
    expect(sentFrames).toHaveLength(0);
    expect(getUserMedia).not.toHaveBeenCalled();

    rerender(
      <TalkDrawer
        open
        sessionId="main/app/abcdefghijklmnop2345672345"
        projectId="proj_1"
        wsStatus="connected"
        transport={transport}
        transcripts={[]}
        inboundAudioFrame={null}
        onClose={vi.fn()}
      />,
    );

    const enabledBtn = screen.getByRole('button', { name: /Start Talk Session/i });
    expect(enabledBtn).not.toBeDisabled();
    fireEvent.click(enabledBtn);
    fireEvent.click(screen.getByRole('button', { name: /Starting Talk/i }));

    expect(sentFrames.filter((f) => f.type === 'talk.start')).toHaveLength(1);
    expect(sentFrames[0].payload).toMatchObject({
      session_id: 'main/app/abcdefghijklmnop2345672345',
      project_id: 'proj_1',
    });
    expect(getUserMedia).not.toHaveBeenCalled();
    expect(sentBinary).toHaveLength(0);

    const startedEvent: TalkStartedEvent = {
      id: 'st-1',
      talkId: 'talk_srv_1',
      sessionId: 'main/app/abcdefghijklmnop2345672345',
      mode: 'two_way',
      effectiveStt: 'server',
      effectiveTts: 'server',
    };
    rerender(
      <TalkDrawer
        open
        sessionId="main/app/abcdefghijklmnop2345672345"
        projectId="proj_1"
        wsStatus="connected"
        transport={transport}
        transcripts={[]}
        inboundAudioFrame={null}
        talkStartedEvent={startedEvent}
        onClose={vi.fn()}
      />,
    );

    await waitFor(() => expect(getUserMedia).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(screen.getByText(/· Live/)).toBeInTheDocument());
  });

  it('does not open mic or send binary frames when effective_stt is device and ends orphan session if capture fails', async () => {
    const { getUserMedia } = stubAudioGlobals(async () => {
      throw new Error('Microphone permission denied');
    });
    const { transport, sentFrames, sentBinary } = createTransportStub();

    const { rerender } = render(
      <TalkDrawer
        open
        sessionId="main/app/s-dev"
        wsStatus="connected"
        transport={transport}
        transcripts={[]}
        inboundAudioFrame={null}
        onClose={vi.fn()}
      />,
    );

    fireEvent.click(screen.getByRole('button', { name: /Start Talk Session/i }));
    rerender(
      <TalkDrawer
        open
        sessionId="main/app/s-dev"
        wsStatus="connected"
        transport={transport}
        transcripts={[]}
        inboundAudioFrame={null}
        talkStartedEvent={{
          id: 'st-device',
          talkId: 'talk_dev_1',
          sessionId: 'main/app/s-dev',
          mode: 'on_device',
          effectiveStt: 'device',
          effectiveTts: 'device',
        }}
        onClose={vi.fn()}
      />,
    );

    await waitFor(() => expect(screen.getByText(/· Live/)).toBeInTheDocument());
    expect(getUserMedia).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole('button', { name: /End Talk/i }));
    expect(sentBinary).toHaveLength(0);
    expect(sentFrames.some((f) => f.type === 'talk.end' && (f.payload as { talk_id?: string })?.talk_id === 'talk_dev_1')).toBe(true);

    fireEvent.click(screen.getByRole('button', { name: /Start Talk Session/i }));
    rerender(
      <TalkDrawer
        open
        sessionId="main/app/s-dev"
        wsStatus="connected"
        transport={transport}
        transcripts={[]}
        inboundAudioFrame={null}
        talkStartedEvent={{
          id: 'st-server-fail',
          talkId: 'talk_mic_fail',
          sessionId: 'main/app/s-dev',
          mode: 'two_way',
          effectiveStt: 'server',
          effectiveTts: 'server',
        }}
        onClose={vi.fn()}
      />,
    );

    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('Microphone permission denied'));
    expect(screen.getByText(/· Standby/)).toBeInTheDocument();
    expect(
      sentFrames.some((f) => f.type === 'talk.end' && (f.payload as { talk_id?: string })?.talk_id === 'talk_mic_fail'),
    ).toBe(true);
  });

  it('sends talk.end for a late talk.started arriving after user cancels start', () => {
    stubAudioGlobals();
    const { transport, sentFrames } = createTransportStub();

    const { rerender } = render(
      <TalkDrawer
        open
        sessionId="main/app/s-cancel"
        wsStatus="connected"
        transport={transport}
        transcripts={[]}
        inboundAudioFrame={null}
        onClose={vi.fn()}
      />,
    );

    fireEvent.click(screen.getByRole('button', { name: /Start Talk Session/i }));
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    expect(screen.getByText(/· Standby/)).toBeInTheDocument();

    rerender(
      <TalkDrawer
        open
        sessionId="main/app/s-cancel"
        wsStatus="connected"
        transport={transport}
        transcripts={[]}
        inboundAudioFrame={null}
        talkStartedEvent={{
          id: 'st-late',
          talkId: 'talk_late_orphan',
          sessionId: 'main/app/s-cancel',
          mode: 'two_way',
          effectiveStt: 'server',
          effectiveTts: 'server',
        }}
        onClose={vi.fn()}
      />,
    );

    expect(
      sentFrames.some((f) => f.type === 'talk.end' && (f.payload as { talk_id?: string })?.talk_id === 'talk_late_orphan'),
    ).toBe(true);
    expect(screen.getByText(/· Standby/)).toBeInTheDocument();
  });

  it('keeps Talk running with a calm notice on non-fatal fallback talk.error and sends talk.end on fatal talk.error', async () => {
    stubAudioGlobals();
    const { transport, sentFrames } = createTransportStub();
    const transcripts: TalkTranscriptEntry[] = [];

    const { rerender } = render(
      <TalkDrawer
        open
        sessionId="main/app/s-fallback"
        wsStatus="connected"
        transport={transport}
        transcripts={transcripts}
        inboundAudioFrame={null}
        onClose={vi.fn()}
      />,
    );

    fireEvent.click(screen.getByRole('button', { name: /Start Talk Session/i }));
    const started: TalkStartedEvent = {
      id: 'st-fb-1',
      talkId: 'talk_fb_1',
      sessionId: 'main/app/s-fallback',
      mode: 'two_way',
      effectiveStt: 'server',
      effectiveTts: 'server',
    };
    rerender(
      <TalkDrawer
        open
        sessionId="main/app/s-fallback"
        wsStatus="connected"
        transport={transport}
        transcripts={transcripts}
        inboundAudioFrame={null}
        talkStartedEvent={started}
        onClose={vi.fn()}
      />,
    );
    await waitFor(() => expect(screen.getByText(/· Live/)).toBeInTheDocument());

    const withFallback: TalkTranscriptEntry[] = [
      {
        id: 'err-nonfatal-1',
        role: 'system',
        text: 'Server TTS unavailable; using browser speech',
        kind: 'error',
        code: 'tts_failed',
        fallback: 'device_tts',
        talkId: 'talk_fb_1',
      },
    ];
    rerender(
      <TalkDrawer
        open
        sessionId="main/app/s-fallback"
        wsStatus="connected"
        transport={transport}
        transcripts={withFallback}
        inboundAudioFrame={null}
        talkStartedEvent={started}
        onClose={vi.fn()}
      />,
    );

    expect(screen.getByText(/· Live/)).toBeInTheDocument();
    expect(screen.getByTestId('talk-notice')).toHaveTextContent('Server TTS unavailable; using browser speech');
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    expect(sentFrames.some((f) => f.type === 'talk.end')).toBe(false);

    const withFatal: TalkTranscriptEntry[] = [
      ...withFallback,
      {
        id: 'err-fatal-1',
        role: 'system',
        text: 'Unrecoverable audio pipeline error',
        kind: 'error',
        code: 'internal_error',
        talkId: 'talk_fb_1',
      },
    ];
    rerender(
      <TalkDrawer
        open
        sessionId="main/app/s-fallback"
        wsStatus="connected"
        transport={transport}
        transcripts={withFatal}
        inboundAudioFrame={null}
        talkStartedEvent={started}
        onClose={vi.fn()}
      />,
    );

    expect(screen.getByText(/· Standby/)).toBeInTheDocument();
    expect(screen.getByRole('alert')).toHaveTextContent('Unrecoverable audio pipeline error');
    expect(
      sentFrames.some((f) => f.type === 'talk.end' && (f.payload as { talk_id?: string })?.talk_id === 'talk_fb_1'),
    ).toBe(true);
  });

  it('wires talk.speak_text in App to browser speechSynthesis and visible spoken caption fallback', async () => {
    stubAudioGlobals();
    const speak = vi.fn();
    const cancel = vi.fn();
    class FakeUtterance {
      text: string;
      constructor(text: string) {
        this.text = text;
      }
    }
    Object.defineProperty(window, 'speechSynthesis', {
      configurable: true,
      value: { speak, cancel },
    });
    vi.stubGlobal('SpeechSynthesisUtterance', FakeUtterance);

    window.history.replaceState({}, '', '/');
    const sessionId = 'main/app/abcdefghijklmnop2345672345';
    const bridge = new MockRuntimeBridge(createWorkspaceRoutes(sessionId));

    render(<App initialClient={new AuraWorkspaceClient(bridge)} />);
    await waitFor(() => expect(screen.getByTestId('chat-workspace')).toBeInTheDocument());
    await waitFor(() => expect(bridge.listeners).not.toBeNull());

    fireEvent.click(screen.getAllByLabelText('Toggle Talk Mode')[0]);
    const talkPanel = await screen.findByTestId('talk-mode-panel');

    fireEvent.click(within(talkPanel).getByRole('button', { name: /Start Talk Session/i }));
    act(() => {
      bridge.emitFrame({
        ws_seq: 10,
        hub_epoch: 'ep-1',
        stream: 'audio',
        type: 'talk.started',
        session_id: sessionId,
        payload: {
          talk_id: 'talk_speak_1',
          session_id: sessionId,
          mode: 'on_device',
          effective_stt: 'device',
          effective_tts: 'device',
          generation_id: 1,
        },
      });
    });
    await waitFor(() => expect(within(talkPanel).getByText(/· Live/)).toBeInTheDocument());

    act(() => {
      bridge.emitFrame({
        ws_seq: 11,
        hub_epoch: 'ep-1',
        stream: 'audio',
        type: 'talk.speak_text',
        session_id: sessionId,
        payload: {
          talk_id: 'talk_speak_1',
          generation_id: 1,
          seq: 1,
          text: 'All systems nominal.',
          final: false,
        },
      });
    });

    await waitFor(() => expect(within(talkPanel).getByTestId('talk-spoken-caption')).toHaveTextContent('All systems nominal.'));
    expect(speak).toHaveBeenCalledTimes(1);
    expect((speak.mock.calls[0][0] as { text: string }).text).toBe('All systems nominal.');

    fireEvent.click(within(talkPanel).getByRole('button', { name: 'Barge-In' }));
    expect(cancel).toHaveBeenCalled();

    Object.defineProperty(window, 'speechSynthesis', {
      configurable: true,
      value: undefined,
    });
    const speakEvt: TalkSpeakTextEvent = {
      id: 'sp-nosynth',
      talkId: 'talk_speak_1',
      text: 'Visible caption without speechSynthesis.',
      final: false,
    };
    act(() => {
      bridge.emitFrame({
        ws_seq: 12,
        hub_epoch: 'ep-1',
        stream: 'audio',
        type: 'talk.speak_text',
        session_id: sessionId,
        payload: {
          talk_id: speakEvt.talkId,
          generation_id: 2,
          seq: 1,
          text: speakEvt.text,
          final: false,
        },
      });
    });
    await waitFor(() =>
      expect(within(talkPanel).getByTestId('talk-spoken-caption')).toHaveTextContent(
        'Visible caption without speechSynthesis.',
      ),
    );
  });
});
