//go:build linux && integration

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
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/trigger"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	platformwebhook "github.com/anggasct/aura/internal/platform/webhook"
)

func TestMain(m *testing.M) {
	if sandbox.IsChild(os.Args) {
		os.Exit(sandbox.RunChild())
	}
	os.Exit(m.Run())
}

type mapTriggerScriptSource struct {
	scripts map[string]struct {
		content []byte
		digest  string
	}
}

func (s mapTriggerScriptSource) ResolveAndVerify(_ context.Context, _, relPath, expectedSHA256 string) (content []byte, actualSHA256 string, err error) {
	entry, ok := s.scripts[relPath]
	if !ok {
		return nil, "", errors.New("script not found")
	}
	if expectedSHA256 != "" && expectedSHA256 != entry.digest {
		return nil, "", errors.New("digest mismatch")
	}
	return entry.content, entry.digest, nil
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
	rt := &captureWebhookRuntime{store: turns}

	noopScript := []byte("#!/bin/sh\ncat >/dev/null\nprintf '{\"triggered\":false,\"summary\":\"quiet\"}\\n'\n")
	noopSum := sha256.Sum256(noopScript)
	noopDigest := hex.EncodeToString(noopSum[:])

	fireScript := []byte("#!/bin/sh\ncat >/dev/null\nprintf '{\"triggered\":true,\"summary\":\"sandbox-alert\",\"payload\":{\"ok\":true}}\\n'\n")
	fireSum := sha256.Sum256(fireScript)
	fireDigest := hex.EncodeToString(fireSum[:])

	sandboxRunner := trigger.NewSandboxRunner(&trigger.SandboxRunnerConfig{
		Scripts: mapTriggerScriptSource{
			scripts: map[string]struct {
				content []byte
				digest  string
			}{
				"scripts/noop.sh": {content: noopScript, digest: noopDigest},
				"scripts/fire.sh": {content: fireScript, digest: fireDigest},
			},
		},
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

	trigHandler, err := NewTriggerEventHandler(&TriggerHandlerDeps{
		Routes: []platformwebhook.TriggerRoute{
			{
				KeyID:        "primary",
				EventType:    "noop_ev",
				SkillID:      "ops/check",
				Script:       "scripts/noop.sh",
				ScriptSHA256: noopDigest,
				Mode:         trigger.ModeLLMTurn,
			},
			{
				KeyID:        "primary",
				EventType:    "fire_ev",
				SkillID:      "ops/check",
				Script:       "scripts/fire.sh",
				ScriptSHA256: fireDigest,
				Mode:         trigger.ModeLLMTurn,
			},
			{
				KeyID:        "primary",
				EventType:    "big_ev",
				SkillID:      "ops/check",
				Script:       "scripts/noop.sh",
				ScriptSHA256: noopDigest,
				Mode:         trigger.ModeLLMTurn,
			},
		},
		Evaluator:  sandboxRunner,
		Sessions:   sessions,
		Events:     turns,
		Executions: executions,
		Runtime:    rt,
		Retention:  time.Hour,
		Clock:      clock,
	})
	if err != nil {
		t.Fatalf("NewTriggerEventHandler: %v", err)
	}

	dispatcher, err := NewDispatcher(&DispatcherDeps{
		Sessions:   sessions,
		Events:     turns,
		Executions: executions,
		Runtime:    rt,
		Retention:  time.Hour,
		Clock:      clock,
		Handlers:   []EventHandler{trigHandler},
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
	if rt.calls.Load() != 0 {
		t.Fatalf("runtime calls after sandbox noop = %d, want 0", rt.calls.Load())
	}

	fireBody := []byte(`{"event_id":"ev-fire","event_type":"fire_ev","subject":"alert","payload":{"v":1}}`)
	codeFire, acceptedFire := sendPost("nonce-fire-12345", fireBody)
	if codeFire != http.StatusAccepted {
		t.Fatalf("POST fire status = %d, body=%v", codeFire, acceptedFire)
	}
	fireTurnID, _ := acceptedFire["turn_id"].(string)
	if fireTurnID == "" {
		t.Fatalf("POST fire must include turn_id: %v", acceptedFire)
	}
	if err := dispatcher.Wait(t.Context()); err != nil {
		t.Fatalf("dispatcher.Wait: %v", err)
	}
	if rt.calls.Load() != 1 {
		t.Fatalf("runtime calls after sandbox fire = %d, want 1", rt.calls.Load())
	}
	rt.mu.Lock()
	var lastReq *turn.TurnRequest
	if len(rt.reqs) > 0 {
		lastReq = rt.reqs[len(rt.reqs)-1]
	}
	rt.mu.Unlock()
	if lastReq == nil || !lastReq.InputTainted || lastReq.InputTaintSource != turn.TaintSourceTriggerPayload {
		t.Fatalf("triggered turn taint = %+v, want InputTainted=true + TaintSourceTriggerPayload", lastReq)
	}
	foundTriggerBlock := false
	for _, p := range lastReq.Parts {
		if strings.Contains(p.Text, turn.TriggerPayloadStart) && strings.Contains(p.Text, "sandbox-alert") {
			foundTriggerBlock = true
		}
	}
	if !foundTriggerBlock {
		t.Fatalf("triggered turn missing sandbox-alert trigger payload block: %+v", lastReq.Parts)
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
	if rt.calls.Load() != 1 {
		t.Fatalf("runtime calls after oversized = %d, want 1", rt.calls.Load())
	}

	purged, err := executions.DeleteExpiredTerminal(t.Context(), now.Add(2*time.Hour), 10)
	if err != nil || purged != 3 {
		t.Fatalf("DeleteExpiredTerminal = (%d, %v), want (3, nil)", purged, err)
	}
}
