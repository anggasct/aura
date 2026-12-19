package artifacts

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type sqliteSessionAccess struct {
	db       *sql.DB
	sessions turnstore.SessionService
}

func (a sqliteSessionAccess) SessionOwner(ctx context.Context, sessionID string) (string, error) {
	sess, err := a.sessions.Get(ctx, sessionID)
	if err != nil {
		return "", err
	}
	return sess.OwnerID, nil
}

func (a sqliteSessionAccess) IsAncestorSession(ctx context.Context, sessionID, candidateAncestorID string) (bool, error) {
	segments, err := turnstore.ResolveLineage(ctx, a.db, sessionID)
	if err != nil {
		return false, err
	}
	for i := range segments {
		if segments[i].SessionID == candidateAncestorID {
			return true, nil
		}
	}
	return false, nil
}

type allowAllArtifactAccessPolicy struct{}

func (allowAllArtifactAccessPolicy) ToolCeiling(string, principal.Class) ([]string, bool) {
	return []string{ArtifactReadToolName, ArtifactGrepToolName}, true
}

func (allowAllArtifactAccessPolicy) StandingGrant(context.Context, string, string, string, string) (bool, error) {
	return false, nil
}

func TestArtifactSessionLineageAndPrincipalConfinement(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), principal.Schema(), storage.Schema())
	sessions := turnstore.NewSessionService(db)
	events := turnstore.NewEventStore(db)
	now := time.Now().UTC()

	for _, sess := range []*turn.Session{
		{ID: "sess-owner-parent", OwnerID: principal.OwnerID, AgentID: "main", Origin: "terminal", CreatedAt: now, UpdatedAt: now},
		{ID: "sess-owner-unrelated", OwnerID: principal.OwnerID, AgentID: "main", Origin: "terminal", CreatedAt: now, UpdatedAt: now},
		{ID: "sess-other-user", OwnerID: "user-bob", AgentID: "main", Origin: "telegram", CreatedAt: now, UpdatedAt: now},
	} {
		if err := sessions.Create(t.Context(), sess); err != nil {
			t.Fatalf("create session %s: %v", sess.ID, err)
		}
	}

	if err := events.Append(t.Context(), &turn.Event{
		ID:            "ev-1",
		SessionID:     "sess-owner-parent",
		Sequence:      1,
		TurnID:        "turn-1",
		InvocationID:  "inv-1",
		Author:        "user",
		Kind:          "message.v1",
		SchemaVersion: 1,
		Payload:       json.RawMessage(`{"text":"hello"}`),
		CreatedAt:     now,
	}); err != nil {
		t.Fatalf("append event: %v", err)
	}

	forkRes, err := turnstore.ForkSession(t.Context(), db, &turnstore.ForkRequest{
		SourceSessionID: "sess-owner-parent",
		SourceSequence:  1,
		CallerOwnerID:   principal.OwnerID,
		Now:             now,
	})
	if err != nil {
		t.Fatalf("ForkSession: %v", err)
	}

	store := storage.NewArtifactStore(db, filepath.Join(t.TempDir(), "artifacts"), 10<<20)
	parentArt, err := store.Put(t.Context(), strings.NewReader("parent secret line\n"), &storage.ArtifactMetadata{
		ID:        "art-parent",
		SessionID: "sess-owner-parent",
		Filename:  "parent.log",
		MediaType: "text/plain",
		Metadata:  json.RawMessage(`{"tool_name":"exec","untrusted":false}`),
	})
	if err != nil {
		t.Fatalf("Put parentArt: %v", err)
	}

	otherArt, err := store.Put(t.Context(), strings.NewReader("bob private line\n"), &storage.ArtifactMetadata{
		ID:        "art-bob",
		SessionID: "sess-other-user",
		Filename:  "bob.log",
		MediaType: "text/plain",
		Metadata:  json.RawMessage(`{"tool_name":"exec","untrusted":false}`),
	})
	if err != nil {
		t.Fatalf("Put otherArt: %v", err)
	}

	mod, err := New(&Deps{
		Artifacts: store,
		Access:    sqliteSessionAccess{db: db, sessions: sessions},
	})
	if err != nil {
		t.Fatalf("artifacts.New: %v", err)
	}
	broker, err := toolbroker.New(&toolbroker.Options{
		Artifacts: store,
		Access:    allowAllArtifactAccessPolicy{},
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	if err := broker.RegisterProvider(mod); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	call := func(sessionID, principalID string, class principal.Class, toolName, args string) (toolbroker.ToolResult, error) {
		return broker.Execute(t.Context(), &toolbroker.ToolRequest{
			RequestID:      "req-" + sessionID + "-" + toolName,
			IdempotencyKey: "idemp-" + sessionID + "-" + toolName,
			SessionID:      sessionID,
			TurnID:         "turn-check",
			AgentID:        "main",
			PrincipalID:    principalID,
			PrincipalClass: class,
			Trust:          approval.TrustOwnerInput,
			ToolName:       toolName,
			ToolVersion:    "v1",
			Arguments:      json.RawMessage(args),
		})
	}

	for _, toolName := range []string{ArtifactReadToolName, ArtifactGrepToolName} {
		args := fmt.Sprintf(`{"artifact_id":%q}`, parentArt.ID)
		if toolName == ArtifactGrepToolName {
			args = fmt.Sprintf(`{"artifact_id":%q,"pattern":"parent"}`, parentArt.ID)
		}

		res, err := call(forkRes.ChildSessionID, principal.OwnerID, principal.ClassOwner, toolName, args)
		if err != nil {
			t.Fatalf("%s from forked child session failed: %v", toolName, err)
		}
		if !strings.Contains(string(res.Output), "parent secret line") {
			t.Fatalf("%s from forked child missing content: %s", toolName, res.Output)
		}

		_, err = call("sess-owner-unrelated", principal.OwnerID, principal.ClassOwner, toolName, args)
		if !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("%s from unrelated session err = %v, want ResultPolicyDenied", toolName, err)
		}

		_, err = call("sess-other-user", "user-bob", principal.ClassTrusted, toolName, args)
		if !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("%s from other principal err = %v, want ResultPolicyDenied", toolName, err)
		}

		otherArgs := fmt.Sprintf(`{"artifact_id":%q}`, otherArt.ID)
		if toolName == ArtifactGrepToolName {
			otherArgs = fmt.Sprintf(`{"artifact_id":%q,"pattern":"bob"}`, otherArt.ID)
		}
		_, err = call("sess-owner-parent", principal.OwnerID, principal.ClassOwner, toolName, otherArgs)
		if !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("%s cross-principal err = %v, want ResultPolicyDenied", toolName, err)
		}

		_, err = call("sess-owner-parent", "user-bob", principal.ClassTrusted, toolName, args)
		if !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("%s wrong principal on owner session err = %v, want ResultPolicyDenied", toolName, err)
		}
	}
}

func TestArtifactTaintPropagationFailClosed(t *testing.T) {
	_, store, broker := newTestArtifactEnv(t)

	cases := []struct {
		name                 string
		id                   string
		metadata             json.RawMessage
		wantUntrusted        bool
		wantWorkspaceTainted bool
	}{
		{
			name:                 "explicit untrusted true",
			id:                   "art-untrusted",
			metadata:             json.RawMessage(`{"tool_name":"web_fetch","untrusted":true,"workspace_tainted":false}`),
			wantUntrusted:        true,
			wantWorkspaceTainted: false,
		},
		{
			name:                 "legacy missing untrusted field fails closed",
			id:                   "art-legacy",
			metadata:             json.RawMessage(`{}`),
			wantUntrusted:        true,
			wantWorkspaceTainted: false,
		},
		{
			name:                 "workspace tainted propagates both flags",
			id:                   "art-workspace-tainted",
			metadata:             json.RawMessage(`{"tool_name":"read_file","untrusted":false,"workspace_tainted":true}`),
			wantUntrusted:        true,
			wantWorkspaceTainted: true,
		},
		{
			name:                 "explicit trusted clean artifact",
			id:                   "art-trusted",
			metadata:             json.RawMessage(`{"tool_name":"read_file","untrusted":false,"workspace_tainted":false}`),
			wantUntrusted:        false,
			wantWorkspaceTainted: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ref, err := store.Put(t.Context(), strings.NewReader("sample payload line\n"), &storage.ArtifactMetadata{
				ID:        tc.id,
				SessionID: "sess-1",
				Filename:  tc.id + ".txt",
				MediaType: "text/plain",
				Metadata:  tc.metadata,
			})
			if err != nil {
				t.Fatalf("Put: %v", err)
			}

			readRes, err := execArtifactTool(t, broker, ArtifactReadToolName, fmt.Sprintf(`{"artifact_id":%q}`, ref.ID))
			if err != nil {
				t.Fatalf("artifact_read: %v", err)
			}
			if readRes.Untrusted != tc.wantUntrusted || readRes.WorkspaceTainted != tc.wantWorkspaceTainted {
				t.Fatalf("artifact_read taint = (%v, %v), want (%v, %v)",
					readRes.Untrusted, readRes.WorkspaceTainted, tc.wantUntrusted, tc.wantWorkspaceTainted)
			}

			grepRes, err := execArtifactTool(t, broker, ArtifactGrepToolName, fmt.Sprintf(`{"artifact_id":%q,"pattern":"sample"}`, ref.ID))
			if err != nil {
				t.Fatalf("artifact_grep: %v", err)
			}
			if grepRes.Untrusted != tc.wantUntrusted || grepRes.WorkspaceTainted != tc.wantWorkspaceTainted {
				t.Fatalf("artifact_grep taint = (%v, %v), want (%v, %v)",
					grepRes.Untrusted, grepRes.WorkspaceTainted, tc.wantUntrusted, tc.wantWorkspaceTainted)
			}
		})
	}
}
