package plugin

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/anggasct/aura/internal/modules/plugin/auth"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/tools"
)

type ApprovedTool struct {
	Name            string
	Description     string
	Tier            string
	ActionCategory  tools.ActionCategory
	Display         []string
	ExactDisplay    bool
	NoStandingGrant bool
}

type Active struct {
	ID            string
	Version       string
	Kind          string
	AuthKind      string
	Root          string
	BuiltIn       bool
	ReadOnlyPaths []string
	Server        BackendServer
	Auth          auth.Strategy
	Tools         []ApprovedTool
	Egress        []string

	AuthHosts []string
}

type Held struct {
	ID     string
	Code   ErrorCode
	Detail string
}

type Plan struct {
	Active []Active
	Held   []Held
}

func (s *Service) Plan(ctx context.Context) (*Plan, error) {
	if ctx == nil {
		return nil, Errorf(ErrInvalidArgument, "a context is required")
	}
	records, err := s.registry.List(ctx)
	if err != nil {
		return nil, err
	}
	plan := &Plan{}
	if !slices.ContainsFunc(records, func(record Record) bool { return record.State == StateActive }) {
		return plan, nil
	}
	plugins, err := s.openPlugins()
	if err != nil {
		return nil, err
	}
	defer func() { _ = plugins.Close() }()
	for i := range records {
		record := &records[i]
		if record.State != StateActive {
			continue
		}
		active, err := s.activate(ctx, plugins, record)
		if err == nil {
			err = readiness(ctx, active)
		}
		if err != nil {
			plan.Held = append(plan.Held, holdFor(record, err))
			continue
		}
		plan.Active = append(plan.Active, *active)
	}
	return plan, nil
}

func (s *Service) PlanSingle(ctx context.Context, id string) (active *Active, held *Held, found bool, err error) {
	if ctx == nil {
		return nil, nil, false, Errorf(ErrInvalidArgument, "a context is required")
	}
	record, err := s.registry.Get(ctx, id)
	if err != nil {
		if isNotFound(err) {
			return nil, nil, false, nil
		}
		return nil, nil, false, err
	}
	if record.State != StateActive {
		return nil, nil, true, nil
	}
	plugins, err := s.openPlugins()
	if err != nil {
		return nil, nil, true, err
	}
	defer func() { _ = plugins.Close() }()
	act, actErr := s.activate(ctx, plugins, &record)
	if actErr == nil {
		actErr = readiness(ctx, act)
	}
	if actErr != nil {
		h := holdFor(&record, actErr)
		return nil, &h, true, nil
	}
	return act, nil, true, nil
}

func holdFor(record *Record, err error) Held {
	code, ok := fault.CodeOf[ErrorCode](err)
	if !ok || (code != ErrTampered && code != ErrAuthRequired && code != ErrAuthFailed) {
		code = ErrSurfacePending
	}
	return Held{ID: record.ID, Code: code, Detail: err.Error()}
}

func (a *Active) AuthStatus(ctx context.Context) ErrorCode {
	code, _ := fault.CodeOf[ErrorCode](readiness(ctx, a))
	return code
}

func readiness(ctx context.Context, active *Active) error {
	return authError(active.AuthKind, active.Auth.Ready(ctx))
}

func authError(authKind string, err error) error {
	if err == nil {
		return nil
	}
	nonInteractive := authKind == AuthBasic || authKind == AuthStaticSecret
	if fault.HasCode(err, auth.ErrFailed) || fault.HasCode(err, auth.ErrInvalid) {
		if nonInteractive {
			return Errorf(ErrAuthFailed, "the configured plugin credential is invalid; check the referenced secrets and reload")
		}
		return Errorf(ErrAuthFailed, "the authorization was rejected; run aura plugin login and restart")
	}
	if nonInteractive {
		return Errorf(ErrAuthRequired, "the configured plugin credential is unavailable; set the referenced secrets and reload")
	}
	return Errorf(ErrAuthRequired, "the plugin has no usable authorization; run aura plugin login and restart")
}

type verifiedPlugin struct {
	manifest *Manifest
	current  Surface
	granted  map[GrantKey]string
	builtIn  bool
}

func (s *Service) verifyActiveRecord(ctx context.Context, plugins *os.Root, record *Record) (*verifiedPlugin, error) {
	if record.ApprovedVersion == "" {
		return nil, Errorf(ErrSurfacePending, "the plugin has no approved version")
	}
	row, err := s.registry.Version(ctx, record.ID, record.Version)
	if err != nil {
		return nil, Errorf(ErrSurfacePending, "the installed version is not recorded")
	}
	manifest, bundleSHA256, builtIn, err := decodeStoredMeta(row.ManifestJSON)
	if err != nil {
		return nil, Errorf(ErrSurfacePending, "the installed version is unreadable")
	}
	if err := s.verify(plugins, &row); err != nil {
		return nil, err
	}
	approved, err := s.approvedSurface(ctx, record)
	if err != nil {
		return nil, Errorf(ErrSurfacePending, "the approved version is unreadable")
	}
	current, err := surfaceOfWithMode(manifest, bundleSHA256, builtIn)
	if err != nil {
		return nil, err
	}
	if diff := Compare(&approved, &current); diff.Quarantines() {
		return nil, Errorf(ErrSurfacePending, "what the plugin runs changed since the approval")
	}
	grantRows, err := s.registry.Grants(ctx, record.ID)
	if err != nil {
		return nil, Errorf(ErrSurfacePending, "the approvals are unreadable")
	}
	granted := make(map[GrantKey]string, len(grantRows))
	for i := range grantRows {
		granted[grantRows[i].GrantKey] = grantRows[i].Fingerprint
	}
	if missing := requiredPending(manifest, granted); missing != "" {
		return nil, Errorf(ErrSurfacePending, "%s is waiting for review", missing)
	}
	return &verifiedPlugin{manifest: manifest, current: current, granted: granted, builtIn: builtIn}, nil
}

func toolNeedsSatisfied(tool *Tool, granted map[GrantKey]string, grantedScopes []string) bool {
	for _, need := range tool.Needs {
		capKey := GrantKey{SurfaceCapability, need}
		egressKey := GrantKey{SurfaceEgress, need}
		hasCap := granted[capKey] == ValueFingerprint(SurfaceCapability, need)
		hasEgress := granted[egressKey] == ValueFingerprint(SurfaceEgress, need)
		if !hasCap && !hasEgress {
			return false
		}
	}
	if len(grantedScopes) > 0 && len(tool.Scopes) > 0 {
		for _, scope := range tool.Scopes {
			if !slices.Contains(grantedScopes, scope) {
				return false
			}
		}
	}
	return true
}

func approvedToolsFrom(manifest *Manifest, granted map[GrantKey]string, grantedScopes []string) []ApprovedTool {
	normalized := manifest.normalized()
	out := make([]ApprovedTool, 0, len(normalized.Tools))
	for i := range normalized.Tools {
		tool := &normalized.Tools[i]
		if granted[GrantKey{SurfaceTool, tool.Name}] == ToolFingerprint(tool) && toolNeedsSatisfied(tool, granted, grantedScopes) {
			out = append(out, ApprovedTool{
				Name:            tool.Name,
				Description:     tool.Description,
				Tier:            tool.Tier,
				ActionCategory:  tool.ActionCategory,
				Display:         slices.Clone(tool.Display),
				ExactDisplay:    tool.ExactDisplay,
				NoStandingGrant: tool.NoStandingGrant,
			})
		}
	}
	return out
}

func (s *Service) ApprovedTools(ctx context.Context) (map[string][]ApprovedTool, error) {
	if ctx == nil {
		return nil, Errorf(ErrInvalidArgument, "a context is required")
	}
	records, err := s.registry.List(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string][]ApprovedTool{}
	if !slices.ContainsFunc(records, func(record Record) bool { return record.State == StateActive }) {
		return out, nil
	}
	plugins, err := s.openPlugins()
	if err != nil {
		return nil, err
	}
	defer func() { _ = plugins.Close() }()
	for i := range records {
		record := &records[i]
		if record.State != StateActive {
			continue
		}
		verified, err := s.verifyActiveRecord(ctx, plugins, record)
		if err != nil {
			continue
		}
		var grantedScopes []string
		if s.grantedScopesLookup != nil {
			grantedScopes = s.grantedScopesLookup(ctx, record.ID)
		}
		out[record.ID] = approvedToolsFrom(verified.manifest, verified.granted, grantedScopes)
	}
	return out, nil
}

func (s *Service) ActiveSecretValues(ctx context.Context) []string {
	if ctx == nil {
		return nil
	}
	records, err := s.registry.List(ctx)
	if err != nil || !slices.ContainsFunc(records, func(record Record) bool { return record.State == StateActive }) {
		return nil
	}
	plugins, err := s.openPlugins()
	if err != nil {
		return nil
	}
	defer func() { _ = plugins.Close() }()
	seen := map[string]struct{}{}
	var values []string
	for i := range records {
		record := &records[i]
		if record.State != StateActive {
			continue
		}
		verified, err := s.verifyActiveRecord(ctx, plugins, record)
		if err != nil {
			continue
		}
		if verified.manifest.Auth.Kind == AuthBasic {
			userRef := verified.manifest.secretRef(verified.manifest.Auth.UsernameSecret)
			passRef := verified.manifest.secretRef(verified.manifest.Auth.PasswordSecret)
			userGranted := verified.granted[GrantKey{SurfaceSecret, verified.manifest.Auth.UsernameSecret}] == SecretFingerprint(&Secret{Name: verified.manifest.Auth.UsernameSecret, Ref: userRef})
			passGranted := verified.granted[GrantKey{SurfaceSecret, verified.manifest.Auth.PasswordSecret}] == SecretFingerprint(&Secret{Name: verified.manifest.Auth.PasswordSecret, Ref: passRef})
			if userGranted && passGranted {
				rawUser, uErr := s.auth.ResolveSecret(ctx, userRef)
				rawPass, pErr := s.auth.ResolveSecret(ctx, passRef)
				if uErr == nil && pErr == nil {
					if _, secretVals, bErr := auth.BasicSecretValues(rawUser, rawPass); bErr == nil {
						for _, val := range secretVals {
							if _, dup := seen[val]; !dup {
								seen[val] = struct{}{}
								values = append(values, val)
							}
						}
					}
				}
			}
		} else {
			for j := range verified.manifest.Secrets {
				sec := &verified.manifest.Secrets[j]
				if verified.granted[GrantKey{SurfaceSecret, sec.Name}] != SecretFingerprint(sec) {
					continue
				}
				val, err := s.auth.ResolveSecret(ctx, sec.Ref)
				val = strings.TrimSpace(val)
				if err != nil || val == "" {
					continue
				}
				if _, ok := seen[val]; !ok {
					seen[val] = struct{}{}
					values = append(values, val)
				}
			}
		}
		if verified.manifest.Auth.Kind == AuthBrowserSession {
			spec := verified.manifest.AuthSpec(verified.manifest.AuthFingerprint())
			if strategy, stratErr := s.auth.Strategy(&spec); stratErr == nil {
				if provider, ok := strategy.(auth.BrowserCookieProvider); ok {
					for _, val := range provider.SecretValues(ctx) {
						if val == "" {
							continue
						}
						if _, dup := seen[val]; !dup {
							seen[val] = struct{}{}
							values = append(values, val)
						}
					}
				}
			}
		}
	}
	return values
}

func (s *Service) activate(ctx context.Context, plugins *os.Root, record *Record) (*Active, error) {
	verified, err := s.verifyActiveRecord(ctx, plugins, record)
	if err != nil {
		return nil, err
	}
	spec := verified.manifest.AuthSpec(verified.manifest.AuthFingerprint())
	strategy, err := s.auth.Strategy(&spec)
	if err != nil {
		return nil, Errorf(ErrSurfacePending, "the auth strategy cannot be built")
	}
	root := filepath.Join(s.dir, record.ID, record.Version)
	serverCfg := verified.manifest.ServerConfig(root)
	var readOnlyPaths []string
	if verified.builtIn {
		exe, exeErr := s.builtInExecutable()
		if exeErr != nil {
			return nil, Errorf(ErrSurfacePending, "the built-in connector executable is unavailable")
		}
		emptyDir, dirErr := s.ensureEmptyConnectorWorkDir()
		if dirErr != nil {
			return nil, Errorf(ErrSurfacePending, "the built-in connector working directory is unavailable")
		}
		root = emptyDir
		serverCfg.Command = exe
		serverCfg.Args = append([]string{"connector", record.ID}, verified.manifest.Backend.Args...)
		readOnlyPaths = []string{exe}
	}
	active := &Active{
		ID:            record.ID,
		Version:       record.Version,
		Kind:          verified.manifest.Backend.Kind,
		AuthKind:      verified.manifest.Auth.Kind,
		Root:          root,
		BuiltIn:       verified.builtIn,
		ReadOnlyPaths: readOnlyPaths,
		Server:        serverCfg,
		Auth:          strategy,
	}
	for _, host := range sortedCopy(verified.manifest.Egress) {
		if verified.granted[GrantKey{SurfaceEgress, host}] == ValueFingerprint(SurfaceEgress, host) {
			active.Egress = append(active.Egress, host)
		}
	}
	normalized := verified.manifest.normalized()
	active.AuthHosts = slices.Clone(normalized.Auth.Hosts)
	var grantedScopes []string
	if s.grantedScopesLookup != nil {
		grantedScopes = s.grantedScopesLookup(ctx, record.ID)
	}
	active.Tools = approvedToolsFrom(verified.manifest, verified.granted, grantedScopes)
	return active, nil
}

func requiredPending(manifest *Manifest, granted map[GrantKey]string) string {
	for _, capability := range manifest.Capabilities {
		if granted[GrantKey{SurfaceCapability, capability}] != ValueFingerprint(SurfaceCapability, capability) {
			return "capability " + capability
		}
	}
	for i := range manifest.Secrets {
		if granted[GrantKey{SurfaceSecret, manifest.Secrets[i].Name}] != SecretFingerprint(&manifest.Secrets[i]) {
			return "secret " + manifest.Secrets[i].Name
		}
	}
	if manifest.Backend.Transport == TransportStreamableHTTP && !egressGranted(manifest.Backend.URL, granted) {
		return "egress for the backend url"
	}
	if manifest.Auth.Kind == AuthOAuth2 && !egressGranted(manifest.Auth.TokenURL, granted) {
		return "egress for the token url"
	}
	if manifest.Backend.Kind == BackendBrowser {
		hasEgress := false
		for _, host := range manifest.Egress {
			if granted[GrantKey{SurfaceEgress, host}] == ValueFingerprint(SurfaceEgress, host) {
				hasEgress = true
				break
			}
		}
		if !hasEgress {
			return "egress for the browser backend"
		}
		if manifest.Auth.Kind == AuthBrowserSession {
			for _, host := range manifest.Auth.Hosts {
				if !egressGranted("https://"+host, granted) {
					return "egress for auth host " + host
				}
			}
		}
	}
	return ""
}

func egressGranted(raw string, granted map[GrantKey]string) bool {
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}
	for _, host := range []string{strings.ToLower(parsed.Host), strings.ToLower(parsed.Hostname())} {
		if granted[GrantKey{SurfaceEgress, host}] == ValueFingerprint(SurfaceEgress, host) {
			return true
		}
	}
	return false
}
