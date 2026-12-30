package appchannel_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/speech"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/workspace"
	"github.com/coder/websocket"
)

type testSessionStore struct {
	db *sql.DB
	ss turnstore.SessionService
	ts *turnstore.TurnStore
}

func (s *testSessionStore) Create(ctx context.Context, sess *turn.Session) error {
	return s.ss.Create(ctx, sess)
}

func (s *testSessionStore) AppendSequenced(ctx context.Context, sessionID string, e *turn.Event) (uint64, error) {
	return turnstore.NewEventStore(s.db).AppendSequenced(ctx, sessionID, e)
}

func (s *testSessionStore) Get(ctx context.Context, sessionID string) (turn.Session, error) {
	return s.ss.Get(ctx, sessionID)
}

func (s *testSessionStore) ListEvents(ctx context.Context, sessionID string, afterSequence uint64, limit int) ([]turn.Event, error) {
	return s.ss.ListEvents(ctx, sessionID, afterSequence, limit)
}

func (s *testSessionStore) ListEventsPage(ctx context.Context, filter turnstore.ListEventsFilter) (turnstore.ListEventsPage, error) {
	return s.ts.ListEventsPage(ctx, filter)
}

func (s *testSessionStore) ListOwnerSessions(ctx context.Context, filter *turnstore.ListSessionsFilter) (turnstore.ListSessionsPage, error) {
	return s.ts.ListOwnerSessions(ctx, filter)
}

func (s *testSessionStore) LatestSessionSequence(ctx context.Context, sessionID string) (uint64, error) {
	return s.ts.LatestSessionSequence(ctx, sessionID)
}

func (s *testSessionStore) ForkSession(ctx context.Context, req *turnstore.ForkRequest) (*turnstore.ForkResult, error) {
	return turnstore.ForkSession(ctx, s.db, req)
}

func (s *testSessionStore) SetSessionDeliveryMode(ctx context.Context, sessionID string, mode turn.DeliveryMode) error {
	return s.ts.SetSessionDeliveryMode(ctx, sessionID, mode)
}

func (s *testSessionStore) SetSessionTitle(ctx context.Context, sessionID, title string, manual bool) (updated bool, saved string, err error) {
	return s.ts.SetSessionTitle(ctx, sessionID, title, manual)
}

func (s *testSessionStore) SetSessionProject(ctx context.Context, ownerID, sessionID, projectID string) error {
	return s.ts.SetSessionProject(ctx, ownerID, sessionID, projectID)
}

func (s *testSessionStore) SetSessionSecurityModes(ctx context.Context, req *turnstore.SetSessionSecurityModesRequest) (turnstore.SessionSecurityModes, error) {
	return s.ts.SetSessionSecurityModes(ctx, req)
}

func (s *testSessionStore) SetSessionOptions(ctx context.Context, req *turnstore.SetSessionOptionsRequest) (turn.SessionOptions, error) {
	return s.ts.SetSessionOptions(ctx, req)
}

func (s *testSessionStore) DeleteOwnerSession(ctx context.Context, req *turnstore.DeleteSessionRequest) (turnstore.DeleteSessionResult, error) {
	return s.ts.DeleteOwnerSession(ctx, req)
}

type recordingTurns struct {
	mu        sync.Mutex
	submitted []*turn.TurnRequest
	cancelled []string
	active    map[string]bool
	nextRes   *appchannel.SubmitResult
}

func (r *recordingTurns) Submit(_ context.Context, req *turn.TurnRequest) (appchannel.SubmitResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *req
	r.submitted = append(r.submitted, &cp)
	if r.nextRes != nil {
		return *r.nextRes, nil
	}
	return appchannel.SubmitResult{TurnID: req.TurnID}, nil
}

func (r *recordingTurns) Cancel(_ context.Context, sessionID string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cancelled = append(r.cancelled, sessionID)
	return true, nil
}

func (r *recordingTurns) HasActiveTurn(_ context.Context, sessionID string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.active[sessionID], nil
}

type stubRealtimeSpeech struct {
	mu     sync.Mutex
	frames []speech.AudioFrame
}

func (s *stubRealtimeSpeech) OpenStream(_ context.Context, _ *speech.StreamOptions) (speech.SpeechStream, error) {
	return &stubSpeechStream{
		parent: s,
		trCh:   make(chan *speech.Transcript, 2),
		audCh:  make(chan speech.AudioFrame, 2),
		closed: make(chan struct{}),
	}, nil
}

type stubSpeechStream struct {
	parent    *stubRealtimeSpeech
	trCh      chan *speech.Transcript
	audCh     chan speech.AudioFrame
	closed    chan struct{}
	closeOnce sync.Once
}

func (st *stubSpeechStream) SendAudio(_ context.Context, frame speech.AudioFrame) error {
	st.parent.mu.Lock()
	st.parent.frames = append(st.parent.frames, frame)
	st.parent.mu.Unlock()
	st.trCh <- &speech.Transcript{Text: "hello voice"}
	st.audCh <- speech.AudioFrame{PCM16: []byte{1, 2, 3, 4}, SampleRate: 16000, Channels: 1, Seq: frame.Seq}
	return nil
}

func (st *stubSpeechStream) RecvTranscript(ctx context.Context) (*speech.Transcript, error) {
	select {
	case tr := <-st.trCh:
		return tr, nil
	case <-st.closed:
		return nil, io.EOF
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (st *stubSpeechStream) RecvAudio(ctx context.Context) (speech.AudioFrame, error) {
	select {
	case fr := <-st.audCh:
		return fr, nil
	case <-st.closed:
		return speech.AudioFrame{}, io.EOF
	case <-ctx.Done():
		return speech.AudioFrame{}, ctx.Err()
	}
}

func (st *stubSpeechStream) Close() error {
	st.closeOnce.Do(func() { close(st.closed) })
	return nil
}

type testRig struct {
	db       *sql.DB
	identity *appdevice.ServerIdentity
	store    *appdevice.Store
	projects *workspace.ProjectStore
	resolver *durablesqlite.ApprovalResolver
	hub      *turn.SessionHub
	turns    *recordingTurns
	speech   *stubRealtimeSpeech
	handler  *appchannel.Handler
	server   *httptest.Server
}

func newTestRig(t *testing.T) *testRig {
	t.Helper()
	return newTestRigWithPersonas(t, nil)
}

func newTestRigWithPersonas(t *testing.T, personas appchannel.PersonaLookup) *testRig {
	t.Helper()
	return newTestRigWithOptions(t, personas, nil)
}

func newTestRigWithOptions(t *testing.T, personas appchannel.PersonaLookup, customize func(opts *appchannel.HandlerOptions)) *testRig {
	t.Helper()
	ctx := t.Context()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "app.db")
	sqlitetest.Seed(t, dbPath, workspace.Schema(), turnstore.Schema(), durablesqlite.Schema(), storage.Schema(), appdevice.Schema())
	db, err := dbsqlite.Open(ctx, dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	identity, err := appdevice.LoadOrCreateIdentity(tmpDir)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	approvalStore := durablesqlite.NewApprovalCardStore(db)
	var handlerRef *appchannel.Handler
	store := appdevice.NewStore(&appdevice.StoreOptions{
		DB:                 db,
		Identity:           identity,
		ApprovalCards:      approvalStore,
		CountOwnerPasskeys: func(context.Context, string) (int, error) { return 1, nil },
		OnDeviceRevoked: func(deviceID string) {
			if handlerRef != nil {
				handlerRef.CloseDeviceConnections(deviceID)
			}
		},
	})
	resolver := durablesqlite.NewApprovalResolverWithOptions(&durablesqlite.ApprovalResolverOptions{
		DB:             db,
		UnlockVerifier: store,
		SettlementHook: store,
	})
	hub := turn.NewSessionHub(turn.SessionHubOptions{})
	turns := &recordingTurns{}
	rtSpeech := &stubRealtimeSpeech{}
	artifacts := storage.NewArtifactStore(db, filepath.Join(tmpDir, "artifacts"), storage.DefaultArtifactQuotaBytes)

	cfg := appchannel.Default()
	cfg.Enabled = true
	cfg.PublicBaseURL = "https://aura.example.com"
	cfg.MaxWSPerDevice = 1

	projectStore, err := workspace.NewProjectStore(&workspace.ProjectStoreDeps{
		DB:              db,
		StorageDataRoot: tmpDir,
	})
	if err != nil {
		t.Fatalf("NewProjectStore: %v", err)
	}

	opts := &appchannel.HandlerOptions{
		Config:           &cfg,
		Identity:         identity,
		Store:            store,
		Projects:         projectStore,
		Sessions:         &testSessionStore{db: db, ss: turnstore.NewSessionService(db), ts: turnstore.NewTurnStore(db)},
		Turns:            turns,
		Personas:         personas,
		Hub:              hub,
		ApprovalCards:    approvalStore,
		ApprovalResolver: resolver,
		Attachments: &appchannel.AttachmentDeps{
			Store:     store,
			Artifacts: artifacts,
			MaxBytes:  cfg.MaxUploadBytes,
		},
		RealtimeSpeech: rtSpeech,
	}
	if customize != nil {
		customize(opts)
	}
	handler, err := appchannel.NewHandler(opts)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	handlerRef = handler
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	return &testRig{
		db:       db,
		identity: identity,
		store:    store,
		projects: projectStore,
		resolver: resolver,
		hub:      hub,
		turns:    turns,
		speech:   rtSpeech,
		handler:  handler,
		server:   srv,
	}
}

func (r *testRig) pairDevice(t *testing.T, caps []string) (deviceID, credential string, priv ed25519.PrivateKey) {
	t.Helper()
	ctx := t.Context()
	setupCode, _, err := r.store.CreatePairingCode(ctx, principal.OwnerID, "cli:owner")
	if err != nil {
		t.Fatalf("CreatePairingCode: %v", err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	redeemBody, err := json.Marshal(struct {
		SetupCode             string   `json:"setup_code"`
		DeviceName            string   `json:"device_name"`
		Platform              string   `json:"platform"`
		PublicKeyAlg          string   `json:"public_key_alg"`
		PublicKeyB64          string   `json:"public_key_b64"`
		RequestedCapabilities []string `json:"requested_capabilities"`
		Match                 int      `json:"match"`
	}{
		SetupCode:             setupCode,
		DeviceName:            "iPhone 16 Pro",
		Platform:              appdevice.PlatformIOS,
		PublicKeyAlg:          appdevice.KeyAlgEd25519,
		PublicKeyB64:          base64.StdEncoding.EncodeToString(pub),
		RequestedCapabilities: caps,
		Match:                 1,
	})
	if err != nil {
		t.Fatalf("marshal redeem: %v", err)
	}
	redeemReq, err := http.NewRequestWithContext(ctx, http.MethodPost, r.server.URL+"/v1/app/pair/redeem", bytes.NewReader(redeemBody))
	if err != nil {
		t.Fatalf("new redeem req: %v", err)
	}
	redeemReq.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(redeemReq)
	if err != nil {
		t.Fatalf("POST pair/redeem: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusAccepted {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("pair/redeem status=%d body=%s", resp.StatusCode, string(raw))
	}
	var redeemOut struct {
		RequestID string `json:"request_id"`
		PollToken string `json:"poll_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&redeemOut); err != nil {
		t.Fatalf("decode redeemOut: %v", err)
	}

	cards, err := r.resolver.Store().ListOpenCards(ctx, "", 10)
	if err != nil || len(cards) == 0 {
		t.Fatalf("ListOpenCards: %v len=%d", err, len(cards))
	}
	var pairCard *durable.ApprovalCard
	for i := range cards {
		if cards[i].TurnID == redeemOut.RequestID {
			pairCard = &cards[i]
			break
		}
	}
	if pairCard == nil {
		t.Fatalf("pairing card for %s not found", redeemOut.RequestID)
	}
	if _, err := r.resolver.Resolve(ctx, &durable.ResolveApprovalCardRequest{
		TokenID:         pairCard.TokenID,
		Action:          durable.ApprovalActionApprove,
		Channel:         durable.ApprovalChannelDiscord,
		Actor:           principal.OwnerID,
		ArgumentsDigest: pairCard.ArgumentsDigest,
		CheckDigest:     true,
	}); err != nil {
		t.Fatalf("approve pairing card: %v", err)
	}

	statusReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, r.server.URL+"/v1/app/pair/status/"+redeemOut.RequestID, http.NoBody)
	statusReq.Header.Set("Authorization", "Bearer "+redeemOut.PollToken)
	statusResp, err := http.DefaultClient.Do(statusReq)
	if err != nil {
		t.Fatalf("GET pair/status: %v", err)
	}
	defer func() { _ = statusResp.Body.Close() }()
	if statusResp.StatusCode != http.StatusOK {
		t.Fatalf("pair/status = %d", statusResp.StatusCode)
	}
	var statusOut appdevice.PairingStatusResult
	if err := json.NewDecoder(statusResp.Body).Decode(&statusOut); err != nil {
		t.Fatalf("decode pair/status: %v", err)
	}
	return statusOut.DeviceID, statusOut.Credential, priv
}

func TestAppChannel_IdentityAttachmentsSessionsApprovalsAndWS(t *testing.T) {
	ctx := t.Context()
	rig := newTestRig(t)

	idReq, err := http.NewRequestWithContext(ctx, http.MethodGet, rig.server.URL+"/v1/app/identity?nonce=0123456789abcdef", http.NoBody)
	if err != nil {
		t.Fatalf("new identity req: %v", err)
	}
	idResp, err := http.DefaultClient.Do(idReq)
	if err != nil {
		t.Fatalf("GET identity: %v", err)
	}
	defer func() { _ = idResp.Body.Close() }()
	if idResp.StatusCode != http.StatusOK {
		t.Fatalf("identity status = %d", idResp.StatusCode)
	}
	var proof appdevice.IdentityProof
	if err := json.NewDecoder(idResp.Body).Decode(&proof); err != nil {
		t.Fatalf("decode identity: %v", err)
	}
	if err := appdevice.VerifyIdentityChallenge(rig.identity.PublicKey(), proof.Nonce, proof.PublicBaseURL, proof.Signature); err != nil {
		t.Fatalf("VerifyIdentityChallenge: %v", err)
	}

	devID, cred, priv := rig.pairDevice(t, []string{
		appdevice.CapabilityChat,
		appdevice.CapabilityApprovals,
		appdevice.CapabilityVoice,
	})

	qReq, err := http.NewRequestWithContext(ctx, http.MethodGet, rig.server.URL+"/v1/app/sessions?token="+cred, http.NoBody)
	if err != nil {
		t.Fatalf("new query token req: %v", err)
	}
	qResp, err := http.DefaultClient.Do(qReq)
	if err != nil {
		t.Fatalf("GET query token: %v", err)
	}
	_ = qResp.Body.Close()
	if qResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("query token status = %d, want 401", qResp.StatusCode)
	}

	nativeSess := "main/app/abcdefghijklmnopqrstuvwxyz"
	fileBytes := []byte("hello attachment payload")
	fileSum := sha256.Sum256(fileBytes)
	fileSHA := hex.EncodeToString(fileSum[:])

	uploadOnce := func(key string, data []byte) (int, []byte) {
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, rig.server.URL+"/v1/app/attachments", bytes.NewReader(data))
		req.Header.Set("Authorization", "Bearer "+cred)
		req.Header.Set("X-Aura-Session", nativeSess)
		req.Header.Set("X-Aura-Upload-Key", key)
		req.Header.Set("X-Aura-Filename", "note.txt")
		req.Header.Set("Content-Type", "text/plain")
		if bytes.Equal(data, fileBytes) {
			req.Header.Set("X-Aura-Content-SHA256", fileSHA)
		}
		resp, doErr := http.DefaultClient.Do(req)
		if doErr != nil {
			t.Fatalf("POST attachments: %v", doErr)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode, raw
	}

	upStatus1, upBody1 := uploadOnce("up-key-1", fileBytes)
	if upStatus1 != http.StatusCreated {
		t.Fatalf("upload 1 status=%d body=%s", upStatus1, string(upBody1))
	}
	var att1 appdevice.AttachmentUpload
	if err := json.Unmarshal(upBody1, &att1); err != nil {
		t.Fatalf("decode att1: %v", err)
	}
	upStatus2, upBody2 := uploadOnce("up-key-1", fileBytes)
	if upStatus2 != http.StatusOK {
		t.Fatalf("upload dedupe status=%d body=%s", upStatus2, string(upBody2))
	}
	var att2 appdevice.AttachmentUpload
	if err := json.Unmarshal(upBody2, &att2); err != nil {
		t.Fatalf("decode att2: %v", err)
	}
	if att1.PrimaryArtifactID != att2.PrimaryArtifactID {
		t.Fatalf("dedupe created duplicate artifact: %q vs %q", att1.PrimaryArtifactID, att2.PrimaryArtifactID)
	}
	upStatusConflict, _ := uploadOnce("up-key-1", []byte("different payload"))
	if upStatusConflict != http.StatusConflict {
		t.Fatalf("upload conflict status=%d, want 409", upStatusConflict)
	}

	dlReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, rig.server.URL+"/v1/app/attachments/"+att1.PrimaryArtifactID, http.NoBody)
	dlReq.Header.Set("Authorization", "Bearer "+cred)
	dlResp, err := http.DefaultClient.Do(dlReq)
	if err != nil {
		t.Fatalf("GET attachment: %v", err)
	}
	dlBytes, _ := io.ReadAll(dlResp.Body)
	_ = dlResp.Body.Close()
	if dlResp.StatusCode != http.StatusOK || !bytes.Equal(dlBytes, fileBytes) {
		t.Fatalf("download status=%d body=%q", dlResp.StatusCode, string(dlBytes))
	}

	msgBody, err := json.Marshal(struct {
		Text          string   `json:"text"`
		AttachmentIDs []string `json:"attachment_ids"`
	}{
		Text:          "analyze this file",
		AttachmentIDs: []string{att1.PrimaryArtifactID},
	})
	if err != nil {
		t.Fatalf("marshal msgBody: %v", err)
	}
	msgReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, rig.server.URL+"/v1/app/sessions/"+nativeSess+"/messages", bytes.NewReader(msgBody))
	msgReq.Header.Set("Authorization", "Bearer "+cred)
	msgReq.Header.Set("Content-Type", "application/json")
	msgResp, err := http.DefaultClient.Do(msgReq)
	if err != nil {
		t.Fatalf("POST message: %v", err)
	}
	_ = msgResp.Body.Close()
	if msgResp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST message status = %d", msgResp.StatusCode)
	}
	if len(rig.turns.submitted) != 1 || !rig.turns.submitted[0].Tainted() {
		t.Fatalf("expected tainted attachment turn, submitted=%+v", rig.turns.submitted)
	}

	plainBody, err := json.Marshal(struct {
		Text string `json:"text"`
	}{Text: "hello typed text"})
	if err != nil {
		t.Fatalf("marshal plainBody: %v", err)
	}
	plainReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, rig.server.URL+"/v1/app/sessions/"+nativeSess+"/messages", bytes.NewReader(plainBody))
	plainReq.Header.Set("Authorization", "Bearer "+cred)
	plainReq.Header.Set("Content-Type", "application/json")
	plainResp, err := http.DefaultClient.Do(plainReq)
	if err != nil {
		t.Fatalf("POST plain message: %v", err)
	}
	_ = plainResp.Body.Close()
	if len(rig.turns.submitted) != 2 || rig.turns.submitted[1].Tainted() {
		t.Fatalf("typed owner app text must stay untainted, tainted=%v", rig.turns.submitted[1].Tainted())
	}

	_, grantCard, err := rig.store.CreateGrantRequest(ctx, devID, []string{appdevice.CapabilityCanvas}, "cli:owner")
	if err != nil {
		t.Fatalf("CreateGrantRequest: %v", err)
	}
	chalReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, rig.server.URL+"/v1/app/approvals/"+grantCard.TokenID+"/challenge", http.NoBody)
	chalReq.Header.Set("Authorization", "Bearer "+cred)
	chalResp, err := http.DefaultClient.Do(chalReq)
	if err != nil {
		t.Fatalf("POST challenge: %v", err)
	}
	var chal appdevice.ApprovalChallenge
	_ = json.NewDecoder(chalResp.Body).Decode(&chal)
	_ = chalResp.Body.Close()
	if chalResp.StatusCode != http.StatusOK || chal.Nonce == "" {
		t.Fatalf("challenge status=%d chal=%+v", chalResp.StatusCode, chal)
	}

	unlockMsg, err := appdevice.BuildUnlockMessage(grantCard.TokenID, devID, grantCard.ArgumentsDigest, grantCard.PreviewDigest, chal.Nonce, durable.ApprovalActionApprove)
	if err != nil {
		t.Fatalf("BuildUnlockMessage: %v", err)
	}
	unlockSig := ed25519.Sign(priv, unlockMsg)
	resBody, err := json.Marshal(struct {
		Action          string                      `json:"action"`
		ArgumentsDigest string                      `json:"arguments_digest"`
		UnlockProof     durable.ApprovalUnlockProof `json:"unlock_proof"`
	}{
		Action:          durable.ApprovalActionApprove,
		ArgumentsDigest: grantCard.ArgumentsDigest,
		UnlockProof: durable.ApprovalUnlockProof{
			Nonce:        chal.Nonce,
			SigFormat:    appdevice.SigFormatEd25519,
			SignatureB64: base64.StdEncoding.EncodeToString(unlockSig),
		},
	})
	if err != nil {
		t.Fatalf("marshal resBody: %v", err)
	}
	resReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, rig.server.URL+"/v1/app/approvals/"+grantCard.TokenID+"/resolve", bytes.NewReader(resBody))
	resReq.Header.Set("Authorization", "Bearer "+cred)
	resResp, err := http.DefaultClient.Do(resReq)
	if err != nil {
		t.Fatalf("POST resolve: %v", err)
	}
	_ = resResp.Body.Close()
	if resResp.StatusCode != http.StatusOK {
		t.Fatalf("resolve status = %d", resResp.StatusCode)
	}

	wsURL := "ws" + strings.TrimPrefix(rig.server.URL, "http") + "/v1/app/realtime"
	wsHeaders := http.Header{"Authorization": {"Bearer " + cred}}
	wsConn, wsResp1, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: wsHeaders})
	if wsResp1 != nil && wsResp1.Body != nil {
		_ = wsResp1.Body.Close()
	}
	if err != nil {
		t.Fatalf("websocket.Dial 1: %v", err)
	}
	defer func() { _ = wsConn.CloseNow() }()

	_, firstMsg, err := wsConn.Read(ctx)
	if err != nil {
		t.Fatalf("ws read resumed: %v", err)
	}
	if !strings.Contains(string(firstMsg), `"type":"resumed"`) {
		t.Fatalf("expected resumed frame, got %s", string(firstMsg))
	}

	wsConn2, wsResp2, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: wsHeaders})
	if wsResp2 != nil && wsResp2.Body != nil {
		_ = wsResp2.Body.Close()
	}
	if err == nil {
		defer func() { _ = wsConn2.CloseNow() }()
		_, _, readErr := wsConn2.Read(ctx)
		var closeErr websocket.CloseError
		if !errors.As(readErr, &closeErr) || closeErr.Code != appchannel.WSCloseTooManySockets {
			t.Fatalf("overflow ws close err = %v, want 4008", readErr)
		}
	}

	opusFrame := appchannel.EncodeBinaryAudioFrame(appchannel.AudioTagIn, 0, 1, appchannel.AudioCodecOpus_48KMono, []byte{1, 2, 3})
	if err := wsConn.Write(ctx, websocket.MessageBinary, opusFrame); err != nil {
		t.Fatalf("write opus frame: %v", err)
	}
	_, opusResp, err := wsConn.Read(ctx)
	if err != nil {
		t.Fatalf("read opus error: %v", err)
	}
	if !strings.Contains(string(opusResp), `"unsupported_audio_codec"`) {
		t.Fatalf("expected unsupported_audio_codec, got %s", string(opusResp))
	}

	pcmFrame := appchannel.EncodeBinaryAudioFrame(appchannel.AudioTagIn, 0, 2, appchannel.AudioCodecPCM16_16KMono, []byte{10, 20, 30, 40})
	if err := wsConn.Write(ctx, websocket.MessageBinary, pcmFrame); err != nil {
		t.Fatalf("write pcm frame: %v", err)
	}
	gotTranscript := false
	gotAudioOut := false
	for range 2 {
		mt, data, rErr := wsConn.Read(ctx)
		if rErr != nil {
			t.Fatalf("read pcm echo: %v", rErr)
		}
		if mt == websocket.MessageText && strings.Contains(string(data), "hello voice") {
			gotTranscript = true
		}
		if mt == websocket.MessageBinary && len(data) == 12 && data[0] == appchannel.AudioTagOut && binary.BigEndian.Uint16(data[6:8]) == appchannel.AudioCodecPCM16_16KMono {
			gotAudioOut = true
		}
	}
	if !gotTranscript || !gotAudioOut {
		t.Fatalf("pcm bridge transcript=%v audioOut=%v", gotTranscript, gotAudioOut)
	}

	if _, err := rig.store.RevokeDevice(ctx, devID); err != nil {
		t.Fatalf("RevokeDevice: %v", err)
	}
	_, _, revErr := wsConn.Read(ctx)
	var closeErr websocket.CloseError
	if !errors.As(revErr, &closeErr) || closeErr.Code != appchannel.WSCloseDeviceRevoked {
		t.Fatalf("revoked ws close err = %v, want 4001", revErr)
	}
}

func TestAppChannel_PairCancelExpiresRequestAndClosesCard(t *testing.T) {
	ctx := t.Context()
	rig := newTestRig(t)

	setupCode, _, err := rig.store.CreatePairingCode(ctx, principal.OwnerID, "cli:owner")
	if err != nil {
		t.Fatalf("CreatePairingCode: %v", err)
	}
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	redeemBody, err := json.Marshal(map[string]any{
		"setup_code":             setupCode,
		"device_name":            "Operator Browser",
		"platform":               "web",
		"public_key_alg":         "ed25519",
		"public_key_b64":         base64.StdEncoding.EncodeToString(pub),
		"requested_capabilities": []string{appdevice.CapabilityChat},
		"match":                  1,
	})
	if err != nil {
		t.Fatalf("marshal redeem body: %v", err)
	}
	redeemReq, err := http.NewRequestWithContext(ctx, http.MethodPost, rig.server.URL+"/v1/app/pair/redeem", bytes.NewReader(redeemBody))
	if err != nil {
		t.Fatalf("new redeem req: %v", err)
	}
	redeemResp, err := http.DefaultClient.Do(redeemReq)
	if err != nil {
		t.Fatalf("POST pair/redeem: %v", err)
	}
	defer func() { _ = redeemResp.Body.Close() }()
	if redeemResp.StatusCode != http.StatusAccepted {
		t.Fatalf("pair/redeem status = %d, want 202", redeemResp.StatusCode)
	}
	var redeemOut struct {
		RequestID string `json:"request_id"`
		PollToken string `json:"poll_token"`
	}
	if err := json.NewDecoder(redeemResp.Body).Decode(&redeemOut); err != nil {
		t.Fatalf("decode redeem: %v", err)
	}

	unauthReq, err := http.NewRequestWithContext(ctx, http.MethodPost, rig.server.URL+"/v1/app/pair/"+redeemOut.RequestID+"/cancel", http.NoBody)
	if err != nil {
		t.Fatalf("new unauth cancel req: %v", err)
	}
	unauthResp, err := http.DefaultClient.Do(unauthReq)
	if err != nil {
		t.Fatalf("POST unauth cancel: %v", err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth cancel status = %d, want 401", unauthResp.StatusCode)
	}

	cancelReq, err := http.NewRequestWithContext(ctx, http.MethodPost, rig.server.URL+"/v1/app/pair/"+redeemOut.RequestID+"/cancel", http.NoBody)
	if err != nil {
		t.Fatalf("new cancel req: %v", err)
	}
	cancelReq.Header.Set("Authorization", "Bearer "+redeemOut.PollToken)
	cancelResp, err := http.DefaultClient.Do(cancelReq)
	if err != nil {
		t.Fatalf("POST cancel: %v", err)
	}
	defer func() { _ = cancelResp.Body.Close() }()
	if cancelResp.StatusCode != http.StatusOK {
		t.Fatalf("cancel status = %d, want 200", cancelResp.StatusCode)
	}
	var cancelOut appdevice.PairingStatusResult
	if err := json.NewDecoder(cancelResp.Body).Decode(&cancelOut); err != nil {
		t.Fatalf("decode cancel: %v", err)
	}
	if cancelOut.State != appdevice.PairingStateExpired {
		t.Fatalf("cancel state = %q, want expired", cancelOut.State)
	}

	openCards, err := rig.resolver.Store().ListOpenCards(ctx, "", 10)
	if err != nil {
		t.Fatalf("ListOpenCards: %v", err)
	}
	for _, card := range openCards {
		if card.TurnID == redeemOut.RequestID {
			t.Fatalf("approval card %s remained open after pairing cancel", card.TokenID)
		}
	}

	statusReq, err := http.NewRequestWithContext(ctx, http.MethodGet, rig.server.URL+"/v1/app/pair/status/"+redeemOut.RequestID, http.NoBody)
	if err != nil {
		t.Fatalf("new status req: %v", err)
	}
	statusReq.Header.Set("Authorization", "Bearer "+redeemOut.PollToken)
	statusResp, err := http.DefaultClient.Do(statusReq)
	if err != nil {
		t.Fatalf("GET status: %v", err)
	}
	defer func() { _ = statusResp.Body.Close() }()
	var statusOut appdevice.PairingStatusResult
	if err := json.NewDecoder(statusResp.Body).Decode(&statusOut); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if statusOut.State != appdevice.PairingStateExpired {
		t.Fatalf("status after cancel = %q, want expired", statusOut.State)
	}
}

func (r *recordingTurns) ActiveSessionIDs(context.Context) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var ids []string
	for id, running := range r.active {
		if running {
			ids = append(ids, id)
		}
	}
	return ids, nil
}
