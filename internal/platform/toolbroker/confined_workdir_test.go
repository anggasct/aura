package toolbroker

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestConfinedWorkDirBlocksEscapesEvenWhenUnconfined(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	projRoot := t.TempDir()
	sub1 := filepath.Join(projRoot, "sub1")
	sub2 := filepath.Join(projRoot, "sub2")
	for _, dir := range []string{sub1, sub2} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	if err := os.Symlink(filepath.Join(sub2, "dangling-target.txt"), filepath.Join(sub1, "dangling-escape.txt")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	broker, err := New(&Options{
		Unconfined: func(context.Context, principal.Class, turn.Origin) bool { return true },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	def := tools.Definition{
		Name:      "write_file",
		Version:   tools.Version,
		Schema:    json.RawMessage(`{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","additionalProperties":true}`),
		Validator: func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
	}
	rule := DefaultRule(&def)
	var executed []string
	if err := broker.RegisterTool(&def, func(_ context.Context, req *ToolRequest, _ approval.Constraints) (ToolResult, error) {
		executed = append(executed, string(req.Arguments))
		return ToolResult{Class: ResultOK, Output: json.RawMessage(`{"ok":true}`)}, nil
	}, &rule); err != nil {
		t.Fatalf("RegisterTool: %v", err)
	}

	target := &turn.ExecutionTarget{
		Mode:      turn.ExecutionTargetModeStation,
		ProjectID: "proj_shared",
		Folders: []turn.ResolvedProjectFolder{
			{ID: "fld_root", Alias: "root", Location: turn.ExecutionTargetModeStation, RootPath: projRoot, IsPrimary: true},
			{ID: "fld_other", Alias: "other", Location: turn.ExecutionTargetModeStation, RootPath: sub2},
		},
	}

	runWrite := func(id string, args string) error {
		_, err := broker.Execute(ctx, &ToolRequest{
			RequestID:       id,
			TurnID:          "turn-1",
			SessionID:       "child:c1",
			PrincipalID:     principal.OwnerID,
			PrincipalClass:  principal.ClassOwner,
			Origin:          turn.OriginChild,
			ToolName:        "write_file",
			ToolVersion:     tools.Version,
			Arguments:       json.RawMessage(args),
			IdempotencyKey:  id,
			Trust:           approval.TrustOwnerInput,
			ExecutionTarget: target.Clone(),
			Delegation: &turn.DelegationContext{
				ChildID:         "c1",
				Access:          "write",
				ConfinedWorkDir: sub1,
				AllowedTools:    []string{"write_file"},
			},
		})
		return err
	}

	if err := runWrite("ok-rel", `{"path":"inside.txt","content":"a"}`); err != nil {
		t.Fatalf("write inside sub1 (relative) failed: %v", err)
	}
	absInside, mErr := json.Marshal(map[string]string{"path": filepath.Join(sub1, "abs.txt"), "content": "b"})
	if mErr != nil {
		t.Fatalf("marshal absInside: %v", mErr)
	}
	if err := runWrite("ok-abs", string(absInside)); err != nil {
		t.Fatalf("write inside sub1 (absolute) failed: %v", err)
	}
	if len(executed) != 2 {
		t.Fatalf("executed count = %d, want 2", len(executed))
	}

	escapeCases := []struct {
		name     string
		args     map[string]string
		wantCode string
	}{
		{name: "relative parent traversal", args: map[string]string{"path": "../sub2/escape.txt", "content": "x"}, wantCode: ErrorCodeProjectPathOutsideFolders},
		{name: "absolute sibling path", args: map[string]string{"path": filepath.Join(sub2, "escape.txt"), "content": "x"}, wantCode: ErrorCodeProjectPathOutsideFolders},
		{name: "dangling symlink escape", args: map[string]string{"path": "dangling-escape.txt", "content": "x"}, wantCode: ErrorCodeProjectPathOutsideFolders},
		{name: "foreign folder alias", args: map[string]string{"folder": "other", "path": "escape.txt", "content": "x"}, wantCode: ErrorCodeProjectFolderNotFound},
	}
	for _, tc := range escapeCases {
		raw, mErr := json.Marshal(tc.args)
		if mErr != nil {
			t.Fatalf("marshal %s: %v", tc.name, mErr)
		}
		err := runWrite("esc-"+tc.name, string(raw))
		var np *NotPerformedError
		if !errors.As(err, &np) || np.Code != tc.wantCode {
			t.Fatalf("%s err = %v, want NotPerformedError(%s)", tc.name, err, tc.wantCode)
		}
	}
	if len(executed) != 2 {
		t.Fatalf("escape attempts executed handler: count=%d, want 2", len(executed))
	}
}
