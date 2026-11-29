package handoff_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/handoff"
	"github.com/anggasct/aura/internal/platform/command"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

type handoffOpsRig struct {
	*operationtest.Rig
	store     *handoff.SQLiteStore
	delivered []string
	appended  []string
	actions   []string
	deliverFn func(ctx context.Context, h *handoff.Handoff, text string) error
}

func newHandoffOpsRig(t *testing.T) *handoffOpsRig {
	t.Helper()
	db := operationtest.OpenDatabase(t, handoff.Schema())
	store, err := handoff.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	holder := &handoffOpsRig{store: store}
	fixed := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	ops, err := handoff.NewOperations(&handoff.OperationDeps{
		Store: store,
		Deliver: func(ctx context.Context, h *handoff.Handoff, text string) error {
			if holder.deliverFn != nil {
				return holder.deliverFn(ctx, h, text)
			}
			holder.delivered = append(holder.delivered, h.SessionID+":"+text)
			return nil
		},
		PersonaAuthor: func(string) string { return "Aura" },
		ClosedMessage: func(string) string { return "handoff closed" },
		AppendReply: func(_ context.Context, h *handoff.Handoff, author, text string, _ time.Time) error {
			holder.appended = append(holder.appended, author+":"+h.SessionID+":"+text)
			return nil
		},
		RecordAction: func(_ context.Context, action string, h *handoff.Handoff, _ string, _ time.Time) error {
			holder.actions = append(holder.actions, action+":"+h.SessionID)
			return nil
		},
		Logger: slog.New(slog.DiscardHandler),
		Now:    func() time.Time { return fixed },
	})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	holder.Rig = operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{handoff.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})
	return holder
}

func (r *handoffOpsRig) seedOpen(t *testing.T, sessionID, reason string) {
	t.Helper()
	if _, err := r.DB.ExecContext(t.Context(), `INSERT OR IGNORE INTO session (id, owner_id, metadata_json, created_at, updated_at) VALUES (?, ?, '{}', '2026-11-29T12:00:00Z', '2026-11-29T12:00:00Z')`, sessionID, operationtest.OwnerID); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if err := r.store.Open(t.Context(), &handoff.Handoff{
		SessionID:      sessionID,
		Reason:         reason,
		PrincipalID:    "discord:9",
		AgentID:        "main",
		Account:        "office",
		Channel:        handoff.ChannelDiscord,
		ReplyChannelID: "4400",
		OpenedAt:       time.Date(2026, 11, 29, 11, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("Open: %v", err)
	}
}

func TestHandoffOperations(t *testing.T) {
	t.Run("exposure and untrusted flags", func(t *testing.T) {
		rig := newHandoffOpsRig(t)
		listDesc, ok := rig.Registry.Descriptor("handoff.list")
		if !ok || !listDesc.UntrustedOutput || listDesc.Exposure != operation.ExposureAgent {
			t.Fatalf("handoff.list descriptor = %+v", listDesc)
		}
		for _, id := range []string{"handoff.release", "handoff.reply"} {
			desc, ok := rig.Registry.Descriptor(id)
			if !ok || desc.Exposure != operation.ExposureOwner || desc.GeneratesTool() {
				t.Errorf("%s descriptor = %+v, want owner-only without model tool", id, desc)
			}
		}
		tools := rig.Registry.Tools()
		if len(tools) != 1 || tools[0].Definition.Name != "aura_handoff_list" || !tools[0].Definition.UntrustedOutput {
			t.Fatalf("handoff tools = %+v, want only untrusted aura_handoff_list", tools)
		}
	})

	t.Run("list parity across CLI, chat, and agent", func(t *testing.T) {
		rig := newHandoffOpsRig(t)
		rig.seedOpen(t, "sess-h1", "refund requested")

		cliRes, err := rig.Registry.Invoke(t.Context(), "handoff.list", &operation.Call{
			Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner},
			Input:  json.RawMessage(`{}`),
		})
		if err != nil {
			t.Fatalf("CLI list: %v", err)
		}
		chatRes, err := rig.Registry.Invoke(t.Context(), "handoff.list", &operation.Call{
			Caller: operation.Caller{Surface: operation.SurfaceChat, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner, Direct: true},
			Input:  json.RawMessage(`{}`),
		})
		if err != nil {
			t.Fatalf("chat list: %v", err)
		}
		agentRes := rig.Execute(t.Context(), operationtest.RequestFor("aura_handoff_list", json.RawMessage(`{}`), "hl-1"))
		if agentRes.Class != toolbroker.ResultOK {
			t.Fatalf("agent list: %+v", agentRes)
		}
		if string(cliRes.Data) != string(chatRes.Data) || string(cliRes.Data) != agentRes.Output {
			t.Fatalf("list parity mismatch:\ncli=%s\nchat=%s\nagent=%s", cliRes.Data, chatRes.Data, agentRes.Output)
		}
		if !strings.Contains(string(cliRes.Data), "refund requested") {
			t.Errorf("list output lacks reason: %s", cliRes.Data)
		}
	})

	t.Run("reply and release parity across CLI and chat", func(t *testing.T) {
		for _, surface := range []operation.Surface{operation.SurfaceCLI, operation.SurfaceChat} {
			t.Run(string(surface), func(t *testing.T) {
				rig := newHandoffOpsRig(t)
				rig.seedOpen(t, "sess-h2", "billing help")
				caller := operation.Caller{Surface: surface, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner, Direct: true}

				replyRes, err := rig.Registry.Invoke(t.Context(), "handoff.reply", &operation.Call{
					Caller: caller,
					Input:  json.RawMessage(`{"session":"sess-h2","text":"Your refund is approved."}`),
				})
				if err != nil {
					t.Fatalf("reply: %v", err)
				}
				if string(replyRes.Data) != `{"replied":"sess-h2"}` {
					t.Errorf("reply data = %s", replyRes.Data)
				}
				if len(rig.delivered) != 1 || rig.delivered[0] != "sess-h2:Your refund is approved." {
					t.Errorf("delivered = %v", rig.delivered)
				}
				if len(rig.appended) != 1 || rig.appended[0] != "Aura:sess-h2:Your refund is approved." {
					t.Errorf("appended = %v", rig.appended)
				}

				releaseRes, err := rig.Registry.Invoke(t.Context(), "handoff.release", &operation.Call{
					Caller: caller,
					Input:  json.RawMessage(`{"session":"sess-h2"}`),
				})
				if err != nil {
					t.Fatalf("release: %v", err)
				}
				if string(releaseRes.Data) != `{"released":"sess-h2"}` {
					t.Errorf("release data = %s", releaseRes.Data)
				}
				if len(rig.delivered) != 2 || rig.delivered[1] != "sess-h2:handoff closed" {
					t.Errorf("release notice = %v", rig.delivered)
				}
				if len(rig.actions) != 2 || rig.actions[0] != "handoff_reply:sess-h2" || rig.actions[1] != "handoff_release:sess-h2" {
					t.Errorf("actions = %v", rig.actions)
				}

				_, err = rig.Registry.Invoke(t.Context(), "handoff.release", &operation.Call{
					Caller: caller,
					Input:  json.RawMessage(`{"session":"sess-h2"}`),
				})
				if err == nil || strings.Count(err.Error(), string(handoff.ErrorCodeNotOpen)) != 1 {
					t.Fatalf("second release err = %v, want single %s", err, handoff.ErrorCodeNotOpen)
				}
			})
		}
	})

	t.Run("reply rejects blank text and failed delivery does not append", func(t *testing.T) {
		rig := newHandoffOpsRig(t)
		rig.seedOpen(t, "sess-h3", "help")
		caller := operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner}

		if _, err := rig.Registry.Invoke(t.Context(), "handoff.reply", &operation.Call{
			Caller: caller,
			Input:  json.RawMessage(`{"session":"sess-h3","text":"   "}`),
		}); err == nil || !strings.Contains(err.Error(), string(operation.ErrorCodeInputInvalid)) {
			t.Fatalf("blank text err = %v, want %s", err, operation.ErrorCodeInputInvalid)
		}

		rig.deliverFn = func(context.Context, *handoff.Handoff, string) error { return errors.New("channel down") }
		if _, err := rig.Registry.Invoke(t.Context(), "handoff.reply", &operation.Call{
			Caller: caller,
			Input:  json.RawMessage(`{"session":"sess-h3","text":"hello"}`),
		}); err == nil {
			t.Fatal("failed delivery succeeded")
		}
		if len(rig.appended) != 0 || len(rig.actions) != 0 {
			t.Errorf("failed delivery recorded state: appended=%v actions=%v", rig.appended, rig.actions)
		}
	})
}

func TestHandoffOperationsWriteOnlyInsideCommit(t *testing.T) {
	rig := newHandoffOpsRig(t)
	rig.seedOpen(t, "sess-commit", "support")

	operationtest.RequireWritesOnlyInCommit(t, &operationtest.WriteProbe{
		Registry: rig.Registry,
		DB:       rig.DB,
		ID:       "handoff.release",
		Input:    json.RawMessage(`{"session":"sess-commit"}`),
		Outside: func() string {
			return fmt.Sprintf("delivered=%v actions=%v", rig.delivered, rig.actions)
		},
	})
}

func TestHandoffReplyPreSendRefusalsAndAmbiguousDeliveryFate(t *testing.T) {
	runReply := func(t *testing.T, rig *handoffOpsRig, key, session, text string) command.OperationReply {
		t.Helper()
		chat, err := operation.NewChat(&operation.ChatDeps{Registry: rig.Registry})
		if err != nil {
			t.Fatalf("NewChat: %v", err)
		}
		input, err := json.Marshal(map[string]string{"session": session, "text": text})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		return chat.Run(t.Context(), &command.OperationRun{
			Caller:         &command.Caller{PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner, Direct: true},
			Plan:           &command.OperationPlan{Operation: "handoff.reply", Input: input},
			IdempotencyKey: key,
		})
	}

	t.Run("not open handoff is definitively not performed", func(t *testing.T) {
		rig := newHandoffOpsRig(t)
		reply := runReply(t, rig, "reply-not-open", "sess-missing", "hello")
		if reply.Fate != command.FateNotPerformed {
			t.Errorf("fate = %q, want not_performed (lines=%q)", reply.Fate, reply.Lines)
		}
	})

	t.Run("blank reply text is definitively not performed with detail", func(t *testing.T) {
		rig := newHandoffOpsRig(t)
		rig.seedOpen(t, "sess-blank", "help")
		reply := runReply(t, rig, "reply-blank", "sess-blank", "   ")
		if reply.Fate != command.FateNotPerformed {
			t.Errorf("fate = %q, want not_performed", reply.Fate)
		}
		if len(reply.Lines) == 0 || !strings.Contains(reply.Lines[0], "reply text must not be empty") {
			t.Errorf("lines = %q, want safe detail", reply.Lines)
		}
	})

	t.Run("deliver unavailable is definitively not performed", func(t *testing.T) {
		rig := newHandoffOpsRig(t)
		rig.seedOpen(t, "sess-unavail", "help")
		rig.deliverFn = func(context.Context, *handoff.Handoff, string) error {
			return fault.New(handoff.ErrorCodeUnavailable, "discord bot offline")
		}
		reply := runReply(t, rig, "reply-unavail", "sess-unavail", "hello")
		if reply.Fate != command.FateNotPerformed {
			t.Errorf("fate = %q, want not_performed (lines=%q)", reply.Fate, reply.Lines)
		}
	})

	t.Run("ambiguous transport error stays ambiguous", func(t *testing.T) {
		rig := newHandoffOpsRig(t)
		rig.seedOpen(t, "sess-ambig", "help")
		rig.deliverFn = func(context.Context, *handoff.Handoff, string) error {
			return errors.New("connection reset after write")
		}
		reply := runReply(t, rig, "reply-ambig", "sess-ambig", "hello")
		if reply.Fate != command.FateAmbiguous {
			t.Errorf("fate = %q, want ambiguous (lines=%q)", reply.Fate, reply.Lines)
		}
	})
}
