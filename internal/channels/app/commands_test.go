package appchannel_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/command"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

const commandTestSession = "main/app/abcdefghijklmnopqrstuvwxyz"

type invokingEffects struct {
	mu       sync.Mutex
	prepared []string
}

func (e *invokingEffects) Execute(ctx context.Context, req *effect.PrepareRequest, provider effect.Provider) (*effect.Intent, error) {
	e.mu.Lock()
	e.prepared = append(e.prepared, req.IdempotencyKey)
	e.mu.Unlock()
	outcome, err := provider.Invoke(ctx, &effect.Invocation{})
	if err != nil {
		return nil, err
	}
	return &effect.Intent{ID: "intent-" + req.IdempotencyKey, State: effect.StateSucceeded, ProviderReceipt: outcome.Receipt}, nil
}

type fixedSessions struct{}

func (fixedSessions) EventCount(context.Context, string) (int, error) { return 3, nil }

func (fixedSessions) Create(_ context.Context, caller *command.Caller) (command.Session, error) {
	return command.Session{ID: caller.AgentID + "/app/zyxwvutsrqponmlkjihgfedcba", OwnerID: caller.PrincipalID, AgentID: caller.AgentID}, nil
}

func (fixedSessions) Switch(_ context.Context, _ *command.Caller, id string) (command.Session, error) {
	if id == "foreign" {
		return command.Session{}, command.Errorf(command.ErrorCodeNotSwitchable, "owned by another principal")
	}
	return command.Session{ID: id}, nil
}

type namedSkills struct{}

func (namedSkills) Activate(_ context.Context, name string) (command.SkillPin, error) {
	if name != "review" {
		return command.SkillPin{}, errors.New("skill is not active")
	}
	return command.SkillPin{SkillID: "review", Digest: "d"}, nil
}

type commandRig struct {
	*testRig
	ops     *operationtest.Rig
	effects *invokingEffects
}

func newCommandRig(t *testing.T) *commandRig {
	t.Helper()
	ops := operationtest.NewRig(t, nil)
	chat, err := operation.NewChat(&operation.ChatDeps{Registry: ops.Registry, Capabilities: capabilitytest.Host(t)})
	if err != nil {
		t.Fatalf("NewChat: %v", err)
	}
	groups := operation.ChatGroups([]operation.Catalog{operationtest.Catalog()})
	binding := appchannel.CommandBinding()
	for i := range groups {
		binding.Names = append(binding.Names, groups[i].Name)
	}
	registry, err := command.NewRegistry(append(command.Catalog(), groups...), binding)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	dispatcher, err := command.NewDispatcher(registry, &command.Ports{Sessions: fixedSessions{}, Skills: namedSkills{}, Operations: chat}, nil)
	if err != nil {
		t.Fatalf("NewDispatcher: %v", err)
	}
	effects := &invokingEffects{}
	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		opts.Commands = dispatcher
		opts.CommandEffects = effects
		opts.Skills = namedSkills{}
		opts.Operations = chat
	})
	return &commandRig{testRig: rig, ops: ops, effects: effects}
}

func doJSON(t *testing.T, method, url, credential string, body any, headers map[string]string) (statusCode int, respHeader http.Header, respBody []byte) {
	t.Helper()
	var reader io.Reader = http.NoBody
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, url, reader)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+credential)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp.StatusCode, resp.Header, raw
}

func (r *commandRig) send(t *testing.T, credential string, body map[string]any, key string) (statusCode int, payload map[string]any) {
	t.Helper()
	status, _, raw := doJSON(t, http.MethodPost, r.server.URL+"/v1/app/sessions/"+commandTestSession+"/messages", credential, body, map[string]string{"Idempotency-Key": key})
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode %d %s: %v", status, raw, err)
	}
	return status, out
}

func nextFrame(t *testing.T, sub *turn.HubSubscription, frameType string) turn.HubFrame {
	t.Helper()
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case frame := <-sub.Frames():
			if frame.Type == frameType {
				return frame
			}
		case <-timeout.C:
			t.Fatalf("no %s frame", frameType)
		}
	}
}

func TestAppSlashCommandsRunThroughTheCommandEngine(t *testing.T) {
	rig := newCommandRig(t)
	_, credential, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})
	sub := rig.hub.Subscribe(t.Context(), principal.OwnerID, "", 0)
	defer sub.Close()

	status, out := rig.send(t, credential, map[string]any{"text": "/help"}, "help-1")
	if status != http.StatusOK || out["kind"] != "command" || out["command"] != "help" || out["diagnostic"] != false {
		t.Fatalf("/help = %d %v", status, out)
	}
	if lines, _ := out["lines"].([]any); len(lines) < 2 {
		t.Fatalf("/help lines = %v", out["lines"])
	}
	frame := nextFrame(t, sub, "command.result")
	if frame.Stream != turn.HubStreamChat || frame.SessionID != commandTestSession {
		t.Errorf("frame = %+v", frame)
	}

	status, out = rig.send(t, credential, map[string]any{"text": "/new"}, "new-1")
	if status != http.StatusOK || out["switch_session_id"] != "main/app/zyxwvutsrqponmlkjihgfedcba" {
		t.Fatalf("/new = %d %v", status, out)
	}
	status, out = rig.send(t, credential, map[string]any{"text": "/session foreign"}, "session-1")
	if status != http.StatusOK || out["diagnostic"] != true || out["code"] != string(command.ErrorCodeNotSwitchable) || out["switch_session_id"] != nil {
		t.Fatalf("/session foreign = %d %v", status, out)
	}
	status, out = rig.send(t, credential, map[string]any{"text": "/exit"}, "exit-1")
	if status != http.StatusOK || out["code"] != string(command.ErrorCodeUnavailable) {
		t.Fatalf("/exit = %d %v", status, out)
	}
	if len(rig.turns.submitted) != 0 {
		t.Fatalf("commands submitted turns: %d", len(rig.turns.submitted))
	}
}

func TestAppTurnStartingCommandsAndSkillPickerForwardToTheTurn(t *testing.T) {
	rig := newCommandRig(t)
	_, credential, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})

	status, out := rig.send(t, credential, map[string]any{"text": "/fast summarize this"}, "fast-1")
	if status != http.StatusAccepted || out["kind"] != "turn" || out["tier_hint"] != "fast" {
		t.Fatalf("/fast = %d %v", status, out)
	}
	status, out = rig.send(t, credential, map[string]any{"text": "/skill review check the diff", "tier_hint": "deep"}, "skill-1")
	if status != http.StatusAccepted || out["skill_name"] != "review" || out["tier_hint"] != "deep" {
		t.Fatalf("/skill = %d %v", status, out)
	}
	status, out = rig.send(t, credential, map[string]any{"text": "plain request", "skill": "review", "tier_hint": "fast", "effort_hint": "high"}, "picker-1")
	if status != http.StatusAccepted || out["skill_name"] != "review" || out["effort_hint"] != "high" {
		t.Fatalf("picker = %d %v", status, out)
	}
	status, out = rig.send(t, credential, map[string]any{"text": "/effort max solve deeply"}, "effort-1")
	if status != http.StatusAccepted || out["kind"] != "turn" || out["effort_hint"] != "max" {
		t.Fatalf("/effort = %d %v", status, out)
	}
	status, out = rig.send(t, credential, map[string]any{"text": "/notacommand stays text"}, "plain-1")
	if status != http.StatusAccepted || out["kind"] != "turn" {
		t.Fatalf("unknown slash = %d %v", status, out)
	}
	status, out = rig.send(t, credential, map[string]any{"text": "hello", "skill": "ghost"}, "ghost-1")
	errObj, _ := out["error"].(map[string]any)
	if status != http.StatusBadRequest || errObj["code"] != "skill_unavailable" {
		t.Fatalf("unknown skill = %d %v", status, out)
	}
	status, out = rig.send(t, credential, map[string]any{"text": "/skill ghost now"}, "ghost-2")
	if status != http.StatusOK || out["diagnostic"] != true || out["code"] != string(command.ErrorCodeSkillUnavailable) {
		t.Fatalf("/skill ghost = %d %v", status, out)
	}

	rig.turns.mu.Lock()
	defer rig.turns.mu.Unlock()
	if len(rig.turns.submitted) != 5 {
		t.Fatalf("submitted = %d, want 5", len(rig.turns.submitted))
	}
	fast, skill, picker, effort, plain := rig.turns.submitted[0], rig.turns.submitted[1], rig.turns.submitted[2], rig.turns.submitted[3], rig.turns.submitted[4]
	if fast.TierHint != runtimeingress.TierHintFast || fast.Parts[0].Text != "summarize this" || fast.Skill != nil {
		t.Errorf("fast turn = %+v", fast)
	}
	if skill.Skill == nil || skill.Skill.SkillID != "review" || skill.TierHint != runtimeingress.TierHintDeep {
		t.Errorf("skill turn = %+v", skill)
	}
	if picker.Skill == nil || picker.TierHint != runtimeingress.TierHintFast || picker.EffortHint != runtimeingress.EffortHigh || picker.Parts[0].Text != "plain request" {
		t.Errorf("picker turn = %+v", picker)
	}
	if effort.EffortHint != runtimeingress.EffortMax || effort.Parts[0].Text != "solve deeply" {
		t.Errorf("effort turn = %+v", effort)
	}
	if plain.Skill != nil || plain.Parts[0].Text != "/notacommand stays text" {
		t.Errorf("plain turn = %+v", plain)
	}
}

func TestAppSlashOperationNeedingConfirmationReturnsAPreviewCard(t *testing.T) {
	rig := newCommandRig(t)
	_, credential, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})
	status, out := rig.send(t, credential, map[string]any{"text": "/stub delete set1 --apply"}, "delete-1")
	if status != http.StatusOK || out["confirmation_required"] != true || out["unlock_required"] != true || out["operation_id"] != operationtest.Delete {
		t.Fatalf("/stub delete = %d %v", status, out)
	}
	if digest, _ := out["preview_digest"].(string); len(digest) != 64 {
		t.Fatalf("preview digest = %v", out["preview_digest"])
	}
	if rig.ops.Stubs.Handled(operationtest.Delete) != 0 {
		t.Fatal("a slash command must not apply an operation that needs a hardware unlock")
	}
	status, out = rig.send(t, credential, map[string]any{"text": "/stub read notes"}, "read-1")
	if status != http.StatusOK || out["operation_id"] != operationtest.Read || out["diagnostic"] != false || rig.ops.Stubs.Handled(operationtest.Read) != 1 {
		t.Fatalf("/stub read = %d %v", status, out)
	}
}

func TestAppCommandCatalogIsDynamicAndCacheable(t *testing.T) {
	rig := newCommandRig(t)
	_, credential, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})
	_, noChat, _ := rig.pairDevice(t, []string{appdevice.CapabilityNotifications})

	if status, _, _ := doJSON(t, http.MethodGet, rig.server.URL+"/v1/app/commands", noChat, nil, nil); status != http.StatusForbidden {
		t.Fatalf("no chat capability status = %d", status)
	}
	if status, _, _ := doJSON(t, http.MethodGet, rig.server.URL+"/v1/app/commands", "aura_dev_bogus", nil, nil); status != http.StatusUnauthorized {
		t.Fatalf("bogus credential status = %d", status)
	}
	status, headers, raw := doJSON(t, http.MethodGet, rig.server.URL+"/v1/app/commands", credential, nil, nil)
	if status != http.StatusOK || !strings.HasPrefix(headers.Get("ETag"), `"sha256:`) || headers.Get("Cache-Control") != "private, no-cache" {
		t.Fatalf("catalog = %d %v", status, headers)
	}
	var catalog struct {
		Commands []struct {
			Name         string `json:"name"`
			TurnStarting bool   `json:"turn_starting"`
		} `json:"commands"`
		Groups []operation.ChatGroup `json:"groups"`
	}
	if err := json.Unmarshal(raw, &catalog); err != nil {
		t.Fatalf("decode catalog: %v", err)
	}
	names := map[string]bool{}
	for _, c := range catalog.Commands {
		names[c.Name] = c.TurnStarting
	}
	for _, want := range []string{"help", "status", "session", "new", "cancel", "skill", "fast", "deep"} {
		if _, ok := names[want]; !ok {
			t.Errorf("catalog misses /%s", want)
		}
	}
	for _, banned := range []string{command.NameForgetMe, "exit", "quit", "clear"} {
		if _, ok := names[banned]; ok {
			t.Errorf("catalog exposes /%s", banned)
		}
	}
	if !names["fast"] || names["help"] {
		t.Errorf("turn_starting flags = %v", names)
	}
	if len(catalog.Groups) != 1 || catalog.Groups[0].Name != operationtest.Group {
		t.Fatalf("groups = %+v", catalog.Groups)
	}
	for _, op := range catalog.Groups[0].Operations {
		if op.ID == operationtest.Host {
			t.Fatal("catalog exposes a host operation")
		}
		if op.ID == operationtest.Delete && (!op.UnlockRequired || !op.Preview) {
			t.Errorf("delete projection = %+v", op)
		}
	}
	status, _, raw = doJSON(t, http.MethodGet, rig.server.URL+"/v1/app/commands", credential, nil, map[string]string{"If-None-Match": headers.Get("ETag")})
	if status != http.StatusNotModified || len(raw) != 0 {
		t.Fatalf("conditional catalog = %d %q", status, raw)
	}
}

func signOperationUnlock(t *testing.T, priv ed25519.PrivateKey, operationID, deviceID, requestDigest, previewDigest, nonce string) *durable.ApprovalUnlockProof {
	t.Helper()
	msg, err := appdevice.BuildOperationUnlockMessage(operationID, deviceID, requestDigest, previewDigest, nonce)
	if err != nil {
		t.Fatalf("BuildOperationUnlockMessage: %v", err)
	}
	return &durable.ApprovalUnlockProof{Nonce: nonce, SigFormat: appdevice.SigFormatEd25519, SignatureB64: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, msg))}
}

type previewView struct {
	OperationID     string                        `json:"operation_id"`
	RequestDigest   string                        `json:"request_digest"`
	PreviewDigest   string                        `json:"preview_digest"`
	UnlockRequired  bool                          `json:"unlock_required"`
	Lines           []string                      `json:"lines"`
	UnlockChallenge *appdevice.OperationChallenge `json:"unlock_challenge"`
}

func TestAppTypedOperationsEnforceExposureAndHardwareUnlock(t *testing.T) {
	rig := newCommandRig(t)
	deviceID, credential, priv := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals})
	_, chatOnly, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})
	base := rig.server.URL + "/v1/app/operations/"
	input := map[string]any{"subject": "set1"}

	if status, _, raw := doJSON(t, http.MethodPost, base+"stub.missing/preview", credential, map[string]any{"input": input}, nil); status != http.StatusNotFound || !strings.Contains(string(raw), "operation_not_found") {
		t.Fatalf("unknown = %d %s", status, raw)
	}
	if status, _, raw := doJSON(t, http.MethodPost, base+operationtest.Host, credential, map[string]any{"input": input}, nil); status != http.StatusForbidden || !strings.Contains(string(raw), "operation_not_exposed") {
		t.Fatalf("host = %d %s", status, raw)
	}

	status, _, raw := doJSON(t, http.MethodPost, base+operationtest.Read, credential, map[string]any{"input": map[string]any{"subject": "notes"}}, map[string]string{"Idempotency-Key": "read-op-1"})
	var result struct {
		Data      map[string]any `json:"data"`
		Performed bool           `json:"performed"`
	}
	if status != http.StatusOK || json.Unmarshal(raw, &result) != nil || result.Data["done"] != true || !result.Performed {
		t.Fatalf("read = %d %s", status, raw)
	}

	status, _, raw = doJSON(t, http.MethodPost, base+operationtest.Delete+"/preview", credential, map[string]any{"input": input}, nil)
	var preview previewView
	if status != http.StatusOK || json.Unmarshal(raw, &preview) != nil || !preview.UnlockRequired || preview.UnlockChallenge == nil || len(preview.PreviewDigest) != 64 {
		t.Fatalf("delete preview = %d %s", status, raw)
	}

	if status, _, raw := doJSON(t, http.MethodPost, base+operationtest.Delete, credential, map[string]any{"input": input, "preview_digest": preview.PreviewDigest}, nil); status != http.StatusForbidden || !strings.Contains(string(raw), "unlock_proof_required") {
		t.Fatalf("missing proof = %d %s", status, raw)
	}
	if status, _, _ := doJSON(t, http.MethodPost, base+operationtest.Delete, chatOnly, map[string]any{"input": input, "preview_digest": preview.PreviewDigest}, nil); status != http.StatusForbidden {
		t.Fatalf("chat-only device status = %d", status)
	}

	staleProof := signOperationUnlock(t, priv, operationtest.Delete, deviceID, preview.RequestDigest, preview.PreviewDigest, preview.UnlockChallenge.Nonce)
	status, _, raw = doJSON(t, http.MethodPost, base+operationtest.Delete, credential, map[string]any{"input": input, "preview_digest": strings.Repeat("0", 64), "unlock_proof": staleProof}, nil)
	if status != http.StatusConflict || !strings.Contains(string(raw), "preview_stale") || !strings.Contains(string(raw), preview.PreviewDigest) {
		t.Fatalf("stale = %d %s", status, raw)
	}

	approvalMsg, err := appdevice.BuildUnlockMessage(operationtest.Delete, deviceID, preview.RequestDigest, preview.PreviewDigest, preview.UnlockChallenge.Nonce, durable.ApprovalActionApprove)
	if err != nil {
		t.Fatalf("BuildUnlockMessage: %v", err)
	}
	crossDomain := &durable.ApprovalUnlockProof{Nonce: preview.UnlockChallenge.Nonce, SigFormat: appdevice.SigFormatEd25519, SignatureB64: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, approvalMsg))}
	if status, _, raw := doJSON(t, http.MethodPost, base+operationtest.Delete, credential, map[string]any{"input": input, "preview_digest": preview.PreviewDigest, "unlock_proof": crossDomain}, nil); status != http.StatusForbidden || !strings.Contains(string(raw), "unlock_proof_invalid") {
		t.Fatalf("cross-domain = %d %s", status, raw)
	}
	if rig.ops.Stubs.Handled(operationtest.Delete) != 0 {
		t.Fatal("a refused unlock must not run the operation")
	}

	proof := signOperationUnlock(t, priv, operationtest.Delete, deviceID, preview.RequestDigest, preview.PreviewDigest, preview.UnlockChallenge.Nonce)
	status, _, raw = doJSON(t, http.MethodPost, base+operationtest.Delete, credential, map[string]any{"input": input, "preview_digest": preview.PreviewDigest, "unlock_proof": proof}, nil)
	if status != http.StatusOK || rig.ops.Stubs.Handled(operationtest.Delete) != 1 {
		t.Fatalf("unlocked delete = %d %s", status, raw)
	}
	if status, _, raw := doJSON(t, http.MethodPost, base+operationtest.Delete, credential, map[string]any{"input": input, "preview_digest": preview.PreviewDigest, "unlock_proof": proof}, nil); status != http.StatusForbidden || !strings.Contains(string(raw), "unlock_proof_invalid") {
		t.Fatalf("replay = %d %s", status, raw)
	}

	status, _, raw = doJSON(t, http.MethodPost, base+operationtest.Grant+"/preview", credential, map[string]any{"input": map[string]any{"subject": "key-1"}}, nil)
	var grant previewView
	if status != http.StatusOK || json.Unmarshal(raw, &grant) != nil || grant.PreviewDigest != grant.RequestDigest || grant.UnlockChallenge == nil {
		t.Fatalf("grant preview = %d %s", status, raw)
	}
	status, _, raw = doJSON(t, http.MethodPost, base+operationtest.Grant+"/challenge", credential, map[string]any{"request_digest": grant.RequestDigest, "preview_digest": grant.PreviewDigest}, nil)
	var reissued appdevice.OperationChallenge
	if status != http.StatusOK || json.Unmarshal(raw, &reissued) != nil || reissued.Nonce == grant.UnlockChallenge.Nonce {
		t.Fatalf("reissued challenge = %d %s", status, raw)
	}
	grantProof := signOperationUnlock(t, priv, operationtest.Grant, deviceID, grant.RequestDigest, grant.PreviewDigest, reissued.Nonce)
	if status, _, raw := doJSON(t, http.MethodPost, base+operationtest.Grant, credential, map[string]any{"input": map[string]any{"subject": "key-1"}, "preview_digest": grant.PreviewDigest, "unlock_proof": grantProof}, nil); status != http.StatusOK {
		t.Fatalf("grant = %d %s", status, raw)
	}
}

func TestAppAsyncCommandsStreamProgressAndEnforceSemaphore(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 16)
	longCat := operation.Catalog{
		Group: operation.Group{Name: "slow", Summary: "Slow ops"},
		Descriptors: []operation.Descriptor{
			{
				ID:          "slow.run",
				Summary:     "Long running test op",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				LongRunning: true,
				Output:      operation.Output{Kind: operation.OutputRecord, Fields: []operation.OutputField{{Name: "status"}}},
			},
		},
	}
	ops := operationtest.NewRig(t, &operationtest.Options{
		Catalogs: []operation.Catalog{longCat},
		Bindings: func(_ *operationtest.Stubs) []operation.Binding {
			return []operation.Binding{
				{
					ID: "slow.run",
					Handle: func(ctx context.Context, _ *operation.Call) (operation.Result, error) {
						operation.ReportProgress(ctx, operation.ProgressUpdate{Message: "step 1/2"})
						started <- struct{}{}
						select {
						case <-release:
						case <-ctx.Done():
							return operation.Result{}, ctx.Err()
						}
						return operation.JSONResult(map[string]any{"status": "finished slow run"})
					},
				},
			}
		},
	})
	chat, err := operation.NewChat(&operation.ChatDeps{Registry: ops.Registry, Capabilities: capabilitytest.Host(t)})
	if err != nil {
		t.Fatalf("NewChat: %v", err)
	}
	groups := operation.ChatGroups([]operation.Catalog{longCat})
	binding := appchannel.CommandBinding()
	for i := range groups {
		binding.Names = append(binding.Names, groups[i].Name)
	}
	registry, err := command.NewRegistry(append(command.Catalog(), groups...), binding)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	dispatcher, err := command.NewDispatcher(registry, &command.Ports{Sessions: fixedSessions{}, Skills: namedSkills{}, Operations: chat}, nil)
	if err != nil {
		t.Fatalf("NewDispatcher: %v", err)
	}
	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		opts.Commands = dispatcher
		opts.CommandEffects = &invokingEffects{}
		opts.Skills = namedSkills{}
		opts.Operations = chat
	})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	_, credential, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})
	sub := rig.hub.Subscribe(t.Context(), principal.OwnerID, "", 0)
	defer sub.Close()

	status, _, raw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/sessions/"+commandTestSession+"/messages", credential, map[string]any{"text": "/slow run"}, map[string]string{"Idempotency-Key": "async-cmd-1"})
	if status != http.StatusAccepted || !strings.Contains(string(raw), `"kind":"command_async"`) {
		t.Fatalf("async command = %d %s", status, raw)
	}
	prog := nextFrame(t, sub, "command.progress")
	if !strings.Contains(string(prog.Payload), "step 1/2") {
		t.Fatalf("progress payload = %s", prog.Payload)
	}

	status, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/operations/slow.run", credential, map[string]any{"session_id": commandTestSession}, map[string]string{"Idempotency-Key": "async-op-1"})
	var asyncOp struct {
		Kind          string `json:"kind"`
		RequestDigest string `json:"request_digest"`
	}
	if status != http.StatusAccepted || json.Unmarshal(raw, &asyncOp) != nil || asyncOp.Kind != "operation_async" || len(asyncOp.RequestDigest) != 64 {
		t.Fatalf("async op = %d %s", status, raw)
	}
	opProg := nextFrame(t, sub, "command.progress")
	if !strings.Contains(string(opProg.Payload), "step 1/2") {
		t.Fatalf("op progress payload = %s", opProg.Payload)
	}

	for i := range 6 {
		st, _, r := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/operations/slow.run", credential, map[string]any{"session_id": commandTestSession}, map[string]string{"Idempotency-Key": "fill-" + string(rune('a'+i))})
		if st != http.StatusAccepted {
			t.Fatalf("fill %d = %d %s", i, st, r)
		}
	}
	for range 8 {
		<-started
	}

	status, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/operations/slow.run", credential, map[string]any{"session_id": commandTestSession}, map[string]string{"Idempotency-Key": "overflow-1"})
	if status != http.StatusTooManyRequests || !strings.Contains(string(raw), "rate_limited") {
		t.Fatalf("semaphore overflow = %d %s", status, raw)
	}

	close(release)
	resFrame := nextFrame(t, sub, "command.result")
	if !strings.Contains(string(resFrame.Payload), "finished slow run") {
		t.Fatalf("result payload = %s", resFrame.Payload)
	}
}

func TestSessionsRewindReadOnlyAllowedWithoutUnlockWhileDestructiveRequiresProof(t *testing.T) {
	rewindCat := operation.Catalog{
		Group: operation.Group{Name: "sessions", Summary: "Session ops"},
		Descriptors: []operation.Descriptor{
			{
				ID:       "sessions.rewind",
				Summary:  "Rewind session",
				Exposure: operation.ExposureOwner,
				Risk:     operation.RiskDestructive,
				Commit:   operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "session", Kind: operation.KindString},
					{Name: "target", Kind: operation.KindString},
					{Name: "mode", Kind: operation.KindString},
					{Name: "dry_run", Kind: operation.KindBoolean},
				},
				Output: operation.Output{Kind: operation.OutputRecord, Fields: []operation.OutputField{{Name: "target"}}},
			},
		},
	}
	var executed []string
	ops := operationtest.NewRig(t, &operationtest.Options{
		Catalogs: []operation.Catalog{rewindCat},
		Bindings: func(_ *operationtest.Stubs) []operation.Binding {
			return []operation.Binding{
				{
					ID: "sessions.rewind",
					Handle: func(ctx context.Context, call *operation.Call) (operation.Result, error) {
						return call.Commit(ctx, func(context.Context) (operation.Result, error) {
							var in struct {
								Target string `json:"target"`
								DryRun bool   `json:"dry_run"`
							}
							_ = call.Decode(&in)
							executed = append(executed, in.Target)
							return operation.JSONResult(map[string]any{"target": in.Target, "dry_run": in.DryRun})
						})
					},
				},
			}
		},
	})
	chat, err := operation.NewChat(&operation.ChatDeps{Registry: ops.Registry, Capabilities: capabilitytest.Host(t)})
	if err != nil {
		t.Fatalf("NewChat: %v", err)
	}
	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		opts.Operations = chat
	})
	_, credential, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals})

	status, _, raw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/operations/sessions.rewind", credential, map[string]any{
		"input": map[string]any{"session": commandTestSession},
	}, map[string]string{"Idempotency-Key": "rewind-list-1"})
	if status != http.StatusOK {
		t.Fatalf("rewind list status = %d %s, want 200", status, raw)
	}

	status, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/operations/sessions.rewind", credential, map[string]any{
		"input": map[string]any{"session": commandTestSession, "target": "cp-1", "dry_run": true},
	}, map[string]string{"Idempotency-Key": "rewind-dry-1"})
	if status != http.StatusOK {
		t.Fatalf("rewind dry_run status = %d %s, want 200", status, raw)
	}

	status, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/operations/sessions.rewind", credential, map[string]any{
		"input": map[string]any{"session": commandTestSession, "target": "cp-1", "dry_run": false},
	}, map[string]string{"Idempotency-Key": "rewind-real-1"})
	if status != http.StatusForbidden || !strings.Contains(string(raw), string(appchannel.ErrorCodeUnlockProofRequired)) {
		t.Fatalf("destructive rewind without proof = %d %s, want 403 unlock_proof_required", status, raw)
	}
	if len(executed) != 2 {
		t.Fatalf("executed count = %d, want 2 (list + dry_run only)", len(executed))
	}
}
