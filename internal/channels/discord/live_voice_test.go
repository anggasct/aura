package discord

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	coderws "github.com/coder/websocket"
	"golang.org/x/net/websocket"

	discordvoice "github.com/anggasct/aura/internal/channels/discord/voice"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/speech"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

type testLiveEncoder struct{ closed atomic.Bool }

func (e *testLiveEncoder) Encode(pcm16 []int16, dst []byte) (int, error) {
	_ = pcm16
	if len(dst) < 4 {
		return 0, fault.New(speech.ErrorCodeInvalidArgument, "dst too small")
	}
	copy(dst[:4], []byte{0xBE, 0xEF, 0x00, 0x01})
	return 4, nil
}

func (e *testLiveEncoder) Close() error {
	e.closed.Store(true)
	return nil
}

type testLiveDecoder struct{ closed atomic.Bool }

func (d *testLiveDecoder) Decode(packet []byte, dst []int16) (int, error) {
	_ = packet
	return min(len(dst)/speech.OpusChannels, speech.OpusFrameSamples), nil
}

func (d *testLiveDecoder) Close() error {
	d.closed.Store(true)
	return nil
}

type testLiveCodecFactory struct{}

func (testLiveCodecFactory) NewEncoder(sampleRate, channels int) (speech.OpusEncoder, error) {
	_ = sampleRate
	_ = channels
	return &testLiveEncoder{}, nil
}

func (testLiveCodecFactory) NewDecoder(sampleRate, channels int) (speech.OpusDecoder, error) {
	_ = sampleRate
	_ = channels
	return &testLiveDecoder{}, nil
}

func startFakeDiscordVoiceEndpoint(t *testing.T) (wsURL string, closeFn func()) {
	t.Helper()
	secretKey := make([]byte, 32)
	if _, err := rand.Read(secretKey); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	var lc net.ListenConfig
	udpConn, err := lc.ListenPacket(t.Context(), "udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("ListenPacket: %v", err)
	}
	udpAddr, ok := udpConn.LocalAddr().(*net.UDPAddr)
	if !ok {
		t.Fatalf("unexpected udp addr type %T", udpConn.LocalAddr())
	}
	udpDone := make(chan struct{})
	go func() {
		defer close(udpDone)
		buf := make([]byte, 4096)
		for {
			n, addr, readErr := udpConn.ReadFrom(buf)
			if readErr != nil {
				return
			}
			if n >= 74 && binary.BigEndian.Uint16(buf[0:2]) == 1 {
				resp := make([]byte, 74)
				binary.BigEndian.PutUint16(resp[0:2], 2)
				binary.BigEndian.PutUint16(resp[2:4], 70)
				copy(resp[4:8], buf[4:8])
				clientAddr, isUDP := addr.(*net.UDPAddr)
				if !isUDP {
					continue
				}
				copy(resp[8:72], clientAddr.IP.String())
				binary.BigEndian.PutUint16(resp[72:74], uint16(clientAddr.Port))
				_, _ = udpConn.WriteTo(resp, addr)
			}
		}
	}()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, acceptErr := coderws.Accept(w, r, nil)
		if acceptErr != nil {
			return
		}
		defer func() { _ = conn.Close(coderws.StatusNormalClosure, "") }()
		ctx := r.Context()
		writeFrame := func(op int, d any) {
			raw, _ := json.Marshal(map[string]any{"op": op, "d": d})
			_ = conn.Write(ctx, coderws.MessageText, raw)
		}
		writeFrame(8, map[string]any{"heartbeat_interval": 60000})
		for {
			msgType, raw, readErr := conn.Read(ctx)
			if readErr != nil {
				return
			}
			if msgType != coderws.MessageText {
				continue
			}
			var env struct {
				Op int `json:"op"`
			}
			if err := json.Unmarshal(raw, &env); err != nil {
				return
			}
			switch env.Op {
			case 0:
				writeFrame(2, map[string]any{
					"ssrc":  4242,
					"ip":    udpAddr.IP.String(),
					"port":  udpAddr.Port,
					"modes": []string{discordvoice.TransportModeXChaCha20Poly1305RTPSize},
				})
			case 1:
				writeFrame(4, map[string]any{
					"mode":                  discordvoice.TransportModeXChaCha20Poly1305RTPSize,
					"secret_key":            secretKey,
					"dave_protocol_version": 0,
				})
			case 3:
				writeFrame(6, map[string]any{"t": 1})
			}
		}
	}))
	return "ws" + strings.TrimPrefix(srv.URL, "http"), func() {
		srv.Close()
		_ = udpConn.Close()
		<-udpDone
	}
}

func TestGatewayIntentsIncludeGuildVoiceStatesOnlyWhenLiveVoiceEnabled(t *testing.T) {
	t.Parallel()
	disabled := &Adapter{}
	if disabled.gatewayIntents()&intentGuildVoiceStates != 0 {
		t.Fatalf("disabled live voice must not request GUILD_VOICE_STATES intent: %d", disabled.gatewayIntents())
	}
	liveCfg := speech.Default().DiscordLive
	liveCfg.Enabled = true
	liveCfg.AllowedGuildIDs = []string{"g1"}
	liveCfg.AllowedChannelIDs = []string{"vc1"}
	enabled := &Adapter{liveVoice: discordvoice.NewManager(&liveCfg, slog.New(slog.DiscardHandler))}
	if enabled.gatewayIntents()&intentGuildVoiceStates == 0 {
		t.Fatalf("enabled live voice must request GUILD_VOICE_STATES intent: %d", enabled.gatewayIntents())
	}
}

func TestAdapterJoinLeaveIndicatorAndOwnerDisconnectTeardown(t *testing.T) {
	voiceWSURL, stopVoice := startFakeDiscordVoiceEndpoint(t)
	defer stopVoice()

	var restMu sync.Mutex
	var postedTexts []string
	var deletedPaths []string
	restServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		restMu.Lock()
		defer restMu.Unlock()
		switch r.Method {
		case http.MethodPost:
			var body struct {
				Content string `json:"content"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			postedTexts = append(postedTexts, body.Content)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"ind-msg-1","channel_id":"text-1"}`))
		case http.MethodDelete:
			deletedPaths = append(deletedPaths, r.URL.Path)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer restServer.Close()

	var op4Mu sync.Mutex
	var op4Payloads []voiceStateUpdateSend
	identifyIntents := make(chan int, 1)
	gatewayReady := make(chan struct{})
	ownerLeft := make(chan struct{})
	var gwServerConnMu sync.Mutex
	var gwServerConn *websocket.Conn

	mainGW := httptest.NewServer(websocket.Handler(func(ws *websocket.Conn) {
		gwServerConnMu.Lock()
		gwServerConn = ws
		gwServerConnMu.Unlock()
		_ = websocket.Message.Send(ws, `{"op":10,"d":{"heartbeat_interval":60000}}`)
		for {
			var raw []byte
			if err := websocket.Message.Receive(ws, &raw); err != nil {
				return
			}
			var env struct {
				Op int             `json:"op"`
				D  json.RawMessage `json:"d"`
			}
			if err := json.Unmarshal(raw, &env); err != nil {
				return
			}
			switch env.Op {
			case opIdentify:
				var id identifyPayload
				_ = json.Unmarshal(env.D, &id)
				select {
				case identifyIntents <- id.Intents:
				default:
				}
				_ = websocket.Message.Send(ws, `{"op":0,"s":1,"t":"READY","d":{"session_id":"main-s1","user":{"id":"bot-1","username":"aura"}}}`)
				close(gatewayReady)
			case opVoiceStateUpdate:
				var upd voiceStateUpdateSend
				_ = json.Unmarshal(env.D, &upd)
				op4Mu.Lock()
				op4Payloads = append(op4Payloads, upd)
				op4Mu.Unlock()
				if upd.ChannelID != nil && *upd.ChannelID != "" {
					_ = websocket.Message.Send(ws, `{"op":0,"s":2,"t":"VOICE_STATE_UPDATE","d":{"guild_id":"guild-1","channel_id":"vc-1","user_id":"bot-1","session_id":"voice-sess-1"}}`)
					srvEvt, _ := json.Marshal(map[string]any{
						"op": 0,
						"s":  3,
						"t":  "VOICE_SERVER_UPDATE",
						"d": map[string]any{
							"token":    "voice-tok-1",
							"guild_id": "guild-1",
							"endpoint": voiceWSURL,
						},
					})
					_ = websocket.Message.Send(ws, string(srvEvt))
				} else {
					select {
					case <-ownerLeft:
					default:
						close(ownerLeft)
					}
				}
			}
		}
	}))
	defer mainGW.Close()

	ownerResolver, err := principal.NewResolver([]string{"discord:111111111"})
	if err != nil {
		t.Fatalf("NewResolver: %v", err)
	}

	liveCfg := speech.Default().DiscordLive
	liveCfg.Enabled = true
	liveCfg.AllowedGuildIDs = []string{"guild-1"}
	liveCfg.AllowedChannelIDs = []string{"vc-1"}
	liveCfg.SilenceTimeout = configkit.Duration(30 * time.Second)
	liveCfg.MaxSessionDuration = configkit.Duration(time.Hour)

	cfg := testAdapterConfig()
	acct := testAdapterAccount()
	acct.AllowedUserIDs = []string{"111111111"}
	acct.AllowedGuildIDs = []string{"guild-1"}
	t.Setenv("AURA_DISCORD_BOT_TOKEN", testToken)
	var ttsCalls atomic.Int32
	fakeTTS := &liveVoiceTestTTS{calls: &ttsCalls}
	adapter, err := New(&Deps{
		Config:            &cfg,
		Account:           &acct,
		Resumes:           &memoryResumeStore{},
		Effects:           newFakeEffectRunner(),
		Media:             &fakeMediaStore{},
		Sessions:          &fakeSessionEnsurer{},
		Logger:            slog.New(slog.DiscardHandler),
		PrincipalResolver: ownerResolver,
		LiveVoice: &LiveVoiceDeps{
			Config:       liveCfg,
			VoiceNotes:   speech.Default().VoiceNotes,
			TTS:          speech.Default().TTS,
			TTSPort:      fakeTTS,
			CodecFactory: testLiveCodecFactory{},
		},
	})
	if err != nil {
		t.Fatalf("discord.New: %v", err)
	}
	adapter.gatewayURL = "ws" + strings.TrimPrefix(mainGW.URL, "http")
	adapter.restBase = restServer.URL
	adapter.dial = func(ctx context.Context, rawURL string) (*websocket.Conn, error) {
		_ = ctx
		return websocket.Dial(rawURL, "", "http://localhost")
	}

	ctx, cancel := context.WithCancel(t.Context())
	startDone := make(chan error, 1)
	go func() {
		startDone <- adapter.Start(ctx, newMemorySink())
	}()
	defer func() {
		cancel()
		<-startDone
	}()

	select {
	case gotIntents := <-identifyIntents:
		if gotIntents&intentGuildVoiceStates == 0 {
			t.Fatalf("IDENTIFY intents = %d, missing GUILD_VOICE_STATES", gotIntents)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for IDENTIFY")
	}
	<-gatewayReady
	waitFor(t, 5*time.Second, func() bool {
		return adapter.selfUserID() == "bot-1"
	}, "bot ready identity")

	info, err := adapter.JoinLiveVoice(t.Context(), &LiveVoiceJoinRequest{
		GuildID:       "guild-1",
		ChannelID:     "vc-1",
		TextChannelID: "1234567890",
		AgentID:       "main",
	})
	if err != nil {
		t.Fatalf("JoinLiveVoice: %v", err)
	}
	if info.Status != "joined" || adapter.LiveVoiceActiveCount() != 1 {
		t.Fatalf("JoinLiveVoice = %+v (active=%d)", info, adapter.LiveVoiceActiveCount())
	}

	sessionKey := runtimeingress.SessionKey("main", adapter.source(), "discord-voice:guild-1:vc-1")
	if !adapter.HoldsApprovalTarget(sessionKey) {
		t.Fatal("live voice session must register an approval card target")
	}

	if _, dupErr := adapter.JoinLiveVoice(t.Context(), &LiveVoiceJoinRequest{
		GuildID:       "guild-1",
		ChannelID:     "vc-1",
		TextChannelID: "1234567890",
		AgentID:       "main",
	}); !fault.HasCode(dupErr, discordvoice.ErrorCodeAlreadyJoined) {
		t.Fatalf("duplicate JoinLiveVoice err = %v, want %s", dupErr, discordvoice.ErrorCodeAlreadyJoined)
	}
	if adapter.LiveVoiceActiveCount() != 1 {
		t.Fatal("duplicate JoinLiveVoice must not disconnect existing live voice session")
	}

	replyCtx, err := json.Marshal(replyReference{
		ChannelID:        "1234567890",
		GuildID:          "guild-1",
		AuthorID:         "111111111",
		LiveVoiceGuildID: "guild-1",
	})
	if err != nil {
		t.Fatalf("marshal replyContext: %v", err)
	}
	if _, err := adapter.Deliver(t.Context(), &runtimechannelhost.DeliveryRequest{
		Channel:        "1234567890",
		ConversationID: sessionKey,
		ReplyContext:   replyCtx,
		Parts:          []runtimechannelhost.OutputPart{{Text: "Spoken response"}},
	}); err != nil {
		t.Fatalf("Deliver live voice reply: %v", err)
	}
	if ttsCalls.Load() != 1 {
		t.Fatalf("live voice TTS playback calls = %d, want 1", ttsCalls.Load())
	}

	restMu.Lock()
	gotPosts := slices.Clone(postedTexts)
	restMu.Unlock()
	if len(gotPosts) < 1 || !strings.Contains(gotPosts[0], "Live voice session active") {
		t.Fatalf("posted active indicators = %v, want indicator message first", gotPosts)
	}

	gwServerConnMu.Lock()
	ws := gwServerConn
	gwServerConnMu.Unlock()
	_ = websocket.Message.Send(ws, `{"op":0,"s":4,"t":"VOICE_STATE_UPDATE","d":{"guild_id":"guild-1","channel_id":"","user_id":"111111111","session_id":"owner-s1"}}`)

	select {
	case <-ownerLeft:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for Op 4 leave after owner disconnect")
	}

	waitFor(t, 3*time.Second, func() bool {
		return adapter.LiveVoiceActiveCount() == 0
	}, "live voice teardown after owner disconnect")

	restMu.Lock()
	gotDeletes := slices.Clone(deletedPaths)
	restMu.Unlock()
	if len(gotDeletes) != 1 || gotDeletes[0] != "/channels/1234567890/messages/ind-msg-1" {
		t.Fatalf("deleted indicator paths = %v, want [/channels/1234567890/messages/ind-msg-1]", gotDeletes)
	}

	op4Mu.Lock()
	gotOp4 := slices.Clone(op4Payloads)
	op4Mu.Unlock()
	if len(gotOp4) < 2 || gotOp4[0].ChannelID == nil || *gotOp4[0].ChannelID != "vc-1" || gotOp4[len(gotOp4)-1].ChannelID != nil {
		t.Fatalf("Op 4 voice state updates = %+v, want join then nil-channel leave", gotOp4)
	}
}

type liveVoiceTestTTS struct {
	calls *atomic.Int32
}

func (l *liveVoiceTestTTS) Synthesize(ctx context.Context, text string, opts *speech.SynthesizeOptions) (*speech.SynthesisStream, error) {
	_ = ctx
	_ = text
	_ = opts
	l.calls.Add(1)
	pcm := make([]byte, speech.OpusPCM16FrameBytes)
	wav, err := discordvoice.EncodePCM16ToWAV(pcm, speech.OpusSampleRate, speech.OpusChannels)
	if err != nil {
		return nil, err
	}
	return &speech.SynthesisStream{
		Body:       io.NopCloser(bytes.NewReader(wav)),
		MIMEType:   "audio/wav",
		Format:     speech.FormatWAV,
		ProviderID: "test-tts",
		Model:      "tts-1",
	}, nil
}

func TestResolveOwnerDiscordUserIDFailsClosedOutsideAllowlist(t *testing.T) {
	t.Parallel()
	owners, err := principal.NewResolver([]string{"discord:111111111"})
	if err != nil {
		t.Fatalf("NewResolver: %v", err)
	}
	acct := testAdapterAccount()
	acct.AllowedUserIDs = []string{"999999999"}
	a := &Adapter{account: &acct, owners: owners}
	if _, err := a.resolveOwnerDiscordUserID(); !fault.HasCode(err, discordvoice.ErrorCodeNotAllowed) {
		t.Fatalf("owner outside AllowedUserIDs err = %v, want %s", err, discordvoice.ErrorCodeNotAllowed)
	}
}
