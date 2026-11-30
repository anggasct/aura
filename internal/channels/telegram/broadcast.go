package telegram

import (
	"slices"
	"strconv"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
)

type BroadcastTarget struct {
	AccountName string
	ChatID      int64
}

func ResolveBroadcastTarget(cfg *Config, owner *principal.Owner, instance string) (BroadcastTarget, error) {
	if cfg == nil || !cfg.Enabled || len(cfg.Accounts) == 0 {
		return BroadcastTarget{}, fault.New(ErrorCodeInvalidArgument, "requires channels.telegram.enabled with at least one account")
	}
	if instance == "" {
		return BroadcastTarget{}, fault.New(ErrorCodeInvalidArgument, "telegram broadcast route requires a numeric chat id or configured account name")
	}
	if principal.IsTelegramUserID(instance) || principal.IsTelegramGroupChatID(instance) {
		return resolveNumericBroadcastTarget(cfg, instance)
	}
	return resolveNamedBroadcastTarget(cfg, owner, instance)
}

func resolveNumericBroadcastTarget(cfg *Config, instance string) (BroadcastTarget, error) {
	chatID, err := strconv.ParseInt(instance, 10, 64)
	if err != nil || chatID == 0 {
		return BroadcastTarget{}, fault.New(ErrorCodeInvalidArgument, "telegram broadcast route requires a numeric chat id or configured account name")
	}
	if len(cfg.Accounts) == 1 {
		return BroadcastTarget{AccountName: cfg.Accounts[0].Name, ChatID: chatID}, nil
	}
	var matches []string
	for i := range cfg.Accounts {
		acct := &cfg.Accounts[i]
		if chatID > 0 {
			if slices.Contains(acct.AllowedUserIDs, instance) {
				matches = append(matches, acct.Name)
			}
			continue
		}
		if slices.Contains(acct.AllowedChatIDs, instance) {
			matches = append(matches, acct.Name)
		}
	}
	switch len(matches) {
	case 1:
		return BroadcastTarget{AccountName: matches[0], ChatID: chatID}, nil
	case 0:
		return BroadcastTarget{}, fault.New(ErrorCodeInvalidArgument, "telegram chat id is not allowlisted on any configured account")
	default:
		return BroadcastTarget{}, fault.New(ErrorCodeInvalidArgument, "telegram chat id matches multiple configured accounts")
	}
}

func resolveNamedBroadcastTarget(cfg *Config, owner *principal.Owner, instance string) (BroadcastTarget, error) {
	var acct *Account
	for i := range cfg.Accounts {
		if cfg.Accounts[i].Name == instance {
			acct = &cfg.Accounts[i]
			break
		}
	}
	if acct == nil {
		return BroadcastTarget{}, fault.New(ErrorCodeInvalidArgument, "telegram broadcast route must name a numeric chat id or a configured channels.telegram.accounts name")
	}
	if !acct.AcceptPrivateChats {
		return BroadcastTarget{}, fault.New(ErrorCodeInvalidArgument, "telegram account has accept_private_chats disabled; specify an explicit numeric chat id")
	}
	if len(acct.AllowedUserIDs) > 1 {
		return BroadcastTarget{}, fault.New(ErrorCodeInvalidArgument, "telegram account allows multiple users; specify an explicit numeric chat id")
	}
	if len(acct.AllowedUserIDs) == 1 {
		rawID := acct.AllowedUserIDs[0]
		if !principal.IsTelegramUserID(rawID) {
			return BroadcastTarget{}, fault.New(ErrorCodeInvalidArgument, "telegram account allowed_user_ids entry is not a valid user id")
		}
		chatID, err := strconv.ParseInt(rawID, 10, 64)
		if err != nil || chatID <= 0 {
			return BroadcastTarget{}, fault.New(ErrorCodeInvalidArgument, "telegram account allowed_user_ids entry is not a valid user id")
		}
		return BroadcastTarget{AccountName: acct.Name, ChatID: chatID}, nil
	}
	ownerIDs := telegramOwnerUserIDs(owner)
	if len(ownerIDs) != 1 {
		return BroadcastTarget{}, fault.New(ErrorCodeInvalidArgument, "telegram account has no single owner user id; configure allowed_user_ids, owner.identities, or an explicit numeric chat id")
	}
	chatID, err := strconv.ParseInt(ownerIDs[0], 10, 64)
	if err != nil || chatID <= 0 {
		return BroadcastTarget{}, fault.New(ErrorCodeInvalidArgument, "telegram account has no single owner user id; configure allowed_user_ids, owner.identities, or an explicit numeric chat id")
	}
	return BroadcastTarget{AccountName: acct.Name, ChatID: chatID}, nil
}

func telegramOwnerUserIDs(owner *principal.Owner) []string {
	if owner == nil {
		return nil
	}
	const prefix = principal.ChannelTelegram + ":"
	var ids []string
	for _, identity := range owner.Identities {
		raw, ok := strings.CutPrefix(identity, prefix)
		if !ok || !principal.IsTelegramUserID(raw) {
			continue
		}
		if !slices.Contains(ids, raw) {
			ids = append(ids, raw)
		}
	}
	return ids
}
