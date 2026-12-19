package broadcast

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"
)

const digestContentOverhead = 128

const digestProducer = "system:digest"

type digestPart struct {
	ID      string          `json:"id"`
	Content json.RawMessage `json:"content"`
}

type digestDocument struct {
	Window      string       `json:"window"`
	Destination string       `json:"destination"`
	Priority    string       `json:"priority"`
	Count       int          `json:"count"`
	Items       []digestPart `json:"items"`
}

func groupKey(item *Item) string {
	return item.DestinationAlias + "|" + item.Priority + "|" + item.NotBefore.UTC().Format(time.RFC3339Nano)
}

func GroupDigests(items []Item, maxItems int, maxBytes int64) [][]Item {
	eligible := make([]Item, 0, len(items))
	for i := range items {
		if items[i].Priority == PriorityUrgent {
			continue
		}
		if items[i].ID == "" {
			continue
		}
		eligible = append(eligible, items[i])
	}
	slices.SortFunc(eligible, func(a, b Item) int {
		if a.DestinationAlias != b.DestinationAlias {
			return strings.Compare(a.DestinationAlias, b.DestinationAlias)
		}
		if a.Priority != b.Priority {
			return strings.Compare(a.Priority, b.Priority)
		}
		if !a.NotBefore.Equal(b.NotBefore) {
			return a.NotBefore.Compare(b.NotBefore)
		}
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.Compare(b.CreatedAt)
		}
		return strings.Compare(a.ID, b.ID)
	})
	var groups [][]Item
	current := make([]Item, 0, len(eligible))
	var currentKey string
	var currentBytes int64
	flush := func() {
		if len(current) > 0 {
			groups = append(groups, current)
			current = make([]Item, 0, len(eligible))
			currentBytes = 0
		}
	}
	for i := range eligible {
		key := groupKey(&eligible[i])
		size := int64(len(eligible[i].ContentJSON)) + digestContentOverhead
		if len(current) > 0 && (key != currentKey || len(current) >= maxItems || currentBytes+size > maxBytes) {
			flush()
		}
		if len(current) == 0 {
			currentKey = key
		}
		current = append(current, eligible[i])
		currentBytes += size
	}
	flush()
	return groups
}

func renderDigestContent(window time.Time, destination, priority string, group []Item) (string, error) {
	document := digestDocument{
		Window:      window.UTC().Format(time.RFC3339Nano),
		Destination: destination,
		Priority:    priority,
		Count:       len(group),
		Items:       make([]digestPart, 0, len(group)),
	}
	for i := range group {
		document.Items = append(document.Items, digestPart{ID: group[i].ID, Content: json.RawMessage(group[i].ContentJSON)})
	}
	raw, err := json.Marshal(document)
	if err != nil {
		return "", Errorf(ErrorCodeInvalidArgument, "digest content is not serializable")
	}
	return string(raw), nil
}

func digestMembersFingerprint(group []Item) string {
	hasher := sha256.New()
	for i := range group {
		_, _ = hasher.Write([]byte(group[i].ID))
		_, _ = hasher.Write([]byte{0})
	}
	return hex.EncodeToString(hasher.Sum(nil))[:16]
}

func digestParentKey(group []Item, index int) string {
	first := &group[0]
	return "digest:" + first.NotBefore.UTC().Format(time.RFC3339Nano) + ":" + first.DestinationAlias + ":" + first.Priority + ":" + strconv.Itoa(index) + ":" + digestMembersFingerprint(group)
}

func digestParentID(key string) string {
	sum := sha256.Sum256([]byte(key))
	return "bcst_dg_" + hex.EncodeToString(sum[:])[:16]
}

func (b *Broadcaster) CreateDigest(ctx context.Context, group []Item, index int) (Item, bool, error) {
	if ctx == nil {
		return Item{}, false, Errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if len(group) == 0 {
		return Item{}, false, Errorf(ErrorCodeInvalidArgument, "digest group must not be empty")
	}
	if err := ctx.Err(); err != nil {
		return Item{}, false, err
	}
	first := &group[0]
	for i := 1; i < len(group); i++ {
		if groupKey(&group[i]) != groupKey(first) {
			return Item{}, false, Errorf(ErrorCodeInvalidArgument, "digest group mixes windows or destinations")
		}
	}
	if first.Priority == PriorityUrgent {
		return Item{}, false, Errorf(ErrorCodeInvalidArgument, "urgent items are never digested")
	}
	pol := b.PolicySnapshot()
	if len(group) > pol.MaxDigestItems {
		return Item{}, false, Errorf(ErrorCodeInvalidArgument, "digest group exceeds the item bound")
	}
	parent, err := buildDigestParent(&digestParentSpec{
		group:    group,
		index:    index,
		maxBytes: pol.MaxDigestBytes,
	})
	if err != nil {
		return Item{}, false, err
	}
	record, replayed, err := b.items.CreateDigest(ctx, parent, childIDsOf(group))
	if err != nil {
		return Item{}, false, err
	}
	return recordToItem(&record), replayed, nil
}

func childIDsOf(group []Item) []string {
	childIDs := make([]string, 0, len(group))
	for i := range group {
		childIDs = append(childIDs, group[i].ID)
	}
	return childIDs
}

func recordToItem(record *ItemRecord) Item {
	return Item{
		ID:               record.ID,
		Producer:         record.Producer,
		IdempotencyKey:   record.IdempotencyKey,
		ContentDigest:    record.ContentDigest,
		Priority:         record.Priority,
		DestinationAlias: record.DestinationAlias,
		ContentJSON:      record.ContentJSON,
		State:            record.State,
		NotBefore:        record.NotBefore,
		CreatedAt:        record.CreatedAt,
		Tainted:          record.Tainted,
	}
}

type digestParentSpec struct {
	group    []Item
	index    int
	maxBytes int64
	now      time.Time
}

func buildDigestParent(spec *digestParentSpec) (*ItemRecord, error) {
	if spec == nil || len(spec.group) == 0 {
		return nil, Errorf(ErrorCodeInvalidArgument, "digest group must not be empty")
	}
	first := spec.group[0]
	content, err := renderDigestContent(first.NotBefore, first.DestinationAlias, first.Priority, spec.group)
	if err != nil {
		return nil, err
	}
	if int64(len(content)) > spec.maxBytes {
		return nil, Errorf(ErrorCodeInvalidArgument, "digest content exceeds the byte bound")
	}
	tainted := slices.ContainsFunc(spec.group, func(item Item) bool { return item.Tainted })
	now := spec.now.UTC()
	if spec.now.IsZero() {
		now = time.Now().UTC()
	}
	key := digestParentKey(spec.group, spec.index)
	return &ItemRecord{
		ID:               digestParentID(key),
		Producer:         digestProducer,
		IdempotencyKey:   key,
		ContentDigest:    digestContent(content),
		Priority:         first.Priority,
		DestinationAlias: first.DestinationAlias,
		ContentJSON:      content,
		State:            StateScheduled,
		NotBefore:        first.NotBefore,
		CreatedAt:        now,
		UpdatedAt:        now,
		Tainted:          tainted,
	}, nil
}
