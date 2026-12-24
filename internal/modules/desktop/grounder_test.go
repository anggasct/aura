package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/secret"
)

type stubGrounder struct {
	calls atomic.Int32
	fn    func(ctx context.Context, req *GroundRequest) (GroundResult, error)
}

func (s *stubGrounder) Ground(ctx context.Context, req *GroundRequest) (GroundResult, error) {
	s.calls.Add(1)
	return s.fn(ctx, req)
}

type trackingSecretResolver struct {
	calls atomic.Int32
	val   string
}

func (r *trackingSecretResolver) ResolveRef(_ context.Context, _ secret.Ref) (string, error) {
	r.calls.Add(1)
	return r.val, nil
}

type staticDNSResolver struct {
	ips []net.IP
}

func (r *staticDNSResolver) LookupIP(_ context.Context, _ string) ([]net.IP, error) {
	return r.ips, nil
}

type stubEgressChecker struct {
	err error
}

func (c *stubEgressChecker) VerifyLocalOnlyEgress(_ context.Context) error {
	return c.err
}

func makeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetNRGBA(x, y, color.NRGBA{R: 120, G: 160, B: 200, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func TestGroundingConfigValidationAndNaNRejection(t *testing.T) {
	t.Parallel()
	cfg := Default()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Default() must validate: %v", err)
	}

	nanCfg := Default()
	nanCfg.Grounding.ConfidenceThreshold = math.NaN()
	if err := nanCfg.Validate(); err == nil {
		t.Fatal("NaN confidence_threshold must fail validation")
	}

	infCfg := Default()
	infCfg.Grounding.ConfidenceThreshold = math.Inf(1)
	if err := infCfg.Validate(); err == nil {
		t.Fatal("Inf confidence_threshold must fail validation")
	}

	missingLocal := Default()
	missingLocal.Grounding.Preset = GroundingPresetHybridTurbo
	if err := missingLocal.Validate(); err == nil {
		t.Fatal("hybrid_turbo without local_endpoint_url/local_model must fail validation")
	}

	unixURL := Default()
	unixURL.Grounding.Preset = GroundingPresetLocalOnly
	unixURL.Grounding.LocalEndpointURL = "unix:///var/run/docker.sock"
	unixURL.Grounding.LocalModel = "qwen3-vl:8b"
	if err := unixURL.Validate(); err == nil {
		t.Fatal("unix:// local_endpoint_url must fail validation")
	}
}

func TestGroundingRouterMatrixCloudHybridLocalOnlyAndHiDPI(t *testing.T) {
	t.Parallel()
	png2x := makeTestPNG(t, 2560, 1600)
	baseReq := func() *GroundRequest {
		return &GroundRequest{
			SessionID:         "dsess_ground_1",
			TargetDescription: "Export button",
			MaskedFrame: &MaskedCapture{
				PNGBytes:    png2x,
				Width:       2560,
				Height:      1600,
				ScaleFactor: 2.0,
			},
			DisplayWidth:  1280,
			DisplayHeight: 800,
		}
	}

	cloudStub := &stubGrounder{
		fn: func(_ context.Context, _ *GroundRequest) (GroundResult, error) {
			return GroundResult{XNorm: 500, YNorm: 250, Confidence: 0.92, ElementLabel: "Export", Provider: "cloud_live"}, nil
		},
	}
	defGrounding := Default().Grounding
	cloudRouter := NewGroundingRouter(&defGrounding, nil, cloudStub)
	res, err := cloudRouter.Ground(t.Context(), baseReq())
	if err != nil {
		t.Fatalf("cloud_live Ground: %v", err)
	}
	if res.X != 640 || res.Y != 200 || res.Provider != "cloud_live" {
		t.Fatalf("cloud_live result = %+v, want X=640 Y=200", res)
	}

	localSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": `{"x_norm":250,"y_norm":500,"confidence":0.88,"element_label":"Canvas Export"}`}},
			},
		})
	}))
	defer localSrv.Close()

	hybridCfg := Default().Grounding
	hybridCfg.Preset = GroundingPresetHybridTurbo
	hybridCfg.LocalEndpointURL = localSrv.URL + "/v1"
	hybridCfg.LocalModel = "qwen3-vl:8b"
	localGrounder := NewOpenAICompatLocalGrounder(&hybridCfg, nil, nil, nil)

	cloudFallback := &stubGrounder{
		fn: func(_ context.Context, _ *GroundRequest) (GroundResult, error) {
			return GroundResult{XNorm: 700, YNorm: 700, Confidence: 0.95, ElementLabel: "Cloud Fallback", Provider: "cloud_live"}, nil
		},
	}
	hybridRouter := NewGroundingRouter(&hybridCfg, localGrounder, cloudFallback)
	hRes, err := hybridRouter.Ground(t.Context(), baseReq())
	if err != nil {
		t.Fatalf("hybrid_turbo local hit: %v", err)
	}
	if hRes.X != 320 || hRes.Y != 400 || hRes.Provider != "local_openai_compat" || cloudFallback.calls.Load() != 0 {
		t.Fatalf("hybrid_turbo local hit unexpected: %+v cloudCalls=%d", hRes, cloudFallback.calls.Load())
	}

	lowConfLocal := &stubGrounder{
		fn: func(_ context.Context, _ *GroundRequest) (GroundResult, error) {
			return GroundResult{XNorm: 100, YNorm: 100, Confidence: 0.42, ElementLabel: "Unsure", Provider: "local_openai_compat"}, nil
		},
	}
	hybridLowRouter := NewGroundingRouter(&hybridCfg, lowConfLocal, cloudFallback)
	fbRes, err := hybridLowRouter.Ground(t.Context(), baseReq())
	if err != nil {
		t.Fatalf("hybrid_turbo low confidence fallback: %v", err)
	}
	if fbRes.FallbackReason != "low_confidence" || cloudFallback.calls.Load() != 1 {
		t.Fatalf("expected low_confidence fallback to cloud, got %+v calls=%d", fbRes, cloudFallback.calls.Load())
	}

	slowLocal := &stubGrounder{
		fn: func(_ context.Context, _ *GroundRequest) (GroundResult, error) {
			return GroundResult{}, Errorf(ErrorCodeLocalGrounderUnavailable, "timeout")
		},
	}
	hybridErrRouter := NewGroundingRouter(&hybridCfg, slowLocal, cloudFallback)
	fbErrRes, err := hybridErrRouter.Ground(t.Context(), baseReq())
	if err != nil {
		t.Fatalf("hybrid_turbo error fallback: %v", err)
	}
	if fbErrRes.FallbackReason != "local_error" {
		t.Fatalf("expected local_error fallback, got %+v", fbErrRes)
	}

	localOnlyCfg := hybridCfg
	localOnlyCfg.Preset = GroundingPresetLocalOnly
	zeroCloud := &stubGrounder{
		fn: func(_ context.Context, _ *GroundRequest) (GroundResult, error) {
			t.Fatal("local_only must NEVER invoke cloud grounder")
			return GroundResult{}, nil
		},
	}
	localOnlyLow := NewGroundingRouter(&localOnlyCfg, lowConfLocal, zeroCloud)
	if _, err := localOnlyLow.Ground(t.Context(), baseReq()); !fault.HasCode(err, ErrorCodeGroundingLowConfidence) {
		t.Fatalf("local_only low confidence must fail closed, got %v", err)
	}
	localOnlyErr := NewGroundingRouter(&localOnlyCfg, slowLocal, zeroCloud)
	if _, err := localOnlyErr.Ground(t.Context(), baseReq()); !fault.HasCode(err, ErrorCodeLocalGrounderUnavailable) {
		t.Fatalf("local_only local error must fail closed, got %v", err)
	}
	if zeroCloud.calls.Load() != 0 {
		t.Fatalf("local_only must make 0 cloud calls, got %d", zeroCloud.calls.Load())
	}
}

func TestGroundingSSRFRedirectsDNSRebindingAndCredentialGuard(t *testing.T) {
	t.Parallel()
	keyRef, err := secret.ParseRef("vault://local_grounder_key")
	if err != nil {
		t.Fatalf("ParseRef: %v", err)
	}
	secRes := &trackingSecretResolver{val: "super-secret-token"}

	blockedURLs := []string{
		"http://169.254.169.254/latest/meta-data",
		"http://[fd00:ec2::254]/v1",
		"http://8.8.8.8:11434/v1",
		"unix:///var/run/docker.sock",
		"file:///etc/passwd",
		"http://user:pass@127.0.0.1:11434/v1",
		"http://192.168.1.50:11434/v1",
	}
	for _, bad := range blockedURLs {
		if _, pErr := ProbeLocalGrounder(t.Context(), &ProbeGrounderRequest{
			EndpointURL:       bad,
			AllowLANLocalHTTP: false,
			APIKeyRef:         keyRef,
			SecretResolver:    secRes,
		}); !fault.HasCode(pErr, ErrorCodeEgressBlocked) {
			t.Fatalf("ProbeLocalGrounder(%q) = %v, want egress_blocked", bad, pErr)
		}
	}
	if secRes.calls.Load() != 0 {
		t.Fatalf("SecretResolver must NEVER be called for rejected URLs, got %d calls", secRes.calls.Load())
	}

	redirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data", http.StatusFound)
	}))
	defer redirectSrv.Close()
	if _, rErr := ProbeLocalGrounder(t.Context(), &ProbeGrounderRequest{
		EndpointURL:       redirectSrv.URL,
		AllowLANLocalHTTP: false,
	}); !fault.HasCode(rErr, ErrorCodeEgressBlocked) {
		t.Fatalf("302 redirect must be blocked with egress_blocked, got %v", rErr)
	}

	rebindingResolver := &staticDNSResolver{ips: []net.IP{net.ParseIP("169.254.169.254")}}
	if _, dErr := ProbeLocalGrounder(t.Context(), &ProbeGrounderRequest{
		EndpointURL:       "http://homelab.local:11434/v1",
		AllowLANLocalHTTP: true,
		Resolver:          rebindingResolver,
	}); !fault.HasCode(dErr, ErrorCodeEgressBlocked) {
		t.Fatalf("DNS rebinding to 169.254.169.254 must fail egress_blocked, got %v", dErr)
	}

	pairedIP := netip.MustParseAddr("100.64.1.5")
	if err := ValidateLocalGrounderURL("http://100.64.1.5:11434/v1", true, []netip.Addr{pairedIP}); err != nil {
		t.Fatalf("paired mesh peer IP must be allowed when allow_lan_local_http=true: %v", err)
	}
	if err := ValidateLocalGrounderURL("http://100.64.1.99:11434/v1", true, []netip.Addr{pairedIP}); !fault.HasCode(err, ErrorCodeEgressBlocked) {
		t.Fatalf("unpaired CGNAT IP must be blocked, got %v", err)
	}

	modelsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]string{
				{"id": "qwen3-vl:8b"},
				{"id": "llama3.2:3b"},
			},
		})
	}))
	defer modelsSrv.Close()

	probeRes, err := ProbeLocalGrounder(t.Context(), &ProbeGrounderRequest{
		EndpointURL:       modelsSrv.URL + "/v1",
		AllowLANLocalHTTP: false,
		Timeout:           2 * time.Second,
	})
	if err != nil {
		t.Fatalf("ProbeLocalGrounder valid loopback: %v", err)
	}
	if !probeRes.Reachable || probeRes.EgressZone != "local" || len(probeRes.DiscoveredModels) != 2 {
		t.Fatalf("unexpected probeRes: %+v", probeRes)
	}
	if !probeRes.DiscoveredModels[0].VisionCapable || probeRes.DiscoveredModels[1].VisionCapable {
		t.Fatalf("vision model detection unexpected: %+v", probeRes.DiscoveredModels)
	}
}

func TestGroundedCoordinateMaskedRectAndAllowlistGate(t *testing.T) {
	t.Parallel()
	snap := &AccessibilitySnapshot{
		DisplayWidth:  1000,
		DisplayHeight: 1000,
		Nodes: []A11yNode{
			{RefID: "n_figma", AppID: "com.figma.Desktop", Bounds: image.Rect(0, 0, 500, 1000)},
			{RefID: "n_pw", AppID: "com.figma.Desktop", PasswordField: true, Bounds: image.Rect(100, 100, 200, 200)},
			{RefID: "n_1pw", AppID: "com.1password.1password", Bounds: image.Rect(500, 0, 1000, 1000)},
		},
	}
	req := &GroundRequest{
		DisplayWidth:           1000,
		DisplayHeight:          1000,
		Snapshot:               snap,
		AllowedApps:            []string{"com.figma.Desktop"},
		BuiltinDenylistEnabled: true,
		MaskedFrame: &MaskedCapture{
			MaskedRects: []image.Rectangle{image.Rect(300, 300, 400, 400)},
		},
	}

	if _, err := ResolveAndVerifyGroundedPoint(req, &GroundResult{XNorm: 150, YNorm: 150, Confidence: 0.9}); !fault.HasCode(err, ErrorCodeAppNotAllowed) {
		t.Fatalf("coordinate inside password field must fail desktop_app_not_allowed, got %v", err)
	}
	if _, err := ResolveAndVerifyGroundedPoint(req, &GroundResult{XNorm: 350, YNorm: 350, Confidence: 0.9}); !fault.HasCode(err, ErrorCodeAppNotAllowed) {
		t.Fatalf("coordinate inside MaskedRects must fail desktop_app_not_allowed, got %v", err)
	}
	if _, err := ResolveAndVerifyGroundedPoint(req, &GroundResult{XNorm: 750, YNorm: 500, Confidence: 0.9}); !fault.HasCode(err, ErrorCodeAppNotAllowed) {
		t.Fatalf("coordinate inside 1Password must fail desktop_app_not_allowed, got %v", err)
	}

	okRes, err := ResolveAndVerifyGroundedPoint(req, &GroundResult{XNorm: 50, YNorm: 50, Confidence: 0.95})
	if err != nil {
		t.Fatalf("safe allowlisted coordinate must succeed: %v", err)
	}
	if okRes.X != 50 || okRes.Y != 50 {
		t.Fatalf("expected (50,50), got (%d,%d)", okRes.X, okRes.Y)
	}
}

func TestSessionWideLocalOnlyEgressEnforcementAndProfile(t *testing.T) {
	t.Parallel()
	db, _ := openTestDB(t)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := Default()
	cfg.Enabled = true
	cfg.Grounding = GroundingConfig{
		Preset:              GroundingPresetLocalOnly,
		LocalEndpointURL:    "http://127.0.0.1:11434/v1",
		LocalModel:          "qwen3-vl:8b",
		AllowLANLocalHTTP:   false,
		ConfidenceThreshold: 0.70,
		Timeout:             configkit.Duration(4 * time.Second),
	}

	svcBlocked, err := NewService(&ServiceDeps{
		Config:         cfg,
		Store:          store,
		VirtualBackend: &dynamicBatchBackend{},
		EgressChecker:  &stubEgressChecker{err: Errorf(ErrorCodeLocalEgressRequired, "cloud turn LLM active")},
		TaintRecorder:  &fakeTaintRecorder{},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	if _, err := svcBlocked.StartSession(t.Context(), &StartSessionInput{
		OwnerID:               "owner-1",
		ConversationSessionID: "conv-local-fail",
		Target:                TargetVirtual,
		IsOwnerPersona:        true,
	}); !fault.HasCode(err, ErrorCodeLocalEgressRequired) {
		t.Fatalf("StartSession in local_only with cloud leg must fail astral_local_egress_required, got %v", err)
	}

	profCloudOnly := ResolveAstralProfileForPreset([]AstralProviderCandidate{
		{Protocol: model.ProtocolGeminiNative, ProviderName: "gemini", ModelName: "gemini-2.5-flash", HasAPIKey: true, Vision: true, EgressZone: model.EgressZoneCloud},
	}, "", false, GroundingPresetLocalOnly)
	if profCloudOnly.Transport != "unavailable" || profCloudOnly.Remediation == "" {
		t.Fatalf("local_only with only cloud models must resolve unavailable, got %+v", profCloudOnly)
	}

	profLocal := ResolveAstralProfileForPreset([]AstralProviderCandidate{
		{Protocol: model.ProtocolGeminiNative, ProviderName: "gemini", ModelName: "gemini-2.5-flash", HasAPIKey: true, Vision: true, EgressZone: model.EgressZoneCloud},
		{Protocol: model.ProtocolOpenAIChatCompat, BaseURL: "http://127.0.0.1:11434/v1", ModelName: "qwen3-vl:8b", Vision: true, EgressZone: model.EgressZoneLocal},
	}, "", false, GroundingPresetLocalOnly)
	if profLocal.Transport != "cascade" || profLocal.VisionMode != "adaptive_keyframe" {
		t.Fatalf("local_only with local model must resolve local cascade (never gemini_live), got %+v", profLocal)
	}
}

func TestGroundingHardeningEdgeCasesAndServiceGroundTarget(t *testing.T) {
	t.Parallel()
	keyRef, err := secret.ParseRef("vault://local_grounder_key")
	if err != nil {
		t.Fatalf("ParseRef: %v", err)
	}
	secRes := &trackingSecretResolver{val: "secret-val"}
	for _, zoneURL := range []string{
		"http://[::1%25eth0]:11434/v1",
		"http://[fe80::1%25eth0]:11434/v1",
	} {
		if _, zErr := ProbeLocalGrounder(t.Context(), &ProbeGrounderRequest{
			EndpointURL:       zoneURL,
			AllowLANLocalHTTP: true,
			APIKeyRef:         keyRef,
			SecretResolver:    secRes,
		}); !fault.HasCode(zErr, ErrorCodeEgressBlocked) {
			t.Fatalf("IPv6 zone-ID URL %q must fail egress_blocked, got %v", zoneURL, zErr)
		}
	}
	if secRes.calls.Load() != 0 {
		t.Fatalf("SecretResolver must never be called for IPv6 zone-ID URLs, got %d", secRes.calls.Load())
	}

	for _, badJSON := range []string{
		`{"x_norm": 100}`,
		`{"x_norm": 100, "y_norm": 200}`,
		`{"x_norm": 1200, "y_norm": 200, "confidence": 0.9}`,
		`{"x_norm": -5, "y_norm": 200, "confidence": 0.9}`,
		`{"x_norm": 500, "y_norm": 500, "confidence": 1.5}`,
	} {
		if _, pErr := ParseGroundResponseContent(badJSON); pErr == nil {
			t.Fatalf("ParseGroundResponseContent(%s) must reject invalid payload", badJSON)
		}
	}

	hidpiRes, err := ResolveAndVerifyGroundedPoint(&GroundRequest{
		MaskedFrame: &MaskedCapture{
			Width:          1280,
			Height:         800,
			ScaleFactor:    2.0,
			DownscaleRatio: 0.5,
		},
	}, &GroundResult{XNorm: 500, YNorm: 500, Confidence: 0.95})
	if err != nil {
		t.Fatalf("ResolveAndVerifyGroundedPoint downscaled HiDPI: %v", err)
	}
	if hidpiRes.X != 640 || hidpiRes.Y != 400 {
		t.Fatalf("downscaled 2x HiDPI (0.5 downscale) must resolve (640,400), got (%d,%d)", hidpiRes.X, hidpiRes.Y)
	}

	if _, outsideErr := ResolveAndVerifyGroundedPoint(&GroundRequest{
		DisplayWidth:  1000,
		DisplayHeight: 1000,
		AllowedApps:   []string{"com.figma.Desktop"},
		Snapshot: &AccessibilitySnapshot{
			Nodes: []A11yNode{
				{RefID: "n1", AppID: "com.figma.Desktop", Bounds: image.Rect(0, 0, 200, 200)},
			},
		},
	}, &GroundResult{XNorm: 900, YNorm: 900, Confidence: 0.95}); !fault.HasCode(outsideErr, ErrorCodeAppNotAllowed) {
		t.Fatalf("coordinate outside allowlisted window must fail desktop_app_not_allowed, got %v", outsideErr)
	}

	db, _ := openTestDB(t)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := Default()
	cfg.Enabled = true
	cfg.Grounding.Preset = GroundingPresetCloudLive
	svc, err := NewService(&ServiceDeps{
		Config:         cfg,
		Store:          store,
		VirtualBackend: &dynamicBatchBackend{},
		Grounder: NewGroundingRouter(&cfg.Grounding, nil, &stubGrounder{
			fn: func(_ context.Context, _ *GroundRequest) (GroundResult, error) {
				return GroundResult{XNorm: 250, YNorm: 500, Confidence: 0.93, ElementLabel: "Export", Provider: "cloud_vision"}, nil
			},
		}),
		TaintRecorder: &fakeTaintRecorder{},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	rec, err := svc.StartSession(t.Context(), &StartSessionInput{
		OwnerID:               "owner-1",
		ConversationSessionID: "conv-ground-target",
		Target:                TargetVirtual,
		IsOwnerPersona:        true,
	})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	grounded, err := svc.GroundTarget(t.Context(), rec.ID, "Export button")
	if err != nil {
		t.Fatalf("Service.GroundTarget: %v", err)
	}
	if grounded.Provider != "cloud_vision" || grounded.ElementLabel != "Export" {
		t.Fatalf("unexpected GroundTarget result: %+v", grounded)
	}
}
