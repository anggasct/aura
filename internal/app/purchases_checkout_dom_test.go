package app

import "testing"

func TestExtractCheckoutTotalFromText(t *testing.T) {
	cases := []struct {
		text     string
		wantCurr string
		wantMin  int64
	}{
		{"Subtotal: $45.00\nShipping: $5.00\nOrder Total: $54.00", "USD", 5400},
		{"Items: EUR 15.00\nGrand Total: EUR 19.99", "EUR", 1999},
		{"Amount Due: £120.50", "GBP", 12050},
		{"Total: 1,234.56 USD", "USD", 123456},
		{"No price shown here", "", 0},
	}
	for _, tc := range cases {
		curr, total := extractCheckoutTotalFromText(tc.text)
		if curr != tc.wantCurr || total != tc.wantMin {
			t.Fatalf("extractCheckoutTotalFromText(%q) = (%q, %d), want (%q, %d)", tc.text, curr, total, tc.wantCurr, tc.wantMin)
		}
	}
}
