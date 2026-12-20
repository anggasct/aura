package mcpserver

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	workspaceops "github.com/anggasct/aura/internal/platform/workspace/ops"
)

type stubProjectsResources struct {
	payload json.RawMessage
}

func (s stubProjectsResources) ReadResource(_ context.Context, uri string, _ *operation.Caller) (json.RawMessage, error) {
	if uri == ResourceURIProjects {
		return s.payload, nil
	}
	return json.RawMessage(`{}`), nil
}

func TestMCPProjectsReadOnlyPolicy(t *testing.T) {
	t.Parallel()

	listDesc := &operation.Descriptor{
		ID:       workspaceops.OpProjectsList,
		Exposure: operation.ExposureOwner,
		Risk:     operation.RiskRead,
	}
	if reason := OperationForbiddenReason(listDesc); reason != "" {
		t.Fatalf("projects.list forbidden reason = %q, want empty", reason)
	}

	cat := workspaceops.ProjectsCatalog()
	for i := range cat.Descriptors {
		desc := &cat.Descriptors[i]
		if desc.ID == workspaceops.OpProjectsList {
			continue
		}
		if reason := OperationForbiddenReason(desc); reason == "" {
			t.Errorf("mutating project op %q was not forbidden over MCP", desc.ID)
		}
	}

	srv, err := New(&Options{
		Config: Config{
			Enabled:              true,
			AllowOperations:      []string{workspaceops.OpProjectsList},
			MaxRequestsPerMinute: 60,
		},
		Descriptors: cat.Descriptors,
		Resources:   stubProjectsResources{payload: json.RawMessage(`{"projects":[{"id":"prj-1","slug":"alpha","name":"Alpha"}]}`)},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ownerCall := &CallContext{
		Caller:        operation.Caller{PrincipalID: principal.OwnerID, Class: principal.ClassOwner, Surface: operation.SurfaceCLI},
		Scopes:        []string{ScopeRead},
		EnforceScopes: true,
	}
	resp, ok := srv.HandleRPC(t.Context(), &RPCRequest{
		JSONRPC: "2.0",
		ID:      json.RawMessage(`1`),
		Method:  "resources/read",
		Params:  json.RawMessage(`{"uri":"aura://projects"}`),
	}, ownerCall)
	if !ok || resp == nil || resp.Error != nil {
		t.Fatalf("resources/read aura://projects error = %+v", resp)
	}
	raw, err := json.Marshal(resp.Result)
	if err != nil {
		t.Fatalf("Marshal result: %v", err)
	}
	if !strings.Contains(string(raw), "prj-1") {
		t.Fatalf("resources/read result = %s, want prj-1", raw)
	}

	nonOwnerCall := &CallContext{
		Caller:        operation.Caller{PrincipalID: "guest-1", Class: principal.ClassTrusted, Surface: operation.SurfaceChat},
		Scopes:        []string{ScopeRead},
		EnforceScopes: true,
	}
	denied, ok := srv.HandleRPC(t.Context(), &RPCRequest{
		JSONRPC: "2.0",
		ID:      json.RawMessage(`2`),
		Method:  "resources/read",
		Params:  json.RawMessage(`{"uri":"aura://projects"}`),
	}, nonOwnerCall)
	if !ok || denied == nil || denied.Error == nil {
		t.Fatalf("non-owner resources/read aura://projects unexpectedly succeeded: %+v", denied)
	}
}
