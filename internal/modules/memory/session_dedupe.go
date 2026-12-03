package memory

import (
	"crypto/sha256"
	"sync"
	"time"
)

const (
	maxTrackedRecallSessions = 512
	maxTrackedDocsPerSession = 256
)

type trackedRecallDoc struct {
	docID string
	hash  [32]byte
}

type sessionRecallState struct {
	compactedUpTo uint64
	order         []trackedRecallDoc
	docIDs        map[string]string
	hashes        map[[32]byte]string
	summaryHash   [32]byte
	summaryTurn   string
	lastUsed      time.Time
}

type sessionRecallTracker struct {
	mu       sync.Mutex
	sessions map[string]*sessionRecallState
}

func newSessionRecallTracker() *sessionRecallTracker {
	return &sessionRecallTracker{
		sessions: make(map[string]*sessionRecallState),
	}
}

func (t *sessionRecallTracker) stateLocked(sessionID string, compactedUpTo uint64, now time.Time) *sessionRecallState {
	state, ok := t.sessions[sessionID]
	if !ok {
		if len(t.sessions) >= maxTrackedRecallSessions {
			t.evictOldestLocked()
		}
		state = &sessionRecallState{
			compactedUpTo: compactedUpTo,
			docIDs:        make(map[string]string),
			hashes:        make(map[[32]byte]string),
			lastUsed:      now,
		}
		t.sessions[sessionID] = state
		return state
	}
	if compactedUpTo > state.compactedUpTo {
		state.compactedUpTo = compactedUpTo
		state.order = nil
		clear(state.docIDs)
		clear(state.hashes)
		state.summaryHash = [32]byte{}
		state.summaryTurn = ""
	}
	state.lastUsed = now
	return state
}

func (t *sessionRecallTracker) evictOldestLocked() {
	var oldestID string
	var oldestAt time.Time
	first := true
	for id, st := range t.sessions {
		if first || st.lastUsed.Before(oldestAt) {
			oldestID = id
			oldestAt = st.lastUsed
			first = false
		}
	}
	if oldestID != "" {
		delete(t.sessions, oldestID)
	}
}

func (s *sessionRecallState) recordDoc(docID string, hash [32]byte, turnID string) {
	if docID != "" {
		s.docIDs[docID] = turnID
	}
	s.hashes[hash] = turnID
	s.order = append(s.order, trackedRecallDoc{docID: docID, hash: hash})
	for len(s.order) > maxTrackedDocsPerSession {
		evicted := s.order[0]
		s.order = s.order[1:]
		if evicted.docID != "" && !s.orderContainsDocID(evicted.docID) {
			delete(s.docIDs, evicted.docID)
		}
		if !s.orderContainsHash(evicted.hash) {
			delete(s.hashes, evicted.hash)
		}
	}
}

func (s *sessionRecallState) orderContainsDocID(docID string) bool {
	for i := range s.order {
		if s.order[i].docID == docID {
			return true
		}
	}
	return false
}

func (s *sessionRecallState) orderContainsHash(hash [32]byte) bool {
	for i := range s.order {
		if s.order[i].hash == hash {
			return true
		}
	}
	return false
}

func recallContentHash(content string) [32]byte {
	return sha256.Sum256([]byte(normalizeRecallContent(content)))
}

func servedByEarlierTurn(servedTurn, currentTurn string) bool {
	return servedTurn != "" && servedTurn != currentTurn
}

func (t *sessionRecallTracker) skipFunc(sessionID, turnID string, compactedUpTo uint64) func(*RecallDocument) bool {
	if t == nil || sessionID == "" || turnID == "" {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	state, ok := t.sessions[sessionID]
	if !ok || compactedUpTo > state.compactedUpTo || (len(state.docIDs) == 0 && len(state.hashes) == 0) {
		return nil
	}
	seenIDs := make(map[string]struct{}, len(state.docIDs))
	for id, servedTurn := range state.docIDs {
		if servedByEarlierTurn(servedTurn, turnID) {
			seenIDs[id] = struct{}{}
		}
	}
	seenHashes := make(map[[32]byte]struct{}, len(state.hashes))
	for h, servedTurn := range state.hashes {
		if servedByEarlierTurn(servedTurn, turnID) {
			seenHashes[h] = struct{}{}
		}
	}
	if len(seenIDs) == 0 && len(seenHashes) == 0 {
		return nil
	}
	return func(doc *RecallDocument) bool {
		if doc == nil {
			return false
		}
		if _, ok := seenIDs[doc.ID]; ok {
			return true
		}
		_, ok := seenHashes[recallContentHash(doc.Content)]
		return ok
	}
}

func (t *sessionRecallTracker) filter(sessionID, turnID string, compactedUpTo uint64, now time.Time, result *RecallContext) {
	if t == nil || sessionID == "" || turnID == "" || result == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.stateLocked(sessionID, compactedUpTo, now)
	kept := result.Documents[:0]
	for i := range result.Documents {
		doc := result.Documents[i]
		hash := recallContentHash(doc.Content)
		if servedByEarlierTurn(state.docIDs[doc.ID], turnID) || servedByEarlierTurn(state.hashes[hash], turnID) {
			continue
		}
		kept = append(kept, doc)
	}
	for i := len(kept); i < len(result.Documents); i++ {
		result.Documents[i] = RecallDocument{}
	}
	result.Documents = kept
	if result.Summary != "" && len(kept) == 0 {
		sh := recallContentHash(result.Summary)
		if sh == state.summaryHash && servedByEarlierTurn(state.summaryTurn, turnID) {
			result.Summary = ""
		}
	}
}

func (t *sessionRecallTracker) record(sessionID, turnID string, compactedUpTo uint64, now time.Time, result *RecallContext) {
	if t == nil || sessionID == "" || turnID == "" || result == nil {
		return
	}
	if len(result.Documents) == 0 && result.Summary == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.stateLocked(sessionID, compactedUpTo, now)
	for i := range result.Documents {
		doc := &result.Documents[i]
		state.recordDoc(doc.ID, recallContentHash(doc.Content), turnID)
	}
	if result.Summary != "" {
		state.summaryHash = recallContentHash(result.Summary)
		state.summaryTurn = turnID
	}
}
