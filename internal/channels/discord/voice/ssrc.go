package voice

import (
	"strings"
	"sync"
)

const maxTrackedParticipants = 256

type SSRCTracker struct {
	mu          sync.RWMutex
	ownerUserID string
	ssrcToUser  map[uint32]string
	userToSSRC  map[string]uint32
}

func NewSSRCTracker(ownerUserID string) (*SSRCTracker, error) {
	owner := strings.TrimSpace(ownerUserID)
	if owner == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "owner user id must not be empty")
	}
	return &SSRCTracker{
		ownerUserID: owner,
		ssrcToUser:  make(map[uint32]string),
		userToSSRC:  make(map[string]uint32),
	}, nil
}

func (t *SSRCTracker) OwnerUserID() string {
	if t == nil {
		return ""
	}
	return t.ownerUserID
}

func (t *SSRCTracker) Bind(userID string, ssrc uint32) {
	if t == nil || ssrc == 0 {
		return
	}
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if prevSSRC, exists := t.userToSSRC[uid]; exists && prevSSRC != ssrc {
		delete(t.ssrcToUser, prevSSRC)
	}
	if prevUser, exists := t.ssrcToUser[ssrc]; exists && prevUser != uid {
		delete(t.userToSSRC, prevUser)
	}
	if _, exists := t.userToSSRC[uid]; !exists && len(t.userToSSRC) >= maxTrackedParticipants && uid != t.ownerUserID {
		return
	}
	t.userToSSRC[uid] = ssrc
	t.ssrcToUser[ssrc] = uid
}

func (t *SSRCTracker) UnbindUser(userID string) {
	if t == nil {
		return
	}
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if ssrc, exists := t.userToSSRC[uid]; exists {
		delete(t.ssrcToUser, ssrc)
		delete(t.userToSSRC, uid)
	}
}

func (t *SSRCTracker) Reset() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	clear(t.ssrcToUser)
	clear(t.userToSSRC)
}

func (t *SSRCTracker) IsOwnerSSRC(ssrc uint32) bool {
	if t == nil || ssrc == 0 {
		return false
	}
	t.mu.RLock()
	uid, ok := t.ssrcToUser[ssrc]
	t.mu.RUnlock()
	return ok && uid == t.ownerUserID
}

func (t *SSRCTracker) UserForSSRC(ssrc uint32) (string, bool) {
	if t == nil || ssrc == 0 {
		return "", false
	}
	t.mu.RLock()
	uid, ok := t.ssrcToUser[ssrc]
	t.mu.RUnlock()
	return uid, ok
}
