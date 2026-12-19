package operation_test

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
)

func typedChatCaller() *operation.Caller {
	return &operation.Caller{
		Surface:     operation.SurfaceChat,
		PrincipalID: operationtest.OwnerID,
		Class:       principal.ClassOwner,
		SessionID:   operationtest.SessionID,
		AgentID:     operationtest.AgentID,
		Channel:     "app",
		Direct:      true,
	}
}

func TestChatCatalogProjectsChatOperationsWithTheirSafetyFlags(t *testing.T) {
	_, chat := chatRig(t)
	groups := chat.Catalog()
	if len(groups) != 1 || groups[0].Name != operationtest.Group || groups[0].Summary != "stub operations for tests" {
		t.Fatalf("groups = %+v", groups)
	}
	byID := map[string]operation.ChatOperation{}
	for _, op := range groups[0].Operations {
		byID[op.ID] = op
	}
	if _, exposed := byID[operationtest.Host]; exposed {
		t.Fatal("a host operation must never reach the chat catalog")
	}
	tests := []struct {
		id      string
		unlock  bool
		preview bool
		risk    operation.Risk
	}{
		{operationtest.Read, false, false, operation.RiskRead},
		{operationtest.Change, false, false, operation.RiskChange},
		{operationtest.Fresh, true, false, operation.RiskChange},
		{operationtest.Grant, true, false, operation.RiskTrustGrant},
		{operationtest.Delete, true, true, operation.RiskDestructive},
	}
	for _, tt := range tests {
		t.Run(tt.id, func(t *testing.T) {
			op, ok := byID[tt.id]
			if !ok {
				t.Fatalf("%s missing from the catalog", tt.id)
			}
			if op.UnlockRequired != tt.unlock || op.Preview != tt.preview || op.Risk != tt.risk {
				t.Errorf("op = %+v", op)
			}
			if op.Command != "/stub "+op.Verb || len(op.Params) != 1 || op.Params[0].Name != "subject" || op.Params[0].Position != 1 || op.Params[0].Flag != "" {
				t.Errorf("projection = %+v", op)
			}
		})
	}
	ids := make([]string, 0, len(groups[0].Operations))
	for _, op := range groups[0].Operations {
		ids = append(ids, op.ID)
	}
	if !slices.IsSorted(ids) {
		t.Errorf("operations are not sorted: %v", ids)
	}
}

func TestChatOperationRefusesUnknownAndHostOperations(t *testing.T) {
	_, chat := chatRig(t)
	if _, err := chat.Operation("stub.missing"); !fault.HasCode(err, operation.ErrorCodeUnknown) {
		t.Errorf("unknown err = %v", err)
	}
	if _, err := chat.Operation(operationtest.Host); !fault.HasCode(err, operation.ErrorCodeNotExposed) {
		t.Errorf("host err = %v", err)
	}
	if _, err := chat.Preview(t.Context(), &operation.Caller{Surface: operation.SurfaceCLI}, operationtest.Read, nil); !fault.HasCode(err, operation.ErrorCodeInvalidArgument) {
		t.Errorf("cli caller err = %v", err)
	}
}

func TestChatPreviewSynthesizesADigestForOperationsWithoutAPreview(t *testing.T) {
	_, chat := chatRig(t)
	preview, err := chat.Preview(t.Context(), typedChatCaller(), operationtest.Grant, json.RawMessage(`{"subject":"key-1"}`))
	if err != nil {
		t.Fatalf("Preview: %v", err)
	}
	if preview.RequestDigest == "" || preview.PreviewDigest != preview.RequestDigest || !preview.UnlockRequired {
		t.Errorf("preview = %+v", preview)
	}
	if len(preview.Lines) < 2 || preview.Lines[0] != operationtest.DefaultNote || preview.Lines[1] != "subject: key-1" {
		t.Errorf("lines = %v", preview.Lines)
	}
}

func TestChatExecuteRunsAConfirmedPreviewAndRefusesAStaleOne(t *testing.T) {
	rig, chat := chatRig(t)
	ctx := t.Context()
	input := json.RawMessage(`{"subject":"set1"}`)
	preview, err := chat.Preview(ctx, typedChatCaller(), operationtest.Delete, input)
	if err != nil {
		t.Fatalf("Preview: %v", err)
	}
	other, err := chat.Preview(ctx, typedChatCaller(), operationtest.Delete, json.RawMessage(`{"subject":"set2"}`))
	if err != nil {
		t.Fatalf("Preview: %v", err)
	}
	if len(preview.PreviewDigest) != 64 || preview.PreviewDigest == other.PreviewDigest || preview.RequestDigest == "" || preview.Empty {
		t.Fatalf("preview = %+v other = %+v", preview, other)
	}
	if _, err := chat.Execute(ctx, &operation.ChatExecution{Caller: *typedChatCaller(), OperationID: operationtest.Delete, Input: input}); !fault.HasCode(err, operation.ErrorCodeConfirmation) {
		t.Fatalf("unconfirmed err = %v", err)
	}
	if _, err := chat.Confirm(ctx, typedChatCaller(), operationtest.Delete, input, other.PreviewDigest); !fault.HasCode(err, operation.ErrorCodePreviewStale) {
		t.Fatalf("stale err = %v", err)
	}
	if rig.Stubs.Handled(operationtest.Delete) != 0 {
		t.Fatal("a refused confirmation must not run the handler")
	}
	confirmed, err := chat.Confirm(ctx, typedChatCaller(), operationtest.Delete, input, preview.PreviewDigest)
	if err != nil {
		t.Fatalf("Confirm: %v", err)
	}
	result, err := chat.Execute(ctx, &operation.ChatExecution{
		Caller: *typedChatCaller(), OperationID: operationtest.Delete, Input: input, IdempotencyKey: "app-op-1", Confirmed: &confirmed,
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !result.Performed || result.RequestDigest != preview.RequestDigest || rig.Stubs.Handled(operationtest.Delete) != 1 {
		t.Errorf("result = %+v handled=%d", result, rig.Stubs.Handled(operationtest.Delete))
	}
	var data struct {
		Done      bool   `json:"done"`
		Operation string `json:"operation"`
	}
	if err := json.Unmarshal(result.Data, &data); err != nil || !data.Done || data.Operation != operationtest.Delete {
		t.Errorf("data = %s (%v)", result.Data, err)
	}
}

func TestChatExecuteRunsDirectOperationsWithoutAPreview(t *testing.T) {
	rig, chat := chatRig(t)
	result, err := chat.Execute(t.Context(), &operation.ChatExecution{
		Caller: *typedChatCaller(), OperationID: operationtest.Read, Input: json.RawMessage(`{"subject":"notes"}`),
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !result.Performed || len(result.Lines) == 0 || rig.Stubs.Handled(operationtest.Read) != 1 {
		t.Errorf("result = %+v", result)
	}
	if _, err := chat.Execute(t.Context(), &operation.ChatExecution{
		Caller: *typedChatCaller(), OperationID: operationtest.Read, Input: json.RawMessage(`{"subject":""}`),
	}); !fault.HasCode(err, operation.ErrorCodeInputInvalid) {
		t.Errorf("invalid input err = %v", err)
	}
}
