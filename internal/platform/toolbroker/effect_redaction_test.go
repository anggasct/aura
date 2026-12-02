package toolbroker

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestBrokerStoresRedactedMetadataWithoutRawArguments(t *testing.T) {
	cases := []struct {
		name           string
		toolName       string
		arguments      string
		changedArgs    string
		capabilities   []string
		secretNeedle   string
		operation      bool
		effectMetadata func(sessionID, idempotencyKey string, arguments json.RawMessage) (map[string]string, error)
		wantMetaKey    string
		wantMetaValue  string
		wantProvider   string
	}{
		{
			name:         "exec builtin",
			toolName:     "exec",
			arguments:    `{"command":["sh","-c","echo secret-exec-payload"]}`,
			changedArgs:  `{"command":["sh","-c","echo different-exec-payload"]}`,
			capabilities: []string{"exec-linux"},
			secretNeedle: "secret-exec-payload",
			wantProvider: effectProvider,
		},
		{
			name:         "write_file builtin",
			toolName:     "write_file",
			arguments:    `{"path":"notes.txt","content":"top-secret-file-body"}`,
			changedArgs:  `{"path":"notes.txt","content":"other-file-body"}`,
			capabilities: []string{"workspace-write"},
			secretNeedle: "top-secret-file-body",
			wantProvider: effectProvider,
		},
		{
			name:         "code_execute builtin",
			toolName:     "code_execute",
			arguments:    `{"runtime":"python","code":"print('super-secret-code')","stdin":"secret-stdin"}`,
			changedArgs:  `{"runtime":"python","code":"print('other-code')"}`,
			capabilities: []string{"code-interpreter"},
			secretNeedle: "super-secret-code",
			wantProvider: effectProvider,
		},
		{
			name:          "email_send with safe metadata hook",
			toolName:      "email_send",
			arguments:     `{"to":"Alice@Example.com","subject":"Private Subject","body":"Confidential email body"}`,
			changedArgs:   `{"to":"Alice@Example.com","subject":"Private Subject","body":"Changed email body"}`,
			secretNeedle:  "Confidential email body",
			wantMetaKey:   "recipient_email",
			wantMetaValue: "alice@example.com",
			wantProvider:  effectProvider,
			effectMetadata: func(_, idemKey string, _ json.RawMessage) (map[string]string, error) {
				return map[string]string{
					"recipient_email":       "alice@example.com",
					"inner_idempotency_key": "email:tool:" + idemKey + ":0123456789abcdef",
				}, nil
			},
		},
		{
			name:         "operation tool with preview digest",
			toolName:     "aura_schedule_delete",
			arguments:    `{"target":"sensitive-schedule-note"}`,
			changedArgs:  `{"target":"other-schedule-note"}`,
			secretNeedle: "sensitive-schedule-note",
			operation:    true,
			wantProvider: operationProvider,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			executor := newBrokerEffectExecutor(t)
			adapter := func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
				return ToolResult{Output: json.RawMessage(`{"ok":true}`)}, nil
			}
			opts := &Options{
				HostCapabilities: capabilitytest.Host(t),
				Effects:          executor,
				Adapters: map[string]Adapter{
					tc.toolName + "@v1": adapter,
				},
			}
			if tc.operation {
				opts.ApprovalDecider = func(context.Context, *ApprovalPrompt) (bool, error) { return true, nil }
				opts.ApprovalReachable = func(string) bool { return true }
			}
			broker, err := newFixtureBrokerOrErr(t, opts)
			if err != nil {
				t.Fatalf("newFixtureBrokerOrErr: %v", err)
			}
			switch {
			case tc.toolName == "email_send":
				def := tools.Definition{
					Name:           "email_send",
					Version:        tools.Version,
					Effectful:      true,
					Validator:      func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
					EffectMetadata: tc.effectMetadata,
				}
				if err := broker.RegisterProvider(stubOperations{{
					Definition: def,
					Adapter:    adapter,
					Rule:       DefaultRule(&def),
				}}); err != nil {
					t.Fatalf("RegisterProvider email_send: %v", err)
				}
			case tc.operation:
				def := tools.Definition{
					Name:             tc.toolName,
					Version:          tools.Version,
					Operation:        "schedule.delete",
					Risk:             tools.RiskDestructive,
					OptIn:            true,
					OwnerOptIn:       true,
					Effectful:        true,
					StateChanging:    true,
					RequiresApproval: true,
					FreshApproval:    true,
					NoStandingGrant:  true,
					ExactDisplay:     true,
					Display:          []string{"target"},
					Schema:           json.RawMessage(`{"type":"object","properties":{"target":{"type":"string"}},"required":["target"],"additionalProperties":false}`),
					Validator:        func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
				}
				if err := broker.RegisterProvider(stubOperations{{
					Definition: def,
					Adapter:    adapter,
					Rule:       DefaultRule(&def),
					Preview: func(context.Context, *ToolRequest) (Preview, error) {
						return Preview{
							Lines:  []string{"delete schedule"},
							Digest: strings.Repeat("d", 64),
						}, nil
					},
				}}); err != nil {
					t.Fatalf("RegisterProvider operation tool: %v", err)
				}
			}

			request := brokerRequest(tc.toolName, tc.arguments, tc.capabilities...)
			request.EventSequence = 1
			request.Origin = turn.OriginTerminal
			request.PrincipalClass = principal.ClassOwner
			if !tc.operation {
				grant, err := broker.Grant(t.Context(), request, time.Minute)
				if err != nil {
					t.Fatalf("Grant: %v", err)
				}
				request.Approval = &grant
			}
			if _, err := broker.Execute(t.Context(), request); err != nil {
				t.Fatalf("Execute: %v", err)
			}

			intents, err := executor.Journal().ListByState(t.Context(), effect.StateSucceeded, 0)
			if err != nil || len(intents) != 1 {
				t.Fatalf("succeeded intents = %d, err = %v", len(intents), err)
			}
			intent := intents[0]
			if intent.Provider != tc.wantProvider {
				t.Fatalf("intent.Provider = %q, want %q", intent.Provider, tc.wantProvider)
			}
			if !intent.RequestRedacted {
				t.Fatalf("intent.RequestRedacted = false, want true")
			}
			rawStored := string(intent.RequestJSON)
			if strings.Contains(rawStored, tc.secretNeedle) {
				t.Fatalf("stored request_json leaked raw argument %q: %s", tc.secretNeedle, rawStored)
			}
			if containsKey(intent.RequestJSON, "arguments") {
				t.Fatalf("stored request_json must not contain arguments key: %s", rawStored)
			}
			var decoded map[string]string
			if err := json.Unmarshal(intent.RequestJSON, &decoded); err != nil {
				t.Fatalf("unmarshal stored request_json %s: %v", rawStored, err)
			}
			if decoded["tool_name"] != tc.toolName || decoded["tool_version"] != "v1" {
				t.Fatalf("stored metadata = %v", decoded)
			}
			if tc.operation && decoded["preview_digest"] != strings.Repeat("d", 64) {
				t.Fatalf("stored preview_digest = %q, want 64 d's", decoded["preview_digest"])
			}
			if tc.wantMetaKey != "" && decoded[tc.wantMetaKey] != tc.wantMetaValue {
				t.Fatalf("stored metadata[%q] = %q, want %q", tc.wantMetaKey, decoded[tc.wantMetaKey], tc.wantMetaValue)
			}

			conflictReq := brokerRequest(tc.toolName, tc.changedArgs, tc.capabilities...)
			conflictReq.EventSequence = 2
			conflictReq.Origin = turn.OriginTerminal
			conflictReq.PrincipalClass = principal.ClassOwner
			if !tc.operation {
				conflictGrant, err := broker.Grant(t.Context(), conflictReq, time.Minute)
				if err != nil {
					t.Fatalf("Grant conflict: %v", err)
				}
				conflictReq.Approval = &conflictGrant
			}
			if _, err := broker.Execute(t.Context(), conflictReq); !fault.HasCode(err, ResultInvalidArgument) {
				t.Fatalf("conflict Execute err = %v, want %s", err, ResultInvalidArgument)
			}
		})
	}
}

func TestStoredEffectPayloadRejectsReservedAndSensitiveMetadataKeys(t *testing.T) {
	req := &ToolRequest{
		SessionID:      "sess-1",
		IdempotencyKey: "idem-1",
		ToolName:       "email_send",
		ToolVersion:    "v1",
		Arguments:      json.RawMessage(`{"to":"a@b.com"}`),
	}
	rejectedKeys := []string{
		"",
		"tool_name",
		"tool_version",
		"preview_digest",
		"arguments",
		"ARGUMENTS",
		"api_key",
		"password",
		"access_token",
		"client_secret",
		"authorization",
	}
	for _, key := range rejectedKeys {
		t.Run("reject_"+key, func(t *testing.T) {
			def := &tools.Definition{
				Name:    "email_send",
				Version: "v1",
				EffectMetadata: func(_, _ string, _ json.RawMessage) (map[string]string, error) {
					return map[string]string{key: "value"}, nil
				},
			}
			if _, err := storedEffectPayload(req, def); !fault.HasCode(err, ResultInvalidArgument) {
				t.Fatalf("storedEffectPayload(key=%q) err = %v, want %s", key, err, ResultInvalidArgument)
			}
		})
	}
}
