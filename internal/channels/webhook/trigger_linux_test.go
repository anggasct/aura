//go:build linux

package webhook

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/trigger"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	platformwebhook "github.com/anggasct/aura/internal/platform/webhook"
)

type staticTriggerScriptSource struct {
	content []byte
	digest  string
}

func (s staticTriggerScriptSource) ResolveAndVerify(_ context.Context, _, _, _ string) (content []byte, actualSHA256 string, err error) {
	return s.content, s.digest, nil
}

func TestWebhookTriggerHTTPE2EOversizedAndNoop(t *testing.T) {
	t.Parallel()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), platformwebhook.Schema())
	executions, err := platformwebhook.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	sessions := turnstore.NewSessionService(db)
	turns := turnstore.NewTurnStore(db)
	rt := &captureWebhookRuntime{}

	scriptBody := []byte("#!/bin/sh\nprintf '{\"triggered\":false}\\n'\n")
	sum := sha256.Sum256(scriptBody)
	digest := hex.EncodeToString(sum[:])

	sandboxRunner := trigger.NewSandboxRunner(&trigger.SandboxRunnerConfig{
		Scripts:     staticTriggerScriptSource{content: scriptBody, digest: digest},
		StagingRoot: filepath.Join(t.TempDir(), "trigger-runs"),
	})

	now := time.Date(2026, 12, 1, 14, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	secretVal := "e2e-webhook-secret-0123456789abcdef"

	ring, err := NewKeyRing([]KeyEntry{{ID: "primary", SecretEnv: "WH_SECRET"}}, func(name string) (string, error) {
		if name == "WH_SECRET" {
			return secretVal, nil
		}
		return "", errors.New("secret unavailable")
	})
	if err != nil {
		t.Fatalf("NewKeyRing: %v", err)
	}
	limiter, err := NewRateLimiter(60, clock)
	if err != nil {
		t.Fatalf("NewRateLimiter: %v", err)
	}

	noopEval := &stubWebhookTriggerEval{outcome: trigger.Outcome{Status: trigger.StatusNoop, Summary: "quiet"}}
	trigHandler, err := NewTriggerEventHandler(&TriggerHandlerDeps{
		Routes: []platformwebhook.TriggerRoute{
			{
				KeyID:        "primary",
				EventType:    "noop_ev",
				SkillID:      "ops/check",
				Script:       "scripts/check.sh",
				ScriptSHA256: digest,
				Mode:         trigger.ModeLLMTurn,
			},
			{
				KeyID:        "primary",
				EventType:    "big_ev",
				SkillID:      "ops/check",
				Script:       "scripts/check.sh",
				ScriptSHA256: digest,
				Mode:         trigger.ModeLLMTurn,
			},
		},
		Evaluator:  noopEval,
		Sessions:   sessions,
		Events:     turns,
		Executions: executions,
		Runtime:    rt,
		Retention:  time.Hour,
		Clock:      clock,
	})
	if err != nil {
		t.Fatalf("NewTriggerEventHandler(noop): %v", err)
	}

	bigHandler, err := NewTriggerEventHandler(&TriggerHandlerDeps{
		Routes: []platformwebhook.TriggerRoute{{
			KeyID:        "primary",
			EventType:    "big_ev",
			SkillID:      "ops/check",
			Script:       "scripts/check.sh",
			ScriptSHA256: digest,
			Mode:         trigger.ModeLLMTurn,
		}},
		Evaluator:  sandboxRunner,
		Sessions:   sessions,
		Events:     turns,
		Executions: executions,
		Runtime:    rt,
		Retention:  time.Hour,
		Clock:      clock,
	})
	if err != nil {
		t.Fatalf("NewTriggerEventHandler(big): %v", err)
	}

	dispatcher, err := NewDispatcher(&DispatcherDeps{
		Sessions:   sessions,
		Events:     turns,
		Executions: executions,
		Runtime:    rt,
		Retention:  time.Hour,
		Clock:      clock,
		Handlers:   []EventHandler{bigHandler, trigHandler},
	})
	if err != nil {
		t.Fatalf("NewDispatcher: %v", err)
	}
	postHandler, err := NewHandler(Settings{MaxBodySize: 1 << 20, TimestampTolerance: 5 * time.Minute}, ring, limiter, clock, nil, dispatcher)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	statusStore, err := NewExecutionStatusStore(executions)
	if err != nil {
		t.Fatalf("NewExecutionStatusStore: %v", err)
	}
	statusHandler, err := NewStatusHandler(ring, limiter, clock, 5*time.Minute, nil, statusStore)
	if err != nil {
		t.Fatalf("NewStatusHandler: %v", err)
	}

	ts := strconv.FormatInt(now.Unix(), 10)
	sendPost := func(nonce string, body []byte) (int, map[string]any) {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/webhook/event", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(headerKeyID, "primary")
		req.Header.Set(headerTimestamp, ts)
		req.Header.Set(headerNonce, nonce)
		req.Header.Set(headerSignature, Sign(secretVal, EventSigningBytes(ts, nonce, body)))
		rec := httptest.NewRecorder()
		postHandler.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	getStatus := func(nonce, execID string) (int, map[string]any) {
		path := platformwebhook.StatusPathPrefix + execID
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, http.NoBody)
		req.Header.Set(headerKeyID, "primary")
		req.Header.Set(headerTimestamp, ts)
		req.Header.Set(headerNonce, nonce)
		req.Header.Set(headerSignature, Sign(secretVal, StatusSigningBytes(ts, nonce, path)))
		rec := httptest.NewRecorder()
		statusHandler.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	noopBody := []byte(`{"event_id":"ev-noop","event_type":"noop_ev","subject":"ping","payload":{}}`)
	code, accepted := sendPost("nonce-noop-12345", noopBody)
	if code != http.StatusAccepted {
		t.Fatalf("POST noop status = %d, body=%v", code, accepted)
	}
	if _, hasTurn := accepted["turn_id"]; hasTurn {
		t.Fatalf("POST noop must omit turn_id: %v", accepted)
	}
	noopID, _ := accepted["execution_id"].(string)
	stCode, stBody := getStatus("nonce-st-1-12345", noopID)
	if stCode != http.StatusOK || stBody["status"] != platformwebhook.StateNoop {
		t.Fatalf("GET noop status = (%d, %v), want 200/noop", stCode, stBody)
	}
	if _, hasTurn := stBody["turn_id"]; hasTurn {
		t.Fatalf("GET noop must omit turn_id: %v", stBody)
	}

	bigBody := []byte(`{"event_id":"ev-big","event_type":"big_ev","subject":"huge","payload":{"blob":"` + strings.Repeat("a", trigger.MaxStdinBytes+32) + `"}}`)
	code2, accepted2 := sendPost("nonce-big-0123456789", bigBody)
	if code2 != http.StatusAccepted {
		t.Fatalf("POST big status = %d, body=%v", code2, accepted2)
	}
	bigID, _ := accepted2["execution_id"].(string)
	stCode2, stBody2 := getStatus("nonce-st-2-12345", bigID)
	if stCode2 != http.StatusOK || stBody2["status"] != platformwebhook.StateScriptFailed || stBody2["error_code"] != "trigger_failed:input_too_large" {
		t.Fatalf("GET big status = (%d, %v), want 200/script_failed/trigger_failed:input_too_large", stCode2, stBody2)
	}
	if rt.calls.Load() != 0 {
		t.Fatalf("runtime calls = %d, want 0", rt.calls.Load())
	}

	purged, err := executions.DeleteExpiredTerminal(t.Context(), now.Add(2*time.Hour), 10)
	if err != nil || purged != 2 {
		t.Fatalf("DeleteExpiredTerminal = (%d, %v), want (2, nil)", purged, err)
	}
}
