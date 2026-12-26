package appdevice_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

type recordingInboxSink struct {
	mu    sync.Mutex
	items []appdevice.InboxUpdateInput
}

func (s *recordingInboxSink) RecordInboxUpdate(_ context.Context, in *appdevice.InboxUpdateInput) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if in != nil {
		s.items = append(s.items, *in)
	}
	return nil
}

func (s *recordingInboxSink) snapshot() []appdevice.InboxUpdateInput {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]appdevice.InboxUpdateInput, len(s.items))
	copy(out, s.items)
	return out
}

func TestPushDispatcherNotifyPersistsInboxUpdateWithoutAnyPhoneAndExcludesNonUpdates(t *testing.T) {
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, appdevice.Schema())
	store := appdevice.NewStore(&appdevice.StoreOptions{DB: db})
	sink := &recordingInboxSink{}
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	disp := appdevice.NewPushDispatcher(&appdevice.PushDispatcherOptions{
		DB:        db,
		Store:     store,
		InboxSink: sink,
		Clock:     func() time.Time { return now },
	})

	if err := disp.Notify(ctx, &appdevice.NotifyRequest{
		OwnerID:    principal.OwnerID,
		EventType:  appdevice.PushEventTurnCompleted,
		RefID:      "turn:t1",
		Title:      "Aura is done",
		Text:       "",
		FullTitle:  "Done: Private Notes",
		FullText:   "Private full summary stays on server",
		UpdateKind: "long_job",
		Producer:   "turn",
		SessionID:  "sess-1",
		Outside:    true,
		Private:    true,
		DedupeKey:  "long_job:t1",
	}); err != nil {
		t.Fatalf("Notify qualifying update: %v", err)
	}

	excluded := []*appdevice.NotifyRequest{
		{OwnerID: principal.OwnerID, EventType: appdevice.PushEventApproval, RefID: "apr-1", Title: "OK"},
		{OwnerID: principal.OwnerID, EventType: appdevice.PushEventClarification, RefID: "clar-1", Title: "Q"},
		{OwnerID: principal.OwnerID, EventType: appdevice.PushEventIncomingCall, RefID: "call-1", Title: "Call"},
		{OwnerID: principal.OwnerID, EventType: appdevice.PushEventTest, RefID: "test-1", Title: "Test"},
		{OwnerID: principal.OwnerID, EventType: appdevice.PushEventResolved, RefID: "res-1", Title: "Res"},
		{
			OwnerID:         principal.OwnerID,
			EventType:       appdevice.PushEventProactiveAlert,
			RefID:           "team_group:g1:1",
			CollapseKey:     "team_group:g1:1:paused_limit",
			SkipInboxUpdate: true,
			Title:           "Paused at the limit",
		},
		{
			OwnerID:     principal.OwnerID,
			EventType:   appdevice.PushEventProactiveAlert,
			RefID:       "team_group:g2:1",
			CollapseKey: "team_group:g2:1:paused_limit",
			Title:       "Paused at the limit",
		},
	}
	for _, req := range excluded {
		if err := disp.Notify(ctx, req); err != nil {
			t.Fatalf("Notify excluded %s: %v", req.EventType, err)
		}
	}

	got := sink.snapshot()
	if len(got) != 1 {
		t.Fatalf("recorded inbox updates = %d, want 1 (%+v)", len(got), got)
	}
	if got[0].Title != "Done: Private Notes" || got[0].Text != "Private full summary stays on server" {
		t.Fatalf("unexpected inbox update content: %+v", got[0])
	}
	if !got[0].Private || !got[0].Outside || got[0].SessionID != "sess-1" || got[0].DedupeKey != "long_job:t1" {
		t.Fatalf("unexpected inbox update metadata: %+v", got[0])
	}
}
