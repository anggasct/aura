package browser

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"image/png"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/modules/browser/cdp"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/vision"
)

const (
	ToolNameNavigate   = "browser_navigate"
	ToolNameScreenshot = "browser_screenshot"
	ToolNameClick      = "browser_click"
	ToolNameFill       = "browser_fill"

	maxURLBytes          = 4096
	maxSelectorBytes     = 512
	maxFillValueBytes    = 16384
	maxScreenshotDim     = 8192
	maxScreenshotPixels  = 40_000_000
	screenshotTransformV = "browser-png-v1"
)

var (
	navigateSchema = json.RawMessage(`{
		"$schema": "https://json-schema.org/draft/2020-12/schema",
		"type": "object",
		"additionalProperties": false,
		"required": ["url"],
		"properties": {
			"url": {"type": "string", "minLength": 1, "maxLength": 4096},
			"wait_until": {"type": "string", "enum": ["load", "network_idle"]},
			"fresh_context": {"type": "boolean"}
		}
	}`)
	screenshotSchema = json.RawMessage(`{
		"$schema": "https://json-schema.org/draft/2020-12/schema",
		"type": "object",
		"additionalProperties": false,
		"properties": {
			"selector": {"type": "string", "minLength": 1, "maxLength": 512},
			"full_page": {"type": "boolean"}
		}
	}`)
	clickSchema = json.RawMessage(`{
		"$schema": "https://json-schema.org/draft/2020-12/schema",
		"type": "object",
		"additionalProperties": false,
		"required": ["selector", "expected_url"],
		"properties": {
			"selector": {"type": "string", "minLength": 1, "maxLength": 512},
			"expected_url": {"type": "string", "minLength": 1, "maxLength": 4096}
		}
	}`)
	fillSchema = json.RawMessage(`{
		"$schema": "https://json-schema.org/draft/2020-12/schema",
		"type": "object",
		"additionalProperties": false,
		"required": ["selector", "expected_url", "value"],
		"properties": {
			"selector": {"type": "string", "minLength": 1, "maxLength": 512},
			"expected_url": {"type": "string", "minLength": 1, "maxLength": 4096},
			"value": {"type": "string", "maxLength": 16384}
		}
	}`)
)

type navigateInput struct {
	URL          string `json:"url"`
	WaitUntil    string `json:"wait_until,omitempty"`
	FreshContext bool   `json:"fresh_context,omitempty"`
}

type screenshotInput struct {
	Selector string `json:"selector,omitempty"`
	FullPage bool   `json:"full_page,omitempty"`
}

type clickInput struct {
	Selector    string `json:"selector"`
	ExpectedURL string `json:"expected_url"`
}

type fillInput struct {
	Selector    string `json:"selector"`
	ExpectedURL string `json:"expected_url"`
	Value       string `json:"value"`
}

type pageOutput struct {
	URL       string               `json:"url"`
	Title     string               `json:"title"`
	Text      string               `json:"text"`
	Truncated bool                 `json:"truncated"`
	Downloads []DownloadedArtifact `json:"downloads,omitempty"`
}

type screenshotOutput struct {
	ArtifactID string `json:"artifact_id"`
	Digest     string `json:"digest"`
	MediaType  string `json:"media_type"`
	SizeBytes  int64  `json:"size_bytes"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	URL        string `json:"url"`
}

func ToolDefinitions() []tools.Definition {
	caps := []string{CapabilityName}
	return []tools.Definition{
		{
			Name:                 ToolNameNavigate,
			Version:              tools.Version,
			Description:          "Navigate an isolated headless browser to an HTTP/HTTPS URL and extract bounded DOM text.",
			Schema:               navigateSchema,
			RequiredCapabilities: caps,
			ExternalSink:         true,
			ExactDisplay:         true,
			Display:              []string{"url"},
			ReachesNetwork:       true,
			UntrustedOutput:      true,
			SafetyGroup:          tools.SafetyGroupCommands,
			Validator:            validateNavigateArgs,
		},
		{
			Name:                 ToolNameScreenshot,
			Version:              tools.Version,
			Description:          "Capture a PNG screenshot of the active browser page or a unique CSS selector and store it as an artifact.",
			Schema:               screenshotSchema,
			RequiredCapabilities: caps,
			UntrustedOutput:      true,
			Validator:            validateScreenshotArgs,
		},
		{
			Name:                 ToolNameClick,
			Version:              tools.Version,
			Description:          "Click a unique element on the active browser page after exact owner approval.",
			Schema:               clickSchema,
			RequiredCapabilities: caps,
			RequiresApproval:     true,
			Effectful:            true,
			ExternalSink:         true,
			StateChanging:        true,
			ReachesNetwork:       true,
			NoStandingGrant:      true,
			ExactDisplay:         true,
			UntrustedOutput:      true,
			SafetyGroup:          tools.SafetyGroupCommands,
			Display:              []string{"selector", "expected_url"},
			Validator:            validateClickArgs,
		},
		{
			Name:                 ToolNameFill,
			Version:              tools.Version,
			Description:          "Fill an editable input on the active browser page after exact owner approval.",
			Schema:               fillSchema,
			RequiredCapabilities: caps,
			RequiresApproval:     true,
			Effectful:            true,
			ExternalSink:         true,
			StateChanging:        true,
			ReachesNetwork:       true,
			NoStandingGrant:      true,
			ExactDisplay:         true,
			UntrustedOutput:      true,
			SafetyGroup:          tools.SafetyGroupCommands,
			Display:              []string{"selector", "expected_url", "value"},
			Validator:            validateFillArgs,
		},
	}
}

func (m *Module) Tools() []toolbroker.ToolRegistration {
	defs := ToolDefinitions()
	timeout := m.cfg.ToolTimeout()
	regs := make([]toolbroker.ToolRegistration, 0, len(defs))
	for i := range defs {
		def := defs[i]
		rule := toolbroker.DefaultRule(&def)
		if timeout > rule.Constraints.Timeout {
			rule.Constraints.Timeout = timeout
		}
		reg := toolbroker.ToolRegistration{
			Definition: def,
			Rule:       rule,
		}
		switch def.Name {
		case ToolNameNavigate:
			reg.Adapter = m.handleNavigate
			reg.ArgumentCheck = m.screenNavigateSecrets
		case ToolNameScreenshot:
			reg.Adapter = m.handleScreenshot
		case ToolNameClick:
			reg.Adapter = m.handleClick
		case ToolNameFill:
			reg.Adapter = m.handleFill
		}
		regs = append(regs, reg)
	}
	return regs
}

func (m *Module) screenNavigateSecrets(raw json.RawMessage) error {
	if m == nil {
		return Errorf(ErrorCodeCapabilityUnavailable, "browser module unavailable")
	}
	if m.secretScreen == nil {
		return nil
	}
	var in navigateInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return fault.New(toolbroker.ResultInvalidArgument, "invalid browser_navigate arguments")
	}
	if m.secretScreen(in.URL) {
		return fault.New(toolbroker.ResultPolicyDenied, "browser_navigate URL contains a configured secret")
	}
	return nil
}

func (m *Module) handleNavigate(ctx context.Context, req *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
	started := time.Now()
	var in navigateInput
	if err := json.Unmarshal(req.Arguments, &in); err != nil {
		return m.failedResult(ctx, ToolNameNavigate, Errorf(ErrorCodeInvalidArgument, "decode navigate arguments"), started), nil
	}
	if _, err := cdp.NormalizeComparableURL(in.URL); err != nil {
		return m.failedResult(ctx, ToolNameNavigate, translateError(err), started), nil
	}
	verified, err := m.requireVerifiedRuntime(ctx)
	if err != nil {
		return m.failedResult(ctx, ToolNameNavigate, err, started), nil
	}
	callCtx, release, err := m.sessions.acquireSlot(ctx, req.SessionID)
	if err != nil {
		return m.failedResult(ctx, ToolNameNavigate, err, started), nil
	}
	defer release()

	pageCtx, cancel := context.WithTimeout(callCtx, time.Duration(m.cfg.PageTimeout))
	defer cancel()

	lease, err := m.sessions.ensureLease(pageCtx, req.SessionID, in.FreshContext, &verified)
	if err != nil {
		return m.failedResult(ctx, ToolNameNavigate, err, started), nil
	}
	dl, err := startDownloadTracker(pageCtx, lease.launched.Client, lease.contextID, lease.tempDir, &m.cfg, m.artifacts, m.telemetry)
	if err != nil {
		m.sessions.invalidateLease(ctx, lease.generation)
		return m.failedResult(ctx, ToolNameNavigate, err, started), nil
	}
	defer dl.cleanup(pageCtx)

	outcome, err := lease.launched.Client.Navigate(pageCtx, lease.cdpSessionID, in.URL, in.WaitUntil)
	if err != nil {
		tr := translateError(err)
		if fault.HasCode(tr, ErrorCodeProcessFailed) || fault.HasCode(tr, ErrorCodeTimeout) {
			m.sessions.invalidateLease(ctx, lease.generation)
		}
		return m.failedResult(ctx, ToolNameNavigate, tr, started), nil
	}
	downloads, err := dl.collect(pageCtx, req.SessionID, outcome.DirectDownload)
	if err != nil {
		return m.failedResult(ctx, ToolNameNavigate, err, started), nil
	}

	var snap cdp.DOMSnapshot
	if outcome.DirectDownload {
		snap = cdp.DOMSnapshot{URL: cmp.Or(outcome.DownloadURL, in.URL)}
	} else {
		snap, err = lease.launched.Client.ExtractDOM(pageCtx, lease.cdpSessionID, int64(m.cfg.MaxDOMBytes))
		if err != nil {
			tr := translateError(err)
			if fault.HasCode(tr, ErrorCodeProcessFailed) || fault.HasCode(tr, ErrorCodeTimeout) {
				m.sessions.invalidateLease(ctx, lease.generation)
			}
			return m.failedResult(ctx, ToolNameNavigate, tr, started), nil
		}
	}
	m.sessions.setNavigated(lease, snap.URL)

	return m.okResult(ctx, ToolNameNavigate, pageOutput{
		URL:       snap.URL,
		Title:     snap.Title,
		Text:      snap.Text,
		Truncated: snap.Truncated,
		Downloads: downloads,
	}, nil, started), nil
}

func (m *Module) handleScreenshot(ctx context.Context, req *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
	started := time.Now()
	var in screenshotInput
	if err := json.Unmarshal(req.Arguments, &in); err != nil {
		return m.failedResult(ctx, ToolNameScreenshot, Errorf(ErrorCodeInvalidArgument, "decode screenshot arguments"), started), nil
	}
	if _, err := m.requireVerifiedRuntime(ctx); err != nil {
		return m.failedResult(ctx, ToolNameScreenshot, err, started), nil
	}
	if m.artifacts == nil {
		return m.failedResult(ctx, ToolNameScreenshot, Errorf(ErrorCodeProcessFailed, "artifact store unavailable"), started), nil
	}
	callCtx, release, err := m.sessions.acquireSlot(ctx, req.SessionID)
	if err != nil {
		return m.failedResult(ctx, ToolNameScreenshot, err, started), nil
	}
	defer release()

	lease, err := m.sessions.activeLeaseForSession(req.SessionID)
	if err != nil {
		return m.failedResult(ctx, ToolNameScreenshot, err, started), nil
	}
	actionCtx, cancel := context.WithTimeout(callCtx, time.Duration(m.cfg.ActionTimeout))
	defer cancel()

	rawPNG, err := lease.launched.Client.CaptureScreenshot(actionCtx, lease.cdpSessionID, in.Selector, in.FullPage, int64(m.cfg.MaxScreenshotBytes))
	if err != nil {
		tr := translateError(err)
		if fault.HasCode(tr, ErrorCodeProcessFailed) || fault.HasCode(tr, ErrorCodeTimeout) {
			m.sessions.invalidateLease(ctx, lease.generation)
		}
		return m.failedResult(ctx, ToolNameScreenshot, tr, started), nil
	}
	width, height, err := ValidatePNGBytes(rawPNG)
	if err != nil {
		return m.failedResult(ctx, ToolNameScreenshot, err, started), nil
	}
	ref, err := m.artifacts.Put(actionCtx, bytes.NewReader(rawPNG), &storage.ArtifactMetadata{
		ID:        newArtifactID("browser-shot"),
		SessionID: req.SessionID,
		MediaType: "image/png",
		Filename:  "screenshot.png",
	})
	if err != nil {
		return m.failedResult(ctx, ToolNameScreenshot, translateError(err), started), nil
	}
	m.telemetry.recordArtifactBytes(ctx, "screenshot", ref.SizeBytes)

	digestPrefixed := "sha256:" + ref.BlobDigest
	part := &vision.ImagePart{
		Kind:             vision.PartKindImageRef,
		ArtifactID:       ref.ID,
		SourceDigest:     digestPrefixed,
		DerivedDigest:    digestPrefixed,
		MIME:             "image/png",
		Width:            width,
		Height:           height,
		EncodedBytes:     ref.SizeBytes,
		TransformVersion: screenshotTransformV,
		Transform:        vision.TransformGeometry{Width: width, Height: height, Kernel: "identity"},
		Provenance: vision.Provenance{
			Source:     ToolNameScreenshot,
			ExternalID: ref.ID,
			SessionID:  cmp.Or(req.SessionID, "session-unknown"),
			TurnID:     cmp.Or(req.TurnID, "turn-unknown"),
			IngestedAt: ref.CreatedAt.UTC().Format(time.RFC3339Nano),
		},
		Trust: vision.TrustUntrustedExternal,
	}
	envelope, err := vision.MarshalPart(part)
	if err != nil {
		return m.failedResult(ctx, ToolNameScreenshot, Wrapf(ErrorCodeProcessFailed, err, "marshal screenshot image ref"), started), nil
	}
	imageRefs := []json.RawMessage{json.RawMessage(envelope)}
	return m.okResult(ctx, ToolNameScreenshot, screenshotOutput{
		ArtifactID: ref.ID,
		Digest:     ref.BlobDigest,
		MediaType:  "image/png",
		SizeBytes:  ref.SizeBytes,
		Width:      width,
		Height:     height,
		URL:        m.sessions.currentURL(lease),
	}, imageRefs, started), nil
}

func (m *Module) handleClick(ctx context.Context, req *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
	started := time.Now()
	var in clickInput
	if err := json.Unmarshal(req.Arguments, &in); err != nil {
		return toolbroker.ToolResult{}, notPerformedError(Errorf(ErrorCodeInvalidArgument, "decode click arguments"))
	}
	if _, err := m.requireVerifiedRuntime(ctx); err != nil {
		return toolbroker.ToolResult{}, notPerformedError(err)
	}
	callCtx, release, err := m.sessions.acquireSlot(ctx, req.SessionID)
	if err != nil {
		return toolbroker.ToolResult{}, notPerformedError(err)
	}
	defer release()

	lease, err := m.sessions.activeLeaseForSession(req.SessionID)
	if err != nil {
		return toolbroker.ToolResult{}, notPerformedError(err)
	}
	actionCtx, cancel := context.WithTimeout(callCtx, time.Duration(m.cfg.ActionTimeout))
	defer cancel()

	dl, err := startDownloadTracker(actionCtx, lease.launched.Client, lease.contextID, lease.tempDir, &m.cfg, m.artifacts, m.telemetry)
	if err != nil {
		return toolbroker.ToolResult{}, notPerformedError(err)
	}
	defer dl.cleanup(actionCtx)

	if err := lease.launched.Client.AtomicClick(actionCtx, lease.cdpSessionID, in.Selector, in.ExpectedURL); err != nil {
		if pe, ok := cdp.IsPrecheckError(err); ok {
			return toolbroker.ToolResult{}, notPerformedError(Errorf(ErrorCode(pe.Code), "%s", pe.Detail))
		}
		tr := translateError(err)
		if fault.HasCode(tr, ErrorCodeProcessFailed) || fault.HasCode(tr, ErrorCodeTimeout) {
			m.sessions.invalidateLease(ctx, lease.generation)
		}
		m.telemetry.recordAction(ctx, ToolNameClick, string(mapErrorClass(tr)), time.Since(started))
		return toolbroker.ToolResult{}, brokerError(tr)
	}
	downloads, err := dl.collect(actionCtx, req.SessionID, false)
	if err != nil {
		tr := translateError(err)
		if fault.HasCode(tr, ErrorCodeProcessFailed) || fault.HasCode(tr, ErrorCodeTimeout) {
			m.sessions.invalidateLease(ctx, lease.generation)
		}
		m.telemetry.recordAction(ctx, ToolNameClick, string(mapErrorClass(tr)), time.Since(started))
		return toolbroker.ToolResult{}, brokerError(tr)
	}
	snap, err := lease.launched.Client.ExtractDOM(actionCtx, lease.cdpSessionID, int64(m.cfg.MaxDOMBytes))
	if err != nil {
		tr := translateError(err)
		if fault.HasCode(tr, ErrorCodeProcessFailed) || fault.HasCode(tr, ErrorCodeTimeout) {
			m.sessions.invalidateLease(ctx, lease.generation)
		}
		m.telemetry.recordAction(ctx, ToolNameClick, string(mapErrorClass(tr)), time.Since(started))
		return toolbroker.ToolResult{}, brokerError(tr)
	}
	m.sessions.setCurrentURL(lease, snap.URL)
	return m.okResult(ctx, ToolNameClick, pageOutput{
		URL:       snap.URL,
		Title:     snap.Title,
		Text:      snap.Text,
		Truncated: snap.Truncated,
		Downloads: downloads,
	}, nil, started), nil
}

func (m *Module) handleFill(ctx context.Context, req *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
	started := time.Now()
	var in fillInput
	if err := json.Unmarshal(req.Arguments, &in); err != nil {
		return toolbroker.ToolResult{}, notPerformedError(Errorf(ErrorCodeInvalidArgument, "decode fill arguments"))
	}
	if _, err := m.requireVerifiedRuntime(ctx); err != nil {
		return toolbroker.ToolResult{}, notPerformedError(err)
	}
	callCtx, release, err := m.sessions.acquireSlot(ctx, req.SessionID)
	if err != nil {
		return toolbroker.ToolResult{}, notPerformedError(err)
	}
	defer release()

	lease, err := m.sessions.activeLeaseForSession(req.SessionID)
	if err != nil {
		return toolbroker.ToolResult{}, notPerformedError(err)
	}
	actionCtx, cancel := context.WithTimeout(callCtx, time.Duration(m.cfg.ActionTimeout))
	defer cancel()

	if err := lease.launched.Client.AtomicFill(actionCtx, lease.cdpSessionID, in.Selector, in.ExpectedURL, in.Value); err != nil {
		if pe, ok := cdp.IsPrecheckError(err); ok {
			return toolbroker.ToolResult{}, notPerformedError(Errorf(ErrorCode(pe.Code), "%s", pe.Detail))
		}
		tr := translateError(err)
		if fault.HasCode(tr, ErrorCodeProcessFailed) || fault.HasCode(tr, ErrorCodeTimeout) {
			m.sessions.invalidateLease(ctx, lease.generation)
		}
		m.telemetry.recordAction(ctx, ToolNameFill, string(mapErrorClass(tr)), time.Since(started))
		return toolbroker.ToolResult{}, brokerError(tr)
	}
	snap, err := lease.launched.Client.ExtractDOM(actionCtx, lease.cdpSessionID, int64(m.cfg.MaxDOMBytes))
	if err != nil {
		tr := translateError(err)
		if fault.HasCode(tr, ErrorCodeProcessFailed) || fault.HasCode(tr, ErrorCodeTimeout) {
			m.sessions.invalidateLease(ctx, lease.generation)
		}
		m.telemetry.recordAction(ctx, ToolNameFill, string(mapErrorClass(tr)), time.Since(started))
		return toolbroker.ToolResult{}, brokerError(tr)
	}
	m.sessions.setCurrentURL(lease, snap.URL)
	return m.okResult(ctx, ToolNameFill, pageOutput{
		URL:       snap.URL,
		Title:     snap.Title,
		Text:      snap.Text,
		Truncated: snap.Truncated,
	}, nil, started), nil
}

type errorOutput struct {
	Error string `json:"error"`
}

func (m *Module) okResult(ctx context.Context, toolName string, payload any, imageRefs []json.RawMessage, started time.Time) toolbroker.ToolResult {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return m.failedResult(ctx, toolName, Wrapf(ErrorCodeProcessFailed, err, "encode browser output"), started)
	}
	m.telemetry.recordAction(ctx, toolName, string(toolbroker.ResultOK), time.Since(started))
	return toolbroker.ToolResult{
		ToolName:    toolName,
		ToolVersion: tools.Version,
		Class:       toolbroker.ResultOK,
		Untrusted:   true,
		Output:      encoded,
		ImageRefs:   imageRefs,
	}
}

func (m *Module) failedResult(ctx context.Context, toolName string, err error, started time.Time) toolbroker.ToolResult {
	tr := translateError(err)
	class := mapErrorClass(tr)
	code := codeString(tr)
	m.telemetry.recordAction(ctx, toolName, string(class), time.Since(started))
	out, marshalErr := json.Marshal(errorOutput{Error: code})
	if marshalErr != nil {
		out = json.RawMessage(`{"error":"browser_process_failed"}`)
	}
	return toolbroker.ToolResult{
		ToolName:    toolName,
		ToolVersion: tools.Version,
		Class:       class,
		Untrusted:   true,
		Output:      out,
		ErrorCode:   code,
	}
}

func mapErrorClass(err error) toolbroker.ResultClass {
	code, ok := fault.CodeOf[ErrorCode](err)
	if !ok {
		return toolbroker.ResultExecutionFailed
	}
	switch code {
	case ErrorCodeCapabilityUnavailable:
		return toolbroker.ResultCapabilityUnavailable
	case ErrorCodeInvalidArgument, ErrorCodeNotFound, ErrorCodeSelectorAmbiguous, ErrorCodeURLMismatch:
		return toolbroker.ResultInvalidArgument
	case ErrorCodePolicyDenied:
		return toolbroker.ResultPolicyDenied
	case ErrorCodeTimeout:
		return toolbroker.ResultDeadlineExceeded
	case ErrorCodeResourceExhausted, ErrorCodeProcessFailed, ErrorCodeManifestInvalid, ErrorCodeChecksumMismatch:
		return toolbroker.ResultExecutionFailed
	default:
		return toolbroker.ResultExecutionFailed
	}
}

func brokerError(err error) error {
	tr := translateError(err)
	return fault.Wrap(mapErrorClass(tr), "", tr)
}

func notPerformedError(err error) error {
	tr := translateError(err)
	return toolbroker.NotPerformed(codeString(tr), brokerError(tr))
}

func codeString(err error) string {
	if code, ok := fault.CodeOf[ErrorCode](err); ok {
		return string(code)
	}
	return string(ErrorCodeProcessFailed)
}

func ValidatePNGBytes(raw []byte) (width, height int, err error) {
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return 0, 0, Errorf(ErrorCodeProcessFailed, "invalid screenshot PNG header")
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxScreenshotDim || cfg.Height > maxScreenshotDim {
		return 0, 0, Errorf(ErrorCodeResourceExhausted, "screenshot dimensions out of bounds")
	}
	if int64(cfg.Width)*int64(cfg.Height) > maxScreenshotPixels {
		return 0, 0, Errorf(ErrorCodeResourceExhausted, "screenshot pixel area exceeds limit")
	}
	if _, err := png.Decode(bytes.NewReader(raw)); err != nil {
		return 0, 0, Errorf(ErrorCodeProcessFailed, "corrupt screenshot PNG payload")
	}
	return cfg.Width, cfg.Height, nil
}

func decodeToolObject(raw json.RawMessage, allowed ...string) (map[string]any, error) {
	if err := tools.RejectAmbiguousKeys(raw); err != nil {
		return nil, Wrapf(ErrorCodeInvalidArgument, err, "invalid tool arguments")
	}
	obj, err := tools.DecodeObject(raw)
	if err != nil {
		return nil, Wrapf(ErrorCodeInvalidArgument, err, "invalid tool arguments")
	}
	if err := tools.RejectUnknown(obj, allowed...); err != nil {
		return nil, Wrapf(ErrorCodeInvalidArgument, err, "invalid tool arguments")
	}
	return obj, nil
}

func requiredStringField(obj map[string]any, key string, allowEmpty bool, maxLen int) (string, error) {
	raw, ok := obj[key]
	if !ok {
		return "", Errorf(ErrorCodeInvalidArgument, "argument %q is required", key)
	}
	val, ok := raw.(string)
	if !ok {
		return "", Errorf(ErrorCodeInvalidArgument, "argument %q must be a string", key)
	}
	if !allowEmpty && strings.TrimSpace(val) == "" {
		return "", Errorf(ErrorCodeInvalidArgument, "argument %q must be non-empty", key)
	}
	if maxLen > 0 && len(val) > maxLen {
		return "", Errorf(ErrorCodeInvalidArgument, "argument %q exceeds %d bytes", key, maxLen)
	}
	return val, nil
}

func optionalStringField(obj map[string]any, key string, allowEmpty bool, maxLen int) (string, error) {
	raw, ok := obj[key]
	if !ok {
		return "", nil
	}
	val, ok := raw.(string)
	if !ok {
		return "", Errorf(ErrorCodeInvalidArgument, "argument %q must be a string", key)
	}
	if !allowEmpty && strings.TrimSpace(val) == "" {
		return "", Errorf(ErrorCodeInvalidArgument, "argument %q must be non-empty", key)
	}
	if maxLen > 0 && len(val) > maxLen {
		return "", Errorf(ErrorCodeInvalidArgument, "argument %q exceeds %d bytes", key, maxLen)
	}
	return val, nil
}

func optionalBoolField(obj map[string]any, key string) (bool, error) {
	if err := tools.ValidateOptionalBool(obj, key); err != nil {
		return false, Wrapf(ErrorCodeInvalidArgument, err, "invalid tool arguments")
	}
	val, _ := obj[key].(bool)
	return val, nil
}

func validateNavigateArgs(raw json.RawMessage) (json.RawMessage, error) {
	obj, err := decodeToolObject(raw, "url", "wait_until", "fresh_context")
	if err != nil {
		return nil, err
	}
	targetURL, err := requiredStringField(obj, "url", false, maxURLBytes)
	if err != nil {
		return nil, err
	}
	if _, err := cdp.NormalizeComparableURL(targetURL); err != nil {
		return nil, translateError(err)
	}
	waitUntil, err := optionalStringField(obj, "wait_until", false, 32)
	if err != nil {
		return nil, err
	}
	if waitUntil != "" && waitUntil != cdp.WaitUntilLoad && waitUntil != cdp.WaitUntilNetworkIdle {
		return nil, Errorf(ErrorCodeInvalidArgument, "wait_until must be load or network_idle")
	}
	freshContext, err := optionalBoolField(obj, "fresh_context")
	if err != nil {
		return nil, err
	}
	return json.Marshal(navigateInput{
		URL:          targetURL,
		WaitUntil:    waitUntil,
		FreshContext: freshContext,
	})
}

func validateScreenshotArgs(raw json.RawMessage) (json.RawMessage, error) {
	obj, err := decodeToolObject(raw, "selector", "full_page")
	if err != nil {
		return nil, err
	}
	selector, err := optionalStringField(obj, "selector", false, maxSelectorBytes)
	if err != nil {
		return nil, err
	}
	fullPage, err := optionalBoolField(obj, "full_page")
	if err != nil {
		return nil, err
	}
	return json.Marshal(screenshotInput{
		Selector: selector,
		FullPage: fullPage,
	})
}

func validateClickArgs(raw json.RawMessage) (json.RawMessage, error) {
	obj, err := decodeToolObject(raw, "selector", "expected_url")
	if err != nil {
		return nil, err
	}
	selector, err := requiredStringField(obj, "selector", false, maxSelectorBytes)
	if err != nil {
		return nil, err
	}
	expectedURL, err := requiredStringField(obj, "expected_url", false, maxURLBytes)
	if err != nil {
		return nil, err
	}
	if _, err := cdp.NormalizeComparableURL(expectedURL); err != nil {
		return nil, translateError(err)
	}
	return json.Marshal(clickInput{
		Selector:    selector,
		ExpectedURL: expectedURL,
	})
}

func validateFillArgs(raw json.RawMessage) (json.RawMessage, error) {
	obj, err := decodeToolObject(raw, "selector", "expected_url", "value")
	if err != nil {
		return nil, err
	}
	selector, err := requiredStringField(obj, "selector", false, maxSelectorBytes)
	if err != nil {
		return nil, err
	}
	expectedURL, err := requiredStringField(obj, "expected_url", false, maxURLBytes)
	if err != nil {
		return nil, err
	}
	if _, err := cdp.NormalizeComparableURL(expectedURL); err != nil {
		return nil, translateError(err)
	}
	value, err := requiredStringField(obj, "value", true, maxFillValueBytes)
	if err != nil {
		return nil, err
	}
	return json.Marshal(fillInput{
		Selector:    selector,
		ExpectedURL: expectedURL,
		Value:       value,
	})
}
