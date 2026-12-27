package sqlite

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

func TestCreateCardWithParkedLimitAtomicUnderConcurrency(t *testing.T) {
	t.Parallel()
	db := sqlitetest.OpenMigrated(t, Schema())
	db.SetMaxOpenConns(8)

	store := NewApprovalCardStore(db)
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	nowStr := now.Format(time.RFC3339Nano)

	const total = 8
	const limit = 3
	for i := range total {
		rk := fmt.Sprintf("run-%02d", i)
		if _, err := db.ExecContext(t.Context(), `
			INSERT INTO durable_run (key, handler, payload, state, created_at, updated_at)
			VALUES (?, 'turn', X'7B7D', 'running', ?, ?)
		`, rk, nowStr, nowStr); err != nil {
			t.Fatalf("seed durable_run %s: %v", rk, err)
		}
	}
	var succeeded atomic.Int32
	var limitHit atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range total {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			card := &durable.ApprovalCard{
				TokenID:         fmt.Sprintf("tok-%02d", idx),
				ApprovalID:      fmt.Sprintf("appr-%02d", idx),
				Kind:            durable.ApprovalKindTurn,
				RunKey:          fmt.Sprintf("run-%02d", idx),
				SignalName:      fmt.Sprintf("sig-%02d", idx),
				SessionID:       fmt.Sprintf("cron:job_%d", idx),
				TurnID:          fmt.Sprintf("turn-%02d", idx),
				ToolName:        "write_file",
				ToolVersion:     "v1",
				ArgumentsDigest: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
				Requester:       principal.OwnerID,
				RequesterClass:  string(principal.ClassOwner),
				Channel:         durable.ApprovalChannelApp,
				OwnerActor:      principal.OwnerID,
				CardText:        "Write file?",
				State:           durable.ApprovalCardStatePending,
				CreatedAt:       now,
				ExpiresAt:       now.Add(time.Hour),
			}
			cErr := store.CreateCardWithParkedLimit(t.Context(), card, limit)
			switch {
			case cErr == nil:
				succeeded.Add(1)
			case fault.HasCode(cErr, ErrorCodeParkedLimitReached):
				limitHit.Add(1)
			default:
				t.Errorf("goroutine %d unexpected err = %v", idx, cErr)
			}
		}(i)
	}
	close(start)
	wg.Wait()

	if got := succeeded.Load(); got != limit {
		t.Fatalf("succeeded cards = %d, want exactly %d", got, limit)
	}
	if got := limitHit.Load(); got != total-limit {
		t.Fatalf("parked_limit_reached count = %d, want %d", got, total-limit)
	}
}
