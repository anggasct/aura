package config

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	InitProfileMinimal = "minimal"
	InitProfileFull    = "full"
)

type InitResult struct {
	Path         string `json:"path"`
	Profile      string `json:"profile"`
	BytesWritten int64  `json:"bytes_written"`
	Overwritten  bool   `json:"overwritten"`
}

func RenderStarterConfig(profile string) ([]byte, error) {
	switch strings.ToLower(strings.TrimSpace(profile)) {
	case "", InitProfileMinimal:
		return []byte(minimalStarterTemplate), nil
	case InitProfileFull:
		return []byte(fullStarterTemplate), nil
	default:
		return nil, fault.New(ErrorCodeInvalidInitInput, fmt.Sprintf("unsupported profile %q (expected minimal or full)", profile))
	}
}

func WriteStarterConfig(outPath, profile string, overwrite bool) (*InitResult, error) {
	normProfile := strings.ToLower(strings.TrimSpace(profile))
	if normProfile == "" {
		normProfile = InitProfileMinimal
	}
	data, err := RenderStarterConfig(normProfile)
	if err != nil {
		return nil, err
	}
	parentDir, baseName, cleanPath, err := validateInitPath(outPath)
	if err != nil {
		return nil, err
	}
	root, err := openOrCreateParentRoot(parentDir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()

	existed, err := inspectInitTarget(root, baseName, cleanPath, overwrite)
	if err != nil {
		return nil, err
	}

	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return nil, fmt.Errorf("generate config init temp name: %w", err)
	}
	tmpName := ".aura-config-init-" + hex.EncodeToString(suffix[:]) + ".tmp"

	tmpFile, err := root.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create starter config temp file: %w", err)
	}
	cleaned := false
	cleanup := func() {
		if !cleaned {
			cleaned = true
			_ = root.Remove(tmpName)
		}
	}
	defer cleanup()

	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		return nil, fmt.Errorf("write starter config temp file: %w", err)
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return nil, fmt.Errorf("sync starter config temp file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return nil, fmt.Errorf("close starter config temp file: %w", err)
	}

	if !overwrite {
		if err := root.Link(tmpName, baseName); err != nil {
			if errors.Is(err, fs.ErrExist) {
				return nil, fault.New(ErrorCodeConfigExists, fmt.Sprintf("config destination %s already exists; pass --overwrite to replace it", cleanPath))
			}
			return nil, fmt.Errorf("commit starter config: %w", err)
		}
		cleanup()
	} else {
		existed, err = inspectInitTarget(root, baseName, cleanPath, true)
		if err != nil {
			return nil, err
		}
		if err := root.Rename(tmpName, baseName); err != nil {
			return nil, fmt.Errorf("replace starter config: %w", err)
		}
		cleaned = true
	}

	syncParentDir(root)
	return &InitResult{
		Path:         cleanPath,
		Profile:      normProfile,
		BytesWritten: int64(len(data)),
		Overwritten:  existed,
	}, nil
}

func validateInitPath(raw string) (parentDir, baseName, cleanPath string, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", "", fault.New(ErrorCodeInvalidInitInput, "config destination path must not be empty")
	}
	if strings.ContainsRune(trimmed, '\x00') {
		return "", "", "", fault.New(ErrorCodeInvalidInitInput, "config destination path must not contain NUL bytes")
	}
	if strings.HasSuffix(trimmed, "/") || strings.HasSuffix(trimmed, string(os.PathSeparator)) {
		return "", "", "", fault.New(ErrorCodeInvalidInitInput, "config destination path must name a file, not a directory")
	}
	rawBase := filepath.Base(trimmed)
	if rawBase == "" || rawBase == "." || rawBase == ".." || rawBase == string(os.PathSeparator) {
		return "", "", "", fault.New(ErrorCodeInvalidInitInput, "config destination path must name a regular file")
	}
	absPath, err := filepath.Abs(trimmed)
	if err != nil {
		return "", "", "", fmt.Errorf("resolve config destination path: %w", err)
	}
	cleanPath = filepath.Clean(absPath)
	baseName = filepath.Base(cleanPath)
	if baseName == "" || baseName == "." || baseName == ".." || baseName == string(os.PathSeparator) {
		return "", "", "", fault.New(ErrorCodeInvalidInitInput, "config destination path must name a regular file")
	}
	parentDir = filepath.Dir(cleanPath)
	return parentDir, baseName, cleanPath, nil
}

func openOrCreateParentRoot(parentDir string) (*os.Root, error) {
	info, err := os.Lstat(parentDir)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return nil, errors.New("config destination parent must be a real directory, not a symlink")
		}
		root, openErr := os.OpenRoot(parentDir)
		if openErr != nil {
			return nil, fmt.Errorf("open config parent directory: %w", openErr)
		}
		return root, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("inspect config parent directory: %w", err)
	}

	var missing []string
	cur := parentDir
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return nil, errors.New("config destination parent has no existing ancestor directory")
		}
		missing = append(missing, filepath.Base(cur))
		cur = parent
		ancInfo, ancErr := os.Lstat(cur)
		if ancErr == nil {
			if ancInfo.Mode()&os.ModeSymlink != 0 || !ancInfo.IsDir() {
				return nil, errors.New("config destination parent must be a real directory, not a symlink")
			}
			break
		}
		if !errors.Is(ancErr, fs.ErrNotExist) {
			return nil, fmt.Errorf("inspect config ancestor directory: %w", ancErr)
		}
	}

	slices.Reverse(missing)
	curRoot, err := os.OpenRoot(cur)
	if err != nil {
		return nil, fmt.Errorf("open config ancestor directory: %w", err)
	}
	for _, seg := range missing {
		if mkErr := curRoot.Mkdir(seg, 0o700); mkErr != nil && !errors.Is(mkErr, fs.ErrExist) {
			_ = curRoot.Close()
			return nil, fmt.Errorf("create config directory %s: %w", seg, mkErr)
		}
		segInfo, statErr := curRoot.Lstat(seg)
		if statErr != nil {
			_ = curRoot.Close()
			return nil, fmt.Errorf("inspect created config directory %s: %w", seg, statErr)
		}
		if segInfo.Mode()&os.ModeSymlink != 0 || !segInfo.IsDir() {
			_ = curRoot.Close()
			return nil, errors.New("config destination parent must be a real directory, not a symlink")
		}
		nextRoot, openErr := curRoot.OpenRoot(seg)
		_ = curRoot.Close()
		if openErr != nil {
			return nil, fmt.Errorf("open created config directory %s: %w", seg, openErr)
		}
		curRoot = nextRoot
	}
	return curRoot, nil
}

func inspectInitTarget(root *os.Root, baseName, cleanPath string, overwrite bool) (bool, error) {
	info, err := root.Lstat(baseName)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("cannot inspect config destination: %w", err)
	}
	if !info.Mode().IsRegular() {
		return false, errors.New("config destination must be a regular file, not a symlink, directory, or special file")
	}
	if !overwrite {
		return false, fault.New(ErrorCodeConfigExists, fmt.Sprintf("config destination %s already exists; pass --overwrite to replace it", cleanPath))
	}
	return true, nil
}

func syncParentDir(root *os.Root) {
	dir, err := root.Open(".")
	if err != nil {
		return
	}
	_ = dir.Sync()
	_ = dir.Close()
}

const minimalStarterTemplate = `# Aura starter configuration (minimal profile).
# Validate any changes with: aura config check
version: 1

models:
  definitions:
    primary:
      protocol: anthropic_messages
      model: claude-sonnet-5-5
      api_key_ref: env://ANTHROPIC_API_KEY
      capabilities:
        streaming: true
        tools: true
        structured_output: true
        reasoning: true
        context_tokens: 200000
        tokenizer: cl100k
        usage_reporting: true
    # auxiliary:
    #   protocol: anthropic_messages
    #   model: claude-haiku-4-5
    #   api_key_ref: env://ANTHROPIC_API_KEY
    #   capabilities:
    #     streaming: true
    #     tools: true
    #     structured_output: true
    #     reasoning: false
    #     context_tokens: 200000
    #     tokenizer: cl100k
    #     usage_reporting: true
  # routing:
  #   default: primary
  #   compression: auxiliary

# Optional: customize data directory and tool workspace.
# Keep storage.path and tools.workspace outside each other (no nesting).
# storage:
#   path: /var/lib/aura/data

tools: {}
skills: {}
context: {}
profile: {}
children: {}
vision: {}

# Optional: enable build capabilities (for example on exec-linux builds).
# capabilities:
#   enabled:
#     - exec-linux

# Optional: configure messaging channels using env:// or file:// secret refs.
# channels:
#   discord:
#     enabled: true
#     accounts:
#       - name: main
#         bot_token_ref: env://DISCORD_BOT_TOKEN
#         allowed_user_ids:
#           - "123456789012345678"
#         link_previews: false
#   telegram:
#     enabled: true
#     accounts:
#       - name: main
#         bot_token_ref: file:///etc/aura/secrets/telegram-bot-token
#         allowed_user_ids:
#           - "123456789"
#         link_previews: false
`

const fullStarterTemplate = `# Aura starter configuration (full profile).
# Secrets must always be referenced via env://VAR or file:///abs/path.
# Validate any changes with: aura config check
version: 1

models:
  definitions:
    primary:
      protocol: anthropic_messages
      model: claude-sonnet-5-5
      api_key_ref: env://ANTHROPIC_API_KEY
      capabilities:
        streaming: true
        tools: true
        structured_output: true
        reasoning: true
        context_tokens: 200000
        tokenizer: cl100k
        usage_reporting: true
    # auxiliary:
    #   protocol: anthropic_messages
    #   model: claude-haiku-4-5
    #   api_key_ref: env://ANTHROPIC_API_KEY
    #   capabilities:
    #     streaming: true
    #     tools: true
    #     structured_output: true
    #     reasoning: false
    #     context_tokens: 200000
    #     tokenizer: cl100k
    #     usage_reporting: true
  # routing:
  #   default: primary
  #   compression: auxiliary

# Keep storage.path and tools.workspace in separate, non-nested directories.
storage:
  busy_timeout: 5s
  artifact_quota: 1GiB
  backup_directory: backups
  backup_retention: 14

tools:
  workspace: /srv/aura/workspace
  exec:
    timeout: 30s
    max_stdout_bytes: 65536
    max_stderr_bytes: 65536
  fetch:
    timeout: 30s
    max_redirects: 5
    max_encoded_bytes: 2097152
    max_decoded_bytes: 8388608
  web_search:
    provider: duckduckgo
    max_results: 5
    # Optional ordered fallback chain (replaces top-level provider when set).
    # Leave commented for zero-key DuckDuckGo out of the box.
    # providers:
    #   - provider: searxng
    #     endpoint: http://127.0.0.1:8888/search
    #     timeout: 6s
    #     # Set allow_private_endpoint: true only for a trusted LAN SearXNG host.
    #     # allow_private_endpoint: true
    #   - provider: brave
    #     credential_ref: env://AURA_BRAVE_API_KEY
    #     timeout: 8s
    #   - provider: tavily
    #     credential_ref: env://AURA_TAVILY_API_KEY
    #     timeout: 8s
    #   - provider: duckduckgo
    #     timeout: 10s
  # Optional native local git tools (opt-in for coding/workspace owners).
  # Disabled by default so chat-only setups have zero git tool-catalog clutter.
  # git:
  #   enabled: false
  #   allow_push: true
  #   timeout: 30s
  #   push_timeout: 60s
  #   max_diff_bytes: 65536
  #   max_diff_lines: 1000
  #   max_log_entries: 50
  #   max_output_bytes: 65536
  #   ssh_identity_file: /etc/aura/secrets/git-push-id

workflows:
  definitions_dir: /etc/aura/workflows
  max_concurrent_steps: 4
  default_step_timeout: 5m0s

# Channels are disabled by default. Supply tokens via env:// or file:// refs.
channels:
  discord:
    enabled: false
    # accounts:
    #   - name: main
    #     bot_token_ref: env://DISCORD_BOT_TOKEN
    #     # Quote 64-bit Discord snowflake IDs as strings.
    #     allowed_user_ids:
    #       - "123456789012345678"
    #     link_previews: false
  telegram:
    enabled: false
    # accounts:
    #   - name: main
    #     bot_token_ref: file:///etc/aura/secrets/telegram-bot-token
    #     allowed_user_ids:
    #       - "123456789"
    #     link_previews: false
  email:
    enabled: false
  http:
    enabled: false
    listen_address: 127.0.0.1:8284

broadcast:
  timezone: UTC
  quiet_hours:
    enabled: false
    start: "23:00"
    end: "07:00"
  agent_notices_per_hour: 10
  max_digest_items: 20

scheduler:
  enabled: true
  default_timezone: UTC
  occurrence_retention: 720h0m0s

skills:
  enabled: true
  roots:
    - /srv/aura/skills
  auto_select: true
  max_indexed_skills: 256
  max_instruction_tokens: 5000
  max_session_context_tokens: 15000
  max_resource_bytes: 8388608

children:
  enabled: true
  max_depth: 1
  max_active_per_parent: 2
  max_active_global: 4
  default_timeout: 5m0s
  max_timeout: 30m0s
  recovery: interrupt

# Enabling memory.embedding_enabled or profile.embedding_enabled requires
# configuring knowledge.embedding.
memory:
  enabled: true
  embedding_enabled: false
  recall_token_budget: 2000
  summary_ttl: 720h0m0s
  event_ttl: 720h0m0s

profile:
  enabled: true
  embedding_enabled: false
  max_context_facts: 20
  max_context_tokens: 1024
  candidate_min_confidence: 0.7

context:
  enabled: true
  recent_complete_turns: 10
  safety_margin_tokens: 1024
  high_water_ratio: 0.9
  summary:
    task: compression
    max_source_tokens: 32768
    max_output_tokens: 2048

vision:
  enabled: true
  max_encoded_bytes: 20971520
  max_images: 4
  detail: auto

replay:
  enabled: true
  max_events: 10000
  max_transcript_bytes: 8MiB

plugins:
  desired: []

# Optional sections (uncomment as needed):
# capabilities:
#   enabled: []
# owner:
#   name: Owner
#   language: en
#   timezone: UTC
#   identities:
#     - "discord:123456789012345678"
# agents:
#   definitions: []
# bindings: []
# Knowledge & optional semantic embeddings (off by default):
# ID/EN conversational filler hygiene and FTS5 lexical recall are always on with zero config and zero API calls.
# Uncomment below to enable opt-in semantic embeddings (shared by knowledge, memory.embedding_enabled, and profile.embedding_enabled).
# knowledge:
#   embedding:
#     api_style: gemini
#     base_url: https://generativelanguage.googleapis.com
#     model: gemini-embedding-001
#     dimensions: 768
#     credential_ref: env://GEMINI_API_KEY
# # OpenAI preset:
# #   api_style: openai
# #   base_url: https://api.openai.com/v1
# #   model: text-embedding-3-small
# #   dimensions: 1536
# #   credential_ref: env://OPENAI_API_KEY
# # Local Ollama preset (zero credential required on loopback):
# #   api_style: ollama
# #   base_url: http://127.0.0.1:11434
# #   model: bge-m3
# #   dimensions: 1024
# #   omit_dimensions: true
# mcp:
#   servers: []
# logging:
#   level: info
#   format: text
# server:
#   host: 127.0.0.1
#   port: 8280
# health:
#   listen: 127.0.0.1:8281
#   check_interval: 1m0s
# usage:
#   currency: USD
#   daily_budget_micros: 10000000
# telemetry:
#   exporter: none
#   sample_ratio: 0.1
`
