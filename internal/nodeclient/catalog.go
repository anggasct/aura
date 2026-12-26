package nodeclient

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/anggasct/aura/internal/platform/appdevice"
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

func roleEnumValues() []operation.EnumValue {
	return []operation.EnumValue{
		{Value: appdevice.RoleCompanion},
		{Value: appdevice.RoleExecutor},
		{Value: appdevice.RoleStandalone},
	}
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
				Summary:  "Pair this machine as an Aura device node",
				Exposure: operation.ExposureHost,
				Risk:     operation.RiskTrustGrant,
				Commit:   operation.CommitNone,
				Params: []operation.Param{
					{Name: "uri", Kind: operation.KindString, Summary: "aura://pair URI from the server", Required: true, MinLength: 10, MaxLength: 2048},
					{Name: "role", Kind: operation.KindEnum, Summary: "device role (companion, executor, or standalone)", Enum: roleEnumValues()},
					{Name: "workspace", Kind: operation.KindStrings, Summary: "workspace root in alias=path format"},
					{Name: "mesh", Kind: operation.KindBoolean, Summary: "enroll as E2EE mesh standby peer (requires standalone role)"},
					{Name: "config", Kind: operation.KindPath, Summary: "optional node.json output path"},
					{Name: "credentials", Kind: operation.KindPath, Summary: "optional credentials output path"},
				},
				Output: fieldsOutput("server_url", "fingerprint", "device_id", "role", "verified"),
			},
			{
				ID:          opRun,
				Summary:     "Run the outbound node daemon with heartbeat lease and reconnect",
				Exposure:    operation.ExposureHost,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitNone,
				LongRunning: true,
				Params: []operation.Param{
					{Name: "config", Kind: operation.KindPath, Summary: "path to 0600 node.json"},
					{Name: "role", Kind: operation.KindEnum, Summary: "override device role (companion, executor, or standalone)", Enum: roleEnumValues()},
					{Name: "actions", Kind: operation.KindPath, Summary: "path to 0600 actions.yaml"},
					{Name: "credentials", Kind: operation.KindPath, Summary: "optional credentials file path"},
				},
				Output: fieldsOutput("status"),
			},
			{
				ID:       opStatus,
				Summary:  "Show local device node pairing, role, and containment posture",
				Exposure: operation.ExposureHost,
				Risk:     operation.RiskRead,
				Commit:   operation.CommitNone,
				Params: []operation.Param{
					{Name: "config", Kind: operation.KindPath, Summary: "optional node.json file path"},
					{Name: "credentials", Kind: operation.KindPath, Summary: "optional credentials file path"},
				},
				Output: fieldsOutput("paired", "role", "server_url", "device_id", "fingerprint", "sandbox_posture", "containment", "containment_reason", "containment_at", "workspaces"),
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
	if s := cmp.Or(strings.TrimSpace(raw), strings.TrimSpace(os.Getenv("AURA_NODE_CREDENTIALS_PATH"))); s != "" {
		return s, nil
	}
	return DefaultCredentialsPath()
}

func resolveNodeConfigPath(raw string) (string, error) {
	if s := cmp.Or(strings.TrimSpace(raw), strings.TrimSpace(os.Getenv("AURA_NODE_CONFIG_PATH"))); s != "" {
		return s, nil
	}
	return DefaultNodeConfigPath()
}

func generateMeshEnrollRequest(credPath, hostName string) (*appdevice.MeshEnrollRequest, error) {
	meshKeyPath := filepath.Join(filepath.Dir(filepath.Clean(credPath)), "node-mesh-identity.json")
	keys, err := LoadOrCreateMeshIdentity(meshKeyPath)
	if err != nil {
		return nil, err
	}
	return &appdevice.MeshEnrollRequest{
		NodeID:       keys.NodeID,
		NodeName:     hostName,
		MeshRole:     appdevice.MeshRoleStandby,
		SigAlg:       keys.SigAlg,
		PubKeySigB64: keys.SigPubB64,
		KEMAlg:       keys.KEMAlg,
		PubKeyKEMB64: keys.KEMPubB64,
	}, nil
}

func handleNodePair(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		URI         string   `json:"uri"`
		Role        string   `json:"role"`
		Workspace   []string `json:"workspace"`
		Mesh        bool     `json:"mesh"`
		Config      string   `json:"config"`
		Credentials string   `json:"credentials"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, newErr(ErrorCodeInvalidArgument, "invalid pair input")
	}
	parsed, err := ParsePairURI(in.URI)
	if err != nil {
		return operation.Result{}, err
	}
	role := strings.ToLower(strings.TrimSpace(in.Role))
	if role == "" {
		role = parsed.Role
	}
	if role == "" {
		role = appdevice.RoleCompanion
	}
	if _, rErr := appdevice.ValidateDeviceRole(role); rErr != nil {
		return operation.Result{}, newErr(ErrorCodeInvalidArgument, rErr.Error())
	}
	workspaces := make([]WorkspaceConfig, 0, len(in.Workspace))
	for _, wsRaw := range in.Workspace {
		ws, wsErr := ParseWorkspaceSpec(wsRaw)
		if wsErr != nil {
			return operation.Result{}, wsErr
		}
		workspaces = append(workspaces, ws)
	}
	verified, err := VerifyServerIdentityDetailed(ctx, nil, parsed.BaseURL, parsed.Fingerprint)
	if err != nil {
		return operation.Result{}, err
	}
	hostName, _ := os.Hostname()
	if strings.TrimSpace(hostName) == "" {
		hostName = "Aura Desktop Node"
	}
	credPath, err := resolveCredsPath(in.Credentials)
	if err != nil {
		return operation.Result{}, err
	}
	var meshEnroll *appdevice.MeshEnrollRequest
	if in.Mesh || parsed.IncludeMesh {
		if role != appdevice.RoleStandalone {
			return operation.Result{}, newErr(ErrorCodeInvalidArgument, "--mesh requires --role standalone")
		}
		meshEnroll, err = generateMeshEnrollRequest(credPath, hostName)
		if err != nil {
			return operation.Result{}, err
		}
	}
	creds, err := CompletePairingWithOptions(ctx, nil, parsed, verified.PublicKeyEd25519, &PairOptions{
		DeviceName:     hostName,
		Role:           role,
		MeshEnroll:     meshEnroll,
		ServerAPILevel: verified.APILevel,
		OnMatchNumber: func(matchNumber, _ string) {
			_, _ = fmt.Fprintf(os.Stderr, "Match number: %s\nWaiting for owner approval on your computer or phone...\n", matchNumber)
		},
	})
	if err != nil {
		return operation.Result{}, err
	}
	if err := SaveCredentials(credPath, creds); err != nil {
		return operation.Result{}, err
	}
	cfgPath, err := resolveNodeConfigPath(in.Config)
	if err != nil {
		return operation.Result{}, err
	}
	nodeCfg := &NodeConfig{
		Role:               role,
		RemoteExecEnabled:  role == appdevice.RoleExecutor,
		MeshNodeID:         creds.MeshNodeID,
		MaxConcurrentTasks: DefaultMaxConcurrentTasks,
		Workspaces:         workspaces,
	}
	if role == appdevice.RoleExecutor {
		nodeCfg.Capabilities = DefaultRemoteExecCapabilities()
	}
	if err := SaveNodeConfig(cfgPath, nodeCfg); err != nil {
		return operation.Result{}, err
	}
	raw, err := json.Marshal(struct {
		ServerURL   string `json:"server_url"`
		Fingerprint string `json:"fingerprint"`
		DeviceID    string `json:"device_id"`
		Role        string `json:"role"`
		Verified    bool   `json:"verified"`
	}{
		ServerURL:   creds.ServerURL,
		Fingerprint: creds.Fingerprint,
		DeviceID:    creds.DeviceID,
		Role:        role,
		Verified:    true,
	})
	if err != nil {
		return operation.Result{}, fmt.Errorf("encode pair output: %w", err)
	}
	return operation.Result{Data: raw}, nil
}

func handleNodeRun(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Config      string `json:"config"`
		Role        string `json:"role"`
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
	var nodeCfg *NodeConfig
	var cfgPath string
	if explicitPath := cmp.Or(strings.TrimSpace(in.Config), strings.TrimSpace(os.Getenv("AURA_NODE_CONFIG_PATH"))); explicitPath != "" {
		cfgPath = explicitPath
		nodeCfg, err = LoadNodeConfig(explicitPath)
		if err != nil {
			return operation.Result{}, err
		}
	} else if defaultCfgPath, pErr := DefaultNodeConfigPath(); pErr == nil {
		cfgPath = defaultCfgPath
		loaded, lErr := LoadNodeConfig(defaultCfgPath)
		if lErr == nil {
			nodeCfg = loaded
		} else if !errors.Is(lErr, os.ErrNotExist) {
			return operation.Result{}, lErr
		}
	}
	if role := strings.ToLower(strings.TrimSpace(in.Role)); role != "" {
		if _, rErr := appdevice.ValidateDeviceRole(role); rErr != nil {
			return operation.Result{}, newErr(ErrorCodeInvalidArgument, rErr.Error())
		}
		if nodeCfg == nil {
			nodeCfg = &NodeConfig{MaxConcurrentTasks: DefaultMaxConcurrentTasks}
		}
		nodeCfg.Role = role
		if role == appdevice.RoleExecutor {
			nodeCfg.RemoteExecEnabled = true
			if len(nodeCfg.Capabilities) == 0 {
				nodeCfg.Capabilities = DefaultRemoteExecCapabilities()
			}
		}
	}
	var actions *ActionsFile
	if strings.TrimSpace(in.Actions) != "" {
		actions, err = LoadActions(in.Actions)
		if err != nil {
			return operation.Result{}, err
		}
	}
	runner := &Runner{Creds: creds, Config: nodeCfg, ConfigPath: cfgPath, Actions: actions}
	if err := runner.Run(ctx); err != nil {
		return operation.Result{}, err
	}
	return operation.Result{Data: json.RawMessage(`{"status":"stopped"}`)}, nil
}

func handleNodeStatus(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Config      string `json:"config"`
		Credentials string `json:"credentials"`
	}
	_ = json.Unmarshal(call.Input, &in)
	credPath, err := resolveCredsPath(in.Credentials)
	if err != nil {
		return operation.Result{}, err
	}
	var nodeCfg *NodeConfig
	if explicitPath := cmp.Or(strings.TrimSpace(in.Config), strings.TrimSpace(os.Getenv("AURA_NODE_CONFIG_PATH"))); explicitPath != "" {
		nodeCfg, err = LoadNodeConfig(explicitPath)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return operation.Result{}, err
		}
	} else if defaultCfgPath, pErr := DefaultNodeConfigPath(); pErr == nil {
		loaded, lErr := LoadNodeConfig(defaultCfgPath)
		if lErr == nil {
			nodeCfg = loaded
		} else if !errors.Is(lErr, os.ErrNotExist) {
			return operation.Result{}, lErr
		}
	}
	workspaces := []WorkspaceConfig{}
	role := appdevice.RoleCompanion
	if nodeCfg != nil {
		if nodeCfg.Role != "" {
			role = nodeCfg.Role
		}
		if len(nodeCfg.Workspaces) > 0 {
			workspaces = nodeCfg.Workspaces
		}
	}
	containment := RunContainmentCanary(ctx)
	creds, err := LoadCredentials(credPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			raw, mErr := json.Marshal(struct {
				Paired            bool              `json:"paired"`
				Role              string            `json:"role"`
				ServerURL         string            `json:"server_url"`
				DeviceID          string            `json:"device_id"`
				Fingerprint       string            `json:"fingerprint"`
				SandboxPosture    string            `json:"sandbox_posture"`
				Containment       string            `json:"containment"`
				ContainmentReason string            `json:"containment_reason,omitempty"`
				ContainmentAt     string            `json:"containment_at"`
				Workspaces        []WorkspaceConfig `json:"workspaces"`
			}{
				Paired:            false,
				Role:              role,
				SandboxPosture:    containment.SandboxPosture,
				Containment:       containment.Containment,
				ContainmentReason: containment.Reason,
				ContainmentAt:     containment.CheckedAt,
				Workspaces:        workspaces,
			})
			if mErr != nil {
				return operation.Result{}, fmt.Errorf("encode node status: %w", mErr)
			}
			return operation.Result{Data: raw}, nil
		}
		return operation.Result{}, err
	}
	if creds.Role != "" && (nodeCfg == nil || nodeCfg.Role == "") {
		role = creds.Role
	}
	raw, err := json.Marshal(struct {
		Paired            bool              `json:"paired"`
		Role              string            `json:"role"`
		ServerURL         string            `json:"server_url"`
		DeviceID          string            `json:"device_id"`
		Fingerprint       string            `json:"fingerprint"`
		SandboxPosture    string            `json:"sandbox_posture"`
		Containment       string            `json:"containment"`
		ContainmentReason string            `json:"containment_reason,omitempty"`
		ContainmentAt     string            `json:"containment_at"`
		Workspaces        []WorkspaceConfig `json:"workspaces"`
	}{
		Paired:            creds.DeviceID != "" && creds.BearerToken != "",
		Role:              role,
		ServerURL:         creds.ServerURL,
		DeviceID:          creds.DeviceID,
		Fingerprint:       creds.Fingerprint,
		SandboxPosture:    containment.SandboxPosture,
		Containment:       containment.Containment,
		ContainmentReason: containment.Reason,
		ContainmentAt:     containment.CheckedAt,
		Workspaces:        workspaces,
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
