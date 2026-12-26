package meetings

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync"
)

type ephemeralCluster struct {
	label   string
	meanZCR float64
	count   int
}

type sessionDiarizationState struct {
	platformLabels map[string]string
	remoteClusters []ephemeralCluster
	monoClusters   []ephemeralCluster
	nextRemoteIdx  int
	nextSpeakerIdx int
}

type AcousticDiarizer struct {
	mu       sync.Mutex
	sessions map[string]*sessionDiarizationState
}

func NewAcousticDiarizer() *AcousticDiarizer {
	return &AcousticDiarizer{
		sessions: make(map[string]*sessionDiarizationState),
	}
}

func assignCluster(clusters *[]ephemeralCluster, nextIdx *int, prefix string, zcr float64) string {
	for i := range *clusters {
		if math.Abs((*clusters)[i].meanZCR-zcr) < 0.08 {
			c := &(*clusters)[i]
			c.meanZCR = (c.meanZCR*float64(c.count) + zcr) / float64(c.count+1)
			c.count++
			return c.label
		}
	}
	if len(*clusters) < 8 {
		*nextIdx++
		label := fmt.Sprintf("%s %d", prefix, *nextIdx)
		*clusters = append(*clusters, ephemeralCluster{
			label:   label,
			meanZCR: zcr,
			count:   1,
		})
		return label
	}
	bestIdx := 0
	bestDist := math.Abs((*clusters)[0].meanZCR - zcr)
	for i := 1; i < len(*clusters); i++ {
		dist := math.Abs((*clusters)[i].meanZCR - zcr)
		if dist < bestDist {
			bestDist = dist
			bestIdx = i
		}
	}
	return (*clusters)[bestIdx].label
}

func (d *AcousticDiarizer) AssignSpeaker(_ context.Context, meetingID string, frame *DiarizedAudioFrame) (speakerLabel string, isOwner bool) {
	if frame == nil {
		return "Speaker 1", false
	}
	d.mu.Lock()
	defer d.mu.Unlock()

	st := d.sessions[meetingID]
	if st == nil {
		st = &sessionDiarizationState{
			platformLabels: make(map[string]string),
		}
		d.sessions[meetingID] = st
	}

	if user := strings.TrimSpace(frame.PlatformUser); user != "" {
		if existing, ok := st.platformLabels[user]; ok {
			return existing, false
		}
		st.platformLabels[user] = user
		return user, false
	}

	if hint := strings.TrimSpace(frame.SpeakerHint); hint != "" {
		return hint, strings.EqualFold(hint, "owner")
	}

	if frame.Channel == 0 && frame.Frame.Channels >= 2 {
		return "Owner", true
	}

	zcr := computeZeroCrossingRate(frame.Frame.PCM16)
	if frame.Channel == 1 && frame.Frame.Channels >= 2 {
		return assignCluster(&st.remoteClusters, &st.nextRemoteIdx, "Remote", zcr), false
	}

	return assignCluster(&st.monoClusters, &st.nextSpeakerIdx, "Speaker", zcr), false
}

func (d *AcousticDiarizer) ResetSession(meetingID string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.sessions, meetingID)
}

func decodePCM16Sample(lo, hi byte) int {
	v := int(lo) | int(hi)<<8
	if v >= 0x8000 {
		v -= 0x10000
	}
	return v
}

func computeZeroCrossingRate(pcm16 []byte) float64 {
	samples := len(pcm16) / 2
	if samples < 2 {
		return 0
	}
	crossings := 0
	prev := decodePCM16Sample(pcm16[0], pcm16[1])
	for i := 1; i < samples; i++ {
		cur := decodePCM16Sample(pcm16[i*2], pcm16[i*2+1])
		if (prev >= 0 && cur < 0) || (prev < 0 && cur >= 0) {
			crossings++
		}
		prev = cur
	}
	return float64(crossings) / float64(samples-1)
}
