package app

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/channels/kit/chatcommand"
	"github.com/anggasct/aura/internal/platform/command"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestAdministrationOperationsParity(t *testing.T) {
	t.Parallel()
	chatRig := newChatRigE2E(t)
	cliCaller := operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: principal.OwnerID, Class: principal.ClassOwner}
	ownerDM := chatSender{channel: principal.ChannelTelegram, class: principal.ClassOwner, direct: true}

	t.Run("agent-exposed read operations match across CLI, chat, and tool", func(t *testing.T) {
		cases := []struct {
			opID    string
			tool    string
			input   string
			chatCmd string
			want    string
		}{
			{opID: "agents.list", tool: "aura_agents_list", input: `{}`, chatCmd: "/agents list", want: "engineer"},
			{opID: "agents.show", tool: "aura_agents_show", input: `{"id":"engineer"}`, chatCmd: "/agents show engineer", want: "engineer"},
			{opID: "bindings.explain", tool: "aura_bindings_explain", input: `{"channel":"discord","account":"office"}`, chatCmd: "/bindings explain --channel discord --account office", want: "main"},
			{opID: "models.routes", tool: "aura_models_routes", input: `{}`, chatCmd: "/models routes", want: "primary"},
			{opID: "models.circuits", tool: "aura_models_circuits", input: `{}`, chatCmd: "/models circuits", want: "primary"},
			{opID: "usage.status", tool: "aura_usage_status", input: `{}`, chatCmd: "/usage status", want: "active_reservations"},
			{opID: "usage.entries", tool: "aura_usage_entries", input: `{}`, chatCmd: "/usage entries", want: "RECORDED_AT"},
			{opID: "usage.prices", tool: "aura_usage_prices", input: `{}`, chatCmd: "/usage prices", want: "MODEL"},
			{opID: "sync.status", tool: "aura_sync_status", input: `{}`, chatCmd: "/sync status", want: "state:"},
			{opID: "sync.doctor", tool: "aura_sync_doctor", input: `{}`, chatCmd: "/sync doctor", want: "gate:"},
			{opID: "interpreter.list", tool: "aura_interpreter_list", input: `{}`, chatCmd: "/interpreter list", want: "python"},
			{opID: "persona.list", tool: "aura_persona_list", input: `{}`, chatCmd: "/persona list", want: "Aura"},
			{opID: "persona.eval-results", tool: "aura_persona_eval_results", input: `{"id":"main"}`, chatCmd: "/persona eval-results main", want: "CREATED"},
			{opID: "owner.whoami", tool: "aura_owner_whoami", input: `{}`, chatCmd: "/owner whoami", want: principal.OwnerID},
		}
		for _, tc := range cases {
			t.Run(tc.opID, func(t *testing.T) {
				cliRes, err := chatRig.Registry.Invoke(t.Context(), tc.opID, &operation.Call{
					Caller: cliCaller,
					Input:  json.RawMessage(tc.input),
				})
				if err != nil {
					t.Fatalf("CLI %s: %v", tc.opID, err)
				}
				toolRes := chatRig.Execute(t.Context(), chatRig.request(tc.tool, json.RawMessage(tc.input)))
				if toolRes.Class != toolbroker.ResultOK {
					t.Fatalf("tool %s = %s (%v)", tc.tool, toolRes.Class, toolRes.Err)
				}
				if string(cliRes.Data) != toolRes.Output {
					t.Errorf("%s CLI vs tool mismatch:\ncli:  %s\ntool: %s", tc.opID, cliRes.Data, toolRes.Output)
				}
				lines := chatRig.say(t, ownerDM, tc.chatCmd)
				joined := strings.Join(lines, "\n")
				if !strings.Contains(joined, tc.want) {
					t.Errorf("chat %q = %q, want %q", tc.chatCmd, joined, tc.want)
				}
			})
		}
	})

	t.Run("sync reconcile stub is absent", func(t *testing.T) {
		if _, ok := chatRig.Registry.Descriptor("sync.reconcile"); ok {
			t.Fatal("sync.reconcile must not exist in registry")
		}
	})

	t.Run("owner-only groups are not offered as model tools", func(t *testing.T) {
		for _, opID := range []string{
			"apikey.create", "apikey.list", "apikey.revoke",
			"devices.status", "devices.list", "devices.pair", "devices.revoke", "devices.rename", "devices.grant",
			"grants.list", "grants.revoke",
			"owner.rekey",
			"pairing.list", "pairing.approve", "pairing.revoke", "pairing.clear-pending",
			"principal.list", "principal.show", "principal.forget",
			"interpreter.install", "interpreter.remove",
		} {
			desc, ok := chatRig.Registry.Descriptor(opID)
			if !ok {
				t.Fatalf("descriptor %s missing", opID)
			}
			if desc.GeneratesTool() {
				t.Errorf("%s must not generate a model tool", opID)
			}
		}
	})

	t.Run("host-only operations refuse in chat with CLI hint", func(t *testing.T) {
		for _, text := range []string{
			"/apikey create --persona main --class trusted --label x",
			"/owner rekey",
			"/interpreter install python --archive /tmp/a.tar.gz",
			"/interpreter remove python",
		} {
			lines := chatRig.say(t, ownerDM, text)
			joined := strings.Join(lines, "\n")
			if !strings.Contains(joined, "operation_not_exposed") && !strings.Contains(joined, "aura ") {
				t.Errorf("chat %q = %q, want operation_not_exposed with aura CLI hint", text, joined)
			}
		}
	})
}

func TestAdministrationChatCommandsOnlyInDirectChatsForTheOwner(t *testing.T) {
	t.Parallel()
	chatRig := newChatRigE2E(t)
	ownerCommands := []string{
		"/apikey list",
		"/devices status",
		"/devices list",
		"/grants list",
		"/pairing list",
		"/principal list",
		"/agents list",
		"/models routes",
		"/usage status",
		"/sync status",
		"/persona list",
		"/owner whoami",
	}

	for _, channel := range []string{principal.ChannelTelegram, principal.ChannelDiscord} {
		ownerDM := chatSender{channel: channel, class: principal.ClassOwner, direct: true}
		ownerGroup := chatSender{channel: channel, class: principal.ClassOwner, direct: false}
		trustedDM := chatSender{channel: channel, class: principal.ClassTrusted, direct: true}
		publicDM := chatSender{channel: channel, class: principal.ClassPublic, direct: true}

		for _, text := range ownerCommands {
			lines := chatRig.say(t, ownerDM, text)
			joined := strings.Join(lines, "\n")
			if len(lines) == 0 || strings.Contains(joined, "command_denied") || strings.Contains(joined, "command_scope") || strings.Contains(joined, "operation_failed") {
				t.Errorf("%s owner DM %q = %v, want success", channel, text, lines)
			}
			nonDirect := chatRig.say(t, ownerGroup, text)
			if !strings.Contains(strings.Join(nonDirect, "\n"), "direct chat") {
				t.Errorf("%s non-direct %q = %v, want direct-chat scope refusal", channel, text, nonDirect)
			}
			for _, sender := range []chatSender{trustedDM, publicDM} {
				denied := chatRig.say(t, sender, text)
				if !strings.Contains(strings.Join(denied, "\n"), "owner") && !strings.Contains(strings.Join(denied, "\n"), "not allowed") && !strings.Contains(strings.Join(denied, "\n"), "denied") {
					t.Errorf("%s %s %q = %v, want owner denial", channel, sender.class, text, denied)
				}
			}
		}
	}
}

func TestAdministrationChatCommandsAreAnsweredOnceWhenAMessageIsRedelivered(t *testing.T) {
	t.Parallel()
	chatRig := newChatRigE2E(t)
	pairings, err := principal.NewPairingStore(chatRig.DB, turnstore.NewTurnStore(chatRig.DB))
	if err != nil {
		t.Fatalf("NewPairingStore: %v", err)
	}
	if _, err := pairings.Issue(t.Context(), &principal.PairingIssue{
		PrincipalID:   "discord:555",
		Account:       "office",
		CodeSHA256:    principal.PairingCodeDigest("REDELIV1"),
		Now:           operationtest.Epoch,
		TTL:           time.Hour,
		MaxPerAccount: 10,
	}); err != nil {
		t.Fatalf("pairings.Issue: %v", err)
	}

	inv, ok := command.Parse("/pairing clear-pending")
	if !ok {
		t.Fatal("Parse failed")
	}
	caller := &command.Caller{
		Channel: principal.ChannelTelegram, PrincipalID: "telegram:owner", Class: principal.ClassOwner,
		ConversationKey: "conv", SessionID: operationtest.SessionID, AgentID: "main", Direct: true,
	}
	key := principal.ChannelTelegram + ":redelivery-admin-1"
	first, err := chatcommand.Execute(t.Context(), &chatcommand.Run{
		Effects: chatRig.Executor, Dispatcher: chatRig.dispatcher, Logger: slog.New(slog.DiscardHandler),
		Caller: caller, Invocation: &inv, IdempotencyKey: key, EffectSession: operationtest.SessionID,
	})
	if err != nil || first.Receipt == nil {
		t.Fatalf("first Execute = %+v, %v", first, err)
	}
	second, err := chatcommand.Execute(t.Context(), &chatcommand.Run{
		Effects: chatRig.Executor, Dispatcher: chatRig.dispatcher, Logger: slog.New(slog.DiscardHandler),
		Caller: caller, Invocation: &inv, IdempotencyKey: key, EffectSession: operationtest.SessionID,
	})
	if err != nil || second.IntentID != first.IntentID {
		t.Fatalf("second Execute = %+v, %v; want same intent %q", second, err, first.IntentID)
	}
	if got := strings.Join(first.Receipt.Lines, "\n"); !strings.Contains(got, "cleared: 1") {
		t.Fatalf("first receipt = %q, want cleared: 1", got)
	}
	if got := chatRig.handlers.handled("pairing.clear-pending"); got != 1 {
		t.Fatalf("pairing.clear-pending handled %d times, want 1", got)
	}
}

func TestAdministrationTransactionalOperationsWriteOnlyInsideCommit(t *testing.T) {
	t.Parallel()
	t.Run("grants.revoke", func(t *testing.T) {
		rig := newRegistryRig(t, nil)
		grants := principal.NewStandingGrantStore(rig.DB)
		grant, err := grants.Grant(t.Context(), &principal.StandingGrant{
			PrincipalID: "discord:111",
			AgentID:     "main",
			ToolName:    "read_file",
			GrantedBy:   principal.OwnerID,
			GrantedAt:   operationtest.Epoch,
			ExpiresAt:   operationtest.Epoch.Add(time.Hour),
		})
		if err != nil {
			t.Fatalf("grants.Grant: %v", err)
		}
		operationtest.RequireWritesOnlyInCommit(t, &operationtest.WriteProbe{
			Registry: rig.Registry,
			DB:       rig.DB,
			ID:       "grants.revoke",
			Input:    json.RawMessage(`{"id":"` + grant.ID + `"}`),
		})
	})

	t.Run("pairing.approve", func(t *testing.T) {
		rig := newRegistryRig(t, nil)
		pairings, err := principal.NewPairingStore(rig.DB, turnstore.NewTurnStore(rig.DB))
		if err != nil {
			t.Fatalf("NewPairingStore: %v", err)
		}
		if _, err := pairings.Issue(t.Context(), &principal.PairingIssue{
			PrincipalID:   "discord:888",
			Account:       "office",
			CodeSHA256:    principal.PairingCodeDigest("PROBE888"),
			Now:           operationtest.Epoch,
			TTL:           time.Hour,
			MaxPerAccount: 10,
		}); err != nil {
			t.Fatalf("pairings.Issue: %v", err)
		}
		operationtest.RequireWritesOnlyInCommit(t, &operationtest.WriteProbe{
			Registry: rig.Registry,
			DB:       rig.DB,
			ID:       "pairing.approve",
			Input:    json.RawMessage(`{"channel":"discord","code":"PROBE888"}`),
		})
	})

	t.Run("pairing.revoke", func(t *testing.T) {
		rig := newRegistryRig(t, nil)
		pairings, err := principal.NewPairingStore(rig.DB, turnstore.NewTurnStore(rig.DB))
		if err != nil {
			t.Fatalf("NewPairingStore: %v", err)
		}
		if _, err := pairings.Issue(t.Context(), &principal.PairingIssue{
			PrincipalID:   "discord:889",
			Account:       "office",
			CodeSHA256:    principal.PairingCodeDigest("PROBE889"),
			Now:           operationtest.Epoch,
			TTL:           time.Hour,
			MaxPerAccount: 10,
		}); err != nil {
			t.Fatalf("pairings.Issue: %v", err)
		}
		if _, ok, err := pairings.Approve(t.Context(), principal.ChannelDiscord, principal.PairingCodeDigest("PROBE889"), principal.OwnerID, operationtest.Epoch); err != nil || !ok {
			t.Fatalf("pairings.Approve = %v, %v", ok, err)
		}
		operationtest.RequireWritesOnlyInCommit(t, &operationtest.WriteProbe{
			Registry: rig.Registry,
			DB:       rig.DB,
			ID:       "pairing.revoke",
			Input:    json.RawMessage(`{"channel":"discord","principal":"889"}`),
		})
	})

	t.Run("models.circuit-reset", func(t *testing.T) {
		rig := newRegistryRig(t, nil)
		operationtest.RequireWritesOnlyInCommit(t, &operationtest.WriteProbe{
			Registry: rig.Registry,
			DB:       rig.DB,
			ID:       "models.circuit-reset",
			Input:    json.RawMessage(`{"definition_id":"primary"}`),
		})
	})

	t.Run("usage.reconcile", func(t *testing.T) {
		rig := newRegistryRig(t, nil)
		operationtest.RequireWritesOnlyInCommit(t, &operationtest.WriteProbe{
			Registry: rig.Registry,
			DB:       rig.DB,
			ID:       "usage.reconcile",
			Input:    json.RawMessage(`{}`),
		})
	})
}

func TestOutputTableReadOperationsReturnJSONObjectWithRows(t *testing.T) {
	t.Parallel()
	rig := newRegistryRig(t, nil)
	caller := operation.Caller{
		Surface:     operation.SurfaceCLI,
		PrincipalID: principal.OwnerID,
		Class:       principal.ClassOwner,
	}
	checked := 0
	for _, desc := range rig.Registry.Descriptors() {
		if desc.Output.Kind != operation.OutputTable || desc.Risk != operation.RiskRead {
			continue
		}
		hasRequired := false
		for _, p := range desc.Params {
			if p.Required {
				hasRequired = true
				break
			}
		}
		if hasRequired {
			continue
		}
		t.Run(desc.ID, func(t *testing.T) {
			res, err := rig.Registry.Invoke(t.Context(), desc.ID, &operation.Call{
				Caller: caller,
				Input:  json.RawMessage(`{}`),
			})
			if err != nil {
				if strings.Contains(err.Error(), "not a JSON object") {
					t.Fatalf("Invoke(%s) returned non-object result: %v", desc.ID, err)
				}
				return
			}
			var env map[string]json.RawMessage
			if uErr := json.Unmarshal(res.Data, &env); uErr != nil {
				t.Fatalf("Invoke(%s) data is not a JSON object (%s): %v", desc.ID, string(res.Data), uErr)
			}
			rawRows, ok := env["rows"]
			if !ok {
				return
			}
			trimmed := bytes.TrimSpace(rawRows)
			if len(trimmed) == 0 || trimmed[0] != '[' {
				t.Fatalf("Invoke(%s) rows field is not a JSON array: %s", desc.ID, string(res.Data))
			}
		})
		checked++
	}
	if checked == 0 {
		t.Fatal("expected at least one zero-arg OutputTable read operation in registry")
	}
}
