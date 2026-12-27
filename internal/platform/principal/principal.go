package principal

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/fault"
)

type Class string

const (
	ClassOwner   Class = "owner"
	ClassTrusted Class = "trusted"
	ClassPublic  Class = "public"
)

const OwnerID = "local-owner"

const (
	MinApprovalTimeout = time.Minute
	MaxApprovalTimeout = 24 * time.Hour
)

const HTTPKeyIDLength = 12

const (
	ChannelDiscord         = "discord"
	ChannelTelegram        = "telegram"
	ChannelHTTP            = "http"
	ChannelEmail           = "email"
	ChannelMatrix          = "matrix"
	ChannelBotOwnerPreview = "bot-owner-preview"
)

const MaxEmailAddressBytes = 254

type ErrorCode string

const ErrorCodeIdentityInvalid ErrorCode = "owner_identity_invalid"

// ParseClass fails closed: anything that is not a known class, including the
// empty value carried by turns recorded before classes existed, is trusted.
func ParseClass(raw string) Class {
	switch Class(raw) {
	case ClassOwner, ClassTrusted, ClassPublic:
		return Class(raw)
	default:
		return ClassTrusted
	}
}

func ClassForPrincipal(id string) Class {
	if id == OwnerID {
		return ClassOwner
	}
	return ClassTrusted
}

func Namespaced(channel, externalID string) string {
	return channel + ":" + externalID
}

func BotOwnerPreviewID(botID string) string {
	return Namespaced(ChannelBotOwnerPreview, botID)
}

func IsBotOwnerPreviewID(id string) bool {
	return strings.HasPrefix(id, ChannelBotOwnerPreview+":")
}

func IsBotOwnerPreviewTarget(id string) bool {
	if len(id) < 1 || len(id) > 64 {
		return false
	}
	if id[0] < 'a' || id[0] > 'z' {
		return false
	}
	for i := 1; i < len(id); i++ {
		c := id[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

func ParseIdentity(raw string) (channel, externalID string, err error) {
	channel, externalID, found := strings.Cut(raw, ":")
	if !found {
		return "", "", fault.New(ErrorCodeIdentityInvalid, "identity must be <channel>:<id>")
	}
	switch channel {
	case ChannelDiscord:
		if !isSnowflake(externalID) {
			return "", "", fault.New(ErrorCodeIdentityInvalid, "discord identity must be a numeric user id")
		}
	case ChannelTelegram:
		if !IsTelegramUserID(externalID) {
			return "", "", fault.New(ErrorCodeIdentityInvalid, "telegram identity must be a positive decimal user id")
		}
	case ChannelEmail:
		if !IsEmailAddress(externalID) {
			return "", "", fault.New(ErrorCodeIdentityInvalid, "email identity must be a lowercase address")
		}
	case ChannelHTTP:
		if !IsHTTPKeyID(externalID) {
			return "", "", fault.New(ErrorCodeIdentityInvalid, "http identity must be an api key id")
		}
	case ChannelMatrix:
		if !IsMatrixUserID(externalID) {
			return "", "", fault.New(ErrorCodeIdentityInvalid, "matrix identity must be a valid @user:server id")
		}
	case ChannelBotOwnerPreview:
		if !IsBotOwnerPreviewTarget(externalID) {
			return "", "", fault.New(ErrorCodeIdentityInvalid, "bot preview identity must name a valid bot id")
		}
	default:
		return "", "", fault.New(ErrorCodeIdentityInvalid, "identity channel is not supported")
	}
	return channel, externalID, nil
}

func IsEmailAddress(addr string) bool {
	if addr == "" || len(addr) > MaxEmailAddressBytes || !utf8.ValidString(addr) || addr != strings.ToLower(addr) {
		return false
	}
	if strings.IndexFunc(addr, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return false
	}
	local, domain, found := strings.Cut(addr, "@")
	return found && local != "" && domain != "" && !strings.Contains(domain, "@")
}

const (
	maxPlainLocalBytes = 64
	maxPlainLabelBytes = 63
	plainLocalSymbols  = "!#$%&'*+/=?^_`{|}~-"
)

func IsPlainEmailAddress(addr string) bool {
	if !IsEmailAddress(addr) {
		return false
	}
	local, domain, _ := strings.Cut(addr, "@")
	if len(local) > maxPlainLocalBytes {
		return false
	}
	for atom := range strings.SplitSeq(local, ".") {
		if atom == "" || strings.IndexFunc(atom, func(r rune) bool { return !isPlainLocalRune(r) }) >= 0 {
			return false
		}
	}
	for label := range strings.SplitSeq(domain, ".") {
		if !isPlainDomainLabel(label) {
			return false
		}
	}
	return true
}

func isPlainLocalRune(r rune) bool {
	return isLowerAlnum(r) || strings.ContainsRune(plainLocalSymbols, r)
}

func isLowerAlnum(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
}

func isPlainDomainLabel(label string) bool {
	if label == "" || len(label) > maxPlainLabelBytes || label[0] == '-' || label[len(label)-1] == '-' {
		return false
	}
	return strings.IndexFunc(label, func(r rune) bool { return !isLowerAlnum(r) && r != '-' }) < 0
}

func IsHTTPKeyID(id string) bool {
	if len(id) != HTTPKeyIDLength {
		return false
	}
	for i := range len(id) {
		c := id[i]
		if (c < 'a' || c > 'z') && (c < '2' || c > '7') {
			return false
		}
	}
	return true
}

func IsTelegramUserID(id string) bool {
	return isCanonicalInt64(id, func(value int64) bool { return value > 0 })
}

func IsTelegramTopicID(id string) bool {
	return isCanonicalInt64(id, func(value int64) bool { return value > 0 })
}

func IsTelegramGroupChatID(id string) bool {
	return isCanonicalInt64(id, func(value int64) bool { return value < 0 })
}

func isCanonicalInt64(id string, admitted func(int64) bool) bool {
	value, err := strconv.ParseInt(id, 10, 64)
	return err == nil && admitted(value) && strconv.FormatInt(value, 10) == id
}

func isSnowflake(id string) bool {
	return len(id) <= 20 && IsDecimalSnowflake(id)
}

func IsDecimalSnowflake(id string) bool {
	if id == "" {
		return false
	}
	for i := range len(id) {
		if id[i] < '0' || id[i] > '9' {
			return false
		}
	}
	return true
}

type Resolver struct {
	owners  map[string]struct{}
	ordered []string
}

func NewResolver(identities []string) (*Resolver, error) {
	r := &Resolver{owners: make(map[string]struct{}, len(identities))}
	var problems []error
	for i, raw := range identities {
		channel, externalID, err := ParseIdentity(raw)
		if err == nil && (channel == ChannelHTTP || channel == ChannelBotOwnerPreview) {
			err = fault.New(ErrorCodeIdentityInvalid, channel+" identities cannot be owner identities")
		}
		if err != nil {
			problems = append(problems, fmt.Errorf("owner.identities[%d]: %w", i, err))
			continue
		}
		key := Namespaced(channel, externalID)
		if _, dup := r.owners[key]; dup {
			problems = append(problems, fmt.Errorf("owner.identities[%d]: %w", i, fault.New(ErrorCodeIdentityInvalid, "identity is listed more than once")))
			continue
		}
		r.owners[key] = struct{}{}
		r.ordered = append(r.ordered, key)
	}
	if err := errors.Join(problems...); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *Resolver) IsOwnerIdentity(channel, externalID string) bool {
	if r == nil {
		return false
	}
	_, ok := r.owners[Namespaced(channel, externalID)]
	return ok
}

func (r *Resolver) Count(channel string) int {
	if r == nil {
		return 0
	}
	prefix := channel + ":"
	n := 0
	for key := range r.owners {
		if strings.HasPrefix(key, prefix) {
			n++
		}
	}
	return n
}

func (r *Resolver) OwnerExternalIDs(channel string) []string {
	if r == nil {
		return nil
	}
	prefix := channel + ":"
	var ids []string
	for _, key := range r.ordered {
		if externalID, found := strings.CutPrefix(key, prefix); found {
			ids = append(ids, externalID)
		}
	}
	return ids
}

func (r *Resolver) Resolve(channel, externalID string, allowlisted, servesPublic bool) (id string, class Class, ok bool) {
	if externalID == "" {
		return "", "", false
	}
	if r.IsOwnerIdentity(channel, externalID) {
		return OwnerID, ClassOwner, true
	}
	if allowlisted {
		return Namespaced(channel, externalID), ClassTrusted, true
	}
	if servesPublic {
		return Namespaced(channel, externalID), ClassPublic, true
	}
	return "", "", false
}

const maxMatrixUserIDBytes = 255

func IsMatrixUserID(id string) bool {
	if len(id) < 4 || len(id) > maxMatrixUserIDBytes || id[0] != '@' || !utf8.ValidString(id) {
		return false
	}
	if strings.IndexFunc(id, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return false
	}
	local, server, found := strings.Cut(id[1:], ":")
	if !found || local == "" || server == "" {
		return false
	}
	for i := range len(local) {
		c := local[i]
		ok := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '=' || c == '-' || c == '/' || c == '+'
		if !ok {
			return false
		}
	}
	return !strings.ContainsAny(server, "/?#@")
}
