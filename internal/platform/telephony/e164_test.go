package telephony_test

import (
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/telephony"
)

func TestTelephonyE164AndEmergencyBlocklist(t *testing.T) {
	t.Parallel()

	guard, err := telephony.NewNumberGuard([]string{"+1900", "+449"}, []string{"+14155550199"})
	if err != nil {
		t.Fatalf("NewNumberGuard: %v", err)
	}

	validCases := []struct {
		in   string
		want string
	}{
		{"+14155550100", "+14155550100"},
		{"+1 (415) 555-0100", "+14155550100"},
		{"+44 20 7946 0958", "+442079460958"},
		{"+62.812.3456.7890", "+6281234567890"},
	}
	for _, tc := range validCases {
		got, err := guard.CheckAndNormalize(tc.in)
		if err != nil {
			t.Fatalf("CheckAndNormalize(%q) unexpected error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("CheckAndNormalize(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	malformedCases := []string{
		"",
		"4155550100",
		"+014155550100",
		"+12345",
		"+1234567890123456",
		"+14155550100*123",
		"+14155550100#9",
		"+14155550100;ext=1",
		"sip:+14155550100@example.com",
		"+14155550100,123",
		"+14155550100\u202e",
		"+14155550100\x00",
		"+1415-ABC-0100",
		"++14155550100",
	}
	for _, raw := range malformedCases {
		if _, err := guard.CheckAndNormalize(raw); !fault.HasCode(err, telephony.ErrorCodeInvalidPhoneNumber) {
			t.Fatalf("CheckAndNormalize(%q) err = %v, want code %s", raw, err, telephony.ErrorCodeInvalidPhoneNumber)
		}
	}

	emergencyCases := []string{
		"911",
		"+1911",
		"112",
		"+44112",
		"999",
		"+44999",
		"000",
		"+61000",
		"110",
		"+49110",
		"118",
		"119",
		"+81119",
		"122",
		"100",
		"101",
		"102",
		"108",
		"995",
		"+65995",
		"+19005551234",
		"+449001234567",
		"+14155550199",
	}
	for _, raw := range emergencyCases {
		if _, err := guard.CheckAndNormalize(raw); !fault.HasCode(err, telephony.ErrorCodeEmergencyNumberBlocked) {
			t.Fatalf("CheckAndNormalize(%q) err = %v, want code %s", raw, err, telephony.ErrorCodeEmergencyNumberBlocked)
		}
	}
}
