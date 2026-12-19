package imagegen

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
)

const (
	DefaultSize               = "1024x1024"
	DefaultQuality            = QualityStandard
	DefaultCount              = 1
	DefaultMaxImagesPerReq    = 4
	DefaultMaxImagesPerDay    = 50
	DefaultMaxMicrosPerImage  = 250000
	DefaultDailyBudgetMicros  = 2000000
	DefaultMonthBudgetMicros  = 20000000
	DefaultMaxOutputBytes     = 20 * 1024 * 1024
	DefaultMaxOutputPixels    = 4096 * 4096
	DefaultMaxOutputDimension = 4096
	DefaultRequestTimeout     = 90 * time.Second
	MinRequestTimeout         = 5 * time.Second
	MaxRequestTimeout         = 300 * time.Second
	MaxTemplateFileBytes      = 1 << 20
)

var (
	sizePattern         = regexp.MustCompile(`^[1-9]\d{1,3}x[1-9]\d{1,3}$`)
	placeholderPattern  = regexp.MustCompile(`\{\{[^{}]*\}\}`)
	allowedPlaceholders = []string{
		"{{prompt}}",
		"{{negative_prompt}}",
		"{{width}}",
		"{{height}}",
		"{{seed}}",
		"{{input_image}}",
		"{{mask_image}}",
	}
)

type RouteConfig struct {
	Primary   string   `json:"primary"`
	Fallbacks []string `json:"fallbacks,omitempty"`
}

type ComfyUIWorkflowsConfig struct {
	GenerateTemplateFile string `json:"generate_template_file,omitempty"`
	EditTemplateFile     string `json:"edit_template_file,omitempty"`
}

type Config struct {
	Enabled             bool                   `json:"enabled"`
	Route               RouteConfig            `json:"route"`
	DefaultSize         string                 `json:"default_size"`
	DefaultQuality      Quality                `json:"default_quality"`
	DefaultCount        int                    `json:"default_count"`
	MaxImagesPerRequest int                    `json:"max_images_per_request"`
	MaxImagesPerDay     int                    `json:"max_images_per_day"`
	MaxMicrosPerImage   int64                  `json:"max_micros_per_image"`
	DailyBudgetMicros   int64                  `json:"daily_budget_micros"`
	MonthlyBudgetMicros int64                  `json:"monthly_budget_micros"`
	MaxOutputBytes      int64                  `json:"max_output_bytes"`
	MaxOutputPixels     int64                  `json:"max_output_pixels"`
	MaxOutputDimension  int                    `json:"max_output_dimension"`
	RequestTimeout      configkit.Duration     `json:"request_timeout"`
	PreserveC2PA        bool                   `json:"preserve_c2pa"`
	StorePrompt         bool                   `json:"store_prompt"`
	ComfyUIWorkflows    ComfyUIWorkflowsConfig `json:"comfyui_workflows"`
}

func Default() Config {
	return Config{
		Enabled:             false,
		Route:               RouteConfig{},
		DefaultSize:         DefaultSize,
		DefaultQuality:      DefaultQuality,
		DefaultCount:        DefaultCount,
		MaxImagesPerRequest: DefaultMaxImagesPerReq,
		MaxImagesPerDay:     DefaultMaxImagesPerDay,
		MaxMicrosPerImage:   DefaultMaxMicrosPerImage,
		DailyBudgetMicros:   DefaultDailyBudgetMicros,
		MonthlyBudgetMicros: DefaultMonthBudgetMicros,
		MaxOutputBytes:      DefaultMaxOutputBytes,
		MaxOutputPixels:     DefaultMaxOutputPixels,
		MaxOutputDimension:  DefaultMaxOutputDimension,
		RequestTimeout:      configkit.Duration(DefaultRequestTimeout),
		PreserveC2PA:        true,
		StorePrompt:         true,
		ComfyUIWorkflows:    ComfyUIWorkflowsConfig{},
	}
}

func (c *Config) Validate() error {
	if c == nil {
		return configkit.Invalid("", "must not be nil")
	}
	var problems []error
	if !sizePattern.MatchString(strings.TrimSpace(c.DefaultSize)) {
		problems = append(problems, configkit.Invalid("default_size", "must be formatted as WxH (e.g. 1024x1024)"))
	}
	if !c.DefaultQuality.Valid() {
		problems = append(problems, configkit.Invalid("default_quality", "must be one of draft, standard, high"))
	}
	if c.MaxImagesPerRequest < 1 || c.MaxImagesPerRequest > 4 {
		problems = append(problems, configkit.Invalid("max_images_per_request", "must be between 1 and 4"))
	}
	if c.DefaultCount < 1 || (c.MaxImagesPerRequest >= 1 && c.DefaultCount > c.MaxImagesPerRequest) {
		problems = append(problems, configkit.Invalid("default_count", "must be between 1 and max_images_per_request"))
	}
	if c.MaxImagesPerDay < 1 || c.MaxImagesPerDay > 1000 {
		problems = append(problems, configkit.Invalid("max_images_per_day", "must be between 1 and 1000"))
	}
	if c.MaxMicrosPerImage < 0 {
		problems = append(problems, configkit.Invalid("max_micros_per_image", "must not be negative"))
	}
	if c.DailyBudgetMicros < 0 {
		problems = append(problems, configkit.Invalid("daily_budget_micros", "must not be negative"))
	}
	if c.MonthlyBudgetMicros < 0 {
		problems = append(problems, configkit.Invalid("monthly_budget_micros", "must not be negative"))
	}
	if c.DailyBudgetMicros > 0 && c.MonthlyBudgetMicros > 0 && c.DailyBudgetMicros > c.MonthlyBudgetMicros {
		problems = append(problems, configkit.Invalid("daily_budget_micros", "must not exceed monthly_budget_micros"))
	}
	if c.DailyBudgetMicros > 0 && c.MaxMicrosPerImage > c.DailyBudgetMicros {
		problems = append(problems, configkit.Invalid("max_micros_per_image", "must not exceed daily_budget_micros"))
	}
	if c.MaxOutputBytes <= 0 || c.MaxOutputBytes > 64*1024*1024 {
		problems = append(problems, configkit.Invalid("max_output_bytes", "must be between 1 and 67108864"))
	}
	if c.MaxOutputDimension < 64 || c.MaxOutputDimension > 8192 {
		problems = append(problems, configkit.Invalid("max_output_dimension", "must be between 64 and 8192"))
	}
	if c.MaxOutputPixels < 64*64 || c.MaxOutputPixels > 67108864 {
		problems = append(problems, configkit.Invalid("max_output_pixels", "must be between 4096 and 67108864"))
	}
	timeout := time.Duration(c.RequestTimeout)
	if timeout < MinRequestTimeout || timeout > MaxRequestTimeout {
		problems = append(problems, configkit.Invalid("request_timeout", "must be between 5s and 300s"))
	}
	if c.Enabled && strings.TrimSpace(c.Route.Primary) == "" {
		problems = append(problems, configkit.Invalid("route.primary", "is required when image_generation is enabled"))
	}
	if path := strings.TrimSpace(c.ComfyUIWorkflows.GenerateTemplateFile); path != "" {
		if err := ValidateComfyUITemplateFile(path); err != nil {
			problems = append(problems, configkit.Invalid("comfyui_workflows.generate_template_file", err.Error()))
		}
	}
	if path := strings.TrimSpace(c.ComfyUIWorkflows.EditTemplateFile); path != "" {
		if err := ValidateComfyUITemplateFile(path); err != nil {
			problems = append(problems, configkit.Invalid("comfyui_workflows.edit_template_file", err.Error()))
		}
	}
	return errors.Join(problems...)
}

func (c *Config) CandidateIDs() []string {
	if c == nil {
		return nil
	}
	out := make([]string, 0, 1+len(c.Route.Fallbacks))
	seen := make(map[string]bool, 1+len(c.Route.Fallbacks))
	if primary := strings.TrimSpace(c.Route.Primary); primary != "" {
		out = append(out, primary)
		seen[primary] = true
	}
	for _, fb := range c.Route.Fallbacks {
		trimmed := strings.TrimSpace(fb)
		if trimmed == "" || seen[trimmed] {
			continue
		}
		out = append(out, trimmed)
		seen[trimmed] = true
	}
	return out
}

func ValidateComfyUITemplateFile(path string) error {
	raw, err := readConfinedTemplateFile(path)
	if err != nil {
		return err
	}
	return ValidateComfyUITemplateJSON(raw)
}

func readConfinedTemplateFile(path string) ([]byte, error) {
	cleaned := filepath.Clean(strings.TrimSpace(path))
	if cleaned == "" || cleaned == "." {
		return nil, errors.New("template path must not be empty")
	}
	dir := filepath.Dir(cleaned)
	base := filepath.Base(cleaned)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open template directory: %w", err)
	}
	defer func() { _ = root.Close() }()
	info, err := root.Lstat(base)
	if err != nil {
		return nil, fmt.Errorf("stat template file %s: %w", base, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("template %s must be a regular file", base)
	}
	if info.Size() <= 0 || info.Size() > MaxTemplateFileBytes {
		return nil, fmt.Errorf("template %s size is out of bounds", base)
	}
	raw, err := root.ReadFile(base)
	if err != nil {
		return nil, fmt.Errorf("read template %s: %w", base, err)
	}
	return raw, nil
}

func ValidateComfyUITemplateJSON(raw []byte) error {
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return errors.New("template must be a valid JSON object")
	}
	if len(parsed) == 0 {
		return errors.New("template must not be empty")
	}
	matches := placeholderPattern.FindAllString(string(raw), -1)
	for _, token := range matches {
		if !slices.Contains(allowedPlaceholders, token) {
			return fmt.Errorf("unsupported placeholder %q", token)
		}
	}
	return nil
}
