package broadcast

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync/atomic"
	"time"
)

const (
	PriorityUrgent  = "urgent"
	PriorityWarning = "warning"
	PriorityInfo    = "info"
)

const (
	StateHeld      = "held"
	StateScheduled = "scheduled"
	StateStarted   = "started"
	StateSucceeded = "succeeded"
	StateFailed    = "failed"
	StateUnknown   = "unknown"
	StateCancelled = "cancelled"
)

const maxContentBytes = 1 << 16

const maxAliasRunes = 64

const maxProducerRunes = 128

const maxKeyRunes = 256

type Notification struct {
	Producer         string
	IdempotencyKey   string
	Priority         string
	DestinationAlias string
	ContentJSON      string
	CreatedAt        time.Time
	Tainted          bool
}

type Route struct {
	Source   string `json:"source"`
	Instance string `json:"instance"`
}

type Item struct {
	ID               string
	Producer         string
	IdempotencyKey   string
	ContentDigest    string
	Priority         string
	DestinationAlias string
	ContentJSON      string
	State            string
	NotBefore        time.Time
	CreatedAt        time.Time
	Tainted          bool
}

type ItemRecord struct {
	ID               string
	Producer         string
	IdempotencyKey   string
	ContentDigest    string
	Priority         string
	DestinationAlias string
	ContentJSON      string
	State            string
	NotBefore        time.Time
	CreatedAt        time.Time
	UpdatedAt        time.Time
	AttemptCount     int64
	EffectID         string
	DigestParentID   string
	Tainted          bool
}

type ItemStore interface {
	Insert(ctx context.Context, record *ItemRecord) (ItemRecord, bool, error)
	CreateDigest(ctx context.Context, parent *ItemRecord, childIDs []string) (ItemRecord, bool, error)
}

type ChannelRegistry interface {
	Registered(source string) bool
}

type Starter func(ctx context.Context, itemID string) error

type Policy struct {
	Destinations     map[string]string
	OwnerDestination string
	Quiet            QuietConfig
	MaxDigestItems   int
	MaxDigestBytes   int64
}

type Broadcaster struct {
	policy   atomic.Pointer[Policy]
	channels ChannelRegistry
	items    ItemStore
	starter  Starter
	observer Observer
}

func normalizePolicy(policy Policy) (*Policy, error) {
	if policy.MaxDigestItems <= 0 {
		return nil, Errorf(ErrorCodeInvalidArgument, "digest item bound must be positive")
	}
	if policy.MaxDigestBytes <= 0 {
		return nil, Errorf(ErrorCodeInvalidArgument, "digest byte bound must be positive")
	}
	if policy.Quiet.Enabled && policy.Quiet.Location == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "quiet hours location must not be nil")
	}
	if policy.Quiet.Enabled && (policy.Quiet.StartMin < 0 || policy.Quiet.StartMin >= 24*60 || policy.Quiet.EndMin < 0 || policy.Quiet.EndMin >= 24*60) {
		return nil, Errorf(ErrorCodeInvalidArgument, "quiet hours bounds are not valid")
	}
	routes := make(map[string]string, len(policy.Destinations))
	for alias, route := range policy.Destinations {
		if !ValidAlias(alias) {
			return nil, Errorf(ErrorCodeInvalidArgument, "destination alias is not valid")
		}
		if _, _, err := ParseRoute(route); err != nil {
			return nil, err
		}
		routes[alias] = route
	}
	ownerDest := strings.TrimSpace(policy.OwnerDestination)
	if ownerDest != "" {
		if _, found := routes[ownerDest]; !found {
			return nil, Errorf(ErrorCodeInvalidArgument, "owner destination must name a configured destination")
		}
	}
	return &Policy{
		Destinations:     routes,
		OwnerDestination: ownerDest,
		Quiet:            policy.Quiet,
		MaxDigestItems:   policy.MaxDigestItems,
		MaxDigestBytes:   policy.MaxDigestBytes,
	}, nil
}

func NewBroadcaster(policy Policy, channels ChannelRegistry, items ItemStore, starter Starter, observer Observer) (*Broadcaster, error) {
	if channels == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "channel registry must not be nil")
	}
	if items == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "item store must not be nil")
	}
	normalized, err := normalizePolicy(policy)
	if err != nil {
		return nil, err
	}
	b := &Broadcaster{
		channels: channels,
		items:    items,
		starter:  starter,
		observer: observer,
	}
	b.policy.Store(normalized)
	return b, nil
}

func (b *Broadcaster) ApplyPolicy(policy Policy) error {
	if b == nil {
		return Errorf(ErrorCodeInvalidArgument, "broadcaster must not be nil")
	}
	normalized, err := normalizePolicy(policy)
	if err != nil {
		return err
	}
	b.policy.Store(normalized)
	return nil
}

func (b *Broadcaster) PolicySnapshot() Policy {
	if b == nil {
		return Policy{}
	}
	snap := b.policy.Load()
	if snap == nil {
		return Policy{}
	}
	return *snap
}

func (b *Broadcaster) OwnerDestination() string {
	return b.PolicySnapshot().OwnerDestination
}

func (b *Broadcaster) OwnerRoute() (alias, route string) {
	snap := b.PolicySnapshot()
	if snap.OwnerDestination == "" {
		return "", ""
	}
	route, found := snap.Destinations[snap.OwnerDestination]
	if !found {
		return "", ""
	}
	return snap.OwnerDestination, route
}

func ValidAlias(alias string) bool {
	if alias == "" || len(alias) > maxAliasRunes {
		return false
	}
	for i := range len(alias) {
		c := alias[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

func ParseRoute(route string) (source, instance string, err error) {
	if route == "" || strings.Contains(route, "://") || strings.ContainsAny(route, " \t\n/") {
		return "", "", Errorf(ErrorCodeInvalidArgument, "route is not a channel destination")
	}
	parts := strings.Split(route, ":")
	if len(parts) < 1 || len(parts) > 2 {
		return "", "", Errorf(ErrorCodeInvalidArgument, "route is not a channel destination")
	}
	source = parts[0]
	if !ValidAlias(source) {
		return "", "", Errorf(ErrorCodeInvalidArgument, "route source is not valid")
	}
	if len(parts) == 2 {
		instance = parts[1]
		if instance == "" || len(instance) > maxAliasRunes {
			return "", "", Errorf(ErrorCodeInvalidArgument, "route instance is not valid")
		}
	}
	return source, instance, nil
}

func validPriority(priority string) bool {
	switch priority {
	case PriorityUrgent, PriorityWarning, PriorityInfo:
		return true
	default:
		return false
	}
}

func newItemID() (string, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return "bcst_" + hex.EncodeToString(raw[:]), nil
}

func digestContent(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

func (b *Broadcaster) Resolve(alias string) (Route, error) {
	route, ok := b.PolicySnapshot().Destinations[alias]
	if !ok {
		return Route{}, Errorf(ErrorCodeUnknownAlias, "destination alias is not configured")
	}
	source, instance, err := ParseRoute(route)
	if err != nil {
		return Route{}, err
	}
	if !b.channels.Registered(source) {
		return Route{}, Errorf(ErrorCodeChannelUnknown, "destination channel is not registered")
	}
	return Route{Source: source, Instance: instance}, nil
}

func (b *Broadcaster) Submit(ctx context.Context, notification *Notification) (Item, bool, error) {
	if ctx == nil {
		return Item{}, false, Errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if notification == nil {
		return Item{}, false, Errorf(ErrorCodeInvalidArgument, "notification must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return Item{}, false, err
	}
	if strings.TrimSpace(notification.Producer) == "" || len([]rune(notification.Producer)) > maxProducerRunes {
		return Item{}, false, Errorf(ErrorCodeInvalidArgument, "producer is not valid")
	}
	if strings.TrimSpace(notification.IdempotencyKey) == "" || len([]rune(notification.IdempotencyKey)) > maxKeyRunes {
		return Item{}, false, Errorf(ErrorCodeInvalidArgument, "idempotency key is not valid")
	}
	if !validPriority(notification.Priority) {
		return Item{}, false, Errorf(ErrorCodeInvalidArgument, "priority is not valid")
	}
	if !ValidAlias(notification.DestinationAlias) {
		return Item{}, false, Errorf(ErrorCodeUnknownAlias, "destination alias is not valid")
	}
	if notification.ContentJSON == "" || len(notification.ContentJSON) > maxContentBytes {
		return Item{}, false, Errorf(ErrorCodeInvalidArgument, "content is not within bounds")
	}
	if !json.Valid([]byte(notification.ContentJSON)) {
		return Item{}, false, Errorf(ErrorCodeInvalidArgument, "content is not valid JSON")
	}
	if _, err := b.Resolve(notification.DestinationAlias); err != nil {
		return Item{}, false, err
	}
	id, err := newItemID()
	if err != nil {
		return Item{}, false, Errorf(ErrorCodeUnavailable, "item identity is unavailable")
	}
	createdAt := notification.CreatedAt.UTC()
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	state, notBefore := b.releaseFor(notification.Priority, createdAt)
	record, replayed, err := b.items.Insert(ctx, &ItemRecord{
		ID:               id,
		Producer:         notification.Producer,
		IdempotencyKey:   notification.IdempotencyKey,
		ContentDigest:    digestContent(notification.ContentJSON),
		Priority:         notification.Priority,
		DestinationAlias: notification.DestinationAlias,
		ContentJSON:      notification.ContentJSON,
		State:            state,
		NotBefore:        notBefore,
		CreatedAt:        createdAt,
		UpdatedAt:        createdAt,
		Tainted:          notification.Tainted,
	})
	if err != nil {
		return Item{}, false, err
	}
	if b.starter != nil {
		if err := b.starter(ctx, record.ID); err != nil {
			return Item{}, false, Errorf(ErrorCodeUnavailable, "broadcast run did not start")
		}
	}
	b.observe(ctx, &Observation{
		Priority: record.Priority,
		State:    record.State,
		Result:   ResultSubmitted,
	})
	return recordToItem(&record), replayed, nil
}
