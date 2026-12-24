package codeexec_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/anggasct/aura/internal/modules/codeexec"
	"github.com/anggasct/aura/internal/modules/codeexec/interpreter"
	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/storage"
)

func TestInterpreterOperationsListAndPreview(t *testing.T) {
	db := operationtest.OpenDatabase(t)
	manifest, err := interpreter.DefaultManifest()
	if err != nil {
		t.Fatalf("DefaultManifest: %v", err)
	}
	store, err := interpreter.NewStore(t.TempDir(), manifest)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	ops := codeexec.NewOperations(&codeexec.OperationDeps{Store: store})
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{codeexec.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})
	caller := operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: principal.OwnerID, Class: principal.ClassOwner}

	res, err := rig.Registry.Invoke(t.Context(), "interpreter.list", &operation.Call{Caller: caller, Input: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatalf("interpreter.list: %v", err)
	}
	var listed struct {
		Rows []struct {
			Runtime string `json:"runtime"`
			State   string `json:"state"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(res.Data, &listed); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(listed.Rows) == 0 {
		t.Fatal("interpreter.list returned no runtimes")
	}

	preview, err := rig.Registry.Preview(t.Context(), "interpreter.remove", &operation.Call{Caller: caller, Input: json.RawMessage(`{"runtime":"python"}`)})
	if err != nil {
		t.Fatalf("interpreter.remove preview: %v", err)
	}
	if !preview.Empty {
		t.Fatalf("preview.Empty = false, want true for absent runtime")
	}

	unavail := codeexec.UnavailableOperations(nil)
	rigOff := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{codeexec.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return unavail.Bindings() },
	})
	if _, err := rigOff.Registry.Invoke(t.Context(), "interpreter.list", &operation.Call{Caller: caller, Input: json.RawMessage(`{}`)}); !fault.HasCode(err, capability.ErrorCodeCapabilityUnavailable) {
		t.Fatalf("unavailable interpreter.list = %v, want %s", err, capability.ErrorCodeCapabilityUnavailable)
	}
}

func buildTestTarGz(t *testing.T, execPath string) (archive []byte, digest string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	body := []byte("#!/bin/sh\necho ok\n")
	if err := tw.WriteHeader(&tar.Header{
		Name:     execPath,
		Mode:     0o755,
		Size:     int64(len(body)),
		Typeflag: tar.TypeReg,
	}); err != nil {
		t.Fatalf("write tar header: %v", err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatalf("write tar body: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	sum := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), hex.EncodeToString(sum[:])
}

func TestInterpreterInstallAllAndLiveVerify(t *testing.T) {
	pyBytes, pySHA := buildTestTarGz(t, "python/bin/python")
	jsBytes, jsSHA := buildTestTarGz(t, "node/bin/node")
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/python.tar.gz":
			_, _ = w.Write(pyBytes)
		case "/node.tar.gz":
			_, _ = w.Write(jsBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	manifestJSON, err := json.Marshal(map[string]any{
		"runtimes": []map[string]any{
			{
				"id":           "python",
				"version":      "3.12.0",
				"archive":      "python.tar.gz",
				"download_url": srv.URL + "/python.tar.gz",
				"sha256":       pySHA,
				"executable":   "python/bin/python",
				"argv":         []string{"{executable}", "{source}"},
			},
			{
				"id":           "javascript",
				"version":      "26.0.0",
				"archive":      "node.tar.gz",
				"download_url": srv.URL + "/node.tar.gz",
				"sha256":       jsSHA,
				"executable":   "node/bin/node",
				"argv":         []string{"{executable}", "{source}"},
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	manifest, err := interpreter.ParseManifest(manifestJSON)
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	store, err := interpreter.NewStore(t.TempDir(), manifest, interpreter.WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	t.Cleanup(func() {
		_, _ = store.Remove(context.Background(), "python", true)
		_, _ = store.Remove(context.Background(), "javascript", true)
	})
	var verifiedCalls atomic.Int32
	ops := codeexec.NewOperations(&codeexec.OperationDeps{
		Store: store,
		Verify: func(context.Context) {
			verifiedCalls.Add(1)
		},
	})
	db := operationtest.OpenDatabase(t)
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{codeexec.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})
	caller := operation.Caller{
		Surface:     operation.SurfaceChat,
		PrincipalID: principal.OwnerID,
		Class:       principal.ClassOwner,
		Direct:      true,
	}

	res, err := rig.Registry.Invoke(t.Context(), "interpreter.install", &operation.Call{
		Caller: caller,
		Input:  json.RawMessage(`{"runtime":"all"}`),
	})
	if err != nil {
		t.Fatalf("interpreter.install all: %v", err)
	}
	if verifiedCalls.Load() != 1 {
		t.Fatalf("live verify calls = %d, want 1", verifiedCalls.Load())
	}
	var out struct {
		Runtime   string `json:"runtime"`
		Verified  bool   `json:"verified"`
		Installed []struct {
			Runtime string `json:"runtime"`
			Version string `json:"version"`
		} `json:"installed"`
	}
	if err := json.Unmarshal(res.Data, &out); err != nil {
		t.Fatalf("decode install result: %v", err)
	}
	if out.Runtime != "all" || !out.Verified || len(out.Installed) != 2 {
		t.Fatalf("unexpected install result: %+v", out)
	}
}

type stubArtifactStore struct {
	storage.ArtifactStore
}

type passProber struct{}

func (passProber) Probe(context.Context, *interpreter.Bundle) error { return nil }

func TestRunnerExecuteRefreshesExternallyInstalledRuntime(t *testing.T) {
	pyBytes, pySHA := buildTestTarGz(t, "python/bin/python")
	manifestJSON, err := json.Marshal(map[string]any{
		"runtimes": []map[string]any{{
			"id":         "python",
			"version":    "3.12.0",
			"archive":    "python.tar.gz",
			"sha256":     pySHA,
			"executable": "python/bin/python",
			"argv":       []string{"{executable}", "{source}"},
		}},
	})
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	manifest, err := interpreter.ParseManifest(manifestJSON)
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	cfg := codeexec.Default()
	mod, err := codeexec.New(t.Context(), &codeexec.ModuleDeps{
		Config:    &cfg,
		DataRoot:  t.TempDir(),
		Manifest:  manifest,
		Artifacts: stubArtifactStore{},
		Prober:    passProber{},
	})
	if err != nil {
		t.Fatalf("codeexec.New: %v", err)
	}
	t.Cleanup(func() { _, _ = mod.Store().Remove(context.Background(), "python", true) })

	mod.VerifyRun(t.Context())
	if mod.Verified().Verified("python") {
		t.Fatal("python should be absent before external install")
	}

	if _, err := mod.Store().InstallFromReader(t.Context(), "python", bytes.NewReader(pyBytes)); err != nil {
		t.Fatalf("external InstallFromReader: %v", err)
	}

	_, execErr := mod.Runner().Execute(t.Context(), &codeexec.Request{
		Runtime: "python",
		Source:  "print(1)",
	})
	if fault.HasCode(execErr, codeexec.ErrorCodeUnavailable) {
		t.Fatalf("Runner.Execute returned %v after external install; want refreshAbsent to promote runtime", execErr)
	}
	if !mod.Verified().Verified("python") {
		t.Fatal("Runner.Execute did not promote externally installed python runtime to verified")
	}
}
