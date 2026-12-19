package runtimeingress

import "testing"

func TestParseEffortLevel(t *testing.T) {
	t.Parallel()
	valid := []struct {
		raw  string
		want EffortLevel
	}{
		{raw: "", want: EffortAuto},
		{raw: "   ", want: EffortAuto},
		{raw: "auto", want: EffortAuto},
		{raw: " AUTO ", want: EffortAuto},
		{raw: "off", want: EffortOff},
		{raw: "OFF", want: EffortOff},
		{raw: "low", want: EffortLow},
		{raw: "  Low ", want: EffortLow},
		{raw: "medium", want: EffortMedium},
		{raw: "MEDIUM", want: EffortMedium},
		{raw: "high", want: EffortHigh},
		{raw: "High", want: EffortHigh},
		{raw: "max", want: EffortMax},
		{raw: " MAX ", want: EffortMax},
	}
	for _, tc := range valid {
		got, ok := ParseEffortLevel(tc.raw)
		if !ok || got != tc.want {
			t.Errorf("ParseEffortLevel(%q) = (%q, %v), want (%q, true)", tc.raw, got, ok, tc.want)
		}
	}

	invalid := []string{"none", "minimal", "turbo", "xhigh", "default", "1"}
	for _, raw := range invalid {
		if got, ok := ParseEffortLevel(raw); ok || got != EffortAuto {
			t.Errorf("ParseEffortLevel(%q) = (%q, %v), want (\"\", false)", raw, got, ok)
		}
	}
}
