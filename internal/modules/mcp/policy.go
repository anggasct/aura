package mcp

import (
	"context"
	"net/http"
	"time"

	"github.com/anggasct/aura/internal/platform/resilience"
	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"
)

type EndpointPolicy interface {
	ValidateEndpoint(ctx context.Context, rawURL string) error
}

type SecretResolver interface {
	ResolveSecret(ctx context.Context, ref string) (string, error)
}

type RequestAuthorizer interface {
	Authorize(ctx context.Context, req *http.Request) error
}

type ClientOption func(*Client)

func WithRequestAuthorizer(authorizer RequestAuthorizer) ClientOption {
	return func(c *Client) {
		c.authorizer = authorizer
	}
}

func WithHTTPClient(client *http.Client) ClientOption {
	return func(c *Client) {
		c.httpClient = client
	}
}

func WithEndpointPolicy(policy EndpointPolicy) ClientOption {
	return func(c *Client) {
		c.endpointPolicy = policy
	}
}

func WithSecretResolver(resolver SecretResolver) ClientOption {
	return func(c *Client) {
		c.secretResolver = resolver
	}
}

func WithOAuthCodeFetcher(fetch sdkauth.AuthorizationCodeFetcher) ClientOption {
	return func(c *Client) {
		c.oauthFetch = fetch
	}
}

func WithObserver(observer Observer) ClientOption {
	return func(c *Client) {
		c.observer = observer
	}
}

func WithSessionStarter(starter SessionStarter) ClientOption {
	return func(c *Client) {
		c.sessionStarter = starter
	}
}

func WithCircuitConfig(kind resilience.DependencyKind, id string, cfg resilience.CircuitConfig, now func() time.Time, onTransition func(resilience.TransitionEvent)) ClientOption {
	return func(c *Client) {
		c.circuitKind = kind
		c.circuitID = id
		c.circuitCfg = &cfg
		c.circuitNow = now
		c.onTransition = onTransition
	}
}

func WithSupervisor(supervisor *resilience.Supervisor) ClientOption {
	return func(c *Client) {
		c.supervisor = supervisor
		c.customSupervisor = supervisor != nil
	}
}

func WithVaultStore(vault VaultStore) ClientOption {
	return func(c *Client) {
		c.vault = vault
	}
}
