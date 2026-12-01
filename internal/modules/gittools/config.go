package gittools

import (
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/configkit"
)

const (
	defaultTimeout        = 30 * time.Second
	minTimeout            = time.Second
	maxTimeout            = 5 * time.Minute
	defaultPushTimeout    = 60 * time.Second
	minPushTimeout        = 5 * time.Second
	maxPushTimeout        = 10 * time.Minute
	defaultMaxDiffBytes   = int64(64 << 10)
	minMaxDiffBytes       = int64(4096)
	hardMaxDiffBytes      = int64(256 << 10)
	defaultMaxDiffLines   = 1000
	minMaxDiffLines       = 10
	hardMaxDiffLines      = 5000
	defaultMaxLogEntries  = 50
	minMaxLogEntries      = 1
	hardMaxLogEntries     = 200
	defaultMaxOutputBytes = int64(64 << 10)
	minMaxOutputBytes     = int64(4096)
	hardMaxOutputBytes    = int64(256 << 10)
	maxAuthorFieldBytes   = 128
)

type Config struct {
	Enabled        bool               `json:"enabled"`
	AllowPush      bool               `json:"allow_push"`
	Timeout        configkit.Duration `json:"timeout"`
	PushTimeout    configkit.Duration `json:"push_timeout"`
	MaxDiffBytes   int64              `json:"max_diff_bytes"`
	MaxDiffLines   int                `json:"max_diff_lines"`
	MaxLogEntries  int                `json:"max_log_entries"`
	MaxOutputBytes int64              `json:"max_output_bytes"`
	AuthorName     string             `json:"author_name,omitempty"`
	AuthorEmail    string             `json:"author_email,omitempty"`
}

func Default() *Config {
	return &Config{
		Enabled:        false,
		AllowPush:      true,
		Timeout:        configkit.Duration(defaultTimeout),
		PushTimeout:    configkit.Duration(defaultPushTimeout),
		MaxDiffBytes:   defaultMaxDiffBytes,
		MaxDiffLines:   defaultMaxDiffLines,
		MaxLogEntries:  defaultMaxLogEntries,
		MaxOutputBytes: defaultMaxOutputBytes,
	}
}

func (*Config) Default() any {
	return Default()
}

func (c *Config) Validate() error {
	if c == nil {
		return nil
	}
	var problems []error
	timeout := time.Duration(c.Timeout)
	if timeout < minTimeout || timeout > maxTimeout {
		problems = append(problems, configkit.Invalid("timeout", "must be between 1s and 5m"))
	}
	pushTimeout := time.Duration(c.PushTimeout)
	if pushTimeout < minPushTimeout || pushTimeout > maxPushTimeout {
		problems = append(problems, configkit.Invalid("push_timeout", "must be between 5s and 10m"))
	}
	if c.MaxDiffBytes < minMaxDiffBytes || c.MaxDiffBytes > hardMaxDiffBytes {
		problems = append(problems, configkit.Invalid("max_diff_bytes", "must be between 4096 and 262144"))
	}
	if c.MaxDiffLines < minMaxDiffLines || c.MaxDiffLines > hardMaxDiffLines {
		problems = append(problems, configkit.Invalid("max_diff_lines", "must be between 10 and 5000"))
	}
	if c.MaxLogEntries < minMaxLogEntries || c.MaxLogEntries > hardMaxLogEntries {
		problems = append(problems, configkit.Invalid("max_log_entries", "must be between 1 and 200"))
	}
	if c.MaxOutputBytes < minMaxOutputBytes || c.MaxOutputBytes > hardMaxOutputBytes {
		problems = append(problems, configkit.Invalid("max_output_bytes", "must be between 4096 and 262144"))
	}
	if err := validateAuthorField("author_name", c.AuthorName); err != nil {
		problems = append(problems, err)
	}
	if err := validateAuthorField("author_email", c.AuthorEmail); err != nil {
		problems = append(problems, err)
	}
	return errors.Join(problems...)
}

func validateAuthorField(field, value string) error {
	if value == "" {
		return nil
	}
	if !utf8.ValidString(value) {
		return configkit.Invalid(field, "must be valid UTF-8")
	}
	if len(value) > maxAuthorFieldBytes {
		return configkit.Invalid(field, "must be at most 128 bytes")
	}
	if strings.TrimSpace(value) == "" {
		return configkit.Invalid(field, "must not be blank")
	}
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return configkit.Invalid(field, "must not contain control characters")
		}
	}
	return nil
}
