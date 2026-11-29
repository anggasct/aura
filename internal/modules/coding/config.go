package coding

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/configkit"
)

const (
	DefaultGitBinary         = "/usr/bin/git"
	DefaultMaxFileBytes      = 49152
	MinMaxFileBytes          = 1024
	MaxMaxFileBytes          = 262144
	DefaultMaxDirEntries     = 500
	MinMaxDirEntries         = 1
	MaxMaxDirEntries         = 5000
	DefaultMaxSearchMatches  = 100
	MinMaxSearchMatches      = 1
	MaxMaxSearchMatches      = 500
	DefaultMaxSearchFiles    = 5000
	MinMaxSearchFiles        = 1
	MaxMaxSearchFiles        = 50000
	DefaultMaxSearchBytes    = 16777216
	MinMaxSearchBytes        = 65536
	MaxMaxSearchBytes        = 67108864
	DefaultSearchTimeout     = 10 * time.Second
	MinSearchTimeout         = time.Second
	MaxSearchTimeout         = 60 * time.Second
	DefaultGitTimeout        = 10 * time.Second
	MinGitTimeout            = time.Second
	MaxGitTimeout            = 60 * time.Second
	DefaultMaxGitOutputBytes = 49152
	MinMaxGitOutputBytes     = 4096
	MaxMaxGitOutputBytes     = 524288
	MaxRepos                 = 64
	MaxDescriptionRunes      = 200
	RepoAliasPattern         = `^[a-z][a-z0-9_-]{0,63}$`
)

var repoAliasRE = regexp.MustCompile(RepoAliasPattern)

type Config struct {
	GitBinary         string             `json:"git_binary"`
	MaxFileBytes      int64              `json:"max_file_bytes"`
	MaxDirEntries     int                `json:"max_dir_entries"`
	MaxSearchMatches  int                `json:"max_search_matches"`
	MaxSearchFiles    int                `json:"max_search_files"`
	MaxSearchBytes    int64              `json:"max_search_bytes"`
	SearchTimeout     configkit.Duration `json:"search_timeout"`
	GitTimeout        configkit.Duration `json:"git_timeout"`
	MaxGitOutputBytes int64              `json:"max_git_output_bytes"`
	Repos             []RepoConfig       `json:"repos"`
}

type RepoConfig struct {
	Alias       string `json:"alias"`
	Path        string `json:"path"`
	Description string `json:"description,omitempty"`
}

func Default() *Config {
	return &Config{
		GitBinary:         DefaultGitBinary,
		MaxFileBytes:      DefaultMaxFileBytes,
		MaxDirEntries:     DefaultMaxDirEntries,
		MaxSearchMatches:  DefaultMaxSearchMatches,
		MaxSearchFiles:    DefaultMaxSearchFiles,
		MaxSearchBytes:    DefaultMaxSearchBytes,
		SearchTimeout:     configkit.Duration(DefaultSearchTimeout),
		GitTimeout:        configkit.Duration(DefaultGitTimeout),
		MaxGitOutputBytes: DefaultMaxGitOutputBytes,
	}
}

func ValidRepoAlias(alias string) bool {
	return repoAliasRE.MatchString(alias)
}

func (c *Config) HasRepos() bool {
	return c != nil && len(c.Repos) > 0
}

func (c *Config) Repo(alias string) (RepoConfig, bool) {
	if c == nil {
		return RepoConfig{}, false
	}
	for i := range c.Repos {
		if c.Repos[i].Alias == alias {
			return c.Repos[i], true
		}
	}
	return RepoConfig{}, false
}

func (c *Config) Validate() error {
	if c == nil {
		return nil
	}
	var problems []error
	if err := validateAbsoluteCleanPath("git_binary", c.GitBinary, false); err != nil {
		problems = append(problems, err)
	}
	if c.MaxFileBytes < MinMaxFileBytes || c.MaxFileBytes > MaxMaxFileBytes {
		problems = append(problems, configkit.Invalid("max_file_bytes", fmt.Sprintf("must be between %d and %d", MinMaxFileBytes, MaxMaxFileBytes)))
	}
	if c.MaxDirEntries < MinMaxDirEntries || c.MaxDirEntries > MaxMaxDirEntries {
		problems = append(problems, configkit.Invalid("max_dir_entries", fmt.Sprintf("must be between %d and %d", MinMaxDirEntries, MaxMaxDirEntries)))
	}
	if c.MaxSearchMatches < MinMaxSearchMatches || c.MaxSearchMatches > MaxMaxSearchMatches {
		problems = append(problems, configkit.Invalid("max_search_matches", fmt.Sprintf("must be between %d and %d", MinMaxSearchMatches, MaxMaxSearchMatches)))
	}
	if c.MaxSearchFiles < MinMaxSearchFiles || c.MaxSearchFiles > MaxMaxSearchFiles {
		problems = append(problems, configkit.Invalid("max_search_files", fmt.Sprintf("must be between %d and %d", MinMaxSearchFiles, MaxMaxSearchFiles)))
	}
	if c.MaxSearchBytes < MinMaxSearchBytes || c.MaxSearchBytes > MaxMaxSearchBytes {
		problems = append(problems, configkit.Invalid("max_search_bytes", fmt.Sprintf("must be between %d and %d", MinMaxSearchBytes, MaxMaxSearchBytes)))
	}
	if d := time.Duration(c.SearchTimeout); d < MinSearchTimeout || d > MaxSearchTimeout {
		problems = append(problems, configkit.Invalid("search_timeout", "must be between 1s and 60s"))
	}
	if d := time.Duration(c.GitTimeout); d < MinGitTimeout || d > MaxGitTimeout {
		problems = append(problems, configkit.Invalid("git_timeout", "must be between 1s and 60s"))
	}
	if c.MaxGitOutputBytes < MinMaxGitOutputBytes || c.MaxGitOutputBytes > MaxMaxGitOutputBytes {
		problems = append(problems, configkit.Invalid("max_git_output_bytes", fmt.Sprintf("must be between %d and %d", MinMaxGitOutputBytes, MaxMaxGitOutputBytes)))
	}
	if len(c.Repos) > MaxRepos {
		problems = append(problems, configkit.Invalid("repos", fmt.Sprintf("must list at most %d repositories", MaxRepos)))
	}
	seen := make(map[string]struct{}, len(c.Repos))
	for i := range c.Repos {
		repo := &c.Repos[i]
		prefix := fmt.Sprintf("repos[%d]", i)
		if !ValidRepoAlias(repo.Alias) {
			problems = append(problems, configkit.Invalid(prefix+".alias", "must be lowercase letters, digits, '-' or '_', start with a letter, and be at most 64 characters"))
		} else if _, dup := seen[repo.Alias]; dup {
			problems = append(problems, configkit.Invalid(prefix+".alias", "duplicate repository alias"))
		} else {
			seen[repo.Alias] = struct{}{}
		}
		if err := validateAbsoluteCleanPath(prefix+".path", repo.Path, true); err != nil {
			problems = append(problems, err)
		}
		if err := validateDescription(prefix+".description", repo.Description); err != nil {
			problems = append(problems, err)
		}
	}
	return errors.Join(problems...)
}

func validateAbsoluteCleanPath(field, value string, forbidRoot bool) error {
	switch {
	case value == "":
		return configkit.Invalid(field, "must not be empty")
	case strings.ContainsRune(value, 0):
		return configkit.Invalid(field, "must not contain a NUL byte")
	case !filepath.IsAbs(value):
		return configkit.Invalid(field, "must be an absolute path")
	case filepath.Clean(value) != value:
		return configkit.Invalid(field, "must be a clean canonical path")
	case forbidRoot && value == "/":
		return configkit.Invalid(field, "must not be the filesystem root")
	default:
		return nil
	}
}

func validateDescription(field, desc string) error {
	if desc == "" {
		return nil
	}
	if utf8.RuneCountInString(desc) > MaxDescriptionRunes {
		return configkit.Invalid(field, fmt.Sprintf("must be at most %d characters", MaxDescriptionRunes))
	}
	if strings.ContainsFunc(desc, unicode.IsControl) {
		return configkit.Invalid(field, "must be a single line without control characters")
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(desc)), "[untrusted") {
		return configkit.Invalid(field, "must not start with an untrusted marker")
	}
	return nil
}
