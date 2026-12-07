package cdp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strings"
	"time"
)

const (
	WaitUntilLoad        = "load"
	WaitUntilNetworkIdle = "network_idle"
	directDownloadErr    = "net::ERR_ABORTED"
	networkIdleQuiet     = 300 * time.Millisecond
)

type DOMSnapshot struct {
	URL       string `json:"url"`
	Title     string `json:"title"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
}

type NavigateOutcome struct {
	FrameID        string
	DirectDownload bool
	DownloadURL    string
}

type DownloadBeginEvent struct {
	GUID              string `json:"guid"`
	URL               string `json:"url"`
	SuggestedFilename string `json:"suggestedFilename"`
}

type DownloadProgressEvent struct {
	GUID          string  `json:"guid"`
	TotalBytes    float64 `json:"totalBytes"`
	ReceivedBytes float64 `json:"receivedBytes"`
	State         string  `json:"state"`
}

type Cookie struct {
	Name     string  `json:"name"`
	Value    string  `json:"value"`
	URL      string  `json:"url,omitempty"`
	Domain   string  `json:"domain,omitempty"`
	Path     string  `json:"path,omitempty"`
	Secure   bool    `json:"secure,omitempty"`
	HTTPOnly bool    `json:"httpOnly,omitempty"`
	SameSite string  `json:"sameSite,omitempty"`
	Expires  float64 `json:"expires,omitempty"`
}

type PrecheckError struct {
	Code   ErrorCode
	Detail string
}

func (e *PrecheckError) Error() string {
	return fmt.Sprintf("%s: %s", e.Code, e.Detail)
}

func NormalizeComparableURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", Errorf(ErrorCodeInvalidArgument, "invalid URL")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", Errorf(ErrorCodeInvalidArgument, "URL scheme must be http or https")
	}
	if u.User != nil {
		return "", Errorf(ErrorCodeInvalidArgument, "URL must not contain credentials")
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return "", Errorf(ErrorCodeInvalidArgument, "URL host must not be empty")
	}
	port := u.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	hostPort := host
	if port != "" {
		hostPort = host + ":" + port
	}
	pathPart := u.EscapedPath()
	if pathPart == "" {
		pathPart = "/"
	}
	normalized := scheme + "://" + hostPort + pathPart
	if u.RawQuery != "" {
		normalized += "?" + u.RawQuery
	}
	return normalized, nil
}

func (c *Client) CreateBrowserContext(ctx context.Context) (string, error) {
	var res struct {
		BrowserContextID string `json:"browserContextId"`
	}
	if err := c.Call(ctx, "", "Target.createBrowserContext", map[string]any{"disposeOnDetach": true}, &res); err != nil {
		return "", err
	}
	if res.BrowserContextID == "" {
		return "", Errorf(ErrorCodeProcessFailed, "empty browserContextId")
	}
	return res.BrowserContextID, nil
}

func (c *Client) DisposeBrowserContext(ctx context.Context, contextID string) error {
	if contextID == "" {
		return nil
	}
	return c.Call(ctx, "", "Target.disposeBrowserContext", map[string]any{"browserContextId": contextID}, nil)
}

func (c *Client) CreateTarget(ctx context.Context, contextID, initialURL string) (string, error) {
	if initialURL == "" {
		initialURL = "about:blank"
	}
	var res struct {
		TargetID string `json:"targetId"`
	}
	params := map[string]any{"url": initialURL}
	if contextID != "" {
		params["browserContextId"] = contextID
	}
	if err := c.Call(ctx, "", "Target.createTarget", params, &res); err != nil {
		return "", err
	}
	if res.TargetID == "" {
		return "", Errorf(ErrorCodeProcessFailed, "empty targetId")
	}
	return res.TargetID, nil
}

func (c *Client) AttachToTarget(ctx context.Context, targetID string) (string, error) {
	var res struct {
		SessionID string `json:"sessionId"`
	}
	if err := c.Call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": targetID, "flatten": true}, &res); err != nil {
		return "", err
	}
	if res.SessionID == "" {
		return "", Errorf(ErrorCodeProcessFailed, "empty sessionId")
	}
	return res.SessionID, nil
}

func (c *Client) CloseTarget(ctx context.Context, targetID string) error {
	if targetID == "" {
		return nil
	}
	return c.Call(ctx, "", "Target.closeTarget", map[string]any{"targetId": targetID}, nil)
}

func (c *Client) EnablePage(ctx context.Context, sessionID string) error {
	if err := c.Call(ctx, sessionID, "Page.enable", nil, nil); err != nil {
		return err
	}
	if err := c.Call(ctx, sessionID, "Page.setLifecycleEventsEnabled", map[string]any{"enabled": true}, nil); err != nil {
		return err
	}
	return c.Call(ctx, sessionID, "Page.setInterceptFileChooserDialog", map[string]any{"enabled": true}, nil)
}

func (c *Client) SetDownloadBehavior(ctx context.Context, contextID, behavior, downloadPath string) error {
	params := map[string]any{
		"behavior":      behavior,
		"eventsEnabled": true,
	}
	if contextID != "" {
		params["browserContextId"] = contextID
	}
	if downloadPath != "" {
		params["downloadPath"] = downloadPath
	}
	return c.Call(ctx, "", "Browser.setDownloadBehavior", params, nil)
}

func (c *Client) CancelDownload(ctx context.Context, contextID, guid string) error {
	params := map[string]any{"guid": guid}
	if contextID != "" {
		params["browserContextId"] = contextID
	}
	return c.Call(ctx, "", "Browser.cancelDownload", params, nil)
}

func (c *Client) Navigate(ctx context.Context, sessionID, targetURL, waitUntil string) (NavigateOutcome, error) {
	if _, err := NormalizeComparableURL(targetURL); err != nil {
		return NavigateOutcome{}, err
	}
	if waitUntil == "" {
		waitUntil = WaitUntilLoad
	}
	loadCh, unsubLoad := c.Subscribe("Page.loadEventFired")
	defer unsubLoad()
	lifeCh, unsubLife := c.Subscribe("Page.lifecycleEvent")
	defer unsubLife()
	dlCh, unsubDL := c.Subscribe("Browser.downloadWillBegin")
	defer unsubDL()

	var navRes struct {
		FrameID   string `json:"frameId"`
		ErrorText string `json:"errorText"`
	}
	if err := c.Call(ctx, sessionID, "Page.navigate", map[string]any{"url": targetURL}, &navRes); err != nil {
		return NavigateOutcome{}, err
	}
	if navRes.ErrorText != "" {
		if navRes.ErrorText == directDownloadErr {
			select {
			case evt := <-dlCh:
				var begin DownloadBeginEvent
				_ = json.Unmarshal(evt.Params, &begin)
				return NavigateOutcome{
					FrameID:        navRes.FrameID,
					DirectDownload: true,
					DownloadURL:    begin.URL,
				}, nil
			case <-time.After(250 * time.Millisecond):
			case <-ctx.Done():
				return NavigateOutcome{}, mapContextErr(ctx.Err())
			}
		}
		return NavigateOutcome{}, Errorf(ErrorCodeProcessFailed, "navigation failed: %s", navRes.ErrorText)
	}
	if err := waitForNavigation(ctx, sessionID, waitUntil, loadCh, lifeCh); err != nil {
		return NavigateOutcome{}, err
	}
	return NavigateOutcome{FrameID: navRes.FrameID}, nil
}

func waitForNavigation(ctx context.Context, sessionID, waitUntil string, loadCh, lifeCh <-chan Event) error {
	if waitUntil == WaitUntilNetworkIdle {
		var idleTimer *time.Timer
		var idleC <-chan time.Time
		defer func() {
			if idleTimer != nil {
				idleTimer.Stop()
			}
		}()
		for {
			select {
			case evt := <-lifeCh:
				if evt.SessionID != "" && evt.SessionID != sessionID {
					continue
				}
				var payload struct {
					Name string `json:"name"`
				}
				if json.Unmarshal(evt.Params, &payload) == nil && payload.Name == "networkIdle" {
					return nil
				}
			case evt := <-loadCh:
				if evt.SessionID != "" && evt.SessionID != sessionID {
					continue
				}
				if idleTimer == nil {
					idleTimer = time.NewTimer(networkIdleQuiet)
					idleC = idleTimer.C
				}
			case <-idleC:
				return nil
			case <-ctx.Done():
				return mapContextErr(ctx.Err())
			}
		}
	}
	for {
		select {
		case evt := <-loadCh:
			if evt.SessionID != "" && evt.SessionID != sessionID {
				continue
			}
			return nil
		case <-ctx.Done():
			return mapContextErr(ctx.Err())
		}
	}
}

func (c *Client) ExtractDOM(ctx context.Context, sessionID string, maxBytes int64) (DOMSnapshot, error) {
	if maxBytes <= 0 {
		return DOMSnapshot{}, Errorf(ErrorCodeInvalidArgument, "max_dom_bytes must be positive")
	}
	limit := int(math.MaxInt)
	if maxBytes < int64(limit) {
		limit = int(maxBytes)
	}
	expr := fmt.Sprintf(`(() => {
		const raw = (document.body && document.body.innerText) ? document.body.innerText : "";
		const limit = %d;
		const encoder = new TextEncoder();
		let text = raw;
		let truncated = false;
		if (encoder.encode(raw).length > limit) {
			truncated = true;
			let lo = 0, hi = raw.length;
			while (lo < hi) {
				const mid = (lo + hi + 1) >> 1;
				if (encoder.encode(raw.slice(0, mid)).length <= limit) lo = mid; else hi = mid - 1;
			}
			text = raw.slice(0, lo);
		}
		return {url: location.href || "", title: document.title || "", text, truncated};
	})()`, limit)
	var snap DOMSnapshot
	if err := c.evaluateJSON(ctx, sessionID, expr, &snap); err != nil {
		return DOMSnapshot{}, err
	}
	if len(snap.Text) > limit {
		snap.Text = trimUTF8Bytes(snap.Text, limit)
		snap.Truncated = true
	}
	return snap, nil
}

type elementBox struct {
	Found  bool    `json:"found"`
	Count  int     `json:"count"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

func (c *Client) CaptureScreenshot(ctx context.Context, sessionID, selector string, fullPage bool, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		return nil, Errorf(ErrorCodeInvalidArgument, "max_screenshot_bytes must be positive")
	}
	params := map[string]any{"format": "png"}
	if selector != "" {
		selJSON, err := json.Marshal(selector)
		if err != nil {
			return nil, Wrapf(ErrorCodeInvalidArgument, err, "encode selector")
		}
		expr := fmt.Sprintf(`(() => {
			const nodes = document.querySelectorAll(%s);
			if (nodes.length !== 1) return {found: false, count: nodes.length};
			const r = nodes[0].getBoundingClientRect();
			return {found: true, count: 1, x: r.x + window.scrollX, y: r.y + window.scrollY, width: r.width, height: r.height};
		})()`, string(selJSON))
		var box elementBox
		if err := c.evaluateJSON(ctx, sessionID, expr, &box); err != nil {
			return nil, err
		}
		switch {
		case box.Count == 0:
			return nil, Errorf(ErrorCodeNotFound, "selector matched no elements")
		case box.Count > 1:
			return nil, Errorf(ErrorCodeSelectorAmbiguous, "selector matched %d elements", box.Count)
		case box.Width <= 0 || box.Height <= 0:
			return nil, Errorf(ErrorCodeInvalidArgument, "selected element has zero size")
		}
		params["clip"] = map[string]any{
			"x":      box.X,
			"y":      box.Y,
			"width":  box.Width,
			"height": box.Height,
			"scale":  1,
		}
	} else if fullPage {
		params["captureBeyondViewport"] = true
	}

	frameCap := (maxBytes*4)/3 + (1 << 20)
	var res struct {
		Data string `json:"data"`
	}
	if err := c.CallWithFrameCap(ctx, sessionID, "Page.captureScreenshot", params, &res, frameCap); err != nil {
		return nil, err
	}
	if int64(base64.StdEncoding.DecodedLen(len(res.Data))) > maxBytes+4 {
		return nil, Errorf(ErrorCodeResourceExhausted, "screenshot exceeds maximum size")
	}
	raw, err := base64.StdEncoding.DecodeString(res.Data)
	if err != nil {
		return nil, Wrapf(ErrorCodeProcessFailed, err, "decode screenshot png")
	}
	if int64(len(raw)) > maxBytes {
		return nil, Errorf(ErrorCodeResourceExhausted, "screenshot exceeds maximum size")
	}
	return raw, nil
}

type interactionPrecheck struct {
	OK         bool    `json:"ok"`
	Reason     string  `json:"reason"`
	CurrentURL string  `json:"current_url"`
	Count      int     `json:"count"`
	X          float64 `json:"x"`
	Y          float64 `json:"y"`
}

func (c *Client) AtomicClick(ctx context.Context, sessionID, selector, expectedURL string) error {
	wantURL, err := NormalizeComparableURL(expectedURL)
	if err != nil {
		return &PrecheckError{Code: ErrorCodeInvalidArgument, Detail: err.Error()}
	}
	selJSON, err := json.Marshal(selector)
	if err != nil {
		return &PrecheckError{Code: ErrorCodeInvalidArgument, Detail: "invalid selector"}
	}
	expr := fmt.Sprintf(`(() => {
		const currentURL = location.href || "";
		const nodes = document.querySelectorAll(%s);
		if (nodes.length === 0) return {ok: false, reason: "not_found", current_url: currentURL, count: 0};
		if (nodes.length > 1) return {ok: false, reason: "ambiguous", current_url: currentURL, count: nodes.length};
		const el = nodes[0];
		if (el.tagName === "INPUT" && (el.type || "").toLowerCase() === "file") {
			return {ok: false, reason: "file_input", current_url: currentURL, count: 1};
		}
		if (el.tagName === "LABEL" && el.control && el.control.tagName === "INPUT" && (el.control.type || "").toLowerCase() === "file") {
			return {ok: false, reason: "file_input", current_url: currentURL, count: 1};
		}
		const r = el.getBoundingClientRect();
		if (r.width <= 0 || r.height <= 0) return {ok: false, reason: "not_visible", current_url: currentURL, count: 1};
		const cx = r.left + r.width / 2;
		const cy = r.top + r.height / 2;
		const top = document.elementFromPoint(cx, cy);
		if (!top || (top !== el && !el.contains(top))) {
			return {ok: false, reason: "obscured", current_url: currentURL, count: 1};
		}
		return {ok: true, current_url: currentURL, count: 1, x: cx, y: cy};
	})()`, string(selJSON))
	var check interactionPrecheck
	if err := c.evaluateJSON(ctx, sessionID, expr, &check); err != nil {
		return &PrecheckError{Code: ErrorCodeProcessFailed, Detail: err.Error()}
	}
	if err := verifyPrecheckResult(&check, wantURL); err != nil {
		return err
	}

	chooserCh, unsubChooser := c.Subscribe("Page.fileChooserOpened")
	defer unsubChooser()
	startNavCh, unsubStartNav := c.Subscribe("Page.frameStartedLoading")
	defer unsubStartNav()
	loadCh, unsubLoad := c.Subscribe("Page.loadEventFired")
	defer unsubLoad()

	for _, eventType := range []string{"mousePressed", "mouseReleased"} {
		if err := c.Call(ctx, sessionID, "Input.dispatchMouseEvent", map[string]any{
			"type":       eventType,
			"x":          check.X,
			"y":          check.Y,
			"button":     "left",
			"clickCount": 1,
		}, nil); err != nil {
			return err
		}
	}
	settleTimer := time.NewTimer(100 * time.Millisecond)
	defer settleTimer.Stop()
	navigating := false
	for {
		select {
		case <-chooserCh:
			return Errorf(ErrorCodePolicyDenied, "file chooser dialog is not permitted")
		case evt := <-startNavCh:
			if evt.SessionID != "" && evt.SessionID != sessionID {
				continue
			}
			navigating = true
		case evt := <-loadCh:
			if evt.SessionID != "" && evt.SessionID != sessionID {
				continue
			}
			return nil
		case <-settleTimer.C:
			if !navigating {
				return nil
			}
		case <-ctx.Done():
			return mapContextErr(ctx.Err())
		}
	}
}

func (c *Client) AtomicFill(ctx context.Context, sessionID, selector, expectedURL, value string) error {
	wantURL, err := NormalizeComparableURL(expectedURL)
	if err != nil {
		return &PrecheckError{Code: ErrorCodeInvalidArgument, Detail: err.Error()}
	}
	selJSON, err := json.Marshal(selector)
	if err != nil {
		return &PrecheckError{Code: ErrorCodeInvalidArgument, Detail: "invalid selector"}
	}
	expr := fmt.Sprintf(`(() => {
		const currentURL = location.href || "";
		const nodes = document.querySelectorAll(%s);
		if (nodes.length === 0) return {ok: false, reason: "not_found", current_url: currentURL, count: 0};
		if (nodes.length > 1) return {ok: false, reason: "ambiguous", current_url: currentURL, count: nodes.length};
		const el = nodes[0];
		if (el.tagName === "INPUT" && (el.type || "").toLowerCase() === "file") {
			return {ok: false, reason: "file_input", current_url: currentURL, count: 1};
		}
		const editable = el.tagName === "INPUT" || el.tagName === "TEXTAREA" || el.isContentEditable;
		if (!editable || el.disabled || el.readOnly) {
			return {ok: false, reason: "not_editable", current_url: currentURL, count: 1};
		}
		const r = el.getBoundingClientRect();
		if (r.width <= 0 || r.height <= 0) return {ok: false, reason: "not_visible", current_url: currentURL, count: 1};
		const cx = r.left + r.width / 2;
		const cy = r.top + r.height / 2;
		const top = document.elementFromPoint(cx, cy);
		if (!top || (top !== el && !el.contains(top))) {
			return {ok: false, reason: "obscured", current_url: currentURL, count: 1};
		}
		return {ok: true, current_url: currentURL, count: 1, x: cx, y: cy};
	})()`, string(selJSON))
	var check interactionPrecheck
	if err := c.evaluateJSON(ctx, sessionID, expr, &check); err != nil {
		return &PrecheckError{Code: ErrorCodeProcessFailed, Detail: err.Error()}
	}
	if err := verifyPrecheckResult(&check, wantURL); err != nil {
		return err
	}

	chooserCh, unsubChooser := c.Subscribe("Page.fileChooserOpened")
	defer unsubChooser()

	valJSON, err := json.Marshal(value)
	if err != nil {
		return &PrecheckError{Code: ErrorCodeInvalidArgument, Detail: "invalid value"}
	}
	fillExpr := fmt.Sprintf(`(() => {
		const el = document.querySelector(%s);
		if (!el) return {ok: false};
		el.focus();
		if (el.isContentEditable) {
			el.textContent = %s;
		} else {
			el.value = %s;
		}
		el.dispatchEvent(new Event("input", {bubbles: true}));
		el.dispatchEvent(new Event("change", {bubbles: true}));
		return {ok: true};
	})()`, string(selJSON), string(valJSON), string(valJSON))
	var fillRes struct {
		OK bool `json:"ok"`
	}
	if err := c.evaluateJSON(ctx, sessionID, fillExpr, &fillRes); err != nil {
		return err
	}
	if !fillRes.OK {
		return Errorf(ErrorCodeProcessFailed, "fill target disappeared during dispatch")
	}
	select {
	case <-chooserCh:
		return Errorf(ErrorCodePolicyDenied, "file chooser dialog is not permitted")
	default:
		return nil
	}
}

func verifyPrecheckResult(check *interactionPrecheck, wantURL string) error {
	gotURL, err := NormalizeComparableURL(check.CurrentURL)
	if err != nil || gotURL != wantURL {
		return &PrecheckError{Code: ErrorCodeURLMismatch, Detail: "active page URL does not match expected_url"}
	}
	if check.OK {
		return nil
	}
	switch check.Reason {
	case "not_found":
		return &PrecheckError{Code: ErrorCodeNotFound, Detail: "selector matched no elements"}
	case "ambiguous":
		return &PrecheckError{Code: ErrorCodeSelectorAmbiguous, Detail: fmt.Sprintf("selector matched %d elements", check.Count)}
	case "file_input":
		return &PrecheckError{Code: ErrorCodePolicyDenied, Detail: "file input interactions are not permitted"}
	case "not_editable":
		return &PrecheckError{Code: ErrorCodeInvalidArgument, Detail: "target element is not editable"}
	case "not_visible", "obscured":
		return &PrecheckError{Code: ErrorCodeInvalidArgument, Detail: "target element is not interactable"}
	default:
		return &PrecheckError{Code: ErrorCodeInvalidArgument, Detail: "interaction precheck failed"}
	}
}

func (c *Client) GetCookies(ctx context.Context, sessionID string) ([]Cookie, error) {
	var res struct {
		Cookies []Cookie `json:"cookies"`
	}
	if err := c.Call(ctx, sessionID, "Network.getCookies", nil, &res); err != nil {
		return nil, err
	}
	return res.Cookies, nil
}

func (c *Client) SetCookies(ctx context.Context, sessionID string, cookies []Cookie) error {
	if len(cookies) == 0 {
		return nil
	}
	return c.Call(ctx, sessionID, "Network.setCookies", map[string]any{"cookies": cookies}, nil)
}

func (c *Client) ClearCookies(ctx context.Context, sessionID string) error {
	return c.Call(ctx, sessionID, "Network.clearBrowserCookies", nil, nil)
}

func (c *Client) evaluateJSON(ctx context.Context, sessionID, expr string, out any) error {
	var evalRes struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	if err := c.Call(ctx, sessionID, "Runtime.evaluate", map[string]any{
		"expression":    expr,
		"returnByValue": true,
		"awaitPromise":  true,
		"userGesture":   true,
	}, &evalRes); err != nil {
		return err
	}
	if evalRes.ExceptionDetails != nil {
		return Errorf(ErrorCodeProcessFailed, "page script exception: %s", evalRes.ExceptionDetails.Text)
	}
	if out == nil || len(evalRes.Result.Value) == 0 {
		return nil
	}
	if err := json.Unmarshal(evalRes.Result.Value, out); err != nil {
		return Wrapf(ErrorCodeProcessFailed, err, "decode page evaluation result")
	}
	return nil
}

func trimUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return s[:cut]
}

func IsPrecheckError(err error) (*PrecheckError, bool) {
	var pe *PrecheckError
	if errors.As(err, &pe) {
		return pe, true
	}
	return nil, false
}
