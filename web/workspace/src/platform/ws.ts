import type { HubFrame } from '../api/types';

export const WS_CLOSE_DEVICE_REVOKED = 4001;
export const WS_CLOSE_TOO_MANY_SOCKETS = 4008;

export const AUDIO_TAG_IN = 0x10;
export const AUDIO_TAG_OUT = 0x11;
export const AUDIO_FLAG_GAP = 1 << 0;
export const AUDIO_FLAG_END_OF_UTTERANCE = 1 << 1;
export const AUDIO_CODEC_PCM16_16K_MONO = 1;
export const AUDIO_HEADER_BYTES = 8;

export interface BinaryAudioFrame {
  tag: number;
  flags: number;
  seq: number;
  codecId: number;
  pcm16: Uint8Array;
}

export function encodeBinaryAudioFrame(
  tag: number,
  flags: number,
  seq: number,
  codecId: number,
  pcm16: Uint8Array,
): Uint8Array {
  const out = new Uint8Array(AUDIO_HEADER_BYTES + pcm16.byteLength);
  const view = new DataView(out.buffer);
  out[0] = tag;
  out[1] = flags;
  view.setUint32(2, seq >>> 0, false);
  view.setUint16(6, codecId & 0xffff, false);
  out.set(pcm16, AUDIO_HEADER_BYTES);
  return out;
}

export function decodeBinaryAudioFrame(raw: ArrayBuffer | Uint8Array): BinaryAudioFrame | null {
  const bytes = raw instanceof Uint8Array ? raw : new Uint8Array(raw);
  if (bytes.byteLength < AUDIO_HEADER_BYTES) {
    return null;
  }
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  return {
    tag: bytes[0],
    flags: bytes[1],
    seq: view.getUint32(2, false),
    codecId: view.getUint16(6, false),
    pcm16: bytes.slice(AUDIO_HEADER_BYTES),
  };
}

export type RealtimeStatus = 'connecting' | 'connected' | 'reconnecting' | 'closed' | 'revoked';

export interface RealtimeListeners {
  onFrame: (frame: HubFrame) => void;
  onAudio?: (frame: BinaryAudioFrame) => void;
  onSyncRequired?: (frame: HubFrame) => void;
  onStatusChange?: (status: RealtimeStatus, closeReason?: string) => void;
}

export interface RealtimeTransport {
  sendFrame(frame: Omit<HubFrame, 'ws_seq' | 'hub_epoch'>): void;
  sendBinary(data: Uint8Array): void;
  close(): void;
  getResumeState(): { hubEpoch: string; lastWSSeq: number };
}

export class WebSocketRealtimeClient implements RealtimeTransport {
  private ws: WebSocket | null = null;
  private closed = false;
  private hubEpoch = '';
  private lastWSSeq = 0;
  private retryAttempt = 0;
  private retryTimer: ReturnType<typeof setTimeout> | null = null;
  private readonly listeners: RealtimeListeners;
  private readonly urlFactory: (hubEpoch: string, lastWSSeq: number) => string;

  constructor(
    listeners: RealtimeListeners,
    urlFactory?: (hubEpoch: string, lastWSSeq: number) => string,
  ) {
    this.listeners = listeners;
    this.urlFactory = urlFactory || WebSocketRealtimeClient.defaultSameOriginUrl;
    this.connect();
  }

  static defaultSameOriginUrl(hubEpoch: string, lastWSSeq: number): string {
    const loc = typeof window !== 'undefined' ? window.location : { protocol: 'http:', host: '127.0.0.1:8285' };
    const proto = loc.protocol === 'https:' ? 'wss:' : 'ws:';
    const params = new URLSearchParams();
    if (hubEpoch) params.set('hub_epoch', hubEpoch);
    if (lastWSSeq > 0) params.set('last_ws_seq', String(lastWSSeq));
    const q = params.toString();
    return `${proto}//${loc.host}/v1/app/realtime${q ? `?${q}` : ''}`;
  }

  getResumeState(): { hubEpoch: string; lastWSSeq: number } {
    return { hubEpoch: this.hubEpoch, lastWSSeq: this.lastWSSeq };
  }

  private connect() {
    if (this.closed || typeof WebSocket === 'undefined') {
      return;
    }
    this.listeners.onStatusChange?.(this.retryAttempt > 0 ? 'reconnecting' : 'connecting');
    const url = this.urlFactory(this.hubEpoch, this.lastWSSeq);
    const socket = new WebSocket(url);
    socket.binaryType = 'arraybuffer';
    this.ws = socket;

    socket.onopen = () => {
      this.retryAttempt = 0;
      this.listeners.onStatusChange?.('connected');
    };

    socket.onmessage = (event: MessageEvent) => {
      if (typeof event.data === 'string') {
        try {
          const frame = JSON.parse(event.data) as HubFrame;
          if (frame.hub_epoch) {
            if (this.hubEpoch && frame.hub_epoch !== this.hubEpoch) {
              this.lastWSSeq = 0;
            }
            this.hubEpoch = frame.hub_epoch;
          }
          if (typeof frame.ws_seq === 'number' && frame.ws_seq > this.lastWSSeq) {
            this.lastWSSeq = frame.ws_seq;
          }
          if (frame.type === 'sync.required') {
            this.listeners.onSyncRequired?.(frame);
          }
          this.listeners.onFrame(frame);
        } catch {
          return;
        }
        return;
      }
      if (event.data instanceof ArrayBuffer) {
        const audio = decodeBinaryAudioFrame(event.data);
        if (audio && audio.tag === AUDIO_TAG_OUT) {
          this.listeners.onAudio?.(audio);
        }
      }
    };

    socket.onclose = (event: CloseEvent) => {
      this.ws = null;
      if (this.closed) {
        this.listeners.onStatusChange?.('closed');
        return;
      }
      if (event.code === WS_CLOSE_DEVICE_REVOKED) {
        this.closed = true;
        this.listeners.onStatusChange?.('revoked', event.reason || undefined);
        return;
      }
      if (event.code === WS_CLOSE_TOO_MANY_SOCKETS) {
        this.closed = true;
        this.listeners.onStatusChange?.('closed');
        return;
      }
      this.scheduleReconnect();
    };

    socket.onerror = () => {
      if (socket.readyState === WebSocket.OPEN) {
        socket.close();
      }
    };
  }

  private scheduleReconnect() {
    if (this.closed) return;
    this.retryAttempt += 1;
    const baseMs = Math.min(15000, 400 * Math.pow(2, Math.min(this.retryAttempt, 5)));
    this.listeners.onStatusChange?.('reconnecting');
    this.retryTimer = setTimeout(() => {
      this.retryTimer = null;
      this.connect();
    }, baseMs);
  }

  sendFrame(frame: Omit<HubFrame, 'ws_seq' | 'hub_epoch'>) {
    if (!this.ws || this.ws.readyState !== WebSocket.OPEN) {
      return;
    }
    this.ws.send(JSON.stringify(frame));
  }

  sendBinary(data: Uint8Array) {
    if (!this.ws || this.ws.readyState !== WebSocket.OPEN) {
      return;
    }
    this.ws.send(data);
  }

  close() {
    this.closed = true;
    if (this.retryTimer) {
      clearTimeout(this.retryTimer);
      this.retryTimer = null;
    }
    if (this.ws) {
      try {
        this.ws.close(1000, 'client_closed');
      } catch {
        this.ws = null;
      }
      this.ws = null;
    }
    this.listeners.onStatusChange?.('closed');
  }
}
