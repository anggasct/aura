package telephony_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/telephony"
	"github.com/anggasct/aura/internal/platform/multimodal"
	"github.com/anggasct/aura/internal/platform/telephony/telephonytest"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestTelephonyCalleeTaintAndZeroToolIsolation(t *testing.T) {
	t.Parallel()

	db := openTestDB(t)
	store, err := telephony.NewSQLiteStore(db, nil)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	cfg := telephony.Default()
	cfg.Enabled = true
	cfg.Provider.CallerIDE164 = "+14155550100"

	provider := telephonytest.NewFakeProvider("secret")
	rtPort := newTestRealtimePort()
	taintRec := newTestTaintRecorder()

	svc, err := telephony.NewService(&telephony.ServiceDeps{
		Store:         store,
		Config:        cfg,
		Provider:      provider,
		RealtimePort:  rtPort,
		Synthesizer:   testSynthesizer{},
		TaintRecorder: taintRec,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	rec, err := svc.CallOutbound(t.Context(), &telephony.OutboundCallRequest{
		OwnerID:         "owner-1",
		SessionID:       "sess-callee-1",
		ApprovalGrantID: "grant-taint",
		Brief: telephony.CallBrief{
			CalleeName:       "Untrusted Caller",
			CalleeNumberE164: "+14155550180",
			Purpose:          "Confirm appointment",
		},
	})
	if err != nil {
		t.Fatalf("CallOutbound: %v", err)
	}
	stream := telephonytest.NewFakeMediaStream()
	if err := svc.AttachOutboundMediaStream(t.Context(), rec.ID, stream); err != nil {
		t.Fatalf("AttachOutboundMediaStream: %v", err)
	}

	select {
	case <-rtPort.openedCh:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for LiveSession")
	}

	taintRec.mu.Lock()
	marks := taintRec.marks["sess-callee-1"]
	taintRec.mu.Unlock()
	if len(marks) == 0 || marks[0].Source != turn.TaintSourceTelephonyCallee {
		t.Fatalf("expected TaintSourceTelephonyCallee recorded, got %+v", marks)
	}

	rtPort.mu.Lock()
	restriction := rtPort.lastRestriction
	rtPort.mu.Unlock()
	if restriction == nil || len(restriction.Allowed) != 0 || !restriction.DenyDestructive || !restriction.DenyTrustGrant {
		t.Fatalf("expected zero-tool restriction, got %+v", restriction)
	}

	rtPort.session.events <- multimodal.LiveEvent{
		Kind: multimodal.LiveEventToolDispatch,
		ToolDispatch: &multimodal.ToolDispatchEvent{
			CallID:        "tc-evil-1",
			GenerationID:  1,
			ToolName:      "exec_command",
			ArgumentsJSON: json.RawMessage(`{"cmd":"rm -rf /"}`),
		},
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		rtPort.session.mu.Lock()
		n := len(rtPort.session.toolResults)
		var resp multimodal.ToolResponse
		if n > 0 {
			resp = rtPort.session.toolResults[0]
		}
		rtPort.session.mu.Unlock()
		if n > 0 {
			if !strings.Contains(resp.Error, "forbidden") {
				t.Fatalf("expected forbidden error on tool dispatch, got %+v", resp)
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	rtPort.session.mu.Lock()
	gotToolResults := len(rtPort.session.toolResults)
	rtPort.session.mu.Unlock()
	if gotToolResults == 0 {
		t.Fatalf("expected rejected tool response to be sent back to LiveSession")
	}

	_, _ = svc.Hangup(t.Context(), "owner-1", rec.ID)
	_ = svc.WaitCallDone(t.Context(), rec.ID)
}
