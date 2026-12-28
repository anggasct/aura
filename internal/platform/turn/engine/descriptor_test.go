package runtimeengine

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	runtimesessions "github.com/anggasct/aura/internal/platform/turn/sessions"
	"github.com/anggasct/aura/internal/platform/turn/turntest"
)

func callersContext() *turn.UntrustedRecall {
	return &turn.UntrustedRecall{
		Query:   "what did we decide",
		Summary: "two earlier messages",
		Trust:   approval.TrustUntrustedExternal,
		Tainted: true,
		Documents: []turn.UntrustedDocument{
			{ID: "doc-1", SessionID: "session-old", FromSequence: 3, ToSequence: 4, Trust: approval.TrustUntrustedExternal, Tainted: true, Content: "role=user text=\"first\""},
			{ID: "doc-2", SessionID: "session-old", FromSequence: 5, ToSequence: 9, Trust: approval.TrustDerivedUntrusted, Tainted: true, Content: "role=assistant text=\"second\""},
		},
	}
}

func requestWithEveryFieldSet() *turn.TurnRequest {
	return &turn.TurnRequest{
		TurnID:         "turn-full",
		SessionID:      "session-full",
		PrincipalID:    "discord:601",
		PrincipalClass: principal.ClassTrusted,
		Origin:         turn.OriginHTTP,
		Parts: []runtimeingress.InputPart{{
			Text:   "hello",
			Image:  json.RawMessage(`{"mime":"image/png","data":"aGk="}`),
			Audio:  json.RawMessage(`{"kind":"audio_ref.v1","artifact_id":"art_1","source_digest":"sha256:abc","mime_type":"audio/ogg","duration_ms":1200,"trust":"derived_untrusted"}`),
			Source: runtimeingress.PartSourceRelayed,
			Detail: "telegram forward",
		}},
		ReplyContext:     json.RawMessage(`{"channel":"7001"}`),
		UntrustedContext: callersContext(),
		RequireRecall:    true,
		IdempotencyKey:   "key-full",
		Deadline:         time.Date(2031, time.March, 4, 5, 6, 7, 0, time.UTC),
		Budget:           turn.Budget{MaxTokens: 1000, MaxCost: 2.5, MaxTools: 8},
		TraceParent:      "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01",
		AgentID:          "main",
		BotVersionID:     "bv_test_1",
		Persona:          &turn.PersonaFingerprint{AgentID: "main", SoulSHA256: "soul", ToolsSHA256: "tools", ModelRoute: "primary"},
		Skill:            &turn.SkillPin{SkillID: "skill-1", Digest: "digest", InvocationID: "invocation", PolicyVersion: "policy"},
		TierHint:         runtimeingress.TierHintFast,
		EffortHint:       runtimeingress.EffortHigh,
		ModelOverride:    "cloud-pro",
		StreamPartial:    true,
		Knowledge:        []string{"support", "hr-docs"},
		InputTainted:     true,
		InputTaintSource: turn.TaintSourceParentChild,
		WakeupDepth:      1,
		Wakeup: &turn.WakeupMeta{
			Source:         turn.WakeupSourceChildResult,
			ChildID:        "ch_1",
			SpecialistID:   "writer",
			SpecialistName: "Writer",
			ChildState:     "succeeded",
			TokenID:        "tok_1",
			JobID:          "job_1",
			JobState:       "succeeded",
			GroupID:        "grp_1",
			GroupTitle:     "Draft release notes",
			GroupState:     "done",
			Personas:       []string{"Writer"},
		},
		ToolRestriction: &turn.ToolRestriction{
			Allowed:                   []string{"read_file"},
			AllowedRecipients:         []string{"alice@example.com"},
			AllowedDomains:            []string{"example.com"},
			DenyDestructive:           true,
			DenyTrustGrant:            true,
			AccessLook:                true,
			AccessAsk:                 true,
			DisableBoundedQueryRelief: true,
			DenyAutomationMutations:   true,
			DryRunCapture:             true,
			AllowReadOnlyExec:         true,
			ParkedWaitUntil:           time.Date(2031, time.March, 4, 6, 0, 0, 0, time.UTC),
			MaxParkedRunsPerOwner:     10,
			ResultTools:               []string{"aura_views_commit_refresh"},
		},
		JobTaint:             "a schedule created in a conversation with untrusted content",
		JobID:                "job-7",
		WebOnly:              true,
		Timezone:             "Asia/Jakarta",
		BudgetPool:           "proactive",
		BudgetScopeKey:       "goal:g-1",
		BudgetScopeCapMicros: 2_000_000,
		BudgetGroupKey:       "staff-group:grp_1",
		KnowledgeContextMode: turn.KnowledgeContextModeOnDemand,
		Delegation: &turn.DelegationContext{
			ChildID:           "ch_1",
			ParentSessionID:   "sess-parent",
			ParentAgentID:     "main",
			SpecialistAgentID: "researcher",
			SpecialistName:    "Researcher",
			TaskSummary:       "Investigate release notes",
			ParentOrigin:      turn.OriginHTTP,
			ParentReplyCtx:    json.RawMessage(`{"channel":"7001"}`),
			AllowedTools:      []string{"read_file", "code_mode_run"},
			Access:            "read",
			HasPrivateContext: true,
			WorkspaceRoot:     "/tmp/aura/worktrees/ch_1",
			ConfinedWorkDir:   "/tmp/aura/projects/sub1",
			WorktreeBranch:    "aura/wt/ch_1",
			ExecutionTarget: &turn.ExecutionTarget{
				ProjectID: "proj_child_1",
			},
		},
		ExecutionTarget: &turn.ExecutionTarget{
			ProjectID: "proj_1",
		},
	}
}

func requireEveryFieldSet(t *testing.T, path string, value reflect.Value) {
	t.Helper()
	if value.Type() == reflect.TypeFor[time.Time]() {
		if value.IsZero() {
			t.Errorf("%s is not set in the fixture", path)
		}
		return
	}
	switch value.Kind() {
	case reflect.Struct:
		for i := range value.NumField() {
			field := value.Type().Field(i)
			if field.Tag.Get("json") == "-" {
				continue
			}
			requireEveryFieldSet(t, path+"."+field.Name, value.Field(i))
		}
	case reflect.Pointer:
		if value.IsNil() {
			t.Errorf("%s is not set in the fixture", path)
			return
		}
		requireEveryFieldSet(t, path, value.Elem())
	case reflect.Slice:
		if value.Len() == 0 {
			t.Errorf("%s is not set in the fixture", path)
			return
		}
		for i := range value.Len() {
			requireEveryFieldSet(t, path+"[]", value.Index(i))
		}
	default:
		if value.IsZero() {
			t.Errorf("%s is not set in the fixture", path)
		}
	}
}

func descriptorThroughJSON(t *testing.T, req *turn.TurnRequest) (stored runtimesessions.Descriptor, keys map[string]json.RawMessage) {
	t.Helper()
	encoded, err := json.Marshal(turnDescriptorFromRequest(req))
	if err != nil {
		t.Fatalf("encode descriptor: %v", err)
	}
	if err := json.Unmarshal(encoded, &stored); err != nil {
		t.Fatalf("decode descriptor: %v", err)
	}
	if err := json.Unmarshal(encoded, &keys); err != nil {
		t.Fatalf("decode descriptor keys: %v", err)
	}
	return stored, keys
}

func TestTurnDescriptorCarriesEveryRequestField(t *testing.T) {
	t.Run("every field survives the stored descriptor", func(t *testing.T) {
		req := requestWithEveryFieldSet()
		requireEveryFieldSet(t, "TurnRequest", reflect.ValueOf(req))
		stored, _ := descriptorThroughJSON(t, req)
		if restored := turnRequestFromDescriptor(&stored); !reflect.DeepEqual(restored, req) {
			t.Fatalf("restored request = %+v, want %+v", restored, req)
		}
	})
	t.Run("an empty tool restriction stays a restriction", func(t *testing.T) {
		req := requestWithEveryFieldSet()
		req.ToolRestriction = &turn.ToolRestriction{}
		stored, _ := descriptorThroughJSON(t, req)
		restored := turnRequestFromDescriptor(&stored)
		if restored.ToolRestriction == nil || len(restored.ToolRestriction.Allowed) != 0 {
			t.Fatalf("restored restriction = %+v, want a non-nil empty restriction", restored.ToolRestriction)
		}
	})
	t.Run("a request without context stores no context", func(t *testing.T) {
		req := requestWithEveryFieldSet()
		req.UntrustedContext = nil
		req.RequireRecall = false
		stored, keys := descriptorThroughJSON(t, req)
		for _, key := range []string{"untrusted_context", "require_recall"} {
			if _, present := keys[key]; present {
				t.Errorf("descriptor JSON has the key %q", key)
			}
		}
		restored := turnRequestFromDescriptor(&stored)
		if restored.UntrustedContext != nil || restored.RequireRecall {
			t.Fatalf("restored context = %+v, require recall = %v; want none", restored.UntrustedContext, restored.RequireRecall)
		}
	})
}

func TestDurableDescriptorKeepsJobTaintAndWebOnly(t *testing.T) {
	req := &turn.TurnRequest{Origin: turn.OriginSchedule, JobTaint: "label", JobID: "job-1", WebOnly: true, Timezone: "UTC"}
	stored, keys := descriptorThroughJSON(t, req)
	for _, key := range []string{"job_taint", "job_id", "web_only", "timezone"} {
		if _, present := keys[key]; !present {
			t.Errorf("descriptor JSON lacks the key %q", key)
		}
	}
	restored := turnRequestFromDescriptor(&stored)
	if restored.JobTaint != "label" || restored.JobID != "job-1" || !restored.WebOnly || restored.Timezone != "UTC" {
		t.Fatalf("restored request = %+v, want the job taint, id, web-only flag and timezone", restored)
	}
	mark, tainted := restored.AdmissionTaint()
	if !tainted || mark.Source != turn.TaintSourceScheduleOrigin || mark.Detail != "job-1" {
		t.Fatalf("restored admission = %+v %v, want schedule_origin for job-1", mark, tainted)
	}
	clean := &turn.TurnRequest{Origin: turn.OriginSchedule}
	_, keys = descriptorThroughJSON(t, clean)
	for _, key := range []string{"job_taint", "job_id", "web_only", "timezone"} {
		if _, present := keys[key]; present {
			t.Errorf("a clean request stores the key %q", key)
		}
	}
}

func TestDurableTurnExecutesWithTheCallersContext(t *testing.T) {
	executor := &recordingExecutor{inner: turntest.NewFakeExecutor([]turntest.FakeStep{jsonStep(turn.EventKindMessageCompleted)})}
	engine, _, db := newDurableLiveTestRuntime(t, Deps{Config: testLimits(4, 16)}, executor)
	mustCreateSession(t, db, "session-context")
	req := sampleRequest("session-context", "turn-context")
	req.UntrustedContext = callersContext()
	req.RequireRecall = true
	if _, err := collect(t, engine, req); err != nil {
		t.Fatalf("Run: %v", err)
	}
	seen := executor.requests()
	if len(seen) != 1 {
		t.Fatalf("executor requests = %d, want 1", len(seen))
	}
	if !reflect.DeepEqual(seen[0].UntrustedContext, callersContext()) {
		t.Errorf("executor context = %+v, want %+v", seen[0].UntrustedContext, callersContext())
	}
	if !seen[0].RequireRecall {
		t.Error("executor request lost RequireRecall")
	}
}

func TestTurnMatchesWorkspaceIncludesConfinedWorkDir(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	other := t.TempDir()
	req := &turn.TurnRequest{
		Delegation: &turn.DelegationContext{
			ChildID:         "c1",
			Access:          "write",
			ConfinedWorkDir: dir,
		},
	}
	if !turnMatchesWorkspace(req, dir, "") {
		t.Fatalf("turnMatchesWorkspace(%q) = false, want true", dir)
	}
	if turnMatchesWorkspace(req, other, "") {
		t.Fatalf("turnMatchesWorkspace(%q) = true, want false", other)
	}
}
