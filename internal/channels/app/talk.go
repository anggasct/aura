package appchannel

import (
	"context"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/turn"
)

type TalkAudioChunk struct {
	PCM16 []byte
	Seq   uint32
	Gap   bool
}

type TalkSink interface {
	SendJSON(ctx context.Context, frame *turn.HubFrame) error
	SendAudio(ctx context.Context, chunk TalkAudioChunk) error
}

type TalkConnection interface {
	HandleJSON(ctx context.Context, frame *turn.HubFrame) error
	HandleAudio(ctx context.Context, pcm16 []byte, seq uint32, gap, endOfUtterance bool) error
	HandleVideo(ctx context.Context, jpegBytes []byte, width, height uint16, seq uint32, snapshot, screenShare bool) error
	HasActiveTalk() bool
	Close()
}

type TalkService interface {
	OpenConnection(dev *appdevice.Device, sink TalkSink) TalkConnection
}

type wsTalkSink struct {
	client *wsClient
}

func (s *wsTalkSink) SendJSON(ctx context.Context, frame *turn.HubFrame) error {
	return s.client.writeJSON(ctx, frame)
}

func (s *wsTalkSink) SendAudio(ctx context.Context, chunk TalkAudioChunk) error {
	var flags byte
	if chunk.Gap {
		flags |= AudioFlagGap
	}
	encoded := EncodeBinaryAudioFrame(AudioTagOut, flags, chunk.Seq, AudioCodecPCM16_16KMono, chunk.PCM16)
	return s.client.writeBinary(ctx, encoded)
}
