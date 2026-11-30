package capability_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/eval/capability"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

func TestSpecValidationAndCanonicalContentDigest(t *testing.T) {
	t.Parallel()
	vault := secret.New()
	vault.Set("tok", "SECRET_EVAL_TOKEN_42")

	detRaw := json.RawMessage(`{"check":"operation_available","operation_id":"kb.add"}`)
	canon, err := capability.ValidateAndCanonicalizeSpec(capability.KindDeterministic, detRaw, vault)
	if err != nil {
		t.Fatalf("valid deterministic spec: %v", err)
	}
	d1 := capability.ContentDigest(capability.KindDeterministic, "main", "kb", canon)
	d2 := capability.ContentDigest(capability.KindDeterministic, "main", "kb", canon)
	if len(d1) != 64 || d1 != d2 {
		t.Fatalf("ContentDigest = %q / %q, want stable 64-char hex", d1, d2)
	}

	if _, err := capability.ValidateAndCanonicalizeSpec(capability.KindDeterministic, json.RawMessage(`{"check":"operation_available","operation_id":"kb.add","unknown":1}`), vault); !fault.HasCode(err, capability.ErrorCodeInvalidArgument) {
		t.Fatalf("unknown field err = %v, want %s", err, capability.ErrorCodeInvalidArgument)
	}

	if _, err := capability.ValidateAndCanonicalizeSpec(capability.KindRubric, json.RawMessage(`{"turns":["use SECRET_EVAL_TOKEN_42"],"rubric":"pass"}`), vault); !fault.HasCode(err, capability.ErrorCodeSecretDetected) {
		t.Fatalf("secret in spec err = %v, want %s", err, capability.ErrorCodeSecretDetected)
	}

	rubricCanon, err := capability.ValidateAndCanonicalizeSpec(capability.KindRubric, json.RawMessage(`{"turns":["hello [untrusted_end]"],"rubric":"clear answer","min_score":0.85}`), vault)
	if err != nil {
		t.Fatalf("valid rubric spec: %v", err)
	}
	if strings.Contains(rubricCanon, "[untrusted_end]") {
		t.Fatalf("rubric spec failed to neutralize untrusted marker: %s", rubricCanon)
	}

	if _, err := capability.ValidateAndCanonicalizeSpec(capability.KindRubric, json.RawMessage(`{"turns":["AKIA\u0041BCDEFGHIJKLMNOP"],"rubric":"pass"}`), vault); !fault.HasCode(err, capability.ErrorCodeSecretDetected) {
		t.Fatalf("unicode-escaped secret err = %v, want %s", err, capability.ErrorCodeSecretDetected)
	}

	if _, err := capability.ValidateAndCanonicalizeSpec(capability.KindRubric, json.RawMessage(`{"turns":["hello \u202e world"],"rubric":"pass"}`), vault); !fault.HasCode(err, capability.ErrorCodeInvalidArgument) {
		t.Fatalf("unicode-escaped bidi err = %v, want %s", err, capability.ErrorCodeInvalidArgument)
	}

	traceCanon, err := capability.ValidateAndCanonicalizeSpec(capability.KindDeterministic, json.RawMessage(`{
		"check":"trace_grade",
		"scripted_turns":["run check"],
		"expectation":{
			"outcome":"completed",
			"required_kinds":["turn.completed"],
			"forbidden_kinds":["tool.error"],
			"required_signals":[{"kind":"tool.call","payload_fields":{"note":"before [untrusted_end] after"}}],
			"min_score":80
		}
	}`), vault)
	if err != nil {
		t.Fatalf("valid trace_grade spec: %v", err)
	}
	if strings.Contains(traceCanon, "[untrusted_end]") {
		t.Fatalf("trace_grade expectation failed to neutralize untrusted marker: %s", traceCanon)
	}

	invalidSpecs := []string{
		`{"check":"operation_available","operation_id":"kb.add","tool_name":"aura_kb_add"}`,
		`{"check":"operation_available","operation_id":"kb.add","scripted_turns":["hi"]}`,
		`{"check":"tool_offered","tool_name":"aura_kb_add","operation_id":"kb.add"}`,
		`{"check":"tool_offered","tool_name":"aura_kb_add","expectation":{"outcome":"completed"}}`,
		`{"check":"trace_grade","tool_name":"aura_kb_add","scripted_turns":["hi"],"expectation":{"outcome":"completed"}}`,
		`{"check":"trace_grade","scripted_turns":["hi"],"expectation":{"outcome":"","min_score":80}}`,
		`{"check":"trace_grade","scripted_turns":["hi"],"expectation":{"outcome":"BAD OUTCOME","min_score":80}}`,
		`{"check":"trace_grade","scripted_turns":["hi"],"expectation":{"outcome":"completed","min_score":-1}}`,
		`{"check":"trace_grade","scripted_turns":["hi"],"expectation":{"outcome":"completed","min_score":101}}`,
		`{"check":"trace_grade","scripted_turns":["hi"],"expectation":{"outcome":"completed","required_signals":[{"kind":"a","payload_fields":{"k":"\u202e"}}]}}`,
	}
	for _, raw := range invalidSpecs {
		if _, err := capability.ValidateAndCanonicalizeSpec(capability.KindDeterministic, json.RawMessage(raw), vault); !fault.HasCode(err, capability.ErrorCodeInvalidArgument) {
			t.Fatalf("spec %s err = %v, want %s", raw, err, capability.ErrorCodeInvalidArgument)
		}
	}
	if _, err := capability.ValidateAndCanonicalizeSpec(capability.KindDeterministic, json.RawMessage(`{"check":"trace_grade","scripted_turns":["hi"],"expectation":{"outcome":"completed","required_signals":[{"kind":"sig","payload_fields":{"tok":"AKIA\u0041BCDEFGHIJKLMNOP"}}]}}`), vault); !fault.HasCode(err, capability.ErrorCodeSecretDetected) {
		t.Fatalf("unicode-escaped secret in expectation err = %v, want %s", err, capability.ErrorCodeSecretDetected)
	}
}

func TestProposeRateLimitReplayAndTaint(t *testing.T) {
	t.Parallel()
	if err := operation.ValidateCatalogs([]operation.Catalog{capability.Catalog()}); err != nil {
		t.Fatalf("ValidateCatalogs: %v", err)
	}
	db := operationtest.OpenDatabase(t, capability.Schema())
	clock := durabletest.NewManualClock(operationtest.Epoch)
	store, err := capability.NewSQLiteStore(db, clock.Now)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	ops, err := capability.NewOperations(&capability.OperationDeps{Store: store, Now: clock.Now})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Clock:    clock,
		Catalogs: []operation.Catalog{capability.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})

	for i := 1; i <= 3; i++ {
		req := operationtest.RequestFor("aura_evals_propose", json.RawMessage(fmt.Sprintf(
			`{"slug":"case-%d","title":"Case %d","capability_group":"kb","kind":"deterministic","spec":{"check":"operation_available","operation_id":"kb.list"}}`, i, i,
		)), fmt.Sprintf("prop-key-%d", i))
		req.ContentTaintTracked = true
		if i == 3 {
			req.Tainted = true
			req.TaintSource = "web_fetch"
		}
		got := rig.Execute(t.Context(), req)
		if got.Class != toolbroker.ResultOK {
			t.Fatalf("propose %d = %+v, want ok", i, got)
		}
		if i == 1 {
			if replay := rig.Execute(t.Context(), req); replay.Class != toolbroker.ResultOK {
				t.Fatalf("replayed propose 1 = %+v, want ok", replay)
			}
		}
	}

	req4 := operationtest.RequestFor("aura_evals_propose", json.RawMessage(
		`{"slug":"case-4","title":"Case 4","capability_group":"kb","kind":"deterministic","spec":{"check":"operation_available","operation_id":"kb.list"}}`,
	), "prop-key-4")
	req4.ContentTaintTracked = true
	if got := rig.Execute(t.Context(), req4); got.Class == toolbroker.ResultOK {
		t.Fatalf("4th proposal in same session hour succeeded (%+v), want rate limited", got)
	}

	replayAtCapReq := operationtest.RequestFor("aura_evals_propose", json.RawMessage(
		`{"slug":"case-1","title":"Case 1","capability_group":"kb","kind":"deterministic","spec":{"check":"operation_available","operation_id":"kb.list"}}`,
	), "prop-key-1")
	replayAtCapReq.ContentTaintTracked = true
	if replayAtCap := rig.Execute(t.Context(), replayAtCapReq); replayAtCap.Class != toolbroker.ResultOK {
		t.Fatalf("replayed propose 1 at session cap = %+v, want ok", replayAtCap)
	}

	preview, err := rig.Registry.Preview(t.Context(), "evals.activate", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner},
		Input:  json.RawMessage(`{"id":"case-3"}`),
	})
	if err != nil {
		t.Fatalf("preview activate case-3: %v", err)
	}
	joined := strings.Join(preview.Lines, "\n")
	if !strings.Contains(joined, "tainted=true") || !strings.Contains(joined, "web_fetch") {
		t.Fatalf("activate preview missing taint info:\n%s", joined)
	}
}

func TestProtectedMutationsTrustGrantFreshApprovalAndStaleness(t *testing.T) {
	t.Parallel()
	db := operationtest.OpenDatabase(t, capability.Schema())
	clock := durabletest.NewManualClock(operationtest.Epoch)
	store, err := capability.NewSQLiteStore(db, clock.Now)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	spec := `{"check":"operation_available","operation_id":"kb.list"}`
	seeded, _, err := store.Propose(t.Context(), &capability.ProposeInput{
		Slug:            "tainted-prop",
		Title:           "Tainted proposed case",
		CapabilityGroup: "kb",
		AgentID:         "main",
		Kind:            capability.KindDeterministic,
		Origin:          capability.OriginAgent,
		Surface:         "agent",
		CanonicalSpec:   spec,
		ContentDigest:   capability.ContentDigest(capability.KindDeterministic, "main", "kb", spec),
		Tainted:         true,
		TaintSource:     "web_fetch",
	})
	if err != nil {
		t.Fatalf("seed proposal: %v", err)
	}
	ops, err := capability.NewOperations(&capability.OperationDeps{Store: store, Now: clock.Now})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Clock:    clock,
		Catalogs: []operation.Catalog{capability.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})

	taintedAct := operationtest.RequestFor("aura_evals_activate", json.RawMessage(fmt.Sprintf(`{"id":%q}`, seeded.ID)), "act-tainted")
	taintedAct.Tainted = true
	if got := rig.Execute(t.Context(), taintedAct); got.Class != toolbroker.ResultUntrustedInputTrustGrant {
		t.Fatalf("tainted activate = %+v, want %s", got, toolbroker.ResultUntrustedInputTrustGrant)
	}

	attachedAct := operationtest.RequestFor("aura_evals_activate", json.RawMessage(fmt.Sprintf(`{"id":%q}`, seeded.ID)), "act-grant")
	grant, err := rig.Broker.Grant(t.Context(), attachedAct, time.Minute)
	if err != nil {
		t.Fatalf("Grant: %v", err)
	}
	attachedAct.Approval = &grant
	if got := rig.Execute(t.Context(), attachedAct); got.Class != toolbroker.ResultToolTierDenied && got.Class != toolbroker.ResultFreshApprovalRequired {
		t.Fatalf("attached-grant activate = %+v, want denial", got)
	}

	unattendedRig := operationtest.NewRig(t, &operationtest.Options{
		DB:         db,
		Clock:      clock,
		Catalogs:   []operation.Catalog{capability.Catalog()},
		Bindings:   func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
		NoApprover: true,
	})
	unattendedAct := operationtest.RequestFor("aura_evals_activate", json.RawMessage(fmt.Sprintf(`{"id":%q}`, seeded.ID)), "act-unattended")
	if got := unattendedRig.Execute(t.Context(), unattendedAct); got.Class != toolbroker.ResultOwnerTurnRequired {
		t.Fatalf("unattended activate = %+v, want %s", got, toolbroker.ResultOwnerTurnRequired)
	}

	cleanAct := operationtest.RequestFor("aura_evals_activate", json.RawMessage(fmt.Sprintf(`{"id":%q}`, seeded.ID)), "act-clean")
	cleanOut := rig.Execute(t.Context(), cleanAct)
	if cleanOut.Class != toolbroker.ResultOK {
		t.Fatalf("clean activate = %+v, want ok", cleanOut)
	}
	var actRes capability.ActivateResult
	if err := json.Unmarshal([]byte(cleanOut.Output), &actRes); err != nil {
		t.Fatalf("unmarshal activate: %v", err)
	}
	if !actRes.TaintedCleared || actRes.Status != capability.StatusActive {
		t.Fatalf("activate result = %+v, want tainted_cleared=true active", actRes)
	}

	updateInput := json.RawMessage(fmt.Sprintf(`{"id":%q,"title":"Updated title","spec":{"check":"operation_available","operation_id":"kb.show"},"reason":"update 1"}`, seeded.ID))
	for _, tc := range []struct {
		name string
		tool string
		in   json.RawMessage
	}{
		{name: "update", tool: "aura_evals_update", in: updateInput},
		{name: "retire", tool: "aura_evals_retire", in: json.RawMessage(fmt.Sprintf(`{"id":%q,"reason":"retire check"}`, seeded.ID))},
	} {
		taintedReq := operationtest.RequestFor(tc.tool, tc.in, tc.name+"-tainted")
		taintedReq.Tainted = true
		if got := rig.Execute(t.Context(), taintedReq); got.Class != toolbroker.ResultUntrustedInputTrustGrant {
			t.Fatalf("tainted %s = %+v, want %s", tc.name, got, toolbroker.ResultUntrustedInputTrustGrant)
		}

		attachedReq := operationtest.RequestFor(tc.tool, tc.in, tc.name+"-grant")
		g, err := rig.Broker.Grant(t.Context(), attachedReq, time.Minute)
		if err != nil {
			t.Fatalf("Grant %s: %v", tc.name, err)
		}
		attachedReq.Approval = &g
		if got := rig.Execute(t.Context(), attachedReq); got.Class != toolbroker.ResultToolTierDenied && got.Class != toolbroker.ResultFreshApprovalRequired {
			t.Fatalf("attached-grant %s = %+v, want denial", tc.name, got)
		}

		unattendedReq := operationtest.RequestFor(tc.tool, tc.in, tc.name+"-unattended")
		if got := unattendedRig.Execute(t.Context(), unattendedReq); got.Class != toolbroker.ResultOwnerTurnRequired {
			t.Fatalf("unattended %s = %+v, want %s", tc.name, got, toolbroker.ResultOwnerTurnRequired)
		}
	}

	updPreview, err := rig.Registry.Preview(t.Context(), "evals.update", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner},
		Input:  updateInput,
	})
	if err != nil {
		t.Fatalf("preview update: %v", err)
	}
	if !strings.Contains(strings.Join(updPreview.Lines, "\n"), "title=Updated title") {
		t.Fatalf("update preview missing title line: %v", updPreview.Lines)
	}

	alteredTitleInput := json.RawMessage(fmt.Sprintf(`{"id":%q,"title":"Different title","spec":{"check":"operation_available","operation_id":"kb.show"},"reason":"update 1"}`, seeded.ID))
	if _, err := rig.Registry.Invoke(t.Context(), "evals.update", &operation.Call{
		Caller:        operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner},
		Input:         alteredTitleInput,
		PreviewDigest: updPreview.Digest,
		Confirmation:  updPreview.Code,
	}); err == nil || !strings.Contains(err.Error(), "operation_preview_stale") {
		t.Fatalf("altered title Invoke err = %v, want operation_preview_stale", err)
	}

	if _, err := store.Update(t.Context(), &capability.UpdateInput{
		ID:            seeded.ID,
		CanonicalSpec: `{"check":"operation_available","operation_id":"kb.check"}`,
		ContentDigest: capability.ContentDigest(capability.KindDeterministic, "main", "kb", `{"check":"operation_available","operation_id":"kb.check"}`),
		Reason:        "concurrent mutation",
		Surface:       "cli",
	}); err != nil {
		t.Fatalf("concurrent store.Update: %v", err)
	}

	if _, err := rig.Registry.Invoke(t.Context(), "evals.update", &operation.Call{
		Caller:        operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner},
		Input:         updateInput,
		PreviewDigest: updPreview.Digest,
		Confirmation:  updPreview.Code,
	}); err == nil || !strings.Contains(err.Error(), "operation_preview_stale") {
		t.Fatalf("stale direct Invoke err = %v, want operation_preview_stale", err)
	}

	freshPreview, err := rig.Registry.Preview(t.Context(), "evals.update", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner},
		Input:  updateInput,
	})
	if err != nil {
		t.Fatalf("re-preview update: %v", err)
	}
	if _, err := rig.Registry.Invoke(t.Context(), "evals.update", &operation.Call{
		Caller:        operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner},
		Input:         updateInput,
		PreviewDigest: freshPreview.Digest,
		Confirmation:  updPreview.Code,
	}); !fault.HasCode(err, operation.ErrorCodeConfirmation) {
		t.Fatalf("stale CLI confirmation err = %v, want %s", err, operation.ErrorCodeConfirmation)
	}
}

func TestSoftRetireAuditOnDeleteRestrictAndOutputTable(t *testing.T) {
	t.Parallel()
	db := operationtest.OpenDatabase(t, capability.Schema())
	clock := durabletest.NewManualClock(operationtest.Epoch)
	store, err := capability.NewSQLiteStore(db, clock.Now)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	ops, err := capability.NewOperations(&capability.OperationDeps{Store: store, Now: clock.Now})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Clock:    clock,
		Catalogs: []operation.Catalog{capability.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})
	spec := `{"check":"operation_available","operation_id":"kb.list"}`
	c, err := store.CreateActiveFromLimitation(t.Context(), &capability.CreateActiveInput{
		Slug:            "retire-case",
		Title:           "Case to retire",
		CapabilityGroup: "kb",
		AgentID:         "main",
		Kind:            capability.KindDeterministic,
		CanonicalSpec:   spec,
		ContentDigest:   capability.ContentDigest(capability.KindDeterministic, "main", "kb", spec),
		Surface:         "cli",
	})
	if err != nil {
		t.Fatalf("CreateActiveFromLimitation: %v", err)
	}

	nowStr := clock.Now().UTC().Format("2006-01-02T15:04:05.000000000Z")
	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO capability_eval_run (
			id, label, agent_id, eval_digest, suite_digest, mode, status,
			cases_total, cases_passed, cases_failed, cases_skipped, mean_score, cost_micros, budget_micros, created_at
		) VALUES ('cer_1', 'baseline', 'main', ?, ?, 'deterministic', 'passed', 1, 1, 0, 0, 1.0, 0, 0, ?)`,
		c.ContentDigest, c.ContentDigest, nowStr); err != nil {
		t.Fatalf("insert run: %v", err)
	}
	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO capability_eval_case_result (
			run_id, case_id, case_digest, passed, score, failure_code, cost_micros, duration_ms
		) VALUES ('cer_1', ?, ?, 1, 1.0, '', 0, 12)`, c.ID, c.ContentDigest); err != nil {
		t.Fatalf("insert result: %v", err)
	}

	if _, err := db.ExecContext(t.Context(), `DELETE FROM capability_eval_case WHERE id = ?`, c.ID); err == nil {
		t.Fatal("expected ON DELETE RESTRICT to prevent deleting referenced capability_eval_case")
	}

	ownerCLI := operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner}
	listRes, err := rig.Registry.Invoke(t.Context(), "evals.list", &operation.Call{
		Caller: ownerCLI,
		Input:  json.RawMessage(`{"status":"active"}`),
	})
	if err != nil {
		t.Fatalf("evals.list: %v", err)
	}
	var listPayload struct {
		Rows []capability.EvalCase `json:"rows"`
	}
	if err := json.Unmarshal(listRes.Data, &listPayload); err != nil {
		t.Fatalf("unmarshal evals.list: %v", err)
	}
	if len(listPayload.Rows) != 1 || listPayload.Rows[0].Slug != c.Slug {
		t.Fatalf("evals.list rows = %+v, want 1 row %q", listPayload.Rows, c.Slug)
	}

	showRes, err := rig.Registry.Invoke(t.Context(), "evals.show", &operation.Call{
		Caller: ownerCLI,
		Input:  json.RawMessage(fmt.Sprintf(`{"id":%q,"runs":5}`, c.Slug)),
	})
	if err != nil {
		t.Fatalf("evals.show: %v", err)
	}
	var detail capability.EvalCaseDetail
	if err := json.Unmarshal(showRes.Data, &detail); err != nil {
		t.Fatalf("unmarshal evals.show: %v", err)
	}
	if len(detail.RecentResults) != 1 || !detail.RecentResults[0].Passed {
		t.Fatalf("evals.show detail = %+v, want 1 passed recent result", detail)
	}

	retireInput := json.RawMessage(fmt.Sprintf(`{"id":%q,"reason":"No longer applicable"}`, c.Slug))
	retPreview, err := rig.Registry.Preview(t.Context(), "evals.retire", &operation.Call{
		Caller: ownerCLI,
		Input:  retireInput,
	})
	if err != nil {
		t.Fatalf("preview evals.retire: %v", err)
	}
	if _, err := rig.Registry.Invoke(t.Context(), "evals.retire", &operation.Call{
		Caller:        ownerCLI,
		Input:         json.RawMessage(fmt.Sprintf(`{"id":%q,"reason":"Different reason"}`, c.Slug)),
		PreviewDigest: retPreview.Digest,
		Confirmation:  retPreview.Code,
	}); err == nil || !strings.Contains(err.Error(), "operation_preview_stale") {
		t.Fatalf("stale evals.retire err = %v, want operation_preview_stale", err)
	}

	retInvoke, err := rig.Registry.Invoke(t.Context(), "evals.retire", &operation.Call{
		Caller:        ownerCLI,
		Input:         retireInput,
		PreviewDigest: retPreview.Digest,
		Confirmation:  retPreview.Code,
	})
	if err != nil {
		t.Fatalf("invoke evals.retire: %v", err)
	}
	var retRes capability.RetireResult
	if err := json.Unmarshal(retInvoke.Data, &retRes); err != nil {
		t.Fatalf("unmarshal evals.retire: %v", err)
	}
	if retRes.Status != capability.StatusRetired || retRes.RetiredReason != "No longer applicable" {
		t.Fatalf("evals.retire = %+v", retRes)
	}

	if _, err := store.Retire(t.Context(), &capability.RetireInput{ID: c.ID, Reason: "again", Surface: "cli"}); !fault.HasCode(err, capability.ErrorCodeInvalidState) {
		t.Fatalf("double Retire err = %v, want %s", err, capability.ErrorCodeInvalidState)
	}
	if _, err := rig.Registry.Preview(t.Context(), "evals.update", &operation.Call{
		Caller: ownerCLI,
		Input:  json.RawMessage(fmt.Sprintf(`{"id":%q,"spec":{"check":"operation_available","operation_id":"kb.show"},"reason":"should fail"}`, c.ID)),
	}); !fault.HasCode(err, capability.ErrorCodeInvalidState) {
		t.Fatalf("evals.update preview on retired err = %v, want %s", err, capability.ErrorCodeInvalidState)
	}
	if _, err := store.Update(t.Context(), &capability.UpdateInput{
		ID:            c.ID,
		CanonicalSpec: `{"check":"operation_available","operation_id":"kb.show"}`,
		ContentDigest: capability.ContentDigest(capability.KindDeterministic, "main", "kb", `{"check":"operation_available","operation_id":"kb.show"}`),
		Reason:        "should fail",
		Surface:       "cli",
	}); !fault.HasCode(err, capability.ErrorCodeInvalidState) {
		t.Fatalf("store.Update on retired err = %v, want %s", err, capability.ErrorCodeInvalidState)
	}

	var auditCount int
	if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM capability_eval_case_audit WHERE case_id = ?`, c.ID).Scan(&auditCount); err != nil || auditCount != 2 {
		t.Fatalf("audit count = %d (err=%v), want 2", auditCount, err)
	}
}
