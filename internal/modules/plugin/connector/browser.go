package connector

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"

	"github.com/anggasct/aura/internal/modules/plugin/auth"
)

const (
	BackendKindConnector = "connector"
	BackendKindBrowser   = "browser"
	CapabilityBrowserV1  = "browser_v1"

	maxBrowserSelectorBytes   = 512
	maxBrowserFillValueBytes  = 16384
	maxBrowserRPCShotBytes    = 512 << 10
	maxBrowserRPCDOMBytes     = 48 << 10
	browserWaitUntilLoad      = "load"
	browserWaitUntilNetIdle   = "network_idle"
	browserActionNavigate     = "navigate"
	browserActionScreenshot   = "screenshot"
	browserActionClick        = "click"
	browserActionFill         = "fill"
	browserResultTooLargeCode = "response_too_large"
)

type BrowserCookie struct {
	Name     string
	Value    string
	Domain   string
	Path     string
	Secure   bool
	HTTPOnly bool
	SameSite string
	Expires  float64
}

type BrowserSessionSpec struct {
	AllowedHostPorts []string
	Cookies          []BrowserCookie
}

type BrowserNavigateParams struct {
	URL       string
	WaitUntil string
}

type BrowserScreenshotParams struct {
	Selector string
	FullPage bool
	MaxBytes int64
}

type BrowserClickParams struct {
	Selector    string
	ExpectedURL string
}

type BrowserFillParams struct {
	Selector    string
	ExpectedURL string
	Value       string
}

type BrowserSnapshot struct {
	URL       string
	Title     string
	Text      string
	Truncated bool
}

type BrowserPrecheckError struct {
	Code   string
	Detail string
}

func (e *BrowserPrecheckError) Error() string {
	return e.Code + ": " + e.Detail
}

type BrowserUnavailableError struct {
	Detail string
}

func (e *BrowserUnavailableError) Error() string {
	return e.Detail
}

type BrowserSession interface {
	Navigate(ctx context.Context, params BrowserNavigateParams) (BrowserSnapshot, error)
	Screenshot(ctx context.Context, params BrowserScreenshotParams) ([]byte, error)
	Click(ctx context.Context, params BrowserClickParams) (BrowserSnapshot, error)
	Fill(ctx context.Context, params BrowserFillParams) (BrowserSnapshot, error)
	Close(ctx context.Context) error
}

type BrowserOpener interface {
	OpenSession(ctx context.Context, spec *BrowserSessionSpec) (BrowserSession, error)
}

type browserCallRuntime struct {
	session      BrowserSession
	hasNavigated bool
	cookieValues []string
}

func (r *browserCallRuntime) close(ctx context.Context) {
	if r == nil || r.session == nil {
		return
	}
	_ = r.session.Close(context.WithoutCancel(ctx))
	r.session = nil
}

func (h *host) ensureBrowserSession(callCtx, ctx context.Context, rt *browserCallRuntime) *callFailure {
	if rt.session != nil {
		return nil
	}
	if h.browserOpener == nil {
		return failf(ErrBackendUnavailable, "browser automation runtime is not available")
	}
	spec := &BrowserSessionSpec{
		AllowedHostPorts: slices.Clone(h.cfg.Egress),
	}
	if provider, ok := h.cfg.Auth.(auth.BrowserCookieProvider); ok {
		cookies, err := provider.Cookies(callCtx)
		if err != nil {
			return authFailure(err)
		}
		spec.Cookies = make([]BrowserCookie, 0, len(cookies))
		for i := range cookies {
			c := cookies[i]
			spec.Cookies = append(spec.Cookies, BrowserCookie{
				Name:     c.Name,
				Value:    c.Value,
				Domain:   c.Domain,
				Path:     c.Path,
				Secure:   c.Secure,
				HTTPOnly: c.HTTPOnly,
				SameSite: c.SameSite,
				Expires:  c.Expires,
			})
			if len(c.Value) >= auth.MinBrowserSecretLen {
				rt.cookieValues = append(rt.cookieValues, c.Value)
			}
		}
	}
	sess, err := h.browserOpener.OpenSession(callCtx, spec)
	if err != nil {
		var unavail *BrowserUnavailableError
		if errors.As(err, &unavail) {
			return failf(ErrBackendUnavailable, unavail.Detail)
		}
		if ctx.Err() != nil {
			return wrapFailure(ErrBackendUnavailable, ctx.Err(), "the call was cancelled")
		}
		if callCtx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
			fail := failf(ErrRPCLimit, "opening browser session timed out")
			fail.timeout = true
			return fail
		}
		return failf(ErrBackendUnavailable, "isolated browser session could not open")
	}
	rt.session = sess
	return nil
}

func (h *host) performBrowser(callCtx, ctx context.Context, tool *Tool, state *callState, rt *browserCallRuntime, req *browserMessage) (*browserResultMessage, *callFailure) {
	if fail := validateBrowserMessage(req); fail != nil {
		return nil, fail
	}
	switch req.Action {
	case browserActionNavigate:
		return h.performBrowserNavigate(callCtx, ctx, state, rt, req)
	case browserActionScreenshot:
		return h.performBrowserScreenshot(callCtx, ctx, state, rt, req)
	case browserActionClick, browserActionFill:
		return h.performBrowserMutation(callCtx, ctx, tool, state, rt, req)
	default:
		return nil, invalid()
	}
}

func validateBrowserMessage(req *browserMessage) *callFailure {
	if req == nil {
		return invalid()
	}
	switch req.Action {
	case browserActionNavigate:
		if req.URL == "" || len(req.URL) > maxURLBytes {
			return invalid()
		}
		if req.WaitUntil != "" && req.WaitUntil != browserWaitUntilLoad && req.WaitUntil != browserWaitUntilNetIdle {
			return invalid()
		}
		if req.Selector != "" || req.ExpectedURL != "" || req.Value != nil || req.FullPage {
			return invalid()
		}
	case browserActionScreenshot:
		if req.URL != "" || req.WaitUntil != "" || req.ExpectedURL != "" || req.Value != nil {
			return invalid()
		}
		if req.Selector != "" && (strings.TrimSpace(req.Selector) == "" || len(req.Selector) > maxBrowserSelectorBytes) {
			return invalid()
		}
	case browserActionClick:
		if strings.TrimSpace(req.Selector) == "" || len(req.Selector) > maxBrowserSelectorBytes {
			return invalid()
		}
		if req.ExpectedURL == "" || len(req.ExpectedURL) > maxURLBytes {
			return invalid()
		}
		if req.URL != "" || req.WaitUntil != "" || req.Value != nil || req.FullPage {
			return invalid()
		}
	case browserActionFill:
		if strings.TrimSpace(req.Selector) == "" || len(req.Selector) > maxBrowserSelectorBytes {
			return invalid()
		}
		if req.ExpectedURL == "" || len(req.ExpectedURL) > maxURLBytes {
			return invalid()
		}
		if req.Value == nil || len(*req.Value) > maxBrowserFillValueBytes {
			return invalid()
		}
		if req.URL != "" || req.WaitUntil != "" || req.FullPage {
			return invalid()
		}
	default:
		return invalid()
	}
	return nil
}

func (h *host) validateBrowserTargetURL(rawURL string) (string, bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return "browser_invalid_argument", false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "https" && scheme != "http" {
		return "browser_invalid_argument", false
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "" {
		return "browser_invalid_argument", false
	}
	port := parsed.Port()
	if port == "" {
		if scheme == "http" {
			port = "80"
		} else {
			port = "443"
		}
	}
	if scheme == "http" {
		if port != "80" || h.credited[host+":443"] || !h.allowed[host+":80"] {
			return "egress_denied", false
		}
		return "", true
	}
	key := host + ":" + port
	if !h.allowed[key] {
		return "egress_denied", false
	}
	return "", true
}

func (h *host) isCreditedBrowserURL(rawURL string) bool {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Host == "" {
		return false
	}
	return h.credited[strings.ToLower(parsed.Hostname())+":443"]
}

func hexNibble(b byte) (byte, bool) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', true
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10, true
	case b >= 'A' && b <= 'F':
		return b - 'A' + 10, true
	default:
		return 0, false
	}
}

func tolerantPercentDecode(raw string, plusAsSpace bool) string {
	var out strings.Builder
	out.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] == '%' && i+2 < len(raw) {
			hi, okHi := hexNibble(raw[i+1])
			lo, okLo := hexNibble(raw[i+2])
			if okHi && okLo {
				out.WriteByte((hi << 4) | lo)
				i += 2
				continue
			}
		}
		if plusAsSpace && raw[i] == '+' {
			out.WriteByte(' ')
			continue
		}
		out.WriteByte(raw[i])
	}
	return out.String()
}

func containsCookieSecret(raw string, secrets []string) bool {
	if len(secrets) == 0 {
		return false
	}
	decPath := tolerantPercentDecode(raw, false)
	decQuery := tolerantPercentDecode(raw, true)
	candidates := []string{raw, decPath, decQuery}
	if decTwice := tolerantPercentDecode(decPath, false); decTwice != decPath {
		candidates = append(candidates, decTwice)
	}
	if decQueryTwice := tolerantPercentDecode(decQuery, true); decQueryTwice != decQuery {
		candidates = append(candidates, decQueryTwice)
	}
	for _, c := range candidates {
		for _, sec := range secrets {
			if sec != "" && strings.Contains(c, sec) {
				return true
			}
		}
	}
	return false
}

func (h *host) performBrowserNavigate(callCtx, ctx context.Context, state *callState, rt *browserCallRuntime, req *browserMessage) (*browserResultMessage, *callFailure) {
	if errCode, ok := h.validateBrowserTargetURL(req.URL); !ok {
		return &browserResultMessage{V: Version, Type: typeBrowserResult, Call: state.id, Error: errCode}, nil
	}
	if fail := h.ensureBrowserSession(callCtx, ctx, rt); fail != nil {
		return nil, fail
	}
	if containsCookieSecret(req.URL, rt.cookieValues) {
		return &browserResultMessage{V: Version, Type: typeBrowserResult, Call: state.id, Error: "browser_policy_denied"}, nil
	}
	snap, err := rt.session.Navigate(callCtx, BrowserNavigateParams{
		URL:       req.URL,
		WaitUntil: req.WaitUntil,
	})
	if err != nil {
		return h.handleReadBrowserError(callCtx, ctx, state, err)
	}
	rt.hasNavigated = true
	return &browserResultMessage{
		V:         Version,
		Type:      typeBrowserResult,
		Call:      state.id,
		URL:       snap.URL,
		Title:     snap.Title,
		Text:      snap.Text,
		Truncated: snap.Truncated,
	}, nil
}

func (h *host) performBrowserScreenshot(callCtx, ctx context.Context, state *callState, rt *browserCallRuntime, req *browserMessage) (*browserResultMessage, *callFailure) {
	if !rt.hasNavigated || rt.session == nil {
		return &browserResultMessage{V: Version, Type: typeBrowserResult, Call: state.id, Error: "browser_not_found"}, nil
	}
	rawPNG, err := rt.session.Screenshot(callCtx, BrowserScreenshotParams{
		Selector: req.Selector,
		FullPage: req.FullPage,
		MaxBytes: maxBrowserRPCShotBytes,
	})
	if err != nil {
		return h.handleReadBrowserError(callCtx, ctx, state, err)
	}
	encoded := base64.StdEncoding.EncodeToString(rawPNG)
	resp := &browserResultMessage{
		V:             Version,
		Type:          typeBrowserResult,
		Call:          state.id,
		ScreenshotB64: encoded,
	}
	rawResp, marshalErr := json.Marshal(resp)
	if marshalErr != nil {
		return nil, failf(ErrRequestFailed, "encoding screenshot response failed")
	}
	if int64(len(rawResp)) > h.cfg.MaxMessageBytes {
		return &browserResultMessage{V: Version, Type: typeBrowserResult, Call: state.id, Error: browserResultTooLargeCode}, nil
	}
	return resp, nil
}

func (h *host) handleReadBrowserError(callCtx, ctx context.Context, state *callState, err error) (*browserResultMessage, *callFailure) {
	var unavail *BrowserUnavailableError
	if errors.As(err, &unavail) {
		return nil, failf(ErrBackendUnavailable, unavail.Detail)
	}
	var pe *BrowserPrecheckError
	if errors.As(err, &pe) {
		return &browserResultMessage{V: Version, Type: typeBrowserResult, Call: state.id, Error: pe.Code}, nil
	}
	if ctx.Err() != nil {
		return nil, wrapFailure(ErrBackendUnavailable, ctx.Err(), "the call was cancelled")
	}
	if callCtx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
		fail := failf(ErrRPCLimit, "the browser action exceeded its time limit")
		fail.timeout = true
		return nil, fail
	}
	return nil, failf(ErrRequestFailed, "the browser action failed")
}

func isSafePrecheckCode(code string) bool {
	switch code {
	case "browser_not_found", "browser_selector_ambiguous", "browser_url_mismatch", "browser_invalid_argument":
		return true
	default:
		return false
	}
}

func (h *host) performBrowserMutation(callCtx, ctx context.Context, tool *Tool, state *callState, rt *browserCallRuntime, req *browserMessage) (*browserResultMessage, *callFailure) {
	if !tool.Effect {
		return nil, failf(ErrTierViolation, "a read tool cannot perform mutating browser actions")
	}
	if errCode, ok := h.validateBrowserTargetURL(req.ExpectedURL); !ok {
		if state.sent {
			return nil, failf(ErrRequestFailed, "a subsequent mutating browser action failed target validation after an earlier mutation")
		}
		state.lastMutation = mutationRefused
		return &browserResultMessage{V: Version, Type: typeBrowserResult, Call: state.id, Error: errCode}, nil
	}
	if !rt.hasNavigated || rt.session == nil {
		if state.sent {
			return nil, failf(ErrRequestFailed, "no active navigated browser page after an earlier mutation")
		}
		state.lastMutation = mutationRefused
		return &browserResultMessage{V: Version, Type: typeBrowserResult, Call: state.id, Error: "browser_not_found"}, nil
	}
	if req.Action == browserActionFill && req.Value != nil && !h.isCreditedBrowserURL(req.ExpectedURL) && containsCookieSecret(*req.Value, rt.cookieValues) {
		if state.sent {
			return nil, failf(ErrRequestFailed, "a subsequent browser fill value failed policy screening after an earlier mutation")
		}
		state.lastMutation = mutationRefused
		return &browserResultMessage{V: Version, Type: typeBrowserResult, Call: state.id, Error: "browser_policy_denied"}, nil
	}

	var (
		snap BrowserSnapshot
		err  error
	)
	if req.Action == browserActionClick {
		snap, err = rt.session.Click(callCtx, BrowserClickParams{
			Selector:    req.Selector,
			ExpectedURL: req.ExpectedURL,
		})
	} else {
		snap, err = rt.session.Fill(callCtx, BrowserFillParams{
			Selector:    req.Selector,
			ExpectedURL: req.ExpectedURL,
			Value:       *req.Value,
		})
	}
	if err != nil {
		var unavail *BrowserUnavailableError
		if errors.As(err, &unavail) {
			if state.sent {
				return nil, failf(ErrRequestFailed, unavail.Detail)
			}
			return nil, failf(ErrBackendUnavailable, unavail.Detail)
		}
		var pe *BrowserPrecheckError
		if errors.As(err, &pe) && isSafePrecheckCode(pe.Code) {
			if state.sent {
				return nil, failf(ErrRequestFailed, "a subsequent browser mutation failed precheck after an earlier mutation")
			}
			state.lastMutation = mutationRefused
			return &browserResultMessage{V: Version, Type: typeBrowserResult, Call: state.id, Error: pe.Code}, nil
		}
		state.sent = true
		if ctx.Err() != nil {
			return nil, wrapFailure(ErrBackendUnavailable, ctx.Err(), "the call was cancelled")
		}
		if callCtx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
			fail := failf(ErrRPCLimit, "the mutating browser action exceeded its time limit")
			fail.timeout = true
			return nil, fail
		}
		return nil, failf(ErrRequestFailed, "the mutating browser action did not confirm completion")
	}

	state.sent = true
	state.lastMutation = mutationAccepted
	return &browserResultMessage{
		V:         Version,
		Type:      typeBrowserResult,
		Call:      state.id,
		URL:       snap.URL,
		Title:     snap.Title,
		Text:      snap.Text,
		Truncated: snap.Truncated,
	}, nil
}
