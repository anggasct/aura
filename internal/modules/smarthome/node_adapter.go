package smarthome

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"
)

type AmbientEventBus struct {
	mu     sync.RWMutex
	nextID uint64
	subs   map[uint64]func(context.Context, *AmbientEventFrame)
}

func NewAmbientEventBus() *AmbientEventBus {
	return &AmbientEventBus{
		subs: make(map[uint64]func(context.Context, *AmbientEventFrame)),
	}
}

func (b *AmbientEventBus) Subscribe(fn func(context.Context, *AmbientEventFrame)) func() {
	if b == nil || fn == nil {
		return func() {}
	}
	b.mu.Lock()
	b.nextID++
	id := b.nextID
	b.subs[id] = fn
	b.mu.Unlock()
	return func() {
		b.mu.Lock()
		delete(b.subs, id)
		b.mu.Unlock()
	}
}

func (b *AmbientEventBus) Publish(ctx context.Context, frame *AmbientEventFrame) {
	if b == nil || frame == nil {
		return
	}
	b.mu.RLock()
	callbacks := make([]func(context.Context, *AmbientEventFrame), 0, len(b.subs))
	for _, fn := range b.subs {
		callbacks = append(callbacks, fn)
	}
	b.mu.RUnlock()
	for _, fn := range callbacks {
		fn(ctx, frame)
	}
}

func BuildNodeContractSnapshot(entities []EntityRecord, online bool, now time.Time) (NodeContractSnapshot, error) {
	sensors := make([]NodeSensorDescriptor, 0)
	actuators := make([]NodeActuatorDescriptor, 0)

	for i := range entities {
		ent := &entities[i]
		if ent.Status != EntityStatusAllowed {
			continue
		}
		if ent.AccessMode == AccessModeControl && ent.HazardClass != HazardInformational {
			actuators = append(actuators, NodeActuatorDescriptor{
				EntityID:    ent.EntityID,
				AreaID:      ent.AreaID,
				Domain:      ent.Domain,
				DeviceClass: ent.DeviceClass,
				HazardClass: ent.HazardClass,
				AccessMode:  ent.AccessMode,
			})
		}
		sensors = append(sensors, NodeSensorDescriptor{
			EntityID:    ent.EntityID,
			AreaID:      ent.AreaID,
			Domain:      ent.Domain,
			DeviceClass: ent.DeviceClass,
			HazardClass: ent.HazardClass,
		})
	}

	slices.SortFunc(sensors, func(a, b NodeSensorDescriptor) int {
		return strings.Compare(a.EntityID, b.EntityID)
	})
	slices.SortFunc(actuators, func(a, b NodeActuatorDescriptor) int {
		return strings.Compare(a.EntityID, b.EntityID)
	})

	capPayload := struct {
		Sensors   []NodeSensorDescriptor   `json:"sensors"`
		Actuators []NodeActuatorDescriptor `json:"actuators"`
	}{
		Sensors:   sensors,
		Actuators: actuators,
	}
	encoded, err := json.Marshal(capPayload)
	if err != nil {
		return NodeContractSnapshot{}, wrapError(ErrorCodeUnavailable, "marshal node capabilities", err)
	}
	sum := sha256.Sum256(encoded)

	return NodeContractSnapshot{
		SchemaVersion:      ContractVersion,
		NodeID:             DefaultNodeID,
		NodeClass:          NodeClassHome,
		Online:             online,
		Sensors:            sensors,
		Actuators:          actuators,
		CapabilitiesSHA256: hex.EncodeToString(sum[:]),
		GeneratedAt:        now.UTC(),
	}, nil
}
