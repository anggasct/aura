package slack

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

func TestVerifyRequestSignature(t *testing.T) {
	now := time.Date(2026, 12, 19, 18, 0, 0, 0, time.UTC)
	secretVal := "slack-signing-secret-canary-9981"
	body := []byte(`{"type":"url_verification","challenge":"abc123"}`)
	ts := strconv.FormatInt(now.Unix(), 10)
	validSig := ComputeSignature(secretVal, ts, body)

	t.Run("valid signature passes", func(t *testing.T) {
		h := http.Header{}
		h.Set(headerTimestamp, ts)
		h.Set(headerSignature, validSig)
		if err := VerifyRequestSignature(h, body, secretVal, now); err != nil {
			t.Fatalf("VerifyRequestSignature() = %v, want nil", err)
		}
	})

	t.Run("raw body mutation rejected", func(t *testing.T) {
		h := http.Header{}
		h.Set(headerTimestamp, ts)
		h.Set(headerSignature, validSig)
		mutated := []byte(`{"type":"url_verification","challenge":"abc124"}`)
		err := VerifyRequestSignature(h, mutated, secretVal, now)
		if !fault.HasCode(err, ErrorCodeSignatureInvalid) {
			t.Fatalf("err = %v, want %s", err, ErrorCodeSignatureInvalid)
		}
		if strings.Contains(err.Error(), secretVal) {
			t.Fatalf("error leaked signing secret: %q", err.Error())
		}
	})

	t.Run("stale timestamp rejected", func(t *testing.T) {
		oldTS := strconv.FormatInt(now.Add(-6*time.Minute).Unix(), 10)
		h := http.Header{}
		h.Set(headerTimestamp, oldTS)
		h.Set(headerSignature, ComputeSignature(secretVal, oldTS, body))
		if err := VerifyRequestSignature(h, body, secretVal, now); !fault.HasCode(err, ErrorCodeSignatureInvalid) {
			t.Fatalf("stale err = %v, want %s", err, ErrorCodeSignatureInvalid)
		}
	})

	t.Run("future timestamp rejected", func(t *testing.T) {
		futureTS := strconv.FormatInt(now.Add(6*time.Minute).Unix(), 10)
		h := http.Header{}
		h.Set(headerTimestamp, futureTS)
		h.Set(headerSignature, ComputeSignature(secretVal, futureTS, body))
		if err := VerifyRequestSignature(h, body, secretVal, now); !fault.HasCode(err, ErrorCodeSignatureInvalid) {
			t.Fatalf("future err = %v, want %s", err, ErrorCodeSignatureInvalid)
		}
	})

	t.Run("duplicate headers rejected", func(t *testing.T) {
		h := http.Header{}
		h.Add(headerTimestamp, ts)
		h.Add(headerTimestamp, ts)
		h.Set(headerSignature, validSig)
		if err := VerifyRequestSignature(h, body, secretVal, now); !fault.HasCode(err, ErrorCodeSignatureInvalid) {
			t.Fatalf("duplicate header err = %v, want %s", err, ErrorCodeSignatureInvalid)
		}
	})

	t.Run("wrong prefix or hex length rejected", func(t *testing.T) {
		h := http.Header{}
		h.Set(headerTimestamp, ts)
		h.Set(headerSignature, "v1="+strings.Repeat("a", 64))
		if err := VerifyRequestSignature(h, body, secretVal, now); !fault.HasCode(err, ErrorCodeSignatureInvalid) {
			t.Fatalf("wrong version err = %v, want %s", err, ErrorCodeSignatureInvalid)
		}
	})
}

func FuzzVerifyRequestSignature(f *testing.F) {
	now := time.Date(2026, 12, 19, 18, 0, 0, 0, time.UTC)
	ts := strconv.FormatInt(now.Unix(), 10)
	f.Add(ts, "v0="+strings.Repeat("0", 64), []byte(`{"type":"event_callback"}`))
	f.Add("", "", []byte{})
	f.Add("not-a-ts", "v0=xyz", []byte("payload=abc"))
	f.Fuzz(func(t *testing.T, tsHeader, sigHeader string, body []byte) {
		h := http.Header{}
		if tsHeader != "" {
			h.Set(headerTimestamp, tsHeader)
		}
		if sigHeader != "" {
			h.Set(headerSignature, sigHeader)
		}
		err := VerifyRequestSignature(h, body, "fuzz-secret-value", now)
		if err != nil && strings.Contains(err.Error(), "fuzz-secret-value") {
			t.Fatalf("error leaked secret: %v", err)
		}
	})
}
