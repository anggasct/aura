package bots

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
)

type Operations struct {
	versions *VersionService
}

func NewOperations(versions *VersionService) (*Operations, error) {
	if versions == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "bot operations require a version service")
	}
	return &Operations{versions: versions}, nil
}

func UnavailableOperations() *Operations {
	return &Operations{}
}

func (o *Operations) Bindings() []operation.Binding {
	if o == nil || o.versions == nil {
		unavailable := func(context.Context, *operation.Call) (operation.Result, error) {
			return operation.Result{}, botModuleFailure(errorf(ErrorCodeUnavailable, "bot operations are unavailable"))
		}
		unavailablePreview := func(context.Context, *operation.Call) (operation.Preview, error) {
			return operation.Preview{}, botModuleFailure(errorf(ErrorCodeUnavailable, "bot operations are unavailable"))
		}
		return []operation.Binding{
			{ID: operationTest, Handle: unavailable},
			{ID: operationUseVersion, Preview: unavailablePreview, Handle: unavailable},
		}
	}
	return []operation.Binding{
		{
			ID:     operationTest,
			Handle: o.testBot,
		},
		{
			ID:      operationUseVersion,
			Preview: o.previewUseVersion,
			Handle:  o.useVersion,
		},
	}
}

func botModuleFailure(err error) error {
	if code, ok := fault.CodeOf[ErrorCode](err); ok {
		return operation.NotPerformed(code, operation.RenderedOnce[ErrorCode](err))
	}
	return operation.ModuleFailure[ErrorCode](err)
}

func (o *Operations) testBot(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ID      string `json:"id"`
		Version int    `json:"version"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	summary, err := o.versions.RunTests(ctx, &RunTestsRequest{
		BotID:   strings.TrimSpace(in.ID),
		Version: in.Version,
		Source:  VersionSourceOwner,
	})
	if err != nil {
		return operation.Result{}, botModuleFailure(err)
	}
	resultLabel := "ready"
	switch summary.Version.State {
	case VersionStateRefused:
		resultLabel = "refused"
	case VersionStateLive:
		resultLabel = "live"
	case VersionStateTesting, VersionStateReady, VersionStateOld:
		resultLabel = "ready"
	}
	return operation.JSONResult(map[string]any{
		"bot":            summary.BotID,
		"version":        summary.Version.Version,
		"state":          string(summary.Version.State),
		"safety_passed":  summary.SafetyPassed,
		"safety_failed":  summary.SafetyFailed,
		"docs_passed":    summary.DocsPassed,
		"docs_failed":    summary.DocsFailed,
		"owner_passed":   summary.OwnerPassed,
		"owner_failed":   summary.OwnerFailed,
		"auto_went_live": summary.AutoWentLive,
		"budget_reached": summary.BudgetReached,
		"judge_models":   strings.Join(summary.JudgeModels, ", "),
		"result":         resultLabel,
	})
}

func (o *Operations) previewUseVersion(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	req, err := useVersionRequestFromCall(call)
	if err != nil {
		return operation.Preview{}, err
	}
	target, prevLive, err := o.versions.CheckUseVersion(ctx, req)
	if err != nil {
		return operation.Preview{}, botModuleFailure(err)
	}
	summary := fmt.Sprintf("would put bot %q version %d live", target.BotID, target.Version)
	if prevLive > 0 {
		summary = fmt.Sprintf("would switch bot %q from version %d to version %d", target.BotID, prevLive, target.Version)
	}
	lines := []string{
		summary,
		fmt.Sprintf("version: %d (%s), collection: %s", target.Version, target.State, target.CollectionID),
	}
	if target.FailedNonSafety > 0 {
		lines = append(lines, fmt.Sprintf("warning: %d non-safety test(s) failed (override requested)", target.FailedNonSafety))
	}
	return operation.Preview{
		Lines:  lines,
		Digest: previewDigest(target.BotID, strconv.Itoa(target.Version), target.DefinitionDigest),
	}, nil
}

func (o *Operations) useVersion(ctx context.Context, call *operation.Call) (operation.Result, error) {
	req, err := useVersionRequestFromCall(call)
	if err != nil {
		return operation.Result{}, err
	}
	var res UseVersionResult
	opRes, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		var uErr error
		res, uErr = o.versions.UseVersionTx(txCtx, req)
		if uErr != nil {
			return operation.Result{}, botModuleFailure(uErr)
		}
		return operation.JSONResult(map[string]any{
			"bot":                   res.Version.BotID,
			"version":               res.Version.Version,
			"previous_live_version": res.PreviousLiveVersion,
			"state":                 string(res.Version.State),
			"collection":            res.Version.CollectionID,
			"result":                "live",
		})
	})
	if err != nil {
		return operation.Result{}, err
	}
	o.versions.AfterVersionPromoted(ctx, &res.Version)
	return opRes, nil
}

func useVersionRequestFromCall(call *operation.Call) (*UseVersionRequest, error) {
	var in struct {
		ID         string `json:"id"`
		Version    int    `json:"version"`
		AllowWrong bool   `json:"allow_wrong"`
	}
	if err := call.Decode(&in); err != nil {
		return nil, err
	}
	return &UseVersionRequest{
		BotID:                  strings.TrimSpace(in.ID),
		Version:                in.Version,
		AllowNonSafetyFailures: in.AllowWrong,
	}, nil
}

func previewDigest(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		_, _ = h.Write([]byte(p))
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}
