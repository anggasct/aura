package halt

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
)

const (
	SafetyGroupName        = "safety"
	OperationSafetyStop    = "safety.stop"
	OperationSafetyResume  = "safety.resume"
	OperationSafetyExcepts = "safety.exceptions"
)

func SafetyCatalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    SafetyGroupName,
			Summary: "Emergency stop, resume, and safety exception controls",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          OperationSafetyStop,
				Summary:     "Stop everything Aura is doing",
				Description: "Stops active turns, jobs, routines, voice sessions, desktop control, and outgoing model calls immediately.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{
						Name:     "scope",
						Kind:     operation.KindEnum,
						Position: 1,
						Enum: []operation.EnumValue{
							{Value: "all"},
						},
						Summary: "scope to stop (all)",
					},
					{
						Name:    "reason",
						Kind:    operation.KindString,
						Summary: "optional reason for stopping Aura",
					},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "ended"},
						{Name: "failed"},
					},
				},
			},
			{
				ID:            OperationSafetyResume,
				Summary:       "Resume Aura after an emergency stop",
				Description:   "Clears the owner halt state after verified owner confirmation.",
				Exposure:      operation.ExposureOwner,
				Risk:          operation.RiskTrustGrant,
				Commit:        operation.CommitTransactional,
				FreshApproval: true,
				Surfaces:      []operation.Surface{operation.SurfaceCLI},
				SurfaceReason: "resume requires verified device proof in the app or host CLI access",
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "waiting"},
						{Name: "constitution_still_halted"},
					},
				},
			},
			{
				ID:          OperationSafetyExcepts,
				Summary:     "List safety exceptions",
				Description: "Lists active Always ask and Never safety exceptions.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "exceptions"},
					},
				},
			},
		},
	}
}

type SafetyExceptionsLister interface {
	ListExceptions(ctx context.Context, ownerID string) (any, error)
}

type SafetyOperations struct {
	service    *Service
	exceptions SafetyExceptionsLister
}

func NewSafetyOperations(service *Service, exceptions SafetyExceptionsLister) *SafetyOperations {
	return &SafetyOperations{
		service:    service,
		exceptions: exceptions,
	}
}

func (o *SafetyOperations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: OperationSafetyStop, Handle: o.handleStop},
		{ID: OperationSafetyResume, Handle: o.handleResume},
		{ID: OperationSafetyExcepts, Handle: o.handleExceptions},
	}
}

func (o *SafetyOperations) handleStop(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o == nil || o.service == nil {
		return operation.Result{}, Errorf(ErrorCodeUnavailable, "safety stop service is unavailable")
	}
	if call == nil {
		return operation.Result{}, Errorf(ErrorCodeInvalidArgument, "operation call is required")
	}
	var in struct {
		Scope  string `json:"scope,omitempty"`
		Reason string `json:"reason,omitempty"`
	}
	if len(call.Input) > 0 {
		if err := json.Unmarshal(call.Input, &in); err != nil {
			return operation.Result{}, Errorf(ErrorCodeInvalidArgument, "invalid stop input")
		}
	}
	ownerID := principal.OwnerID
	source := "owner"
	if strings.TrimSpace(call.Caller.PrincipalID) != "" {
		ownerID = call.Caller.PrincipalID
	}
	if strings.TrimSpace(call.Caller.Origin) != "" {
		source = call.Caller.Origin
	}
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		reason = "owner_stop"
	}
	return call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		res, err := o.service.Stop(txCtx, ownerID, source, reason)
		if err != nil {
			return operation.Result{}, err
		}
		return operation.JSONResult(res)
	})
}

func (o *SafetyOperations) handleResume(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o == nil || o.service == nil {
		return operation.Result{}, Errorf(ErrorCodeUnavailable, "safety resume service is unavailable")
	}
	if call == nil {
		return operation.Result{}, Errorf(ErrorCodeInvalidArgument, "operation call is required")
	}
	ownerID := principal.OwnerID
	if strings.TrimSpace(call.Caller.PrincipalID) != "" {
		ownerID = call.Caller.PrincipalID
	}
	return call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		res, err := o.service.Resume(txCtx, ownerID)
		if err != nil {
			return operation.Result{}, err
		}
		return operation.JSONResult(res)
	})
}

func (o *SafetyOperations) handleExceptions(ctx context.Context, call *operation.Call) (operation.Result, error) {
	ownerID := principal.OwnerID
	if call != nil && strings.TrimSpace(call.Caller.PrincipalID) != "" {
		ownerID = call.Caller.PrincipalID
	}
	if o == nil || o.exceptions == nil {
		return operation.JSONResult(struct {
			Exceptions []any `json:"exceptions"`
		}{Exceptions: []any{}})
	}
	items, err := o.exceptions.ListExceptions(ctx, ownerID)
	if err != nil {
		return operation.Result{}, err
	}
	return operation.JSONResult(struct {
		Exceptions any `json:"exceptions"`
	}{Exceptions: items})
}
