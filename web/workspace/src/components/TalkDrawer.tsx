import { useEffect, useRef, useState } from 'react';
import { TalkAudioEngine } from '../platform/audio';
import type { BinaryAudioFrame, RealtimeTransport } from '../platform/ws';
import { MicIcon, MicOffIcon, StopCircleIcon, XIcon } from './Icons';

export interface TalkTranscriptEntry {
  id: string;
  role: 'user' | 'assistant' | 'system';
  text: string;
  kind?: 'transcript' | 'error' | 'terminated';
}

interface TalkDrawerProps {
  open: boolean;
  sessionId: string;
  transport: RealtimeTransport | null;
  transcripts: TalkTranscriptEntry[];
  inboundAudioFrame: BinaryAudioFrame | null;
  onClose: () => void;
}

export function TalkDrawer({
  open,
  sessionId,
  transport,
  transcripts,
  inboundAudioFrame,
  onClose,
}: TalkDrawerProps) {
  const [active, setActive] = useState(false);
  const [muted, setMuted] = useState(false);
  const [level, setLevel] = useState(0);
  const [error, setError] = useState<string | null>(null);
  const engineRef = useRef<TalkAudioEngine | null>(null);
  const lastControlIdRef = useRef<string | null>(null);

  useEffect(() => {
    if (inboundAudioFrame && engineRef.current && active) {
      engineRef.current.playOutboundPCM16(inboundAudioFrame.pcm16);
    }
  }, [inboundAudioFrame, active]);

  useEffect(() => {
    const latestControl = [...transcripts]
      .reverse()
      .find((entry) => entry.kind === 'error' || entry.kind === 'terminated');
    if (!latestControl || latestControl.id === lastControlIdRef.current) {
      return;
    }
    lastControlIdRef.current = latestControl.id;
    engineRef.current?.stop();
    engineRef.current = null;
    setActive(false);
    setLevel(0);
    setError(latestControl.text);
  }, [transcripts]);

  useEffect(() => {
    return () => {
      engineRef.current?.stop();
      engineRef.current = null;
    };
  }, []);

  if (!open) return null;

  const visibleTranscripts = transcripts.filter((entry) => entry.kind !== 'error' && entry.kind !== 'terminated');

  const handleStart = async () => {
    setError(null);
    const engine = new TalkAudioEngine(
      (encoded) => transport?.sendBinary(encoded),
      (rms) => setLevel(rms),
    );
    engineRef.current = engine;
    try {
      await engine.startCapture();
      transport?.sendFrame({
        stream: 'audio',
        type: 'talk.start',
        session_id: sessionId,
        payload: { session_id: sessionId, mode: 'auto', codec: 'pcm16_16k_mono' },
      });
      setActive(true);
    } catch (err) {
      engine.stop();
      engineRef.current = null;
      setError(err instanceof Error ? err.message : 'Unable to start Talk Mode');
    }
  };

  const handleBargeIn = () => {
    engineRef.current?.clearPlaybackQueue();
    transport?.sendFrame({
      stream: 'audio',
      type: 'talk.barge_in',
      session_id: sessionId,
      payload: { session_id: sessionId },
    });
  };

  const handleEnd = () => {
    engineRef.current?.sendEndOfUtterance();
    transport?.sendFrame({
      stream: 'audio',
      type: 'talk.end',
      session_id: sessionId,
      payload: { session_id: sessionId },
    });
    engineRef.current?.stop();
    engineRef.current = null;
    setActive(false);
    setLevel(0);
  };

  const handleToggleMute = () => {
    const next = !muted;
    setMuted(next);
    engineRef.current?.setMuted(next);
  };

  return (
    <div className="card card-compact" data-testid="talk-mode-panel" style={{ marginBottom: 8 }}>
      <div className="card-header">
        <div className="row-actions">
          <div
            className={`talk-orb ${active && !muted ? 'listening' : ''}`}
            style={{ transform: active ? `scale(${1 + level * 0.2})` : undefined }}
            aria-label={active ? 'Talk Mode active' : 'Talk Mode idle'}
          />
          <div>
            <div style={{ fontWeight: 700, fontSize: 14.5 }}>Full-Duplex Talk Mode</div>
            <div className="field-hint mono">16 kHz Mono PCM16 · 0x10/0x11 · {active ? 'Live' : 'Standby'}</div>
          </div>
        </div>
        <button
          type="button"
          className="btn btn-ghost btn-icon"
          aria-label="Close Talk Mode"
          onClick={() => {
            if (active) handleEnd();
            onClose();
          }}
        >
          <XIcon size={16} />
        </button>
      </div>

      {error && (
        <div className="banner banner-danger" role="alert">
          <span>{error}</span>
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
        {!active ? (
          <button type="button" className="btn btn-primary btn-sm" onClick={() => void handleStart()}>
            <MicIcon size={15} />
            <span>Start Talk Session</span>
          </button>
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
