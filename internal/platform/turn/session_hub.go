package turn

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

const (
	HubStreamChat     = "chat"
	HubStreamApproval = "approval"
	HubStreamCanvas   = "canvas"
	HubStreamNode     = "node"
	HubStreamDesktop  = "desktop"
	HubStreamAudio    = "audio"
	HubStreamMeeting  = "meeting"
	HubStreamHome     = "home"
	HubStreamActivity = "activity"
	HubStreamSystem   = "system"

	HubTypeSyncRequired = "sync.required"
	HubTypeResumed      = "resumed"

	defaultHubRingSize         = 2048
	defaultHubRingTTL          = 5 * time.Minute
	defaultHubSubscriberBuffer = 64
)

type HubFrame struct {
	WSSeq      uint64          `json:"ws_seq"`
	HubEpoch   string          `json:"hub_epoch"`
	Stream     string          `json:"stream"`
	Type       string          `json:"type"`
	SessionID  string          `json:"session_id,omitempty"`
	SessionSeq uint64          `json:"session_seq,omitempty"`
	TurnID     string          `json:"turn_id,omitempty"`
	Payload    json.RawMessage `json:"payload,omitempty"`
}

type SessionHubOptions struct {
	RingSize         int
	RingTTL          time.Duration
	SubscriberBuffer int
	DataEpoch        int64
	Clock            func() time.Time
}

type hubRingEntry struct {
	frame    HubFrame
	storedAt time.Time
}

type hubSubscriber struct {
	id         uint64
	ownerID    string
	live       chan HubFrame
	overflowCh chan struct{}
	done       chan struct{}
	closeOnce  sync.Once
}

type hubOwnerState struct {
	nextSeq uint64
	ring    []hubRingEntry
	subs    map[uint64]*hubSubscriber
}

type SessionHub struct {
	epoch     string
	ringCap   int
	ringTTL   time.Duration
	subBuf    int
	clock     func() time.Time
	dataEpoch atomic.Int64

	mu     sync.Mutex
	nextID uint64
	owners map[string]*hubOwnerState
}

type HubSubscription struct {
	hub       *SessionHub
	sub       *hubSubscriber
	out       chan HubFrame
	closeOnce sync.Once
	cancel    context.CancelFunc
	done      chan struct{}
}

func NewSessionHub(opts SessionHubOptions) *SessionHub {
	ringCap := opts.RingSize
	if ringCap <= 0 {
		ringCap = defaultHubRingSize
	}
	ringTTL := opts.RingTTL
	if ringTTL <= 0 {
		ringTTL = defaultHubRingTTL
	}
	subBuf := opts.SubscriberBuffer
	if subBuf <= 0 {
		subBuf = defaultHubSubscriberBuffer
	}
	clock := opts.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	hub := &SessionHub{
		epoch:   newHubEpoch(),
		ringCap: ringCap,
		ringTTL: ringTTL,
		subBuf:  subBuf,
		clock:   clock,
		owners:  map[string]*hubOwnerState{},
	}
	dataEpoch := opts.DataEpoch
	if dataEpoch <= 0 {
		dataEpoch = 1
	}
	hub.dataEpoch.Store(dataEpoch)
	return hub
}

func (h *SessionHub) DataEpoch() int64 {
	if h == nil {
		return 1
	}
	return h.dataEpoch.Load()
}

func (h *SessionHub) SetDataEpoch(epoch int64) {
	if h == nil || epoch <= 0 {
		return
	}
	h.dataEpoch.Store(epoch)
}

func newHubEpoch() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Sprintf("epoch-%d", time.Now().UTC().UnixNano())
	}
	raw[6] = (raw[6] & 0x0f) | 0x40
	raw[8] = (raw[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", raw[0:4], raw[4:6], raw[6:8], raw[8:10], raw[10:16])
}

func (h *SessionHub) Epoch() string {
	if h == nil {
		return ""
	}
	return h.epoch
}

func (h *SessionHub) LatestSeq(ownerID string) uint64 {
	if h == nil || ownerID == "" {
		return 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	state := h.owners[ownerID]
	if state == nil || state.nextSeq == 0 {
		return 0
	}
	return state.nextSeq - 1
}

func (h *SessionHub) ownerStateLocked(ownerID string) *hubOwnerState {
	state := h.owners[ownerID]
	if state == nil {
		state = &hubOwnerState{
			nextSeq: 1,
			subs:    map[uint64]*hubSubscriber{},
		}
		h.owners[ownerID] = state
	}
	return state
}

func (h *SessionHub) pruneRingLocked(state *hubOwnerState, now time.Time) {
	if len(state.ring) == 0 {
		return
	}
	cutoff := now.Add(-h.ringTTL)
	drop := 0
	for drop < len(state.ring) && state.ring[drop].storedAt.Before(cutoff) {
		drop++
	}
	if drop > 0 {
		remaining := make([]hubRingEntry, len(state.ring)-drop)
		copy(remaining, state.ring[drop:])
		state.ring = remaining
	}
}

type hubSystemPayload struct {
	HubEpoch    string `json:"hub_epoch"`
	DataEpoch   int64  `json:"data_epoch"`
	LatestWSSeq uint64 `json:"latest_ws_seq"`
	Reason      string `json:"reason,omitempty"`
}

func cloneHubFrame(frame *HubFrame) HubFrame {
	if frame == nil {
		return HubFrame{}
	}
	cp := *frame
	if len(frame.Payload) > 0 {
		cp.Payload = append(json.RawMessage(nil), frame.Payload...)
	}
	return cp
}

func (h *SessionHub) Publish(ownerID string, frame *HubFrame) HubFrame {
	if h == nil || ownerID == "" {
		return cloneHubFrame(frame)
	}
	now := h.clock().UTC()
	h.mu.Lock()
	defer h.mu.Unlock()

	state := h.ownerStateLocked(ownerID)
	h.pruneRingLocked(state, now)

	out := cloneHubFrame(frame)
	out.WSSeq = state.nextSeq
	state.nextSeq++
	out.HubEpoch = h.epoch

	if len(state.ring) >= h.ringCap {
		copy(state.ring, state.ring[1:])
		state.ring[len(state.ring)-1] = hubRingEntry{frame: out, storedAt: now}
	} else {
		state.ring = append(state.ring, hubRingEntry{frame: out, storedAt: now})
	}

	for _, sub := range state.subs {
		select {
		case sub.live <- cloneHubFrame(&out):
		default:
			select {
			case sub.overflowCh <- struct{}{}:
			default:
			}
		}
	}
	return out
}

func (h *SessionHub) ActiveSubscribers(ownerID string) int {
	if h == nil || ownerID == "" {
		return 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	state, ok := h.owners[ownerID]
	if !ok {
		return 0
	}
	return len(state.subs)
}

func (h *SessionHub) Subscribe(ctx context.Context, ownerID, clientEpoch string, lastWSSeq uint64) *HubSubscription {
	return h.SubscribeWithDataEpoch(ctx, ownerID, clientEpoch, lastWSSeq, 0)
}

func (h *SessionHub) SubscribeWithDataEpoch(ctx context.Context, ownerID, clientEpoch string, lastWSSeq uint64, clientDataEpoch int64) *HubSubscription {
	subCtx, cancel := context.WithCancel(ctx)
	now := h.clock().UTC()

	h.mu.Lock()
	state := h.ownerStateLocked(ownerID)
	h.pruneRingLocked(state, now)

	h.nextID++
	sub := &hubSubscriber{
		id:         h.nextID,
		ownerID:    ownerID,
		live:       make(chan HubFrame, h.subBuf),
		overflowCh: make(chan struct{}, 1),
		done:       make(chan struct{}),
	}
	state.subs[sub.id] = sub

	watermark := state.nextSeq - 1
	var initial []HubFrame

	needSync := false
	syncReason := ""
	serverDataEpoch := h.DataEpoch()
	switch {
	case clientDataEpoch > 0 && clientDataEpoch != serverDataEpoch:
		needSync = true
		syncReason = "data_epoch_changed"
	case clientEpoch == "" && lastWSSeq == 0:
	case clientEpoch != h.epoch:
		needSync = true
		syncReason = "hub_epoch_mismatch"
	case lastWSSeq > watermark:
		needSync = true
		syncReason = "seq_ahead"
	case lastWSSeq < watermark:
		if len(state.ring) == 0 || state.ring[0].frame.WSSeq > lastWSSeq+1 {
			needSync = true
			syncReason = "ring_evicted"
		} else {
			for i := range state.ring {
				seq := state.ring[i].frame.WSSeq
				if seq > lastWSSeq && seq <= watermark {
					initial = append(initial, cloneHubFrame(&state.ring[i].frame))
				}
			}
		}
	}

	if needSync {
		initial = append(initial, h.systemFrame(HubTypeSyncRequired, watermark, syncReason))
	}
	initial = append(initial, h.systemFrame(HubTypeResumed, watermark, ""))
	h.mu.Unlock()

	out := make(chan HubFrame, h.subBuf)
	hs := &HubSubscription{
		hub:    h,
		sub:    sub,
		out:    out,
		cancel: cancel,
		done:   make(chan struct{}),
	}
	go hs.pump(subCtx, initial, watermark)
	return hs
}

func (h *SessionHub) systemFrame(kind string, latestSeq uint64, reason string) HubFrame {
	raw, err := json.Marshal(hubSystemPayload{
		HubEpoch:    h.epoch,
		DataEpoch:   h.DataEpoch(),
		LatestWSSeq: latestSeq,
		Reason:      reason,
	})
	if err != nil {
		raw = []byte(`{}`)
	}
	return HubFrame{
		HubEpoch: h.epoch,
		Stream:   HubStreamSystem,
		Type:     kind,
		Payload:  raw,
	}
}

func (h *SessionHub) unsubscribe(sub *hubSubscriber) {
	if h == nil || sub == nil {
		return
	}
	sub.closeOnce.Do(func() {
		h.mu.Lock()
		if state := h.owners[sub.ownerID]; state != nil {
			delete(state.subs, sub.id)
		}
		h.mu.Unlock()
		close(sub.done)
	})
}

func (s *HubSubscription) Frames() <-chan HubFrame {
	if s == nil {
		return nil
	}
	return s.out
}

func (s *HubSubscription) Close() {
	if s == nil {
		return
	}
	s.closeOnce.Do(func() {
		s.cancel()
		s.hub.unsubscribe(s.sub)
	})
	<-s.done
}

func (s *HubSubscription) emit(ctx context.Context, frame *HubFrame) bool {
	select {
	case s.out <- *frame:
		return true
	case <-ctx.Done():
		return false
	}
}

func (s *HubSubscription) pump(ctx context.Context, initial []HubFrame, watermark uint64) {
	defer func() {
		s.hub.unsubscribe(s.sub)
		close(s.out)
		close(s.done)
	}()

	for i := range initial {
		if !s.emit(ctx, &initial[i]) {
			return
		}
	}

	lastDelivered := watermark
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.sub.done:
			return
		case <-s.sub.overflowCh:
			for {
				select {
				case frame := <-s.sub.live:
					if frame.WSSeq > lastDelivered {
						lastDelivered = frame.WSSeq
					}
				default:
					goto drained
				}
			}
		drained:
			latest := s.hub.LatestSeq(s.sub.ownerID)
			if latest > lastDelivered {
				lastDelivered = latest
			}
			sf := s.hub.systemFrame(HubTypeSyncRequired, latest, "slow_consumer")
			if !s.emit(ctx, &sf) {
				return
			}
		case frame := <-s.sub.live:
			if frame.WSSeq <= lastDelivered {
				continue
			}
			lastDelivered = frame.WSSeq
			if !s.emit(ctx, &frame) {
				return
			}
		}
	}
}
