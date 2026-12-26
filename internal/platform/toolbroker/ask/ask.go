package ask

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	MaxTitleRunes    = 240
	MaxDetailRunes   = 2000
	MaxMoreRunes     = 2000
	MaxSaysRunes     = 200
	MaxFromRunes     = 240
	MaxEveryRunes    = 240
	MaxCardJSONBytes = 32768
)

type Card struct {
	Title           string `json:"title"`
	Detail          string `json:"detail"`
	More            string `json:"more,omitempty"`
	Says            string `json:"says,omitempty"`
	From            string `json:"from,omitempty"`
	Outside         bool   `json:"outside,omitempty"`
	OutsideReason   string `json:"outside_reason,omitempty"`
	Every           string `json:"every,omitempty"`
	DetailTruncated bool   `json:"detail_truncated,omitempty"`
}

func (c *Card) Clone() *Card {
	if c == nil {
		return nil
	}
	copied := *c
	return &copied
}

type Input struct {
	ToolName          string
	Server            string
	PluginID          string
	Operation         string
	Arguments         json.RawMessage
	PreCallText       string
	SessionID         string
	AgentID           string
	PrincipalID       string
	PrincipalClass    principal.Class
	Tainted           bool
	Network           bool
	Delegation        *turn.DelegationContext
	ExecutionTarget   *turn.ExecutionTarget
	TargetDeviceName  string
	Containment       string
	ContainmentReason string
	StandingAllowed   bool
	StandingTTL       time.Duration
	Secrets           []string
	Redact            func(string) string
}

func CanAsk(def *tools.Definition) bool {
	if def == nil {
		return false
	}
	return def.RequiresApproval ||
		def.Effectful ||
		def.StateChanging ||
		def.IsExternalSink() ||
		def.Risk == tools.RiskChange ||
		def.Risk == tools.RiskTrustGrant ||
		def.Risk == tools.RiskDestructive
}

func HasEntry(toolName string) bool {
	_, ok := builtinEntries[toolName]
	return ok
}

func Format(in *Input) Card {
	if in == nil {
		return Card{Title: "Use tool?"}
	}
	args, isObj := parseArgsObject(in.Arguments)
	ctx := &formatContext{
		in:     in,
		args:   args,
		isObj:  isObj,
		used:   make(map[string]bool, len(args)),
		redact: in.Redact,
	}

	var title, detail string
	switch {
	case in.PluginID != "" || tools.IsPluginEntry(in.ToolName):
		title, detail = formatPluginCall(ctx)
	case in.Server != "" || tools.IsMCPEntry(in.ToolName):
		title, detail = formatMCPCall(ctx)
	default:
		if entry, ok := builtinEntries[in.ToolName]; ok {
			title, detail = entry(ctx)
		} else {
			title, detail = formatFallbackCall(ctx)
		}
	}

	if worker := delegationWorkerName(in.Delegation); worker != "" {
		escapedWorker := escape(worker)
		if !strings.HasPrefix(title, escapedWorker+": ") {
			title = escapedWorker + ": " + title
		}
	}

	if in.ToolName != "exec" && in.ToolName != "code_execute" {
		if c := containmentSummary(ctx); c != "" {
			if detail != "" {
				detail += "\n"
			}
			detail += "containment: " + c
			if strings.HasPrefix(in.ToolName, "git_") || in.ToolName == "aura_nodes_command" {
				if w := openCommandWarning(ctx); w != "" {
					detail += "\n" + w
				}
			}
		}
	}

	title, titleTruncated := capRunes(title, MaxTitleRunes)
	more, moreTruncated := buildMore(ctx)
	detail, detailTruncated := capRunes(detail, MaxDetailRunes)
	from, _ := capRunes(formatFrom(in), MaxFromRunes)
	every, _ := capRunes(formatEvery(in), MaxEveryRunes)
	truncated := titleTruncated || detailTruncated || moreTruncated

	outsideReason := ""
	if in.Tainted {
		outsideReason = "Aura has read text from outside in this chat."
	}
	card := Card{
		Title:           title,
		Detail:          detail,
		More:            more,
		Says:            formatSays(in),
		From:            from,
		Outside:         in.Tainted,
		OutsideReason:   outsideReason,
		Every:           every,
		DetailTruncated: truncated,
	}
	return fitCardBytes(&card)
}

func Fallback(toolName, cardText string, outside bool) Card {
	title := "Use " + escape(plainToolName(toolName)) + "?"
	if entry, ok := builtinEntries[toolName]; ok {
		ctx := &formatContext{
			in:   &Input{ToolName: toolName, Tainted: outside},
			used: map[string]bool{},
		}
		if t, _ := entry(ctx); t != "" {
			title = t
		}
	}
	title, titleTruncated := capRunes(title, MaxTitleRunes)
	detail, detailTruncated := capRunes(escapeMultiline(strings.TrimSpace(cardText)), MaxDetailRunes)
	card := Card{
		Title:           title,
		Detail:          detail,
		Outside:         outside,
		DetailTruncated: titleTruncated || detailTruncated,
	}
	return fitCardBytes(&card)
}

func fitCardBytes(card *Card) Card {
	if card == nil {
		return Card{}
	}
	out := *card
	encoded, err := json.Marshal(out)
	if err == nil && len(encoded) <= MaxCardJSONBytes {
		return out
	}
	out.DetailTruncated = true
	shrink := func(field *string, clearAt int) bool {
		n := utf8.RuneCountInString(*field)
		if n == 0 {
			return false
		}
		if clearAt >= 0 && n <= clearAt {
			*field = ""
			return true
		}
		next := max(1, n/2)
		if next == n {
			if clearAt >= 0 {
				*field = ""
				return true
			}
			return false
		}
		*field, _ = capRunes(*field, next)
		return true
	}
	for range 64 {
		encoded, err = json.Marshal(out)
		if err == nil && len(encoded) <= MaxCardJSONBytes {
			return out
		}
		switch {
		case shrink(&out.More, 32):
		case shrink(&out.Says, 32):
		case shrink(&out.Detail, 32):
		case shrink(&out.From, 32):
		case shrink(&out.Every, 32):
		case shrink(&out.Title, -1):
		default:
			return out
		}
	}
	return out
}

type formatContext struct {
	in     *Input
	args   map[string]json.RawMessage
	isObj  bool
	used   map[string]bool
	redact func(string) string
}

func (c *formatContext) raw(key string) (json.RawMessage, bool) {
	if !c.isObj {
		return nil, false
	}
	v, ok := c.args[key]
	if ok {
		c.used[key] = true
	}
	return v, ok
}

func (c *formatContext) str(key string) (string, bool) {
	raw, ok := c.raw(key)
	if !ok {
		return "", false
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return c.cleanString(s), true
	}
	return c.formatValue(raw), true
}

func (c *formatContext) rawStr(key string) (string, bool) {
	raw, ok := c.raw(key)
	if !ok {
		return "", false
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return c.applyRedact(s), true
	}
	return c.applyRedact(compactJSON(raw)), true
}

func (c *formatContext) strPeek(key string) (string, bool) {
	if !c.isObj {
		return "", false
	}
	raw, ok := c.args[key]
	if !ok {
		return "", false
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return c.applyRedact(s), true
	}
	return "", false
}

func (c *formatContext) val(key string) (string, bool) {
	raw, ok := c.raw(key)
	if !ok {
		return "", false
	}
	return c.formatValue(raw), true
}

func (c *formatContext) applyRedact(s string) string {
	if c.redact != nil {
		return c.redact(s)
	}
	return s
}

func (c *formatContext) cleanString(s string) string {
	return escape(c.applyRedact(s))
}

func (c *formatContext) formatValue(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		return escape(c.applyRedact(s))
	}
	var list []string
	if err := json.Unmarshal(trimmed, &list); err == nil {
		parts := make([]string, len(list))
		for i, item := range list {
			parts[i] = escape(c.applyRedact(item))
		}
		return strings.Join(parts, ", ")
	}
	return escape(c.applyRedact(compactJSON(trimmed)))
}

func (c *formatContext) lines(keys ...string) string {
	var out []string
	for _, key := range keys {
		if val, ok := c.val(key); ok {
			out = append(out, escape(key)+": "+val)
		}
	}
	return strings.Join(out, "\n")
}

func (c *formatContext) allLines() string {
	if !c.isObj {
		trimmed := bytes.TrimSpace(c.in.Arguments)
		if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("{}")) {
			return ""
		}
		return escape(c.applyRedact(compactJSON(trimmed)))
	}
	keys := make([]string, 0, len(c.args))
	for k := range c.args {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		val, _ := c.val(k)
		out = append(out, escape(k)+": "+val)
	}
	return strings.Join(out, "\n")
}

func buildMore(ctx *formatContext) (text string, truncated bool) {
	if !ctx.isObj || len(ctx.args) == 0 {
		return "", false
	}
	var extra []string
	for k := range ctx.args {
		if !ctx.used[k] {
			extra = append(extra, k)
		}
	}
	if len(extra) == 0 {
		return "", false
	}
	slices.Sort(extra)
	parts := make([]string, 0, len(extra))
	for _, k := range extra {
		val := ctx.formatValue(ctx.args[k])
		parts = append(parts, escape(k)+"="+val)
	}
	noun := "settings"
	if len(extra) == 1 {
		noun = "setting"
	}
	raw := fmt.Sprintf("and %d more %s: %s", len(extra), noun, strings.Join(parts, ", "))
	return capRunes(raw, MaxMoreRunes)
}

func parseArgsObject(raw json.RawMessage) (map[string]json.RawMessage, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return map[string]json.RawMessage{}, true
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
		return nil, false
	}
	return obj, true
}

func compactJSON(raw []byte) string {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return string(raw)
	}
	return buf.String()
}

func escape(s string) string {
	return tools.EscapeDisplayText(s)
}

func escapeMultiline(s string) string {
	if s == "" {
		return ""
	}
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = tools.EscapeDisplayText(line)
	}
	return strings.Join(lines, "\n")
}

func capRunes(s string, limit int) (text string, truncated bool) {
	if limit <= 0 || utf8.RuneCountInString(s) <= limit {
		return s, false
	}
	runes := []rune(s)
	if limit <= 1 {
		return "…", true
	}
	return string(runes[:limit-1]) + "…", true
}

func formatSays(in *Input) string {
	if in == nil || in.Tainted {
		return ""
	}
	raw := strings.TrimSpace(in.PreCallText)
	if raw == "" {
		return ""
	}
	candidate := lastSentence(raw)
	if candidate == "" {
		return ""
	}
	if _, matched := secret.MatchSensitive(candidate, nil); matched {
		return ""
	}
	if in.Redact != nil && in.Redact(candidate) != candidate {
		return ""
	}
	for _, s := range in.Secrets {
		if s != "" && strings.Contains(candidate, s) {
			return ""
		}
	}
	escaped := escape(candidate)
	if _, matched := secret.MatchSensitive(escaped, nil); matched {
		return ""
	}
	capped, _ := capRunes(escaped, MaxSaysRunes)
	return capped
}

func lastSentence(text string) string {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return ""
	}
	collapsed := strings.Join(fields, " ")
	lastBoundary := -1
	runes := []rune(collapsed)
	for i := range len(runes) - 1 {
		switch runes[i] {
		case '.', '!', '?':
			if unicode.IsSpace(runes[i+1]) {
				lastBoundary = i
			}
		}
	}
	if lastBoundary >= 0 && lastBoundary+1 < len(runes) {
		trimmed := strings.TrimSpace(string(runes[lastBoundary+1:]))
		if trimmed != "" {
			return trimmed
		}
	}
	return collapsed
}

func delegationWorkerName(d *turn.DelegationContext) string {
	if d == nil {
		return ""
	}
	return cmp.Or(strings.TrimSpace(d.SpecialistName), strings.TrimSpace(d.SpecialistAgentID))
}

func formatFrom(in *Input) string {
	if in == nil {
		return ""
	}
	var parts []string
	if worker := delegationWorkerName(in.Delegation); worker != "" {
		parts = append(parts, "worker "+escape(worker))
	} else if agent := strings.TrimSpace(in.AgentID); agent != "" && !strings.EqualFold(agent, "aura") {
		parts = append(parts, escape(agent))
	}
	if in.ExecutionTarget != nil {
		project := cmp.Or(
			strings.TrimSpace(in.ExecutionTarget.ProjectName),
			strings.TrimSpace(in.ExecutionTarget.ProjectSlug),
			strings.TrimSpace(in.ExecutionTarget.ProjectID),
		)
		if project != "" {
			parts = append(parts, "project "+escape(project))
		}
	}
	if in.PrincipalID != "" && in.PrincipalID != principal.OwnerID {
		parts = append(parts, "requested by "+escape(in.PrincipalID))
	}
	if sess := strings.TrimSpace(in.SessionID); sess != "" {
		if runID, ok := strings.CutPrefix(sess, "wf-"); ok && runID != "" {
			parts = append(parts, "workflow "+escape(runID))
		} else {
			parts = append(parts, "chat "+escape(sess))
		}
	}
	return strings.Join(parts, " · ")
}

func formatEvery(in *Input) string {
	if in == nil || !in.StandingAllowed || in.PrincipalClass != principal.ClassTrusted || in.Tainted || in.StandingTTL <= 0 {
		return ""
	}
	person := strings.TrimSpace(in.PrincipalID)
	if person == "" {
		person = "this person"
	}
	persona := strings.TrimSpace(in.AgentID)
	if persona == "" {
		persona = "Aura"
	}
	toolLabel := plainToolName(in.ToolName)
	duration := formatDurationText(in.StandingTTL)
	return fmt.Sprintf("Let %s use %s with %s without asking for %s",
		escape(person), escape(toolLabel), escape(persona), escape(duration))
}

func formatDurationText(ttl time.Duration) string {
	switch {
	case ttl == 24*time.Hour:
		return "1 day"
	case ttl > 0 && ttl%(24*time.Hour) == 0:
		return strconv.FormatInt(int64(ttl/(24*time.Hour)), 10) + " days"
	case ttl == time.Hour:
		return "1 hour"
	case ttl > 0 && ttl%time.Hour == 0:
		return strconv.FormatInt(int64(ttl/time.Hour), 10) + " hours"
	default:
		return ttl.String()
	}
}

func formatPluginCall(ctx *formatContext) (title, detail string) {
	pluginID := strings.TrimSpace(ctx.in.PluginID)
	actionRaw := ctx.in.ToolName
	if pluginID != "" {
		prefix := tools.PluginEntry(pluginID) + "_"
		actionRaw = strings.TrimPrefix(actionRaw, prefix)
	} else if trimmed, ok := strings.CutPrefix(actionRaw, tools.PluginToolPrefix); ok {
		if id, rest, split := strings.Cut(trimmed, "_"); split && id != "" {
			pluginID = id
			actionRaw = rest
		}
	}
	appName := prettyAppName(pluginID)
	actionName := prettyActionName(actionRaw)
	title = fmt.Sprintf("Use %s: %s?", escape(appName), escape(actionName))

	var lines []string
	if targetLabel, targetVal := extractTargetHostOrRecipient(ctx); targetVal != "" {
		lines = append(lines, targetLabel+": "+targetVal)
	}
	if all := ctx.allLines(); all != "" {
		lines = append(lines, all)
	}
	return title, strings.Join(lines, "\n")
}

func formatMCPCall(ctx *formatContext) (title, detail string) {
	server := strings.TrimSpace(ctx.in.Server)
	actionRaw := ctx.in.ToolName
	if server != "" {
		prefix := tools.MCPServerEntry(server) + "_"
		actionRaw = strings.TrimPrefix(actionRaw, prefix)
	} else if trimmed, ok := strings.CutPrefix(actionRaw, tools.MCPToolPrefix); ok {
		if id, rest, split := strings.Cut(trimmed, "_"); split && id != "" {
			server = id
			actionRaw = rest
		}
	}
	appName := prettyAppName(server)
	actionName := prettyActionName(actionRaw)
	title = fmt.Sprintf("Use %s: %s?", escape(appName), escape(actionName))

	var lines []string
	if targetLabel, targetVal := extractTargetHostOrRecipient(ctx); targetVal != "" {
		lines = append(lines, targetLabel+": "+targetVal)
	}
	if all := ctx.allLines(); all != "" {
		lines = append(lines, all)
	}
	return title, strings.Join(lines, "\n")
}

func formatFallbackCall(ctx *formatContext) (title, detail string) {
	title = "Use " + escape(plainToolName(ctx.in.ToolName)) + "?"
	return title, ctx.allLines()
}

func (c *formatContext) targetPeek(key string) (string, bool) {
	if !c.isObj {
		return "", false
	}
	raw, ok := c.args[key]
	if !ok {
		return "", false
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return c.applyRedact(s), true
	}
	var list []any
	if err := json.Unmarshal(raw, &list); err == nil && len(list) > 0 {
		parts := make([]string, 0, len(list))
		for _, item := range list {
			switch v := item.(type) {
			case string:
				if trimmed := strings.TrimSpace(c.applyRedact(v)); trimmed != "" {
					parts = append(parts, trimmed)
				}
			default:
				if b, mErr := json.Marshal(v); mErr == nil {
					if trimmed := strings.TrimSpace(c.applyRedact(string(b))); trimmed != "" {
						parts = append(parts, trimmed)
					}
				}
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, ", "), true
		}
	}
	return "", false
}

func extractTargetHostOrRecipient(ctx *formatContext) (label, value string) {
	for _, key := range []string{"to", "recipient", "recipients", "email", "callee_number_e164", "channel", "repository", "repo"} {
		if raw, ok := ctx.targetPeek(key); ok && strings.TrimSpace(raw) != "" {
			return "target", escape(strings.TrimSpace(raw))
		}
	}
	for _, key := range []string{"url", "expected_url", "endpoint", "checkout_url", "host", "domain", "server"} {
		if raw, ok := ctx.strPeek(key); ok && strings.TrimSpace(raw) != "" {
			return "host", escape(hostOfURL(strings.TrimSpace(raw)))
		}
	}
	return "", ""
}

func hostOfURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if parsed, err := url.Parse(trimmed); err == nil && parsed.Host != "" {
		return parsed.Host
	}
	if parsed, err := url.Parse("https://" + trimmed); err == nil && parsed.Host != "" && !strings.Contains(trimmed, " ") {
		return parsed.Host
	}
	return trimmed
}

func plainToolName(name string) string {
	trimmed := strings.TrimSpace(name)
	trimmed = strings.TrimPrefix(trimmed, tools.OperationToolPrefix)
	trimmed = strings.ReplaceAll(trimmed, "_", " ")
	trimmed = strings.ReplaceAll(trimmed, ".", " ")
	trimmed = strings.ReplaceAll(trimmed, "-", " ")
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return "tool"
	}
	return strings.Join(fields, " ")
}

var knownAppNames = map[string]string{
	"gmail":           "Gmail",
	"github":          "GitHub",
	"google_calendar": "Google Calendar",
	"google_drive":    "Google Drive",
	"google_sheets":   "Google Sheets",
	"google_contacts": "Google Contacts",
	"google_tasks":    "Google Tasks",
	"google_docs":     "Google Docs",
	"caldav":          "CalDAV",
	"carddav":         "CardDAV",
	"slack":           "Slack",
	"notion":          "Notion",
	"linear":          "Linear",
	"figma":           "Figma",
	"supabase":        "Supabase",
	"playwright":      "Playwright",
	"postgres":        "PostgreSQL",
	"postgresql":      "PostgreSQL",
	"brave":           "Brave Search",
	"context7":        "Context7",
}

func prettyAppName(id string) string {
	norm := strings.ToLower(strings.TrimSpace(id))
	if known, ok := knownAppNames[norm]; ok {
		return known
	}
	words := strings.Fields(strings.NewReplacer("_", " ", "-", " ", ".", " ").Replace(strings.TrimSpace(id)))
	if len(words) == 0 {
		return "App"
	}
	for i, w := range words {
		runes := []rune(w)
		if len(runes) > 0 {
			runes[0] = unicode.ToUpper(runes[0])
			words[i] = string(runes)
		}
	}
	return strings.Join(words, " ")
}

func prettyActionName(action string) string {
	words := strings.Fields(strings.NewReplacer("_", " ", "-", " ", ".", " ").Replace(strings.TrimSpace(action)))
	if len(words) == 0 {
		return "Run action"
	}
	first := []rune(strings.ToLower(words[0]))
	if len(first) > 0 {
		first[0] = unicode.ToUpper(first[0])
		words[0] = string(first)
	}
	for i := 1; i < len(words); i++ {
		words[i] = strings.ToLower(words[i])
	}
	return strings.Join(words, " ")
}
