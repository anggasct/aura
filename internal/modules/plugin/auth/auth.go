package auth

import (
	"context"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"sync"
	"time"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
)

const (
	KindNone           = "none"
	KindStaticSecret   = "static_secret"
	KindBasic          = "basic"
	KindOAuth2         = "oauth2"
	KindBrowserSession = "browser_session"

	DefaultHeader = "Authorization"

	LoginTimeout = 5 * time.Minute

	BrowserSessionFileName = "browser-session.json"
	MinBrowserSecretLen    = 8
)

type BrowserCookie struct {
	Name     string  `json:"name"`
	Value    string  `json:"value"`
	Domain   string  `json:"domain"`
	Path     string  `json:"path,omitempty"`
	Secure   bool    `json:"secure"`
	HTTPOnly bool    `json:"http_only,omitempty"`
	SameSite string  `json:"same_site,omitempty"`
	Expires  float64 `json:"expires,omitempty"`
}

type BrowserCookieProvider interface {
	Strategy
	Cookies(ctx context.Context) ([]BrowserCookie, error)
	SecretValues(ctx context.Context) []string
}

type Strategy interface {
	Ready(ctx context.Context) error
	Authorize(ctx context.Context, req *http.Request) error
}

type Interactive interface {
	Strategy
	Login(ctx context.Context, opts *LoginOptions) error
}

const (
	WebLoginModeCallback = "callback"
	WebLoginModePaste    = "paste"

	GrantStatusFull    = "full"
	GrantStatusPartial = "partial"
)

type VaultStore interface {
	Get(ctx context.Context, name string) (string, bool, error)
	Put(ctx context.Context, name, value string) error
	Delete(ctx context.Context, name string) error
}

type AccountResolver func(ctx context.Context, pluginID, accessToken, idToken string) (subject, label string, err error)

type WebLoginStartOptions struct {
	CallbackURL     string
	RequestedScopes []string
}

type WebLoginStart struct {
	AuthorizeURL string
	State        string
	RedirectURI  string
	Mode         string
	ExpiresAt    time.Time
}

type WebLoginCallbackInput struct {
	State                  string
	Code                   string
	Issuers                []string
	ProviderError          bool
	ExpectedAccountSubject string
	AllowAccountChange     bool
}

type WebLoginCompleteOptions struct {
	State                  string
	CallbackURL            string
	ExpectedAccountSubject string
	AllowAccountChange     bool
}

type WebLoginResult struct {
	GrantStatus    string
	GrantedScopes  []string
	MissingScopes  []string
	AccountSubject string
	AccountLabel   string
}

type WebInteractive interface {
	Strategy
	BeginWebLogin(ctx context.Context, opts *WebLoginStartOptions) (WebLoginStart, error)
	CompleteWebLoginCallback(ctx context.Context, input *WebLoginCallbackInput) error
	CompleteWebLoginPaste(ctx context.Context, opts *WebLoginCompleteOptions) error
}

type WebInteractiveDetailed interface {
	WebInteractive
	CompleteWebLoginCallbackDetailed(ctx context.Context, input *WebLoginCallbackInput) (WebLoginResult, error)
	CompleteWebLoginPasteDetailed(ctx context.Context, opts *WebLoginCompleteOptions) (WebLoginResult, error)
}

type LoginOptions struct {
	Paste   bool
	Input   io.Reader
	Prompt  func(authorizeURL string)
	Timeout time.Duration
}

type SecretResolver interface {
	ResolveSecret(ctx context.Context, ref string) (string, error)
}

type Redactor interface {
	RegisterSecret(value string)
}

type Spec struct {
	PluginID          string
	Kind              string
	Fingerprint       string
	Header            string
	SecretRef         string
	UsernameSecretRef string
	PasswordSecretRef string
	AuthorizeURL      string
	TokenURL          string
	RedirectURI       string
	Scopes            []string
	ClientIDRef       string
	ClientSecretRef   string
	AuthorizeParams   map[string]string
	AccessOnly        bool
	Issuer            string
	Hosts             []string
	LoginURL          string
}

var authorizeParamValues = map[string][]string{
	"access_type": {"offline", "online"},
	"prompt":      {"consent", "select_account", "none"},
}

func ValidAuthorizeParam(key, value string) bool {
	return slices.Contains(authorizeParamValues[key], value)
}

type Options struct {
	Dir                  string
	Secrets              SecretResolver
	Vault                VaultStore
	AllowLegacyFileStore bool
	AccountResolver      AccountResolver
	HTTPClient           *http.Client
	Redactor             Redactor
	Now                  func() time.Time
	Listen               func(ctx context.Context, address string) (net.Listener, error)
}

type factory func(r *Registry, spec *Spec) (Strategy, error)

type Registry struct {
	dir                  string
	secrets              SecretResolver
	vault                VaultStore
	allowLegacyFileStore bool
	accountResolver      AccountResolver
	tokenHTTP            *http.Client
	redactor             Redactor
	now                  func() time.Time
	listen               func(ctx context.Context, address string) (net.Listener, error)
	factories            map[string]factory

	webMu      sync.Mutex
	webPending map[string]pendingWebLogin
	webExpired map[string]time.Time
}

func NewRegistry(opts *Options) (*Registry, error) {
	if opts == nil || opts.Secrets == nil || opts.HTTPClient == nil || opts.Redactor == nil {
		return nil, Errorf(ErrInvalid, "a secret resolver, an http client and a redactor are required")
	}
	if !filepath.IsAbs(opts.Dir) {
		return nil, Errorf(ErrInvalid, "the secrets directory must be absolute")
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	listen := opts.Listen
	if listen == nil {
		listen = func(ctx context.Context, address string) (net.Listener, error) {
			var config net.ListenConfig
			return config.Listen(ctx, "tcp", address)
		}
	}
	return &Registry{
		dir:                  filepath.Clean(opts.Dir),
		secrets:              opts.Secrets,
		vault:                opts.Vault,
		allowLegacyFileStore: opts.AllowLegacyFileStore,
		accountResolver:      opts.AccountResolver,
		tokenHTTP:            newTokenClient(opts.HTTPClient),
		redactor:             opts.Redactor,
		now:                  now,
		listen:               listen,
		factories: map[string]factory{
			KindNone:           newNone,
			KindStaticSecret:   newStaticSecret,
			KindBasic:          newBasic,
			KindOAuth2:         newOAuth2,
			KindBrowserSession: newBrowserSession,
		},
		webPending: make(map[string]pendingWebLogin),
		webExpired: make(map[string]time.Time),
	}, nil
}

func (r *Registry) ResolveSecret(ctx context.Context, ref string) (string, error) {
	if r == nil || r.secrets == nil {
		return "", Errorf(ErrInvalid, "a secret resolver is required")
	}
	return r.secrets.ResolveSecret(ctx, ref)
}

func (r *Registry) Strategy(spec *Spec) (Strategy, error) {
	if spec == nil {
		return nil, Errorf(ErrInvalid, "an auth spec is required")
	}
	if !auraagent.ValidPluginID(spec.PluginID) {
		return nil, Errorf(ErrInvalid, "the plugin id is not valid")
	}
	build, known := r.factories[spec.Kind]
	if !known {
		return nil, Errorf(ErrInvalid, "the auth kind is not supported")
	}
	return build(r, spec)
}

func (r *Registry) register(values ...string) {
	for _, value := range values {
		if value != "" {
			r.redactor.RegisterSecret(value)
		}
	}
}
