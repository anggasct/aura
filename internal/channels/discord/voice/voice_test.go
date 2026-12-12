package voice

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/speech"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

type pcmPassthroughEncoder struct {
	closed atomic.Bool
	calls  atomic.Int64
}

func (e *pcmPassthroughEncoder) Encode(pcm16 []int16, dst []byte) (int, error) {
	if e.closed.Load() {
		return 0, fault.New(speech.ErrorCodeInvalidArgument, "encoder closed")
	}
	e.calls.Add(1)
	if len(dst) < 4 {
		return 0, fault.New(speech.ErrorCodeInvalidArgument, "dst too small")
	}
	var sum float64
	for _, s := range pcm16 {
		v := float64(s)
		sum += v * v
	}
	rms := uint16(min(math.Sqrt(sum/float64(max(len(pcm16), 1))), 32000))
	binary.BigEndian.PutUint16(dst[0:2], 0xBEEF)
	binary.BigEndian.PutUint16(dst[2:4], rms)
	return 4, nil
}

func (e *pcmPassthroughEncoder) Close() error {
	e.closed.Store(true)
	return nil
}

type pcmPassthroughDecoder struct {
	closed atomic.Bool
	calls  atomic.Int64
}

func (d *pcmPassthroughDecoder) Decode(packet []byte, dst []int16) (int, error) {
	if d.closed.Load() {
		return 0, fault.New(speech.ErrorCodeInvalidArgument, "decoder closed")
	}
	d.calls.Add(1)
	if len(packet) < 4 || binary.BigEndian.Uint16(packet[0:2]) != 0xBEEF {
		return 0, fault.New(speech.ErrorCodeInvalidAudio, "invalid test opus packet")
	}
	amp := int16(binary.BigEndian.Uint16(packet[2:4]))
	n := min(len(dst), speech.OpusFrameSamples*speech.OpusChannels)
	for i := range n {
		if i%2 == 0 {
			dst[i] = amp
		} else {
			dst[i] = -amp
		}
	}
	return n / speech.OpusChannels, nil
}

func (d *pcmPassthroughDecoder) Close() error {
	d.closed.Store(true)
	return nil
}

type testCodecFactory struct {
	mu       sync.Mutex
	encoders []*pcmPassthroughEncoder
	decoders []*pcmPassthroughDecoder
}

func (f *testCodecFactory) NewEncoder(sampleRate, channels int) (speech.OpusEncoder, error) {
	_ = sampleRate
	_ = channels
	enc := &pcmPassthroughEncoder{}
	f.mu.Lock()
	f.encoders = append(f.encoders, enc)
	f.mu.Unlock()
	return enc, nil
}

func (f *testCodecFactory) NewDecoder(sampleRate, channels int) (speech.OpusDecoder, error) {
	_ = sampleRate
	_ = channels
	dec := &pcmPassthroughDecoder{}
	f.mu.Lock()
	f.decoders = append(f.decoders, dec)
	f.mu.Unlock()
	return dec, nil
}

func (f *testCodecFactory) allClosed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, e := range f.encoders {
		if !e.closed.Load() {
			return false
		}
	}
	for _, d := range f.decoders {
		if !d.closed.Load() {
			return false
		}
	}
	return len(f.encoders) > 0 && len(f.decoders) > 0
}

func (f *testCodecFactory) decodeCalls() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	var total int64
	for _, d := range f.decoders {
		total += d.calls.Load()
	}
	return total
}

type recordingSTT struct {
	mu    sync.Mutex
	calls int
	text  string
}

func (s *recordingSTT) Transcribe(ctx context.Context, src *speech.AudioSource, opts *speech.TranscribeOptions) (*speech.Transcript, error) {
	_ = ctx
	_ = opts
	if src != nil && src.Reader != nil {
		_, _ = io.Copy(io.Discard, src.Reader)
	}
	s.mu.Lock()
	s.calls++
	text := s.text
	s.mu.Unlock()
	if text == "" {
		text = "hello aura"
	}
	return &speech.Transcript{
		Text:         text,
		Language:     "en",
		DurationMS:   400,
		ProviderID:   "test-stt",
		Model:        "whisper-test",
		SourceDigest: src.SourceDigest,
	}, nil
}

func (s *recordingSTT) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

type recordingIngress struct {
	mu        sync.Mutex
	envelopes []*runtimeingress.IngressEnvelope
	notify    chan struct{}
}

func newRecordingIngress() *recordingIngress {
	return &recordingIngress{notify: make(chan struct{}, 16)}
}

func (r *recordingIngress) Accept(ctx context.Context, envelope *runtimeingress.IngressEnvelope) (runtimeingress.TurnRef, error) {
	_ = ctx
	r.mu.Lock()
	r.envelopes = append(r.envelopes, envelope)
	r.mu.Unlock()
	select {
	case r.notify <- struct{}{}:
	default:
	}
	return runtimeingress.TurnRef{TurnID: "turn-1", SessionID: envelope.ConversationID}, nil
}

func (r *recordingIngress) list() []*runtimeingress.IngressEnvelope {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.envelopes)
}

func makeTestOpusPacket(amp uint16) []byte {
	b := make([]byte, 4)
	binary.BigEndian.PutUint16(b[0:2], 0xBEEF)
	binary.BigEndian.PutUint16(b[2:4], amp)
	return b
}

type fakeVoiceServer struct {
	wsServer   *httptest.Server
	udpConn    net.PacketConn
	udpAddr    *net.UDPAddr
	secretKey  []byte
	cipher     *TransportCipher
	epochKey   []byte
	closeCode  atomic.Int32
	dropAfter  atomic.Bool
	rejectDial atomic.Bool

	mu         sync.Mutex
	clientUDP  net.Addr
	wsConns    []*websocket.Conn
	receivedOp []int
	udpPackets [][]byte
	daveReady  chan struct{}
	udpReady   chan struct{}
	readyOnce  sync.Once
	daveOnce   sync.Once
}

func newFakeVoiceServer(t *testing.T) *fakeVoiceServer {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	epochKey := make([]byte, daveEpochSecretLen)
	if _, err := rand.Read(epochKey); err != nil {
		t.Fatalf("rand.Read epoch: %v", err)
	}
	ciph, err := NewTransportCipher(key)
	if err != nil {
		t.Fatalf("NewTransportCipher: %v", err)
	}
	var lc net.ListenConfig
	udpConn, err := lc.ListenPacket(t.Context(), "udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("ListenPacket: %v", err)
	}
	udpAddr, ok := udpConn.LocalAddr().(*net.UDPAddr)
	if !ok {
		t.Fatalf("expected *net.UDPAddr, got %T", udpConn.LocalAddr())
	}
	srv := &fakeVoiceServer{
		udpConn:   udpConn,
		udpAddr:   udpAddr,
		secretKey: key,
		cipher:    ciph,
		epochKey:  epochKey,
		daveReady: make(chan struct{}),
		udpReady:  make(chan struct{}),
	}

	udpDone := make(chan struct{})
	go func() {
		defer close(udpDone)
		buf := make([]byte, rtpMaxPacketBytes)
		for {
			n, addr, readErr := udpConn.ReadFrom(buf)
			if readErr != nil {
				return
			}
			pkt := slices.Clone(buf[:n])
			if n >= ipDiscoveryPacketBytes && binary.BigEndian.Uint16(pkt[0:2]) == ipDiscoveryTypeRequest {
				resp := make([]byte, ipDiscoveryPacketBytes)
				binary.BigEndian.PutUint16(resp[0:2], ipDiscoveryTypeResponse)
				binary.BigEndian.PutUint16(resp[2:4], ipDiscoveryBodyLength)
				copy(resp[4:8], pkt[4:8])
				udpClient, ok := addr.(*net.UDPAddr)
				if !ok {
					continue
				}
				copy(resp[8:72], udpClient.IP.String())
				binary.BigEndian.PutUint16(resp[72:74], uint16(udpClient.Port))
				srv.mu.Lock()
				srv.clientUDP = addr
				srv.mu.Unlock()
				srv.readyOnce.Do(func() { close(srv.udpReady) })
				_, _ = udpConn.WriteTo(resp, addr)
				continue
			}
			srv.mu.Lock()
			srv.udpPackets = append(srv.udpPackets, pkt)
			srv.mu.Unlock()
		}
	}()

	srv.wsServer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if srv.rejectDial.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		conn, acceptErr := websocket.Accept(w, r, nil)
		if acceptErr != nil {
			return
		}
		srv.mu.Lock()
		srv.wsConns = append(srv.wsConns, conn)
		srv.mu.Unlock()
		defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()

		ctx := r.Context()
		_ = writeTestJSON(ctx, conn, voiceOpHello, voiceHelloPayload{HeartbeatInterval: 60000})

		for {
			msgType, raw, readErr := conn.Read(ctx)
			if readErr != nil {
				return
			}
			if msgType == websocket.MessageBinary {
				if len(raw) > 0 && int(raw[0]) == OpDaveMlsKeyPackage {
					kpInfo, kpErr := ParseKeyPackage(raw)
					if kpErr != nil {
						return
					}
					sealedWelcome, sealErr := SealWelcomeForRecipient(1, srv.epochKey, kpInfo.InitPublicKey)
					if sealErr != nil {
						return
					}
					welcome := make([]byte, 0, 3+2+len(sealedWelcome))
					welcome = binary.BigEndian.AppendUint16(welcome, 2)
					welcome = append(welcome, OpDaveMlsWelcome)
					welcome = binary.BigEndian.AppendUint16(welcome, 7)
					welcome = append(welcome, sealedWelcome...)
					_ = conn.Write(ctx, websocket.MessageBinary, welcome)
				}
				continue
			}
			var env voiceEnvelope
			if err := json.Unmarshal(raw, &env); err != nil {
				return
			}
			srv.mu.Lock()
			srv.receivedOp = append(srv.receivedOp, env.Op)
			srv.mu.Unlock()

			switch env.Op {
			case voiceOpIdentify:
				if code := srv.closeCode.Load(); code != 0 {
					_ = conn.Close(websocket.StatusCode(code), "fatal")
					return
				}
				_ = writeTestJSON(ctx, conn, voiceOpReady, voiceReadyPayload{
					SSRC:  777,
					IP:    srv.udpAddr.IP.String(),
					Port:  srv.udpAddr.Port,
					Modes: []string{TransportModeXChaCha20Poly1305RTPSize},
				})
			case voiceOpResume:
				if code := srv.closeCode.Load(); code != 0 {
					_ = conn.Close(websocket.StatusCode(code), "fatal")
					return
				}
				_ = writeTestJSON(ctx, conn, voiceOpResumed, nil)
			case voiceOpSelectProtocol:
				_ = writeTestJSON(ctx, conn, voiceOpSessionDescription, voiceSessionDescriptionPayload{
					Mode:                TransportModeXChaCha20Poly1305RTPSize,
					SecretKey:           srv.secretKey,
					DAVEProtocolVersion: DAVEMaxProtocolVersion,
				})
				extSender := make([]byte, 0, 3+8)
				extSender = binary.BigEndian.AppendUint16(extSender, 1)
				extSender = append(extSender, OpDaveMlsExternalSender)
				extSender = append(extSender, []byte("ext-key-1")...)
				_ = conn.Write(ctx, websocket.MessageBinary, extSender)
				_ = writeTestJSON(ctx, conn, OpDavePrepareEpoch, voiceDavePrepareEpochPayload{
					Epoch:           1,
					ProtocolVersion: DAVEMaxProtocolVersion,
				})
			case OpDaveTransitionReady:
				_ = writeTestJSON(ctx, conn, OpDaveExecuteTransition, voiceDaveExecuteTransitionPayload{
					TransitionID: 7,
				})
				srv.daveOnce.Do(func() { close(srv.daveReady) })
				if srv.dropAfter.Load() {
					_ = conn.Close(websocket.StatusGoingAway, "drop")
					return
				}
			case voiceOpHeartbeat:
				_ = writeTestJSON(ctx, conn, voiceOpHeartbeatACK, map[string]any{"t": 1})
			}
		}
	}))

	t.Cleanup(func() {
		srv.wsServer.Close()
		_ = udpConn.Close()
		<-udpDone
	})
	return srv
}

func (s *fakeVoiceServer) wsURL() string {
	return "ws" + strings.TrimPrefix(s.wsServer.URL, "http")
}

func (s *fakeVoiceServer) sendSpeaking(ctx context.Context, userID string, ssrc uint32) {
	s.mu.Lock()
	var conn *websocket.Conn
	if len(s.wsConns) > 0 {
		conn = s.wsConns[len(s.wsConns)-1]
	}
	s.mu.Unlock()
	if conn != nil {
		_ = writeTestJSON(ctx, conn, voiceOpSpeaking, voiceSpeakingPayload{
			Speaking: 1,
			SSRC:     ssrc,
			UserID:   userID,
		})
	}
}

func (s *fakeVoiceServer) closeActiveWS(code websocket.StatusCode) {
	s.mu.Lock()
	var conn *websocket.Conn
	if len(s.wsConns) > 0 {
		conn = s.wsConns[len(s.wsConns)-1]
	}
	s.mu.Unlock()
	if conn != nil {
		_ = conn.Close(code, "closed")
	}
}

func (s *fakeVoiceServer) sendUDPPacket(pkt []byte) {
	s.mu.Lock()
	target := s.clientUDP
	s.mu.Unlock()
	if target != nil {
		_, _ = s.udpConn.WriteTo(pkt, target)
	}
}

func (s *fakeVoiceServer) receivedUDPCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.udpPackets)
}

func writeTestJSON(ctx context.Context, conn *websocket.Conn, op int, data any) error {
	raw, err := json.Marshal(voiceSendEnvelope{Op: op, Data: data})
	if err != nil {
		return err
	}
	return conn.Write(ctx, websocket.MessageText, raw)
}

func TestAEADTransportEncryptDecryptAndRejection(t *testing.T) {
	t.Parallel()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	ciph, err := NewTransportCipher(key)
	if err != nil {
		t.Fatalf("NewTransportCipher: %v", err)
	}

	plain := []byte("opus-frame-payload-12345")
	pkt, err := ciph.EncryptRTP(42, 9600, 123456, plain)
	if err != nil {
		t.Fatalf("EncryptRTP: %v", err)
	}
	hdr, got, err := ciph.DecryptRTP(pkt)
	if err != nil {
		t.Fatalf("DecryptRTP: %v", err)
	}
	if hdr.Sequence != 42 || hdr.Timestamp != 9600 || hdr.SSRC != 123456 {
		t.Fatalf("header mismatch: %+v", hdr)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("decrypted = %q, want %q", got, plain)
	}

	tampered := slices.Clone(pkt)
	tampered[len(tampered)-8] ^= 0xFF
	if _, _, err := ciph.DecryptRTP(tampered); !fault.HasCode(err, ErrorCodeTransportFailed) {
		t.Fatalf("tampered packet err = %v, want %s", err, ErrorCodeTransportFailed)
	}

	if _, _, err := ciph.DecryptRTP(pkt[:8]); !fault.HasCode(err, ErrorCodeTransportFailed) {
		t.Fatalf("truncated packet err = %v, want %s", err, ErrorCodeTransportFailed)
	}

	extHdr := make([]byte, 16)
	extHdr[0] = 0x90
	extHdr[1] = rtpPayloadOpus
	binary.BigEndian.PutUint16(extHdr[2:4], 99)
	binary.BigEndian.PutUint32(extHdr[4:8], 1920)
	binary.BigEndian.PutUint32(extHdr[8:12], 555)
	binary.BigEndian.PutUint16(extHdr[12:14], 0xBEDE)
	binary.BigEndian.PutUint16(extHdr[14:16], 1)
	extBodyAndPlain := append([]byte{1, 2, 3, 4}, plain...)
	var nonce [24]byte
	binary.BigEndian.PutUint32(nonce[0:4], 77)
	extPkt := append(slices.Clone(extHdr), ciph.aead.Seal(nil, nonce[:], extBodyAndPlain, extHdr)...)
	extPkt = binary.BigEndian.AppendUint32(extPkt, 77)
	gotExtHdr, gotExtPlain, err := ciph.DecryptRTP(extPkt)
	if err != nil {
		t.Fatalf("DecryptRTP with extension: %v", err)
	}
	if !gotExtHdr.Extension || gotExtHdr.ExtensionWords != 1 || !bytes.Equal(gotExtPlain, plain) {
		t.Fatalf("extension decrypt got (%+v, %q), want %q", gotExtHdr, gotExtPlain, plain)
	}
}

func TestDAVEE2EEFrameEncryptionRatchetAndTransitions(t *testing.T) {
	t.Parallel()
	for _, v := range []uint64{0, 1, 127, 128, 16384, 0xFFFFFFFF} {
		enc := EncodeULEB128(v)
		got, n, err := DecodeULEB128(enc)
		if err != nil || n != len(enc) || got != v {
			t.Fatalf("ULEB128(%d) = (%d, %d, %v)", v, got, n, err)
		}
	}

	sender, err := NewDAVESession("owner-1", "chan-1")
	if err != nil {
		t.Fatalf("NewDAVESession sender: %v", err)
	}
	receiver, err := NewDAVESession("bot-1", "chan-1")
	if err != nil {
		t.Fatalf("NewDAVESession receiver: %v", err)
	}

	if err := receiver.HandleExternalSender([]byte("ext-sender-pub-key")); err != nil {
		t.Fatalf("HandleExternalSender: %v", err)
	}
	senderKP, err := sender.HandlePrepareEpoch(1, DAVEMaxProtocolVersion)
	if err != nil || len(senderKP) < 16 || senderKP[0] != OpDaveMlsKeyPackage {
		t.Fatalf("sender HandlePrepareEpoch = (%d bytes, %v)", len(senderKP), err)
	}
	kp, err := receiver.HandlePrepareEpoch(1, DAVEMaxProtocolVersion)
	if err != nil || len(kp) < 16 || kp[0] != OpDaveMlsKeyPackage {
		t.Fatalf("HandlePrepareEpoch = (%d bytes, %v)", len(kp), err)
	}
	if _, err := receiver.DecryptFrame("owner-1", []byte("cleartext")); !fault.HasCode(err, ErrorCodeDAVEFailed) {
		t.Fatalf("cleartext before epoch activation under required E2EE err = %v, want %s", err, ErrorCodeDAVEFailed)
	}
	proposal := append([]byte{0}, appendTLSVector(nil, senderKP)...)
	commitWelcome, err := receiver.HandleProposals(proposal)
	if err != nil || len(commitWelcome) < 32 || commitWelcome[0] != OpDaveMlsCommitWelcome {
		t.Fatalf("HandleProposals = (%d bytes, %v)", len(commitWelcome), err)
	}
	if err := receiver.HandleAnnounceCommitTransition(10, commitWelcome[1:]); err != nil {
		t.Fatalf("HandleAnnounceCommitTransition: %v", err)
	}
	if err := receiver.HandleExecuteTransition(10); err != nil {
		t.Fatalf("HandleExecuteTransition: %v", err)
	}
	if err := sender.HandleWelcome(10, commitWelcome[1:]); err != nil {
		t.Fatalf("sender HandleWelcome: %v", err)
	}
	if err := sender.HandleExecuteTransition(10); err != nil {
		t.Fatalf("sender HandleExecuteTransition: %v", err)
	}
	if bytes.Contains(commitWelcome, receiver.active.secret) {
		t.Fatal("wire commit/welcome must not expose plaintext epoch secret")
	}

	if receiver.ProtocolVersion() != DAVEMaxProtocolVersion || receiver.Epoch() != 1 {
		t.Fatalf("receiver state = (v=%d, epoch=%d), want (1, 1)", receiver.ProtocolVersion(), receiver.Epoch())
	}

	opusFrame := []byte{0xAA, 0xBB, 0xCC, 0xDD, 0xEE, 0xFF}
	encrypted, err := sender.EncryptFrame(opusFrame)
	if err != nil {
		t.Fatalf("EncryptFrame: %v", err)
	}
	if len(encrypted) < 4 || encrypted[len(encrypted)-2] != daveMagic0 || encrypted[len(encrypted)-1] != daveMagic1 {
		t.Fatalf("missing 0xFAFA magic marker in %x", encrypted)
	}

	forgedHighGenNonce := EncodeULEB128(uint64(64 << daveGenerationShift))
	forgedTag := make([]byte, daveTagLen)
	forgedSuppLen := len(forgedTag) + len(forgedHighGenNonce) + 3
	forgedFrame := append(slices.Clone(opusFrame), forgedTag...)
	forgedFrame = append(forgedFrame, forgedHighGenNonce...)
	forgedFrame = append(forgedFrame, byte(forgedSuppLen), daveMagic0, daveMagic1)
	if _, err := receiver.DecryptFrame("owner-1", forgedFrame); !fault.HasCode(err, ErrorCodeDAVEFailed) {
		t.Fatalf("forged high-generation packet err = %v, want %s", err, ErrorCodeDAVEFailed)
	}

	decrypted, err := receiver.DecryptFrame("owner-1", encrypted)
	if err != nil {
		t.Fatalf("DecryptFrame after forged high-generation packet: %v", err)
	}
	if !bytes.Equal(decrypted, opusFrame) {
		t.Fatalf("decrypted = %x, want %x", decrypted, opusFrame)
	}

	if _, err := receiver.DecryptFrame("owner-1", opusFrame); !fault.HasCode(err, ErrorCodeDAVEFailed) {
		t.Fatalf("plaintext frame in active DAVE epoch err = %v, want %s", err, ErrorCodeDAVEFailed)
	}
	tampered := slices.Clone(encrypted)
	tampered[0] ^= 0x01
	if _, err := receiver.DecryptFrame("owner-1", tampered); !fault.HasCode(err, ErrorCodeDAVEFailed) {
		t.Fatalf("tampered DAVE frame err = %v, want %s", err, ErrorCodeDAVEFailed)
	}

	silenceOut, err := receiver.DecryptFrame("owner-1", daveOpusSilence)
	if err != nil || !bytes.Equal(silenceOut, daveOpusSilence) {
		t.Fatalf("opus silence passthrough = (%x, %v)", silenceOut, err)
	}

	codecFrame := []byte{0x01, 0x02, 0x10, 0x20, 0x30, 0x40, 0x03, 0x04}
	encRanges, err := sender.EncryptFrameWithRanges(codecFrame, []UnencryptedRange{
		{Offset: 0, Length: 2},
		{Offset: 6, Length: 2},
	})
	if err != nil {
		t.Fatalf("EncryptFrameWithRanges: %v", err)
	}
	if encRanges[0] != 0x01 || encRanges[1] != 0x02 || encRanges[6] != 0x03 || encRanges[7] != 0x04 {
		t.Fatalf("unencrypted ranges were altered: %x", encRanges[:8])
	}
	decRanges, err := receiver.DecryptFrame("owner-1", encRanges)
	if err != nil || !bytes.Equal(decRanges, codecFrame) {
		t.Fatalf("DecryptFrame with ranges = (%x, %v), want %x", decRanges, err, codecFrame)
	}

	ratchet, err := newDAVEKeyRatchet(make([]byte, 32), "owner-1")
	if err != nil {
		t.Fatalf("newDAVEKeyRatchet: %v", err)
	}
	if _, err := ratchet.KeyForGeneration(6); err != nil {
		t.Fatalf("KeyForGeneration(6): %v", err)
	}
	if _, err := ratchet.KeyForGeneration(0); !fault.HasCode(err, ErrorCodeDAVEFailed) {
		t.Fatalf("expired generation err = %v, want %s", err, ErrorCodeDAVEFailed)
	}
	if _, err := ratchet.KeyForGeneration(200); !fault.HasCode(err, ErrorCodeDAVEFailed) {
		t.Fatalf("leap generation err = %v, want %s", err, ErrorCodeDAVEFailed)
	}
}

func TestSSRCTrackerRemapSpoofAndReset(t *testing.T) {
	t.Parallel()
	tracker, err := NewSSRCTracker("owner-42")
	if err != nil {
		t.Fatalf("NewSSRCTracker: %v", err)
	}
	if tracker.IsOwnerSSRC(100) {
		t.Fatal("unbound SSRC must not match owner")
	}
	tracker.Bind("other-user", 200)
	if tracker.IsOwnerSSRC(200) {
		t.Fatal("other user SSRC must not match owner")
	}
	tracker.Bind("owner-42", 100)
	if !tracker.IsOwnerSSRC(100) {
		t.Fatal("bound owner SSRC must match")
	}
	tracker.Bind("owner-42", 101)
	if tracker.IsOwnerSSRC(100) {
		t.Fatal("previous owner SSRC must be invalidated after remap")
	}
	if !tracker.IsOwnerSSRC(101) {
		t.Fatal("remapped owner SSRC must match")
	}
	tracker.Bind("spoof-user", 101)
	if tracker.IsOwnerSSRC(101) {
		t.Fatal("reassigned SSRC must no longer belong to owner")
	}
	tracker.Bind("owner-42", 102)
	tracker.Reset()
	if tracker.IsOwnerSSRC(102) {
		t.Fatal("Reset must clear owner SSRC bindings")
	}
}

func TestJitterBufferOrderingGapsAndOverflow(t *testing.T) {
	t.Parallel()
	t.Run("default 200ms wraparound without slot collision", func(t *testing.T) {
		t.Parallel()
		jb := NewJitterBuffer(200 * time.Millisecond)
		if jb.Capacity() != 10 {
			t.Fatalf("Capacity = %d, want 10", jb.Capacity())
		}
		now := time.Now()
		for _, seq := range []uint16{65534, 4, 65535, 3, 0, 2, 1} {
			jb.Push(seq, speech.AudioFrame{PCM16: []byte{byte(seq), 1}, Timestamp: now})
		}
		var seqs []uint32
		for {
			f, ok := jb.PopReady(now)
			if !ok {
				break
			}
			seqs = append(seqs, f.Seq)
			if f.Gap {
				t.Fatalf("unexpected gap on contiguous wraparound seq %d", f.Seq)
			}
		}
		if !slices.Equal(seqs, []uint32{65534, 65535, 0, 1, 2, 3, 4}) {
			t.Fatalf("popped seqs = %v, want [65534 65535 0 1 2 3 4]", seqs)
		}
	})

	t.Run("PopReady holds out-of-order frame until missing seq arrives", func(t *testing.T) {
		t.Parallel()
		jb := NewJitterBuffer(200 * time.Millisecond)
		t0 := time.Now()
		jb.Push(1, speech.AudioFrame{PCM16: []byte{1, 0}, Timestamp: t0})
		f1, ok := jb.PopReady(t0)
		if !ok || f1.Seq != 1 || f1.Gap {
			t.Fatalf("first PopReady = (%+v, %v)", f1, ok)
		}
		jb.Push(3, speech.AudioFrame{PCM16: []byte{3, 0}, Timestamp: t0})
		if _, ok := jb.PopReady(t0); ok {
			t.Fatal("PopReady must hold seq=3 while seq=2 is still within jitter window")
		}
		jb.Push(2, speech.AudioFrame{PCM16: []byte{2, 0}, Timestamp: t0})
		f2, ok2 := jb.PopReady(t0)
		f3, ok3 := jb.PopReady(t0)
		if !ok2 || !ok3 || f2.Seq != 2 || f3.Seq != 3 || f2.Gap || f3.Gap {
			t.Fatalf("reordered PopReady = (%+v,%v) (%+v,%v)", f2, ok2, f3, ok3)
		}
	})

	jb := NewJitterBuffer(80 * time.Millisecond)
	if jb.Capacity() != 4 {
		t.Fatalf("Capacity = %d, want 4", jb.Capacity())
	}

	jb.Push(65535, speech.AudioFrame{PCM16: []byte{1, 2}})
	jb.Push(1, speech.AudioFrame{PCM16: []byte{5, 6}})
	jb.Push(0, speech.AudioFrame{PCM16: []byte{3, 4}})

	var seqs []uint32
	for {
		f, ok := jb.Pop()
		if !ok {
			break
		}
		seqs = append(seqs, f.Seq)
		if f.Gap {
			t.Fatalf("unexpected gap on contiguous wrap-around seq %d", f.Seq)
		}
	}
	if !slices.Equal(seqs, []uint32{65535, 0, 1}) {
		t.Fatalf("popped seqs = %v, want [65535 0 1]", seqs)
	}

	jb.Flush()
	jb.Push(10, speech.AudioFrame{PCM16: []byte{1, 2}})
	jb.Push(12, speech.AudioFrame{PCM16: []byte{3, 4}})
	f1, ok1 := jb.Pop()
	f2, ok2 := jb.Pop()
	if !ok1 || !ok2 || f1.Seq != 10 || f2.Seq != 12 || !f2.Gap {
		t.Fatalf("loss gap check failed: f1=(%+v,%v) f2=(%+v,%v)", f1, ok1, f2, ok2)
	}

	jb.Flush()
	for i := range uint16(10) {
		jb.Push(100+i, speech.AudioFrame{PCM16: []byte{byte(i), 0}})
	}
	firstAfterOverflow, ok := jb.Pop()
	if !ok || !firstAfterOverflow.Gap {
		t.Fatalf("overflow did not mark Gap=true: (%+v, %v)", firstAfterOverflow, ok)
	}
	if stats := jb.Stats(); stats.DroppedOverflow == 0 || stats.GapsObserved == 0 {
		t.Fatalf("expected overflow & gap stats > 0, got %+v", stats)
	}
}

func TestUtteranceDetectorVADFinalizationAndWAV(t *testing.T) {
	t.Parallel()
	det := NewUtteranceDetector(&VADConfig{
		SampleRate:           speech.OpusSampleRate,
		Channels:             speech.OpusChannels,
		EnergyThresholdRMS:   500,
		UtteranceSilence:     60 * time.Millisecond,
		MaxUtteranceDuration: 5 * time.Second,
		MinSpeechFrames:      3,
	})

	loud := make([]int16, speech.OpusFrameSamples*speech.OpusChannels)
	for i := range loud {
		loud[i] = 8000
	}
	quiet := make([]int16, speech.OpusFrameSamples*speech.OpusChannels)
	loudBytes := int16SliceToLEBytes(loud)
	quietBytes := int16SliceToLEBytes(quiet)

	for range 4 {
		active, out, done := det.ProcessFrame(speech.AudioFrame{PCM16: loudBytes})
		if !active || done || len(out) != 0 {
			t.Fatalf("during speech got (active=%v, done=%v, len=%d)", active, done, len(out))
		}
	}
	for i := range 2 {
		_, _, done := det.ProcessFrame(speech.AudioFrame{PCM16: quietBytes})
		if done {
			t.Fatalf("premature finalize at silence frame %d", i)
		}
	}
	_, finalized, done := det.ProcessFrame(speech.AudioFrame{PCM16: quietBytes})
	if !done || len(finalized) == 0 {
		t.Fatalf("expected finalized utterance after utterance_silence, got (done=%v, len=%d)", done, len(finalized))
	}

	wavBytes, err := EncodePCM16ToWAV(finalized, speech.OpusSampleRate, speech.OpusChannels)
	if err != nil {
		t.Fatalf("EncodePCM16ToWAV: %v", err)
	}
	pcm, sr, ch, err := DecodeWAVToPCM16(wavBytes)
	if err != nil || sr != speech.OpusSampleRate || ch != speech.OpusChannels || len(pcm) != len(finalized)/2 {
		t.Fatalf("DecodeWAVToPCM16 = (len=%d, sr=%d, ch=%d, err=%v)", len(pcm), sr, ch, err)
	}
	resampled := ResamplePCM16To48kStereo(pcm[:480], 24000, 1)
	if len(resampled) != 480*2*2 {
		t.Fatalf("ResamplePCM16To48kStereo len = %d, want %d", len(resampled), 480*2*2)
	}
}

func TestSessionPreDecodeOwnerSSRCIsolationAndDAVEHandshake(t *testing.T) {
	srv := newFakeVoiceServer(t)
	factory := &testCodecFactory{}
	stt := &recordingSTT{text: "check my calendar"}
	ing := newRecordingIngress()

	var indMu sync.Mutex
	var indicators []bool

	liveCfg := speech.Default().DiscordLive
	liveCfg.Enabled = true
	liveCfg.AllowedGuildIDs = []string{"guild-1"}
	liveCfg.AllowedChannelIDs = []string{"voice-chan-1"}
	liveCfg.UtteranceSilence = configkit.Duration(60 * time.Millisecond)
	liveCfg.SilenceTimeout = configkit.Duration(30 * time.Second)
	liveCfg.MaxSessionDuration = configkit.Duration(time.Hour)

	mgr := NewManager(&liveCfg, slog.New(slog.DiscardHandler))
	info, err := mgr.Join(t.Context(), &SessionDeps{
		AccountName:      "main",
		GuildID:          "guild-1",
		ChannelID:        "voice-chan-1",
		TextChannelID:    "text-chan-1",
		OwnerUserID:      "owner-1",
		BotUserID:        "bot-1",
		GatewaySessionID: "gw-sess-1",
		Token:            "voice-token",
		Endpoint:         srv.wsURL(),
		VoiceNotesConfig: speech.Default().VoiceNotes,
		TTSConfig:        speech.Default().TTS,
		CodecFactory:     factory,
		STT:              stt,
		Ingress:          ing,
		OnIndicator: func(active bool, textChannelID, guildID, channelID string) {
			_ = textChannelID
			_ = guildID
			_ = channelID
			indMu.Lock()
			indicators = append(indicators, active)
			indMu.Unlock()
		},
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("mgr.Join: %v", err)
	}
	if info.Status != "joined" || info.GuildID != "guild-1" || info.ChannelID != "voice-chan-1" {
		t.Fatalf("Join info = %+v", info)
	}
	defer mgr.CloseAll("test_cleanup")

	select {
	case <-srv.daveReady:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for DAVE epoch activation")
	}
	select {
	case <-srv.udpReady:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for UDP discovery")
	}

	sess, ok := mgr.Session("guild-1")
	if !ok {
		t.Fatal("active session not found in manager")
	}

	ownerDAVE, err := NewDAVESession("owner-1", "voice-chan-1")
	if err != nil {
		t.Fatalf("NewDAVESession owner: %v", err)
	}
	if err := ownerDAVE.ActivateEpochForPeer(1, srv.epochKey); err != nil {
		t.Fatalf("ActivateEpochForPeer owner: %v", err)
	}
	otherDAVE, err := NewDAVESession("guest-9", "voice-chan-1")
	if err != nil {
		t.Fatalf("NewDAVESession guest: %v", err)
	}
	if err := otherDAVE.ActivateEpochForPeer(1, srv.epochKey); err != nil {
		t.Fatalf("ActivateEpochForPeer guest: %v", err)
	}

	srv.sendSpeaking(t.Context(), "guest-9", 9001)
	waitUntil(t, 2*time.Second, func() bool {
		uid, bound := sess.SSRCs().UserForSSRC(9001)
		return bound && uid == "guest-9"
	})

	for seq := range uint16(6) {
		daveFrame, encErr := otherDAVE.EncryptFrame(makeTestOpusPacket(9000))
		if encErr != nil {
			t.Fatalf("otherDAVE.EncryptFrame: %v", encErr)
		}
		pkt, rtpErr := srv.cipher.EncryptRTP(seq, uint32(seq)*960, 9001, daveFrame)
		if rtpErr != nil {
			t.Fatalf("EncryptRTP guest: %v", rtpErr)
		}
		srv.sendUDPPacket(pkt)

		spoofPkt, spoofErr := srv.cipher.EncryptRTP(seq, uint32(seq)*960, 9999, daveFrame)
		if spoofErr != nil {
			t.Fatalf("EncryptRTP spoof: %v", spoofErr)
		}
		srv.sendUDPPacket(spoofPkt)
	}

	waitUntil(t, 2*time.Second, func() bool {
		return sess.Metrics().PacketsDroppedNonOwner >= 12
	})
	if m := sess.Metrics(); m.PacketsDecrypted != 0 || m.FramesDecoded != 0 || factory.decodeCalls() != 0 || stt.callCount() != 0 {
		t.Fatalf("non-owner/spoofed packets leaked past pre-decode filter: metrics=%+v decodeCalls=%d sttCalls=%d", m, factory.decodeCalls(), stt.callCount())
	}

	srv.sendSpeaking(t.Context(), "owner-1", 5001)
	waitUntil(t, 2*time.Second, func() bool {
		return sess.SSRCs().IsOwnerSSRC(5001)
	})

	srv.sendSpeaking(t.Context(), "owner-1", 5002)
	waitUntil(t, 2*time.Second, func() bool {
		return sess.SSRCs().IsOwnerSSRC(5002) && !sess.SSRCs().IsOwnerSSRC(5001)
	})

	oldOwnerFrame, err := ownerDAVE.EncryptFrame(makeTestOpusPacket(9000))
	if err != nil {
		t.Fatalf("ownerDAVE.EncryptFrame old: %v", err)
	}
	oldPkt, err := srv.cipher.EncryptRTP(1, 960, 5001, oldOwnerFrame)
	if err != nil {
		t.Fatalf("EncryptRTP old owner: %v", err)
	}
	srv.sendUDPPacket(oldPkt)
	waitUntil(t, 2*time.Second, func() bool {
		return sess.Metrics().PacketsDroppedNonOwner >= 13
	})
	if m := sess.Metrics(); m.PacketsDecrypted != 0 || factory.decodeCalls() != 0 {
		t.Fatalf("stale remapped owner SSRC was not dropped before decode: metrics=%+v", m)
	}

	for seq := uint16(10); seq < 15; seq++ {
		f, encErr := ownerDAVE.EncryptFrame(makeTestOpusPacket(8000))
		if encErr != nil {
			t.Fatalf("ownerDAVE.EncryptFrame loud: %v", encErr)
		}
		pkt, rtpErr := srv.cipher.EncryptRTP(seq, uint32(seq)*960, 5002, f)
		if rtpErr != nil {
			t.Fatalf("EncryptRTP loud: %v", rtpErr)
		}
		srv.sendUDPPacket(pkt)
	}
	for seq := uint16(15); seq < 19; seq++ {
		f, encErr := ownerDAVE.EncryptFrame(makeTestOpusPacket(10))
		if encErr != nil {
			t.Fatalf("ownerDAVE.EncryptFrame silence: %v", encErr)
		}
		pkt, rtpErr := srv.cipher.EncryptRTP(seq, uint32(seq)*960, 5002, f)
		if rtpErr != nil {
			t.Fatalf("EncryptRTP silence: %v", rtpErr)
		}
		srv.sendUDPPacket(pkt)
	}

	select {
	case <-ing.notify:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for finalized owner utterance submission (metrics=%+v)", sess.Metrics())
	}

	envs := ing.list()
	if len(envs) != 1 || len(envs[0].Parts) != 1 {
		t.Fatalf("submitted envelopes = %d, want 1", len(envs))
	}
	wantPrefix := runtimeingress.SessionKey(envs[0].AgentID, envs[0].Source, "")
	if !strings.HasPrefix(envs[0].ConversationID, wantPrefix) {
		t.Fatalf("ConversationID = %q, want prefix %q", envs[0].ConversationID, wantPrefix)
	}
	part := envs[0].Parts[0]
	if part.Source != runtimeingress.PartSourceVoiceTranscript || part.Text != "check my calendar" {
		t.Fatalf("part = %+v, want PartSourceVoiceTranscript + transcript", part)
	}
	var audioRef speech.AudioRef
	if err := json.Unmarshal(part.Audio, &audioRef); err != nil || audioRef.Trust != "derived_untrusted" || audioRef.Kind != speech.PartKindAudioRef {
		t.Fatalf("audioRef = %+v (err=%v)", audioRef, err)
	}

	leave1, err := mgr.Leave("guild-1")
	if err != nil || leave1.Status != "left" {
		t.Fatalf("first Leave = (%+v, %v), want left", leave1, err)
	}
	leave2, err := mgr.Leave("guild-1")
	if err != nil || leave2.Status != "not_joined" {
		t.Fatalf("second Leave = (%+v, %v), want idempotent not_joined", leave2, err)
	}
	if !factory.allClosed() {
		t.Fatal("opus encoder/decoder handles were not closed on leave")
	}

	indMu.Lock()
	gotIndicators := slices.Clone(indicators)
	indMu.Unlock()
	if !slices.Equal(gotIndicators, []bool{true, false}) {
		t.Fatalf("indicators = %v, want [true false]", gotIndicators)
	}
}

func TestSessionBargeInCancelsPlaybackAndFlushesQueue(t *testing.T) {
	srv := newFakeVoiceServer(t)
	factory := &testCodecFactory{}

	liveCfg := speech.Default().DiscordLive
	liveCfg.Enabled = true
	liveCfg.AllowedGuildIDs = []string{"guild-barge"}
	liveCfg.AllowedChannelIDs = []string{"chan-barge"}
	liveCfg.SilenceTimeout = configkit.Duration(30 * time.Second)
	liveCfg.MaxSessionDuration = configkit.Duration(time.Hour)

	sess, err := StartSession(t.Context(), &SessionDeps{
		GuildID:          "guild-barge",
		ChannelID:        "chan-barge",
		OwnerUserID:      "owner-1",
		BotUserID:        "bot-1",
		GatewaySessionID: "gw-barge",
		Token:            "voice-token",
		Endpoint:         srv.wsURL(),
		LiveConfig:       liveCfg,
		VoiceNotesConfig: speech.Default().VoiceNotes,
		TTSConfig:        speech.Default().TTS,
		CodecFactory:     factory,
		Logger:           slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	defer sess.Close("cleanup")

	select {
	case <-srv.daveReady:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for DAVE")
	}
	select {
	case <-srv.udpReady:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for UDP")
	}

	ownerDAVE, err := NewDAVESession("owner-1", "chan-barge")
	if err != nil {
		t.Fatalf("NewDAVESession: %v", err)
	}
	if err := ownerDAVE.ActivateEpochForPeer(1, srv.epochKey); err != nil {
		t.Fatalf("ActivateEpochForPeer: %v", err)
	}
	srv.sendSpeaking(t.Context(), "owner-1", 6001)
	waitUntil(t, 2*time.Second, func() bool {
		return sess.SSRCs().IsOwnerSSRC(6001)
	})

	longPCM := make([]int16, speech.OpusSampleRate*speech.OpusChannels*2)
	playErrCh := make(chan error, 1)
	go func() {
		playErrCh <- sess.PlayPCM16(t.Context(), longPCM)
	}()

	waitUntil(t, 2*time.Second, func() bool {
		return sess.Metrics().PlaybackFramesSent >= 1 && srv.receivedUDPCount() >= 1
	})

	loudFrame, err := ownerDAVE.EncryptFrame(makeTestOpusPacket(9000))
	if err != nil {
		t.Fatalf("EncryptFrame: %v", err)
	}
	pkt, err := srv.cipher.EncryptRTP(1, 960, 6001, loudFrame)
	if err != nil {
		t.Fatalf("EncryptRTP: %v", err)
	}
	srv.sendUDPPacket(pkt)

	select {
	case playErr := <-playErrCh:
		if !errors.Is(playErr, context.Canceled) {
			t.Fatalf("PlayPCM16 err = %v, want context.Canceled on barge-in", playErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for barge-in cancellation")
	}

	if sess.Metrics().BargeIns < 1 {
		t.Fatalf("BargeIns = %d, want >= 1", sess.Metrics().BargeIns)
	}
}

func TestSessionDeterministicTeardownTriggersAndLeakChecks(t *testing.T) {
	cases := []struct {
		name       string
		wantReason string
		setup      func(t *testing.T, srv *fakeVoiceServer, cfg *speech.DiscordLiveConfig)
		trigger    func(t *testing.T, srv *fakeVoiceServer, mgr *Manager, sess *Session)
	}{
		{
			name:       "owner disconnect",
			wantReason: "owner_disconnected",
			trigger: func(t *testing.T, srv *fakeVoiceServer, mgr *Manager, sess *Session) {
				_ = srv
				_ = sess
				mgr.NotifyVoiceStateUpdate("guild-td", "owner-1", "")
			},
		},
		{
			name:       "silence timeout",
			wantReason: "silence_timeout",
			setup: func(t *testing.T, srv *fakeVoiceServer, cfg *speech.DiscordLiveConfig) {
				_ = srv
				cfg.SilenceTimeout = configkit.Duration(80 * time.Millisecond)
			},
			trigger: func(t *testing.T, srv *fakeVoiceServer, mgr *Manager, sess *Session) {
				_ = srv
				_ = mgr
				_ = sess
			},
		},
		{
			name:       "max session duration",
			wantReason: "max_session_duration",
			setup: func(t *testing.T, srv *fakeVoiceServer, cfg *speech.DiscordLiveConfig) {
				_ = srv
				cfg.SilenceTimeout = configkit.Duration(10 * time.Second)
				cfg.MaxSessionDuration = configkit.Duration(100 * time.Millisecond)
			},
			trigger: func(t *testing.T, srv *fakeVoiceServer, mgr *Manager, sess *Session) {
				_ = srv
				_ = mgr
				_ = sess
			},
		},
		{
			name:       "permission loss close code",
			wantReason: "permission_lost",
			trigger: func(t *testing.T, srv *fakeVoiceServer, mgr *Manager, sess *Session) {
				_ = mgr
				_ = sess
				srv.closeActiveWS(websocket.StatusCode(voiceCloseDisconnected))
			},
		},
		{
			name:       "reconnect budget exhausted",
			wantReason: "reconnect_budget_exhausted",
			setup: func(t *testing.T, srv *fakeVoiceServer, cfg *speech.DiscordLiveConfig) {
				_ = srv
				cfg.MaxReconnectTime = configkit.Duration(150 * time.Millisecond)
			},
			trigger: func(t *testing.T, srv *fakeVoiceServer, mgr *Manager, sess *Session) {
				_ = mgr
				_ = sess
				srv.rejectDial.Store(true)
				srv.closeActiveWS(websocket.StatusGoingAway)
			},
		},
		{
			name:       "server shutdown",
			wantReason: "shutdown",
			trigger: func(t *testing.T, srv *fakeVoiceServer, mgr *Manager, sess *Session) {
				_ = srv
				_ = sess
				mgr.CloseAll("shutdown")
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runtime.GC()
			baseGoroutines := runtime.NumGoroutine()

			srv := newFakeVoiceServer(t)
			factory := &testCodecFactory{}
			liveCfg := speech.Default().DiscordLive
			liveCfg.Enabled = true
			liveCfg.AllowedGuildIDs = []string{"guild-td"}
			liveCfg.AllowedChannelIDs = []string{"chan-td"}
			liveCfg.SilenceTimeout = configkit.Duration(10 * time.Second)
			liveCfg.MaxSessionDuration = configkit.Duration(time.Hour)
			liveCfg.MaxReconnectTime = configkit.Duration(2 * time.Minute)
			if tc.setup != nil {
				tc.setup(t, srv, &liveCfg)
			}

			mgr := NewManager(&liveCfg, slog.New(slog.DiscardHandler))
			_, err := mgr.Join(t.Context(), &SessionDeps{
				GuildID:          "guild-td",
				ChannelID:        "chan-td",
				OwnerUserID:      "owner-1",
				BotUserID:        "bot-1",
				GatewaySessionID: "gw-td",
				Token:            "voice-token",
				Endpoint:         srv.wsURL(),
				VoiceNotesConfig: speech.Default().VoiceNotes,
				TTSConfig:        speech.Default().TTS,
				CodecFactory:     factory,
				Logger:           slog.New(slog.DiscardHandler),
			})
			if err != nil {
				t.Fatalf("mgr.Join: %v", err)
			}
			select {
			case <-srv.daveReady:
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for DAVE")
			}
			sess, ok := mgr.Session("guild-td")
			if !ok {
				t.Fatal("session missing from manager")
			}

			tc.trigger(t, srv, mgr, sess)

			select {
			case <-sess.Done():
			case <-time.After(5 * time.Second):
				t.Fatalf("timed out waiting for session teardown (%s)", tc.name)
			}
			if got := sess.CloseReason(); got != tc.wantReason {
				t.Fatalf("CloseReason = %q, want %q", got, tc.wantReason)
			}
			if !factory.allClosed() {
				t.Fatal("codec handles leaked after teardown")
			}
			if mgr.ActiveCount() != 0 {
				t.Fatalf("ActiveCount = %d, want 0", mgr.ActiveCount())
			}
			sess.Close("idempotent_repeat")

			waitUntil(t, 2*time.Second, func() bool {
				return runtime.NumGoroutine() <= baseGoroutines+6
			})
		})
	}
}

func TestManagerAllowlistValidation(t *testing.T) {
	t.Parallel()
	liveCfg := speech.Default().DiscordLive
	liveCfg.Enabled = true
	liveCfg.AllowedGuildIDs = []string{"g1"}
	liveCfg.AllowedChannelIDs = []string{"c1"}
	mgr := NewManager(&liveCfg, slog.New(slog.DiscardHandler))

	if err := mgr.ValidateTarget("g2", "c1"); !fault.HasCode(err, ErrorCodeNotAllowed) {
		t.Fatalf("disallowed guild err = %v, want %s", err, ErrorCodeNotAllowed)
	}
	if err := mgr.ValidateTarget("g1", "c2"); !fault.HasCode(err, ErrorCodeNotAllowed) {
		t.Fatalf("disallowed channel err = %v, want %s", err, ErrorCodeNotAllowed)
	}
	if err := mgr.ValidateTarget("g1", "c1"); err != nil {
		t.Fatalf("allowed target err = %v", err)
	}
}

func TestNormalizeVoiceEndpointTransportSecurity(t *testing.T) {
	t.Parallel()
	if _, err := normalizeVoiceEndpoint("ws://voice.discord.gg"); !fault.HasCode(err, ErrorCodeGatewayFailed) {
		t.Fatalf("non-loopback ws:// err = %v, want %s", err, ErrorCodeGatewayFailed)
	}
	if _, err := normalizeVoiceEndpoint("wss://user:pass@voice.discord.gg"); !fault.HasCode(err, ErrorCodeGatewayFailed) {
		t.Fatalf("embedded credentials err = %v, want %s", err, ErrorCodeGatewayFailed)
	}
	got, err := normalizeVoiceEndpoint("ws://127.0.0.1:8080")
	if err != nil || !strings.Contains(got, "v=8") {
		t.Fatalf("loopback ws:// = (%q, %v)", got, err)
	}
	gotWSS, err := normalizeVoiceEndpoint("voice.discord.gg:443")
	if err != nil || !strings.HasPrefix(gotWSS, "wss://") || !strings.Contains(gotWSS, "v=8") {
		t.Fatalf("wss endpoint = (%q, %v)", gotWSS, err)
	}
}

func TestSessionReconnectResumeProtocol(t *testing.T) {
	srv := newFakeVoiceServer(t)
	factory := &testCodecFactory{}
	liveCfg := speech.Default().DiscordLive
	liveCfg.Enabled = true
	liveCfg.AllowedGuildIDs = []string{"guild-res"}
	liveCfg.AllowedChannelIDs = []string{"chan-res"}
	liveCfg.SilenceTimeout = configkit.Duration(30 * time.Second)
	liveCfg.MaxSessionDuration = configkit.Duration(time.Hour)
	liveCfg.MaxReconnectTime = configkit.Duration(10 * time.Second)

	sess, err := StartSession(t.Context(), &SessionDeps{
		GuildID:          "guild-res",
		ChannelID:        "chan-res",
		OwnerUserID:      "owner-1",
		BotUserID:        "bot-1",
		GatewaySessionID: "gw-res",
		Token:            "voice-token",
		Endpoint:         srv.wsURL(),
		LiveConfig:       liveCfg,
		VoiceNotesConfig: speech.Default().VoiceNotes,
		TTSConfig:        speech.Default().TTS,
		CodecFactory:     factory,
		Logger:           slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	defer sess.Close("cleanup")

	select {
	case <-srv.daveReady:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for initial DAVE")
	}

	srv.closeActiveWS(websocket.StatusGoingAway)

	waitUntil(t, 5*time.Second, func() bool {
		return sess.Metrics().Reconnects >= 1
	})
	srv.mu.Lock()
	sawResume := slices.Contains(srv.receivedOp, voiceOpResume)
	srv.mu.Unlock()
	if !sawResume {
		t.Fatal("expected Op 7 RESUME on reconnect")
	}
	sess.transportMu.RLock()
	resumedSSRC := sess.gateway.localSSRC
	sess.transportMu.RUnlock()
	if resumedSSRC != 777 {
		t.Fatalf("resumed gateway localSSRC = %d, want 777", resumedSSRC)
	}
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not satisfied before timeout")
}
