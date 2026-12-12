package voice

import (
	"slices"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/speech"
)

const (
	minJitterSlots = 2
	maxJitterSlots = 50
)

type jitterSlot struct {
	occupied  bool
	seq       uint16
	arrivedAt time.Time
	frame     speech.AudioFrame
}

type JitterStats struct {
	DroppedOverflow uint64
	DroppedLate     uint64
	GapsObserved    uint64
}

type JitterBuffer struct {
	mu              sync.Mutex
	slots           []jitterSlot
	capacity        int
	window          time.Duration
	initialized     bool
	head            int
	baseSeq         uint16
	buffered        int
	pendingGap      bool
	droppedOverflow uint64
	droppedLate     uint64
	gapsObserved    uint64
}

func NewJitterBuffer(window time.Duration) *JitterBuffer {
	slots := int(window / speech.OpusFrameDuration)
	slots = max(minJitterSlots, min(slots, maxJitterSlots))
	return &JitterBuffer{
		slots:    make([]jitterSlot, slots),
		capacity: slots,
		window:   time.Duration(slots) * speech.OpusFrameDuration,
	}
}

func (j *JitterBuffer) Capacity() int {
	if j == nil {
		return 0
	}
	return j.capacity
}

func (j *JitterBuffer) Push(seq uint16, frame speech.AudioFrame) (dropped int) {
	if j == nil {
		return 0
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	frame.PCM16 = slices.Clone(frame.PCM16)
	frame.Seq = uint32(seq)
	arrived := frame.Timestamp
	if arrived.IsZero() {
		arrived = time.Now()
	}

	if !j.initialized {
		j.initialized = true
		j.head = 0
		j.baseSeq = seq
		j.slots[0] = jitterSlot{occupied: true, seq: seq, arrivedAt: arrived, frame: frame}
		j.buffered = 1
		return 0
	}

	delta := seq - j.baseSeq
	diff := int(delta)
	if delta >= 0x8000 {
		diff -= 0x10000
	}
	if diff < 0 {
		j.droppedLate++
		return 1
	}

	if diff >= j.capacity {
		advance := diff - j.capacity + 1
		if advance >= j.capacity {
			dropped = j.buffered
			for i := range j.slots {
				j.slots[i] = jitterSlot{}
			}
			j.head = 0
			j.baseSeq = seq
			j.buffered = 1
			j.pendingGap = true
			j.droppedOverflow += uint64(max(dropped, 1))
			j.gapsObserved++
			j.slots[0] = jitterSlot{occupied: true, seq: seq, arrivedAt: arrived, frame: frame}
			return max(dropped, 1)
		}
		for range advance {
			if j.slots[j.head].occupied {
				j.slots[j.head] = jitterSlot{}
				j.buffered--
				dropped++
			}
			j.head = (j.head + 1) % j.capacity
			j.baseSeq++
		}
		j.pendingGap = true
		j.droppedOverflow += uint64(max(dropped, 1))
		j.gapsObserved++
		diff = j.capacity - 1
	}

	slotIdx := (j.head + diff) % j.capacity
	if j.slots[slotIdx].occupied && j.slots[slotIdx].seq == seq {
		return dropped
	}
	if !j.slots[slotIdx].occupied {
		j.buffered++
	}
	j.slots[slotIdx] = jitterSlot{occupied: true, seq: seq, arrivedAt: arrived, frame: frame}
	return dropped
}

func (j *JitterBuffer) PopReady(now time.Time) (speech.AudioFrame, bool) {
	if j == nil {
		return speech.AudioFrame{}, false
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if !j.initialized || j.buffered == 0 {
		return speech.AudioFrame{}, false
	}
	if j.slots[j.head].occupied && j.slots[j.head].seq == j.baseSeq {
		return j.popHeadLocked(), true
	}
	if !j.shouldSkipMissingHeadLocked(now) {
		return speech.AudioFrame{}, false
	}
	return j.popNextOccupiedLocked()
}

func (j *JitterBuffer) Pop() (speech.AudioFrame, bool) {
	if j == nil {
		return speech.AudioFrame{}, false
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if !j.initialized || j.buffered == 0 {
		return speech.AudioFrame{}, false
	}
	if j.slots[j.head].occupied && j.slots[j.head].seq == j.baseSeq {
		return j.popHeadLocked(), true
	}
	return j.popNextOccupiedLocked()
}

func (j *JitterBuffer) popHeadLocked() speech.AudioFrame {
	frame := j.slots[j.head].frame
	j.slots[j.head] = jitterSlot{}
	j.buffered--
	j.head = (j.head + 1) % j.capacity
	j.baseSeq++
	if j.pendingGap {
		frame.Gap = true
		j.pendingGap = false
	}
	return frame
}

func (j *JitterBuffer) shouldSkipMissingHeadLocked(now time.Time) bool {
	if j.buffered >= j.capacity-1 {
		return true
	}
	for offset := 1; offset < j.capacity; offset++ {
		idx := (j.head + offset) % j.capacity
		if j.slots[idx].occupied {
			if !now.IsZero() && !j.slots[idx].arrivedAt.IsZero() && now.Sub(j.slots[idx].arrivedAt) >= j.window {
				return true
			}
			return false
		}
	}
	return false
}

func (j *JitterBuffer) popNextOccupiedLocked() (speech.AudioFrame, bool) {
	for range j.capacity {
		if j.slots[j.head].occupied && j.slots[j.head].seq == j.baseSeq {
			return j.popHeadLocked(), true
		}
		j.slots[j.head] = jitterSlot{}
		j.head = (j.head + 1) % j.capacity
		j.baseSeq++
		if !j.pendingGap {
			j.pendingGap = true
			j.gapsObserved++
		}
	}
	return speech.AudioFrame{}, false
}

func (j *JitterBuffer) Flush() {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	for i := range j.slots {
		j.slots[i] = jitterSlot{}
	}
	j.initialized = false
	j.head = 0
	j.baseSeq = 0
	j.buffered = 0
	j.pendingGap = false
}

func (j *JitterBuffer) Stats() JitterStats {
	if j == nil {
		return JitterStats{}
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return JitterStats{
		DroppedOverflow: j.droppedOverflow,
		DroppedLate:     j.droppedLate,
		GapsObserved:    j.gapsObserved,
	}
}
