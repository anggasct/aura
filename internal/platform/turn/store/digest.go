package turnstore

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/anggasct/aura/internal/platform/turn"
)

const eventRangeDigestDomain = "aura-session-events/v1\n"

func ComputeEventRangeDigest(events []turn.Event) (string, error) {
	hasher := sha256.New()
	_, _ = hasher.Write([]byte(eventRangeDigestDomain))

	var prevSeq uint64
	for i := range events {
		ev := &events[i]
		if ev.Sequence == 0 || (i > 0 && ev.Sequence <= prevSeq) {
			return "", errorf(ErrorCodeReplayEventInvalid, fmt.Sprintf("event %d has non-monotonic sequence %d", i, ev.Sequence))
		}
		if ev.SchemaVersion == 0 {
			return "", errorf(ErrorCodeReplayEventInvalid, fmt.Sprintf("event sequence %d has invalid schema_version 0", ev.Sequence))
		}
		if ev.CreatedAt.IsZero() {
			return "", errorf(ErrorCodeReplayEventInvalid, fmt.Sprintf("event sequence %d has missing created_at", ev.Sequence))
		}
		payloadCanon, err := canonicalJSON(ev.Payload)
		if err != nil {
			return "", errorf(ErrorCodeReplayEventInvalid, fmt.Sprintf("event sequence %d has invalid payload_json", ev.Sequence))
		}
		usageCanon, err := canonicalJSONOrEmpty(ev.ProviderUsage)
		if err != nil {
			return "", errorf(ErrorCodeReplayEventInvalid, fmt.Sprintf("event sequence %d has invalid provider_usage_json", ev.Sequence))
		}
		line, err := json.Marshal([]any{
			ev.ID,
			ev.Sequence,
			ev.TurnID,
			ev.InvocationID,
			ev.Branch,
			ev.Author,
			ev.Kind,
			ev.SchemaVersion,
			payloadCanon,
			usageCanon,
			ev.CreatedAt.UTC().Format(time.RFC3339Nano),
		})
		if err != nil {
			return "", errorf(ErrorCodeReplayEventInvalid, fmt.Sprintf("encode event sequence %d: %v", ev.Sequence, err))
		}
		_, _ = hasher.Write(line)
		_, _ = hasher.Write([]byte{'\n'})
		prevSeq = ev.Sequence
	}
	return "sha256:" + hex.EncodeToString(hasher.Sum(nil)), nil
}

func canonicalJSON(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "", errorf(ErrorCodeReplayEventInvalid, "json value must not be empty")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return "", err
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return "", errorf(ErrorCodeReplayEventInvalid, "trailing tokens after json value")
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

func canonicalJSONOrEmpty(raw json.RawMessage) (string, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return "", nil
	}
	return canonicalJSON(raw)
}
