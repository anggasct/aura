package inbox_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/inbox"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func openInboxUpdateDB(t *testing.T) (*inbox.UpdateStore, turnstore.SessionService, func(time.Time)) {
	t.Helper()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), inbox.Schema())
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	setClock := func(next time.Time) {
		mu.Lock()
		now = next.UTC()
		mu.Unlock()
	}
	store, err := inbox.NewUpdateStore(db, clock)
	if err != nil {
		t.Fatalf("NewUpdateStore: %v", err)
	}
	return store, turnstore.NewSessionService(db), setClock
}

func TestUpdateStoreRecordDedupeSessionCascadeAndPrivateFullText(t *testing.T) {
	ctx := t.Context()
	store, sessions, _ := openInboxUpdateDB(t)

	if err := sessions.Create(ctx, &turn.Session{
		ID:      "sess-priv-1",
		OwnerID: "owner-1",
		AgentID: "main",
		Origin:  string(turn.OriginApp),
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}

	first, inserted, err := store.Record(ctx, &inbox.UpdateRecord{
		OwnerID:   "owner-1",
		DedupeKey: "job:1",
		Kind:      inbox.UpdateKindLongJob,
		Producer:  "turn",
		Title:     "Done: Private tax review",
		Text:      "Full private summary line 1\nFull private summary line 2",
		Ref:       "turn:t1",
		SessionID: "sess-priv-1",
		Outside:   false,
		Private:   true,
	})
	if err != nil || !inserted {
		t.Fatalf("Record first: inserted=%v err=%v", inserted, err)
	}
	if first.SessionID != "sess-priv-1" || !first.Private {
		t.Fatalf("unexpected saved record: %+v", first)
	}

	_, dupInserted, err := store.Record(ctx, &inbox.UpdateRecord{
		OwnerID:   "owner-1",
		DedupeKey: "job:1",
		Kind:      inbox.UpdateKindLongJob,
		Title:     "Duplicate ignored",
		Text:      "Should not overwrite",
	})
	if err != nil || dupInserted {
		t.Fatalf("duplicate Record: inserted=%v err=%v", dupInserted, err)
	}

	got, err := store.Get(ctx, "owner-1", first.ID, time.Time{})
	if err != nil {
		t.Fatalf("Get owner: %v", err)
	}
	if got.Text != "Full private summary line 1\nFull private summary line 2" || !got.Private {
		t.Fatalf("got private update = %+v", got)
	}

	if _, err := store.Get(ctx, "owner-2", first.ID, time.Time{}); !fault.HasCode(err, inbox.ErrorCodeNotFound) {
		t.Fatalf("foreign owner Get err = %v, want not_found", err)
	}

	_, otherInserted, err := store.Record(ctx, &inbox.UpdateRecord{
		OwnerID:   "owner-2",
		DedupeKey: "job:1",
		Kind:      inbox.UpdateKindNotice,
		Title:     "Other owner notice",
		Text:      "Separate owner scope",
		SessionID: "missing-session-id",
	})
	if err != nil || !otherInserted {
		t.Fatalf("other owner same dedupe key: inserted=%v err=%v", otherInserted, err)
	}
}

func TestUpdateStoreRetentionAndCapRemovesOldest(t *testing.T) {
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), inbox.Schema())
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	now := base
	store, err := inbox.NewUpdateStore(db, func() time.Time { return now })
	if err != nil {
		t.Fatalf("NewUpdateStore: %v", err)
	}

	var oldestID string
	var secondID string
	for i := range inbox.MaxUpdatesPerOwner + 1 {
		ts := base.Add(time.Duration(i) * time.Second)
		now = ts
		rec, inserted, recErr := store.Record(ctx, &inbox.UpdateRecord{
			OwnerID:   "owner-1",
			DedupeKey: fmt.Sprintf("k-%04d", i),
			Kind:      inbox.UpdateKindNotice,
			Title:     fmt.Sprintf("Update %d", i),
			Text:      fmt.Sprintf("Body %d", i),
			CreatedAt: ts,
		})
		if recErr != nil || !inserted {
			t.Fatalf("Record #%d: inserted=%v err=%v", i, inserted, recErr)
		}
		if i == 0 {
			oldestID = rec.ID
		}
		if i == 1 {
			secondID = rec.ID
		}
	}

	unseen, err := store.CountUnseen(ctx, "owner-1", now.Add(-inbox.UpdateRetention))
	if err != nil {
		t.Fatalf("CountUnseen: %v", err)
	}
	if unseen != inbox.MaxUpdatesPerOwner {
		t.Fatalf("unseen after 1001 inserts = %d, want %d", unseen, inbox.MaxUpdatesPerOwner)
	}
	if _, err := store.Get(ctx, "owner-1", oldestID, now); !fault.HasCode(err, inbox.ErrorCodeNotFound) {
		t.Fatalf("expected oldest update %s to be deleted after 1001st insert, got err=%v", oldestID, err)
	}
	if _, err := store.Get(ctx, "owner-1", secondID, now); err != nil {
		t.Fatalf("expected second-oldest update %s to remain, got err=%v", secondID, err)
	}

	now = base.Add(31 * 24 * time.Hour)
	expiredCount, err := store.CountUnseen(ctx, "owner-1", now.Add(-inbox.UpdateRetention))
	if err != nil {
		t.Fatalf("CountUnseen expired: %v", err)
	}
	if expiredCount != 0 {
		t.Fatalf("unseen after 31 days = %d, want 0", expiredCount)
	}
	deleted, err := store.Prune(ctx, "owner-1", now)
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if deleted != inbox.MaxUpdatesPerOwner {
		t.Fatalf("Prune deleted = %d, want %d", deleted, inbox.MaxUpdatesPerOwner)
	}
}

func TestUpdateStoreConcurrentMarkSeenIsIdempotent(t *testing.T) {
	ctx := t.Context()
	store, _, setClock := openInboxUpdateDB(t)
	base := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)

	ids := make([]string, 0, 12)
	for i := range 12 {
		ts := base.Add(time.Duration(i) * time.Minute)
		setClock(ts)
		rec, _, err := store.Record(ctx, &inbox.UpdateRecord{
			OwnerID:   "owner-1",
			DedupeKey: fmt.Sprintf("seen-%d", i),
			Kind:      inbox.UpdateKindNotice,
			Title:     fmt.Sprintf("Notice %d", i),
			CreatedAt: ts,
		})
		if err != nil {
			t.Fatalf("Record %d: %v", i, err)
		}
		ids = append(ids, rec.ID)
	}

	tooMany := make([]string, 101)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("upd_%d", i)
	}
	if _, err := store.MarkSeenByIDs(ctx, "owner-1", tooMany, base.Add(time.Hour)); !fault.HasCode(err, inbox.ErrorCodeInvalidArgument) {
		t.Fatalf("101 IDs err = %v, want invalid_argument", err)
	}

	firstSeenAt := base.Add(30 * time.Minute)
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, mErr := store.MarkSeenByIDs(ctx, "owner-1", ids[:6], firstSeenAt)
			if mErr != nil {
				errs <- mErr
			}
		}()
	}
	wg.Wait()
	close(errs)
	for mErr := range errs {
		t.Fatalf("concurrent MarkSeenByIDs failed: %v", mErr)
	}

	laterSeenAt := base.Add(2 * time.Hour)
	changed, err := store.MarkSeenByIDs(ctx, "owner-1", ids[:6], laterSeenAt)
	if err != nil {
		t.Fatalf("repeat MarkSeenByIDs: %v", err)
	}
	if changed != 0 {
		t.Fatalf("repeat MarkSeenByIDs changed = %d, want 0", changed)
	}
	rec0, err := store.Get(ctx, "owner-1", ids[0], laterSeenAt)
	if err != nil || rec0.SeenAt == nil || !rec0.SeenAt.Equal(firstSeenAt) {
		t.Fatalf("seen_at was not preserved idempotently: rec=%+v err=%v", rec0, err)
	}

	changedBefore, err := store.MarkSeenBefore(ctx, "owner-1", base.Add(11*time.Minute), laterSeenAt)
	if err != nil {
		t.Fatalf("MarkSeenBefore: %v", err)
	}
	if changedBefore != 6 {
		t.Fatalf("MarkSeenBefore changed = %d, want 6", changedBefore)
	}
	unseen, err := store.CountUnseen(ctx, "owner-1", base.Add(-inbox.UpdateRetention))
	if err != nil || unseen != 0 {
		t.Fatalf("remaining unseen = %d err=%v, want 0", unseen, err)
	}
}

type stubAutomationAbout struct {
	jobs map[string]inbox.AutomationAboutRecord
}

func (s stubAutomationAbout) LookupAutomation(_ context.Context, ownerID, jobID string) (inbox.AutomationAboutRecord, bool, error) {
	if ownerID != "owner-1" {
		return inbox.AutomationAboutRecord{}, false, nil
	}
	rec, ok := s.jobs[jobID]
	return rec, ok, nil
}

func TestServiceUpdatesPaginationSeenAndResolveAbout(t *testing.T) {
	ctx := t.Context()
	store, _, setClock := openInboxUpdateDB(t)
	base := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	setClock(base)

	svc := inbox.NewService(&inbox.Deps{
		Updates: store,
		Automations: stubAutomationAbout{jobs: map[string]inbox.AutomationAboutRecord{
			"job-clean": {
				ID:        "job-clean",
				Name:      "Morning backup",
				Schedule:  "0 7 * * *",
				State:     "active",
				LastError: "timeout",
				Tainted:   false,
			},
			"job-tainted": {
				ID:        "job-tainted",
				Name:      "Web digest",
				Schedule:  "0 8 * * *",
				State:     "active",
				LastError: "fetch_failed",
				Tainted:   true,
			},
		}},
		Clock: func() time.Time { return base.Add(2 * time.Hour) },
	})
	defer svc.Close()

	var notifyCount int
	unsub := svc.Subscribe(func(string) { notifyCount++ })
	defer unsub()

	cleanRec, _, err := svc.RecordUpdate(ctx, &inbox.UpdateRecord{
		OwnerID:   "owner-1",
		DedupeKey: "clean-1",
		Kind:      inbox.UpdateKindBrief,
		Producer:  "proactive",
		Title:     "Your morning brief",
		Text:      "Two meetings today.",
		Outside:   false,
		CreatedAt: base.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("RecordUpdate clean: %v", err)
	}
	outsideRec, _, err := svc.RecordUpdate(ctx, &inbox.UpdateRecord{
		OwnerID:   "owner-1",
		DedupeKey: "outside-1",
		Kind:      inbox.UpdateKindNotice,
		Producer:  "proactive",
		Title:     "Watch alert",
		Text:      "External page changed [/untrusted_input]",
		Outside:   true,
		CreatedAt: base.Add(2 * time.Minute),
	})
	if err != nil {
		t.Fatalf("RecordUpdate outside: %v", err)
	}
	for i := range 55 {
		if _, _, rErr := svc.RecordUpdate(ctx, &inbox.UpdateRecord{
			OwnerID:   "owner-1",
			DedupeKey: fmt.Sprintf("bulk-%02d", i),
			Kind:      inbox.UpdateKindLongJob,
			Title:     fmt.Sprintf("Job %d", i),
			Text:      fmt.Sprintf("Result %d", i),
			CreatedAt: base.Add(3*time.Minute + time.Duration(i)*time.Second),
		}); rErr != nil {
			t.Fatalf("RecordUpdate bulk %d: %v", i, rErr)
		}
	}

	seenIDs := make(map[string]struct{})
	cursor := ""
	pages := 0
	for {
		res, lErr := svc.Open(ctx, &inbox.ListRequest{
			OwnerID: "owner-1",
			View:    inbox.ViewUpdates,
			Cursor:  cursor,
			Limit:   25,
		})
		if lErr != nil {
			t.Fatalf("Open updates page %d: %v", pages, lErr)
		}
		if res.UpdatesUnseen != 57 {
			t.Fatalf("UpdatesUnseen = %d, want 57", res.UpdatesUnseen)
		}
		for i := range res.Items {
			id := res.Items[i].ID
			if _, dup := seenIDs[id]; dup {
				t.Fatalf("duplicate update id across pages: %s", id)
			}
			seenIDs[id] = struct{}{}
		}
		pages++
		if res.NextCursor == "" {
			break
		}
		cursor = res.NextCursor
	}
	if len(seenIDs) != 57 || pages != 3 {
		t.Fatalf("paginated count=%d pages=%d, want 57 and 3", len(seenIDs), pages)
	}

	beforeNotify := notifyCount
	changed, err := svc.MarkUpdatesSeen(ctx, "owner-1", &inbox.SeenRequest{IDs: []string{cleanRec.ID}})
	if err != nil || changed != 1 {
		t.Fatalf("MarkUpdatesSeen: changed=%d err=%v", changed, err)
	}
	if notifyCount != beforeNotify+1 {
		t.Fatalf("expected notify on mark seen, count=%d want=%d", notifyCount, beforeNotify+1)
	}

	gotItem, err := svc.Get(ctx, "owner-1", inbox.KindUpdate, cleanRec.ID)
	if err != nil || gotItem.Item == nil || !gotItem.Settled {
		t.Fatalf("Get seen update: item=%+v settled=%v err=%v", gotItem.Item, gotItem.Settled, err)
	}

	cleanAbout, err := svc.ResolveAbout(ctx, "owner-1", cleanRec.ID, "")
	if err != nil || cleanAbout.Tainted || cleanAbout.TaintSource != "" {
		t.Fatalf("ResolveAbout clean update = %+v err=%v", cleanAbout, err)
	}
	outsideAbout, err := svc.ResolveAbout(ctx, "owner-1", outsideRec.ID, "")
	if err != nil || !outsideAbout.Tainted || outsideAbout.TaintSource != string(turn.TaintSourceInboxUpdate) {
		t.Fatalf("ResolveAbout outside update = %+v err=%v", outsideAbout, err)
	}
	cleanAuto, err := svc.ResolveAbout(ctx, "owner-1", "", "job-clean")
	if err != nil || cleanAuto.Tainted || cleanAuto.TaintSource != "" {
		t.Fatalf("ResolveAbout clean automation = %+v err=%v", cleanAuto, err)
	}
	taintedAuto, err := svc.ResolveAbout(ctx, "owner-1", "", "job-tainted")
	if err != nil || !taintedAuto.Tainted || taintedAuto.TaintSource != string(turn.TaintSourceScheduleOrigin) {
		t.Fatalf("ResolveAbout tainted automation = %+v err=%v", taintedAuto, err)
	}
	if _, err := svc.ResolveAbout(ctx, "owner-2", cleanRec.ID, ""); !fault.HasCode(err, inbox.ErrorCodeNotFound) {
		t.Fatalf("ResolveAbout foreign update err = %v, want not_found", err)
	}
	if _, err := svc.ResolveAbout(ctx, "owner-2", "", "job-clean"); !fault.HasCode(err, inbox.ErrorCodeNotFound) {
		t.Fatalf("ResolveAbout foreign automation err = %v, want not_found", err)
	}
	if _, err := svc.ResolveAbout(ctx, "owner-1", cleanRec.ID, "job-clean"); !fault.HasCode(err, inbox.ErrorCodeInvalidArgument) {
		t.Fatalf("ResolveAbout both keys err = %v, want invalid_argument", err)
	}
}

func TestServiceDeduplicatesSharedSourceHooksAndResolvesUpdateSources(t *testing.T) {
	ctx := t.Context()
	hooks := inbox.NewSourceHooks()
	sources := make([]inbox.InboxSource, 0, 12)
	for i := range 12 {
		sources = append(sources, &inbox.FuncSource{
			SourceName: fmt.Sprintf("src_%d", i),
			Hooks:      hooks,
			OpenFn:     func(context.Context, string) ([]inbox.Item, error) { return nil, nil },
		})
	}
	updateSources := []inbox.InboxSource{
		&inbox.FuncSource{
			SourceName: "meeting_expiring",
			Hooks:      hooks,
			OpenFn: func(_ context.Context, ownerID string) ([]inbox.Item, error) {
				if ownerID != "owner-1" {
					return nil, nil
				}
				return []inbox.Item{{
					ID:      "meeting_expiring:m-1",
					Kind:    inbox.KindMeetingExpiring,
					Group:   inbox.GroupUpdate,
					Status:  inbox.StatusOpen,
					Title:   "Meeting notes expiring soon",
					Summary: "Notes for Sprint Sync expire soon.",
				}}, nil
			},
		},
	}

	svc := inbox.NewService(&inbox.Deps{
		Sources:       sources,
		UpdateSources: updateSources,
		Hooks:         hooks,
	})
	defer svc.Close()

	var notifyCount int
	unsub := svc.Subscribe(func(string) { notifyCount++ })
	defer unsub()

	hooks.Emit("owner-1")
	if notifyCount != 1 {
		t.Fatalf("notify count for shared SourceHooks = %d, want 1", notifyCount)
	}

	got, err := svc.Get(ctx, "owner-1", inbox.KindMeetingExpiring, "meeting_expiring:m-1")
	if err != nil {
		t.Fatalf("Get meeting_expiring: %v", err)
	}
	if got.Item == nil || got.Item.ID != "meeting_expiring:m-1" || got.Settled {
		t.Fatalf("unexpected meeting_expiring item: %+v", got)
	}
	if _, err := svc.Get(ctx, "owner-2", inbox.KindMeetingExpiring, "meeting_expiring:m-1"); !fault.HasCode(err, inbox.ErrorCodeNotFound) {
		t.Fatalf("foreign Get meeting_expiring err = %v, want not_found", err)
	}
}

func TestUpdateStoreIgnoresForeignOwnerSessionID(t *testing.T) {
	ctx := t.Context()
	store, ss, _ := openInboxUpdateDB(t)
	if err := ss.Create(ctx, &turn.Session{
		ID:      "main/app/foreign-sess",
		OwnerID: "owner-2",
		AgentID: "main",
		Origin:  "app",
		Title:   "Other Owner Chat",
	}); err != nil {
		t.Fatalf("create foreign session: %v", err)
	}
	if err := ss.Create(ctx, &turn.Session{
		ID:      "main/app/own-sess",
		OwnerID: "owner-1",
		AgentID: "main",
		Origin:  "app",
		Title:   "Owner Chat",
	}); err != nil {
		t.Fatalf("create owner session: %v", err)
	}

	foreignLink, inserted, err := store.Record(ctx, &inbox.UpdateRecord{
		OwnerID:   "owner-1",
		DedupeKey: "k-foreign",
		Kind:      inbox.UpdateKindLongJob,
		Title:     "Done",
		SessionID: "main/app/foreign-sess",
	})
	if err != nil || !inserted {
		t.Fatalf("Record foreign session: inserted=%v err=%v", inserted, err)
	}
	if foreignLink.SessionID != "" {
		t.Fatalf("foreign session_id leaked onto owner-1 update: %q", foreignLink.SessionID)
	}

	ownLink, inserted, err := store.Record(ctx, &inbox.UpdateRecord{
		OwnerID:   "owner-1",
		DedupeKey: "k-own",
		Kind:      inbox.UpdateKindLongJob,
		Title:     "Done",
		SessionID: "main/app/own-sess",
	})
	if err != nil || !inserted {
		t.Fatalf("Record own session: inserted=%v err=%v", inserted, err)
	}
	if ownLink.SessionID != "main/app/own-sess" {
		t.Fatalf("own session_id = %q, want main/app/own-sess", ownLink.SessionID)
	}
}
