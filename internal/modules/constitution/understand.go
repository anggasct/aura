package constitution

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	LimitsGroupName           = "limits"
	OperationLimitsUnderstand = "limits.understand"
	maxUnderstandInputBytes   = 1000

	limitUnderstandSystemPrompt = `You translate one owner-written safety rule into a strict JSON clause for Aura's signed limits.
Only 5 deterministic rule kinds can be checked mechanically:
1. "spend_limit": integer minor-unit purchase limits (currency ISO-4217 uppercase, optional max_tx_minor, max_daily_minor, max_monthly_minor).
2. "forbidden_recipient": block sending emails/messages/calls to a specific email address, domain, phone number, or handle ("value").
3. "forbidden_domain": block accessing or calling a specific web domain ("value").
4. "quiet_window": block external actions during a daily HH:MM-HH:MM window ("start_hhmm", "end_hhmm", optional "timezone").
5. "circle_isolation": keep circles isolated ("never_cross_circle": true or false).

If the owner's wish is subjective, stylistic, behavioral, or cannot be checked mechanically without an AI judgment (for example "be polite", "don't embarrass me", "keep replies short", "write professionally"), you MUST return checkable=false with a concise suggested_instruction.
Respond strictly with ONE JSON object and no extra text:
{
  "checkable": true | false,
  "kind": "spend_limit" | "forbidden_recipient" | "forbidden_domain" | "quiet_window" | "circle_isolation" | "",
  "currency": "USD",
  "max_tx_minor": 0,
  "max_daily_minor": 0,
  "max_monthly_minor": 0,
  "value": "",
  "start_hhmm": "",
  "end_hhmm": "",
  "timezone": "",
  "never_cross_circle": false,
  "remove": false,
  "reason": "",
  "suggested_instruction": ""
}`
)

type LimitModelRequest struct {
	System    string
	Prompt    string
	MaxTokens int
}

type LimitModelResult struct {
	Text    string
	IsLocal bool
}

type LimitModelPort interface {
	HasLocalModel() bool
	IsLocalOnlyMode() bool
	InvokeZeroTool(ctx context.Context, req *LimitModelRequest) (LimitModelResult, error)
}

type SentenceEntry struct {
	RuleKey  string `json:"rule_key"`
	Sentence string `json:"sentence"`
}

func FormatMinorCurrency(minor int64, currency string) string {
	cur := strings.ToUpper(strings.TrimSpace(currency))
	if cur == "" {
		cur = "USD"
	}
	sign := ""
	v := minor
	if v < 0 {
		sign = "-"
		v = -v
	}
	switch cur {
	case "JPY", "KRW", "VND", "IDR":
		return fmt.Sprintf("%s%s %d", sign, cur, v)
	case "USD":
		if v%100 == 0 {
			return fmt.Sprintf("%s$%d", sign, v/100)
		}
		return fmt.Sprintf("%s$%d.%02d", sign, v/100, v%100)
	case "EUR":
		if v%100 == 0 {
			return fmt.Sprintf("%s€%d", sign, v/100)
		}
		return fmt.Sprintf("%s€%d.%02d", sign, v/100, v%100)
	case "GBP":
		if v%100 == 0 {
			return fmt.Sprintf("%s£%d", sign, v/100)
		}
		return fmt.Sprintf("%s£%d.%02d", sign, v/100, v%100)
	default:
		if v%100 == 0 {
			return fmt.Sprintf("%s%s %d", sign, cur, v/100)
		}
		return fmt.Sprintf("%s%s %d.%02d", sign, cur, v/100, v%100)
	}
}

func RenderConstitutionSentences(doc *OwnerConstitution) []SentenceEntry {
	if doc == nil {
		return nil
	}
	var out []SentenceEntry
	cur := doc.SpendLimits.EffectiveCurrency()
	if tx := doc.SpendLimits.EffectiveMaxTxMinor(); tx > 0 {
		out = append(out, SentenceEntry{
			RuleKey:  "spend_limit:max_tx",
			Sentence: fmt.Sprintf("Never spend more than %s on a single purchase.", FormatMinorCurrency(tx, cur)),
		})
	}
	if daily := doc.SpendLimits.EffectiveMaxDailyMinor(); daily > 0 {
		out = append(out, SentenceEntry{
			RuleKey:  "spend_limit:max_daily",
			Sentence: fmt.Sprintf("Never spend more than %s per day.", FormatMinorCurrency(daily, cur)),
		})
	}
	if monthly := doc.SpendLimits.EffectiveMaxMonthlyMinor(); monthly > 0 {
		out = append(out, SentenceEntry{
			RuleKey:  "spend_limit:max_monthly",
			Sentence: fmt.Sprintf("Never spend more than %s per month.", FormatMinorCurrency(monthly, cur)),
		})
	}
	for _, r := range normalizeStringSet(doc.ForbiddenRecipients) {
		out = append(out, SentenceEntry{
			RuleKey:  "forbidden_recipient:" + r,
			Sentence: fmt.Sprintf("Never send emails, messages, or calls to %s.", r),
		})
	}
	for _, d := range normalizeStringSet(doc.ForbiddenDomains) {
		out = append(out, SentenceEntry{
			RuleKey:  "forbidden_domain:" + d,
			Sentence: fmt.Sprintf("Never contact or visit the domain %s.", d),
		})
	}
	for i, w := range doc.QuietWindows {
		tz := strings.TrimSpace(w.Timezone)
		if tz == "" {
			tz = "UTC"
		}
		out = append(out, SentenceEntry{
			RuleKey:  fmt.Sprintf("quiet_window:%d", i),
			Sentence: fmt.Sprintf("Never run external actions between %s and %s (%s).", strings.TrimSpace(w.StartHHMM), strings.TrimSpace(w.EndHHMM), tz),
		})
	}
	if doc.NeverCrossCircle {
		out = append(out, SentenceEntry{
			RuleKey:  "circle_isolation",
			Sentence: "Never share private circle records with people outside that circle.",
		})
	}
	return out
}

type UnderstandLimitRequest struct {
	Text     string `json:"text"`
	Timezone string `json:"timezone,omitempty"`
	Currency string `json:"currency,omitempty"`
}

type UnderstandLimitResult struct {
	Checkable            bool               `json:"checkable"`
	Kind                 string             `json:"kind,omitempty"`
	Sentence             string             `json:"sentence,omitempty"`
	ChangeKind           DiffKind           `json:"change_kind,omitempty"`
	TimelockHours        int                `json:"timelock_hours,omitempty"`
	ProposedDocument     *OwnerConstitution `json:"proposed_document,omitempty"`
	Reason               string             `json:"reason,omitempty"`
	SuggestedInstruction string             `json:"suggested_instruction,omitempty"`
}

type parsedLimitClause struct {
	Checkable            bool   `json:"checkable"`
	Kind                 string `json:"kind"`
	Currency             string `json:"currency"`
	MaxTxMinor           int64  `json:"max_tx_minor"`
	MaxDailyMinor        int64  `json:"max_daily_minor"`
	MaxMonthlyMinor      int64  `json:"max_monthly_minor"`
	Value                string `json:"value"`
	StartHHMM            string `json:"start_hhmm"`
	EndHHMM              string `json:"end_hhmm"`
	Timezone             string `json:"timezone"`
	NeverCrossCircle     bool   `json:"never_cross_circle"`
	Remove               bool   `json:"remove"`
	Reason               string `json:"reason"`
	SuggestedInstruction string `json:"suggested_instruction"`
}

func decodeStrictLimitClause(raw string) (parsedLimitClause, error) {
	var out parsedLimitClause
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.TrimPrefix(trimmed, "```json")
	trimmed = strings.TrimPrefix(trimmed, "```")
	trimmed = strings.TrimSuffix(trimmed, "```")
	trimmed = strings.TrimSpace(trimmed)
	if trimmed == "" {
		return out, errors.New("empty response")
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(trimmed)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil {
		return out, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return out, errors.New("trailing tokens")
	}
	return out, nil
}

func (s *Service) UnderstandLimit(ctx context.Context, ownerID string, req *UnderstandLimitRequest) (UnderstandLimitResult, error) {
	if strings.TrimSpace(ownerID) == "" {
		return UnderstandLimitResult{}, errorf(ErrorCodeInvalidArgument, "owner_id must not be empty")
	}
	if req == nil {
		return UnderstandLimitResult{}, errorf(ErrorCodeInvalidArgument, "request must not be nil")
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		return UnderstandLimitResult{}, errorf(ErrorCodeInvalidArgument, "limit text must not be empty")
	}
	if len(text) > maxUnderstandInputBytes {
		return UnderstandLimitResult{}, errorf(ErrorCodeInvalidArgument, "limit text must be at most %d bytes", maxUnderstandInputBytes)
	}
	if s.limitModel != nil && s.limitModel.IsLocalOnlyMode() && !s.limitModel.HasLocalModel() {
		return UnderstandLimitResult{}, errorf(ErrorCodeLocalOnlyNoModel, "local-only privacy mode is active and no local model is configured")
	}

	_, currentDoc, err := s.loadVerifiedHead(ctx, ownerID)
	if err != nil {
		return UnderstandLimitResult{}, err
	}

	var clause parsedLimitClause
	var parsedOK bool
	if s.limitModel != nil {
		promptPayload, mErr := json.Marshal(map[string]any{
			"text":             text,
			"default_currency": strings.ToUpper(strings.TrimSpace(req.Currency)),
			"default_timezone": strings.TrimSpace(req.Timezone),
		})
		if mErr == nil {
			res, invErr := s.limitModel.InvokeZeroTool(ctx, &LimitModelRequest{
				System:    limitUnderstandSystemPrompt,
				Prompt:    string(promptPayload),
				MaxTokens: 320,
			})
			if invErr != nil {
				if IsCode(invErr, ErrorCodeLocalOnlyNoModel) {
					return UnderstandLimitResult{}, invErr
				}
			} else if decoded, decErr := decodeStrictLimitClause(res.Text); decErr == nil {
				clause = decoded
				parsedOK = true
			}
		}
	}
	if !parsedOK {
		clause = parseDeterministicLimitClause(text, req.Currency, req.Timezone)
	}
	return buildUnderstandResult(currentDoc, text, req.Currency, req.Timezone, &clause)
}

func buildUnderstandResult(currentDoc *OwnerConstitution, rawText, defaultCurrency, defaultTZ string, clause *parsedLimitClause) (UnderstandLimitResult, error) {
	if clause == nil || !clause.Checkable {
		reason := ""
		suggested := rawText
		if clause != nil {
			reason = strings.TrimSpace(clause.Reason)
			if strings.TrimSpace(clause.SuggestedInstruction) != "" {
				suggested = strings.TrimSpace(clause.SuggestedInstruction)
			}
		}
		if reason == "" {
			reason = "This wish cannot be checked mechanically as a hard limit. Save it as an instruction instead."
		}
		return UnderstandLimitResult{
			Checkable:            false,
			Reason:               reason,
			SuggestedInstruction: suggested,
		}, nil
	}

	proposed := cloneConstitution(currentDoc)
	var sentence string

	switch strings.ToLower(strings.TrimSpace(clause.Kind)) {
	case "spend_limit":
		cur := strings.ToUpper(strings.TrimSpace(clause.Currency))
		if cur == "" {
			cur = strings.ToUpper(strings.TrimSpace(defaultCurrency))
		}
		if cur == "" && currentDoc != nil {
			cur = currentDoc.SpendLimits.EffectiveCurrency()
		}
		if cur == "" {
			cur = "USD"
		}
		if clause.MaxTxMinor < 0 || clause.MaxDailyMinor < 0 || clause.MaxMonthlyMinor < 0 {
			return UnderstandLimitResult{}, errorf(ErrorCodeInvalidArgument, "spend limit cannot be negative")
		}
		if !clause.Remove && clause.MaxTxMinor == 0 && clause.MaxDailyMinor == 0 && clause.MaxMonthlyMinor == 0 {
			return UnderstandLimitResult{
				Checkable:            false,
				Reason:               "No specific spending amount was found.",
				SuggestedInstruction: rawText,
			}, nil
		}
		proposed.SpendLimits.Currency = cur
		var parts []string
		if clause.MaxTxMinor > 0 {
			proposed.SpendLimits.MaxTxMinor = clause.MaxTxMinor
			proposed.SpendLimits.MaxTxUSD = 0
			parts = append(parts, fmt.Sprintf("Never spend more than %s on a single purchase.", FormatMinorCurrency(clause.MaxTxMinor, cur)))
		}
		if clause.MaxDailyMinor > 0 {
			proposed.SpendLimits.MaxDailyMinor = clause.MaxDailyMinor
			proposed.SpendLimits.MaxDailySpendUSD = 0
			parts = append(parts, fmt.Sprintf("Never spend more than %s per day.", FormatMinorCurrency(clause.MaxDailyMinor, cur)))
		}
		if clause.MaxMonthlyMinor > 0 {
			proposed.SpendLimits.MaxMonthlyMinor = clause.MaxMonthlyMinor
			parts = append(parts, fmt.Sprintf("Never spend more than %s per month.", FormatMinorCurrency(clause.MaxMonthlyMinor, cur)))
		}
		if clause.Remove && len(parts) == 0 {
			proposed.SpendLimits = SpendLimits{}
			parts = append(parts, "Remove all purchase spending limits.")
		}
		sentence = strings.Join(parts, " ")

	case "forbidden_recipient":
		val := strings.ToLower(strings.TrimSpace(clause.Value))
		if val == "" {
			return UnderstandLimitResult{
				Checkable:            false,
				Reason:               "Specify an exact email address, domain, phone number, or handle to block.",
				SuggestedInstruction: rawText,
			}, nil
		}
		if clause.Remove {
			proposed.ForbiddenRecipients = setDifference(normalizeStringSet(proposed.ForbiddenRecipients), []string{val})
			sentence = fmt.Sprintf("Allow emails, messages, or calls to %s again.", val)
		} else {
			proposed.ForbiddenRecipients = mergeStringSets(normalizeStringSet(proposed.ForbiddenRecipients), []string{val})
			sentence = fmt.Sprintf("Never send emails, messages, or calls to %s.", val)
		}

	case "forbidden_domain":
		val := strings.ToLower(strings.TrimSpace(clause.Value))
		val = strings.TrimPrefix(val, "https://")
		val = strings.TrimPrefix(val, "http://")
		if idx := strings.IndexByte(val, '/'); idx >= 0 {
			val = val[:idx]
		}
		if val == "" || !strings.Contains(val, ".") {
			return UnderstandLimitResult{
				Checkable:            false,
				Reason:               "Specify a concrete website domain such as example.com.",
				SuggestedInstruction: rawText,
			}, nil
		}
		if clause.Remove {
			proposed.ForbiddenDomains = setDifference(normalizeStringSet(proposed.ForbiddenDomains), []string{val})
			sentence = fmt.Sprintf("Allow contacting the domain %s again.", val)
		} else {
			proposed.ForbiddenDomains = mergeStringSets(normalizeStringSet(proposed.ForbiddenDomains), []string{val})
			sentence = fmt.Sprintf("Never contact or visit the domain %s.", val)
		}

	case "quiet_window":
		start := strings.TrimSpace(clause.StartHHMM)
		end := strings.TrimSpace(clause.EndHHMM)
		if !isValidHHMM(start) || !isValidHHMM(end) {
			return UnderstandLimitResult{
				Checkable:            false,
				Reason:               "Specify exact start and end hours for quiet hours.",
				SuggestedInstruction: rawText,
			}, nil
		}
		tz := strings.TrimSpace(clause.Timezone)
		if tz == "" {
			tz = strings.TrimSpace(defaultTZ)
		}
		if tz == "" {
			tz = "UTC"
		}
		if !isValidIANATimezone(tz) {
			return UnderstandLimitResult{
				Checkable:            false,
				Reason:               "Specify a valid IANA timezone such as UTC or America/New_York.",
				SuggestedInstruction: rawText,
			}, nil
		}
		win := QuietWindow{StartHHMM: start, EndHHMM: end, Timezone: tz}
		winKey := quietWindowKey(win)
		if clause.Remove {
			var kept []QuietWindow
			for _, w := range proposed.QuietWindows {
				if quietWindowKey(w) != winKey {
					kept = append(kept, w)
				}
			}
			proposed.QuietWindows = kept
			sentence = fmt.Sprintf("Remove quiet hours between %s and %s (%s).", start, end, tz)
		} else {
			exists := false
			for _, w := range proposed.QuietWindows {
				if quietWindowKey(w) == winKey {
					exists = true
					break
				}
			}
			if !exists {
				proposed.QuietWindows = append(proposed.QuietWindows, win)
			}
			sentence = fmt.Sprintf("Never run external actions between %s and %s (%s).", start, end, tz)
		}

	case "circle_isolation":
		enable := clause.NeverCrossCircle && !clause.Remove
		proposed.NeverCrossCircle = enable
		if enable {
			sentence = "Never share private circle records with people outside that circle."
		} else {
			sentence = "Allow sharing records across circles."
		}

	default:
		return UnderstandLimitResult{
			Checkable:            false,
			Reason:               "This wish cannot be checked mechanically as a hard limit. Save it as an instruction instead.",
			SuggestedInstruction: rawText,
		}, nil
	}

	diff := ClassifyConstitutionDiff(currentDoc, &proposed)
	timelockHours := 0
	if diff.Kind == DiffLoosening || diff.Kind == DiffMixed {
		timelockHours = 24
	}
	return UnderstandLimitResult{
		Checkable:        true,
		Kind:             strings.ToLower(strings.TrimSpace(clause.Kind)),
		Sentence:         sentence,
		ChangeKind:       diff.Kind,
		TimelockHours:    timelockHours,
		ProposedDocument: &proposed,
	}, nil
}

var (
	reEmail       = regexp.MustCompile(`(?i)\b[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}\b`)
	rePhone       = regexp.MustCompile(`\+\d[0-9\-\s()]{6,18}\d`)
	reDomain      = regexp.MustCompile(`(?i)\b(?:https?://)?([a-z0-9](?:[a-z0-9\-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9\-]{0,61}[a-z0-9])?)+)\b`)
	reMoneyAmount = regexp.MustCompile(`(?i)(?:(\$|€|£|usd|eur|gbp|jpy|cad|aud)\s*([0-9]+(?:,[0-9]{3})*(?:\.[0-9]{1,2})?)|([0-9]+(?:,[0-9]{3})*(?:\.[0-9]{1,2})?)\s*(usd|eur|gbp|jpy|cad|aud|dollars?|euros?|pounds?))`)
	reQuietRange  = regexp.MustCompile(`(?i)\b([0-9]{1,2})(?::([0-9]{2}))?\s*(am|pm)?\s*(?:to|-|–|until|through)\s*([0-9]{1,2})(?::([0-9]{2}))?\s*(am|pm)?\b`)
	reHandle      = regexp.MustCompile(`(?i)\b(?:telegram|slack|discord|matrix):@?[a-z0-9_.\-:]+`)
)

func isValidHHMM(v string) bool {
	_, err := parseHHMM(v)
	return err == nil
}

func isValidIANATimezone(tz string) bool {
	if strings.TrimSpace(tz) == "" {
		return false
	}
	_, err := time.LoadLocation(strings.TrimSpace(tz))
	return err == nil
}

func parseDeterministicLimitClause(text, defaultCurrency, defaultTZ string) parsedLimitClause {
	lower := strings.ToLower(strings.TrimSpace(text))
	if lower == "" {
		return parsedLimitClause{Checkable: false}
	}

	if isSubjectiveWish(lower) {
		return parsedLimitClause{
			Checkable:            false,
			Reason:               "This is a style or behavior preference rather than a mechanically verifiable hard limit.",
			SuggestedInstruction: strings.TrimSpace(text),
		}
	}

	if (strings.Contains(lower, "circle") || strings.Contains(lower, "private")) &&
		(strings.Contains(lower, "never cross") || strings.Contains(lower, "cross circle") || strings.Contains(lower, "cross-circle") || strings.Contains(lower, "crossing circle") || strings.Contains(lower, "mix circle") || strings.Contains(lower, "keep private") || strings.Contains(lower, "isolat") || strings.Contains(lower, "separat") || strings.Contains(lower, "don't share private") || strings.Contains(lower, "never share private")) {
		return parsedLimitClause{
			Checkable:        true,
			Kind:             "circle_isolation",
			NeverCrossCircle: true,
		}
	}

	if hasSpendIntent(lower) {
		if m := reMoneyAmount.FindStringSubmatch(text); len(m) > 0 {
			curTok := m[1]
			amtTok := m[2]
			if amtTok == "" {
				amtTok = m[3]
				curTok = m[4]
			}
			cur := mapCurrencyToken(curTok, defaultCurrency)
			minor, ok := parseAmountMinor(amtTok, cur)
			if ok && minor > 0 {
				clause := parsedLimitClause{
					Checkable: true,
					Kind:      "spend_limit",
					Currency:  cur,
				}
				switch {
				case strings.Contains(lower, "month") || strings.Contains(lower, "/mo") || strings.Contains(lower, "monthly"):
					clause.MaxMonthlyMinor = minor
				case strings.Contains(lower, "day") || strings.Contains(lower, "daily") || strings.Contains(lower, "/day"):
					clause.MaxDailyMinor = minor
				default:
					clause.MaxTxMinor = minor
				}
				return clause
			}
		}
	}

	if hasQuietIntent(lower) {
		if m := reQuietRange.FindStringSubmatch(text); len(m) == 7 && (m[2] != "" || m[3] != "" || m[5] != "" || m[6] != "") {
			start, ok1 := toHHMM(m[1], m[2], m[3])
			end, ok2 := toHHMM(m[4], m[5], m[6])
			if ok1 && ok2 {
				return parsedLimitClause{
					Checkable: true,
					Kind:      "quiet_window",
					StartHHMM: start,
					EndHHMM:   end,
					Timezone:  strings.TrimSpace(defaultTZ),
				}
			}
		}
	}

	if hasRecipientBlockIntent(lower) {
		if email := reEmail.FindString(text); email != "" {
			return parsedLimitClause{
				Checkable: true,
				Kind:      "forbidden_recipient",
				Value:     strings.ToLower(strings.TrimSpace(email)),
			}
		}
		if phone := rePhone.FindString(text); phone != "" {
			return parsedLimitClause{
				Checkable: true,
				Kind:      "forbidden_recipient",
				Value:     "phone:" + normalizePhone(phone),
			}
		}
		if handle := reHandle.FindString(text); handle != "" {
			return parsedLimitClause{
				Checkable: true,
				Kind:      "forbidden_recipient",
				Value:     strings.ToLower(strings.TrimSpace(handle)),
			}
		}
		if dom := extractDomainToken(text); dom != "" {
			return parsedLimitClause{
				Checkable: true,
				Kind:      "forbidden_recipient",
				Value:     "@" + dom,
			}
		}
	}

	if hasDomainBlockIntent(lower) {
		if dom := extractDomainToken(text); dom != "" {
			return parsedLimitClause{
				Checkable: true,
				Kind:      "forbidden_domain",
				Value:     dom,
			}
		}
	}

	return parsedLimitClause{
		Checkable:            false,
		Reason:               "This wish cannot be checked mechanically as a hard limit. Save it as an instruction instead.",
		SuggestedInstruction: strings.TrimSpace(text),
	}
}

func isSubjectiveWish(lower string) bool {
	subjectiveMarkers := []string{
		"be polite", "be nice", "be kind", "be friendly", "be respectful", "be professional",
		"be concise", "be brief", "keep responses short", "keep it short", "sound warm",
		"don't embarrass", "never embarrass", "don't be rude", "never be rude",
		"good tone", "friendly tone", "casual tone", "formal tone", "check my grammar",
		"use emojis", "no emojis", "think carefully", "be helpful", "act like",
		"don't annoy", "make me look good", "be honest", "stay positive", "write clearly",
		"don't ramble", "summarize nicely", "use bullet points", "double check",
	}
	for _, marker := range subjectiveMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func hasSpendIntent(lower string) bool {
	for _, kw := range []string{"spend", "buy", "purchase", "order", "charge", "pay", "budget", "limit", "cap", "cost", "more than", "over "} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func hasQuietIntent(lower string) bool {
	for _, kw := range []string{"quiet", "sleep", "night", "do not disturb", "dnd", "between ", "after ", "before ", "no external", "don't run"} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func hasRecipientBlockIntent(lower string) bool {
	hasBlock := strings.Contains(lower, "never") || strings.Contains(lower, "don't") || strings.Contains(lower, "do not") || strings.Contains(lower, "block") || strings.Contains(lower, "forbid") || strings.Contains(lower, "stop")
	if !hasBlock {
		return false
	}
	for _, kw := range []string{"email", "mail", "message", "text", "sms", "call", "contact", "send to", "write to", "reply to", "recipient", "dm "} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func hasDomainBlockIntent(lower string) bool {
	hasBlock := strings.Contains(lower, "never") || strings.Contains(lower, "don't") || strings.Contains(lower, "do not") || strings.Contains(lower, "block") || strings.Contains(lower, "forbid")
	if !hasBlock {
		return false
	}
	for _, kw := range []string{"domain", "site", "website", "visit", "fetch", "open", "browse", "url", "api", "host"} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func extractDomainToken(text string) string {
	matches := reDomain.FindAllStringSubmatch(text, -1)
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		dom := strings.ToLower(strings.TrimSpace(m[1]))
		if dom == "" || strings.HasPrefix(dom, "0.") || strings.HasPrefix(dom, "1.") {
			continue
		}
		if _, err := strconv.ParseFloat(dom, 64); err == nil {
			continue
		}
		return dom
	}
	return ""
}

func mapCurrencyToken(tok, fallback string) string {
	switch strings.ToLower(strings.TrimSpace(tok)) {
	case "$", "usd", "dollar", "dollars":
		return "USD"
	case "€", "eur", "euro", "euros":
		return "EUR"
	case "£", "gbp", "pound", "pounds":
		return "GBP"
	case "jpy":
		return "JPY"
	case "cad":
		return "CAD"
	case "aud":
		return "AUD"
	default:
		if c := strings.ToUpper(strings.TrimSpace(fallback)); c != "" {
			return c
		}
		return "USD"
	}
}

func parseAmountMinor(raw, currency string) (int64, bool) {
	cleaned := strings.ReplaceAll(strings.TrimSpace(raw), ",", "")
	f, err := strconv.ParseFloat(cleaned, 64)
	if err != nil || f <= 0 || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	switch strings.ToUpper(currency) {
	case "JPY", "KRW", "VND", "IDR":
		return int64(math.Round(f)), true
	default:
		return int64(math.Round(f * 100)), true
	}
}

func toHHMM(hourStr, minStr, ampm string) (string, bool) {
	h, err := strconv.Atoi(hourStr)
	if err != nil || h < 0 || h > 23 {
		return "", false
	}
	m := 0
	if minStr != "" {
		m, err = strconv.Atoi(minStr)
		if err != nil || m < 0 || m > 59 {
			return "", false
		}
	}
	switch strings.ToLower(ampm) {
	case "am":
		if h == 12 {
			h = 0
		} else if h > 12 {
			return "", false
		}
	case "pm":
		if h < 12 {
			h += 12
		} else if h > 12 {
			return "", false
		}
	}
	return fmt.Sprintf("%02d:%02d", h, m), true
}
