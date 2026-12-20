package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExportContractsDeterministicAndDetectsDrift(t *testing.T) {
	t.Parallel()

	first, err := renderManifest()
	if err != nil {
		t.Fatalf("renderManifest first: %v", err)
	}
	second, err := renderManifest()
	if err != nil {
		t.Fatalf("renderManifest second: %v", err)
	}
	if !bytes.Equal(first, second) {
		t.Fatal("renderManifest output is not deterministic")
	}

	target := filepath.Join(t.TempDir(), "app-contracts.json")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"-write", "-file", target}, &stdout, &stderr); code != 0 {
		t.Fatalf("write exit = %d, stderr = %s", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"-check", "-file", target}, &stdout, &stderr); code != 0 {
		t.Fatalf("check exit = %d, stdout = %s, stderr = %s", code, stdout.String(), stderr.String())
	}

	mutated := bytes.Replace(first, []byte(`"schema_version": 1`), []byte(`"schema_version": 99`), 1)
	if err := os.WriteFile(target, mutated, 0o600); err != nil {
		t.Fatalf("write mutated file: %v", err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"-check", "-file", target}, &stdout, &stderr); code != 1 {
		t.Fatalf("mutated check exit = %d, want 1", code)
	}
	if !strings.Contains(stdout.String(), "differs at line") {
		t.Fatalf("expected line diff output, got: %s", stdout.String())
	}
}
