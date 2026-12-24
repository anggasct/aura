package talk

import (
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/multimodal"
	"github.com/anggasct/aura/internal/platform/secret"
)

const (
	DefaultVisionMaxFPS           = 1
	MaxCameraVisionFPS            = 2
	MaxVisionMaxFPS               = MaxCameraVisionFPS
	MaxScreenShareFPS             = 5
	DefaultVisionMaxFrameBytes    = 131072
	DefaultBargeInCutoffMS        = 250
	DefaultMaxSessionUSD          = 1.00
	DefaultMaxSessionDuration     = 30 * time.Minute
	DefaultOmniWSConnectTimeout   = 10 * time.Second
	DefaultOmniWSReconnectMax     = 3
	DefaultOmniWSReconnectBackoff = 500 * time.Millisecond
	DefaultOmniWSCBFailures       = 5
	DefaultOmniWSCBCooldown       = 60 * time.Second

	CanonicalGeminiLiveWSEndpoint     = "wss://generativelanguage.googleapis.com/ws/google.ai.generativelanguage.v1beta.GenerativeService.BidiGenerateContent"
	CanonicalOpenAIRealtimeWSEndpoint = "wss://api.openai.com/v1/realtime"
)

func CanonicalOmniWSEndpoint(adapter string) string {
	switch strings.ToLower(strings.TrimSpace(adapter)) {
	case multimodal.AdapterGeminiLive:
		return CanonicalGeminiLiveWSEndpoint
	case multimodal.AdapterOpenAIWS:
		return CanonicalOpenAIRealtimeWSEndpoint
	default:
		return ""
	}
}

type Config struct {
	Realtime RealtimeConfig `json:"realtime"`
}

type RealtimeConfig struct {
	Adapter             string             `json:"adapter"`
	FullDuplex          bool               `json:"full_duplex"`
	VisionEnabled       bool               `json:"vision_enabled"`
	VisionMaxFPS        int                `json:"vision_max_fps"`
	VisionMaxFrameBytes int                `json:"vision_max_frame_bytes"`
	BargeInCutoffMS     int                `json:"barge_in_cutoff_ms"`
	MaxSessionUSD       float64            `json:"max_session_usd"`
	MaxSessionDuration  configkit.Duration `json:"max_session_duration"`
	OmniWS              OmniWSConfig       `json:"omni_ws"`
}

type OmniWSConfig struct {
	EndpointURL            string             `json:"endpoint_url"`
	Model                  string             `json:"model"`
	APIKeyRef              secret.Ref         `json:"api_key_ref"`
	ConnectTimeout         configkit.Duration `json:"connect_timeout"`
	ReconnectMaxAttempts   int                `json:"reconnect_max_attempts"`
	ReconnectBackoffBase   configkit.Duration `json:"reconnect_backoff_base"`
	CircuitBreakerFailures int                `json:"circuit_breaker_failures"`
	CircuitBreakerCooldown configkit.Duration `json:"circuit_breaker_cooldown"`
}

func Default() Config {
	return Config{
		Realtime: DefaultRealtimeConfig(),
	}
}

func DefaultRealtimeConfig() RealtimeConfig {
	return RealtimeConfig{
		Adapter:             multimodal.AdapterCascade,
		FullDuplex:          true,
		VisionEnabled:       false,
		VisionMaxFPS:        DefaultVisionMaxFPS,
		VisionMaxFrameBytes: DefaultVisionMaxFrameBytes,
		BargeInCutoffMS:     DefaultBargeInCutoffMS,
		MaxSessionUSD:       DefaultMaxSessionUSD,
		MaxSessionDuration:  configkit.Duration(DefaultMaxSessionDuration),
		OmniWS: OmniWSConfig{
			ConnectTimeout:         configkit.Duration(DefaultOmniWSConnectTimeout),
			ReconnectMaxAttempts:   DefaultOmniWSReconnectMax,
			ReconnectBackoffBase:   configkit.Duration(DefaultOmniWSReconnectBackoff),
			CircuitBreakerFailures: DefaultOmniWSCBFailures,
			CircuitBreakerCooldown: configkit.Duration(DefaultOmniWSCBCooldown),
		},
	}
}

func (c *Config) Validate() error {
	if c == nil {
		return nil
	}
	return configkit.Under("realtime", c.Realtime.Validate())
}

func (c *RealtimeConfig) Validate() error {
	var errs []error
	adapter := strings.TrimSpace(c.Adapter)
	if !multimodal.IsValidAdapterName(adapter) {
		errs = append(errs, configkit.Field("adapter", errors.New("must be one of cascade, openai_realtime, gemini_live, generic_omni_ws")))
	}
	if c.VisionMaxFPS < 1 || c.VisionMaxFPS > MaxVisionMaxFPS {
		errs = append(errs, configkit.Field("vision_max_fps", errors.New("must be between 1 and 2")))
	}
	if c.VisionMaxFrameBytes < 1024 || c.VisionMaxFrameBytes > DefaultVisionMaxFrameBytes {
		errs = append(errs, configkit.Field("vision_max_frame_bytes", errors.New("must be between 1024 and 131072")))
	}
	if c.BargeInCutoffMS < 50 || c.BargeInCutoffMS > 5000 {
		errs = append(errs, configkit.Field("barge_in_cutoff_ms", errors.New("must be between 50 and 5000")))
	}
	if c.MaxSessionUSD <= 0 {
		errs = append(errs, configkit.Field("max_session_usd", errors.New("must be positive")))
	}
	if time.Duration(c.MaxSessionDuration) <= 0 {
		errs = append(errs, configkit.Field("max_session_duration", errors.New("must be positive")))
	}
	errs = append(errs, configkit.Under("omni_ws", c.OmniWS.Validate(adapter == multimodal.AdapterGenericOmniWS)))
	return errors.Join(errs...)
}

func (c *OmniWSConfig) Validate(required bool) error {
	var errs []error
	endpoint := strings.TrimSpace(c.EndpointURL)
	if required && endpoint == "" {
		errs = append(errs, configkit.Field("endpoint_url", errors.New("is required when realtime.adapter uses omni_ws")))
	}
	if endpoint != "" {
		u, err := url.Parse(endpoint)
		if err != nil || u.Scheme != "wss" || strings.TrimSpace(u.Hostname()) == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			errs = append(errs, configkit.Field("endpoint_url", errors.New("must be a valid wss:// URL without credentials, query, or fragment")))
		}
	}
	if time.Duration(c.ConnectTimeout) <= 0 {
		errs = append(errs, configkit.Field("connect_timeout", errors.New("must be positive")))
	}
	if c.ReconnectMaxAttempts < 0 || c.ReconnectMaxAttempts > 10 {
		errs = append(errs, configkit.Field("reconnect_max_attempts", errors.New("must be between 0 and 10")))
	}
	if time.Duration(c.ReconnectBackoffBase) <= 0 {
		errs = append(errs, configkit.Field("reconnect_backoff_base", errors.New("must be positive")))
	}
	if c.CircuitBreakerFailures < 1 || c.CircuitBreakerFailures > 50 {
		errs = append(errs, configkit.Field("circuit_breaker_failures", errors.New("must be between 1 and 50")))
	}
	if time.Duration(c.CircuitBreakerCooldown) <= 0 {
		errs = append(errs, configkit.Field("circuit_breaker_cooldown", errors.New("must be positive")))
	}
	return errors.Join(errs...)
}
