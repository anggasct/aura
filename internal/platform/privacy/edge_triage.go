package privacy

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	FrameEdgeTriageResult = "device.edge_triage_result"
	maxSeenTriageEvents   = 4096
)

type EdgeTriageResult struct {
	EventID         string  `json:"event_id"`
	DeviceID        string  `json:"device_id"`
	OccurredAt      string  `json:"occurred_at"`
	IntentClass     string  `json:"intent_class"`
	Confidence      float64 `json:"confidence"`
	SummaryRedacted string  `json:"summary_redacted"`
	LocalModelID    string  `json:"local_model_id"`
	SigAlg          string  `json:"sig_alg"`
	SignatureB64    string  `json:"signature_b64"`
}

type EdgeTriageEvent struct {
	EventID         string
	DeviceID        string
	OccurredAt      time.Time
	IntentClass     string
	Confidence      float64
	SummaryRedacted string
	LocalModelID    string
	Tainted         bool
	Advisory        bool
}

type EdgeTriageSink func(ctx context.Context, event EdgeTriageEvent) error

type canonicalEdgeTriagePayload struct {
	Type            string `json:"type"`
	EventID         string `json:"event_id"`
	DeviceID        string `json:"device_id"`
	OccurredAt      string `json:"occurred_at"`
	IntentClass     string `json:"intent_class"`
	Confidence      string `json:"confidence"`
	SummaryRedacted string `json:"summary_redacted"`
	LocalModelID    string `json:"local_model_id"`
}

func CanonicalEdgeTriageSigningPayload(res *EdgeTriageResult) []byte {
	if res == nil {
		return nil
	}
	raw, err := json.Marshal(canonicalEdgeTriagePayload{
		Type:            FrameEdgeTriageResult,
		EventID:         strings.TrimSpace(res.EventID),
		DeviceID:        strings.TrimSpace(res.DeviceID),
		OccurredAt:      strings.TrimSpace(res.OccurredAt),
		IntentClass:     strings.TrimSpace(res.IntentClass),
		Confidence:      fmt.Sprintf("%.6f", res.Confidence),
		SummaryRedacted: res.SummaryRedacted,
		LocalModelID:    strings.TrimSpace(res.LocalModelID),
	})
	if err != nil {
		return nil
	}
	return raw
}

func sigFormatForAlg(keyAlg, sigAlg string) string {
	alg := strings.ToLower(strings.TrimSpace(sigAlg))
	switch alg {
	case appdevice.KeyAlgEd25519:
		return appdevice.SigFormatEd25519
	case appdevice.SigFormatASN1DER, "ecdsa_p256_asn1_der", appdevice.KeyAlgECDSAP256:
		return appdevice.SigFormatASN1DER
	case appdevice.SigFormatP1363, "ecdsa_p256_p1363":
		return appdevice.SigFormatP1363
	}
	if strings.EqualFold(strings.TrimSpace(keyAlg), appdevice.KeyAlgEd25519) {
		return appdevice.SigFormatEd25519
	}
	return ""
}

type EdgeTriageService struct {
	mu           sync.Mutex
	seen         map[string]struct{}
	seenOrder    []string
	secretScreen secret.Screen
	onEvent      EdgeTriageSink
}

func NewEdgeTriageService(secretScreen secret.Screen, onEvent EdgeTriageSink) *EdgeTriageService {
	return &EdgeTriageService{
		seen:         make(map[string]struct{}),
		secretScreen: secretScreen,
		onEvent:      onEvent,
	}
}

func (s *EdgeTriageService) VerifyAndIngest(ctx context.Context, dev *appdevice.Device, res *EdgeTriageResult) (event EdgeTriageEvent, duplicate bool, err error) {
	if dev == nil || strings.TrimSpace(dev.ID) == "" || !dev.Active() {
		return EdgeTriageEvent{}, false, newError(ErrorCodeTriageInvalidPayload, "active authenticated device is required")
	}
	if res == nil {
		return EdgeTriageEvent{}, false, newError(ErrorCodeTriageInvalidPayload, "edge triage payload is required")
	}
	eventID := strings.TrimSpace(res.EventID)
	if eventID == "" {
		return EdgeTriageEvent{}, false, newError(ErrorCodeTriageInvalidPayload, "event_id is required")
	}
	if strings.TrimSpace(res.DeviceID) != dev.ID {
		return EdgeTriageEvent{}, false, newError(ErrorCodeTriageInvalidPayload, "device_id does not match authenticated device")
	}
	occurredAt, err := time.Parse(time.RFC3339, strings.TrimSpace(res.OccurredAt))
	if err != nil {
		return EdgeTriageEvent{}, false, wrapError(ErrorCodeTriageInvalidPayload, "occurred_at must be RFC3339", err)
	}
	if strings.TrimSpace(res.IntentClass) == "" {
		return EdgeTriageEvent{}, false, newError(ErrorCodeTriageInvalidPayload, "intent_class is required")
	}
	if math.IsNaN(res.Confidence) || math.IsInf(res.Confidence, 0) || res.Confidence < 0 || res.Confidence > 1 {
		return EdgeTriageEvent{}, false, newError(ErrorCodeTriageInvalidPayload, "confidence must be a finite number between 0 and 1")
	}
	if strings.TrimSpace(res.LocalModelID) == "" {
		return EdgeTriageEvent{}, false, newError(ErrorCodeTriageInvalidPayload, "local_model_id is required")
	}
	if pattern, matched := secret.MatchSensitive(res.SummaryRedacted, s.secretScreen); matched {
		return EdgeTriageEvent{}, false, errorf(ErrorCodeSecretBlocked, "summary_redacted contains secret material (%s)", pattern)
	}

	sigFormat := sigFormatForAlg(dev.PublicKeyAlg, res.SigAlg)
	if sigFormat == "" || strings.TrimSpace(res.SignatureB64) == "" {
		return EdgeTriageEvent{}, false, newError(ErrorCodeTriageInvalidSignature, "missing or unsupported signature algorithm")
	}
	canonical := CanonicalEdgeTriageSigningPayload(res)
	if err := appdevice.VerifyDeviceUnlockSignature(dev.PublicKeyAlg, dev.PublicKeyB64, canonical, sigFormat, res.SignatureB64); err != nil {
		return EdgeTriageEvent{}, false, wrapError(ErrorCodeTriageInvalidSignature, "edge triage signature verification failed", err)
	}

	seenKey := dev.ID + "\x00" + eventID
	ev := EdgeTriageEvent{
		EventID:         eventID,
		DeviceID:        dev.ID,
		OccurredAt:      occurredAt,
		IntentClass:     strings.TrimSpace(res.IntentClass),
		Confidence:      res.Confidence,
		SummaryRedacted: res.SummaryRedacted,
		LocalModelID:    strings.TrimSpace(res.LocalModelID),
		Tainted:         true,
		Advisory:        true,
	}

	s.mu.Lock()
	if _, exists := s.seen[seenKey]; exists {
		s.mu.Unlock()
		return ev, true, nil
	}
	s.mu.Unlock()

	if s.onEvent != nil {
		if err := s.onEvent(ctx, ev); err != nil {
			return EdgeTriageEvent{}, false, err
		}
	}

	s.mu.Lock()
	if _, exists := s.seen[seenKey]; !exists {
		s.seen[seenKey] = struct{}{}
		s.seenOrder = append(s.seenOrder, seenKey)
		if len(s.seenOrder) > maxSeenTriageEvents {
			evict := s.seenOrder[0]
			s.seenOrder = s.seenOrder[1:]
			delete(s.seen, evict)
		}
	}
	s.mu.Unlock()

	return ev, false, nil
}

func (s *EdgeTriageService) HandleEdgeTriage(ctx context.Context, dev *appdevice.Device, frame *turn.HubFrame) error {
	if frame == nil {
		return newError(ErrorCodeTriageInvalidPayload, "missing hub frame")
	}
	var payload EdgeTriageResult
	if err := json.Unmarshal(frame.Payload, &payload); err != nil {
		return wrapError(ErrorCodeTriageInvalidPayload, "invalid device.edge_triage_result JSON payload", err)
	}
	_, _, err := s.VerifyAndIngest(ctx, dev, &payload)
	return err
}
