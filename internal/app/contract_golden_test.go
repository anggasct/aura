package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/operation"
)

func TestContractManifestGoldenMatchesLiveDefinitions(t *testing.T) {
	t.Parallel()
	goldenPath := filepath.Join("..", "..", "testdata", "golden", "app-contracts.json")
	raw, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden contract manifest: %v", err)
	}
	var manifest struct {
		SchemaVersion int `json:"schema_version"`
		Operations    []struct {
			ID       string `json:"id"`
			Exposure string `json:"exposure"`
			Params   []struct {
				Name     string   `json:"name"`
				Required bool     `json:"required"`
				Enum     []string `json:"enum"`
			} `json:"params"`
		} `json:"operations"`
		RESTEndpoints          []appchannel.RESTEndpointContract `json:"rest_endpoints"`
		WSFrames               appchannel.WSFramesContract       `json:"ws_frames"`
		ApprovalResolveActions []string                          `json:"approval_resolve_actions"`
		ErrorCodes             []string                          `json:"error_codes"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatalf("decode golden contract manifest: %v", err)
	}
	if manifest.SchemaVersion != 1 {
		t.Fatalf("schema_version = %d, want 1", manifest.SchemaVersion)
	}

	descriptors := make(map[string]operation.Descriptor, 256)
	for _, cat := range OperationCatalogs() {
		for i := range cat.Descriptors {
			descriptors[cat.Descriptors[i].ID] = cat.Descriptors[i]
		}
	}
	if len(manifest.Operations) != len(descriptors) {
		t.Fatalf("manifest operations = %d, live descriptors = %d; run make update-contracts", len(manifest.Operations), len(descriptors))
	}
	for _, op := range manifest.Operations {
		desc, ok := descriptors[op.ID]
		if !ok {
			t.Errorf("manifest operation %q not found in live OperationDescriptors()", op.ID)
			continue
		}
		if op.Exposure != string(desc.Exposure) {
			t.Errorf("operation %q exposure = %q, live = %q", op.ID, op.Exposure, desc.Exposure)
		}
		if len(op.Params) != len(desc.Params) {
			t.Errorf("operation %q params count = %d, live = %d", op.ID, len(op.Params), len(desc.Params))
		}
	}

	liveREST := appchannel.ContractRESTEndpoints()
	if len(manifest.RESTEndpoints) != len(liveREST) {
		t.Fatalf("manifest rest_endpoints = %d, live = %d; run make update-contracts", len(manifest.RESTEndpoints), len(liveREST))
	}
	liveApprovalActions := appchannel.ContractApprovalResolveActions()
	if !slices.Equal(manifest.ApprovalResolveActions, liveApprovalActions) {
		t.Fatalf("manifest approval_resolve_actions differ from live ContractApprovalResolveActions(); run make update-contracts")
	}
	liveCodes := appchannel.ContractErrorCodes()
	if !slices.Equal(manifest.ErrorCodes, liveCodes) {
		t.Fatalf("manifest error_codes differ from live ContractErrorCodes(); run make update-contracts")
	}
}
