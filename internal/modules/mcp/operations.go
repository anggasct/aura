package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/anggasct/aura/internal/platform/operation"
)

const restartNotice = "takes effect at the next server start"

type OperationDeps struct {
	Servers  []ServerConfig
	Registry TrustRegistry
	Serve    operation.Handler
}

type Operations struct {
	servers  []ServerConfig
	registry TrustRegistry
	serveFn  operation.Handler
}

func NewOperations(deps *OperationDeps) (*Operations, error) {
	if deps == nil || deps.Registry == nil {
		return nil, Errorf(ErrConfigInvalid, "mcp operation deps need a trust registry")
	}
	return &Operations{
		servers:  slices.Clone(deps.Servers),
		registry: deps.Registry,
		serveFn:  deps.Serve,
	}, nil
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationList, Handle: o.list},
		{ID: operationTrustApprove, Handle: o.approve, Preview: o.previewApprove},
		{ID: operationTrustRevoke, Handle: o.revoke},
		{ID: OperationServe, Handle: o.serve},
	}
}

func (o *Operations) serve(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o.serveFn == nil {
		return operation.Result{}, moduleFailure(Errorf(ErrServerUnavailable, "mcp server is not configured"))
	}
	return o.serveFn(ctx, call)
}

func moduleFailure(err error) error {
	return operation.ModuleFailure[ErrorCode](err)
}

func findServer(servers []ServerConfig, name string) (*ServerConfig, bool) {
	for i := range servers {
		if servers[i].Name == name {
			return &servers[i], true
		}
	}
	return nil, false
}

func serverTarget(server *ServerConfig) string {
	if server.URL != "" {
		return server.URL
	}
	return strings.TrimSpace(server.Command)
}

func mcpApprovePreviewDigest(name string, state TrustState, configDigest, pendingToolDigest string) string {
	h := sha256.New()
	for _, part := range []string{name, string(state), configDigest, pendingToolDigest} {
		_, _ = fmt.Fprintf(h, "%d:%s\x00", len(part), part)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (o *Operations) previewState(ctx context.Context, server *ServerConfig) (review ServerReview, pendingDigest string, tools []string, err error) {
	review, err = ReviewServer(ctx, o.registry, server)
	if err != nil {
		return ServerReview{}, "", nil, err
	}
	tools = slices.Clone(review.Tools)
	record, err := o.registry.GetTrust(ctx, server.Name)
	if err == nil {
		if record.Decision == TrustDecisionPending {
			pendingDigest = record.Digest
			tools = slices.Sorted(slices.Values(record.Tools))
		}
	} else if !errors.Is(err, ErrTrustNotFound) {
		return ServerReview{}, "", nil, err
	}
	return review, pendingDigest, tools, nil
}

func (o *Operations) list(ctx context.Context, _ *operation.Call) (operation.Result, error) {
	reviews, err := ReviewServers(ctx, o.registry, o.servers)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := make([]map[string]any, 0, len(reviews))
	for i := range reviews {
		tools := strings.Join(reviews[i].Tools, ",")
		if tools == "" {
			tools = "-"
		}
		rows = append(rows, map[string]any{
			"name":          reviews[i].Name,
			"transport":     reviews[i].Transport,
			"state":         string(reviews[i].State),
			"digest_prefix": reviews[i].DigestPrefix(),
			"tools":         tools,
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (o *Operations) previewApprove(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var in struct {
		Server string `json:"server"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Preview{}, err
	}
	server, ok := findServer(o.servers, in.Server)
	if !ok {
		return operation.Preview{}, moduleFailure(Errorf(ErrConfigInvalid, "server %q is not configured", in.Server))
	}
	review, pendingDigest, tools, err := o.previewState(ctx, server)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	lines := []string{
		"approve mcp server: " + server.Name,
		"transport: " + server.Transport,
	}
	if server.URL != "" {
		lines = append(lines, "url: "+server.URL)
	} else {
		lines = append(lines, "command: "+serverTarget(server))
		if server.WorkingDir != "" {
			lines = append(lines, "working_dir: "+server.WorkingDir)
		}
		if server.Unconfined {
			lines = append(lines, "unconfined: true")
		}
	}
	lines = append(lines,
		"state: "+string(review.State),
		"digest: "+review.Digest,
	)
	if len(tools) > 0 {
		lines = append(lines, "tools: "+strings.Join(tools, ", "))
	}
	return operation.Preview{
		Lines:  lines,
		Digest: mcpApprovePreviewDigest(server.Name, review.State, review.Digest, pendingDigest),
	}, nil
}

func (o *Operations) approve(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Server string `json:"server"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	server, ok := findServer(o.servers, in.Server)
	if !ok {
		return operation.Result{}, moduleFailure(Errorf(ErrConfigInvalid, "server %q is not configured", in.Server))
	}
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		if call.PreviewDigest != "" {
			review, pendingDigest, _, err := o.previewState(ctx, server)
			if err != nil {
				return operation.Result{}, err
			}
			current := mcpApprovePreviewDigest(server.Name, review.State, review.Digest, pendingDigest)
			if current != call.PreviewDigest {
				return operation.Result{}, operation.NotPerformed(
					operation.ErrorCodePreviewStale,
					operation.NewError(operation.ErrorCodePreviewStale, "the MCP server changed since the preview"),
				)
			}
		}
		approval, err := ApproveServer(ctx, o.registry, server)
		if err != nil {
			return operation.Result{}, err
		}
		notice := restartNotice
		if approval.Change == ApprovalChangeAlreadyCurrent {
			notice = "no change"
		}
		tools := approval.Tools
		if tools == nil {
			tools = []string{}
		}
		return operation.JSONResult(map[string]any{
			"server":        server.Name,
			"transport":     server.Transport,
			"change":        string(approval.Change),
			"digest_prefix": approval.Review.DigestPrefix(),
			"tools":         tools,
			"notice":        notice,
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}

func (o *Operations) revoke(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Server string `json:"server"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		removed, err := RevokeServer(ctx, o.registry, in.Server)
		if err != nil {
			return operation.Result{}, err
		}
		_, configured := findServer(o.servers, in.Server)
		if !removed && !configured {
			return operation.Result{}, Errorf(ErrConfigInvalid, "server %q is neither configured nor trusted", in.Server)
		}
		notice := restartNotice
		if !removed {
			notice = "no change"
		}
		return operation.JSONResult(map[string]any{
			"server":  in.Server,
			"removed": removed,
			"notice":  notice,
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}
