package lsptools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/security"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/workspace"
)

const (
	OpDiagnostics = "diagnostics"
	OpDefinition  = "definition"
	OpReferences  = "references"
	OpSymbols     = "symbols"

	maxSourceFileBytes = 4 << 20
	maxDiagnosticRunes = 512
	maxSymbolNameRunes = 256
	maxSymbolDepth     = 32
	maxPooledServers   = 8
	diagnosticsWaitCap = 10 * time.Second
)

type QueryRequest struct {
	OwnerID            string          `json:"-"`
	SessionID          string          `json:"-"`
	PrincipalClass     principal.Class `json:"-"`
	Origin             turn.Origin     `json:"-"`
	DelegatedWorkspace string          `json:"-"`
	Folder             string          `json:"folder,omitempty"`
	Operation          string          `json:"operation"`
	Profile            string          `json:"profile,omitempty"`
	Workspace          string          `json:"workspace"`
	File               string          `json:"file"`
	Line               int             `json:"line"`
	Column             int             `json:"column"`
	Symbol             string          `json:"symbol"`
	MaxResults         int             `json:"max_results"`
}

type Position struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

type Range struct {
	Start Position `json:"start"`
	End   Position `json:"end"`
}

type Location struct {
	File  string `json:"file"`
	Range Range  `json:"range"`
}

type Diagnostic struct {
	File     string `json:"file"`
	Severity string `json:"severity"`
	Code     string `json:"code,omitempty"`
	Source   string `json:"source,omitempty"`
	Message  string `json:"message"`
	Range    Range  `json:"range"`
}

type Symbol struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Container string `json:"container,omitempty"`
	File      string `json:"file,omitempty"`
	Range     Range  `json:"range"`
}

type QueryResult struct {
	Profile      string       `json:"profile"`
	Language     string       `json:"language"`
	Operation    string       `json:"operation"`
	SourceDigest string       `json:"source_digest,omitempty"`
	Diagnostics  []Diagnostic `json:"diagnostics,omitempty"`
	Locations    []Location   `json:"locations,omitempty"`
	Symbols      []Symbol     `json:"symbols,omitempty"`
	Truncated    bool         `json:"truncated"`
}

type lspPosition struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

type lspRange struct {
	Start lspPosition `json:"start"`
	End   lspPosition `json:"end"`
}

type lspLocation struct {
	URI   string   `json:"uri"`
	Range lspRange `json:"range"`
}

type lspDiagnostic struct {
	Range    lspRange `json:"range"`
	Severity int      `json:"severity"`
	Code     any      `json:"code,omitempty"`
	Source   string   `json:"source,omitempty"`
	Message  string   `json:"message"`
}

type lspDocumentSymbol struct {
	Name           string              `json:"name"`
	Kind           int                 `json:"kind"`
	Range          lspRange            `json:"range"`
	SelectionRange lspRange            `json:"selectionRange"`
	Children       []lspDocumentSymbol `json:"children,omitempty"`
}

type lspSymbolInformation struct {
	Name          string      `json:"name"`
	Kind          int         `json:"kind"`
	ContainerName string      `json:"containerName,omitempty"`
	Location      lspLocation `json:"location"`
}

type poolKey struct {
	ownerID    string
	workspace  string
	profile    string
	unconfined bool
}

type pooledServer struct {
	client     *jsonRPCClient
	procCancel context.CancelFunc
	lastUsed   time.Time
	docVersion map[string]int
	docDigest  map[string]string
	reqMu      sync.Mutex
}

type ProfileProberFunc func(ctx context.Context, profile *Profile, executable string) error

type probedBinary struct {
	path    string
	modTime int64
	size    int64
}

type ManagerOptions struct {
	Config            Config
	Workspace         string
	Vault             *secret.Vault
	Starter           StartTransportFunc
	UnconfinedStarter StartTransportFunc
	Resolver          func(p *Profile) (string, error)
	Prober            ProfileProberFunc
	Now               func() time.Time
	Unconfined        func(context.Context, principal.Class, turn.Origin) bool
}

type Manager struct {
	cfg               Config
	workspace         string
	vault             *secret.Vault
	starter           StartTransportFunc
	unconfinedStarter StartTransportFunc
	resolver          func(p *Profile) (string, error)
	prober            ProfileProberFunc
	now               func() time.Time
	unconfined        func(context.Context, principal.Class, turn.Origin) bool

	mu       sync.Mutex
	pool     map[poolKey]*pooledServer
	starting map[poolKey]chan struct{}
	probed   map[string]probedBinary
	closed   bool
	stopCh   chan struct{}
	reapEnd  chan struct{}
}

func NewManager(ctx context.Context, opts *ManagerOptions) (*Manager, error) {
	if opts == nil {
		return nil, errLSP(ErrorCodeInvalidArgument, "LSP manager options must not be nil")
	}
	if ctx == nil {
		return nil, errLSP(ErrorCodeInvalidArgument, "LSP manager context must not be nil")
	}
	cfg := opts.Config
	if len(cfg.Profiles) == 0 && cfg.MaxMessageBytes == 0 && cfg.MaxResults == 0 {
		cfg = Default()
	}
	cfg.Profiles = maps.Clone(cfg.Profiles)
	if err := cfg.Validate(); err != nil {
		return nil, wrapLSP(ErrorCodeInvalidArgument, err.Error(), err)
	}
	starter := opts.Starter
	if starter == nil {
		starter = defaultSandboxStarter
	}
	unconfinedStarter := opts.UnconfinedStarter
	if unconfinedStarter == nil {
		if opts.Starter != nil {
			unconfinedStarter = opts.Starter
		} else {
			unconfinedStarter = defaultUnconfinedStarter
		}
	}
	resolver := opts.Resolver
	if resolver == nil {
		resolver = resolveProfileExecutable
	}
	prober := opts.Prober
	if prober == nil && opts.Resolver == nil {
		prober = defaultProfileProber
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	wsRoot := strings.TrimSpace(opts.Workspace)
	if wsRoot != "" {
		wsRoot = filepath.Clean(wsRoot)
	}
	m := &Manager{
		cfg:               cfg,
		workspace:         wsRoot,
		vault:             opts.Vault,
		starter:           starter,
		unconfinedStarter: unconfinedStarter,
		resolver:          resolver,
		prober:            prober,
		now:               nowFn,
		unconfined:        opts.Unconfined,
		pool:              make(map[poolKey]*pooledServer),
		starting:          make(map[poolKey]chan struct{}),
		probed:            make(map[string]probedBinary),
		stopCh:            make(chan struct{}),
		reapEnd:           make(chan struct{}),
	}
	go m.reapIdleLoop(context.WithoutCancel(ctx))
	return m, nil
}

func (m *Manager) Close() error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	close(m.stopCh)
	m.mu.Unlock()

	<-m.reapEnd
	return nil
}

func (m *Manager) reapIdleLoop(ctx context.Context) {
	defer close(m.reapEnd)
	interval := min(time.Duration(m.cfg.IdleTimeout)/2, 30*time.Second)
	if interval < 25*time.Millisecond {
		interval = 25 * time.Millisecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-m.stopCh:
			m.drainPool(ctx)
			return
		case <-ticker.C:
			m.reapIdleOnce(ctx)
		}
	}
}

func (m *Manager) drainPool(ctx context.Context) {
	m.mu.Lock()
	servers := make([]*pooledServer, 0, len(m.pool))
	for k, s := range m.pool {
		servers = append(servers, s)
		delete(m.pool, k)
	}
	m.mu.Unlock()
	if len(servers) == 0 {
		return
	}
	closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	for _, s := range servers {
		closeServer(closeCtx, s)
	}
}

func (m *Manager) reapIdleOnce(ctx context.Context) {
	now := m.now()
	idle := time.Duration(m.cfg.IdleTimeout)
	var expired []*pooledServer
	m.mu.Lock()
	for k, s := range m.pool {
		if !s.client.Alive() || now.Sub(s.lastUsed) >= idle {
			expired = append(expired, s)
			delete(m.pool, k)
		}
	}
	m.mu.Unlock()
	if len(expired) == 0 {
		return
	}
	closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	for _, s := range expired {
		closeServer(closeCtx, s)
	}
}

func (m *Manager) Query(ctx context.Context, req *QueryRequest) (QueryResult, error) {
	if m == nil || !m.cfg.Enabled {
		return QueryResult{}, errLSP(ErrorCodeCapabilityUnavailable, "LSP tools are disabled in configuration")
	}
	if req == nil {
		return QueryResult{}, errLSP(ErrorCodeInvalidArgument, "LSP request must not be nil")
	}
	if strings.TrimSpace(req.SessionID) == "" {
		return QueryResult{}, errLSP(ErrorCodeInvalidArgument, "LSP request requires an active session")
	}
	isUnconfined := security.OwnerEligible(req.PrincipalClass, req.Origin) &&
		m.unconfined != nil && m.unconfined(ctx, req.PrincipalClass, req.Origin)
	wsRoot, targetFile, err := m.resolveWorkspaceAndFile(req.DelegatedWorkspace, req.Workspace, req.File, isUnconfined)
	if err != nil {
		return QueryResult{}, err
	}

	switch req.Operation {
	case OpDiagnostics:
		if strings.TrimSpace(req.File) == "" {
			return QueryResult{}, errLSP(ErrorCodeInvalidArgument, `operation "diagnostics" requires "file"`)
		}
	case OpDefinition, OpReferences:
		if strings.TrimSpace(req.File) == "" || req.Line < 1 || req.Column < 1 {
			return QueryResult{}, errLSP(ErrorCodeInvalidArgument, fmt.Sprintf(`operation %q requires "file", "line" >= 1, and "column" >= 1`, req.Operation))
		}
	case OpSymbols:
	default:
		return QueryResult{}, errLSP(ErrorCodeInvalidArgument, fmt.Sprintf("unsupported LSP operation %q", req.Operation))
	}

	var relFile, absFile, fileContent, sourceDigest string
	if targetFile != "" {
		relFile, absFile, fileContent, sourceDigest, err = m.readConfinedSourceFile(wsRoot, targetFile)
		if err != nil {
			return QueryResult{}, err
		}
	}

	profile, err := m.resolveProfileForRequest(req.Profile, relFile)
	if err != nil {
		return QueryResult{}, err
	}

	maxResults := m.cfg.MaxResults
	if req.MaxResults > 0 && req.MaxResults < maxResults {
		maxResults = req.MaxResults
	}
	if maxResults <= 0 {
		maxResults = DefaultMaxResults
	}

	key := poolKey{
		ownerID:    req.OwnerID,
		workspace:  wsRoot,
		profile:    profile.Name,
		unconfined: isUnconfined,
	}
	srv, err := m.getOrStartServer(ctx, key, &profile, wsRoot)
	if err != nil {
		return QueryResult{}, err
	}

	srv.reqMu.Lock()
	defer srv.reqMu.Unlock()

	reqCtx, cancel := context.WithTimeout(ctx, time.Duration(m.cfg.RequestTimeout))
	defer cancel()

	var docURI string
	if absFile != "" {
		docURI = filePathToURI(absFile)
		if err := syncDocument(srv, docURI, profile.LanguageID, fileContent, sourceDigest); err != nil {
			m.evictServer(ctx, key, srv)
			return QueryResult{}, err
		}
	}

	out := QueryResult{
		Profile:      profile.Name,
		Language:     profile.LanguageID,
		Operation:    req.Operation,
		SourceDigest: sourceDigest,
	}

	var opErr error
	switch req.Operation {
	case OpDiagnostics:
		opErr = m.queryDiagnostics(reqCtx, srv, wsRoot, docURI, maxResults, &out)
	case OpDefinition:
		opErr = m.queryLocations(reqCtx, srv, "textDocument/definition", wsRoot, docURI, req.Line, req.Column, false, maxResults, &out)
	case OpReferences:
		opErr = m.queryLocations(reqCtx, srv, "textDocument/references", wsRoot, docURI, req.Line, req.Column, true, maxResults, &out)
	case OpSymbols:
		opErr = m.querySymbols(reqCtx, srv, wsRoot, docURI, req.Symbol, maxResults, &out)
	default:
		return QueryResult{}, errLSP(ErrorCodeInvalidArgument, fmt.Sprintf("unsupported LSP operation %q", req.Operation))
	}

	m.mu.Lock()
	if cur, exists := m.pool[key]; exists && cur == srv {
		srv.lastUsed = m.now()
	}
	m.mu.Unlock()

	if opErr != nil {
		if !srv.client.Alive() || fault.HasCode(opErr, ErrorCodeRequestTimeout) || fault.HasCode(opErr, ErrorCodeProtocolInvalid) {
			m.evictServer(ctx, key, srv)
		}
		return QueryResult{}, opErr
	}
	return out, nil
}

func (m *Manager) resolveProfileForRequest(requestedProfile, relFile string) (Profile, error) {
	if requestedProfile != "" {
		pcfg, enabled := m.cfg.Profiles[requestedProfile]
		if !enabled {
			return Profile{}, errLSP(ErrorCodeCapabilityUnavailable, "requested LSP profile is not enabled in configuration")
		}
		prof, ok := LookupProfileExact(requestedProfile)
		if !ok {
			return Profile{}, errLSP(ErrorCodeCapabilityUnavailable, "requested LSP profile is unavailable")
		}
		prof.ExpectedSHA256 = pcfg.BinarySHA256
		if relFile != "" && !prof.SupportsFile(relFile) {
			return Profile{}, errLSP(ErrorCodeCapabilityUnavailable, fmt.Sprintf("file %q does not match requested LSP profile %q", relFile, prof.Name))
		}
		return prof, nil
	}
	if relFile != "" {
		for _, name := range slices.Sorted(maps.Keys(m.cfg.Profiles)) {
			prof, ok := LookupProfileExact(name)
			if !ok || !prof.SupportsFile(relFile) {
				continue
			}
			prof.ExpectedSHA256 = m.cfg.Profiles[name].BinarySHA256
			return prof, nil
		}
		return Profile{}, errLSP(ErrorCodeCapabilityUnavailable, fmt.Sprintf("no enabled LSP profile supports file %q", relFile))
	}
	if len(m.cfg.Profiles) == 1 {
		for name, pcfg := range m.cfg.Profiles {
			prof, ok := LookupProfileExact(name)
			if !ok {
				return Profile{}, errLSP(ErrorCodeCapabilityUnavailable, "configured LSP profile is unavailable")
			}
			prof.ExpectedSHA256 = pcfg.BinarySHA256
			return prof, nil
		}
	}
	return Profile{}, errLSP(ErrorCodeInvalidArgument, `operation "symbols" without "file" requires "profile" when multiple LSP profiles are enabled`)
}

func (m *Manager) getOrStartServer(ctx context.Context, key poolKey, profile *Profile, wsRoot string) (*pooledServer, error) {
	for {
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return nil, errLSP(ErrorCodeServerUnavailable, "LSP manager is closed")
		}
		if existing, ok := m.pool[key]; ok && existing.client.Alive() {
			existing.lastUsed = m.now()
			m.mu.Unlock()
			return existing, nil
		}
		if waitCh, busy := m.starting[key]; busy {
			m.mu.Unlock()
			select {
			case <-waitCh:
				continue
			case <-ctx.Done():
				return nil, wrapLSP(ErrorCodeRequestTimeout, "LSP server startup cancelled", ctx.Err())
			}
		}
		startDone := make(chan struct{})
		m.starting[key] = startDone
		m.mu.Unlock()

		srv, err := m.startPooledServer(ctx, key, profile, wsRoot)

		m.mu.Lock()
		delete(m.starting, key)
		close(startDone)
		m.mu.Unlock()
		return srv, err
	}
}

func (m *Manager) ensureBinaryProbed(ctx context.Context, profile *Profile, executable string) error {
	if m.prober == nil || profile == nil {
		return nil
	}
	var current probedBinary
	haveStat := false
	if info, err := os.Stat(executable); err == nil {
		current = probedBinary{
			path:    executable,
			modTime: info.ModTime().UnixNano(),
			size:    info.Size(),
		}
		haveStat = true
		m.mu.Lock()
		cached, ok := m.probed[profile.Name]
		m.mu.Unlock()
		if ok && cached == current {
			return nil
		}
	}
	if err := m.prober(ctx, profile, executable); err != nil {
		return err
	}
	if haveStat {
		m.mu.Lock()
		m.probed[profile.Name] = current
		m.mu.Unlock()
	}
	return nil
}

func (m *Manager) startPooledServer(ctx context.Context, key poolKey, profile *Profile, wsRoot string) (*pooledServer, error) {
	executable, err := m.resolver(profile)
	if err != nil {
		return nil, err
	}
	if err := m.ensureBinaryProbed(ctx, profile, executable); err != nil {
		return nil, err
	}

	procCtx, procCancel := context.WithCancel(context.WithoutCancel(ctx))
	starterFn := m.starter
	if key.unconfined && m.unconfinedStarter != nil {
		starterFn = m.unconfinedStarter
	}
	transport, err := starterFn(procCtx, profile, executable, wsRoot, &m.cfg)
	if err != nil {
		procCancel()
		return nil, err
	}
	client := newJSONRPCClient(transport, m.cfg.MaxMessageBytes, m.containsSecret)
	srv := &pooledServer{
		client:     client,
		procCancel: procCancel,
		lastUsed:   m.now(),
		docVersion: make(map[string]int),
		docDigest:  make(map[string]string),
	}

	startCtx, cancel := context.WithTimeout(ctx, time.Duration(m.cfg.StartupTimeout))
	defer cancel()

	initParams := map[string]any{
		"processId": nil,
		"rootUri":   filePathToURI(wsRoot),
		"capabilities": map[string]any{
			"textDocument": map[string]any{
				"publishDiagnostics": map[string]any{},
				"definition":         map[string]any{},
				"references":         map[string]any{},
				"documentSymbol":     map[string]any{"hierarchicalDocumentSymbolSupport": true},
			},
			"workspace": map[string]any{
				"symbol": map[string]any{},
			},
		},
	}
	if _, err := client.Call(startCtx, "initialize", initParams); err != nil {
		closeServer(ctx, srv)
		if fault.HasCode(err, ErrorCodeProtocolInvalid) || fault.HasCode(err, ErrorCodeResultInvalid) {
			return nil, err
		}
		return nil, wrapLSP(ErrorCodeServerUnavailable, "LSP initialize failed", err)
	}
	if err := client.Notify("initialized", map[string]any{}); err != nil {
		closeServer(ctx, srv)
		if fault.HasCode(err, ErrorCodeProtocolInvalid) {
			return nil, err
		}
		return nil, wrapLSP(ErrorCodeServerUnavailable, "LSP initialized notification failed", err)
	}

	var evicted, replaced *pooledServer
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		closeServer(ctx, srv)
		return nil, errLSP(ErrorCodeServerUnavailable, "LSP manager is closed")
	}
	if existing, ok := m.pool[key]; ok {
		if existing.client.Alive() {
			existing.lastUsed = m.now()
			m.mu.Unlock()
			closeServer(ctx, srv)
			return existing, nil
		}
		replaced = existing
		delete(m.pool, key)
	}
	if len(m.pool) >= maxPooledServers {
		evicted = m.evictLRULocked()
	}
	m.pool[key] = srv
	m.mu.Unlock()

	if replaced != nil {
		closeServer(ctx, replaced)
	}
	if evicted != nil {
		closeServer(ctx, evicted)
	}
	return srv, nil
}

func (m *Manager) evictLRULocked() *pooledServer {
	var oldestKey poolKey
	var oldestSrv *pooledServer
	for k, s := range m.pool {
		if oldestSrv == nil || s.lastUsed.Before(oldestSrv.lastUsed) {
			oldestKey = k
			oldestSrv = s
		}
	}
	if oldestSrv != nil {
		delete(m.pool, oldestKey)
	}
	return oldestSrv
}

func (m *Manager) evictServer(ctx context.Context, key poolKey, srv *pooledServer) {
	m.mu.Lock()
	if cur, ok := m.pool[key]; ok && cur == srv {
		delete(m.pool, key)
	}
	m.mu.Unlock()
	closeServer(ctx, srv)
}

func closeServer(ctx context.Context, srv *pooledServer) {
	if srv == nil {
		return
	}
	closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if srv.client != nil {
		_ = srv.client.Close(closeCtx)
	}
	if srv.procCancel != nil {
		srv.procCancel()
	}
}

func syncDocument(srv *pooledServer, uri, langID, content, digest string) error {
	prevDigest, opened := srv.docDigest[uri]
	if opened && prevDigest == digest {
		return nil
	}
	srv.client.ClearDiagnostics(uri)
	if !opened {
		srv.docVersion[uri] = 1
		srv.docDigest[uri] = digest
		return srv.client.Notify("textDocument/didOpen", map[string]any{
			"textDocument": map[string]any{
				"uri":        uri,
				"languageId": langID,
				"version":    1,
				"text":       content,
			},
		})
	}
	ver := srv.docVersion[uri] + 1
	srv.docVersion[uri] = ver
	srv.docDigest[uri] = digest
	return srv.client.Notify("textDocument/didChange", map[string]any{
		"textDocument": map[string]any{
			"uri":     uri,
			"version": ver,
		},
		"contentChanges": []map[string]any{
			{"text": content},
		},
	})
}

func (m *Manager) queryDiagnostics(ctx context.Context, srv *pooledServer, wsRoot, docURI string, maxResults int, out *QueryResult) error {
	waitCap := min(diagnosticsWaitCap, time.Duration(m.cfg.RequestTimeout))
	rawDiags, err := srv.client.WaitDiagnostics(ctx, docURI, waitCap)
	if err != nil {
		return err
	}
	relFile, err := uriToRelativeWorkspacePath(docURI, wsRoot)
	if err != nil {
		return err
	}
	if m.containsSecret(relFile) {
		return errLSP(ErrorCodeResultInvalid, "LSP diagnostic path contained sensitive data")
	}
	diags := make([]Diagnostic, 0, min(len(rawDiags), maxResults))
	for i := range rawDiags {
		if len(diags) >= maxResults {
			out.Truncated = true
			break
		}
		d := &rawDiags[i]
		rawCode := rawDiagnosticCode(d.Code)
		if m.containsSecret(d.Message) || m.containsSecret(d.Source) || m.containsSecret(rawCode) {
			return errLSP(ErrorCodeResultInvalid, "LSP diagnostic output contained sensitive data")
		}
		diags = append(diags, Diagnostic{
			File:     relFile,
			Severity: diagnosticSeverityName(d.Severity),
			Code:     truncateRunes(rawCode, 64),
			Source:   truncateRunes(d.Source, 64),
			Message:  truncateRunes(d.Message, maxDiagnosticRunes),
			Range:    normalizeRange(d.Range),
		})
	}
	out.Diagnostics = diags
	return nil
}

func (m *Manager) queryLocations(ctx context.Context, srv *pooledServer, method, wsRoot, docURI string, line, col int, includeDecl bool, maxResults int, out *QueryResult) error {
	params := map[string]any{
		"textDocument": map[string]any{"uri": docURI},
		"position": map[string]any{
			"line":      max(line-1, 0),
			"character": max(col-1, 0),
		},
	}
	if includeDecl {
		params["context"] = map[string]any{"includeDeclaration": true}
	}
	raw, err := srv.client.Call(ctx, method, params)
	if err != nil {
		return err
	}
	rawLocs, err := decodeLocations(raw)
	if err != nil {
		return wrapLSP(ErrorCodeProtocolInvalid, "decode LSP locations", err)
	}
	locs := make([]Location, 0, min(len(rawLocs), maxResults))
	for i := range rawLocs {
		if len(locs) >= maxResults {
			out.Truncated = true
			break
		}
		rel, uriErr := uriToRelativeWorkspacePath(rawLocs[i].URI, wsRoot)
		if uriErr != nil {
			return uriErr
		}
		if m.containsSecret(rel) {
			return errLSP(ErrorCodeResultInvalid, "LSP location path contained sensitive data")
		}
		locs = append(locs, Location{
			File:  rel,
			Range: normalizeRange(rawLocs[i].Range),
		})
	}
	out.Locations = locs
	return nil
}

func (m *Manager) querySymbols(ctx context.Context, srv *pooledServer, wsRoot, docURI, query string, maxResults int, out *QueryResult) error {
	var raw json.RawMessage
	var err error
	if docURI != "" {
		raw, err = srv.client.Call(ctx, "textDocument/documentSymbol", map[string]any{
			"textDocument": map[string]any{"uri": docURI},
		})
	} else {
		raw, err = srv.client.Call(ctx, "workspace/symbol", map[string]any{
			"query": query,
		})
	}
	if err != nil {
		return err
	}
	if len(raw) == 0 || string(raw) == "null" {
		out.Symbols = []Symbol{}
		return nil
	}
	if docURI != "" && !isSymbolInformationArray(raw) {
		relFile, uriErr := uriToRelativeWorkspacePath(docURI, wsRoot)
		if uriErr != nil {
			return uriErr
		}
		if m.containsSecret(relFile) {
			return errLSP(ErrorCodeResultInvalid, "LSP symbol path contained sensitive data")
		}
		var docSyms []lspDocumentSymbol
		if uErr := json.Unmarshal(raw, &docSyms); uErr != nil {
			return wrapLSP(ErrorCodeProtocolInvalid, "decode LSP document symbols", uErr)
		}
		syms := make([]Symbol, 0, min(len(docSyms), maxResults))
		lowerQuery := strings.ToLower(query)
		var flatten func(list []lspDocumentSymbol, container string, depth int) error
		flatten = func(list []lspDocumentSymbol, container string, depth int) error {
			if depth > maxSymbolDepth {
				return errLSP(ErrorCodeResultInvalid, "LSP symbol nesting exceeds depth limit")
			}
			for i := range list {
				item := &list[i]
				if m.containsSecret(item.Name) || m.containsSecret(container) {
					return errLSP(ErrorCodeResultInvalid, "LSP symbol output contained sensitive data")
				}
				name := truncateRunes(item.Name, maxSymbolNameRunes)
				if lowerQuery == "" || strings.Contains(strings.ToLower(name), lowerQuery) {
					if len(syms) >= maxResults {
						out.Truncated = true
						return nil
					}
					syms = append(syms, Symbol{
						Name:      name,
						Kind:      symbolKindName(item.Kind),
						Container: container,
						File:      relFile,
						Range:     normalizeRange(item.Range),
					})
				}
				if len(item.Children) > 0 {
					if err := flatten(item.Children, name, depth+1); err != nil {
						return err
					}
					if out.Truncated {
						return nil
					}
				}
			}
			return nil
		}
		if err := flatten(docSyms, "", 0); err != nil {
			return err
		}
		out.Symbols = syms
		return nil
	}
	var infoSyms []lspSymbolInformation
	if err := json.Unmarshal(raw, &infoSyms); err != nil {
		return wrapLSP(ErrorCodeProtocolInvalid, "decode LSP symbols", err)
	}
	lowerQuery := strings.ToLower(query)
	syms := make([]Symbol, 0, min(len(infoSyms), maxResults))
	for i := range infoSyms {
		item := &infoSyms[i]
		rel, uriErr := uriToRelativeWorkspacePath(item.Location.URI, wsRoot)
		if uriErr != nil {
			return uriErr
		}
		if m.containsSecret(item.Name) || m.containsSecret(item.ContainerName) || m.containsSecret(rel) {
			return errLSP(ErrorCodeResultInvalid, "LSP symbol output contained sensitive data")
		}
		name := truncateRunes(item.Name, maxSymbolNameRunes)
		if docURI != "" && lowerQuery != "" && !strings.Contains(strings.ToLower(name), lowerQuery) {
			continue
		}
		if len(syms) >= maxResults {
			out.Truncated = true
			break
		}
		syms = append(syms, Symbol{
			Name:      name,
			Kind:      symbolKindName(item.Kind),
			Container: truncateRunes(item.ContainerName, maxSymbolNameRunes),
			File:      rel,
			Range:     normalizeRange(item.Location.Range),
		})
	}
	out.Symbols = syms
	return nil
}

func isSymbolInformationArray(raw json.RawMessage) bool {
	var probes []struct {
		Location *lspLocation `json:"location"`
	}
	if err := json.Unmarshal(raw, &probes); err != nil || len(probes) == 0 {
		return false
	}
	return probes[0].Location != nil && probes[0].Location.URI != ""
}

var unconfinedProjectRootMarkers = []string{
	".git",
	"go.mod",
	"pyproject.toml",
	"setup.py",
	"package.json",
	"tsconfig.json",
	"Cargo.toml",
	"compile_commands.json",
	"CMakeLists.txt",
}

const maxProjectRootWalkDepth = 64

func (m *Manager) resolveWorkspaceAndFile(delegatedWS, reqWS, reqFile string, unconfined bool) (wsRoot, targetFile string, err error) {
	trimmedWS := strings.TrimSpace(reqWS)
	trimmedFile := strings.TrimSpace(reqFile)
	if unconfined && trimmedWS == "" && filepath.IsAbs(trimmedFile) {
		return inferUnconfinedWorkspaceAndFile(trimmedFile)
	}
	wsRoot, err = m.resolveWorkspaceRoot(delegatedWS, reqWS, unconfined)
	if err != nil {
		return "", "", err
	}
	return wsRoot, reqFile, nil
}

func inferUnconfinedWorkspaceAndFile(reqFile string) (wsRoot, targetFile string, err error) {
	if strings.ContainsRune(reqFile, '\x00') {
		return "", "", errLSP(ErrorCodePolicyDenied, "file path escapes workspace")
	}
	if hasParentTraversalSegment(reqFile) {
		return "", "", errLSP(ErrorCodePolicyDenied, "file path must not contain parent traversal segments")
	}
	cleanFile := filepath.Clean(reqFile)
	base := filepath.Base(cleanFile)
	if base == "." || base == string(filepath.Separator) || base == "" {
		return "", "", errLSP(ErrorCodeInvalidArgument, "file path must name a file")
	}
	dirReal, err := filepath.EvalSymlinks(filepath.Dir(cleanFile))
	if err != nil {
		return "", "", errLSP(ErrorCodePolicyDenied, "workspace root does not exist or cannot be resolved")
	}
	info, err := os.Stat(dirReal)
	if err != nil || !info.IsDir() {
		return "", "", errLSP(ErrorCodePolicyDenied, "workspace root must be a directory")
	}
	wsRoot = findProjectRootFromDir(dirReal)
	return wsRoot, filepath.Join(dirReal, base), nil
}

func findProjectRootFromDir(startDir string) string {
	dir := startDir
	for range maxProjectRootWalkDepth {
		if hasProjectRootMarker(dir) {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return startDir
}

func hasProjectRootMarker(dir string) bool {
	for _, marker := range unconfinedProjectRootMarkers {
		if _, err := os.Lstat(filepath.Join(dir, marker)); err == nil {
			return true
		}
	}
	return false
}

func (m *Manager) resolveWorkspaceRoot(delegatedWS, reqWS string, unconfined bool) (string, error) {
	sub := strings.TrimSpace(reqWS)
	if strings.ContainsRune(sub, '\x00') {
		return "", errLSP(ErrorCodePolicyDenied, "workspace path contains invalid characters")
	}
	if unconfined && filepath.IsAbs(sub) {
		candReal, err := filepath.EvalSymlinks(filepath.Clean(sub))
		if err != nil {
			return "", errLSP(ErrorCodePolicyDenied, "workspace root does not exist or cannot be resolved")
		}
		info, err := os.Stat(candReal)
		if err != nil || !info.IsDir() {
			return "", errLSP(ErrorCodePolicyDenied, "workspace root must be a directory")
		}
		return candReal, nil
	}
	baseWorkspace := m.workspace
	if trimmedDelegated := strings.TrimSpace(delegatedWS); trimmedDelegated != "" && filepath.IsAbs(trimmedDelegated) {
		baseWorkspace = filepath.Clean(trimmedDelegated)
	}
	if baseWorkspace == "" {
		return "", errLSP(ErrorCodeCapabilityUnavailable, "workspace root is not configured")
	}
	baseReal, err := filepath.EvalSymlinks(baseWorkspace)
	if err != nil {
		return "", errLSP(ErrorCodeCapabilityUnavailable, "configured workspace root is unavailable")
	}
	baseInfo, err := os.Stat(baseReal)
	if err != nil || !baseInfo.IsDir() {
		return "", errLSP(ErrorCodeCapabilityUnavailable, "configured workspace root must be a directory")
	}
	if sub == "" || sub == "." {
		return baseReal, nil
	}
	var candidate string
	if filepath.IsAbs(sub) {
		if hasParentTraversalSegment(sub) {
			return "", errLSP(ErrorCodePolicyDenied, "workspace path must not contain parent traversal segments")
		}
		candidate = filepath.Clean(sub)
	} else {
		if err := workspace.ValidateRelative(sub); err != nil {
			return "", errLSP(ErrorCodePolicyDenied, "workspace path escapes configured workspace")
		}
		candidate = filepath.Join(baseReal, filepath.FromSlash(sub))
	}
	candReal, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", errLSP(ErrorCodePolicyDenied, "workspace root does not exist or cannot be resolved")
	}
	if !unconfined {
		rel, err := filepath.Rel(baseReal, candReal)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", errLSP(ErrorCodePolicyDenied, "workspace root escapes configured workspace")
		}
	}
	info, err := os.Stat(candReal)
	if err != nil || !info.IsDir() {
		return "", errLSP(ErrorCodePolicyDenied, "workspace root must be a directory")
	}
	return candReal, nil
}

func (m *Manager) readConfinedSourceFile(wsRoot, reqFile string) (relSlash, absPath, content, digest string, err error) {
	if strings.ContainsRune(reqFile, '\x00') {
		return "", "", "", "", errLSP(ErrorCodePolicyDenied, "file path escapes workspace")
	}
	target := reqFile
	if filepath.IsAbs(target) {
		if hasParentTraversalSegment(target) {
			return "", "", "", "", errLSP(ErrorCodePolicyDenied, "file path must not contain parent traversal segments")
		}
		rel, relErr := filepath.Rel(wsRoot, filepath.Clean(target))
		if relErr != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", "", "", "", errLSP(ErrorCodePolicyDenied, "file path escapes workspace")
		}
		target = filepath.ToSlash(rel)
	}
	if err := workspace.ValidateRelative(target); err != nil {
		return "", "", "", "", errLSP(ErrorCodePolicyDenied, "file path escapes workspace")
	}
	cleanRel := filepath.ToSlash(filepath.Clean(target))
	if cleanRel == "." || cleanRel == "" {
		return "", "", "", "", errLSP(ErrorCodeInvalidArgument, "file path must name a file")
	}

	f, openErr := openConfinedRegularFile(wsRoot, cleanRel)
	if openErr != nil {
		return "", "", "", "", openErr
	}
	defer func() { _ = f.Close() }()

	maxBytes := int64(maxSourceFileBytes)
	if capFromMsg := int64(m.cfg.MaxMessageBytes / 2); capFromMsg > 0 && capFromMsg < maxBytes {
		maxBytes = capFromMsg
	}

	info, sErr := f.Stat()
	if sErr != nil || !info.Mode().IsRegular() {
		return "", "", "", "", errLSP(ErrorCodePolicyDenied, "source file must be a regular file")
	}
	if info.Size() > maxBytes {
		return "", "", "", "", errLSP(ErrorCodeResultTooLarge, "source file exceeds maximum size limit")
	}
	data, rErr := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if rErr != nil {
		return "", "", "", "", errLSP(ErrorCodeServerUnavailable, "failed to read source file")
	}
	if int64(len(data)) > maxBytes {
		return "", "", "", "", errLSP(ErrorCodeResultTooLarge, "source file exceeds maximum size limit")
	}
	sum := sha256.Sum256(data)
	abs := filepath.Join(wsRoot, filepath.FromSlash(cleanRel))
	realAbs, evalErr := filepath.EvalSymlinks(abs)
	if evalErr != nil {
		return "", "", "", "", errLSP(ErrorCodePolicyDenied, "source file path cannot be resolved within workspace")
	}
	checkRel, relErr := filepath.Rel(wsRoot, realAbs)
	if relErr != nil || checkRel == "." || checkRel == ".." || strings.HasPrefix(checkRel, ".."+string(filepath.Separator)) {
		return "", "", "", "", errLSP(ErrorCodePolicyDenied, "source file escapes workspace via symlink")
	}
	return filepath.ToSlash(checkRel), realAbs, string(data), hex.EncodeToString(sum[:]), nil
}

func (m *Manager) containsSecret(s string) bool {
	if s == "" {
		return false
	}
	var screen secret.Screen
	if m != nil && m.vault != nil {
		screen = m.vault
	}
	_, matched := secret.MatchSensitive(s, screen)
	return matched
}

func filePathToURI(absPath string) string {
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(absPath)}
	return u.String()
}

func uriToRelativeWorkspacePath(rawURI, wsRoot string) (string, error) {
	if hasControlByte(rawURI) {
		return "", errLSP(ErrorCodeResultInvalid, "LSP server returned URI with control characters")
	}
	parsed, err := url.Parse(rawURI)
	if err != nil || parsed.Scheme != "file" || parsed.Opaque != "" || parsed.Host != "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Path == "" {
		return "", errLSP(ErrorCodeResultInvalid, "LSP server returned invalid file URI")
	}
	if hasControlByte(parsed.Path) {
		return "", errLSP(ErrorCodeResultInvalid, "LSP server returned URI path with control characters")
	}
	for _, seg := range strings.Split(parsed.Path, "/") {
		if seg == ".." {
			return "", errLSP(ErrorCodeResultInvalid, "LSP server returned URI with parent traversal")
		}
	}
	fsPath := filepath.Clean(filepath.FromSlash(parsed.Path))
	if !filepath.IsAbs(fsPath) {
		return "", errLSP(ErrorCodeResultInvalid, "LSP server returned non-absolute file URI")
	}
	rel, err := filepath.Rel(wsRoot, fsPath)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errLSP(ErrorCodeResultInvalid, "LSP server returned path outside declared workspace")
	}
	realPath, err := filepath.EvalSymlinks(fsPath)
	if err != nil {
		return "", errLSP(ErrorCodeResultInvalid, "LSP server returned unresolvable path")
	}
	realRel, err := filepath.Rel(wsRoot, realPath)
	if err != nil || realRel == "." || realRel == ".." || strings.HasPrefix(realRel, ".."+string(filepath.Separator)) {
		return "", errLSP(ErrorCodeResultInvalid, "LSP server returned symlink escaping workspace")
	}
	return filepath.ToSlash(realRel), nil
}

func hasParentTraversalSegment(p string) bool {
	return slices.Contains(strings.Split(filepath.ToSlash(p), "/"), "..")
}

func hasControlByte(s string) bool {
	for i := range len(s) {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func decodeLocations(raw json.RawMessage) ([]lspLocation, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var list []lspLocation
	if err := json.Unmarshal(raw, &list); err == nil {
		return list, nil
	}
	var single lspLocation
	if err := json.Unmarshal(raw, &single); err == nil && single.URI != "" {
		return []lspLocation{single}, nil
	}
	var links []struct {
		TargetURI   string   `json:"targetUri"`
		TargetRange lspRange `json:"targetSelectionRange"`
	}
	if err := json.Unmarshal(raw, &links); err == nil {
		out := make([]lspLocation, 0, len(links))
		for i := range links {
			if links[i].TargetURI != "" {
				out = append(out, lspLocation{URI: links[i].TargetURI, Range: links[i].TargetRange})
			}
		}
		return out, nil
	}
	return nil, errLSP(ErrorCodeProtocolInvalid, "unrecognized LSP location payload")
}

func normalizeRange(r lspRange) Range {
	return Range{
		Start: Position{Line: max(r.Start.Line, 0) + 1, Character: max(r.Start.Character, 0) + 1},
		End:   Position{Line: max(r.End.Line, 0) + 1, Character: max(r.End.Character, 0) + 1},
	}
}

func diagnosticSeverityName(sev int) string {
	switch sev {
	case 1:
		return "error"
	case 2:
		return "warning"
	case 3:
		return "information"
	case 4:
		return "hint"
	default:
		return "unknown"
	}
}

func rawDiagnosticCode(code any) string {
	if code == nil {
		return ""
	}
	return fmt.Sprint(code)
}

func symbolKindName(kind int) string {
	switch kind {
	case 1:
		return "file"
	case 2:
		return "module"
	case 3:
		return "namespace"
	case 4:
		return "package"
	case 5:
		return "class"
	case 6:
		return "method"
	case 7:
		return "property"
	case 8:
		return "field"
	case 9:
		return "constructor"
	case 10:
		return "enum"
	case 11:
		return "interface"
	case 12:
		return "function"
	case 13:
		return "variable"
	case 14:
		return "constant"
	case 23:
		return "struct"
	default:
		return "symbol"
	}
}

func truncateRunes(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes])
}
