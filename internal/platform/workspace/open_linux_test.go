//go:build linux

package workspace

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
)

func TestOpenReadStaysBeneathTheWorkspace(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.md")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "docs", "policy.md"), []byte("policy"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(outside), filepath.Join(root, "linked-dir")); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name       string
		path       string
		wantBody   string
		wantCode   bool
		wantAbsent bool
	}{
		{name: "a file", path: "docs/policy.md", wantBody: "policy"},
		{name: "a symlink to a file outside", path: "link.md", wantCode: true},
		{name: "a path through a symlinked directory", path: "linked-dir/secret.md", wantCode: true},
		{name: "a parent segment", path: "../secret.md", wantCode: true},
		{name: "an absolute path", path: outside, wantCode: true},
		{name: "a missing file", path: "docs/missing.md", wantAbsent: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			file, err := OpenRead(root, tc.path)

			switch {
			case tc.wantCode:
				if !fault.HasCode(err, ErrorCodeOutside) {
					t.Fatalf("OpenRead(%q) = %v, want %s", tc.path, err, ErrorCodeOutside)
				}
			case tc.wantAbsent:
				if !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("OpenRead(%q) = %v, want a missing file", tc.path, err)
				}
			default:
				if err != nil {
					t.Fatalf("OpenRead(%q): %v", tc.path, err)
				}
				defer func() { _ = file.Close() }()
				body, err := io.ReadAll(file)
				if err != nil || string(body) != tc.wantBody {
					t.Fatalf("body = %q, %v, want %q", body, err, tc.wantBody)
				}
			}
		})
	}
}

func TestOpenDirStaysBeneathTheWorkspace(t *testing.T) {
	root := t.TempDir()
	outsideDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(outsideDir, "secret.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "bundles", "alpha"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "bundles", "alpha", "hello.txt"), []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(root, "bundles", "escape")); err != nil {
		t.Fatal(err)
	}
	dir, err := OpenDir(root, "bundles/alpha")
	if err != nil {
		t.Fatalf("OpenDir(bundles/alpha): %v", err)
	}
	defer func() { _ = dir.Close() }()
	got, err := dir.ReadFile("hello.txt")
	if err != nil || string(got) != "ok" {
		t.Fatalf("ReadFile(hello.txt) = %q, %v", got, err)
	}
	for _, bad := range []string{"bundles/escape", "../", outsideDir} {
		if opened, err := OpenDir(root, bad); !fault.HasCode(err, ErrorCodeOutside) {
			if opened != nil {
				_ = opened.Close()
			}
			t.Errorf("OpenDir(%q) = %v, want %s", bad, err, ErrorCodeOutside)
		}
	}
	if opened, err := OpenDir(root, "bundles/alpha/hello.txt"); err == nil {
		_ = opened.Close()
		t.Errorf("OpenDir on a regular file unexpectedly succeeded")
	}
}

func TestOpenHostDirRejectsSymlinksAndFiles(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "bundle")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(target, "a.txt")
	if err := os.WriteFile(file, []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	opened, err := OpenHostDir(target)
	if err != nil {
		t.Fatalf("OpenHostDir(target): %v", err)
	}
	defer func() { _ = opened.Close() }()
	if body, err := opened.ReadFile("a.txt"); err != nil || string(body) != "hi" {
		t.Fatalf("ReadFile = %q, %v", body, err)
	}
	if bad, err := OpenHostDir(link); !fault.HasCode(err, ErrorCodeSymlink) {
		if bad != nil {
			_ = bad.Close()
		}
		t.Errorf("OpenHostDir(link) = %v, want %s", err, ErrorCodeSymlink)
	}
	if bad, err := OpenHostDir(file); err == nil {
		_ = bad.Close()
		t.Errorf("OpenHostDir(file) unexpectedly succeeded")
	}
}
