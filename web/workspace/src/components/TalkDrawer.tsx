import { useEffect, useRef, useState } from 'react';
import { TalkAudioEngine } from '../platform/audio';
import type { BinaryAudioFrame, RealtimeStatus, RealtimeTransport } from '../platform/ws';
import { MicIcon, MicOffIcon, StopCircleIcon, XIcon } from './Icons';

export interface TalkStartedEvent {
  id: string;
  talkId: string;
  sessionId: string;
  mode: string;
  effectiveStt: string;
  effectiveTts: string;
  generationId?: number;
}

export interface TalkSpeakTextEvent {
  id: string;
  talkId: string;
  generationId?: number;
  seq?: number;
  text: string;
  final: boolean;
}

export interface TalkTranscriptEntry {
  id: string;
  role: 'user' | 'assistant' | 'system';
  text: string;
  kind?: 'transcript' | 'error' | 'terminated';
  code?: string;
  fallback?: string;
  talkId?: string;
}

type TalkPhase = 'idle' | 'starting' | 'live';

interface TalkDrawerProps {
  open: boolean;
  sessionId: string;
  projectId?: string;
  wsStatus?: RealtimeStatus;
  transport: RealtimeTransport | null;
  transcripts: TalkTranscriptEntry[];
  inboundAudioFrame: BinaryAudioFrame | null;
  talkStartedEvent?: TalkStartedEvent | null;
  talkSpeakTextEvent?: TalkSpeakTextEvent | null;
  onClose: () => void;
}

function cancelBrowserSpeech() {
  if (typeof window === 'undefined') return;
  const synth = window.speechSynthesis;
  if (synth && typeof synth.cancel === 'function') {
    try {
      synth.cancel();
    } catch {
      return;
    }
  }
}

function speakBrowserText(text: string): boolean {
  if (typeof window === 'undefined') return false;
  const synth = window.speechSynthesis;
  const UtteranceCtor = window.SpeechSynthesisUtterance;
  if (!synth || typeof synth.speak !== 'function' || typeof UtteranceCtor !== 'function') {
    return false;
  }
  try {
    const utterance = new UtteranceCtor(text);
    synth.speak(utterance);
    return true;
  } catch {
    return false;
  }
}

export function TalkDrawer({
  open,
  sessionId,
  projectId,
  wsStatus,
  transport,
  transcripts,
  inboundAudioFrame,
  talkStartedEvent = null,
  talkSpeakTextEvent = null,
  onClose,
}: TalkDrawerProps) {
  const [phase, setPhase] = useState<TalkPhase>('idle');
  const [muted, setMuted] = useState(false);
  const [level, setLevel] = useState(0);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [spokenCaption, setSpokenCaption] = useState<string | null>(null);
  const [effectiveStt, setEffectiveStt] = useState<string | null>(null);
  const [effectiveTts, setEffectiveTts] = useState<string | null>(null);

  const engineRef = useRef<TalkAudioEngine | null>(null);
  const phaseRef = useRef<TalkPhase>('idle');
  const activeTalkIdRef = useRef<string | null>(null);
  const effectiveSttRef = useRef<string | null>(null);
  const pendingStartCountRef = useRef(0);
  const lastControlIdRef = useRef<string | null>(null);
  const lastStartedIdRef = useRef<string | null>(null);
  const lastSpeakIdRef = useRef<string | null>(null);

  const transportRef = useRef<RealtimeTransport | null>(transport);
  transportRef.current = transport;
  const sessionIdRef = useRef(sessionId);
  sessionIdRef.current = sessionId;
  const openRef = useRef(open);
  openRef.current = open;
  const mutedRef = useRef(muted);
  mutedRef.current = muted;

  const isConnected = transport !== null && (wsStatus === undefined || wsStatus === 'connected');
  const active = phase === 'live';

  const sendTalkEnd = (talkId: string | null, targetSessionId?: string) => {
    const t = transportRef.current;
    if (!t) return;
    const resolvedSessionId = targetSessionId || sessionIdRef.current;
    t.sendFrame({
      stream: 'audio',
      type: 'talk.end',
      session_id: resolvedSessionId,
      payload: {
        ...(talkId ? { talk_id: talkId } : {}),
        session_id: resolvedSessionId,
      },
    });
  };

  const resetLocalSession = () => {
    engineRef.current?.stop();
    engineRef.current = null;
    cancelBrowserSpeech();
    activeTalkIdRef.current = null;
    effectiveSttRef.current = null;
    phaseRef.current = 'idle';
    setPhase('idle');
    setEffectiveStt(null);
    setEffectiveTts(null);
    setLevel(0);
  };

  useEffect(() => {
    if (inboundAudioFrame && engineRef.current && active) {
      engineRef.current.playOutboundPCM16(inboundAudioFrame.pcm16);
    }
  }, [inboundAudioFrame, active]);

  useEffect(() => {
    if (!talkStartedEvent || talkStartedEvent.id === lastStartedIdRef.current) {
      return;
    }
    lastStartedIdRef.current = talkStartedEvent.id;
    const hadPendingStart = pendingStartCountRef.current > 0;
    if (hadPendingStart) {
      pendingStartCountRef.current -= 1;
    }

    if (!openRef.current || phaseRef.current !== 'starting') {
      if (hadPendingStart && talkStartedEvent.talkId) {
        sendTalkEnd(talkStartedEvent.talkId, talkStartedEvent.sessionId || sessionIdRef.current);
      }
      return;
    }

    const talkId = talkStartedEvent.talkId;
    const startedSessionId = talkStartedEvent.sessionId || sessionIdRef.current;
    activeTalkIdRef.current = talkId || null;
    effectiveSttRef.current = talkStartedEvent.effectiveStt;
    setEffectiveStt(talkStartedEvent.effectiveStt);
    setEffectiveTts(talkStartedEvent.effectiveTts);

    const engine = new TalkAudioEngine(
      (encoded) => transportRef.current?.sendBinary(encoded),
      (rms) => setLevel(rms),
    );
    engine.setMuted(mutedRef.current);
    engineRef.current = engine;

    if (talkStartedEvent.effectiveStt !== 'server') {
      phaseRef.current = 'live';
      setPhase('live');
      return;
    }

    let cancelled = false;
    void engine
      .startCapture()
      .then(() => {
        if (cancelled || !openRef.current || phaseRef.current !== 'starting' || activeTalkIdRef.current !== (talkId || null)) {
          engine.stop();
          if (engineRef.current === engine) {
            engineRef.current = null;
          }
          if (talkId && activeTalkIdRef.current === talkId) {
            sendTalkEnd(talkId, startedSessionId);
            activeTalkIdRef.current = null;
          }
          return;
        }
        phaseRef.current = 'live';
        setPhase('live');
      })
      .catch((err: unknown) => {
        engine.stop();
        if (engineRef.current === engine) {
          engineRef.current = null;
        }
        if (talkId) {
          sendTalkEnd(talkId, startedSessionId);
        }
        activeTalkIdRef.current = null;
        effectiveSttRef.current = null;
        phaseRef.current = 'idle';
        setPhase('idle');
        setEffectiveStt(null);
        setEffectiveTts(null);
        setLevel(0);
        setError(err instanceof Error ? err.message : 'Unable to start microphone capture');
      });

    return () => {
      cancelled = true;
    };
  }, [talkStartedEvent]);

  useEffect(() => {
    if (!talkSpeakTextEvent || talkSpeakTextEvent.id === lastSpeakIdRef.current) {
      return;
    }
    lastSpeakIdRef.current = talkSpeakTextEvent.id;
    if (phaseRef.current !== 'live') {
      return;
    }
    if (talkSpeakTextEvent.talkId && activeTalkIdRef.current && talkSpeakTextEvent.talkId !== activeTalkIdRef.current) {
      return;
    }
    const text = talkSpeakTextEvent.text.trim();
    if (!text) {
      return;
    }
    setSpokenCaption(text);
    speakBrowserText(text);
  }, [talkSpeakTextEvent]);

  useEffect(() => {
    const latestControl = [...transcripts]
      .reverse()
      .find((entry) => entry.kind === 'error' || entry.kind === 'terminated');
    if (!latestControl || latestControl.id === lastControlIdRef.current) {
      return;
    }
    lastControlIdRef.current = latestControl.id;

    if (latestControl.kind === 'terminated') {
      pendingStartCountRef.current = 0;
      resetLocalSession();
      setNotice(null);
      setError(latestControl.text);
      return;
    }

    if (phaseRef.current === 'starting') {
      if (pendingStartCountRef.current > 0) {
        pendingStartCountRef.current -= 1;
      }
      resetLocalSession();
      setNotice(null);
      setError(latestControl.text);
      return;
    }

    if (phaseRef.current === 'live') {
      const fallback = latestControl.fallback?.trim() || '';
      if (fallback !== '') {
        if (fallback === 'on_device') {
          engineRef.current?.stopCapture();
          effectiveSttRef.current = 'device';
          setEffectiveStt('device');
          setLevel(0);
        } else if (fallback === 'device_tts') {
          setEffectiveTts('device');
        }
        setNotice(latestControl.text);
        return;
      }
      const talkId = activeTalkIdRef.current;
      sendTalkEnd(talkId);
      resetLocalSession();
      setNotice(null);
      setError(latestControl.text);
      return;
    }

    setError(latestControl.text);
  }, [transcripts]);

  useEffect(() => {
    if (wsStatus !== undefined && wsStatus !== 'connected') {
      if (phaseRef.current === 'starting' || phaseRef.current === 'live') {
        pendingStartCountRef.current = 0;
        resetLocalSession();
        setNotice(null);
        setError('Realtime connection interrupted. Reconnect to start Talk Mode.');
      }
    }
  }, [wsStatus]);

  useEffect(() => {
    if (!open) {
      if (phaseRef.current === 'live') {
        if (effectiveSttRef.current === 'server') {
          engineRef.current?.sendEndOfUtterance();
        }
        sendTalkEnd(activeTalkIdRef.current);
        resetLocalSession();
      } else if (phaseRef.current === 'starting') {
        resetLocalSession();
      }
    }
  }, [open]);

  useEffect(() => {
    return () => {
      if (phaseRef.current === 'live') {
        sendTalkEnd(activeTalkIdRef.current);
      }
      engineRef.current?.stop();
      engineRef.current = null;
      cancelBrowserSpeech();
    };
  }, []);

  if (!open) return null;

  const visibleTranscripts = transcripts.filter((entry) => entry.kind !== 'error' && entry.kind !== 'terminated');

  const handleStart = () => {
    if (phaseRef.current !== 'idle') {
      return;
    }
    if (!isConnected || !transport) {
      setError('Realtime connection is not ready. Wait for connection before starting Talk Mode.');
      return;
    }
    setError(null);
    setNotice(null);
    setSpokenCaption(null);
    phaseRef.current = 'starting';
    setPhase('starting');
    pendingStartCountRef.current += 1;

    transport.sendFrame({
      stream: 'audio',
      type: 'talk.start',
      session_id: sessionId,
      payload: {
        session_id: sessionId,
        ...(projectId ? { project_id: projectId } : {}),
        mode: 'auto',
        codec: 'pcm16_16k_mono',
      },
    });
  };

  const handleCancelStart = () => {
    if (phaseRef.current !== 'starting') return;
    resetLocalSession();
    setNotice(null);
  };

  const handleBargeIn = () => {
    engineRef.current?.clearPlaybackQueue();
    cancelBrowserSpeech();
    transport?.sendFrame({
      stream: 'audio',
      type: 'talk.barge_in',
      session_id: sessionId,
      payload: {
        ...(activeTalkIdRef.current ? { talk_id: activeTalkIdRef.current } : {}),
        session_id: sessionId,
        action: 'interrupt_speech',
      },
    });
  };

  const handleEnd = () => {
    if (effectiveSttRef.current === 'server') {
      engineRef.current?.sendEndOfUtterance();
    }
    sendTalkEnd(activeTalkIdRef.current);
    resetLocalSession();
    setNotice(null);
  };

  const handleToggleMute = () => {
    const next = !muted;
    setMuted(next);
    engineRef.current?.setMuted(next);
  };

  const statusLabel =
    phase === 'live'
      ? 'Live'
      : phase === 'starting'
        ? 'Connecting...'
        : !isConnected
          ? 'Offline'
          : 'Standby';

  const modeSummary =
    phase === 'live' && effectiveStt
      ? `STT: ${effectiveStt} · TTS: ${effectiveTts || 'device'}`
      : '16 kHz Mono PCM16 · 0x10/0x11';

  return (
    <div className="card card-compact" data-testid="talk-mode-panel" style={{ marginBottom: 8 }}>
      <div className="card-header">
        <div className="row-actions">
          <div
            className={`talk-orb ${active && !muted ? 'listening' : ''}`}
            style={{ transform: active ? `scale(${1 + level * 0.2})` : undefined }}
            aria-label={active ? 'Talk Mode active' : phase === 'starting' ? 'Talk Mode connecting' : 'Talk Mode idle'}
          />
          <div>
            <div style={{ fontWeight: 700, fontSize: 14.5 }}>Full-Duplex Talk Mode</div>
            <div className="field-hint mono">
              {modeSummary} · {statusLabel}
            </div>
          </div>
        </div>
        <button
          type="button"
          className="btn btn-ghost btn-icon"
          aria-label="Close Talk Mode"
          onClick={() => {
            if (phaseRef.current === 'live') {
              handleEnd();
            } else if (phaseRef.current === 'starting') {
              handleCancelStart();
            }
            onClose();
          }}
        >
          <XIcon size={16} />
        </button>
      </div>

      {notice && (
        <div className="banner banner-info" role="status" data-testid="talk-notice">
          <span>{notice}</span>
        </div>
      )}

      {error && (
        <div className="banner banner-danger" role="alert">
          <span>{error}</span>
        </div>
      )}

      {spokenCaption && (
        <div className="field-hint" aria-live="polite" data-testid="talk-spoken-caption" style={{ fontSize: 13 }}>
          <strong>Spoken: </strong>
          <span>{spokenCaption}</span>
        </div>
      )}

      {visibleTranscripts.length > 0 && (
        <div style={{ maxHeight: 140, overflowY: 'auto', display: 'flex', flexDirection: 'column', gap: 4 }}>
          {visibleTranscripts.slice(-6).map((t) => (
            <div key={t.id} style={{ fontSize: 13 }}>
              <strong style={{ textTransform: 'capitalize' }}>{t.role}: </strong>
              <span>{t.text}</span>
            </div>
          ))}
        </div>
      )}

      <div className="row-actions" style={{ justifyContent: 'space-between' }}>
        {phase === 'idle' ? (
          <button
            type="button"
            className="btn btn-primary btn-sm"
            disabled={!isConnected}
            onClick={() => handleStart()}
          >
            <MicIcon size={15} />
            <span>Start Talk Session</span>
          </button>
        ) : phase === 'starting' ? (
          <div className="row-actions">
            <button type="button" className="btn btn-primary btn-sm" disabled>
              <MicIcon size={15} />
              <span>Starting Talk...</span>
            </button>
            <button type="button" className="btn btn-ghost btn-sm" onClick={handleCancelStart}>
              Cancel
            </button>
          </div>
        ) : (
          <div className="row-actions">
            <button type="button" className="btn btn-sm" onClick={handleToggleMute}>
              {muted ? <MicOffIcon size={15} /> : <MicIcon size={15} />}
              <span>{muted ? 'Unmute' : 'Mute'}</span>
            </button>
            <button type="button" className="btn btn-sm" onClick={handleBargeIn}>
              Barge-In
            </button>
            <button type="button" className="btn btn-danger btn-sm" onClick={handleEnd}>
              <StopCircleIcon size={15} />
              <span>End Talk</span>
            </button>
          </div>
        )}
      </div>
    </div>
  );
}
