package interpreter

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
)

func TestDefaultManifestPinsEveryRuntime(t *testing.T) {
	manifest, err := DefaultManifest()
	if err != nil {
		t.Fatalf("DefaultManifest: %v", err)
	}
	want := map[string]string{"python": "python/bin/python3.12", "javascript": "node-v26.13.0-linux-x64/bin/node", "go": "go/bin/go"}
	got := manifest.IDs()
	if len(got) != len(want) {
		t.Fatalf("IDs = %v, want %d runtimes", got, len(want))
	}
	for id, executable := range want {
		runtime, ok := manifest.Lookup(id)
		if !ok {
			t.Errorf("runtime %q is not pinned", id)
			continue
		}
		if runtime.Executable != executable {
			t.Errorf("%s executable = %q, want %q", id, runtime.Executable, executable)
		}
		if !strings.HasSuffix(runtime.Archive, ".tar.gz") || !sha256HexPattern.MatchString(runtime.SHA256) {
			t.Errorf("%s archive %q or digest %q is not well formed", id, runtime.Archive, runtime.SHA256)
		}
	}
}

func TestManifestAccessorsReturnCopies(t *testing.T) {
	manifest, err := DefaultManifest()
	if err != nil {
		t.Fatal(err)
	}
	runtime, _ := manifest.Lookup("javascript")
	runtime.Argv[0] = "mutated"
	runtime.Environment["OPENSSL_CONF"] = "mutated"
	again, _ := manifest.Lookup("javascript")
	if again.Argv[0] != PlaceholderExecutable || again.Environment["OPENSSL_CONF"] != "/dev/null" {
		t.Fatalf("Lookup exposed mutable manifest data: %+v", again)
	}
	all := manifest.Runtimes()
	all[0].Version = "mutated"
	if manifest.Runtimes()[0].Version == "mutated" {
		t.Fatal("Runtimes exposed mutable manifest data")
	}
	if _, ok := manifest.Lookup("ruby"); ok {
		t.Fatal("Lookup found a runtime that is not pinned")
	}
}

func TestDefaultManifestEnvironmentEntriesAreEffective(t *testing.T) {
	manifest, err := DefaultManifest()
	if err != nil {
		t.Fatalf("DefaultManifest: %v", err)
	}
	for _, runtime := range manifest.Runtimes() {
		if !slices.Contains(runtime.Argv, "-I") {
			continue
		}
		for key := range runtime.Environment {
			if strings.HasPrefix(key, "PYTHON") {
				t.Errorf("runtime %q pins -I (implies -E) but records ignored environment key %s", runtime.ID, key)
			}
		}
	}
	python, ok := manifest.Lookup("python")
	if !ok {
		t.Fatal("python runtime is not pinned")
	}
	utf8Index := slices.Index(python.Argv, "-X")
	if utf8Index < 0 || utf8Index+1 >= len(python.Argv) || python.Argv[utf8Index+1] != "utf8" {
		t.Errorf("python argv %v does not enable UTF-8 mode with -X utf8", python.Argv)
	}
	if _, ok := manifest.LookupForPlatform("javascript", "linux", "amd64"); !ok {
		t.Fatal("javascript runtime missing linux/amd64 platform")
	}
	if _, ok := manifest.LookupForPlatform("javascript", "linux", "arm64"); !ok {
		t.Fatal("javascript runtime missing linux/arm64 platform")
	}
	store, err := NewStore(t.TempDir(), manifest, nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if _, err := store.lookupForPlatform("javascript", "darwin", "arm64"); !fault.HasCode(err, ErrorCodeUnsupportedPlatform) {
		t.Fatalf("unsupported platform lookup err = %v, want %s", err, ErrorCodeUnsupportedPlatform)
	}
	if _, err := store.lookupForPlatform("javascript", "linux", "arm64"); err != nil {
		t.Fatalf("linux/arm64 lookup failed: %v", err)
	}
}

func validRuntime() Runtime {
	return Runtime{
		ID: "python", Version: "3.12.1", Archive: "py-3.12.1.tar.gz", SHA256: strings.Repeat("a", 64),
		Executable: "python/bin/python3", Argv: []string{PlaceholderExecutable, "-I", PlaceholderSource},
		Environment: map[string]string{"PYTHONIOENCODING": "utf-8"},
	}
}

func manifestWith(t *testing.T, mutate func(*Runtime)) []byte {
	t.Helper()
	runtime := validRuntime()
	mutate(&runtime)
	data, err := json.Marshal(manifestFile{Runtimes: []Runtime{runtime}})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func duplicateRuntimeManifest(t *testing.T) []byte {
	t.Helper()
	data, err := json.Marshal(manifestFile{Runtimes: []Runtime{validRuntime(), validRuntime()}})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestParseManifestRejectsMalformedInput(t *testing.T) {
	valid := manifestWith(t, func(*Runtime) {})
	cases := []struct {
		name string
		data []byte
	}{
		{name: "empty input", data: nil},
		{name: "not json", data: []byte("runtimes: []")},
		{name: "no runtimes", data: []byte(`{"runtimes":[]}`)},
		{name: "unknown field", data: []byte(strings.Replace(string(valid), `"id"`, `"extra":1,"id"`, 1))},
		{name: "unknown top-level field", data: []byte(`{"runtimes":[],"extra":1}`)},
		{name: "trailing content", data: append(append([]byte{}, valid...), []byte(`{}`)...)},
		{name: "oversized", data: append(append([]byte{}, valid...), []byte(strings.Repeat(" ", maxManifestBytes))...)},
		{name: "duplicate runtime", data: duplicateRuntimeManifest(t)},
		{name: "uppercase id", data: manifestWith(t, func(r *Runtime) { r.ID = "Python" })},
		{name: "id with a slash", data: manifestWith(t, func(r *Runtime) { r.ID = "py/thon" })},
		{name: "version with a slash", data: manifestWith(t, func(r *Runtime) { r.Version = "1/2" })},
		{name: "version starting with a dot", data: manifestWith(t, func(r *Runtime) { r.Version = ".1" })},
		{name: "archive with a path", data: manifestWith(t, func(r *Runtime) { r.Archive = "dir/py.tar.gz" })},
		{name: "archive not tar.gz", data: manifestWith(t, func(r *Runtime) { r.Archive = "py.zip" })},
		{name: "short digest", data: manifestWith(t, func(r *Runtime) { r.SHA256 = "abc" })},
		{name: "uppercase digest", data: manifestWith(t, func(r *Runtime) { r.SHA256 = strings.Repeat("A", 64) })},
		{name: "absolute executable", data: manifestWith(t, func(r *Runtime) { r.Executable = "/usr/bin/python3" })},
		{name: "traversing executable", data: manifestWith(t, func(r *Runtime) { r.Executable = "python/../../bin/sh" })},
		{name: "empty executable", data: manifestWith(t, func(r *Runtime) { r.Executable = "" })},
		{name: "dot executable", data: manifestWith(t, func(r *Runtime) { r.Executable = "." })},
		{name: "argv without executable first", data: manifestWith(t, func(r *Runtime) { r.Argv = []string{"-I", PlaceholderSource} })},
		{name: "argv with the executable twice", data: manifestWith(t, func(r *Runtime) {
			r.Argv = []string{PlaceholderExecutable, PlaceholderExecutable, PlaceholderSource}
		})},
		{name: "argv without a source", data: manifestWith(t, func(r *Runtime) { r.Argv = []string{PlaceholderExecutable, "-I"} })},
		{name: "argv with two sources", data: manifestWith(t, func(r *Runtime) {
			r.Argv = []string{PlaceholderExecutable, PlaceholderSource, PlaceholderSource}
		})},
		{name: "argv with an unknown placeholder", data: manifestWith(t, func(r *Runtime) {
			r.Argv = []string{PlaceholderExecutable, "{stdin}", PlaceholderSource}
		})},
		{name: "argv with an empty entry", data: manifestWith(t, func(r *Runtime) {
			r.Argv = []string{PlaceholderExecutable, "", PlaceholderSource}
		})},
		{name: "program placeholder without a build", data: manifestWith(t, func(r *Runtime) {
			r.Argv = []string{PlaceholderExecutable, PlaceholderSource, PlaceholderProgram}
		})},
		{name: "build with a run argv that names the source", data: manifestWith(t, func(r *Runtime) { r.Build = validBuild(); r.Argv = []string{PlaceholderProgram, PlaceholderSource} })},
		{name: "build with a run argv that names the executable", data: manifestWith(t, func(r *Runtime) { r.Build = validBuild(); r.Argv = []string{PlaceholderExecutable} })},
		{name: "build with a run argv that does not start with the program", data: manifestWith(t, func(r *Runtime) { r.Build = validBuild(); r.Argv = []string{"-x", PlaceholderProgram} })},
		{name: "build argv without the program", data: manifestWith(t, func(r *Runtime) {
			r.Build = validBuild()
			r.Build.Argv = []string{PlaceholderExecutable, "build", PlaceholderSource}
		})},
		{name: "build argv with two programs", data: manifestWith(t, func(r *Runtime) {
			r.Build = validBuild()
			r.Build.Argv = []string{PlaceholderExecutable, PlaceholderProgram, PlaceholderProgram, PlaceholderSource}
		})},
		{name: "build argv without the source", data: manifestWith(t, func(r *Runtime) {
			r.Build = validBuild()
			r.Build.Argv = []string{PlaceholderExecutable, "build", PlaceholderProgram}
		})},
		{name: "build argv not starting with the executable", data: manifestWith(t, func(r *Runtime) {
			r.Build = validBuild()
			r.Build.Argv = []string{"build", PlaceholderExecutable, PlaceholderProgram, PlaceholderSource}
		})},
		{name: "build argv with an unknown placeholder", data: manifestWith(t, func(r *Runtime) {
			r.Build = validBuild()
			r.Build.Argv = []string{PlaceholderExecutable, "{out}", PlaceholderProgram, PlaceholderSource}
		})},
		{name: "absolute build program", data: manifestWith(t, func(r *Runtime) { r.Build = validBuild(); r.Build.Program = "/tmp/program" })},
		{name: "traversing build program", data: manifestWith(t, func(r *Runtime) { r.Build = validBuild(); r.Build.Program = "../program" })},
		{name: "empty build program", data: manifestWith(t, func(r *Runtime) { r.Build = validBuild(); r.Build.Program = "" })},
		{name: "build environment setting PATH", data: manifestWith(t, func(r *Runtime) {
			r.Build = validBuild()
			r.Build.Environment = map[string]string{"PATH": "/usr/bin"}
		})},
		{name: "build environment setting LD_PRELOAD", data: manifestWith(t, func(r *Runtime) {
			r.Build = validBuild()
			r.Build.Environment = map[string]string{"LD_PRELOAD": "x.so"}
		})},
		{name: "unknown build field", data: []byte(strings.Replace(string(manifestWith(t, func(r *Runtime) { r.Build = validBuild() })), `"program"`, `"extra":1,"program"`, 1))},
		{name: "environment setting PATH", data: manifestWith(t, func(r *Runtime) { r.Environment = map[string]string{"PATH": "/usr/bin"} })},
		{name: "environment setting LD_PRELOAD", data: manifestWith(t, func(r *Runtime) { r.Environment = map[string]string{"LD_PRELOAD": "x.so"} })},
		{name: "environment lower-case key", data: manifestWith(t, func(r *Runtime) { r.Environment = map[string]string{"home": "x"} })},
		{name: "environment control character", data: manifestWith(t, func(r *Runtime) { r.Environment = map[string]string{"HOME": "a\nb"} })},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseManifest(tc.data)
			requireCode(t, err, ErrorCodeManifestInvalid)
		})
	}
}

func validBuild() *Build {
	return &Build{
		Argv:        []string{PlaceholderExecutable, "build", "-o", PlaceholderProgram, PlaceholderSource},
		Program:     ".go/program",
		Environment: map[string]string{"GOPROXY": "off"},
	}
}

func TestParseManifestAcceptsABuildRuntime(t *testing.T) {
	manifest, err := ParseManifest(manifestWith(t, func(r *Runtime) {
		r.Build = validBuild()
		r.Argv = []string{PlaceholderProgram, "-x"}
	}))
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	runtime, _ := manifest.Lookup("python")
	if !runtime.Builds() {
		t.Fatal("the runtime lost its build phase")
	}
	if got, want := runtime.BuildCommand("/b/go", "main.go", "/r/.go/program"), []string{"/b/go", "build", "-o", "/r/.go/program", "main.go"}; !slices.Equal(got, want) {
		t.Fatalf("BuildCommand = %v, want %v", got, want)
	}
	if got, want := runtime.Command("/b/go", "main.go", "/r/.go/program"), []string{"/r/.go/program", "-x"}; !slices.Equal(got, want) {
		t.Fatalf("Command = %v, want %v", got, want)
	}
	if got, want := runtime.BuildEnvironmentEntries(), []string{"GOPROXY=off"}; !slices.Equal(got, want) {
		t.Fatalf("BuildEnvironmentEntries = %v, want %v", got, want)
	}
	runtime.Build.Argv[0] = "mutated"
	runtime.Build.Environment["GOPROXY"] = "mutated"
	again, _ := manifest.Lookup("python")
	if again.Build.Argv[0] != PlaceholderExecutable || again.Build.Environment["GOPROXY"] != "off" {
		t.Fatalf("Lookup exposed mutable build data: %+v", again.Build)
	}
}

func TestRuntimeWithoutABuildHasNoBuildCommand(t *testing.T) {
	runtime := Runtime{Argv: []string{PlaceholderExecutable, PlaceholderSource}}
	if runtime.Builds() || runtime.BuildCommand("/b/tool", "main.py", "") != nil || runtime.BuildEnvironmentEntries() != nil {
		t.Fatal("a runtime without a build must have no build phase")
	}
}

func TestDefaultManifestBuildsOnlyGo(t *testing.T) {
	manifest, err := DefaultManifest()
	if err != nil {
		t.Fatal(err)
	}
	for _, runtime := range manifest.Runtimes() {
		if want := runtime.ID == "go"; runtime.Builds() != want {
			t.Errorf("%s builds = %v, want %v", runtime.ID, runtime.Builds(), want)
		}
	}
}

func TestParseManifestAcceptsAValidRuntime(t *testing.T) {
	manifest, err := ParseManifest(manifestWith(t, func(*Runtime) {}))
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	if ids := manifest.IDs(); len(ids) != 1 || ids[0] != "python" {
		t.Fatalf("IDs = %v", ids)
	}
}

func FuzzParseManifest(f *testing.F) {
	f.Add(embeddedManifest)
	f.Add([]byte(`{"runtimes":[]}`))
	f.Add([]byte(`{"runtimes":[{"id":"a"}]}`))
	f.Add([]byte(`{"runtimes":null}`))
	f.Add([]byte(`[]`))
	f.Add([]byte(""))
	f.Fuzz(func(t *testing.T, data []byte) {
		manifest, err := ParseManifest(data)
		if err != nil {
			if _, ok := fault.CodeOf[ErrorCode](err); !ok {
				t.Fatalf("error without a code: %v", err)
			}
			return
		}
		runtimes := manifest.Runtimes()
		for i := range runtimes {
			if problems := validateRuntime(&runtimes[i]); len(problems) != 0 {
				t.Fatalf("accepted runtime fails validation: %v", problems)
			}
		}
	})
}
