package nodeclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	GroupName = "node"

	opPair            = "node.pair"
	opRun             = "node.run"
	opStatus          = "node.status"
	opActionsValidate = "node.actions.validate"
)

func fieldsOutput(names ...string) operation.Output {
	fields := make([]operation.OutputField, 0, len(names))
	for _, name := range names {
		fields = append(fields, operation.OutputField{Name: name})
	}
	return operation.Output{Kind: operation.OutputRecord, Fields: fields}
}

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Run the desktop device node companion on this machine",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:       opPair,
				Summary:  "Pair this desktop machine as an Aura device node",
				Exposure: operation.ExposureHost,
				Risk:     operation.RiskTrustGrant,
				Commit:   operation.CommitNone,
				Params: []operation.Param{
					{Name: "uri", Kind: operation.KindString, Summary: "aura://pair URI from the server", Required: true, MinLength: 10, MaxLength: 2048},
					{Name: "credentials", Kind: operation.KindPath, Summary: "optional credentials output path"},
				},
				Output: fieldsOutput("server_url", "fingerprint", "verified"),
			},
			{
				ID:          opRun,
				Summary:     "Run the desktop node companion daemon and serve approved actions",
				Exposure:    operation.ExposureHost,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitNone,
				LongRunning: true,
				Params: []operation.Param{
					{Name: "actions", Kind: operation.KindPath, Summary: "path to 0600 actions.yaml"},
					{Name: "credentials", Kind: operation.KindPath, Summary: "optional credentials file path"},
				},
				Output: fieldsOutput("status"),
			},
			{
				ID:       opStatus,
				Summary:  "Show local desktop node companion pairing status",
				Exposure: operation.ExposureHost,
				Risk:     operation.RiskRead,
				Commit:   operation.CommitNone,
				Params: []operation.Param{
					{Name: "credentials", Kind: operation.KindPath, Summary: "optional credentials file path"},
				},
				Output: fieldsOutput("paired", "server_url", "device_id", "fingerprint"),
			},
			{
				ID:       opActionsValidate,
				Summary:  "Validate a desktop node actions.yaml file",
				Exposure: operation.ExposureHost,
				Risk:     operation.RiskRead,
				Commit:   operation.CommitNone,
				Params: []operation.Param{
					{Name: "path", Kind: operation.KindPath, Summary: "path to actions.yaml", Required: true, Position: 1},
				},
				Output: fieldsOutput("valid", "action_count"),
			},
		},
	}
}

func Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: opPair, Handle: handleNodePair},
		{ID: opRun, Handle: handleNodeRun},
		{ID: opStatus, Handle: handleNodeStatus},
		{ID: opActionsValidate, Handle: handleNodeActionsValidate},
	}
}

func resolveCredsPath(raw string) (string, error) {
	if s := strings.TrimSpace(raw); s != "" {
		return s, nil
	}
	return DefaultCredentialsPath()
}

func handleNodePair(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		URI         string `json:"uri"`
		Credentials string `json:"credentials"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, newErr(ErrorCodeInvalidArgument, "invalid pair input")
	}
	parsed, err := ParsePairURI(in.URI)
	if err != nil {
		return operation.Result{}, err
	}
	pubB64, err := VerifyServerIdentity(ctx, nil, parsed.BaseURL, parsed.Fingerprint)
	if err != nil {
		return operation.Result{}, err
	}
	creds, err := CompletePairing(ctx, nil, parsed, pubB64)
	if err != nil {
		return operation.Result{}, err
	}
	credPath, err := resolveCredsPath(in.Credentials)
	if err != nil {
		return operation.Result{}, err
	}
	if err := SaveCredentials(credPath, creds); err != nil {
		return operation.Result{}, err
	}
	raw, err := json.Marshal(struct {
		ServerURL   string `json:"server_url"`
		Fingerprint string `json:"fingerprint"`
		DeviceID    string `json:"device_id"`
		Verified    bool   `json:"verified"`
	}{
		ServerURL:   creds.ServerURL,
		Fingerprint: creds.Fingerprint,
		DeviceID:    creds.DeviceID,
		Verified:    true,
	})
	if err != nil {
		return operation.Result{}, fmt.Errorf("encode pair output: %w", err)
	}
	return operation.Result{Data: raw}, nil
}

func handleNodeRun(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Actions     string `json:"actions"`
		Credentials string `json:"credentials"`
	}
	_ = json.Unmarshal(call.Input, &in)
	credPath, err := resolveCredsPath(in.Credentials)
	if err != nil {
		return operation.Result{}, err
	}
	creds, err := LoadCredentials(credPath)
	if err != nil {
		return operation.Result{}, err
	}
	var actions *ActionsFile
	if strings.TrimSpace(in.Actions) != "" {
		actions, err = LoadActions(in.Actions)
		if err != nil {
			return operation.Result{}, err
		}
	}
	runner := &Runner{Creds: creds, Actions: actions}
	if err := runner.RunOnce(ctx); err != nil {
		return operation.Result{}, err
	}
	return operation.Result{Data: json.RawMessage(`{"status":"stopped"}`)}, nil
}

func handleNodeStatus(_ context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Credentials string `json:"credentials"`
	}
	_ = json.Unmarshal(call.Input, &in)
	credPath, err := resolveCredsPath(in.Credentials)
	if err != nil {
		return operation.Result{}, err
	}
	creds, err := LoadCredentials(credPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return operation.Result{Data: json.RawMessage(`{"paired":false,"server_url":"","device_id":"","fingerprint":""}`)}, nil
		}
		return operation.Result{}, err
	}
	raw, err := json.Marshal(struct {
		Paired      bool   `json:"paired"`
		ServerURL   string `json:"server_url"`
		DeviceID    string `json:"device_id"`
		Fingerprint string `json:"fingerprint"`
	}{
		Paired:      creds.DeviceID != "" && creds.BearerToken != "",
		ServerURL:   creds.ServerURL,
		DeviceID:    creds.DeviceID,
		Fingerprint: creds.Fingerprint,
	})
	if err != nil {
		return operation.Result{}, fmt.Errorf("encode node status: %w", err)
	}
	return operation.Result{Data: raw}, nil
}

func handleNodeActionsValidate(_ context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, newErr(ErrorCodeInvalidArgument, "invalid actions validate input")
	}
	cfg, err := LoadActions(in.Path)
	if err != nil {
		return operation.Result{}, err
	}
	raw, err := json.Marshal(struct {
		Valid       bool `json:"valid"`
		ActionCount int  `json:"action_count"`
	}{
		Valid:       true,
		ActionCount: len(cfg.Actions),
	})
	if err != nil {
		return operation.Result{}, fmt.Errorf("encode actions validate output: %w", err)
	}
	return operation.Result{Data: raw}, nil
}
