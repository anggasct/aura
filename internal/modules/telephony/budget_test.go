package telephony_test

import (
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/telephony"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/telephony/telephonytest"
	"github.com/anggasct/aura/internal/platform/usage"
)

func TestTelephonyUsageLedgerBudgetAndDurationCutoff(t *testing.T) {
	t.Parallel()

	db := openTestDB(t)
	now := time.Date(2026, 12, 19, 18, 0, 0, 0, time.UTC)
	store, err := telephony.NewSQLiteStore(db, func() time.Time { return now })
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}

	prices := usage.NewPriceRegistry()
	if err := prices.Put(&usage.Price{
		ModelDefinitionID:        "telephony:pstn",
		Currency:                 "USD",
		MicrosPerTelephonySecond: 1000,
		EffectiveFrom:            now.Add(-time.Hour),
		MaxReservationRate:       100,
	}); err != nil {
		t.Fatalf("prices.Register: %v", err)
	}
	ledger, err := usage.NewLedger(db, &usage.LedgerOptions{
		Prices: prices,
		Pools: &usage.PoolCaps{
			TelephonyMonthlyMicros: 50000,
		},
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("usage.NewLedger: %v", err)
	}

	cfg := telephony.Default()
	cfg.Enabled = true
	cfg.Provider.CallerIDE164 = "+14155550100"
	pref := telephony.DefaultPreference("owner-1", &cfg)
	pref.MaxCallDurationSec = 40
	pref.MaxCallUSDMicros = 100000
	if err := store.UpsertPreference(t.Context(), &pref); err != nil {
		t.Fatalf("UpsertPreference: %v", err)
	}

	provider := telephonytest.NewFakeProvider("secret")
	svc, err := telephony.NewService(&telephony.ServiceDeps{
		Store:           store,
		Config:          cfg,
		Provider:        provider,
		Synthesizer:     testSynthesizer{},
		UsageLedger:     ledger,
		MicrosPerSecond: 1000,
		Now:             func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	rec1, err := svc.CallOutbound(t.Context(), &telephony.OutboundCallRequest{
		OwnerID:         "owner-1",
		ApprovalGrantID: "grant-budget-1",
		Brief: telephony.CallBrief{
			CalleeName:         "Bakery",
			CalleeNumberE164:   "+14155550190",
			Purpose:            "Order bread",
			MaxDurationSeconds: 30,
		},
	})
	if err != nil {
		t.Fatalf("CallOutbound 1 within cap: %v", err)
	}

	if _, err := svc.CallOutbound(t.Context(), &telephony.OutboundCallRequest{
		OwnerID:         "owner-1",
		ApprovalGrantID: "grant-budget-2",
		Brief: telephony.CallBrief{
			CalleeName:         "Bakery",
			CalleeNumberE164:   "+14155550191",
			Purpose:            "Exceeds monthly cap",
			MaxDurationSeconds: 30,
		},
	}); !fault.HasCode(err, telephony.ErrorCodeBudgetExceeded) {
		t.Fatalf("exceeding monthly cap err = %v, want %s", err, telephony.ErrorCodeBudgetExceeded)
	}

	now = now.Add(10 * time.Second)
	if _, err := svc.Hangup(t.Context(), "owner-1", rec1.ID); err != nil {
		t.Fatalf("Hangup rec1: %v", err)
	}
	status, err := ledger.PoolStatus(t.Context(), usage.PoolTelephony)
	if err != nil {
		t.Fatalf("PoolStatus: %v", err)
	}
	if status.ActiveReservations != 0 {
		t.Fatalf("expected 0 active reservations after hangup settlement, got %d", status.ActiveReservations)
	}

	pref.MaxCallDurationSec = 30
	pref.MaxCallUSDMicros = 50000
	if err := store.UpsertPreference(t.Context(), &pref); err != nil {
		t.Fatalf("UpsertPreference cutoff: %v", err)
	}
	recCut, err := svc.CallOutbound(t.Context(), &telephony.OutboundCallRequest{
		OwnerID:         "owner-1",
		ApprovalGrantID: "grant-cutoff",
		Brief: telephony.CallBrief{
			CalleeName:         "Cutoff Test",
			CalleeNumberE164:   "+14155550192",
			Purpose:            "Duration cutoff",
			MaxDurationSeconds: 1,
		},
	})
	if err != nil {
		t.Fatalf("CallOutbound cutoff: %v", err)
	}
	streamCut := telephonytest.NewFakeMediaStream()
	_ = svc.AttachOutboundMediaStream(t.Context(), recCut.ID, streamCut)
	if err := svc.WaitCallDone(t.Context(), recCut.ID); err != nil {
		t.Fatalf("WaitCallDone cutoff: %v", err)
	}
	gotCut, err := store.GetCall(t.Context(), recCut.ID)
	if err != nil {
		t.Fatalf("GetCall cutoff: %v", err)
	}
	if gotCut.TerminationReason != "max_duration_or_budget_reached" {
		t.Fatalf("termination_reason = %q, want max_duration_or_budget_reached", gotCut.TerminationReason)
	}
}
