package filesystem

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
)

func TestFilesystemToolsMatchBuiltinCatalog(t *testing.T) {
	definitions := ToolDefinitions()
	rules := ToolRules()
	if len(definitions) != 10 {
		t.Fatalf("ToolDefinitions() count = %d, want 10", len(definitions))
	}
	if len(rules) != len(definitions) {
		t.Fatalf("ToolRules() count = %d, want %d", len(rules), len(definitions))
	}

	payloads := map[string][]struct {
		name string
		raw  string
		ok   bool
	}{
		ReadFileToolName: {
			{name: "valid path only", raw: `{"path":"note.txt"}`, ok: true},
			{name: "valid with max_bytes", raw: `{"path":"note.txt","max_bytes":1024}`, ok: true},
			{name: "valid with line range", raw: `{"path":"note.txt","start_line":2,"end_line":5}`, ok: true},
			{name: "valid with start_line only", raw: `{"path":"note.txt","start_line":3}`, ok: true},
			{name: "valid with end_line only", raw: `{"path":"note.txt","end_line":10}`, ok: true},
			{name: "end_line before start_line", raw: `{"path":"note.txt","start_line":5,"end_line":2}`, ok: false},
			{name: "zero start_line", raw: `{"path":"note.txt","start_line":0}`, ok: false},
			{name: "missing path", raw: `{}`, ok: false},
			{name: "empty path", raw: `{"path":""}`, ok: false},
			{name: "non-string path", raw: `{"path":1}`, ok: false},
			{name: "zero max_bytes", raw: `{"path":"note.txt","max_bytes":0}`, ok: false},
			{name: "negative max_bytes", raw: `{"path":"note.txt","max_bytes":-5}`, ok: false},
			{name: "fractional max_bytes", raw: `{"path":"note.txt","max_bytes":1.5}`, ok: false},
			{name: "string max_bytes", raw: `{"path":"note.txt","max_bytes":"10"}`, ok: false},
			{name: "unknown key", raw: `{"path":"note.txt","extra":true}`, ok: false},
			{name: "duplicate key", raw: `{"path":"a","path":"b"}`, ok: false},
			{name: "trailing data", raw: `{"path":"note.txt"} {}`, ok: false},
			{name: "not object", raw: `[]`, ok: false},
			{name: "invalid json", raw: `{`, ok: false},
		},
		WriteFileToolName: {
			{name: "valid minimal", raw: `{"path":"note.txt","content":"hello"}`, ok: true},
			{name: "valid with overwrite", raw: `{"path":"note.txt","content":"hello","overwrite":true}`, ok: true},
			{name: "valid with append", raw: `{"path":"note.txt","content":"hello","append":true}`, ok: true},
			{name: "overwrite and append both true", raw: `{"path":"note.txt","content":"hello","overwrite":true,"append":true}`, ok: false},
			{name: "missing path", raw: `{"content":"hello"}`, ok: false},
			{name: "empty path", raw: `{"path":"","content":"hello"}`, ok: false},
			{name: "missing content", raw: `{"path":"note.txt"}`, ok: false},
			{name: "empty content", raw: `{"path":"note.txt","content":""}`, ok: false},
			{name: "non-string content", raw: `{"path":"note.txt","content":123}`, ok: false},
			{name: "non-bool overwrite", raw: `{"path":"note.txt","content":"x","overwrite":"yes"}`, ok: false},
			{name: "non-bool append", raw: `{"path":"note.txt","content":"x","append":"yes"}`, ok: false},
			{name: "unknown key", raw: `{"path":"note.txt","content":"x","extra":1}`, ok: false},
			{name: "duplicate key", raw: `{"path":"a","path":"b","content":"x"}`, ok: false},
			{name: "trailing data", raw: `{"path":"a","content":"x"} {}`, ok: false},
			{name: "not object", raw: `"x"`, ok: false},
		},
		EditFileToolName: {
			{name: "valid minimal", raw: `{"path":"a.go","target":"old","replacement":"new"}`, ok: true},
			{name: "valid empty replacement", raw: `{"path":"a.go","target":"old","replacement":""}`, ok: true},
			{name: "valid line window and replace_all", raw: `{"path":"a.go","target":"x","replacement":"y","start_line":1,"end_line":10,"replace_all":true}`, ok: true},
			{name: "end_line before start_line", raw: `{"path":"a.go","target":"x","replacement":"y","start_line":5,"end_line":3}`, ok: false},
			{name: "empty target", raw: `{"path":"a.go","target":"","replacement":"y"}`, ok: false},
			{name: "missing replacement", raw: `{"path":"a.go","target":"x"}`, ok: false},
			{name: "non-string replacement", raw: `{"path":"a.go","target":"x","replacement":42}`, ok: false},
			{name: "unknown key", raw: `{"path":"a.go","target":"x","replacement":"y","extra":1}`, ok: false},
		},
		MultiEditToolName: {
			{name: "valid single edit", raw: `{"edits":[{"path":"a.go","target":"old","replacement":"new"}]}`, ok: true},
			{name: "valid multiple edits", raw: `{"edits":[{"path":"a.go","target":"old","replacement":"new"},{"path":"b.go","target":"x","replacement":"","replace_all":true}]}`, ok: true},
			{name: "empty edits", raw: `{"edits":[]}`, ok: false},
			{name: "missing edits", raw: `{}`, ok: false},
			{name: "unknown top-level key", raw: `{"edits":[{"path":"a.go","target":"x","replacement":"y"}],"extra":1}`, ok: false},
			{name: "invalid entry missing replacement", raw: `{"edits":[{"path":"a.go","target":"x"}]}`, ok: false},
		},
		DeleteFileToolName: {
			{name: "valid minimal", raw: `{"path":"obsolete.txt"}`, ok: true},
			{name: "missing path", raw: `{}`, ok: false},
			{name: "empty path", raw: `{"path":""}`, ok: false},
			{name: "unknown key", raw: `{"path":"a.txt","recursive":true}`, ok: false},
		},
		MoveFileToolName: {
			{name: "valid minimal", raw: `{"source":"a.txt","destination":"b.txt"}`, ok: true},
			{name: "valid overwrite", raw: `{"source":"a.txt","destination":"b.txt","overwrite":true}`, ok: true},
			{name: "missing source", raw: `{"destination":"b.txt"}`, ok: false},
			{name: "missing destination", raw: `{"source":"a.txt"}`, ok: false},
			{name: "non-bool overwrite", raw: `{"source":"a.txt","destination":"b.txt","overwrite":"yes"}`, ok: false},
			{name: "unknown key", raw: `{"source":"a.txt","destination":"b.txt","extra":1}`, ok: false},
		},
		ListDirToolName: {
			{name: "valid minimal", raw: `{"path":"."}`, ok: true},
			{name: "valid recursive", raw: `{"path":".","recursive":true}`, ok: true},
			{name: "missing path", raw: `{}`, ok: false},
			{name: "empty path", raw: `{"path":""}`, ok: false},
			{name: "non-bool recursive", raw: `{"path":".","recursive":"true"}`, ok: false},
			{name: "unknown key", raw: `{"path":".","extra":false}`, ok: false},
			{name: "duplicate key", raw: `{"path":".","path":"sub"}`, ok: false},
			{name: "trailing data", raw: `{"path":"."} {}`, ok: false},
			{name: "not object", raw: `123`, ok: false},
		},
		GrepSearchToolName: {
			{name: "valid minimal", raw: `{"pattern":"func main"}`, ok: true},
			{name: "valid all options", raw: `{"path":"src","pattern":"foo.*bar","regex":true,"case_sensitive":false,"include":"*.go","max_matches":50,"respect_gitignore":false}`, ok: true},
			{name: "non-bool respect_gitignore", raw: `{"pattern":"x","respect_gitignore":"no"}`, ok: false},
			{name: "missing pattern", raw: `{"path":"."}`, ok: false},
			{name: "empty pattern", raw: `{"pattern":""}`, ok: false},
			{name: "oversized pattern", raw: `{"pattern":"` + strings.Repeat("a", 513) + `"}`, ok: false},
			{name: "max_matches over cap", raw: `{"pattern":"x","max_matches":501}`, ok: false},
			{name: "empty include", raw: `{"pattern":"x","include":""}`, ok: false},
			{name: "unknown key", raw: `{"pattern":"x","extra":1}`, ok: false},
		},
		FindFilesToolName: {
			{name: "valid empty object", raw: `{}`, ok: true},
			{name: "valid all options", raw: `{"path":"internal","pattern":"**/*.go","max_depth":4,"max_results":100,"respect_gitignore":false}`, ok: true},
			{name: "non-bool respect_gitignore", raw: `{"respect_gitignore":"false"}`, ok: false},
			{name: "valid zero max_depth", raw: `{"max_depth":0}`, ok: true},
			{name: "max_depth over cap", raw: `{"max_depth":33}`, ok: false},
			{name: "max_results over cap", raw: `{"max_results":501}`, ok: false},
			{name: "empty path", raw: `{"path":""}`, ok: false},
			{name: "empty pattern", raw: `{"pattern":""}`, ok: false},
			{name: "unknown key", raw: `{"extra":true}`, ok: false},
		},
	}

	for i := range definitions {
		got := definitions[i]
		t.Run(got.Name, func(t *testing.T) {
			if got.Validator == nil {
				t.Fatalf("%s Validator must not be nil", got.Key())
			}
			wantRule := toolbroker.DefaultRule(&got)
			if !reflect.DeepEqual(rules[i], wantRule) {
				t.Fatalf("rule mismatch:\n got: %+v\nwant: %+v", rules[i], wantRule)
			}
			if (got.Name == WriteFileToolName || got.Name == EditFileToolName || got.Name == MoveFileToolName) && (got.RequiresApproval || !got.Effectful || !got.StateChanging || !got.ExactDisplay) {
				t.Fatalf("%s flags mismatch: %+v", got.Name, got)
			}
			if got.Name == DeleteFileToolName && (!got.RequiresApproval || !got.Effectful || !got.StateChanging || !got.ExactDisplay) {
				t.Fatalf("%s flags mismatch: %+v", got.Name, got)
			}

			for _, tc := range payloads[got.Name] {
				t.Run(tc.name, func(t *testing.T) {
					gotOut, gotErr := got.Validate(json.RawMessage(tc.raw))
					if (gotErr == nil) != tc.ok {
						t.Fatalf("got.Validate(%s) err = %v, want ok=%t", tc.raw, gotErr, tc.ok)
					}
					if tc.ok && !json.Valid(gotOut) {
						t.Fatalf("validated output is not valid JSON: %s", gotOut)
					}
				})
			}
		})
	}
}

func TestNewRejectsNilDeps(t *testing.T) {
	if _, err := New(nil); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("New(nil) err = %v, want code %q", err, ErrorCodeInvalidArgument)
	}
}

func TestNilModuleToolsIsEmpty(t *testing.T) {
	var mod *Module
	if got := mod.Tools(); got != nil {
		t.Fatalf("(*Module)(nil).Tools() = %v, want nil", got)
	}
	var provider *toolProvider
	if got := provider.Tools(); got != nil {
		t.Fatalf("(*toolProvider)(nil).Tools() = %v, want nil", got)
	}
}

func TestNewToolProviderRegistersWithBroker(t *testing.T) {
	stub := func(_ context.Context, _ *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
		return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{}`)}, nil
	}
	adapters := map[string]toolbroker.Adapter{
		ReadFileToolName + "@" + tools.Version:     stub,
		WriteFileToolName + "@" + tools.Version:    stub,
		EditFileToolName + "@" + tools.Version:     stub,
		DeleteFileToolName + "@" + tools.Version:   stub,
		MoveFileToolName + "@" + tools.Version:     stub,
		ListDirToolName + "@" + tools.Version:      stub,
		GrepSearchToolName + "@" + tools.Version:   stub,
		FindFilesToolName + "@" + tools.Version:    stub,
		InspectImageToolName + "@" + tools.Version: stub,
	}
	provider := NewToolProvider(adapters)
	registrations := provider.Tools()
	if len(registrations) != 9 {
		t.Fatalf("registrations = %d, want 9", len(registrations))
	}

	broker, err := toolbroker.New(&toolbroker.Options{
		Policy: approval.Policy{Version: "builtin-tools-v1", Rules: map[string]approval.Rule{}},
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	if err := broker.RegisterProvider(provider); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}
	policy := broker.Policy()
	for _, name := range []string{ReadFileToolName, WriteFileToolName, EditFileToolName, DeleteFileToolName, MoveFileToolName, ListDirToolName, GrepSearchToolName, FindFilesToolName, InspectImageToolName} {
		if _, ok := policy.Rules[name]; !ok {
			t.Errorf("policy missing rule for %q", name)
		}
	}
}
