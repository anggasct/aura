import {
  AUDIO_CODEC_PCM16_16K_MONO,
  AUDIO_FLAG_END_OF_UTTERANCE,
  AUDIO_TAG_IN,
  encodeBinaryAudioFrame,
} from './ws';

const TARGET_SAMPLE_RATE = 16000;

const PCM16_WORKLET_SOURCE = `
class AuraPCM16Processor extends AudioWorkletProcessor {
  constructor() {
    super();
    this._buffer = [];
  }
  process(inputs) {
    const input = inputs[0];
    if (!input || !input[0]) return true;
    const channel = input[0];
    const ratio = sampleRate / 16000;
    const outLen = Math.max(1, Math.floor(channel.length / ratio));
    const pcm = new Int16Array(outLen);
    for (let i = 0; i < outLen; i++) {
      const idx = Math.min(channel.length - 1, Math.floor(i * ratio));
      const s = Math.max(-1, Math.min(1, channel[idx]));
      pcm[i] = s < 0 ? s * 0x8000 : s * 0x7fff;
    }
    this.port.postMessage(pcm.buffer, [pcm.buffer]);
    return true;
  }
}
registerProcessor('aura-pcm16-processor', AuraPCM16Processor);
`;

export function float32ToPcm16Mono16k(samples: Float32Array, inputRate: number): Uint8Array {
  const ratio = Math.max(1, inputRate / TARGET_SAMPLE_RATE);
  const outLen = Math.max(1, Math.floor(samples.length / ratio));
  const out = new Int16Array(outLen);
  for (let i = 0; i < outLen; i++) {
    const idx = Math.min(samples.length - 1, Math.floor(i * ratio));
    const clamped = Math.max(-1, Math.min(1, samples[idx]));
    out[i] = clamped < 0 ? Math.round(clamped * 0x8000) : Math.round(clamped * 0x7fff);
  }
  return new Uint8Array(out.buffer);
}

export function pcm16ToFloat32(pcm16: Uint8Array): Float32Array {
  const sampleCount = Math.floor(pcm16.byteLength / 2);
  const view = new DataView(pcm16.buffer, pcm16.byteOffset, pcm16.byteLength);
  const out = new Float32Array(sampleCount);
  for (let i = 0; i < sampleCount; i++) {
    const sample = view.getInt16(i * 2, true);
    out[i] = sample < 0 ? sample / 0x8000 : sample / 0x7fff;
  }
  return out;
}

export class TalkAudioEngine {
  private audioCtx: AudioContext | null = null;
  private mediaStream: MediaStream | null = null;
  private workletNode: AudioWorkletNode | null = null;
  private seq = 0;
  private nextPlayTime = 0;
  private muted = false;
  private workletUrl: string | null = null;
  private readonly activeSources = new Set<AudioBufferSourceNode>();
  private readonly onEncodedFrame: (frame: Uint8Array) => void;
  private readonly onLevel?: (rms: number) => void;

  constructor(onEncodedFrame: (frame: Uint8Array) => void, onLevel?: (rms: number) => void) {
    this.onEncodedFrame = onEncodedFrame;
    this.onLevel = onLevel;
  }

  setMuted(muted: boolean) {
    this.muted = muted;
  }

  async startCapture(): Promise<void> {
    if (typeof navigator === 'undefined' || !navigator.mediaDevices?.getUserMedia) {
      throw new Error('Microphone capture is not available in this browser context');
    }
    const stream = await navigator.mediaDevices.getUserMedia({
      audio: {
        channelCount: 1,
        sampleRate: TARGET_SAMPLE_RATE,
        echoCancellation: true,
        noiseSuppression: true,
        autoGainControl: true,
      },
    });
    this.mediaStream = stream;

    const AudioCtx = window.AudioContext || (window as unknown as { webkitAudioContext: typeof AudioContext }).webkitAudioContext;
    const ctx = new AudioCtx({ sampleRate: TARGET_SAMPLE_RATE });
    this.audioCtx = ctx;

    const source = ctx.createMediaStreamSource(stream);
    if (ctx.audioWorklet && typeof AudioWorkletNode !== 'undefined') {
      const blob = new Blob([PCM16_WORKLET_SOURCE], { type: 'application/javascript' });
      this.workletUrl = URL.createObjectURL(blob);
      await ctx.audioWorklet.addModule(this.workletUrl);
      const node = new AudioWorkletNode(ctx, 'aura-pcm16-processor');
      node.port.onmessage = (evt: MessageEvent<ArrayBuffer>) => {
        if (this.muted) return;
        const pcmBytes = new Uint8Array(evt.data);
        this.emitLevel(pcmBytes);
        this.seq += 1;
        this.onEncodedFrame(encodeBinaryAudioFrame(AUDIO_TAG_IN, 0, this.seq, AUDIO_CODEC_PCM16_16K_MONO, pcmBytes));
      };
      source.connect(node);
      this.workletNode = node;
    }
  }

  private emitLevel(pcmBytes: Uint8Array) {
    if (!this.onLevel) return;
    const floats = pcm16ToFloat32(pcmBytes);
    let sum = 0;
    for (let i = 0; i < floats.length; i++) {
      sum += floats[i] * floats[i];
    }
    const rms = floats.length > 0 ? Math.sqrt(sum / floats.length) : 0;
    this.onLevel(Math.min(1, rms * 4));
  }

  private ensureAudioContext(): AudioContext | null {
    if (this.audioCtx) return this.audioCtx;
    if (typeof window === 'undefined') return null;
    const AudioCtx =
      window.AudioContext || (window as unknown as { webkitAudioContext?: typeof AudioContext }).webkitAudioContext;
    if (!AudioCtx) return null;
    this.audioCtx = new AudioCtx({ sampleRate: TARGET_SAMPLE_RATE });
    return this.audioCtx;
  }

  playOutboundPCM16(pcm16: Uint8Array) {
    if (pcm16.byteLength < 2) return;
    const audioCtx = this.ensureAudioContext();
    if (!audioCtx) return;
    const floats = pcm16ToFloat32(pcm16);
    const buffer = audioCtx.createBuffer(1, floats.length, TARGET_SAMPLE_RATE);
    buffer.getChannelData(0).set(floats);
    const src = audioCtx.createBufferSource();
    src.buffer = buffer;
    src.connect(audioCtx.destination);
    this.activeSources.add(src);
    src.onended = () => {
      this.activeSources.delete(src);
      try {
        src.disconnect();
      } catch {
        return;
      }
    };
    const now = audioCtx.currentTime;
    const startAt = Math.max(now, this.nextPlayTime);
    src.start(startAt);
    this.nextPlayTime = startAt + buffer.duration;
  }

  sendEndOfUtterance() {
    this.seq += 1;
    this.onEncodedFrame(
      encodeBinaryAudioFrame(AUDIO_TAG_IN, AUDIO_FLAG_END_OF_UTTERANCE, this.seq, AUDIO_CODEC_PCM16_16K_MONO, new Uint8Array(0)),
    );
  }

  clearPlaybackQueue() {
    for (const src of this.activeSources) {
      try {
        src.stop();
      } catch {
        void 0;
      }
      try {
        src.disconnect();
      } catch {
        void 0;
      }
    }
    this.activeSources.clear();
    if (this.audioCtx) {
      this.nextPlayTime = this.audioCtx.currentTime;
    }
  }

  stopCapture() {
    if (this.workletNode) {
      this.workletNode.disconnect();
      this.workletNode = null;
    }
    if (this.mediaStream) {
      for (const track of this.mediaStream.getTracks()) {
        track.stop();
      }
      this.mediaStream = null;
    }
    if (this.workletUrl) {
      URL.revokeObjectURL(this.workletUrl);
      this.workletUrl = null;
    }
  }

  stop() {
    this.clearPlaybackQueue();
    this.stopCapture();
    if (this.audioCtx) {
      void this.audioCtx.close().catch(() => undefined);
      this.audioCtx = null;
    }
    this.nextPlayTime = 0;
  }
}
