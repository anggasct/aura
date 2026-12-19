//go:build !matrix_native

package matrix

import (
	"context"

	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/health"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

var (
	_ runtimechannelhost.ChannelPort = (*Adapter)(nil)
	_ effect.Reconciler              = (*Adapter)(nil)
	_                                = newSendPrepareRequest
)

type Adapter struct{}

func ProbeNative() NativeProbeResult {
	return NativeProbeResult{
		Compiled:  false,
		Available: false,
		Reason:    "matrix-native capability is not compiled in this build",
	}
}

func New(deps *Deps) (*Adapter, error) {
	_ = deps
	return nil, fault.New(ErrorCodeCapabilityUnavailable, "matrix-native capability is not compiled in this build; unencrypted fallback is prohibited")
}

func (*Adapter) Start(ctx context.Context, sink runtimeingress.IngressSink) error {
	_ = ctx
	_ = sink
	return fault.New(ErrorCodeCapabilityUnavailable, "matrix-native capability is not compiled in this build")
}

func (*Adapter) Deliver(ctx context.Context, req *runtimechannelhost.DeliveryRequest) (runtimechannelhost.ProviderReceipt, error) {
	_ = ctx
	_ = req
	return runtimechannelhost.ProviderReceipt{}, fault.New(ErrorCodeCapabilityUnavailable, "matrix-native capability is not compiled in this build")
}

func (*Adapter) EffectProvider() effect.Provider {
	return nil
}

func (*Adapter) Reconcile(ctx context.Context, intent *effect.Intent) (effect.Evidence, error) {
	_ = ctx
	_ = intent
	return effect.Evidence{}, fault.New(ErrorCodeCapabilityUnavailable, "matrix-native capability is not compiled in this build")
}

func (*Adapter) Health(ctx context.Context) runtimechannelhost.ChannelHealth {
	_ = ctx
	return runtimechannelhost.ChannelHealth{
		Status: runtimechannelhost.ChannelDown,
		Detail: "matrix-native capability is not compiled in this build",
	}
}

func (*Adapter) Check(ctx context.Context) []health.Finding {
	_ = ctx
	return []health.Finding{{
		Component:   ProviderName,
		Status:      health.StatusDown,
		Severity:    health.SeverityCritical,
		Code:        "matrix_capability_unavailable",
		Detail:      "matrix-native capability is not compiled in this build",
		Remediation: RemediationReviewE2EE,
	}}
}

func (*Adapter) Close() error {
	return nil
}
