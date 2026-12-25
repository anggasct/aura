package proactive

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
)

const (
	minCheckInterval = time.Minute
	maxCheckInterval = 24 * time.Hour
	minPassInterval  = 5 * time.Second
	maxPassInterval  = time.Hour
	maxBriefTopics   = 20
	maxTopicRunes    = 128
	maxFailureAlert  = 100
)

type Config struct {
	Enabled                     bool               `json:"enabled"`
	CheckInterval               configkit.Duration `json:"check_interval"`
	Timezone                    string             `json:"timezone,omitempty"`
	DestinationAlias            string             `json:"destination_alias"`
	MorningBriefTime            string             `json:"morning_brief_time"`
	EveningBriefTime            string             `json:"evening_brief_time"`
	BriefTopics                 []string           `json:"brief_topics,omitempty"`
	EnabledSources              []string           `json:"enabled_sources"`
	SourceFailureAlertThreshold int                `json:"source_failure_alert_threshold"`
	LogRetention                configkit.Duration `json:"log_retention"`
	PassInterval                configkit.Duration `json:"pass_interval"`
}

func Default() Config {
	return Config{
		Enabled:                     false,
		CheckInterval:               configkit.Duration(30 * time.Minute),
		Timezone:                    "",
		DestinationAlias:            "",
		MorningBriefTime:            "",
		EveningBriefTime:            "",
		EnabledSources:              []string{SourceApprovals, SourceWorkflows, SourceSchedule, SourceEmail, SourceGoals, SourcePersonal, SourceNodes, SourceSmartHome},
		SourceFailureAlertThreshold: 3,
		LogRetention:                configkit.Duration(30 * 24 * time.Hour),
		PassInterval:                configkit.Duration(time.Minute),
	}
}

func (c *Config) Validate() error {
	if c == nil {
		return configkit.Invalid("proactive", "must not be nil")
	}
	var errs []error
	interval := time.Duration(c.CheckInterval)
	if interval < minCheckInterval || interval > maxCheckInterval {
		errs = append(errs, configkit.Invalid("check_interval", "must be between 1m and 24h"))
	}
	if strings.TrimSpace(c.Timezone) == "" {
		errs = append(errs, configkit.Invalid("timezone", "must not be empty"))
	} else if _, err := time.LoadLocation(c.Timezone); err != nil {
		errs = append(errs, configkit.Invalid("timezone", "must be a valid IANA timezone"))
	}
	if c.MorningBriefTime != "" {
		if _, _, err := parseClockTime(c.MorningBriefTime); err != nil {
			errs = append(errs, configkit.Invalid("morning_brief_time", "must be HH:MM in 24-hour format"))
		}
	}
	if c.EveningBriefTime != "" {
		if _, _, err := parseClockTime(c.EveningBriefTime); err != nil {
			errs = append(errs, configkit.Invalid("evening_brief_time", "must be HH:MM in 24-hour format"))
		}
	}
	if len(c.BriefTopics) > maxBriefTopics {
		errs = append(errs, configkit.Invalid("brief_topics", "must have at most 20 topics"))
	}
	for i, topic := range c.BriefTopics {
		trimmed := strings.TrimSpace(topic)
		if trimmed == "" || len([]rune(trimmed)) > maxTopicRunes {
			errs = append(errs, configkit.Invalid("brief_topics["+strconv.Itoa(i)+"]", "must be non-empty and at most 128 characters"))
		}
	}
	seenSources := make(map[string]struct{}, len(c.EnabledSources))
	for i, src := range c.EnabledSources {
		if !isKnownSourceName(src) {
			errs = append(errs, configkit.Invalid("enabled_sources["+strconv.Itoa(i)+"]", "must be one of approvals, workflows, schedule, email, web, mcp, goals, personal, nodes, smart_home"))
			continue
		}
		if _, dup := seenSources[src]; dup {
			errs = append(errs, configkit.Invalid("enabled_sources["+strconv.Itoa(i)+"]", "must not contain duplicates"))
		}
		seenSources[src] = struct{}{}
	}
	if c.SourceFailureAlertThreshold < 1 || c.SourceFailureAlertThreshold > maxFailureAlert {
		errs = append(errs, configkit.Invalid("source_failure_alert_threshold", "must be between 1 and 100"))
	}
	if time.Duration(c.LogRetention) <= 0 {
		errs = append(errs, configkit.Invalid("log_retention", "must be positive"))
	}
	pass := time.Duration(c.PassInterval)
	if pass < minPassInterval || pass > maxPassInterval {
		errs = append(errs, configkit.Invalid("pass_interval", "must be between 5s and 1h"))
	}
	return errors.Join(errs...)
}

func parseClockTime(raw string) (hour, minute int, err error) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) != 5 || trimmed[2] != ':' {
		return 0, 0, errorf(ErrorCodeInvalidArgument, "clock time must use HH:MM format")
	}
	hour, err = strconv.Atoi(trimmed[:2])
	if err != nil || hour < 0 || hour > 23 {
		return 0, 0, errorf(ErrorCodeInvalidArgument, "clock hour must be between 00 and 23")
	}
	minute, err = strconv.Atoi(trimmed[3:])
	if err != nil || minute < 0 || minute > 59 {
		return 0, 0, errorf(ErrorCodeInvalidArgument, "clock minute must be between 00 and 59")
	}
	return hour, minute, nil
}

func isKnownSourceName(name string) bool {
	return slices.Contains([]string{
		SourceApprovals,
		SourceWorkflows,
		SourceSchedule,
		SourceEmail,
		SourceWeb,
		SourceMCP,
		SourceGoals,
		SourcePersonal,
		SourceNodes,
		SourceSmartHome,
	}, name)
}
