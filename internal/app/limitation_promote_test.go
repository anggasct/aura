package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	capabilityeval "github.com/anggasct/aura/internal/modules/eval/capability"
	"github.com/anggasct/aura/internal/modules/limitation"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
)

type failingPromoter struct {
	inner limitation.EvalPromoter
}

func (f failingPromoter) ValidatePromoteSpec(ctx context.Context, req *limitation.PromoteEvalRequest) (limitation.PromoteEvalPreview, error) {
	return f.inner.ValidatePromoteSpec(ctx, req)
}

func (f failingPromoter) CreateActiveFromLimitation(ctx context.Context, req *limitation.PromoteEvalRequest) (limitation.PromotedEvalCase, error) {
	if _, err := f.inner.CreateActiveFromLimitation(ctx, req); err != nil {
		return limitation.PromotedEvalCase{}, err
	}
	return limitation.PromotedEvalCase{}, errors.New("simulated post-insert cross-owner failure")
}

func (f failingPromoter) IsCaseRetired(ctx context.Context, caseID string) (bool, error) {
	return f.inner.IsCaseRetired(ctx, caseID)
}

func TestLimitationsPromoteEvalAtomicAndRollback(t *testing.T) {
	t.Parallel()
	db := operationtest.OpenDatabase(t, limitation.Schema(), capabilityeval.Schema())
	clock := durabletest.NewManualClock(operationtest.Epoch)
	limStore, err := limitation.NewSQLiteStore(db, clock.Now)
	if err != nil {
		t.Fatalf("limitation.NewSQLiteStore: %v", err)
	}
	evalStore, err := capabilityeval.NewSQLiteStore(db, clock.Now)
	if err != nil {
		t.Fatalf("capabilityeval.NewSQLiteStore: %v", err)
	}
	seeded, err := limStore.Record(t.Context(), &limitation.RecordInput{
		Category:         limitation.CategoryMissingCapability,
		CapabilityGroup:  "kb",
		SignalKind:       limitation.SignalAgentSelfReportTainted,
		SubjectKey:       "pdf-tables",
		Origin:           limitation.OriginSelfReport,
		Status:           limitation.StatusOpen,
		Severity:         limitation.SeverityMedium,
		Summary:          "Cannot extract PDF tables",
		EntryTainted:     true,
		EntryTaintSource: "web_fetch",
		PrincipalClass:   principal.ClassOwner,
	})
	if err != nil {
		t.Fatalf("seed limitation: %v", err)
	}

	promoter := &limitationEvalPromoter{store: evalStore}
	limOps, err := limitation.NewOperations(&limitation.OperationDeps{
		Store:    limStore,
		Config:   limitation.Default(),
		Promoter: promoter,
		Now:      clock.Now,
	})
	if err != nil {
		t.Fatalf("limitation.NewOperations: %v", err)
	}
	evalOps, err := capabilityeval.NewOperations(&capabilityeval.OperationDeps{Store: evalStore, Now: clock.Now})
	if err != nil {
		t.Fatalf("capabilityeval.NewOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Clock:    clock,
		Catalogs: []operation.Catalog{limitation.Catalog(), capabilityeval.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding {
			return slices.Concat(limOps.Bindings(), evalOps.Bindings())
		},
	})

	input := json.RawMessage(fmt.Sprintf(`{"id":%q,"slug":"kb-pdf-tables","kind":"deterministic","spec":{"check":"operation_available","operation_id":"kb.add"}}`, seeded.ID))
	caller := operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner}

	preview, err := rig.Registry.Preview(t.Context(), "limitations.promote-eval", &operation.Call{Caller: caller, Input: input})
	if err != nil {
		t.Fatalf("preview promote-eval: %v", err)
	}
	previewText := strings.Join(preview.Lines, "\n")
	if !strings.Contains(previewText, seeded.ID) || !strings.Contains(previewText, "kb-pdf-tables") || !strings.Contains(previewText, `tainted=true taint_source="web_fetch"`) {
		t.Fatalf("unexpected promote preview:\n%s", previewText)
	}

	if _, err := rig.Registry.Invoke(t.Context(), "limitations.promote-eval", &operation.Call{
		Caller:        caller,
		Input:         input,
		PreviewDigest: preview.Digest,
		Confirmation:  "wrong-code",
	}); !fault.HasCode(err, operation.ErrorCodeConfirmation) {
		t.Fatalf("invalid confirmation code err = %v, want %s", err, operation.ErrorCodeConfirmation)
	}

	res, err := rig.Registry.Invoke(t.Context(), "limitations.promote-eval", &operation.Call{
		Caller:        caller,
		Input:         input,
		PreviewDigest: preview.Digest,
		Confirmation:  preview.Code,
	})
	if err != nil {
		t.Fatalf("invoke promote-eval: %v", err)
	}
	var promoted struct {
		LimitationID string `json:"limitation_id"`
		EvalCaseID   string `json:"eval_case_id"`
		Slug         string `json:"slug"`
		Status       string `json:"status"`
	}
	if err := json.Unmarshal(res.Data, &promoted); err != nil {
		t.Fatalf("unmarshal promote-eval: %v", err)
	}
	if promoted.EvalCaseID == "" || promoted.Status != capabilityeval.StatusActive {
		t.Fatalf("promoted = %+v, want active eval case", promoted)
	}

	limDetail, err := limStore.Show(t.Context(), seeded.ID, 0)
	if err != nil {
		t.Fatalf("limStore.Show: %v", err)
	}
	if limDetail.EvalCaseID != promoted.EvalCaseID || limDetail.Tainted {
		t.Fatalf("limitation after promote = eval_case_id:%q tainted:%t, want %q / false", limDetail.EvalCaseID, limDetail.Tainted, promoted.EvalCaseID)
	}

	if _, err := rig.Registry.Preview(t.Context(), "limitations.promote-eval", &operation.Call{
		Caller: caller,
		Input:  json.RawMessage(fmt.Sprintf(`{"id":%q,"slug":"kb-pdf-tables-2","kind":"deterministic","spec":{"check":"operation_available","operation_id":"kb.add"}}`, seeded.ID)),
	}); !fault.HasCode(err, limitation.ErrorCodeAlreadyLinked) {
		t.Fatalf("re-promote while active err = %v, want %s", err, limitation.ErrorCodeAlreadyLinked)
	}

	if _, err := evalStore.Retire(t.Context(), &capabilityeval.RetireInput{ID: promoted.EvalCaseID, Reason: "replaced", Surface: "cli"}); err != nil {
		t.Fatalf("retire linked case: %v", err)
	}
	reInput := json.RawMessage(fmt.Sprintf(`{"id":%q,"slug":"kb-pdf-tables-v2","kind":"deterministic","spec":{"check":"operation_available","operation_id":"kb.add"}}`, seeded.ID))
	rePreview, err := rig.Registry.Preview(t.Context(), "limitations.promote-eval", &operation.Call{Caller: caller, Input: reInput})
	if err != nil {
		t.Fatalf("re-promote preview after retire: %v", err)
	}
	if _, err := rig.Registry.Invoke(t.Context(), "limitations.promote-eval", &operation.Call{
		Caller:        caller,
		Input:         reInput,
		PreviewDigest: rePreview.Digest,
		Confirmation:  rePreview.Code,
	}); err != nil {
		t.Fatalf("re-promote after retire: %v", err)
	}

	rbLim, err := limStore.Record(t.Context(), &limitation.RecordInput{
		Category:        limitation.CategoryMissingCapability,
		CapabilityGroup: "kb",
		SignalKind:      limitation.SignalOwnerManual,
		SubjectKey:      "rollback-case",
		Origin:          limitation.OriginOwner,
		Status:          limitation.StatusWanted,
		Severity:        limitation.SeverityHigh,
		Summary:         "Rollback test limitation",
		PrincipalClass:  principal.ClassOwner,
	})
	if err != nil {
		t.Fatalf("seed rollback limitation: %v", err)
	}
	rbOps, err := limitation.NewOperations(&limitation.OperationDeps{
		Store:    limStore,
		Config:   limitation.Default(),
		Promoter: failingPromoter{inner: promoter},
		Now:      clock.Now,
	})
	if err != nil {
		t.Fatalf("rb limitation.NewOperations: %v", err)
	}
	rbRig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Clock:    clock,
		Catalogs: []operation.Catalog{limitation.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return rbOps.Bindings() },
	})
	rbInput := json.RawMessage(fmt.Sprintf(`{"id":%q,"slug":"kb-rollback-case","kind":"deterministic","spec":{"check":"operation_available","operation_id":"kb.add"}}`, rbLim.ID))
	rbPreview, err := rbRig.Registry.Preview(t.Context(), "limitations.promote-eval", &operation.Call{Caller: caller, Input: rbInput})
	if err != nil {
		t.Fatalf("rollback preview: %v", err)
	}
	if _, err := rbRig.Registry.Invoke(t.Context(), "limitations.promote-eval", &operation.Call{
		Caller:        caller,
		Input:         rbInput,
		PreviewDigest: rbPreview.Digest,
		Confirmation:  rbPreview.Code,
	}); err == nil {
		t.Fatal("expected rollback error, got nil")
	}
	if _, err := evalStore.GetByIDOrSlug(t.Context(), "kb-rollback-case"); !fault.HasCode(err, capabilityeval.ErrorCodeNotFound) {
		t.Fatalf("eval case was not rolled back: err = %v", err)
	}
	rbDetail, err := limStore.Show(t.Context(), rbLim.ID, 0)
	if err != nil || rbDetail.EvalCaseID != "" {
		t.Fatalf("limitation link was not rolled back: eval_case_id=%q err=%v", rbDetail.EvalCaseID, err)
	}
}
