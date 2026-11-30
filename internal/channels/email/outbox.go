package email

import (
	"context"
	"errors"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/health"
)

var ErrNoRoute = errors.New("email session has no account to send from")

type Adapters []*Adapter

var _ health.HealthProvider = Adapters(nil)

func (adapters Adapters) Check(ctx context.Context) []health.Finding {
	findings := make([]health.Finding, 0, len(adapters))
	for _, adapter := range adapters {
		findings = append(findings, adapter.Check(ctx)...)
	}
	return findings
}

func (adapters Adapters) HealthChecks() []health.RegisteredCheck {
	if len(adapters) == 0 {
		return nil
	}
	return []health.RegisteredCheck{{
		ID:          "email",
		Checker:     adapters,
		Remediation: RemediationReviewMailbox,
	}}
}

type AccountInfo struct {
	Name    string
	Address string
	Persona string
}

type Outbox struct {
	adapters []*Adapter
}

func NewOutbox(adapters []*Adapter) *Outbox {
	return &Outbox{adapters: adapters}
}

func (o *Outbox) adapterFor(sessionID string) (*Adapter, Route, bool) {
	if o == nil {
		return nil, Route{}, false
	}
	for _, adapter := range o.adapters {
		if route, ok := adapter.SessionRoute(sessionID); ok {
			return adapter, route, true
		}
	}
	return nil, Route{}, false
}

func (o *Outbox) adapterByAccount(name string) (*Adapter, bool) {
	if o == nil || name == "" {
		return nil, false
	}
	for _, adapter := range o.adapters {
		if adapter.Account() == name {
			return adapter, true
		}
	}
	return nil, false
}

func (o *Outbox) RouteOf(sessionID string) (Route, bool) {
	_, route, ok := o.adapterFor(sessionID)
	return route, ok
}

func (o *Outbox) AccountInfo(name string) (AccountInfo, bool) {
	adapter, ok := o.adapterByAccount(name)
	if !ok {
		return AccountInfo{}, false
	}
	return adapter.AccountInfo(), true
}

func (o *Outbox) Send(ctx context.Context, outgoing *Outgoing) (string, error) {
	if outgoing == nil {
		return "", fault.New(ErrorCodeInvalidArgument, "outgoing message must not be nil")
	}
	adapter, _, ok := o.adapterFor(outgoing.SessionID)
	if !ok {
		return "", ErrNoRoute
	}
	return adapter.Send(ctx, outgoing)
}
func (o *Outbox) SendFromAccount(ctx context.Context, account string, outgoing *Outgoing) (string, error) {
	if outgoing == nil {
		return "", fault.New(ErrorCodeInvalidArgument, "outgoing message must not be nil")
	}
	adapter, ok := o.adapterByAccount(account)
	if !ok {
		return "", ErrNoRoute
	}
	return adapter.Send(ctx, outgoing)
}
