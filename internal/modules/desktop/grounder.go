package desktop

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/secret"
)

const (
	GroundingPresetCloudLive   = "cloud_live"
	GroundingPresetHybridTurbo = "hybrid_turbo"
	GroundingPresetLocalOnly   = "local_only"

	MinGroundingConfidence = 0.50
	MaxGroundingConfidence = 0.99
	MinGroundingTimeout    = 1 * time.Second
	MaxGroundingTimeout    = 15 * time.Second

	maxGrounderResponseBytes = 64 << 10
	maxGrounderFrameWidth    = 1280
)

var (
	metadataV4Prefix = netip.MustParsePrefix("169.254.0.0/16")
	linkLocalV6      = netip.MustParsePrefix("fe80::/10")
	awsIMDSv6Addr    = netip.MustParseAddr("fd00:ec2::254")
)

type GroundingSecretResolver interface {
	ResolveRef(ctx context.Context, ref secret.Ref) (string, error)
}

type LocalOnlyEgressChecker interface {
	VerifyLocalOnlyEgress(ctx context.Context) error
}

type GroundRequest struct {
	SessionID              string
	TargetDescription      string
	MaskedFrame            *MaskedCapture
	Snapshot               *AccessibilitySnapshot
	DisplayWidth           int
	DisplayHeight          int
	AllowedApps            []string
	SensitiveApps          []string
	BuiltinDenylistEnabled bool
	MaskPaddingPx          int
}

type GroundResult struct {
	X              int     `json:"x"`
	Y              int     `json:"y"`
	XNorm          int     `json:"x_norm"`
	YNorm          int     `json:"y_norm"`
	Confidence     float64 `json:"confidence"`
	ElementLabel   string  `json:"element_label"`
	Provider       string  `json:"provider"`
	FallbackReason string  `json:"fallback_reason,omitempty"`
}

type UIGrounder interface {
	Ground(ctx context.Context, req *GroundRequest) (GroundResult, error)
}

type DiscoveredGrounderModel struct {
	ID            string `json:"id"`
	Label         string `json:"label"`
	VisionCapable bool   `json:"vision_capable"`
}

type ProbeGrounderRequest struct {
	EndpointURL       string
	AllowLANLocalHTTP bool
	APIKeyRef         secret.Ref
	PairedPeerIPs     []netip.Addr
	Resolver          egress.Resolver
	SecretResolver    GroundingSecretResolver
	Timeout           time.Duration
}

type ProbeGrounderResult struct {
	Reachable        bool                      `json:"reachable"`
	LatencyMS        int64                     `json:"latency_ms"`
	DiscoveredModels []DiscoveredGrounderModel `json:"discovered_models"`
	EgressZone       string                    `json:"egress_zone"`
}

func isForbiddenMetadataIP(addr netip.Addr) bool {
	addr = addr.Unmap()
	if addr == awsIMDSv6Addr {
		return true
	}
	if addr.Is4() {
		return metadataV4Prefix.Contains(addr)
	}
	return linkLocalV6.Contains(addr)
}

func isAllowedGrounderIP(ip net.IP, allowLAN bool, pairedPeerIPs []netip.Addr) bool {
	if len(ip) == 0 {
		return false
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	addr = addr.Unmap()
	if isForbiddenMetadataIP(addr) {
		return false
	}
	if addr.IsLoopback() {
		return true
	}
	if !allowLAN {
		return false
	}
	if egress.IsAllowedLocalIP(ip, true) {
		return true
	}
	return slices.Contains(pairedPeerIPs, addr)
}

func ValidateLocalGrounderURL(raw string, allowLAN bool, pairedPeerIPs []netip.Addr) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return Errorf(ErrorCodeInvalidArgument, "local_endpoint_url is required")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return Errorf(ErrorCodeInvalidArgument, "local_endpoint_url is not a valid URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return Errorf(ErrorCodeEgressBlocked, "local_endpoint_url scheme must be http or https")
	}
	if u.User != nil {
		return Errorf(ErrorCodeEgressBlocked, "local_endpoint_url must not contain userinfo")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return Errorf(ErrorCodeInvalidArgument, "local_endpoint_url must not contain query or fragment")
	}
	if u.Host == "" {
		return Errorf(ErrorCodeInvalidArgument, "local_endpoint_url must include a host")
	}
	host := strings.TrimSuffix(u.Hostname(), ".")
	if ip := net.ParseIP(host); ip != nil {
		if !isAllowedGrounderIP(ip, allowLAN, pairedPeerIPs) {
			return Errorf(ErrorCodeEgressBlocked, "local_endpoint_url target IP %s is blocked by local egress policy", host)
		}
		return nil
	}
	if err := egress.ValidateLocalBaseURL(trimmed, allowLAN); err != nil {
		return Errorf(ErrorCodeEgressBlocked, "%s", err.Error())
	}
	return nil
}

func newHardenedLocalHTTPClient(allowLAN bool, resolver egress.Resolver, pairedPeerIPs []netip.Addr, timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 4 * time.Second
	}
	dialCtx := func(ctx context.Context, network, address string) (net.Conn, error) {
		host, portStr, err := net.SplitHostPort(address)
		if err != nil {
			return nil, Errorf(ErrorCodeEgressBlocked, "invalid dial address %q", address)
		}
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 1 || port > 65535 {
			return nil, Errorf(ErrorCodeEgressBlocked, "invalid dial port %q", portStr)
		}
		var ips []net.IP
		if ip := net.ParseIP(host); ip != nil {
			if !isAllowedGrounderIP(ip, allowLAN, pairedPeerIPs) {
				return nil, Errorf(ErrorCodeEgressBlocked, "blocked non-local IP %s", ip.String())
			}
			ips = []net.IP{ip}
		} else {
			var resolved []net.IP
			var lookupErr error
			if resolver != nil {
				resolved, lookupErr = resolver.LookupIP(ctx, strings.TrimSuffix(host, "."))
			} else {
				addrs, err := net.DefaultResolver.LookupIPAddr(ctx, strings.TrimSuffix(host, "."))
				lookupErr = err
				for _, a := range addrs {
					resolved = append(resolved, a.IP)
				}
			}
			if lookupErr != nil || len(resolved) == 0 {
				return nil, Errorf(ErrorCodeLocalGrounderUnavailable, "failed to resolve local host %q", host)
			}
			for _, ip := range resolved {
				if !isAllowedGrounderIP(ip, allowLAN, pairedPeerIPs) {
					return nil, Errorf(ErrorCodeEgressBlocked, "DNS resolution of %q returned blocked IP %s", host, ip.String())
				}
			}
			ips = resolved
		}
		dialer := &net.Dialer{Timeout: min(timeout, 5*time.Second)}
		var lastErr error
		for _, ip := range ips {
			conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), portStr))
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
		}
		return nil, Wrapf(ErrorCodeLocalGrounderUnavailable, lastErr, "connect to local grounder")
	}

	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           dialCtx,
		ForceAttemptHTTP2:     false,
		MaxIdleConns:          4,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   min(timeout, 5*time.Second),
		ResponseHeaderTimeout: timeout,
	}
	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func isLikelyVisionModel(id string) bool {
	lower := strings.ToLower(strings.TrimSpace(id))
	for _, tok := range []string{"vl", "ui-tars", "vision", "llava", "pixtral", "minicpm-v", "internvl", "gemma3", "gemma-3", "qwen3-vl", "qwen2.5-vl", "moondream", "omni"} {
		if strings.Contains(lower, tok) {
			return true
		}
	}
	return false
}

func formatModelLabel(id string) string {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return ""
	}
	return trimmed
}

func ProbeLocalGrounder(ctx context.Context, req *ProbeGrounderRequest) (ProbeGrounderResult, error) {
	if req == nil {
		return ProbeGrounderResult{}, Errorf(ErrorCodeInvalidArgument, "probe request must not be nil")
	}
	if err := ValidateLocalGrounderURL(req.EndpointURL, req.AllowLANLocalHTTP, req.PairedPeerIPs); err != nil {
		return ProbeGrounderResult{}, err
	}

	var apiKey string
	if !req.APIKeyRef.IsZero() {
		if req.SecretResolver == nil {
			return ProbeGrounderResult{}, Errorf(ErrorCodeCapabilityUnavailable, "secret resolver unavailable for grounder probe")
		}
		resolved, err := req.SecretResolver.ResolveRef(ctx, req.APIKeyRef)
		if err != nil {
			return ProbeGrounderResult{}, Wrapf(ErrorCodePolicyDenied, err, "resolve grounder api key")
		}
		apiKey = strings.TrimSpace(resolved)
	}

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = 4 * time.Second
	}
	client := newHardenedLocalHTTPClient(req.AllowLANLocalHTTP, req.Resolver, req.PairedPeerIPs, timeout)
	modelsURL := strings.TrimRight(strings.TrimSpace(req.EndpointURL), "/") + "/models"

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, modelsURL, http.NoBody)
	if err != nil {
		return ProbeGrounderResult{}, Wrapf(ErrorCodeInvalidArgument, err, "build grounder probe request")
	}
	httpReq.Header.Set("Accept", "application/json")
	if apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	}

	start := time.Now()
	resp, err := client.Do(httpReq)
	if err != nil {
		if strings.Contains(err.Error(), string(ErrorCodeEgressBlocked)) {
			return ProbeGrounderResult{}, Wrapf(ErrorCodeEgressBlocked, err, "grounder endpoint blocked")
		}
		return ProbeGrounderResult{}, Wrapf(ErrorCodeLocalGrounderUnavailable, err, "local grounding server is unreachable")
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return ProbeGrounderResult{}, Errorf(ErrorCodeEgressBlocked, "local grounding server returned HTTP %d redirect (redirects are forbidden)", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ProbeGrounderResult{}, Errorf(ErrorCodeLocalGrounderUnavailable, "local grounding server returned HTTP %d", resp.StatusCode)
	}

	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, maxGrounderResponseBytes+1))
	if err != nil {
		return ProbeGrounderResult{}, Wrapf(ErrorCodeLocalGrounderUnavailable, err, "read grounder models response")
	}
	if len(rawBody) > maxGrounderResponseBytes {
		return ProbeGrounderResult{}, Errorf(ErrorCodeLocalGrounderUnavailable, "grounder models response exceeded 64 KiB limit")
	}

	var parsed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rawBody, &parsed); err != nil {
		return ProbeGrounderResult{}, Wrapf(ErrorCodeLocalGrounderUnavailable, err, "decode grounder models json")
	}

	models := make([]DiscoveredGrounderModel, 0, len(parsed.Data))
	for _, entry := range parsed.Data {
		id := strings.TrimSpace(entry.ID)
		if id == "" {
			continue
		}
		models = append(models, DiscoveredGrounderModel{
			ID:            id,
			Label:         formatModelLabel(id),
			VisionCapable: isLikelyVisionModel(id),
		})
	}
	return ProbeGrounderResult{
		Reachable:        true,
		LatencyMS:        time.Since(start).Milliseconds(),
		DiscoveredModels: models,
		EgressZone:       "local",
	}, nil
}

type OpenAICompatLocalGrounder struct {
	cfg            GroundingConfig
	pairedPeerIPs  []netip.Addr
	resolver       egress.Resolver
	secretResolver GroundingSecretResolver
}

func NewOpenAICompatLocalGrounder(cfg *GroundingConfig, resolver egress.Resolver, secretResolver GroundingSecretResolver, pairedPeerIPs []netip.Addr) *OpenAICompatLocalGrounder {
	var c GroundingConfig
	if cfg != nil {
		c = *cfg
	}
	return &OpenAICompatLocalGrounder{
		cfg:            c,
		pairedPeerIPs:  slices.Clone(pairedPeerIPs),
		resolver:       resolver,
		secretResolver: secretResolver,
	}
}

func downscaleMaskedFrameForGrounder(pngBytes []byte) ([]byte, error) {
	if len(pngBytes) == 0 {
		return nil, Errorf(ErrorCodeInvalidArgument, "masked frame bytes are required for grounding")
	}
	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		return nil, Wrapf(ErrorCodeInvalidArgument, err, "decode masked frame for grounding")
	}
	b := img.Bounds()
	if b.Dx() <= maxGrounderFrameWidth {
		return pngBytes, nil
	}
	nrgba, ok := img.(*image.NRGBA)
	if !ok {
		nrgba, _ = ApplyRedactionMask(img, nil)
	}
	scaled := downscaleNearest(nrgba, maxGrounderFrameWidth, 0)
	var out bytes.Buffer
	if err := png.Encode(&out, scaled); err != nil {
		return nil, Wrapf(ErrorCodeBackendFailed, err, "encode downscaled grounder frame")
	}
	return out.Bytes(), nil
}

type rawGroundJSON struct {
	XNorm        float64 `json:"x_norm"`
	YNorm        float64 `json:"y_norm"`
	Confidence   float64 `json:"confidence"`
	ElementLabel string  `json:"element_label"`
}

func parseGroundResponseContent(content string) (rawGroundJSON, error) {
	trimmed := strings.TrimSpace(content)
	trimmed = strings.TrimPrefix(trimmed, "```json")
	trimmed = strings.TrimPrefix(trimmed, "```")
	trimmed = strings.TrimSuffix(trimmed, "```")
	trimmed = strings.TrimSpace(trimmed)

	var out rawGroundJSON
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		return rawGroundJSON{}, Wrapf(ErrorCodeLocalGrounderUnavailable, err, "parse grounder JSON payload")
	}
	if math.IsNaN(out.XNorm) || math.IsInf(out.XNorm, 0) || out.XNorm < 0 || out.XNorm > 1000 {
		return rawGroundJSON{}, Errorf(ErrorCodeLocalGrounderUnavailable, "grounder x_norm out of [0,1000] range")
	}
	if math.IsNaN(out.YNorm) || math.IsInf(out.YNorm, 0) || out.YNorm < 0 || out.YNorm > 1000 {
		return rawGroundJSON{}, Errorf(ErrorCodeLocalGrounderUnavailable, "grounder y_norm out of [0,1000] range")
	}
	if math.IsNaN(out.Confidence) || math.IsInf(out.Confidence, 0) || out.Confidence < 0 || out.Confidence > 1 {
		return rawGrounderResultErr("grounder confidence out of [0,1] range")
	}
	return out, nil
}

func rawGrounderResultErr(msg string) (rawGroundJSON, error) {
	return rawGroundJSON{}, Errorf(ErrorCodeLocalGrounderUnavailable, "%s", msg)
}

func (g *OpenAICompatLocalGrounder) Ground(ctx context.Context, req *GroundRequest) (GroundResult, error) {
	if g == nil || req == nil || req.MaskedFrame == nil {
		return GroundResult{}, Errorf(ErrorCodeInvalidArgument, "grounding request and masked frame are required")
	}
	if err := ValidateLocalGrounderURL(g.cfg.LocalEndpointURL, g.cfg.AllowLANLocalHTTP, g.pairedPeerIPs); err != nil {
		return GroundResult{}, err
	}
	if strings.TrimSpace(g.cfg.LocalModel) == "" {
		return GroundResult{}, Errorf(ErrorCodeInvalidArgument, "local_model is required for local grounding")
	}

	var apiKey string
	if !g.cfg.LocalAPIKeyRef.IsZero() {
		if g.secretResolver == nil {
			return GroundResult{}, Errorf(ErrorCodeCapabilityUnavailable, "secret resolver unavailable for local grounder")
		}
		resolved, err := g.secretResolver.ResolveRef(ctx, g.cfg.LocalAPIKeyRef)
		if err != nil {
			return GroundResult{}, Wrapf(ErrorCodePolicyDenied, err, "resolve local grounder api key")
		}
		apiKey = strings.TrimSpace(resolved)
	}

	frameBytes, err := downscaleMaskedFrameForGrounder(req.MaskedFrame.PNGBytes)
	if err != nil {
		return GroundResult{}, err
	}
	dataURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(frameBytes)

	payload := map[string]any{
		"model":       strings.TrimSpace(g.cfg.LocalModel),
		"temperature": 0,
		"max_tokens":  128,
		"messages": []map[string]any{
			{
				"role": "user",
				"content": []map[string]any{
					{
						"type": "text",
						"text": fmt.Sprintf(
							`Locate the UI element described as %q. Reply ONLY with strict JSON {"x_norm":0..1000,"y_norm":0..1000,"confidence":0.0..1.0,"element_label":"..."}.`,
							strings.TrimSpace(req.TargetDescription),
						),
					},
					{
						"type":      "image_url",
						"image_url": map[string]string{"url": dataURI},
					},
				},
			},
		},
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return GroundResult{}, Wrapf(ErrorCodeInvalidArgument, err, "marshal grounder request")
	}

	timeout := time.Duration(g.cfg.Timeout)
	if timeout <= 0 {
		timeout = 4 * time.Second
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	client := newHardenedLocalHTTPClient(g.cfg.AllowLANLocalHTTP, g.resolver, g.pairedPeerIPs, timeout)
	chatURL := strings.TrimRight(strings.TrimSpace(g.cfg.LocalEndpointURL), "/") + "/chat/completions"
	httpReq, err := http.NewRequestWithContext(callCtx, http.MethodPost, chatURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return GroundResult{}, Wrapf(ErrorCodeInvalidArgument, err, "build local grounder request")
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	}

	resp, err := client.Do(httpReq)
	if err != nil {
		if strings.Contains(err.Error(), "egress_blocked") {
			return GroundResult{}, Wrapf(ErrorCodeEgressBlocked, err, "local grounder egress blocked")
		}
		return GroundResult{}, Wrapf(ErrorCodeLocalGrounderUnavailable, err, "local grounder request failed")
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return GroundResult{}, Errorf(ErrorCodeEgressBlocked, "local grounder redirect HTTP %d rejected", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return GroundResult{}, Errorf(ErrorCodeLocalGrounderUnavailable, "local grounder returned HTTP %d", resp.StatusCode)
	}

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, maxGrounderResponseBytes+1))
	if err != nil {
		return GroundResult{}, Wrapf(ErrorCodeLocalGrounderUnavailable, err, "read local grounder response")
	}
	if len(rawResp) > maxGrounderResponseBytes {
		return GroundResult{}, Errorf(ErrorCodeLocalGrounderUnavailable, "local grounder response exceeded 64 KiB limit")
	}

	var completion struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(rawResp, &completion); err != nil || len(completion.Choices) == 0 {
		return GroundResult{}, Errorf(ErrorCodeLocalGrounderUnavailable, "invalid local grounder completion response")
	}

	parsed, err := parseGroundResponseContent(completion.Choices[0].Message.Content)
	if err != nil {
		return GroundResult{}, err
	}
	xNorm := int(math.Round(parsed.XNorm))
	yNorm := int(math.Round(parsed.YNorm))
	res := GroundResult{
		XNorm:        xNorm,
		YNorm:        yNorm,
		Confidence:   parsed.Confidence,
		ElementLabel: strings.TrimSpace(parsed.ElementLabel),
		Provider:     "local_openai_compat",
	}
	return ResolveAndVerifyGroundedPoint(req, &res)
}

func ResolveAndVerifyGroundedPoint(req *GroundRequest, res *GroundResult) (GroundResult, error) {
	if req == nil || res == nil {
		return GroundResult{}, Errorf(ErrorCodeInvalidArgument, "ground request and result are required")
	}
	dispW := req.DisplayWidth
	dispH := req.DisplayHeight
	if (dispW <= 0 || dispH <= 0) && req.Snapshot != nil {
		dispW = req.Snapshot.DisplayWidth
		dispH = req.Snapshot.DisplayHeight
	}
	if (dispW <= 0 || dispH <= 0) && req.MaskedFrame != nil && req.MaskedFrame.Width > 0 && req.MaskedFrame.Height > 0 {
		scale := float64(req.MaskedFrame.ScaleFactor)
		if scale <= 0 {
			scale = 1.0
		}
		dispW = int(math.Round(float64(req.MaskedFrame.Width) / scale))
		dispH = int(math.Round(float64(req.MaskedFrame.Height) / scale))
	}
	if dispW <= 0 || dispH <= 0 {
		return GroundResult{}, Errorf(ErrorCodeInvalidArgument, "logical display dimensions are required for coordinate conversion")
	}

	x := int(math.Round(float64(res.XNorm) * float64(dispW) / 1000.0))
	y := int(math.Round(float64(res.YNorm) * float64(dispH) / 1000.0))
	if x < 0 {
		x = 0
	} else if x >= dispW {
		x = dispW - 1
	}
	if y < 0 {
		y = 0
	} else if y >= dispH {
		y = dispH - 1
	}
	pt := image.Pt(x, y)

	var maskedRects []image.Rectangle
	if req.MaskedFrame != nil {
		maskedRects = append(maskedRects, req.MaskedFrame.MaskedRects...)
	}
	if req.Snapshot != nil {
		maskedRects = append(maskedRects, CollectMaskRectsWithPolicy(
			req.Snapshot,
			req.AllowedApps,
			req.SensitiveApps,
			req.BuiltinDenylistEnabled,
			req.MaskPaddingPx,
		)...)
	}
	for _, r := range maskedRects {
		if pt.In(r) {
			return GroundResult{}, Errorf(ErrorCodeAppNotAllowed, "grounded coordinate (%d,%d) lands inside a privacy-masked region", x, y)
		}
	}

	if len(req.AllowedApps) > 0 && req.Snapshot != nil && len(req.Snapshot.Nodes) > 0 {
		hasAllowlistedBounds := false
		insideAllowlisted := false
		var walk func(nodes []A11yNode) error
		walk = func(nodes []A11yNode) error {
			for i := range nodes {
				n := &nodes[i]
				if !n.Bounds.Empty() && n.AppID != "" {
					allowed := MatchesAppList(n.AppID, req.AllowedApps) &&
						!MatchesAppList(n.AppID, req.SensitiveApps) &&
						(!req.BuiltinDenylistEnabled || !IsBuiltinSensitiveApp(n.AppID, n.WindowTitle))
					if allowed {
						hasAllowlistedBounds = true
						if pt.In(n.Bounds) {
							insideAllowlisted = true
						}
					} else if pt.In(n.Bounds) {
						return Errorf(ErrorCodeAppNotAllowed, "grounded coordinate (%d,%d) lands inside non-allowlisted or sensitive app %q", x, y, n.AppID)
					}
				}
				if len(n.Children) > 0 {
					if err := walk(n.Children); err != nil {
						return err
					}
				}
			}
			return nil
		}
		if err := walk(req.Snapshot.Nodes); err != nil {
			return GroundResult{}, err
		}
		if hasAllowlistedBounds && !insideAllowlisted {
			return GroundResult{}, Errorf(ErrorCodeAppNotAllowed, "grounded coordinate (%d,%d) lands outside allowlisted windows", x, y)
		}
	}

	out := *res
	out.X = x
	out.Y = y
	return out, nil
}

type GroundingRouter struct {
	cfg           GroundingConfig
	localGrounder UIGrounder
	cloudGrounder UIGrounder
}

func NewGroundingRouter(cfg *GroundingConfig, localGrounder, cloudGrounder UIGrounder) *GroundingRouter {
	var c GroundingConfig
	if cfg != nil {
		c = *cfg
	}
	return &GroundingRouter{
		cfg:           c,
		localGrounder: localGrounder,
		cloudGrounder: cloudGrounder,
	}
}

func (r *GroundingRouter) Ground(ctx context.Context, req *GroundRequest) (GroundResult, error) {
	if r == nil || req == nil {
		return GroundResult{}, Errorf(ErrorCodeInvalidArgument, "grounding router and request are required")
	}
	preset := strings.ToLower(strings.TrimSpace(r.cfg.Preset))
	if preset == "" {
		preset = GroundingPresetCloudLive
	}
	threshold := r.cfg.ConfidenceThreshold
	if threshold < MinGroundingConfidence || threshold > MaxGroundingConfidence {
		threshold = 0.70
	}

	switch preset {
	case GroundingPresetCloudLive:
		if r.cloudGrounder == nil {
			return GroundResult{}, Errorf(ErrorCodeCapabilityUnavailable, "cloud vision grounder is unavailable")
		}
		res, err := r.cloudGrounder.Ground(ctx, req)
		if err != nil {
			return GroundResult{}, err
		}
		return ResolveAndVerifyGroundedPoint(req, &res)

	case GroundingPresetLocalOnly:
		if r.localGrounder == nil {
			return GroundResult{}, Errorf(ErrorCodeLocalGrounderUnavailable, "local grounder is not configured for 100%% local mode")
		}
		res, err := r.localGrounder.Ground(ctx, req)
		if err != nil {
			return GroundResult{}, err
		}
		if res.Confidence < threshold {
			return GroundResult{}, Errorf(ErrorCodeGroundingLowConfidence, "local grounder confidence %.2f is below threshold %.2f", res.Confidence, threshold)
		}
		return ResolveAndVerifyGroundedPoint(req, &res)

	case GroundingPresetHybridTurbo:
		var fallbackReason string
		if r.localGrounder != nil {
			res, err := r.localGrounder.Ground(ctx, req)
			if err == nil && res.Confidence >= threshold {
				return ResolveAndVerifyGroundedPoint(req, &res)
			}
			if err != nil {
				fallbackReason = "local_error"
			} else {
				fallbackReason = "low_confidence"
			}
		} else {
			fallbackReason = "local_unconfigured"
		}
		if r.cloudGrounder == nil {
			return GroundResult{}, Errorf(ErrorCodeLocalGrounderUnavailable, "local grounder failed (%s) and cloud fallback is unavailable", fallbackReason)
		}
		cloudRes, err := r.cloudGrounder.Ground(ctx, req)
		if err != nil {
			return GroundResult{}, err
		}
		verified, err := ResolveAndVerifyGroundedPoint(req, &cloudRes)
		if err != nil {
			return GroundResult{}, err
		}
		verified.FallbackReason = fallbackReason
		return verified, nil

	default:
		return GroundResult{}, Errorf(ErrorCodeInvalidArgument, "unsupported grounding preset %q", r.cfg.Preset)
	}
}
