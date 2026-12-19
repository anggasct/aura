package filesystem

import "testing"

func TestGitignoreMatcherRulesAndNesting(t *testing.T) {
	root := newGitignoreStack().push(".", []byte(`
# comment line
*.log
!important.log
dist/
/root-only.txt
build/**/*.tmp
\#hashfile
\!bangfile
`))

	cases := []struct {
		path  string
		isDir bool
		want  bool
	}{
		{path: "app.log", isDir: false, want: true},
		{path: "sub/app.log", isDir: false, want: true},
		{path: "important.log", isDir: false, want: false},
		{path: "sub/important.log", isDir: false, want: false},
		{path: "dist", isDir: true, want: true},
		{path: "dist", isDir: false, want: false},
		{path: "root-only.txt", isDir: false, want: true},
		{path: "sub/root-only.txt", isDir: false, want: false},
		{path: "build/a/b/c.tmp", isDir: false, want: true},
		{path: "build/c.tmp", isDir: false, want: true},
		{path: "src/main.go", isDir: false, want: false},
		{path: "#hashfile", isDir: false, want: true},
		{path: "!bangfile", isDir: false, want: true},
	}
	for _, tc := range cases {
		if got := root.isIgnored(tc.path, tc.isDir); got != tc.want {
			t.Errorf("root.isIgnored(%q, %v) = %v, want %v", tc.path, tc.isDir, got, tc.want)
		}
	}

	nested := root.push("sub", []byte(`
!keep.log
secret.txt
`))
	if nested.isIgnored("sub/keep.log", false) {
		t.Fatalf("nested negation !keep.log should unignore sub/keep.log")
	}
	if !nested.isIgnored("sub/other.log", false) {
		t.Fatalf("parent *.log should still ignore sub/other.log")
	}
	if !nested.isIgnored("sub/secret.txt", false) {
		t.Fatalf("nested secret.txt should ignore sub/secret.txt")
	}
	if nested.isIgnored("secret.txt", false) {
		t.Fatalf("nested secret.txt must not affect root secret.txt")
	}

	childrenStack := newGitignoreStack().push(".", []byte("abc/**\n!abc/keep.txt\n"))
	if childrenStack.isIgnored("abc", true) {
		t.Fatalf("abc/** must not ignore abc directory itself")
	}
	if !childrenStack.isIgnored("abc/drop.txt", false) {
		t.Fatalf("abc/** must ignore abc/drop.txt")
	}
	if childrenStack.isIgnored("abc/keep.txt", false) {
		t.Fatalf("!abc/keep.txt must unignore abc/keep.txt")
	}

	ignoredParent := newGitignoreStack().push(".", []byte("node_modules/\n"))
	if !ignoredParent.isIgnored("node_modules/pkg/index.js", false) {
		t.Fatalf("file inside ignored directory node_modules/ must be ignored")
	}

	capped := newGitignoreStack()
	bigRules := make([]byte, 0, gitignoreMaxRules*8)
	for range gitignoreMaxRules {
		bigRules = append(bigRules, "*.tmp\n"...)
	}
	for range 10 {
		capped = capped.push(".", bigRules)
	}
	if capped.inner.RuleCount() != gitignoreMaxTotalRules {
		t.Fatalf("cumulative rules = %d, want capped at %d", capped.inner.RuleCount(), gitignoreMaxTotalRules)
	}
}
