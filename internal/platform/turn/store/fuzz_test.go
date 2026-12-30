package turnstore

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/turn"
)

func FuzzEventPayload(f *testing.F) {
	f.Add([]byte(`{"kind":"turn.completed"}`), uint64(1), uint16(1))
	f.Add([]byte(`not json`), uint64(1), uint16(1))
	f.Add([]byte(``), uint64(0), uint16(0))
	f.Add([]byte(`null`), uint64(1)<<62, uint16(1))
	f.Fuzz(func(t *testing.T, payload []byte, sequence uint64, schemaVersion uint16) {
		e := &turn.Event{
			ID:            "fuzz",
			SessionID:     "session",
			TurnID:        "turn",
			InvocationID:  "invocation",
			Author:        "author",
			Kind:          "kind",
			Payload:       payload,
			Sequence:      sequence,
			SchemaVersion: schemaVersion,
			CreatedAt:     time.Now().UTC(),
		}
		exec := func(context.Context, ...any) (sql.Result, error) { return driver.RowsAffected(1), nil }
		err := appendEventCore(context.Background(), nil, exec, e)
		if err != nil {
			var storeErr *fault.Error[ErrorCode]
			if !errors.As(err, &storeErr) {
				t.Errorf("appendEventCore returned a non-typed error: %v", err)
			}
		}
	})
}
