package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/resilience"
	"github.com/anggasct/aura/internal/platform/secret"
	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type Client struct {
	cfg              *ServerConfig
	logger           *slog.Logger
	session          *sdk.ClientSession
	transport        sdk.Transport
	httpClient       *http.Client
	apiClient        *http.Client
	endpointPolicy   EndpointPolicy
	secretResolver   SecretResolver
	vault            VaultStore
	authorizer       RequestAuthorizer
	oauthFetch       sdkauth.AuthorizationCodeFetcher
	observer         Observer
	sessionStarter   SessionStarter
	containedSession ContainedSession
	egressProxy      *egressProxy
	unconfinedCancel context.CancelFunc
	streamCancel     context.CancelFunc
	protocolVersion  string
	restarts         []time.Time
	customTransport  bool
	circuitKind      resilience.DependencyKind
	circuitID        string
	circuitCfg       *resilience.CircuitConfig
	circuitNow       func() time.Time
	onTransition     func(resilience.TransitionEvent)
	supervisor       *resilience.Supervisor
	customSupervisor bool
	mu               sync.Mutex
	closed           bool
	draining         atomic.Bool
	drainMu          sync.Mutex
	inFlight         sync.WaitGroup
	activeCalls      map[uint64]context.CancelFunc
	nextCallID       uint64
}

func NewClient(cfg *ServerConfig, logger *slog.Logger, opts ...ClientOption) (*Client, error) {
	if cfg == nil {
		return nil, Errorf(ErrConfigInvalid, "server configuration is required")
	}
	if cfg.StartupTimeout <= 0 {
		return nil, Errorf(ErrConfigInvalid, "server %q startup_timeout must be positive", cfg.Name)
	}
	if cfg.RequestTimeout <= 0 {
		return nil, Errorf(ErrConfigInvalid, "server %q request_timeout must be positive", cfg.Name)
	}
	if cfg.MaxMessageSize <= 0 {
		return nil, Errorf(ErrConfigInvalid, "server %q max_message_size must be positive", cfg.Name)
	}
	if cfg.ConnectTimeout != nil && *cfg.ConnectTimeout <= 0 {
		return nil, Errorf(ErrConfigInvalid, "server %q connect_timeout must be positive", cfg.Name)
	}
	if cfg.Transport == TransportStreamableHTTP && cfg.EffectiveConnectTimeout() <= 0 {
		return nil, Errorf(ErrConfigInvalid, "server %q connect_timeout must be positive", cfg.Name)
	}
	if logger == nil {
		logger = slog.Default()
	}
	client := &Client{
		cfg:    cfg,
		logger: logger,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(client)
		}
	}
	if client.supervisor == nil {
		kind := client.circuitKind
		if kind == "" {
			kind = resilience.DependencyMCP
		}
		id := client.circuitID
		if id == "" {
			id = cfg.Name
		}
		circuitCfg := effectiveServerCircuitConfig(cfg, client.circuitCfg)
		client.supervisor = resilience.NewSupervisor(kind, id, circuitCfg, client.circuitNow, client.onTransition)
	}
	return client, nil
}

func effectiveServerCircuitConfig(server *ServerConfig, base *resilience.CircuitConfig) resilience.CircuitConfig {
	cfg := resilience.DefaultCircuitConfig()
	if base != nil && base.Validate() == nil {
		cfg = *base
	}
	if server != nil {
		if server.Circuit != nil && server.Circuit.Validate() == nil {
			cfg = *server.Circuit
		}
		if server.Restart != nil {
			if server.Restart.MaxAttempts > 0 {
				cfg.MaxRestarts = server.Restart.MaxAttempts
			}
			if server.Restart.Window > 0 {
				cfg.CrashWindow = server.Restart.Window
			}
		}
	}
	return cfg
}

func formatCircuitDiagnostic(snap *resilience.Snapshot) string {
	if snap == nil {
		return "dependency circuit is open"
	}
	retryAfter := snap.OpenUntil.UTC().Format(time.RFC3339)
	if snap.Quarantined {
		return fmt.Sprintf("%s server %q is quarantined after crash loop (retry_after=%s)", snap.Kind, snap.ID, retryAfter)
	}
	return fmt.Sprintf("%s server %q is temporarily isolated (circuit=%s, retry_after=%s)", snap.Kind, snap.ID, snap.State, retryAfter)
}

func (c *Client) CircuitSnapshot() resilience.Snapshot {
	if c == nil || c.supervisor == nil {
		return resilience.Snapshot{}
	}
	return c.supervisor.Snapshot()
}

func (c *Client) ResetCircuit() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.restarts = nil
	c.mu.Unlock()
	if c.supervisor != nil {
		c.supervisor.Reset()
	}
}

func (c *Client) Connect(ctx context.Context, customTransport sdk.Transport) error {
	if ctx == nil {
		return Errorf(ErrConfigInvalid, "context must not be nil")
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	return c.connectLocked(ctx, customTransport)
}

func (c *Client) connectLocked(ctx context.Context, customTransport sdk.Transport) error {
	start := time.Now()
	if c.closed {
		return Errorf(ErrServerUnavailable, "client is already closed")
	}

	transport := customTransport
	if transport == nil {
		switch c.cfg.Transport {
		case TransportStdio:
			var stdio sdk.Transport
			var err error
			if c.cfg.Unconfined {
				stdio, err = c.unconfinedTransport(ctx)
			} else {
				stdio, err = c.containedTransport(ctx)
			}
			if err != nil {
				c.observeFailure(ctx, start, c.protocolVersion, "", err)
				return err
			}
			transport = stdio
		case TransportStreamableHTTP:
			streamable, err := c.streamableTransport(ctx)
			if err != nil {
				c.observeFailure(ctx, start, c.protocolVersion, "", err)
				return err
			}
			transport = streamable
		case TransportLegacySSE:
			legacy, err := c.legacySSETransport(ctx)
			if err != nil {
				c.observeFailure(ctx, start, c.protocolVersion, "", err)
				return err
			}
			transport = legacy
		default:
			return Errorf(ErrConfigInvalid, "unsupported transport: %s", c.cfg.Transport)
		}
	}
	c.transport = transport
	c.customTransport = customTransport != nil

	sdkClient := sdk.NewClient(&sdk.Implementation{
		Name:    "aura",
		Version: "v1.0.0",
	}, &sdk.ClientOptions{
		Logger: c.logger,
	})

	connectTimeout := c.cfg.StartupTimeout
	if c.cfg.Transport == TransportStreamableHTTP {
		connectTimeout = c.cfg.EffectiveConnectTimeout()
	} else if c.cfg.Transport == TransportLegacySSE && c.cfg.ConnectTimeout != nil {
		connectTimeout = *c.cfg.ConnectTimeout
	}

	c.logger.InfoContext(ctx, "connecting to server",
		"component", "mcp_client",
		"server", c.cfg.Name,
		"transport", c.cfg.Transport,
	)

	session, streamCancel, err := c.dialSession(ctx, sdkClient, transport, time.Duration(connectTimeout))
	if err != nil {
		c.closeContainedLocked(ctx)
		c.observeFailure(ctx, start, c.protocolVersion, "", err)
		return err
	}
	if streamCancel != nil {
		if c.streamCancel != nil {
			c.streamCancel()
		}
		c.streamCancel = streamCancel
	}
	c.session = session

	initResult := session.InitializeResult()
	if initResult == nil {
		_ = session.Close()
		c.session = nil
		c.closeContainedLocked(ctx)
		err := Errorf(ErrServerUnavailable, "no initialize result from server")
		c.observeFailure(ctx, start, c.protocolVersion, "", err)
		return err
	}

	if !IsSupportedProtocolVersion(initResult.ProtocolVersion) {
		_ = session.Close()
		c.session = nil
		c.closeContainedLocked(ctx)
		err := Errorf(ErrProtocolUnsupported, "unsupported protocol version: %s", initResult.ProtocolVersion)
		c.observeFailure(ctx, start, c.protocolVersion, "", err)
		return err
	}

	if initResult.Capabilities == nil || initResult.Capabilities.Tools == nil {
		_ = session.Close()
		c.session = nil
		c.closeContainedLocked(ctx)
		err := Errorf(ErrCapabilityUnavailable, "server does not advertise tool capabilities")
		c.observeFailure(ctx, start, c.protocolVersion, "", err)
		return err
	}

	c.protocolVersion = initResult.ProtocolVersion
	c.resetReconnectsLocked()

	c.logger.InfoContext(ctx, "server connected",
		"component", "mcp_client",
		"server", c.cfg.Name,
		"protocol_version", initResult.ProtocolVersion,
	)
	c.observe(ctx, &Observation{
		Server:          c.cfg.Name,
		Transport:       c.cfg.Transport,
		ProtocolVersion: initResult.ProtocolVersion,
		Result:          ResultConnected,
		ResultCode:      ResultCodeOK,
		Duration:        time.Since(start),
	})

	return nil
}

func maxMessageBytes(cfg *ServerConfig) int64 {
	return int64(cfg.MaxMessageSize)
}

var safeUnconfinedEnvKeys = []string{
	"HOME",
	"USER",
	"LOGNAME",
	"PATH",
	"LANG",
	"LC_ALL",
	"LC_CTYPE",
	"TERM",
	"TMPDIR",
	"SHELL",
	"XDG_CONFIG_HOME",
	"XDG_DATA_HOME",
	"XDG_CACHE_HOME",
	"XDG_STATE_HOME",
	"XDG_RUNTIME_DIR",
}

func buildUnconfinedEnv(extra map[string]string) []string {
	merged := make(map[string]string, len(safeUnconfinedEnvKeys)+len(extra))
	for _, key := range safeUnconfinedEnvKeys {
		if val, ok := os.LookupEnv(key); ok {
			merged[key] = val
		}
	}
	for key, val := range extra {
		if key == "" || strings.ContainsAny(key, "=\x00") || strings.ContainsRune(val, '\x00') {
			continue
		}
		merged[key] = val
	}
	keys := slices.Sorted(maps.Keys(merged))
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		out = append(out, key+"="+merged[key])
	}
	return out
}

func (c *Client) unconfinedTransport(ctx context.Context) (sdk.Transport, error) {
	if ctx == nil {
		return nil, Errorf(ErrConfigInvalid, "context must not be nil")
	}
	if !filepath.IsAbs(c.cfg.Command) {
		return nil, Errorf(ErrConfigInvalid, "server %q command must be an absolute path", c.cfg.Name)
	}
	resolved, err := filepath.EvalSymlinks(c.cfg.Command)
	if err != nil || !filepath.IsAbs(resolved) {
		return nil, Errorf(ErrServerUnavailable, "server %q executable could not be resolved", c.cfg.Name)
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return nil, Errorf(ErrServerUnavailable, "server %q executable is not runnable", c.cfg.Name)
	}
	workingDir := c.cfg.WorkingDir
	if workingDir == "" {
		workingDir, err = os.Getwd()
		if err != nil {
			return nil, Errorf(ErrServerUnavailable, "working directory is not available")
		}
	}
	dirInfo, err := os.Stat(workingDir)
	if err != nil || !dirInfo.IsDir() {
		return nil, Errorf(ErrServerUnavailable, "server %q working directory is unavailable", c.cfg.Name)
	}
	resolvedEnv, err := resolveServerEnvironment(c.cfg.Environment)
	if err != nil {
		return nil, Errorf(ErrServerUnavailable, "server %q environment secret resolution failed", c.cfg.Name)
	}
	c.closeContainedLocked(ctx)
	procCtx, procCancel := context.WithCancel(context.WithoutCancel(ctx))
	cmd := exec.CommandContext(procCtx, resolved, c.cfg.Args...)
	cmd.Dir = workingDir
	cmd.Env = buildUnconfinedEnv(resolvedEnv)
	c.unconfinedCancel = procCancel
	return &sdk.CommandTransport{
		Command:           cmd,
		TerminateDuration: 2 * time.Second,
	}, nil
}

func resolveServerEnvironment(raw map[string]string) (map[string]string, error) {
	resolved := make(map[string]string, len(raw))
	for key, value := range raw {
		if strings.HasPrefix(value, "vault://") {
			ref, err := secret.ParseRef(value)
			if err != nil || ref.IsZero() {
				return nil, Errorf(ErrConfigInvalid, "environment variable %q has an invalid secret reference", key)
			}
			val, err := ref.Reference().Resolve()
			if err != nil {
				return nil, Errorf(ErrServerUnavailable, "environment variable %q vault secret is unavailable", key)
			}
			resolved[key] = val
			continue
		}
		resolved[key] = value
	}
	return resolved, nil
}

func (c *Client) streamRetries() int {
	if maxAttempts, _, ok := c.reconnectBudget(); ok {
		return maxAttempts
	}
	return -1
}

func (c *Client) checkedHTTPClient(ctx context.Context) (*http.Client, error) {
	if strings.TrimSpace(c.cfg.URL) == "" {
		return nil, Errorf(ErrConfigInvalid, "url is required for http transport")
	}
	if c.endpointPolicy == nil {
		return nil, Errorf(ErrEgressDenied, "server %q has no endpoint policy configured", c.cfg.Name)
	}
	if err := c.endpointPolicy.ValidateEndpoint(ctx, c.cfg.URL); err != nil {
		return nil, Wrap(ErrEgressDenied, err, "server endpoint rejected")
	}
	if c.httpClient == nil {
		return nil, Errorf(ErrEgressDenied, "server %q has no http client configured", c.cfg.Name)
	}
	return c.httpClient, nil
}

func (c *Client) legacySSETransport(ctx context.Context) (sdk.Transport, error) {
	base, err := c.checkedHTTPClient(ctx)
	if err != nil {
		return nil, err
	}
	if c.cfg.Auth != nil && c.cfg.Auth.OAuth != nil {
		return nil, Errorf(ErrCapabilityUnavailable, "oauth is not supported on the legacy sse transport")
	}
	allowRedirects := c.cfg.AllowRedirects != nil && *c.cfg.AllowRedirects
	baseCheck := base.CheckRedirect
	roundTripper := base.Transport
	if roundTripper == nil {
		roundTripper = http.DefaultTransport
	}
	if c.cfg.Auth != nil && c.cfg.Auth.Static != nil {
		if c.secretResolver == nil {
			return nil, Errorf(ErrAuthRequired, "server %q has no credential resolver", c.cfg.Name)
		}
		ref := c.cfg.Auth.Static.CredentialRef.String()
		if _, err := c.secretResolver.ResolveSecret(ctx, ref); err != nil {
			return nil, Errorf(ErrAuthRequired, "server %q credential is unavailable", c.cfg.Name)
		}
		roundTripper = &staticAuthTransport{
			next:       roundTripper,
			header:     c.cfg.Auth.Static.Header,
			ref:        ref,
			serverName: c.cfg.Name,
			resolver:   c.secretResolver,
		}
	}
	apiClient := &http.Client{
		Transport: &cappedTransport{next: roundTripper, limit: maxMessageBytes(c.cfg)},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return checkRedirectPolicy(req, via, allowRedirects, baseCheck)
		},
	}
	c.apiClient = apiClient
	return &sdk.SSEClientTransport{Endpoint: c.cfg.URL, HTTPClient: apiClient}, nil
}

func (c *Client) streamableTransport(ctx context.Context) (sdk.Transport, error) {
	base, err := c.checkedHTTPClient(ctx)
	if err != nil {
		return nil, err
	}
	allowRedirects := c.cfg.AllowRedirects != nil && *c.cfg.AllowRedirects
	baseCheck := base.CheckRedirect
	roundTripper := base.Transport
	if roundTripper == nil {
		roundTripper = http.DefaultTransport
	}
	capped := &cappedTransport{next: roundTripper, limit: maxMessageBytes(c.cfg)}
	apiClient := &http.Client{
		Transport: capped,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return checkRedirectPolicy(req, via, allowRedirects, baseCheck)
		},
	}
	var handler *sdkauth.AuthorizationCodeHandler
	if c.authorizer != nil {
		if c.cfg.Auth != nil {
			return nil, Errorf(ErrConfigInvalid, "server %q declares both a request authorizer and configured auth", c.cfg.Name)
		}
		origin, err := url.Parse(c.cfg.URL)
		if err != nil {
			return nil, Errorf(ErrConfigInvalid, "server %q url is not valid", c.cfg.Name)
		}
		capped.next = &authorizerTransport{next: roundTripper, authorizer: c.authorizer, origin: origin}
	}
	if c.cfg.Auth != nil {
		if c.cfg.Auth.Static != nil && c.cfg.Auth.OAuth != nil {
			return nil, Errorf(ErrConfigInvalid, "server %q declares both static and oauth auth", c.cfg.Name)
		}
		if c.cfg.Auth.Static != nil {
			if c.secretResolver == nil {
				return nil, Errorf(ErrAuthRequired, "server %q has no credential resolver", c.cfg.Name)
			}
			ref := c.cfg.Auth.Static.CredentialRef.String()
			if _, err := c.secretResolver.ResolveSecret(ctx, ref); err != nil {
				return nil, Errorf(ErrAuthRequired, "server %q credential is unavailable", c.cfg.Name)
			}
			capped.next = &staticAuthTransport{
				next:       roundTripper,
				header:     c.cfg.Auth.Static.Header,
				ref:        ref,
				serverName: c.cfg.Name,
				resolver:   c.secretResolver,
			}
		}
		if c.cfg.Auth.OAuth != nil {
			oauthClient := &http.Client{
				Transport: capped,
				CheckRedirect: func(req *http.Request, via []*http.Request) error {
					return checkRedirectPolicy(req, via, false, baseCheck)
				},
			}
			provider, err := c.oauthProvider(ctx, oauthClient)
			if err != nil {
				return nil, err
			}
			handler, err = provider.Handler(ctx)
			if err != nil {
				return nil, err
			}
		}
	}
	transport := &sdk.StreamableClientTransport{
		Endpoint:   c.cfg.URL,
		HTTPClient: apiClient,
		MaxRetries: c.streamRetries(),
	}
	c.apiClient = apiClient
	if handler != nil {
		transport.OAuthHandler = handler
	}
	return transport, nil
}

func (c *Client) oauthProvider(ctx context.Context, oauthClient *http.Client) (*OAuthProvider, error) {
	oauth := c.cfg.Auth.OAuth
	var tokens OAuthTokenStore = NewMemoryTokenStore()
	var vaultStore *VaultTokenStore
	if c.vault != nil {
		vs, err := NewVaultTokenStore(c.cfg.Name, c.vault, oauth.TokenStore)
		if err != nil {
			return nil, err
		}
		tokens = vs
		vaultStore = vs
	} else if strings.TrimSpace(oauth.TokenStore) != "" {
		fileStore, err := NewFileTokenStore(oauth.TokenStore)
		if err != nil {
			return nil, err
		}
		tokens = fileStore
	}

	var clientID, clientSecret string
	switch {
	case !oauth.ClientIDRef.IsZero():
		if c.secretResolver == nil {
			return nil, Errorf(ErrAuthRequired, "server %q has no credential resolver", c.cfg.Name)
		}
		resolvedID, err := c.secretResolver.ResolveSecret(ctx, oauth.ClientIDRef.String())
		if err != nil || strings.TrimSpace(resolvedID) == "" {
			return nil, Errorf(ErrAuthRequired, "server %q oauth client credentials are not configured", c.cfg.Name)
		}
		clientID = strings.TrimSpace(resolvedID)
		if !oauth.ClientSecretRef.IsZero() {
			resolvedSec, err := c.secretResolver.ResolveSecret(ctx, oauth.ClientSecretRef.String())
			if err != nil || strings.TrimSpace(resolvedSec) == "" {
				return nil, Errorf(ErrAuthRequired, "server %q oauth client credentials are not configured", c.cfg.Name)
			}
			clientSecret = strings.TrimSpace(resolvedSec)
		}
	case strings.TrimSpace(oauth.ClientMetadataURL) != "":
		clientID = strings.TrimSpace(oauth.ClientMetadataURL)
	case vaultStore != nil:
		if rec, found, loadErr := vaultStore.LoadClient(ctx); loadErr == nil && found && rec.ClientID != "" {
			clientID = rec.ClientID
			clientSecret = rec.ClientSecret
		}
	}
	if clientID == "" {
		return nil, Errorf(ErrAuthRequired, "server %q oauth client credentials are not configured", c.cfg.Name)
	}
	if clientSecret == "" {
		return newPublicOAuthProvider(c.cfg.Name, c.cfg.URL, clientID, oauthClient, tokens, c.oauthFetch)
	}
	return NewOAuthProvider(c.cfg.Name, c.cfg.URL, clientID, clientSecret, oauthClient, tokens, c.oauthFetch)
}

func (c *Client) DiscoverTools(ctx context.Context) ([]DiscoveredTool, error) {
	if ctx == nil {
		return nil, Errorf(ErrConfigInvalid, "context must not be nil")
	}
	start := time.Now()

	c.mu.Lock()
	version := c.protocolVersion
	c.mu.Unlock()

	permit, err := c.supervisor.AllowCall()
	if err != nil {
		snap := c.supervisor.Snapshot()
		circuitErr := Wrap(ErrCircuitOpen, err, formatCircuitDiagnostic(&snap))
		c.observeFailure(ctx, start, version, "", circuitErr)
		return nil, circuitErr
	}
	defer permit.ReleaseNeutral()

	if err := c.ensureConnected(ctx); err != nil {
		if !fault.HasCode(err, ErrCircuitOpen) && !errors.Is(err, context.Canceled) && ctx.Err() == nil {
			permit.Complete(resilience.ProbeFailure, "connect_failed")
		}
		c.observeFailure(ctx, start, version, "", err)
		return nil, err
	}

	c.mu.Lock()
	session := c.session
	version = c.protocolVersion
	c.mu.Unlock()

	if session == nil {
		permit.Complete(resilience.ProbeFailure, "session_disconnected")
		err := Errorf(ErrServerUnavailable, "client session is not connected")
		c.observeFailure(ctx, start, version, "", err)
		return nil, err
	}

	listCtx, cancel := context.WithTimeout(ctx, time.Duration(c.cfg.RequestTimeout))
	defer cancel()

	toolsResult, err := session.ListTools(listCtx, nil)
	if err != nil {
		if ctx.Err() != nil && errors.Is(ctx.Err(), context.Canceled) {
			c.observeFailure(ctx, start, version, "", ctx.Err())
			return nil, ctx.Err()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			c.noteDead(ctx)
			permit.Complete(resilience.ProbeFailure, "timeout")
			err := Errorf(ErrRequestTimeout, "list tools request timed out")
			c.observeFailure(ctx, start, version, "", err)
			return nil, err
		}
		if isResponseTooLarge(err) {
			err := Errorf(ErrMessageTooLarge, "tool listing exceeds the configured message bound")
			c.observeFailure(ctx, start, version, "", err)
			return nil, err
		}
		if isAuthorizationFailure(err) {
			err := Wrap(ErrAuthRequired, err, "list tools request was not authorized")
			c.observeFailure(ctx, start, version, "", err)
			return nil, err
		}
		c.noteDead(ctx)
		permit.Complete(resilience.ProbeFailure, "server_unavailable")
		err := Wrap(ErrServerUnavailable, err, "failed to list tools")
		c.observeFailure(ctx, start, version, "", err)
		return nil, err
	}

	seen := make(map[string]bool)
	discovered := make([]DiscoveredTool, 0, len(toolsResult.Tools))
	maxMsgSize := maxMessageBytes(c.cfg)
	var discoverySize int64

	for _, t := range toolsResult.Tools {
		if t == nil {
			continue
		}
		if strings.TrimSpace(t.Name) == "" {
			return nil, Errorf(ErrSchemaInvalid, "tool has empty name")
		}
		if err := validateDiscoveredToolName(t.Name); err != nil {
			return nil, err
		}
		if seen[t.Name] {
			return nil, Errorf(ErrSchemaInvalid, "duplicate tool name %q", t.Name)
		}
		seen[t.Name] = true

		schemaBytes, err := json.Marshal(t.InputSchema)
		if err != nil {
			return nil, Wrap(ErrSchemaInvalid, err, fmt.Sprintf("invalid schema for tool %q", t.Name))
		}
		if int64(len(schemaBytes)) > maxMsgSize {
			return nil, Errorf(ErrMessageTooLarge, "tool %q schema exceeds max message size", t.Name)
		}
		if err := validateToolSchema(t.Name, schemaBytes); err != nil {
			return nil, err
		}
		discoverySize += int64(len(schemaBytes))

		discovered = append(discovered, DiscoveredTool{
			Name:        t.Name,
			Description: t.Description,
			InputSchema: schemaBytes,
		})
	}

	c.mu.Lock()
	c.resetReconnectsLocked()
	c.mu.Unlock()
	permit.Complete(resilience.ProbeSuccess, "")
	c.observe(ctx, &Observation{
		Server:          c.cfg.Name,
		Transport:       c.cfg.Transport,
		ProtocolVersion: version,
		Count:           len(discovered),
		Result:          ResultDiscovered,
		ResultCode:      ResultCodeOK,
		SizeBytes:       discoverySize,
		Duration:        time.Since(start),
	})

	return discovered, nil
}

func (c *Client) CallTool(ctx context.Context, toolName string, arguments json.RawMessage) (*sdk.CallToolResult, error) {
	if ctx == nil {
		return nil, Errorf(ErrConfigInvalid, "context must not be nil")
	}
	c.drainMu.Lock()
	if c.draining.Load() {
		c.drainMu.Unlock()
		return nil, Errorf(ErrServerUnavailable, "client is reloading or shutting down")
	}
	c.inFlight.Add(1)
	callID := c.nextCallID + 1
	c.nextCallID = callID
	c.drainMu.Unlock()
	defer c.inFlight.Done()

	start := time.Now()

	c.mu.Lock()
	version := c.protocolVersion
	c.mu.Unlock()

	permit, err := c.supervisor.AllowCall()
	if err != nil {
		snap := c.supervisor.Snapshot()
		circuitErr := Wrap(ErrCircuitOpen, err, formatCircuitDiagnostic(&snap))
		c.observeFailure(ctx, start, version, toolName, circuitErr)
		return nil, circuitErr
	}
	defer permit.ReleaseNeutral()

	if err := c.ensureConnected(ctx); err != nil {
		if !fault.HasCode(err, ErrCircuitOpen) && !errors.Is(err, context.Canceled) && ctx.Err() == nil {
			permit.Complete(resilience.ProbeFailure, "connect_failed")
		}
		c.observeFailure(ctx, start, version, toolName, err)
		return nil, err
	}

	c.mu.Lock()
	session := c.session
	version = c.protocolVersion
	c.mu.Unlock()

	if session == nil {
		permit.Complete(resilience.ProbeFailure, "session_disconnected")
		err := Errorf(ErrServerUnavailable, "client session not connected")
		c.observeFailure(ctx, start, version, toolName, err)
		return nil, err
	}

	var args any
	if len(arguments) > 0 {
		var m any
		if err := json.Unmarshal(arguments, &m); err != nil {
			return nil, Wrap(ErrResultInvalid, err, "invalid tool arguments JSON")
		}
		args = m
	}

	params := &sdk.CallToolParams{
		Name:      toolName,
		Arguments: args,
	}

	callCtx, cancel := context.WithTimeout(ctx, time.Duration(c.cfg.RequestTimeout))
	defer cancel()
	c.drainMu.Lock()
	if c.draining.Load() {
		c.drainMu.Unlock()
		return nil, Errorf(ErrServerUnavailable, "client is reloading or shutting down")
	}
	if c.activeCalls == nil {
		c.activeCalls = make(map[uint64]context.CancelFunc)
	}
	c.activeCalls[callID] = cancel
	c.drainMu.Unlock()
	defer func() {
		c.drainMu.Lock()
		delete(c.activeCalls, callID)
		c.drainMu.Unlock()
	}()

	res, err := session.CallTool(callCtx, params)
	if err != nil {
		if ctx.Err() != nil && errors.Is(ctx.Err(), context.Canceled) {
			c.observeFailure(ctx, start, version, toolName, ctx.Err())
			return nil, ctx.Err()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			c.noteDead(ctx)
			permit.Complete(resilience.ProbeFailure, "timeout")
			err := Errorf(ErrRequestTimeout, "tool call timed out")
			c.observeFailure(ctx, start, version, toolName, err)
			return nil, err
		}
		if isResponseTooLarge(err) {
			err := Errorf(ErrMessageTooLarge, "tool result exceeds the configured message bound")
			c.observeFailure(ctx, start, version, toolName, err)
			return nil, err
		}
		if isAuthorizationFailure(err) {
			err := Wrap(ErrAuthRequired, err, "tool call was not authorized")
			c.observeFailure(ctx, start, version, toolName, err)
			return nil, err
		}
		c.noteDead(ctx)
		permit.Complete(resilience.ProbeFailure, "server_unavailable")
		err := Wrap(ErrServerUnavailable, err, "tool call failed")
		c.observeFailure(ctx, start, version, toolName, err)
		return nil, err
	}
	c.mu.Lock()
	c.resetReconnectsLocked()
	c.mu.Unlock()
	permit.Complete(resilience.ProbeSuccess, "")
	var resultSize int64
	if raw, err := json.Marshal(res); err == nil {
		resultSize = int64(len(raw))
	}
	c.observe(ctx, &Observation{
		Server:          c.cfg.Name,
		Transport:       c.cfg.Transport,
		ProtocolVersion: version,
		Tool:            toolName,
		Result:          ResultToolCall,
		ResultCode:      ResultCodeOK,
		SizeBytes:       resultSize,
		Duration:        time.Since(start),
	})
	return res, nil
}

func (c *Client) DrainAndClose(ctx context.Context, grace time.Duration) error {
	if ctx == nil {
		return Errorf(ErrConfigInvalid, "context must not be nil")
	}
	c.drainMu.Lock()
	c.draining.Store(true)
	c.drainMu.Unlock()

	done := make(chan struct{})
	go func() {
		c.inFlight.Wait()
		close(done)
	}()

	var drainErr error
	if grace <= 0 {
		select {
		case <-done:
		default:
			c.cancelActiveCalls()
		}
	} else {
		timer := time.NewTimer(grace)
		defer timer.Stop()
		select {
		case <-done:
		case <-timer.C:
			c.cancelActiveCalls()
		case <-ctx.Done():
			drainErr = ctx.Err()
			c.cancelActiveCalls()
		}
	}

	closeErr := c.Close(context.WithoutCancel(ctx))
	return errors.Join(drainErr, closeErr)
}

func (c *Client) cancelActiveCalls() {
	c.drainMu.Lock()
	cancels := make([]context.CancelFunc, 0, len(c.activeCalls))
	for _, cancel := range c.activeCalls {
		cancels = append(cancels, cancel)
	}
	c.drainMu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

func (c *Client) Close(ctx context.Context) error {
	if ctx == nil {
		return Errorf(ErrConfigInvalid, "context must not be nil")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	var sessionErr error
	if c.session != nil {
		sessionErr = c.session.Close()
	}
	if c.streamCancel != nil {
		c.streamCancel()
	}
	if c.apiClient != nil {
		c.apiClient.CloseIdleConnections()
	}
	c.closeContainedLocked(ctx)
	return sessionErr
}

func (c *Client) ServerName() string {
	if c.cfg == nil {
		return ""
	}
	return c.cfg.Name
}

var discoveredToolNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func validateDiscoveredToolName(name string) error {
	if name == "" || len(name) > 64 {
		return Errorf(ErrSchemaInvalid, "tool name %q has invalid length", name)
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return Errorf(ErrSchemaInvalid, "tool name %q contains control characters", name)
		}
	}
	if !discoveredToolNamePattern.MatchString(name) {
		return Errorf(ErrSchemaInvalid, "tool name %q uses illegal characters", name)
	}
	return nil
}

func (c *Client) Connected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.closed && c.session != nil
}
