package turn

import "testing"

func TestBrowserToolResultLabelsIncludePunycodeHostAttribution(t *testing.T) {
	t.Parallel()
	cases := []struct {
		detail string
		want   string
	}{
		{"browser_navigate example.com", "a browser_navigate result from example.com"},
		{"browser_screenshot bücher.example", "a browser_screenshot result from xn--bcher-kva.example"},
		{"browser_click app.example.org", "a browser_click result from app.example.org"},
		{"browser_fill form.example.net", "a browser_fill result from form.example.net"},
		{"browser_navigate", "a browser_navigate result"},
	}
	for _, tc := range cases {
		t.Run(tc.detail, func(t *testing.T) {
			t.Parallel()
			if got := toolResultLabel(tc.detail); got != tc.want {
				t.Fatalf("toolResultLabel(%q) = %q, want %q", tc.detail, got, tc.want)
			}
		})
	}
}
