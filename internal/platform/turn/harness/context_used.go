package harness

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/llm"
	auratools "github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

type contextUsedCollector struct {
	profileSeen map[string]struct{}
	memorySeen  map[string]struct{}
	kbSeen      map[string]struct{}
	used        turn.ContextUsed
}

func newContextUsedCollector(blocks []turn.ContextBlock) *contextUsedCollector {
	c := &contextUsedCollector{
		profileSeen: make(map[string]struct{}),
		memorySeen:  make(map[string]struct{}),
		kbSeen:      make(map[string]struct{}),
	}
	for i := range blocks {
		if blocks[i].Used == nil {
			continue
		}
		for _, id := range blocks[i].Used.ProfileFactIDs {
			c.addProfile(id)
		}
		for _, id := range blocks[i].Used.MemoryDocIDs {
			c.addMemory(id)
		}
		for _, id := range blocks[i].Used.KBChunkIDs {
			c.addKB(id)
		}
	}
	return c
}

func (c *contextUsedCollector) addProfile(id string) {
	id = strings.TrimSpace(id)
	if id == "" || len(c.used.ProfileFactIDs) >= turn.MaxContextUsedIDs {
		return
	}
	if _, ok := c.profileSeen[id]; ok {
		return
	}
	c.profileSeen[id] = struct{}{}
	c.used.ProfileFactIDs = append(c.used.ProfileFactIDs, id)
}

func (c *contextUsedCollector) addMemory(id string) {
	id = strings.TrimSpace(id)
	if id == "" || len(c.used.MemoryDocIDs) >= turn.MaxContextUsedIDs {
		return
	}
	if _, ok := c.memorySeen[id]; ok {
		return
	}
	c.memorySeen[id] = struct{}{}
	c.used.MemoryDocIDs = append(c.used.MemoryDocIDs, id)
}

func (c *contextUsedCollector) addKB(id string) {
	id = strings.TrimSpace(id)
	if id == "" || len(c.used.KBChunkIDs) >= turn.MaxContextUsedIDs {
		return
	}
	if _, ok := c.kbSeen[id]; ok {
		return
	}
	c.kbSeen[id] = struct{}{}
	c.used.KBChunkIDs = append(c.used.KBChunkIDs, id)
}

func (c *contextUsedCollector) observeEvent(ev *llm.Event) {
	if c == nil || ev == nil || ev.Content == nil {
		return
	}
	for i := range ev.Content.Parts {
		fr := ev.Content.Parts[i].FunctionResponse
		if fr == nil || fr.Response == nil {
			continue
		}
		if fr.Name != auratools.KBSearchToolName && fr.Name != auratools.KBReadToolName {
			continue
		}
		for _, key := range []string{"results", "chunks"} {
			items, ok := fr.Response[key].([]any)
			if !ok {
				continue
			}
			for _, item := range items {
				obj, ok := item.(map[string]any)
				if !ok {
					continue
				}
				if chunkID, ok := obj["chunk_id"].(string); ok {
					c.addKB(chunkID)
				}
			}
		}
	}
}

func (c *contextUsedCollector) buildEvent(req *turn.TurnRequest, now time.Time) (turn.Event, bool, error) {
	if c == nil {
		return turn.Event{}, false, invalidArgument("context used collector must not be nil")
	}
	if c.used.Empty() || req == nil {
		return turn.Event{}, false, nil
	}
	payload, err := json.Marshal(c.used)
	if err != nil {
		return turn.Event{}, false, err
	}
	return turn.Event{
		ID:            "ctxused:" + req.TurnID,
		SessionID:     req.SessionID,
		TurnID:        req.TurnID,
		Author:        turn.AuthorSystem,
		Kind:          turn.EventKindContextUsed,
		SchemaVersion: 1,
		Payload:       payload,
		CreatedAt:     now.UTC(),
	}, true, nil
}
