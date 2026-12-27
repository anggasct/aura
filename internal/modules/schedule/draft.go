package schedule

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"
)

type DraftCompleter interface {
	CompleteDraft(ctx context.Context, systemPrompt, userText string) (string, error)
}

type DraftResult struct {
	Kind     string   `json:"kind"`
	Title    string   `json:"title"`
	Prompt   string   `json:"prompt"`
	Mode     string   `json:"mode"`
	Starts   []When   `json:"starts"`
	Steps    []string `json:"steps,omitempty"`
	Tell     string   `json:"tell"`
	Access   string   `json:"access"`
	Fallback bool     `json:"fallback,omitempty"`
	Reason   string   `json:"reason,omitempty"`
}

const draftSystemPrompt = `Convert one plain-language request into a strict JSON object with no markdown fences and no extra text.
Follow this 4-step decision hierarchy and stop at the first yes:
1. Told or done once at a specific time -> kind: "automation", starts: [{"kind":"once", ...}] (mode: "remind" for simple reminder, "run" when Aura must check/do something).
2. Repeats without an end ("every", "each time", "whenever", "setiap") -> kind: "automation", starts: [{"kind":"daily"|"weekly"|"monthly"|"interval", ...}].
3. Can be finished now without waiting for an outside event (including ALL code, software, repository, website, or project work even if it takes hours) -> NEVER classify as "goal".
4. Must wait for an outside event and has a clear finish point (e.g. waiting for a price drop or reply) -> kind: "goal".
Waiting is the mark of a goal, not size. Code or project work is NEVER a goal.
Return JSON matching:
{"kind":"automation"|"goal","title":"short title","prompt":"what Aura does","mode":"run"|"remind","starts":[<When>],"steps":[],"tell":"matters"|"always","access":"look"|"ask","reason":"one short sentence"}`

var codeProjectKeywords = []string{
	"build a website",
	"write code",
	"fix the bug",
	"fix bug",
	"refactor",
	"implement ",
	"pull request",
	"unit test",
	"deploy ",
	"buat website",
	"buatkan website",
	"bikin website",
	"tulis kode",
	"perbaiki bug",
	"coding",
	"codebase",
	"repository",
	"compile",
	"dockerfile",
	"migrate database",
}

func isCodeOrProjectWork(text string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	for _, kw := range codeProjectKeywords {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func fallbackDraft(userText string) DraftResult {
	clean := strings.TrimSpace(userText)
	title := clean
	if utf8.RuneCountInString(title) > 60 {
		runes := []rune(title)
		title = strings.TrimSpace(string(runes[:57])) + "..."
	}
	if title == "" {
		title = "New automation"
	}
	return DraftResult{
		Kind:     "automation",
		Title:    title,
		Prompt:   clean,
		Mode:     JobModeRun,
		Starts:   []When{{Kind: WhenDaily, Times: []string{"09:00"}}},
		Tell:     TellMatters,
		Access:   AccessLook,
		Fallback: true,
	}
}

func extractJSONObject(raw string) string {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.TrimPrefix(trimmed, "```json")
	trimmed = strings.TrimPrefix(trimmed, "```")
	trimmed = strings.TrimSuffix(trimmed, "```")
	trimmed = strings.TrimSpace(trimmed)
	start := strings.IndexByte(trimmed, '{')
	end := strings.LastIndexByte(trimmed, '}')
	if start < 0 || end <= start {
		return ""
	}
	return trimmed[start : end+1]
}

func ParseAndValidateDraft(rawJSON, userText string, loc *time.Location, now time.Time, dayReminderTime string) DraftResult {
	obj := extractJSONObject(rawJSON)
	if obj == "" {
		return fallbackDraft(userText)
	}
	var parsed DraftResult
	if err := json.Unmarshal([]byte(obj), &parsed); err != nil {
		return fallbackDraft(userText)
	}
	parsed.Kind = strings.ToLower(strings.TrimSpace(parsed.Kind))
	if parsed.Kind != "automation" && parsed.Kind != "goal" {
		return fallbackDraft(userText)
	}
	if parsed.Kind == "goal" && isCodeOrProjectWork(userText) {
		return fallbackDraft(userText)
	}
	parsed.Title = strings.TrimSpace(parsed.Title)
	if parsed.Title == "" {
		parsed.Title = fallbackDraft(userText).Title
	}
	if utf8.RuneCountInString(parsed.Title) > maxNameRunes {
		parsed.Title = string([]rune(parsed.Title)[:maxNameRunes])
	}
	parsed.Prompt = strings.TrimSpace(parsed.Prompt)
	if parsed.Prompt == "" {
		parsed.Prompt = strings.TrimSpace(userText)
	}
	parsed.Mode = strings.ToLower(strings.TrimSpace(parsed.Mode))
	if !validMode(parsed.Mode) {
		parsed.Mode = JobModeRun
	}
	parsed.Access = strings.ToLower(strings.TrimSpace(parsed.Access))
	if !validAccess(parsed.Access) {
		parsed.Access = AccessLook
	}
	parsed.Tell = strings.ToLower(strings.TrimSpace(parsed.Tell))
	if !validTell(parsed.Tell) {
		switch {
		case parsed.Mode == JobModeRemind:
			parsed.Tell = TellAlways
		case parsed.Access == AccessLook:
			parsed.Tell = TellMatters
		default:
			parsed.Tell = TellAlways
		}
	}
	if parsed.Kind == "automation" {
		if len(parsed.Starts) == 0 {
			return fallbackDraft(userText)
		}
		resolvedStarts := make([]When, 0, len(parsed.Starts))
		for i := range parsed.Starts {
			resolved, _, err := ResolveWhen(&parsed.Starts[i], loc, now, dayReminderTime)
			if err != nil {
				return fallbackDraft(userText)
			}
			resolvedStarts = append(resolvedStarts, resolved)
		}
		parsed.Starts = resolvedStarts
	}
	parsed.Fallback = false
	return parsed
}

func (o *Operations) draftFromSentence(ctx context.Context, text string) DraftResult {
	clean := strings.TrimSpace(text)
	if clean == "" {
		return fallbackDraft(clean)
	}
	if o.draft == nil {
		return fallbackDraft(clean)
	}
	_, loc, err := ResolveJobLocation(&Job{}, o.ownerTimezone(), o.config.DefaultTimezone)
	if err != nil {
		loc = time.UTC
	}
	raw, err := o.draft.CompleteDraft(ctx, draftSystemPrompt, clean)
	if err != nil {
		return fallbackDraft(clean)
	}
	return ParseAndValidateDraft(raw, clean, loc, o.now().UTC(), o.config.EffectiveDayReminderTime())
}
