package constitution

import (
	"errors"
	"net/mail"
	"strings"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/secret"
)

const (
	DefaultDeadManGraceHours = 72
	MinDeadManGraceHours     = 72
	MaxDeadManGraceHours     = 24 * 30
)

type Config struct {
	Enabled           bool   `json:"enabled"`
	Required          bool   `json:"required"`
	AnchorPath        string `json:"anchor_path"`
	DeadManGraceHours int    `json:"dead_man_grace_hours"`
	// NoticeMail is the long-lived mail account that writes to the trusted
	// people. It is separate from the mailboxes the agent reads.
	NoticeMail NoticeMail `json:"notice_mail"`
}

type NoticeMail struct {
	Host        string     `json:"host"`
	Port        int        `json:"port"`
	Username    string     `json:"username"`
	From        string     `json:"from"`
	PasswordRef secret.Ref `json:"password_ref"`
}

func (m *NoticeMail) Configured() bool {
	return m != nil && m.Host != ""
}

func (m *NoticeMail) validate() error {
	if m.Host == "" && m.Port == 0 && m.Username == "" && m.From == "" && m.PasswordRef.IsZero() {
		return nil
	}
	var problems []error
	if strings.TrimSpace(m.Host) == "" {
		problems = append(problems, configkit.Invalid("notice_mail.host", "must be set"))
	}
	if m.Port < 1 || m.Port > 65535 {
		problems = append(problems, configkit.Invalid("notice_mail.port", "must be between 1 and 65535"))
	}
	if strings.TrimSpace(m.Username) == "" {
		problems = append(problems, configkit.Invalid("notice_mail.username", "must be set"))
	}
	if address, err := mail.ParseAddress(m.From); err != nil || address.Address != m.From {
		problems = append(problems, configkit.Invalid("notice_mail.from", "must be a plain email address"))
	}
	if m.PasswordRef.IsZero() {
		problems = append(problems, configkit.Invalid("notice_mail.password_ref", "must reference a secret"))
	}
	return errors.Join(problems...)
}

func Default() Config {
	return Config{
		Enabled:           false,
		Required:          false,
		AnchorPath:        "",
		DeadManGraceHours: DefaultDeadManGraceHours,
	}
}

func (c *Config) Validate() error {
	if c == nil {
		return configkit.Invalid("", "must not be nil")
	}
	var problems []error
	if c.DeadManGraceHours < MinDeadManGraceHours || c.DeadManGraceHours > MaxDeadManGraceHours {
		problems = append(problems, configkit.Invalid("dead_man_grace_hours", "must be between 72 and 720"))
	}
	problems = append(problems, c.NoticeMail.validate())
	return errors.Join(problems...)
}
