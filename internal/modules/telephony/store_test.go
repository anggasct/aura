package telephony_test

import (
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/telephony"
	"github.com/anggasct/aura/internal/platform/operation"
	platformtelephony "github.com/anggasct/aura/internal/platform/telephony"
	"github.com/anggasct/aura/internal/platform/tools"
)

func TestTelephonySchemaMigrationAndCatalogGolden(t *testing.T) {
	t.Parallel()

	db := openTestDB(t)
	now := time.Date(2026, 12, 19, 18, 0, 0, 0, time.UTC)
	store, err := telephony.NewSQLiteStore(db, func() time.Time { return now })
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}

	cfg := telephony.Default()
	pref, err := store.GetPreference(t.Context(), "owner-1", &cfg)
	if err != nil {
		t.Fatalf("GetPreference default: %v", err)
	}
	if pref.RecordingMode != telephony.RecordingOff || pref.AppCallRingTimeoutSec != 25 {
		t.Fatalf("unexpected default preference: %+v", pref)
	}

	pref.OwnerPhoneE164 = "+14155550100"
	pref.PSTNFallbackEnabled = true
	pref.DisclosureName = "Alex"
	if err := store.UpsertPreference(t.Context(), &pref); err != nil {
		t.Fatalf("UpsertPreference: %v", err)
	}
	gotPref, err := store.GetPreference(t.Context(), "owner-1", &cfg)
	if err != nil {
		t.Fatalf("GetPreference persisted: %v", err)
	}
	if gotPref.OwnerPhoneE164 != "+14155550100" || !gotPref.PSTNFallbackEnabled || gotPref.DisclosureName != "Alex" {
		t.Fatalf("persisted preference mismatch: %+v", gotPref)
	}

	call := telephony.CallRecord{
		ID:               "call-store-1",
		OwnerID:          "owner-1",
		Direction:        platformtelephony.DirectionOutboundThirdParty,
		Transport:        telephony.TransportPSTN,
		ProviderID:       "twilio",
		ProviderCallSID:  "CA111",
		CalleeName:       "Bistro",
		CalleeNumberE164: "+14155550199",
		State:            telephony.StateDialing,
		RecordingMode:    telephony.RecordingOff,
	}
	if err := store.CreateCall(t.Context(), &call); err != nil {
		t.Fatalf("CreateCall: %v", err)
	}
	if err := store.AppendTranscriptTurn(t.Context(), &telephony.TranscriptTurn{
		ID:      "turn-1",
		CallID:  "call-store-1",
		Seq:     1,
		Speaker: telephony.SpeakerCallee,
		Text:    "Hello, Bistro speaking.",
		Tainted: true,
	}); err != nil {
		t.Fatalf("AppendTranscriptTurn: %v", err)
	}
	turns, err := store.ListTranscript(t.Context(), "call-store-1")
	if err != nil {
		t.Fatalf("ListTranscript: %v", err)
	}
	if len(turns) != 1 || !turns[0].Tainted || turns[0].Speaker != telephony.SpeakerCallee {
		t.Fatalf("unexpected transcript turns: %+v", turns)
	}

	cat := telephony.Catalog()
	if cat.Group.Name != "telephony" || len(cat.Descriptors) != 8 {
		t.Fatalf("unexpected catalog shape: group=%q descriptors=%d", cat.Group.Name, len(cat.Descriptors))
	}
	var outboundFound bool
	for _, d := range cat.Descriptors {
		if d.ID == "telephony.call-outbound" {
			outboundFound = true
			if d.Exposure != operation.ExposureAgent ||
				d.ActionCategory != tools.ActionCategoryOutboundCall ||
				d.Commit != operation.CommitExternal ||
				!d.FreshApproval || !d.Preview || !d.Sink || !d.ReachesNetwork || !d.UntrustedOutput {
				t.Fatalf("telephony.call-outbound descriptor mismatch: %+v", d)
			}
		}
	}
	if !outboundFound {
		t.Fatalf("telephony.call-outbound descriptor not found in catalog")
	}
}
