package reviewer

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/principal"
)

const (
	UndoCallbackPrefix = "rvundo:"
	undoCallbackDomain = "aura-reviewer-undo-v1"
	undoCallbackTTL    = 72 * time.Hour
	undoMACLen         = 16
)

type DigestRuleGroup struct {
	RuleID       string           `json:"rule_id"`
	RuleName     string           `json:"rule_name"`
	Approved     int              `json:"approved"`
	Denied       int              `json:"denied"`
	UndoCallback string           `json:"undo_callback,omitempty"`
	Decisions    []DecisionRecord `json:"decisions"`
}

type RenderedDigest struct {
	GeneratedAt time.Time         `json:"generated_at"`
	Empty       bool              `json:"empty"`
	TotalCount  int               `json:"total_count"`
	DecisionIDs []string          `json:"decision_ids,omitempty"`
	Groups      []DigestRuleGroup `json:"groups,omitempty"`
	Suggestions []Suggestion      `json:"suggestions,omitempty"`
	Text        string            `json:"text"`
}

func SignUndoCallback(installKey []byte, ruleID string, now time.Time) (string, error) {
	if len(installKey) == 0 {
		return "", errf(ErrorCodeInvalidArgument, "reviewer: install key is required to sign undo callback")
	}
	if strings.TrimSpace(ruleID) == "" || strings.Contains(ruleID, ":") {
		return "", errf(ErrorCodeInvalidArgument, "reviewer: invalid rule_id for undo callback")
	}
	exp := now.UTC().Add(undoCallbackTTL).Unix()
	expStr := strconv.FormatInt(exp, 10)
	mac16 := computeUndoMAC16(installKey, ruleID, expStr)
	return UndoCallbackPrefix + ruleID + ":" + expStr + ":" + mac16, nil
}

func VerifyUndoCallback(installKey []byte, payload string, now time.Time) (string, error) {
	if len(installKey) == 0 {
		return "", errf(ErrorCodeTokenInvalid, "reviewer: install key unavailable")
	}
	rest, ok := strings.CutPrefix(strings.TrimSpace(payload), UndoCallbackPrefix)
	if !ok {
		return "", errf(ErrorCodeTokenInvalid, "reviewer: invalid undo callback prefix")
	}
	parts := strings.Split(rest, ":")
	if len(parts) != 3 {
		return "", errf(ErrorCodeTokenInvalid, "reviewer: malformed undo callback payload")
	}
	ruleID, expStr, gotMAC := parts[0], parts[1], parts[2]
	if ruleID == "" || expStr == "" || len(gotMAC) != undoMACLen {
		return "", errf(ErrorCodeTokenInvalid, "reviewer: invalid undo callback fields")
	}
	expUnix, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil {
		return "", errf(ErrorCodeTokenInvalid, "reviewer: invalid undo callback expiry")
	}
	expectedMAC := computeUndoMAC16(installKey, ruleID, expStr)
	if !hmac.Equal([]byte(gotMAC), []byte(expectedMAC)) {
		return "", errf(ErrorCodeTokenInvalid, "reviewer: undo callback signature verification failed")
	}
	if now.UTC().Unix() > expUnix {
		return "", errf(ErrorCodeTokenExpired, "reviewer: undo callback expired")
	}
	return ruleID, nil
}

func computeUndoMAC16(installKey []byte, ruleID, expStr string) string {
	mac := hmac.New(sha256.New, installKey)
	_, _ = mac.Write([]byte(undoCallbackDomain + "\x00" + ruleID + "\x00" + expStr))
	return hex.EncodeToString(mac.Sum(nil))[:undoMACLen]
}

func (m *Module) HandleUndoCallback(ctx context.Context, payload string, actorClass principal.Class, actorID string) (Rule, error) {
	if actorClass != principal.ClassOwner {
		return Rule{}, errf(ErrorCodeForbidden, "reviewer: only the owner may undo a reviewer rule")
	}
	ruleID, err := VerifyUndoCallback(m.installKey, payload, m.clock.Now().UTC())
	if err != nil {
		return Rule{}, err
	}
	return m.UndoRule(ctx, ruleID, "", "owner_inline_undo", actorID)
}

func (m *Module) BuildDigest(ctx context.Context) (RenderedDigest, error) {
	now := m.clock.Now().UTC()
	decisions, err := m.store.ListUndigestedDecisions(ctx)
	if err != nil {
		return RenderedDigest{}, err
	}
	suggestions, err := m.store.ListSuggestions(ctx, "pending")
	if err != nil {
		return RenderedDigest{}, err
	}
	if len(decisions) == 0 && len(suggestions) == 0 {
		return RenderedDigest{
			GeneratedAt: now,
			Empty:       true,
			Text:        "Action Reviewer digest: no new auto-approved or denied actions.",
		}, nil
	}

	rules, err := m.store.ListRules(ctx, "", nil)
	if err != nil {
		return RenderedDigest{}, err
	}
	ruleNames := make(map[string]string, len(rules))
	for i := range rules {
		ruleNames[rules[i].ID] = rules[i].Name
	}

	groupMap := map[string]*DigestRuleGroup{}
	var decisionIDs []string
	for i := range decisions {
		d := decisions[i]
		decisionIDs = append(decisionIDs, d.ID)
		key := d.RuleID
		if key == "" {
			key = "_unattributed"
		}
		grp, ok := groupMap[key]
		if !ok {
			name := ruleNames[d.RuleID]
			if name == "" {
				name = d.RuleID
			}
			var undoPayload string
			if d.RuleID != "" && len(m.installKey) > 0 {
				undoPayload, _ = SignUndoCallback(m.installKey, d.RuleID, now)
			}
			grp = &DigestRuleGroup{
				RuleID:       d.RuleID,
				RuleName:     name,
				UndoCallback: undoPayload,
			}
			groupMap[key] = grp
		}
		if d.Verdict == "approve" {
			grp.Approved++
		} else if d.Verdict == "deny" {
			grp.Denied++
		}
		grp.Decisions = append(grp.Decisions, d)
	}

	keys := make([]string, 0, len(groupMap))
	for k := range groupMap {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	groups := make([]DigestRuleGroup, 0, len(keys))
	var b strings.Builder
	b.WriteString("Action Reviewer Daily Digest\n")
	for _, k := range keys {
		grp := *groupMap[k]
		groups = append(groups, grp)
		fmt.Fprintf(&b, "- Rule %s (%s): %d approved, %d denied\n", grp.RuleName, grp.RuleID, grp.Approved, grp.Denied)
	}
	if len(suggestions) > 0 {
		fmt.Fprintf(&b, "\nPending rule suggestions (%d):\n", len(suggestions))
		for i := range suggestions {
			fmt.Fprintf(&b, "- [%s] %s (%d approvals)\n", suggestions[i].ID, suggestions[i].DraftName, suggestions[i].EvidenceCount)
		}
	}

	return RenderedDigest{
		GeneratedAt: now,
		Empty:       false,
		TotalCount:  len(decisions),
		DecisionIDs: decisionIDs,
		Groups:      groups,
		Suggestions: suggestions,
		Text:        strings.TrimSpace(b.String()),
	}, nil
}

func (m *Module) SendDigest(ctx context.Context) (RenderedDigest, error) {
	digest, err := m.BuildDigest(ctx)
	if err != nil {
		return RenderedDigest{}, err
	}
	if digest.Empty && !m.cfg.Digest.SendWhenEmpty {
		return digest, nil
	}
	if m.digestSender != nil {
		if err := m.digestSender.SendDigest(ctx, &digest); err != nil {
			return RenderedDigest{}, err
		}
	}
	now := m.clock.Now().UTC()
	if err := m.store.MarkDecisionsDigested(ctx, digest.DecisionIDs, now); err != nil {
		return RenderedDigest{}, err
	}
	if err := m.store.SetLastDigestAt(ctx, now); err != nil {
		return RenderedDigest{}, err
	}
	m.invalidateCache()
	return digest, nil
}
