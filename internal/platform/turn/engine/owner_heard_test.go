package runtimeengine

import (
	"context"
	"testing"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestDirectChatShowsTheOwnerIsAround(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		req  turn.TurnRequest
		want int
	}{
		"terminal":      {turn.TurnRequest{PrincipalClass: principal.ClassOwner, Origin: turn.OriginTerminal}, 1},
		"http":          {turn.TurnRequest{PrincipalClass: principal.ClassOwner, Origin: turn.OriginHTTP}, 1},
		"schedule":      {turn.TurnRequest{PrincipalClass: principal.ClassOwner, Origin: turn.OriginSchedule}, 0},
		"outside input": {turn.TurnRequest{PrincipalClass: principal.ClassOwner, Origin: turn.OriginHTTP, InputTainted: true}, 0},
		"someone else":  {turn.TurnRequest{Origin: turn.OriginHTTP}, 0},
	} {
		heard := 0
		e := &Engine{deps: Deps{OwnerHeard: func(context.Context) { heard++ }}}
		e.heardThroughRun(t.Context(), &tc.req)
		if heard != tc.want {
			t.Errorf("%s: heard %d times, want %d", name, heard, tc.want)
		}
	}
}
