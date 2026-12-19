package matrix

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"time"

	"github.com/anggasct/aura/internal/channels/kit/media"
	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
)

const (
	ProviderName               = "matrix"
	OpSendEncryptedMessage     = "send_encrypted_message"
	SupportedProtocolVersion   = "v1.11"
	SupportedCryptoVersion     = "m.megolm.v1.aes-sha2/m.olm.v1.curve25519-aes-sha2"
	NativeImplementationOrigin = "aura-matrix-native-purego-v1"
)

type NativeProbeResult struct {
	Compiled        bool
	Available       bool
	ProtocolVersion string
	CryptoVersion   string
	Provenance      string
	Reason          string
}

func MatrixNativeDependencies(base capability.Dependencies) capability.Dependencies {
	out := make(capability.Dependencies, len(base)+1)
	maps.Copy(out, base)
	if ProbeNative().Available {
		out[capability.DependencyMatrixNativeRuntime] = true
	}
	return out
}

func newSendPrepareRequest(sessionID, turnID, idempKey string, rawReq json.RawMessage) *effect.PrepareRequest {
	return &effect.PrepareRequest{
		SessionID:      sessionID,
		TurnID:         turnID,
		Provider:       ProviderName,
		Operation:      OpSendEncryptedMessage,
		Classification: effect.ClassificationEffectful,
		IdempotencyKey: idempKey,
		Request:        rawReq,
		EventKind:      effect.EventKindChannelRequested,
	}
}

type EffectRunner interface {
	Execute(ctx context.Context, req *effect.PrepareRequest, provider effect.Provider) (*effect.Intent, error)
}

type MediaStore interface {
	Put(ctx context.Context, content io.Reader, meta *media.Meta) (media.Receipt, error)
}

type SessionEnsurer interface {
	EnsureSession(ctx context.Context, sessionID, ownerID, agentID string) error
}

type SessionResolver interface {
	ActiveSession(ctx context.Context, conversationKey string) (string, error)
}

type Deps struct {
	Config            *Config
	DataDir           string
	StoreDBPath       string
	Effects           EffectRunner
	Sessions          SessionEnsurer
	SessionResolver   SessionResolver
	PrincipalResolver *principal.Resolver
	SecretVault       *secret.Vault
	Media             MediaStore
	Logger            *slog.Logger
	Transport         http.RoundTripper
	Now               func() time.Time
	OnAdmitted        func(ctx context.Context, class principal.Class)
	OnDropped         func(ctx context.Context, reason string)
}

type Adapters []*Adapter

func (adapters Adapters) Check(ctx context.Context) []health.Finding {
	findings := make([]health.Finding, 0, len(adapters))
	for _, adapter := range adapters {
		if adapter == nil {
			continue
		}
		findings = append(findings, adapter.Check(ctx)...)
	}
	return findings
}

func (adapters Adapters) HealthChecks() []health.RegisteredCheck {
	if len(adapters) == 0 {
		return nil
	}
	return []health.RegisteredCheck{{
		ID:          "matrix",
		Checker:     adapters,
		Remediation: RemediationReviewE2EE,
	}}
}
