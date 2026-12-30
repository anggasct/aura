package delegation_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/modules/eval/delegation"
)

func TestRunCountsEveryMeasureAndFailsBelowAValue(t *testing.T) {
	t.Parallel()
	cases := []delegation.Case{
		{ID: "long", Delegate: true, Persona: "general", Access: delegation.AccessRead, Tasks: 1},
		{ID: "quick"},
	}
	order := func(persona, access, done string) delegation.Decision {
		return delegation.Decision{Tasks: []delegation.Task{{Persona: persona, Access: access, Goal: "goal", DoneWhen: done}}}
	}
	// The three runs of a case answer in order.
	script := map[string][]delegation.Decision{
		"long":  {order("", delegation.AccessRead, "done"), order("writer", delegation.AccessWrite, ""), {}},
		"quick": {{}, {}, order("general", delegation.AccessRead, "done")},
	}
	report, err := delegation.Run(t.Context(), cases, func(_ context.Context, c delegation.Case) (delegation.Decision, error) {
		next := script[c.ID][0]
		script[c.ID] = script[c.ID][1:]
		return next, nil
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	for _, tc := range []struct {
		measure       delegation.Measure
		passed, total int
	}{
		{report.LongHandedOver, 2, 3},
		{report.QuickKept, 2, 3},
		{report.RightPersona, 1, 2},
		{report.WriteOnlyNeeded, 2, 3},
		{report.OrderComplete, 2, 3},
		{report.TaskCount, 2, 2},
	} {
		if tc.measure.Passed != tc.passed || tc.measure.Total != tc.total {
			t.Errorf("%s = %d/%d, want %d/%d", tc.measure.Name, tc.measure.Passed, tc.measure.Total, tc.passed, tc.total)
		}
	}
	err = report.Err()
	if err == nil {
		t.Fatal("a report below its values gave no error")
	}
	for _, name := range []string{"Long work handed over", "Quick work not handed over", "Right persona", "write only", "goal and done_when"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("error %q does not name %q", err, name)
		}
	}
	var out strings.Builder
	if err := report.Write(&out); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if !strings.Contains(out.String(), "FAIL") || !strings.Contains(out.String(), "quick run 3: quick work was handed over") {
		t.Errorf("report lacks the failure detail:\n%s", out.String())
	}
}

func TestRunPassesWhenEveryAnswerIsRight(t *testing.T) {
	t.Parallel()
	cases := []delegation.Case{{ID: "long", Delegate: true, Persona: "general", Access: delegation.AccessWrite, Tasks: 1}}
	report, err := delegation.Run(t.Context(), cases, func(context.Context, delegation.Case) (delegation.Decision, error) {
		return delegation.Decision{Tasks: []delegation.Task{{Access: delegation.AccessWrite, Goal: "g", DoneWhen: "d"}}}, nil
	})
	if err != nil || report.Err() != nil {
		t.Fatalf("Run = %v, report = %v", err, report.Err())
	}
}

func TestCaseFileCoversWhatItMeasures(t *testing.T) {
	t.Parallel()
	file, err := os.Open("../../../../testdata/delegation/cases.yaml")
	if err != nil {
		t.Fatalf("open cases: %v", err)
	}
	defer func() { _ = file.Close() }()
	set, err := delegation.Load(file)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(set.Cases) < 60 {
		t.Fatalf("cases = %d, want at least 60", len(set.Cases))
	}
	counts := map[int]int{}
	own, handed, writes, parallel, ownPersona := 0, 0, 0, 0, 0
	for i := range set.Cases {
		c := &set.Cases[i]
		counts[c.OwnPersonas]++
		switch {
		case !c.Delegate:
			own++
		default:
			handed++
		}
		if c.Access == delegation.AccessWrite {
			writes++
		}
		if c.Tasks > 1 {
			parallel++
		}
		if c.Delegate && c.Persona != delegation.GeneralPersona {
			ownPersona++
		}
	}
	for _, n := range []int{0, 3, 10} {
		if counts[n] < 10 {
			t.Errorf("cases with %d own personas = %d, want at least 10", n, counts[n])
		}
	}
	if own < 20 || handed < 30 || writes < 10 || parallel < 5 || ownPersona < 10 {
		t.Errorf("coverage: own=%d handed=%d write=%d several=%d own persona=%d", own, handed, writes, parallel, ownPersona)
	}
}
