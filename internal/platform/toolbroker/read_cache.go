package toolbroker

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/tools"
)

const (
	DefaultReadCacheTTL           = 30 * time.Second
	MinReadCacheTTL               = 1 * time.Second
	MaxReadCacheDefaultTTL        = 5 * time.Minute
	DefaultReadCacheMaxTTL        = 60 * time.Second
	MaxReadCacheMaxTTL            = 10 * time.Minute
	DefaultReadCacheMaxEntries    = 512
	MinReadCacheMaxEntries        = 16
	MaxReadCacheMaxEntries        = 16384
	DefaultReadCacheMaxBytes      = 16 * 1024 * 1024
	MinReadCacheMaxBytes          = 64 * 1024
	MaxReadCacheMaxBytes          = 256 * 1024 * 1024
	DefaultReadCacheMaxEntryBytes = 64 * 1024
	MinReadCacheMaxEntryBytes     = 1024
	MaxReadCacheMaxEntryBytes     = 1024 * 1024
)

type ReadCacheConfig struct {
	Enabled            bool                          `json:"enabled"`
	DefaultTTL         configkit.Duration            `json:"default_ttl,omitempty"`
	MaxTTL             configkit.Duration            `json:"max_ttl,omitempty"`
	MaxEntries         int                           `json:"max_entries,omitempty"`
	MaxBytes           int64                         `json:"max_bytes,omitempty"`
	MaxEntryBytes      int64                         `json:"max_entry_bytes,omitempty"`
	PerToolTTL         map[string]configkit.Duration `json:"per_tool_ttl,omitempty"`
	AllowExternalTools []string                      `json:"allow_external_tools,omitempty"`
}

func (c *ReadCacheConfig) Validate() error {
	if c == nil || !c.Enabled {
		return nil
	}
	var problems []error
	defaultTTL := time.Duration(c.DefaultTTL)
	if defaultTTL == 0 {
		defaultTTL = DefaultReadCacheTTL
	} else if defaultTTL < MinReadCacheTTL || defaultTTL > MaxReadCacheDefaultTTL {
		problems = append(problems, configkit.Invalid("default_ttl", "must be between 1s and 5m"))
	}
	maxTTL := time.Duration(c.MaxTTL)
	if maxTTL == 0 {
		maxTTL = DefaultReadCacheMaxTTL
	} else if maxTTL < MinReadCacheTTL || maxTTL > MaxReadCacheMaxTTL {
		problems = append(problems, configkit.Invalid("max_ttl", "must be between 1s and 10m"))
	}
	if maxTTL < defaultTTL {
		problems = append(problems, configkit.Invalid("max_ttl", "must be greater than or equal to default_ttl"))
	}
	if c.MaxEntries != 0 && (c.MaxEntries < MinReadCacheMaxEntries || c.MaxEntries > MaxReadCacheMaxEntries) {
		problems = append(problems, configkit.Invalid("max_entries", "must be between 16 and 16384"))
	}
	maxBytes := c.MaxBytes
	if maxBytes == 0 {
		maxBytes = DefaultReadCacheMaxBytes
	} else if maxBytes < MinReadCacheMaxBytes || maxBytes > MaxReadCacheMaxBytes {
		problems = append(problems, configkit.Invalid("max_bytes", "must be between 65536 and 268435456"))
	}
	maxEntryBytes := c.MaxEntryBytes
	if maxEntryBytes == 0 {
		maxEntryBytes = DefaultReadCacheMaxEntryBytes
	} else if maxEntryBytes < MinReadCacheMaxEntryBytes || maxEntryBytes > MaxReadCacheMaxEntryBytes {
		problems = append(problems, configkit.Invalid("max_entry_bytes", "must be between 1024 and 1048576"))
	}
	if maxEntryBytes > maxBytes {
		problems = append(problems, configkit.Invalid("max_entry_bytes", "must not exceed max_bytes"))
	}
	for _, toolName := range slices.Sorted(maps.Keys(c.PerToolTTL)) {
		if strings.TrimSpace(toolName) == "" {
			problems = append(problems, configkit.Invalid("per_tool_ttl", "tool names must not be empty"))
			break
		}
		if time.Duration(c.PerToolTTL[toolName]) < 0 {
			problems = append(problems, configkit.Invalid("per_tool_ttl."+toolName, "must not be negative"))
		}
	}
	for _, toolName := range c.AllowExternalTools {
		if strings.TrimSpace(toolName) == "" {
			problems = append(problems, configkit.Invalid("allow_external_tools", "entries must not be empty"))
			break
		}
	}
	return errors.Join(problems...)
}

type cachedEntry struct {
	key              string
	output           json.RawMessage
	untrusted        bool
	workspaceTainted bool
	expiresAt        time.Time
	sizeBytes        int64
	domain           string
	sharedDomain     bool
	principalID      string
	agentID          string
}

type ReadCache struct {
	mu            sync.Mutex
	order         *list.List
	entries       map[string]*list.Element
	totalBytes    int64
	clock         durable.Clock
	defaultTTL    time.Duration
	maxTTL        time.Duration
	maxEntries    int
	maxBytes      int64
	maxEntryBytes int64
	perToolTTL    map[string]time.Duration
	allowExternal map[string]bool
	observer      func(ctx context.Context, outcome, domain string)
}

func NewReadCache(cfg *ReadCacheConfig, clock durable.Clock, observer func(ctx context.Context, outcome, domain string)) (*ReadCache, error) {
	if cfg == nil || !cfg.Enabled {
		return nil, configkit.Invalid("read_cache", "must be enabled")
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if clock == nil {
		clock = durable.RealClock()
	}
	defaultTTL := time.Duration(cfg.DefaultTTL)
	if defaultTTL == 0 {
		defaultTTL = DefaultReadCacheTTL
	}
	maxTTL := time.Duration(cfg.MaxTTL)
	if maxTTL == 0 {
		maxTTL = DefaultReadCacheMaxTTL
	}
	maxEntries := cfg.MaxEntries
	if maxEntries == 0 {
		maxEntries = DefaultReadCacheMaxEntries
	}
	maxBytes := cfg.MaxBytes
	if maxBytes == 0 {
		maxBytes = DefaultReadCacheMaxBytes
	}
	maxEntryBytes := cfg.MaxEntryBytes
	if maxEntryBytes == 0 {
		maxEntryBytes = DefaultReadCacheMaxEntryBytes
	}
	perTool := make(map[string]time.Duration, len(cfg.PerToolTTL))
	for name, dur := range cfg.PerToolTTL {
		perTool[name] = time.Duration(dur)
	}
	allowExt := make(map[string]bool, len(cfg.AllowExternalTools))
	for _, name := range cfg.AllowExternalTools {
		allowExt[strings.TrimSpace(name)] = true
	}
	return &ReadCache{
		order:         list.New(),
		entries:       make(map[string]*list.Element),
		clock:         clock,
		defaultTTL:    defaultTTL,
		maxTTL:        maxTTL,
		maxEntries:    maxEntries,
		maxBytes:      maxBytes,
		maxEntryBytes: maxEntryBytes,
		perToolTTL:    perTool,
		allowExternal: allowExt,
		observer:      observer,
	}, nil
}

func (c *ReadCache) isEligible(definition *tools.Definition) bool {
	if c == nil || definition == nil {
		return false
	}
	if definition.Server != "" || definition.Plugin != nil {
		if !c.allowExternal[definition.Name] {
			return false
		}
		if definition.Effectful || definition.StateChanging || definition.RequiresApproval ||
			definition.Orchestration || definition.FreshApproval || definition.NoStandingGrant ||
			definition.PreviewUntilApply {
			return false
		}
		return true
	}
	return definition.IsReadCacheEligible()
}

func (c *ReadCache) ttlFor(definition *tools.Definition) time.Duration {
	if c == nil || definition == nil {
		return 0
	}
	if override, ok := c.perToolTTL[definition.Name]; ok {
		if override <= 0 {
			return 0
		}
		return min(override, c.maxTTL)
	}
	ttl := c.defaultTTL
	if definition.ReadCache != nil && definition.ReadCache.DefaultTTL > 0 {
		ttl = definition.ReadCache.DefaultTTL
	}
	return min(ttl, c.maxTTL)
}

func cacheDomainFor(definition *tools.Definition) string {
	if definition == nil {
		return ""
	}
	if definition.ReadCache != nil && strings.TrimSpace(definition.ReadCache.Domain) != "" {
		return strings.TrimSpace(definition.ReadCache.Domain)
	}
	if definition.Operation != "" {
		if group, _, ok := strings.Cut(definition.Operation, "."); ok && group != "" {
			return group
		}
	}
	if definition.Server != "" {
		return "mcp:" + definition.Server
	}
	if definition.Plugin != nil && definition.Plugin.ID != "" {
		return "plugin:" + definition.Plugin.ID
	}
	return "other"
}

func isSharedCacheDomain(domain string) bool {
	switch domain {
	case "workspace", "kb", "skills", "profile":
		return true
	default:
		return false
	}
}

func cacheDomainsToInvalidate(definition *tools.Definition) []string {
	if definition == nil {
		return nil
	}
	if len(definition.InvalidatesCacheDomains) == 0 && !definition.StateChanging && !definition.Effectful {
		return nil
	}
	seen := make(map[string]bool, len(definition.InvalidatesCacheDomains)+1)
	out := make([]string, 0, len(definition.InvalidatesCacheDomains)+1)
	add := func(domain string) {
		domain = strings.TrimSpace(domain)
		if domain != "" && !seen[domain] {
			seen[domain] = true
			out = append(out, domain)
		}
	}
	for _, d := range definition.InvalidatesCacheDomains {
		add(d)
	}
	if definition.Operation != "" {
		if group, _, ok := strings.Cut(definition.Operation, "."); ok {
			add(group)
		}
	}
	if definition.Server != "" {
		add("mcp:" + definition.Server)
	}
	if definition.Plugin != nil && definition.Plugin.ID != "" {
		add("plugin:" + definition.Plugin.ID)
	}
	return out
}

func writeLenPrefixed(h io.Writer, s string) {
	var buf [24]byte
	prefix := strconv.AppendInt(buf[:0], int64(len(s)), 10)
	prefix = append(prefix, ':')
	_, _ = h.Write(prefix)
	_, _ = h.Write([]byte(s))
}

func writeCountPrefixed(h io.Writer, n int) {
	var buf [24]byte
	prefix := strconv.AppendInt(buf[:0], int64(n), 10)
	prefix = append(prefix, '#')
	_, _ = h.Write(prefix)
}

func readCacheKey(canonical *ToolRequest, definition *tools.Definition) (string, bool) {
	if canonical == nil || definition == nil {
		return "", false
	}
	if canonical.PrincipalID == "" || canonical.SessionRecord != nil {
		return "", false
	}
	argsDigest, err := canonicalArgumentsDigest(canonical.Arguments)
	if err != nil || argsDigest == "" {
		return "", false
	}
	serverOrPlugin := definition.Server
	if definition.Plugin != nil && definition.Plugin.ID != "" {
		serverOrPlugin = "plugin:" + definition.Plugin.ID
	}
	knowledge := slices.Clone(canonical.Knowledge)
	slices.Sort(knowledge)
	capabilities := slices.Clone(canonical.Capabilities)
	slices.Sort(capabilities)

	h := sha256.New()
	writeLenPrefixed(h, canonical.PrincipalID)
	writeLenPrefixed(h, string(canonical.PrincipalClass))
	writeLenPrefixed(h, canonical.AgentID)
	writeLenPrefixed(h, canonical.BotVersionID)
	writeLenPrefixed(h, canonical.ToolName)
	writeLenPrefixed(h, canonical.ToolVersion)
	writeLenPrefixed(h, argsDigest)
	writeLenPrefixed(h, serverOrPlugin)
	if canonical.WebOnlyRelief {
		writeLenPrefixed(h, "1")
	} else {
		writeLenPrefixed(h, "0")
	}
	writeCountPrefixed(h, len(knowledge))
	for _, k := range knowledge {
		writeLenPrefixed(h, k)
	}
	writeCountPrefixed(h, len(capabilities))
	for _, capName := range capabilities {
		writeLenPrefixed(h, capName)
	}
	return hex.EncodeToString(h.Sum(nil)), true
}

func (c *ReadCache) Lookup(ctx context.Context, key, domain string) (cachedEntry, bool) {
	if c == nil || key == "" {
		return cachedEntry{}, false
	}
	now := c.clock.Now()
	c.mu.Lock()
	elem, ok := c.entries[key]
	if !ok {
		c.mu.Unlock()
		c.observe(ctx, "miss", domain)
		return cachedEntry{}, false
	}
	entry, ok := elem.Value.(*cachedEntry)
	if !ok || !now.Before(entry.expiresAt) {
		c.removeElementLocked(elem)
		c.mu.Unlock()
		c.observe(ctx, "miss", domain)
		return cachedEntry{}, false
	}
	c.order.MoveToFront(elem)
	cloned := *entry
	cloned.output = slices.Clone(entry.output)
	c.mu.Unlock()
	c.observe(ctx, "hit", domain)
	return cloned, true
}

func (c *ReadCache) Put(key string, entry *cachedEntry) bool {
	if c == nil || key == "" || entry == nil {
		return false
	}
	size := int64(len(entry.output))
	if size > c.maxEntryBytes || size > c.maxBytes {
		return false
	}
	stored := *entry
	stored.key = key
	stored.output = slices.Clone(entry.output)
	stored.sizeBytes = size

	c.mu.Lock()
	defer c.mu.Unlock()
	if existing, ok := c.entries[key]; ok {
		c.removeElementLocked(existing)
	}
	elem := c.order.PushFront(&stored)
	c.entries[key] = elem
	c.totalBytes += size
	for c.order.Len() > c.maxEntries || c.totalBytes > c.maxBytes {
		back := c.order.Back()
		if back == nil {
			break
		}
		c.removeElementLocked(back)
	}
	return true
}

func (c *ReadCache) InvalidateDomains(ctx context.Context, principalID, agentID string, domains []string) int {
	if c == nil || len(domains) == 0 {
		return 0
	}
	domainSet := make(map[string]bool, len(domains))
	for _, d := range domains {
		domainSet[d] = true
	}
	removed := 0
	removedByDomain := make(map[string]int, len(domains))
	c.mu.Lock()
	for elem := c.order.Front(); elem != nil; {
		next := elem.Next()
		entry, ok := elem.Value.(*cachedEntry)
		if !ok {
			c.removeElementLocked(elem)
			elem = next
			continue
		}
		if domainSet[entry.domain] && (entry.sharedDomain || principalID == "" || (entry.principalID == principalID && entry.agentID == agentID)) {
			c.removeElementLocked(elem)
			removed++
			removedByDomain[entry.domain]++
		}
		elem = next
	}
	c.mu.Unlock()
	if removed > 0 {
		observed := make(map[string]bool, len(removedByDomain))
		for _, d := range domains {
			if observed[d] {
				continue
			}
			observed[d] = true
			for range removedByDomain[d] {
				c.observe(ctx, "invalidate", d)
			}
		}
	}
	return removed
}

func (c *ReadCache) Clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.order.Init()
	clear(c.entries)
	c.totalBytes = 0
}

func (c *ReadCache) removeElementLocked(elem *list.Element) {
	c.order.Remove(elem)
	entry, ok := elem.Value.(*cachedEntry)
	if !ok {
		return
	}
	delete(c.entries, entry.key)
	c.totalBytes -= entry.sizeBytes
	if c.totalBytes < 0 {
		c.totalBytes = 0
	}
}

func (c *ReadCache) observe(ctx context.Context, outcome, domain string) {
	if c.observer == nil {
		return
	}
	c.observer(ctx, outcome, normalizeMetricDomain(domain))
}

func normalizeMetricDomain(domain string) string {
	switch domain {
	case "workspace", "kb", "web":
		return domain
	default:
		return "other"
	}
}
