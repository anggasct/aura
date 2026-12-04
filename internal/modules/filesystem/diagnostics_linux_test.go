//go:build linux

package filesystem

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestWriteAndEditPreMutationFailuresSettleStateFailed(t *testing.T) {
	ctx := t.Context()
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "existing.txt"), []byte("alpha\nbeta\nalpha\n"), 0o600); err != nil {
		t.Fatalf("WriteFile existing: %v", err)
	}
	if err := os.WriteFile(filepath.Join(ws, "bin.dat"), []byte{0x00, 0x01, 0x02}, 0o600); err != nil {
		t.Fatalf("WriteFile bin: %v", err)
	}
	if err := os.Mkdir(filepath.Join(ws, "adir"), 0o700); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}

	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), effect.Schema())
	session := turn.Session{ID: "sess-fs-diag", OwnerID: principal.OwnerID}
	if err := turnstore.NewSessionService(db).Create(ctx, &session); err != nil {
		t.Fatalf("Create session: %v", err)
	}
	journal, err := effect.NewJournal(db, effect.Options{Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("NewJournal: %v", err)
	}
	executor, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	var observed []toolbroker.Observation
	broker, err := toolbroker.New(&toolbroker.Options{
		HostCapabilities: capabilitytest.Host(t),
		Effects:          executor,
		ApprovalDecider:  func(context.Context, *toolbroker.ApprovalPrompt) (bool, error) { return true, nil },
		Observer: func(_ context.Context, obs toolbroker.Observation) {
			observed = append(observed, obs)
		},
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	adapters, err := NewAdapters(&Options{Workspace: ws, MaxFileBytes: 64, MaxDirEntries: 32})
	if err != nil {
		t.Fatalf("NewAdapters: %v", err)
	}
	if err := broker.RegisterProvider(NewToolProvider(adapters)); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	cases := []struct {
		name     string
		tool     string
		args     map[string]any
		wantCode ErrorCode
		wantHint string
	}{
		{
			name:     "write_file EEXIST with overwrite false",
			tool:     WriteFileToolName,
			args:     map[string]any{"path": "existing.txt", "content": "new"},
			wantCode: ErrorCodeFileExists,
			wantHint: "overwrite: true",
		},
		{
			name:     "write_file on directory",
			tool:     WriteFileToolName,
			args:     map[string]any{"path": "adir", "content": "new"},
			wantCode: ErrorCodeIsDirectory,
			wantHint: "directory",
		},
		{
			name:     "write_file exceeds MaxFileBytes",
			tool:     WriteFileToolName,
			args:     map[string]any{"path": "big.txt", "content": strings.Repeat("a", 128)},
			wantCode: ErrorCodeFileTooLarge,
			wantHint: "64 bytes",
		},
		{
			name:     "edit_file missing file",
			tool:     EditFileToolName,
			args:     map[string]any{"path": "missing.txt", "target": "a", "replacement": "b"},
			wantCode: ErrorCodeFileNotFound,
			wantHint: "write_file",
		},
		{
			name:     "edit_file missing parent dir",
			tool:     EditFileToolName,
			args:     map[string]any{"path": "nodir/missing.txt", "target": "a", "replacement": "b"},
			wantCode: ErrorCodeFileNotFound,
			wantHint: "write_file",
		},
		{
			name:     "edit_file binary file",
			tool:     EditFileToolName,
			args:     map[string]any{"path": "bin.dat", "target": "a", "replacement": "b"},
			wantCode: ErrorCodeBinaryFile,
			wantHint: "binary",
		},
		{
			name:     "edit_file target not found with line range",
			tool:     EditFileToolName,
			args:     map[string]any{"path": "existing.txt", "target": "gamma", "replacement": "delta", "start_line": 1, "end_line": 2},
			wantCode: ErrorCodeTargetNotFound,
			wantHint: "lines 1-2",
		},
		{
			name:     "edit_file ambiguous target",
			tool:     EditFileToolName,
			args:     map[string]any{"path": "existing.txt", "target": "alpha", "replacement": "omega"},
			wantCode: ErrorCodeTargetAmbiguous,
			wantHint: "replace_all",
		},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(tc.args)
			if err != nil {
				t.Fatalf("Marshal: %v", err)
			}
			idem := "idem-fs-" + tc.name
			_, err = broker.Execute(ctx, &toolbroker.ToolRequest{
				RequestID:       "req-" + tc.name,
				TurnID:          "turn-1",
				SessionID:       session.ID,
				PrincipalID:     principal.OwnerID,
				PrincipalClass:  principal.ClassOwner,
				ToolName:        tc.tool,
				ToolVersion:     tools.Version,
				Arguments:       raw,
				Capabilities:    []string{"workspace-write"},
				Trust:           approval.TrustOwnerInput,
				IdempotencyKey:  idem,
				EventSequence:   uint64(i + 1),
				EventInvocation: "inv-fs",
				EventBranch:     "main",
				EventAuthor:     "agent",
			})
			if err == nil {
				t.Fatal("Execute unexpectedly succeeded")
			}
			if !strings.Contains(err.Error(), tc.wantHint) {
				t.Fatalf("err = %q, want hint %q", err.Error(), tc.wantHint)
			}
			last := observed[len(observed)-1]
			if last.ErrorCode != string(tc.wantCode) {
				t.Fatalf("observed ErrorCode = %q, want %q", last.ErrorCode, tc.wantCode)
			}
			intents, listErr := journal.ListByState(ctx, effect.StateFailed, 0)
			if listErr != nil {
				t.Fatalf("ListByState(failed): %v", listErr)
			}
			var found bool
			for j := range intents {
				if intents[j].IdempotencyKey == idem {
					found = true
					if intents[j].SafeErrorCode != string(tc.wantCode) {
						t.Fatalf("intent SafeErrorCode = %q, want %q", intents[j].SafeErrorCode, tc.wantCode)
					}
					break
				}
			}
			if !found {
				t.Fatalf("intent %q did not settle as StateFailed", idem)
			}
		})
	}

	unknowns, err := journal.ListByState(ctx, effect.StateUnknown, 0)
	if err != nil {
		t.Fatalf("ListByState(unknown): %v", err)
	}
	if len(unknowns) != 0 {
		t.Fatalf("StateUnknown intents = %d, want 0", len(unknowns))
	}
}

func TestWriteFileEnsureParentDirPostMutationNotMarkedNotPerformed(t *testing.T) {
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "blocker"), []byte("x"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	adapters, err := NewAdapters(&Options{Workspace: ws, MaxFileBytes: 1024, MaxDirEntries: 10})
	if err != nil {
		t.Fatalf("NewAdapters: %v", err)
	}
	write := adapters[WriteFileToolName+"@"+tools.Version]
	_, err = write(t.Context(), fsRequest(t, map[string]any{"path": "blocker/child.txt", "content": "hi"}), approvalConstraints())
	var np *toolbroker.NotPerformedError
	if !errors.As(err, &np) {
		t.Fatalf("pre-mutation ENOTDIR err = %v, want NotPerformed", err)
	}
}
