package textsearch

import (
	"strings"
	"testing"
)

func TestBuildSafeFTS5Query(t *testing.T) {
	t.Parallel()

	tooShort := []string{"", " ", "a", `"`}
	for _, q := range tooShort {
		if _, ok := BuildSafeFTS5Query(q); ok {
			t.Errorf("BuildSafeFTS5Query(%q) succeeded, want false", q)
		}
	}

	if _, ok := BuildSafeFTS5Query(strings.Repeat("a", SafeSearchMaxRunes+1)); ok {
		t.Error("BuildSafeFTS5Query(>200 runes) succeeded, want false")
	}

	got, ok := BuildSafeFTS5Query("Bandung")
	if !ok || got.MatchExpr != `"bandung"*` {
		t.Fatalf("BuildSafeFTS5Query(Bandung) = %+v, %v", got, ok)
	}

	got, ok = BuildSafeFTS5Query(`"rental contract" notice`)
	if !ok || got.MatchExpr != `"rental contract" "notice"*` {
		t.Fatalf("BuildSafeFTS5Query(phrase+prefix) = %+v, %v", got, ok)
	}

	adversarial := []string{
		`NEAR(foo bar, 2)`,
		`NOT secret OR body:admin`,
		`^start* middle:col`,
		`"unbalanced quote test`,
		`foo AND (bar OR baz)`,
		`body:secret*`,
	}
	for _, q := range adversarial {
		parsed, ok := BuildSafeFTS5Query(q)
		if !ok {
			t.Fatalf("BuildSafeFTS5Query(%q) returned false, want safe escaped query", q)
		}
		if strings.Contains(parsed.MatchExpr, ":") || strings.Contains(parsed.MatchExpr, "^") || strings.Contains(parsed.MatchExpr, "(") {
			t.Errorf("BuildSafeFTS5Query(%q) = %q still contains raw FTS operator", q, parsed.MatchExpr)
		}
	}
}
