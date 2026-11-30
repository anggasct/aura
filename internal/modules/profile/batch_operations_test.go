package profile_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/profile"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
)

func seedBatchFacts(t *testing.T, rig *opsRig, count int) []string {
	t.Helper()
	ctx := t.Context()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	ids := make([]string, 0, count)
	for i := range count {
		key := fmt.Sprintf("batch_key_%02d", i)
		val := fmt.Sprintf("batch_val_%02d", i)
		fact, err := rig.module.Service().SetFact(ctx, principal.OwnerID, "preference", key, val, nil, now.Add(time.Duration(i)*time.Second))
		if err != nil {
			t.Fatalf("SetFact %d: %v", i, err)
		}
		ids = append(ids, fact.ID)
	}
	return ids
}

func TestBatchDeleteAndRejectValidation(t *testing.T) {
	t.Parallel()
	rig := newOpsRig(t)
	ids := seedBatchFacts(t, rig, 2)

	tooMany := make([]string, 33)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("pf-%03d", i)
	}
	tooManyJSON, err := json.Marshal(map[string]any{"ids": tooMany})
	if err != nil {
		t.Fatalf("marshal tooMany: %v", err)
	}

	cases := []struct {
		name  string
		input string
	}{
		{"neither id nor ids", `{}`},
		{"empty ids", `{"ids":[]}`},
		{"both id and ids", fmt.Sprintf(`{"id":%q,"ids":[%q]}`, ids[0], ids[1])},
		{"both id and empty ids", fmt.Sprintf(`{"id":%q,"ids":[]}`, ids[0])},
		{"duplicate ids", fmt.Sprintf(`{"ids":[%q,%q]}`, ids[0], ids[0])},
		{"blank id in ids", fmt.Sprintf(`{"ids":[%q,"   "]}`, ids[0])},
		{"more than 32 ids", string(tooManyJSON)},
	}
	for _, opID := range []string{"profile.delete", "profile.reject"} {
		for _, tc := range cases {
			t.Run(opID+"/"+tc.name, func(t *testing.T) {
				if _, err := rig.invoke(t, operation.SurfaceCLI, opID, tc.input); !fault.HasCode(err, operation.ErrorCodeInputInvalid) {
					t.Fatalf("%s(%s) err = %v, want %s", opID, tc.input, err, operation.ErrorCodeInputInvalid)
				}
			})
		}
		t.Run(opID+"/partial missing fails atomically without mutating valid fact", func(t *testing.T) {
			raw := fmt.Sprintf(`{"ids":[%q,"pf-nonexistent"]}`, ids[0])
			var err error
			if opID == "profile.delete" {
				_, err = rig.apply(t, operation.SurfaceCLI, opID, raw)
			} else {
				_, err = rig.invoke(t, operation.SurfaceCLI, opID, raw)
			}
			if !fault.HasCode(err, profile.ErrorCodeProfileNotFound) {
				t.Fatalf("%s partial missing err = %v, want %s", opID, err, profile.ErrorCodeProfileNotFound)
			}
			got, err := rig.module.Service().GetFact(t.Context(), principal.OwnerID, ids[0])
			if err != nil || got.Status != profile.StatusActive {
				t.Fatalf("valid fact mutated on partial missing failure: %+v, %v", got, err)
			}
		})
	}
}

func TestBatchDeleteAndRejectSingleApprovalCardAndAtomicCommit(t *testing.T) {
	t.Parallel()

	t.Run("batch delete raises one approval card for 5 facts and short-circuits when already deleted", func(t *testing.T) {
		t.Parallel()
		var prompts []string
		rig := newOpsRigAnswering(t, func(_ context.Context, prompt *toolbroker.ApprovalPrompt) (bool, error) {
			prompts = append(prompts, prompt.Arguments)
			return true, nil
		})
		ids := seedBatchFacts(t, rig, 5)
		input, err := json.Marshal(map[string]any{"ids": ids})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}

		outcome := rig.tool("profile.delete", string(input))
		if outcome.Err != nil {
			t.Fatalf("profile.delete batch: %v", outcome.Err)
		}
		if len(prompts) != 1 {
			t.Fatalf("approval cards = %d, want 1", len(prompts))
		}
		for _, id := range ids {
			if !strings.Contains(prompts[0], id) {
				t.Errorf("approval card missing fact %s:\n%s", id, prompts[0])
			}
			got, err := rig.module.Service().GetFact(t.Context(), principal.OwnerID, id)
			if err != nil || got.Status != profile.StatusDeleted {
				t.Fatalf("fact %s = %+v, %v; want deleted", id, got, err)
			}
		}

		second := rig.tool("profile.delete", string(input))
		if second.Err != nil {
			t.Fatalf("second profile.delete batch: %v", second.Err)
		}
		if len(prompts) != 1 {
			t.Fatalf("second empty batch raised %d cards, want 0 additional", len(prompts)-1)
		}
	})

	t.Run("batch reject raises one approval card for 5 facts and short-circuits when already rejected", func(t *testing.T) {
		t.Parallel()
		var prompts []string
		rig := newOpsRigAnswering(t, func(_ context.Context, prompt *toolbroker.ApprovalPrompt) (bool, error) {
			prompts = append(prompts, prompt.Arguments)
			return true, nil
		})
		ids := seedBatchFacts(t, rig, 5)
		input, err := json.Marshal(map[string]any{"ids": ids})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}

		outcome := rig.tool("profile.reject", string(input))
		if outcome.Err != nil {
			t.Fatalf("profile.reject batch: %v", outcome.Err)
		}
		if len(prompts) != 1 {
			t.Fatalf("approval cards = %d, want 1", len(prompts))
		}
		for _, id := range ids {
			if !strings.Contains(prompts[0], id) {
				t.Errorf("approval card missing fact %s:\n%s", id, prompts[0])
			}
			got, err := rig.module.Service().GetFact(t.Context(), principal.OwnerID, id)
			if err != nil || got.Status != profile.StatusRejected {
				t.Fatalf("fact %s = %+v, %v; want rejected", id, got, err)
			}
		}

		second := rig.tool("profile.reject", string(input))
		if second.Err != nil {
			t.Fatalf("second profile.reject batch: %v", second.Err)
		}
		if len(prompts) != 1 {
			t.Fatalf("second empty batch raised %d cards, want 0 additional", len(prompts)-1)
		}
	})
}

func TestBatchDeleteAndRejectStaleDigestRefusesAtomically(t *testing.T) {
	t.Parallel()
	for _, opID := range []string{"profile.delete", "profile.reject"} {
		t.Run(opID, func(t *testing.T) {
			t.Parallel()
			var rig *opsRig
			var ids []string
			rig = newOpsRigAnswering(t, func(ctx context.Context, _ *toolbroker.ApprovalPrompt) (bool, error) {
				return true, rig.module.Service().DeleteFact(ctx, principal.OwnerID, ids[1], time.Now().UTC())
			})
			ids = seedBatchFacts(t, rig, 2)
			input, err := json.Marshal(map[string]any{"ids": ids})
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			outcome := rig.tool(opID, string(input))
			if outcome.Class != toolbroker.ResultExecutionFailed || outcome.Err == nil || !strings.Contains(outcome.Err.Error(), string(operation.ErrorCodePreviewStale)) {
				t.Fatalf("tool(%s) stale outcome = %+v, want %s", opID, outcome, operation.ErrorCodePreviewStale)
			}
			first, err := rig.module.Service().GetFact(t.Context(), principal.OwnerID, ids[0])
			if err != nil || first.Status != profile.StatusActive {
				t.Fatalf("first fact mutated on stale digest: %+v, %v", first, err)
			}
		})
	}
}

func TestBatchRejectRunsDirectlyOnCLIAndChat(t *testing.T) {
	t.Parallel()
	for _, surface := range []operation.Surface{operation.SurfaceCLI, operation.SurfaceChat} {
		t.Run(string(surface), func(t *testing.T) {
			t.Parallel()
			rig := newOpsRig(t)
			ids := seedBatchFacts(t, rig, 3)
			input, err := json.Marshal(map[string]any{"ids": ids})
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			preview, err := rig.Registry.Preview(t.Context(), "profile.reject", rig.call(surface, "profile.reject", string(input)))
			if err != nil {
				t.Fatalf("Preview(profile.reject): %v", err)
			}
			if !preview.Direct {
				t.Fatalf("Preview(profile.reject) on %s Direct = false, want true", surface)
			}
			res, err := rig.invoke(t, surface, "profile.reject", string(input))
			if err != nil {
				t.Fatalf("invoke(profile.reject) on %s: %v", surface, err)
			}
			sorted := slices.Clone(ids)
			slices.Sort(sorted)
			want := fmt.Sprintf("rejected %d facts: %s", len(sorted), strings.Join(sorted, ", "))
			if !strings.Contains(string(res.Data), want) {
				t.Fatalf("result = %s, want %q", res.Data, want)
			}
			for _, id := range ids {
				got, err := rig.module.Service().GetFact(t.Context(), principal.OwnerID, id)
				if err != nil || got.Status != profile.StatusRejected {
					t.Fatalf("fact %s = %+v, %v; want rejected", id, got, err)
				}
			}
		})
	}
}

func seedOversizedBatchFacts(t *testing.T, rig *opsRig, count int) []string {
	t.Helper()
	ctx := t.Context()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	ids := make([]string, 0, count)
	val := strings.Repeat("v", 280)
	for i := range count {
		key := fmt.Sprintf("overflow_key_%02d", i)
		fact, err := rig.module.Service().SetFact(ctx, principal.OwnerID, "preference", key, val, nil, now.Add(time.Duration(i)*time.Second))
		if err != nil {
			t.Fatalf("SetFact %d: %v", i, err)
		}
		ids = append(ids, fact.ID)
	}
	return ids
}

func TestBatchDeleteAndRejectApprovalDisplayOverflow(t *testing.T) {
	t.Parallel()
	cases := []struct {
		opID       string
		wantStatus string
	}{
		{opID: "profile.delete", wantStatus: profile.StatusDeleted},
		{opID: "profile.reject", wantStatus: profile.StatusRejected},
	}

	for _, tc := range cases {
		t.Run(tc.opID+"/refuses when full view disabled", func(t *testing.T) {
			t.Parallel()
			rig := newOpsRigWithFullView(t, nil, func(string) int { return 0 })
			ids := seedOversizedBatchFacts(t, rig, 5)
			input, err := json.Marshal(map[string]any{"ids": ids})
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}

			outcome := rig.tool(tc.opID, string(input))
			if outcome.Class != toolbroker.ResultApprovalDisplayTooLarge {
				t.Fatalf("outcome = %+v, want %s", outcome, toolbroker.ResultApprovalDisplayTooLarge)
			}
			if len(rig.Prompts()) != 0 {
				t.Fatalf("prompts = %d, want 0", len(rig.Prompts()))
			}
			for _, id := range ids {
				got, err := rig.module.Service().GetFact(t.Context(), principal.OwnerID, id)
				if err != nil || got.Status != profile.StatusActive {
					t.Fatalf("fact %s mutated on overflow refusal: %+v, %v", id, got, err)
				}
			}
		})

		t.Run(tc.opID+"/attaches full view and commits on approval", func(t *testing.T) {
			t.Parallel()
			rig := newOpsRigWithFullView(t, nil, func(string) int { return tools.ApprovalFullViewLimit })
			ids := seedOversizedBatchFacts(t, rig, 5)
			input, err := json.Marshal(map[string]any{"ids": ids})
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}

			outcome := rig.tool(tc.opID, string(input))
			if outcome.Class != toolbroker.ResultOK || outcome.Err != nil {
				t.Fatalf("outcome = %+v, want OK", outcome)
			}
			prompts := rig.Prompts()
			if len(prompts) != 1 {
				t.Fatalf("prompts = %d, want 1", len(prompts))
			}
			p := prompts[0]
			if !p.FullViewRequired {
				t.Fatalf("FullViewRequired = false, want true")
			}
			if len(p.Arguments) > tools.ApprovalDisplayLimit || !strings.HasSuffix(p.Arguments, "...[see full view]") {
				t.Fatalf("summary = %q (len=%d), want <= %d bytes ending with full-view marker", p.Arguments, len(p.Arguments), tools.ApprovalDisplayLimit)
			}
			if len(p.FullArguments) <= tools.ApprovalDisplayLimit || len(p.FullArguments) > tools.ApprovalFullViewLimit {
				t.Fatalf("len(FullArguments) = %d, want (%d, %d]", len(p.FullArguments), tools.ApprovalDisplayLimit, tools.ApprovalFullViewLimit)
			}
			if len(p.ArgumentsDigest) != 64 {
				t.Fatalf("len(ArgumentsDigest) = %d, want 64", len(p.ArgumentsDigest))
			}
			for _, id := range ids {
				if !strings.Contains(p.FullArguments, id) {
					t.Errorf("FullArguments missing fact %s", id)
				}
				got, err := rig.module.Service().GetFact(t.Context(), principal.OwnerID, id)
				if err != nil || got.Status != tc.wantStatus {
					t.Fatalf("fact %s = %+v, %v; want %s", id, got, err, tc.wantStatus)
				}
			}
		})
	}
}
