package nodes

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/turn"
)

const activeSurfaceWindow = 2 * time.Minute

type Transport interface {
	SendToDevice(ctx context.Context, deviceID string, frame *turn.HubFrame) error
	IsDeviceOnline(deviceID string) bool
}

type DeviceLookup interface {
	GetDevice(ctx context.Context, deviceID string) (*appdevice.Device, bool, error)
}

type Signer interface {
	Sign(payload []byte) []byte
}

type EdgeTriageHandler interface {
	HandleEdgeTriage(ctx context.Context, dev *appdevice.Device, frame *turn.HubFrame) error
}

type PersonaAudienceLookup interface {
	IsOwnerAudience(personaID string) bool
}

type HaltGate interface {
	IsHalted(ctx context.Context, ownerID string) (bool, error)
}

type inflightCommand struct {
	deviceID     string
	commandID    string
	intentID     string
	sessionID    string
	capabilityID string
	resultCh     chan inflightOutcome
}

type inflightOutcome struct {
	result CommandResultFrame
	err    error
}

type inflightExecCommand struct {
	deviceID  string
	commandID string
	intentID  string
	sessionID string
	ownerID   string
	resultCh  chan inflightExecOutcome
}

type inflightExecOutcome struct {
	result ExecResultFrame
	err    error
}

type eventRateWindow struct {
	windowStart time.Time
	count       int
}

type ServiceOptions struct {
	Config             Config
	Store              *Store
	Devices            DeviceLookup
	Transport          Transport
	Signer             Signer
	Artifacts          storage.ArtifactStore
	EdgeTriage         EdgeTriageHandler
	PersonaAudience    PersonaAudienceLookup
	HaltGate           HaltGate
	PresencePublisher  func(ownerID string, frame *turn.HubFrame)
	MeshStatusLookup   func(ctx context.Context, ownerID, meshNodeID string) string
	OnDevicePanic      func(ctx context.Context, ownerID, deviceID string)
	HeartbeatLeaseTTL  time.Duration
	LeaseSweepInterval time.Duration
	Secrets            func() []string
	Clock              func() time.Time
	Logger             *slog.Logger
}

type Service struct {
	cfg                Config
	store              *Store
	devices            DeviceLookup
	transport          Transport
	signer             Signer
	artifacts          storage.ArtifactStore
	edgeTriage         EdgeTriageHandler
	personaAudience    PersonaAudienceLookup
	haltGate           HaltGate
	presencePublisher  func(ownerID string, frame *turn.HubFrame)
	meshStatusLookup   func(ctx context.Context, ownerID, meshNodeID string) string
	onDevicePanic      func(ctx context.Context, ownerID, deviceID string)
	heartbeatLeaseTTL  time.Duration
	leaseSweepInterval time.Duration
	secrets            func() []string
	clock              func() time.Time
	logger             *slog.Logger
	metrics            *telemetry

	mu                  sync.Mutex
	inflight            map[string]*inflightCommand
	inflightExec        map[string]*inflightExecCommand
	inflightDesktopRPC  map[string]*inflightDesktopRPC
	inflightGrounderRPC map[string]*inflightGrounderRPC
	desktopPreviewSubs  map[string]*desktopPreviewSub
	eventRates          map[string]*eventRateWindow
}

func NewService(opts *ServiceOptions) (*Service, error) {
	if opts == nil || opts.Store == nil {
		return nil, newErr(ErrorCodeInvalidArgument, "nodes service requires a store")
	}
	cfg := opts.Config
	if cfg.CommandTimeout <= 0 {
		cfg = Default()
	}
	clock := opts.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	leaseTTL := opts.HeartbeatLeaseTTL
	if leaseTTL <= 0 {
		leaseTTL = DefaultHeartbeatLeaseTTL
	}
	sweepTick := opts.LeaseSweepInterval
	if sweepTick <= 0 {
		sweepTick = DefaultLeaseSweepTick
	}
	return &Service{
		cfg:                 cfg,
		store:               opts.Store,
		devices:             opts.Devices,
		transport:           opts.Transport,
		signer:              opts.Signer,
		artifacts:           opts.Artifacts,
		edgeTriage:          opts.EdgeTriage,
		personaAudience:     opts.PersonaAudience,
		haltGate:            opts.HaltGate,
		presencePublisher:   opts.PresencePublisher,
		meshStatusLookup:    opts.MeshStatusLookup,
		onDevicePanic:       opts.OnDevicePanic,
		heartbeatLeaseTTL:   leaseTTL,
		leaseSweepInterval:  sweepTick,
		secrets:             opts.Secrets,
		clock:               clock,
		logger:              logger,
		metrics:             newTelemetry(),
		inflight:            map[string]*inflightCommand{},
		inflightExec:        map[string]*inflightExecCommand{},
		inflightDesktopRPC:  map[string]*inflightDesktopRPC{},
		inflightGrounderRPC: map[string]*inflightGrounderRPC{},
		desktopPreviewSubs:  map[string]*desktopPreviewSub{},
		eventRates:          map[string]*eventRateWindow{},
	}, nil
}

func (s *Service) Store() *Store { return s.store }

func (s *Service) Config() Config { return s.cfg }

func (s *Service) PushPolicyUpdated(ctx context.Context, deviceID, reason string) {
	if s == nil || s.transport == nil || !s.transport.IsDeviceOnline(deviceID) {
		return
	}
	caps, err := s.store.ListCapabilities(ctx, deviceID)
	if err != nil {
		s.logger.WarnContext(ctx, "failed to load node capabilities for policy push", "device_id", deviceID, "error", err)
		return
	}
	items := make([]PolicyUpdatedCapability, 0, len(caps))
	for i := range caps {
		c := &caps[i]
		cfg := c.ConfigJSON
		if len(cfg) == 0 {
			cfg = json.RawMessage(`{}`)
		}
		items = append(items, PolicyUpdatedCapability{
			ID:             c.CapabilityID,
			OwnerEnabled:   c.OwnerEnabled,
			Policy:         c.Policy,
			Config:         cfg,
			ManifestSHA256: c.ManifestSHA256,
		})
	}
	panicHalted := false
	if s.store != nil {
		if node, found, nErr := s.store.GetNode(ctx, deviceID); nErr == nil && found {
			panicHalted = node.PanicHalted
		}
	}
	payload, err := json.Marshal(PolicyUpdatedFrame{
		DeviceID:     deviceID,
		Capabilities: items,
		Reason:       reason,
		PanicHalted:  panicHalted,
	})
	if err != nil {
		return
	}
	frame := &turn.HubFrame{
		Stream:  turn.HubStreamNode,
		Type:    FrameNodePolicyUpdated,
		Payload: payload,
	}
	if err := s.transport.SendToDevice(ctx, deviceID, frame); err != nil {
		s.logger.DebugContext(ctx, "failed to push node policy update", "device_id", deviceID, "error", err)
	}
}

func containmentDisplay(containment, reason string) string {
	if reason == "" {
		return containment
	}
	return containment + " (" + reason + ")"
}

func containmentFromNode(node *NodeRecord) (containment, reason, checkedAt string) {
	if node == nil {
		return ContainmentOpen, "node_unavailable", ""
	}
	var prof ExecutionProfile
	if len(node.ExecutionProfileJSON) > 0 && json.Unmarshal(node.ExecutionProfileJSON, &prof) == nil {
		checkedAt = strings.TrimSpace(prof.ContainmentAt)
		switch strings.TrimSpace(prof.Containment) {
		case ContainmentLocked:
			if node.OSPlatform == "linux" && checkedAt != "" {
				return ContainmentLocked, "", checkedAt
			}
			return ContainmentOpen, "containment_unverified", checkedAt
		case ContainmentOpen:
			r := strings.TrimSpace(prof.ContainmentReason)
			if r == "" {
				switch node.OSPlatform {
				case "macos":
					r = "macos_unconfined"
				case "windows":
					r = "windows_unconfined"
				default:
					r = "sandbox_unavailable"
				}
			}
			return ContainmentOpen, r, checkedAt
		}
	}
	switch node.OSPlatform {
	case "macos":
		return ContainmentOpen, "macos_unconfined", ""
	case "windows":
		return ContainmentOpen, "windows_unconfined", ""
	default:
		return ContainmentOpen, "legacy_v1_unverified", ""
	}
}

func protocolMajorFromNode(node *NodeRecord) int {
	if node == nil {
		return ProtocolMajorV1
	}
	if len(node.CapabilitiesManifestJSON) > 0 {
		var manifest NodeManifest
		if json.Unmarshal(node.CapabilitiesManifestJSON, &manifest) == nil && manifest.ProtocolMajor >= ProtocolMajorV2 {
			return manifest.ProtocolMajor
		}
	}
	if len(node.ExecutionProfileJSON) > 0 {
		var prof ExecutionProfile
		if json.Unmarshal(node.ExecutionProfileJSON, &prof) == nil && strings.TrimSpace(prof.Containment) != "" {
			return ProtocolMajorV2
		}
	}
	return ProtocolMajorV1
}

func accessModeFromNode(node *NodeRecord) string {
	if node != nil && len(node.ExecutionProfileJSON) > 0 {
		var prof ExecutionProfile
		if json.Unmarshal(node.ExecutionProfileJSON, &prof) == nil && strings.TrimSpace(prof.AccessMode) == AccessModeWhole {
			return AccessModeWhole
		}
	}
	return AccessModeFolders
}

func sandboxPostureFromNode(node *NodeRecord) string {
	containment, _, _ := containmentFromNode(node)
	if containment == ContainmentLocked {
		return SandboxPostureLinuxLandlock
	}
	return SandboxPostureHostOSCore
}

func (s *Service) broadcastPresence(ctx context.Context, node *NodeRecord) {
	if s == nil || s.presencePublisher == nil || node == nil {
		return
	}
	name := node.DeviceID
	if s.devices != nil {
		if dev, found, err := s.devices.GetDevice(ctx, node.DeviceID); err == nil && found && dev != nil && strings.TrimSpace(dev.Name) != "" {
			name = dev.Name
		}
	}
	containment, containmentReason, containmentAt := containmentFromNode(node)
	posture := sandboxPostureFromNode(node)
	wsList, _ := s.store.ListWorkspaces(ctx, node.DeviceID)
	wsViews := make([]PresenceWorkspaceView, 0, len(wsList))
	for i := range wsList {
		ws := &wsList[i]
		wsViews = append(wsViews, PresenceWorkspaceView{
			Alias:          ws.WorkspaceAlias,
			Label:          ws.Label,
			RootPath:       ws.RootPath,
			ReadOnly:       ws.ReadOnly,
			SandboxPosture: posture,
			OwnerEnabled:   ws.OwnerEnabled,
			ManifestDrift:  ws.ManifestDrift,
		})
	}
	payload, err := json.Marshal(PresenceChangedFrame{
		DeviceID:          node.DeviceID,
		Name:              name,
		DeviceRole:        node.DeviceRole,
		Online:            node.Online,
		RemoteExecEnabled: node.RemoteExecEnabled,
		PanicHalted:       node.PanicHalted,
		SandboxPosture:    posture,
		Containment:       containment,
		ContainmentReason: containmentReason,
		ContainmentAt:     containmentAt,
		ProtocolMajor:     protocolMajorFromNode(node),
		Workspaces:        wsViews,
	})
	if err != nil {
		return
	}
	s.presencePublisher(node.OwnerID, &turn.HubFrame{
		Stream:  turn.HubStreamSystem,
		Type:    FrameNodePresenceChanged,
		Payload: payload,
	})
}

func (s *Service) failInflightForDevice(deviceID, reason string) {
	s.mu.Lock()
	var dropped []*inflightCommand
	for key, cmd := range s.inflight {
		if cmd.deviceID == deviceID {
			dropped = append(dropped, cmd)
			delete(s.inflight, key)
		}
	}
	var droppedExec []*inflightExecCommand
	for key, cmd := range s.inflightExec {
		if cmd.deviceID == deviceID {
			droppedExec = append(droppedExec, cmd)
			delete(s.inflightExec, key)
		}
	}
	var droppedDesktop []*inflightDesktopRPC
	for key, cmd := range s.inflightDesktopRPC {
		if cmd.deviceID == deviceID {
			droppedDesktop = append(droppedDesktop, cmd)
			delete(s.inflightDesktopRPC, key)
		}
	}
	var droppedGrounder []*inflightGrounderRPC
	for key, cmd := range s.inflightGrounderRPC {
		if cmd.deviceID == deviceID {
			droppedGrounder = append(droppedGrounder, cmd)
			delete(s.inflightGrounderRPC, key)
		}
	}
	for key, sub := range s.desktopPreviewSubs {
		if sub.deviceID == deviceID {
			delete(s.desktopPreviewSubs, key)
			close(sub.ch)
		}
	}
	s.mu.Unlock()
	for _, cmd := range dropped {
		select {
		case cmd.resultCh <- inflightOutcome{err: newErr(ErrorCodeOutcomeUnknown, reason)}:
		default:
		}
	}
	for _, cmd := range droppedExec {
		select {
		case cmd.resultCh <- inflightExecOutcome{err: newErr(ErrorCodeOutcomeUnknown, reason)}:
		default:
		}
	}
	for _, cmd := range droppedDesktop {
		select {
		case cmd.resultCh <- inflightDesktopRPCOutcome{err: newErr(ErrorCodeOutcomeUnknown, reason)}:
		default:
		}
	}
	for _, cmd := range droppedGrounder {
		select {
		case cmd.resultCh <- inflightGrounderRPCOutcome{err: newErr(ErrorCodeOutcomeUnknown, reason)}:
		default:
		}
	}
}

func (s *Service) OnDeviceConnected(ctx context.Context, deviceID string) {
	if s == nil || s.store == nil {
		return
	}
	node, found, err := s.store.GetNode(ctx, deviceID)
	if err != nil || !found {
		return
	}
	if err := s.store.SetOnline(ctx, deviceID, true); err == nil {
		s.metrics.addOnline(ctx, node.NodeClass, 1)
		node.Online = true
		s.broadcastPresence(ctx, &node)
	}
}

func (s *Service) OnDeviceDisconnected(ctx context.Context, deviceID string) {
	if s == nil {
		return
	}
	if s.store != nil {
		if node, found, err := s.store.GetNode(ctx, deviceID); err == nil && found && node.Online {
			_ = s.store.SetOnline(ctx, deviceID, false)
			s.metrics.addOnline(ctx, node.NodeClass, -1)
			node.Online = false
			s.broadcastPresence(ctx, &node)
		}
	}
	s.failInflightForDevice(deviceID, "device disconnected while command was in flight")
}

func (s *Service) HandleNodeFrame(ctx context.Context, dev *appdevice.Device, frame *turn.HubFrame) error {
	if s == nil || dev == nil || frame == nil {
		return newErr(ErrorCodeInvalidArgument, "device and frame are required")
	}
	switch frame.Type {
	case FrameNodeHello:
		var manifest NodeManifest
		if err := json.Unmarshal(frame.Payload, &manifest); err != nil {
			return newErr(ErrorCodeInvalidArgument, "invalid node.hello payload")
		}
		res, err := s.store.UpsertHello(ctx, dev.ID, dev.OwnerID, &manifest)
		if err != nil {
			return err
		}
		reason := "hello"
		if res.ManifestDrifted {
			reason = "manifest_drift"
		}
		s.PushPolicyUpdated(ctx, dev.ID, reason)
		s.broadcastPresence(ctx, &res.Node)
		return nil

	case FrameNodeHeartbeat:
		var hb HeartbeatFrame
		if len(frame.Payload) > 0 {
			if err := json.Unmarshal(frame.Payload, &hb); err != nil {
				return newErr(ErrorCodeInvalidArgument, "invalid node.heartbeat payload")
			}
		}
		prevNode, prevFound, _ := s.store.GetNode(ctx, dev.ID)
		node, err := s.store.RecordHeartbeat(ctx, dev.ID, s.heartbeatLeaseTTL)
		if err != nil {
			return err
		}
		if prevFound && !prevNode.Online && node.Online {
			s.metrics.addOnline(ctx, node.NodeClass, 1)
			s.broadcastPresence(ctx, &node)
		}
		if s.transport != nil {
			ackPayload, mErr := json.Marshal(HeartbeatAckFrame{
				ServerTime:     formatUTCNano(s.clock()),
				LeaseExpiresAt: node.LeaseExpiresAt,
				PanicHalted:    node.PanicHalted,
			})
			if mErr == nil {
				_ = s.transport.SendToDevice(ctx, dev.ID, &turn.HubFrame{
					Stream:  turn.HubStreamNode,
					Type:    FrameNodeHeartbeatAck,
					Payload: ackPayload,
				})
			}
		}
		return nil

	case FrameNodeCapabilitiesUpdate:
		var update struct {
			Capabilities      []ManifestCapability `json:"capabilities"`
			DesktopActions    []DesktopAction      `json:"desktop_actions,omitempty"`
			EdgeFeatures      *EdgeFeatures        `json:"edge_features,omitempty"`
			CapabilitiesFlags *CapabilitiesFlags   `json:"capabilities_flags,omitempty"`
		}
		if err := json.Unmarshal(frame.Payload, &update); err != nil {
			return newErr(ErrorCodeInvalidArgument, "invalid node.capabilities.update payload")
		}
		ef := update.EdgeFeatures
		if update.CapabilitiesFlags != nil && update.CapabilitiesFlags.LocalSLM {
			if ef == nil {
				ef = &EdgeFeatures{}
			}
			ef.LocalSLM = true
		}
		drifted, err := s.store.UpdateCapabilities(ctx, dev.ID, update.Capabilities, update.DesktopActions, ef)
		if err != nil {
			return err
		}
		if drifted {
			s.PushPolicyUpdated(ctx, dev.ID, "manifest_drift")
		}
		return nil

	case FrameNodeForegroundUpdate:
		var fg ForegroundUpdateFrame
		if err := json.Unmarshal(frame.Payload, &fg); err != nil {
			return newErr(ErrorCodeInvalidArgument, "invalid node.foreground.update payload")
		}
		return s.store.SetForeground(ctx, dev.ID, fg.AppForeground, fg.ActiveSurfaceAt)

	case FrameNodeCmdResult:
		var res CommandResultFrame
		if err := json.Unmarshal(frame.Payload, &res); err != nil {
			return newErr(ErrorCodeInvalidArgument, "invalid node.cmd.result payload")
		}
		s.deliverCommandResult(dev.ID, &res)
		return nil

	case FrameNodeExecStream:
		var sf ExecStreamFrame
		if err := json.Unmarshal(frame.Payload, &sf); err != nil {
			return newErr(ErrorCodeInvalidArgument, "invalid node.exec.stream payload")
		}
		s.handleExecStreamFrame(dev.ID, &sf)
		return nil

	case FrameNodeExecResult:
		var res ExecResultFrame
		if err := json.Unmarshal(frame.Payload, &res); err != nil {
			return newErr(ErrorCodeInvalidArgument, "invalid node.exec.result payload")
		}
		s.deliverExecResult(dev.ID, &res)
		return nil

	case FrameNodeDesktopRPCResult:
		var res DesktopRPCResultFrame
		if err := json.Unmarshal(frame.Payload, &res); err != nil {
			return newErr(ErrorCodeInvalidArgument, "invalid node.desktop.rpc.result payload")
		}
		s.deliverDesktopRPCResult(dev.ID, &res)
		return nil

	case FrameNodeDesktopPreview:
		var prev DesktopPreviewFrame
		if err := json.Unmarshal(frame.Payload, &prev); err != nil {
			return newErr(ErrorCodeInvalidArgument, "invalid node.desktop.preview payload")
		}
		return s.deliverDesktopPreview(dev.ID, &prev)

	case FrameNodeGrounderRPCResult:
		var res GrounderRPCResultFrame
		if err := json.Unmarshal(frame.Payload, &res); err != nil {
			return newErr(ErrorCodeInvalidArgument, "invalid node.grounder.rpc.result payload")
		}
		s.deliverGrounderRPCResult(dev.ID, &res)
		return nil

	case FrameNodeEventV1:
		var ev EventFrame
		if err := json.Unmarshal(frame.Payload, &ev); err != nil {
			return newErr(ErrorCodeInvalidArgument, "invalid node.event.v1 payload")
		}
		ack := s.IngestEvent(ctx, dev, &ev)
		s.sendEventAck(ctx, dev.ID, ack)
		return nil

	case FrameEdgeTriageResult:
		if s.edgeTriage != nil {
			return s.edgeTriage.HandleEdgeTriage(ctx, dev, frame)
		}
		var raw struct {
			DedupeKey string `json:"dedupe_key"`
			EventID   string `json:"event_id"`
		}
		_ = json.Unmarshal(frame.Payload, &raw)
		key := raw.DedupeKey
		if key == "" {
			key = raw.EventID
		}
		s.sendEventAck(ctx, dev.ID, EventAckFrame{
			DedupeKey: key,
			Accepted:  false,
			Code:      "capability_unavailable",
		})
		return nil

	default:
		return errorf(ErrorCodeInvalidArgument, "unsupported node frame type %q", frame.Type)
	}
}

func (s *Service) sendEventAck(ctx context.Context, deviceID string, ack EventAckFrame) {
	if s.transport == nil {
		return
	}
	payload, err := json.Marshal(ack)
	if err != nil {
		return
	}
	_ = s.transport.SendToDevice(ctx, deviceID, &turn.HubFrame{
		Stream:  turn.HubStreamNode,
		Type:    FrameNodeEventAck,
		Payload: payload,
	})
}

func (s *Service) allowEventRate(deviceID string) bool {
	limit := s.cfg.MaxEventsPerMinute
	if limit <= 0 {
		limit = 120
	}
	now := s.clock()
	s.mu.Lock()
	defer s.mu.Unlock()
	win, ok := s.eventRates[deviceID]
	if !ok || now.Sub(win.windowStart) >= time.Minute {
		s.eventRates[deviceID] = &eventRateWindow{windowStart: now, count: 1}
		return true
	}
	if win.count >= limit {
		return false
	}
	win.count++
	return true
}

func (s *Service) IngestEvent(ctx context.Context, dev *appdevice.Device, ev *EventFrame) EventAckFrame {
	if dev == nil || ev == nil {
		return EventAckFrame{Accepted: false, Code: string(ErrorCodeInvalidArgument)}
	}
	if !s.allowEventRate(dev.ID) {
		s.metrics.recordEvent(ctx, ev.EventKind, "rate_limited")
		return EventAckFrame{DedupeKey: ev.DedupeKey, Accepted: false, Code: string(ErrorCodeRateLimited)}
	}
	if ev.ProtocolVersion != "" && ev.ProtocolVersion != ProtocolVersionV1 {
		return EventAckFrame{DedupeKey: ev.DedupeKey, Accepted: false, Code: string(ErrorCodeInvalidArgument)}
	}
	if !ValidEventKind(ev.EventKind) {
		return EventAckFrame{DedupeKey: ev.DedupeKey, Accepted: false, Code: string(ErrorCodeInvalidArgument)}
	}
	if reqCap := CapabilityForEventKind(ev.EventKind); reqCap != "" {
		capRec, found, err := s.store.GetCapability(ctx, dev.ID, reqCap)
		if err != nil || !found || !capRec.OSSupported {
			s.metrics.recordEvent(ctx, reqCap, "unsupported")
			return EventAckFrame{DedupeKey: ev.DedupeKey, Accepted: false, Code: string(ErrorCodeCapabilityUnsupported)}
		}
		if capRec.OSPermission != OSPermGranted {
			s.metrics.recordEvent(ctx, reqCap, "os_permission_revoked")
			return EventAckFrame{DedupeKey: ev.DedupeKey, Accepted: false, Code: string(ErrorCodeOSPermissionRevoked)}
		}
		if !capRec.OwnerEnabled {
			s.metrics.recordEvent(ctx, reqCap, "disabled")
			return EventAckFrame{DedupeKey: ev.DedupeKey, Accepted: false, Code: string(ErrorCodeCapabilityDisabled)}
		}
	}
	dup, err := s.store.InsertEvent(ctx, dev.OwnerID, dev.ID, ev, time.Duration(s.cfg.EventRetention))
	if err != nil {
		code, _ := fault.CodeString(err)
		if code == "" {
			code = string(ErrorCodeInvalidArgument)
		}
		s.metrics.recordEvent(ctx, ev.EventKind, "rejected")
		return EventAckFrame{DedupeKey: ev.DedupeKey, Accepted: false, Code: code}
	}
	s.metrics.recordEvent(ctx, ev.EventKind, "accepted")
	return EventAckFrame{DedupeKey: ev.DedupeKey, Accepted: true, Duplicate: dup}
}

func (s *Service) IngestEventBatch(ctx context.Context, dev *appdevice.Device, events []EventFrame) ([]EventAckFrame, error) {
	maxBatch := s.cfg.MaxEventBatch
	if maxBatch <= 0 {
		maxBatch = 100
	}
	if len(events) == 0 || len(events) > maxBatch {
		return nil, errorf(ErrorCodeInvalidArgument, "event batch size must be between 1 and %d", maxBatch)
	}
	results := make([]EventAckFrame, len(events))
	for i := range events {
		results[i] = s.IngestEvent(ctx, dev, &events[i])
	}
	return results, nil
}

func (s *Service) deliverCommandResult(deviceID string, res *CommandResultFrame) {
	if res == nil {
		return
	}
	s.mu.Lock()
	cmd, ok := s.inflight[res.CommandID]
	if ok && cmd.deviceID == deviceID && (cmd.intentID == "" || res.IntentID == "" || cmd.intentID == res.IntentID) {
		delete(s.inflight, res.CommandID)
	} else {
		ok = false
	}
	s.mu.Unlock()
	if ok {
		select {
		case cmd.resultCh <- inflightOutcome{result: *res}:
		default:
		}
	}
}

func (s *Service) handleExecStreamFrame(deviceID string, sf *ExecStreamFrame) {
	if sf == nil || s.presencePublisher == nil {
		return
	}
	s.mu.Lock()
	cmd, ok := s.inflightExec[sf.CommandID]
	var ownerID, sessionID string
	if ok && cmd.deviceID == deviceID && (cmd.intentID == "" || sf.IntentID == "" || cmd.intentID == sf.IntentID) {
		ownerID = cmd.ownerID
		sessionID = cmd.sessionID
	} else {
		ok = false
	}
	s.mu.Unlock()
	if !ok || ownerID == "" {
		return
	}
	chunk := sf.Chunk
	if len(chunk) > MaxStreamChunkBytes {
		chunk = chunk[:MaxStreamChunkBytes]
	}
	chunk = secret.RedactSensitive(chunk, nil)
	if s.secrets != nil {
		for _, sec := range s.secrets() {
			if sec != "" {
				chunk = strings.ReplaceAll(chunk, sec, "[REDACTED]")
			}
		}
	}
	payload, err := json.Marshal(ExecStreamFrame{
		CommandID: sf.CommandID,
		IntentID:  sf.IntentID,
		Seq:       sf.Seq,
		Channel:   sf.Channel,
		Chunk:     chunk,
	})
	if err != nil {
		return
	}
	s.presencePublisher(ownerID, &turn.HubFrame{
		Stream:    turn.HubStreamActivity,
		Type:      FrameNodeExecStream,
		SessionID: sessionID,
		Payload:   payload,
	})
}

func (s *Service) deliverExecResult(deviceID string, res *ExecResultFrame) {
	if res == nil {
		return
	}
	s.mu.Lock()
	cmd, ok := s.inflightExec[res.CommandID]
	if ok && cmd.deviceID == deviceID && (cmd.intentID == "" || res.IntentID == "" || cmd.intentID == res.IntentID) {
		delete(s.inflightExec, res.CommandID)
	} else {
		ok = false
	}
	s.mu.Unlock()
	if ok {
		select {
		case cmd.resultCh <- inflightExecOutcome{result: *res}:
		default:
		}
	}
}

type ArtifactUploadResult struct {
	ArtifactID string `json:"artifact_id"`
	SHA256     string `json:"sha256"`
	MediaType  string `json:"media_type"`
	SizeBytes  int64  `json:"size_bytes"`
}

func allowedCaptureMediaType(mt string) (isClip, ok bool) {
	base := strings.ToLower(strings.TrimSpace(strings.Split(mt, ";")[0]))
	switch base {
	case "image/jpeg", "image/png", "image/webp":
		return false, true
	case "video/mp4":
		return true, true
	default:
		return false, false
	}
}

func (s *Service) UploadCaptureArtifact(ctx context.Context, dev *appdevice.Device, intentID, commandID, mediaType string, body io.Reader) (*ArtifactUploadResult, error) {
	if s == nil || dev == nil || body == nil {
		return nil, newErr(ErrorCodeInvalidArgument, "device and body are required")
	}
	if s.artifacts == nil {
		return nil, newErr(ErrorCodeCapabilityUnavailable, "artifact store is unavailable")
	}
	isClip, ok := allowedCaptureMediaType(mediaType)
	if !ok {
		return nil, errorf(ErrorCodeInvalidArgument, "unsupported capture media type %q", mediaType)
	}
	s.mu.Lock()
	cmd, exists := s.inflight[strings.TrimSpace(commandID)]
	var sessionID string
	valid := exists && cmd.deviceID == dev.ID && cmd.intentID == strings.TrimSpace(intentID) &&
		(cmd.capabilityID == CapCameraCapture || cmd.capabilityID == CapScreenSnapshot)
	if valid {
		sessionID = cmd.sessionID
	}
	s.mu.Unlock()
	if !valid {
		return nil, newErr(ErrorCodeInvalidCommandLease, "no matching active capture command lease")
	}

	maxBytes := s.cfg.MaxPhotoBytes
	if isClip {
		maxBytes = s.cfg.MaxClipBytes
	}
	if maxBytes <= 0 {
		maxBytes = defaultPhotoBytes
	}
	limited, err := io.ReadAll(io.LimitReader(body, maxBytes+1))
	if err != nil {
		return nil, wrapErr(ErrorCodeStorage, "read capture upload body", err)
	}
	if int64(len(limited)) > maxBytes {
		return nil, errorf(ErrorCodeInvalidArgument, "capture upload exceeds limit of %d bytes", maxBytes)
	}
	if len(limited) == 0 {
		return nil, newErr(ErrorCodeInvalidArgument, "capture upload body is empty")
	}
	ext := ".bin"
	switch strings.ToLower(strings.TrimSpace(strings.Split(mediaType, ";")[0])) {
	case "image/jpeg":
		ext = ".jpg"
	case "image/png":
		ext = ".png"
	case "image/webp":
		ext = ".webp"
	case "video/mp4":
		ext = ".mp4"
	}
	artID := newID("art_")
	ref, err := s.artifacts.Put(ctx, bytes.NewReader(limited), &storage.ArtifactMetadata{
		ID:        artID,
		SessionID: sessionID,
		Filename:  "node-capture-" + commandID + ext,
		MediaType: strings.ToLower(strings.TrimSpace(strings.Split(mediaType, ";")[0])),
	})
	if err != nil {
		return nil, wrapErr(ErrorCodeStorage, "store capture artifact", err)
	}
	return &ArtifactUploadResult{
		ArtifactID: ref.ID,
		SHA256:     ref.BlobDigest,
		MediaType:  ref.MediaType,
		SizeBytes:  int64(len(limited)),
	}, nil
}

type ResolvedDevice struct {
	Node          NodeRecord
	Capability    CapabilityRecord
	DesktopAction *DesktopAction
}

type AmbiguousCandidate struct {
	DeviceID   string `json:"device_id"`
	NodeClass  string `json:"node_class"`
	OSPlatform string `json:"os_platform"`
}

func (s *Service) isDeviceActive(ctx context.Context, deviceID string) (bool, error) {
	if s.devices == nil {
		return true, nil
	}
	dev, found, err := s.devices.GetDevice(ctx, deviceID)
	if err != nil {
		return false, err
	}
	if !found || dev == nil || !dev.Active() || dev.Platform == appdevice.PlatformWeb || !dev.HasCapability(appdevice.CapabilityNodes) {
		return false, nil
	}
	if !dev.IdleExpiresAt.IsZero() && !s.clock().Before(dev.IdleExpiresAt) {
		return false, nil
	}
	return true, nil
}

func (s *Service) isOnline(node *NodeRecord) bool {
	if node == nil || !node.Online {
		return false
	}
	if node.LeaseExpiresAt != "" {
		leaseExp, err := parseUTCNano(node.LeaseExpiresAt)
		if err != nil || !s.clock().Before(leaseExp) {
			return false
		}
	}
	if s.transport != nil {
		return s.transport.IsDeviceOnline(node.DeviceID)
	}
	return true
}

func findDesktopAction(node *NodeRecord, actionID string) (*DesktopAction, bool) {
	if len(node.CapabilitiesManifestJSON) == 0 {
		return nil, false
	}
	var manifest NodeManifest
	if err := json.Unmarshal(node.CapabilitiesManifestJSON, &manifest); err != nil {
		return nil, false
	}
	for i := range manifest.DesktopActions {
		if manifest.DesktopActions[i].ActionID == actionID {
			cp := manifest.DesktopActions[i]
			return &cp, true
		}
	}
	return nil, false
}

func (s *Service) validateCapabilityOnNode(ctx context.Context, node *NodeRecord, capID, desktopActionID string) (*ResolvedDevice, error) {
	active, err := s.isDeviceActive(ctx, node.DeviceID)
	if err != nil {
		return nil, err
	}
	if !active {
		return nil, newErr(ErrorCodeDeviceRevoked, "device is revoked, expired, or lacks nodes capability")
	}
	if node.PanicHalted {
		return nil, errorf(ErrorCodeNodeHalted, "device %q is panic halted", node.DeviceID)
	}
	capRec, found, err := s.store.GetCapability(ctx, node.DeviceID, capID)
	if err != nil {
		return nil, err
	}
	if !found || !capRec.OSSupported {
		return nil, errorf(ErrorCodeCapabilityUnsupported, "capability %q is not supported on device %q", capID, node.DeviceID)
	}
	if capRec.OSPermission != OSPermGranted {
		return nil, errorf(ErrorCodeOSPermissionRevoked, "OS permission for %q is %s on device %q", capID, capRec.OSPermission, node.DeviceID)
	}
	if capID == CapCommandsDesktopAction && capRec.ManifestDrift {
		return nil, errorf(ErrorCodeManifestDrift, "desktop actions manifest changed on device %q; re-approval required", node.DeviceID)
	}
	if IsRemoteExecutionCapability(capID) && (capRec.ManifestDrift || capRec.ManifestSHA256 != node.ExecutionManifestSHA256) {
		return nil, errorf(ErrorCodeManifestDrift, "remote execution manifest changed on device %q; re-approval required", node.DeviceID)
	}
	if !capRec.OwnerEnabled {
		return nil, errorf(ErrorCodeCapabilityDisabled, "capability %q is disabled on device %q", capID, node.DeviceID)
	}
	var action *DesktopAction
	if capID == CapCommandsDesktopAction {
		if capRec.ManifestSHA256 != node.ActionsSHA256 {
			return nil, errorf(ErrorCodeManifestDrift, "desktop actions manifest digest mismatch on device %q", node.DeviceID)
		}
		if desktopActionID == "" {
			return nil, newErr(ErrorCodeInvalidArgument, "desktop_action_id is required")
		}
		foundAction, ok := findDesktopAction(node, desktopActionID)
		if !ok {
			return nil, errorf(ErrorCodeNotFound, "desktop action %q is not declared in pinned manifest on device %q", desktopActionID, node.DeviceID)
		}
		action = foundAction
	}
	if !s.isOnline(node) {
		return nil, errorf(ErrorCodeNodeOffline, "device %q is offline or unreachable", node.DeviceID)
	}
	if capRec.Policy == PolicyWhileInUse && !node.AppForeground {
		return nil, errorf(ErrorCodeNodeNotInUse, "device %q app is not currently in use", node.DeviceID)
	}
	return &ResolvedDevice{Node: *node, Capability: capRec, DesktopAction: action}, nil
}

func (s *Service) ResolveTargetDevice(ctx context.Context, ownerID, capabilityID, explicitDeviceID, originatingDeviceID, desktopActionID string) (*ResolvedDevice, error) {
	if explicitDeviceID != "" {
		node, found, err := s.store.GetNode(ctx, explicitDeviceID)
		if err != nil {
			return nil, err
		}
		if !found || node.OwnerID != ownerID {
			return nil, newErr(ErrorCodeNotFound, "device node not found")
		}
		return s.validateCapabilityOnNode(ctx, &node, capabilityID, desktopActionID)
	}

	allNodes, err := s.store.ListNodes(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	var enabledAny bool
	var haltedAny bool
	var onlineCandidates []*ResolvedDevice
	for i := range allNodes {
		node := &allNodes[i]
		active, aErr := s.isDeviceActive(ctx, node.DeviceID)
		if aErr != nil || !active {
			continue
		}
		capRec, found, cErr := s.store.GetCapability(ctx, node.DeviceID, capabilityID)
		if cErr != nil || !found || !capRec.OSSupported || capRec.OSPermission != OSPermGranted || !capRec.OwnerEnabled {
			continue
		}
		var action *DesktopAction
		if capabilityID == CapCommandsDesktopAction {
			if capRec.ManifestDrift || capRec.ManifestSHA256 != node.ActionsSHA256 {
				continue
			}
			a, ok := findDesktopAction(node, desktopActionID)
			if !ok {
				continue
			}
			action = a
		}
		enabledAny = true
		if node.PanicHalted {
			haltedAny = true
			continue
		}
		if !s.isOnline(node) {
			continue
		}
		if capRec.Policy == PolicyWhileInUse && !node.AppForeground {
			continue
		}
		onlineCandidates = append(onlineCandidates, &ResolvedDevice{
			Node:          *node,
			Capability:    capRec,
			DesktopAction: action,
		})
	}
	if len(onlineCandidates) == 0 {
		if haltedAny {
			return nil, newErr(ErrorCodeNodeHalted, "enabled device is currently panic halted")
		}
		if enabledAny {
			return nil, newErr(ErrorCodeNodeOffline, "no enabled device is currently online or in use")
		}
		return nil, errorf(ErrorCodeCapabilityUnavailable, "no paired device has %q enabled and granted", capabilityID)
	}
	if len(onlineCandidates) == 1 {
		return onlineCandidates[0], nil
	}
	if originatingDeviceID != "" {
		for _, c := range onlineCandidates {
			if c.Node.DeviceID == originatingDeviceID {
				return c, nil
			}
		}
	}
	now := s.clock()
	var fgRecent []*ResolvedDevice
	for _, c := range onlineCandidates {
		if !c.Node.AppForeground {
			continue
		}
		if t, err := parseUTCNano(c.Node.ActiveSurfaceAt); err == nil && now.Sub(t) <= activeSurfaceWindow {
			fgRecent = append(fgRecent, c)
		}
	}
	if len(fgRecent) == 1 {
		return fgRecent[0], nil
	}
	cands := make([]AmbiguousCandidate, 0, len(onlineCandidates))
	for _, c := range onlineCandidates {
		cands = append(cands, AmbiguousCandidate{
			DeviceID:   c.Node.DeviceID,
			NodeClass:  c.Node.NodeClass,
			OSPlatform: c.Node.OSPlatform,
		})
	}
	rawCands, marshalErr := json.Marshal(cands)
	if marshalErr != nil {
		return nil, newErr(ErrorCodeNodeAmbiguous, "multiple devices can handle "+capabilityID+"; specify device_id")
	}
	return nil, errorf(ErrorCodeNodeAmbiguous, "multiple devices can handle %s; specify device_id from %s", capabilityID, string(rawCands))
}

type DispatchRequest struct {
	OwnerID      string
	DeviceID     string
	NodeClass    string
	CapabilityID string
	Action       string
	Params       json.RawMessage
	PolicyMode   string
	IntentID     string
	SessionID    string
	TurnID       string
	PersonaID    string
	TaintedOut   bool
	TaintCheck   func(json.RawMessage) bool
}

func (s *Service) DispatchCommand(ctx context.Context, req *DispatchRequest) (CommandResultFrame, error) {
	if s == nil || req == nil {
		return CommandResultFrame{}, newErr(ErrorCodeInvalidArgument, "dispatch request is required")
	}
	if s.haltGate != nil {
		ownerID := strings.TrimSpace(req.OwnerID)
		if ownerID == "" {
			ownerID = "owner"
		}
		halted, err := s.haltGate.IsHalted(ctx, ownerID)
		if err != nil || halted {
			return CommandResultFrame{}, operation.NotPerformed(ErrorCodeCapabilityDisabled, newErr(ErrorCodeCapabilityDisabled, "node actuation blocked: owner constitution is halted"))
		}
	}
	start := s.clock()
	spec, _ := LookupCapability(req.CapabilityID)
	if nodeRec, found, nErr := s.store.GetNode(ctx, req.DeviceID); nErr == nil && found {
		if nodeRec.PanicHalted {
			return CommandResultFrame{}, operation.NotPerformed(ErrorCodeNodeHalted, errorf(ErrorCodeNodeHalted, "device %q is panic halted", req.DeviceID))
		}
		if !s.isOnline(&nodeRec) {
			return CommandResultFrame{}, operation.NotPerformed(ErrorCodeNodeOffline, newErr(ErrorCodeNodeOffline, "device is offline or heartbeat lease expired"))
		}
	}
	if s.transport == nil || !s.transport.IsDeviceOnline(req.DeviceID) {
		_, _ = s.store.RecordUsageLog(ctx, &UsageLogRecord{
			OwnerID:          req.OwnerID,
			DeviceID:         req.DeviceID,
			CapabilityID:     req.CapabilityID,
			Action:           req.Action,
			IntentID:         req.IntentID,
			SessionID:        req.SessionID,
			TurnID:           req.TurnID,
			PersonaID:        req.PersonaID,
			Status:           UsageStatusDeviceOffline,
			VisibleIndicator: spec.VisibleIndicator,
			SummaryRedacted:  "device offline before dispatch",
			CompletedAt:      formatUTCNano(s.clock()),
		})
		s.metrics.recordCommand(ctx, req.NodeClass, req.CapabilityID, UsageStatusDeviceOffline, s.clock().Sub(start))
		return CommandResultFrame{}, operation.NotPerformed(ErrorCodeNodeOffline, newErr(ErrorCodeNodeOffline, "device is offline or unreachable"))
	}

	commandID := newID("cmd_")
	intentID := strings.TrimSpace(req.IntentID)
	if intentID == "" {
		intentID = newID("int_")
	}
	timeout := time.Duration(s.cfg.CommandTimeout)
	if timeout <= 0 || timeout > MaxCommandLeaseTTL {
		timeout = 20 * time.Second
	}
	now := s.clock()
	params := req.Params
	if len(params) == 0 {
		params = json.RawMessage(`{}`)
	}
	cmdFrame := &CommandFrame{
		ProtocolVersion:  ProtocolVersionV1,
		IntentID:         intentID,
		CommandID:        commandID,
		DeviceID:         req.DeviceID,
		CapabilityID:     req.CapabilityID,
		Action:           req.Action,
		Params:           params,
		VisibleIndicator: spec.VisibleIndicator,
		PolicyMode:       req.PolicyMode,
		IssuedAt:         formatUTCNano(now),
		ExpiresAt:        formatUTCNano(now.Add(timeout)),
	}
	if s.signer == nil {
		return CommandResultFrame{}, operation.NotPerformed(ErrorCodeCapabilityUnavailable, newErr(ErrorCodeCapabilityUnavailable, "server signer is unavailable"))
	}
	if err := SignCommandLease(cmdFrame, s.signer.Sign); err != nil {
		return CommandResultFrame{}, operation.NotPerformed(ErrorCodeInvalidArgument, err)
	}
	payload, err := json.Marshal(cmdFrame)
	if err != nil {
		return CommandResultFrame{}, operation.NotPerformed(ErrorCodeInvalidArgument, fmt.Errorf("encode command frame: %w", err))
	}

	logID, _ := s.store.RecordUsageLog(ctx, &UsageLogRecord{
		OwnerID:          req.OwnerID,
		DeviceID:         req.DeviceID,
		CapabilityID:     req.CapabilityID,
		Action:           req.Action,
		IntentID:         intentID,
		SessionID:        req.SessionID,
		TurnID:           req.TurnID,
		PersonaID:        req.PersonaID,
		Status:           UsageStatusDispatched,
		VisibleIndicator: spec.VisibleIndicator,
		TaintedOutput:    req.TaintedOut,
		SummaryRedacted:  fmt.Sprintf("%s %s", req.CapabilityID, req.Action),
	})

	waiter := &inflightCommand{
		deviceID:     req.DeviceID,
		commandID:    commandID,
		intentID:     intentID,
		sessionID:    req.SessionID,
		capabilityID: req.CapabilityID,
		resultCh:     make(chan inflightOutcome, 1),
	}
	s.mu.Lock()
	s.inflight[commandID] = waiter
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.inflight, commandID)
		s.mu.Unlock()
	}()

	hubFrame := &turn.HubFrame{
		Stream:  turn.HubStreamNode,
		Type:    FrameNodeCmdV1,
		Payload: payload,
	}
	if sendErr := s.transport.SendToDevice(ctx, req.DeviceID, hubFrame); sendErr != nil {
		if logID != "" {
			_ = s.store.CompleteUsageLog(ctx, logID, UsageStatusDeviceOffline, req.TaintedOut, "send failed before dispatch", "")
		}
		s.metrics.recordCommand(ctx, req.NodeClass, req.CapabilityID, UsageStatusDeviceOffline, s.clock().Sub(start))
		return CommandResultFrame{}, operation.NotPerformed(ErrorCodeNodeOffline, newErr(ErrorCodeNodeOffline, "device is offline or unreachable"))
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case outcome := <-waiter.resultCh:
		if outcome.err != nil {
			if logID != "" {
				_ = s.store.CompleteUsageLog(ctx, logID, UsageStatusUnknown, req.TaintedOut, outcome.err.Error(), "")
			}
			s.metrics.recordCommand(ctx, req.NodeClass, req.CapabilityID, UsageStatusUnknown, s.clock().Sub(start))
			return CommandResultFrame{}, outcome.err
		}
		res := outcome.result
		switch res.Status {
		case "succeeded":
			tainted := req.TaintedOut
			if !tainted && req.TaintCheck != nil {
				tainted = req.TaintCheck(res.Data)
			}
			if logID != "" {
				_ = s.store.CompleteUsageLog(ctx, logID, UsageStatusSucceeded, tainted, "succeeded", res.ArtifactID)
			}
			s.metrics.recordCommand(ctx, req.NodeClass, req.CapabilityID, UsageStatusSucceeded, s.clock().Sub(start))
			return res, nil
		case "foreground_required":
			if logID != "" {
				_ = s.store.CompleteUsageLog(ctx, logID, UsageStatusDenied, req.TaintedOut, "foreground required", "")
			}
			s.metrics.recordCommand(ctx, req.NodeClass, req.CapabilityID, UsageStatusDenied, s.clock().Sub(start))
			return CommandResultFrame{}, operation.NotPerformed(ErrorCodeNodeNotInUse, newErr(ErrorCodeNodeNotInUse, "device app is not currently in use"))
		case "permission_revoked":
			if logID != "" {
				_ = s.store.CompleteUsageLog(ctx, logID, UsageStatusDenied, req.TaintedOut, "os permission revoked", "")
			}
			s.metrics.recordCommand(ctx, req.NodeClass, req.CapabilityID, UsageStatusDenied, s.clock().Sub(start))
			return CommandResultFrame{}, operation.NotPerformed(ErrorCodeOSPermissionRevoked, newErr(ErrorCodeOSPermissionRevoked, "OS permission was revoked on the device"))
		case "denied":
			if logID != "" {
				_ = s.store.CompleteUsageLog(ctx, logID, UsageStatusDenied, req.TaintedOut, res.ErrorMessage, "")
			}
			s.metrics.recordCommand(ctx, req.NodeClass, req.CapabilityID, UsageStatusDenied, s.clock().Sub(start))
			return CommandResultFrame{}, operation.NotPerformed(ErrorCodeCapabilityDisabled, newErr(ErrorCodeCapabilityDisabled, "device denied the command"))
		default:
			if logID != "" {
				_ = s.store.CompleteUsageLog(ctx, logID, UsageStatusFailed, req.TaintedOut, res.ErrorMessage, "")
			}
			s.metrics.recordCommand(ctx, req.NodeClass, req.CapabilityID, UsageStatusFailed, s.clock().Sub(start))
			msg := strings.TrimSpace(res.ErrorMessage)
			if msg == "" {
				msg = "device command failed"
			}
			return CommandResultFrame{}, newErr(ErrorCodeStorage, msg)
		}
	case <-timer.C:
		if logID != "" {
			_ = s.store.CompleteUsageLog(ctx, logID, UsageStatusUnknown, req.TaintedOut, "command timed out after dispatch", "")
		}
		s.metrics.recordCommand(ctx, req.NodeClass, req.CapabilityID, UsageStatusUnknown, s.clock().Sub(start))
		return CommandResultFrame{}, newErr(ErrorCodeOutcomeUnknown, "node command timed out after dispatch; outcome is unknown")
	case <-ctx.Done():
		if logID != "" {
			_ = s.store.CompleteUsageLog(ctx, logID, UsageStatusUnknown, req.TaintedOut, "context cancelled after dispatch", "")
		}
		s.metrics.recordCommand(ctx, req.NodeClass, req.CapabilityID, UsageStatusUnknown, s.clock().Sub(start))
		return CommandResultFrame{}, newErr(ErrorCodeOutcomeUnknown, "node command cancelled after dispatch; outcome is unknown")
	}
}

func (s *Service) resolveOwnedTargetDeviceID(ctx context.Context, dev *appdevice.Device, targetDeviceID, errMsg string) (string, error) {
	if dev == nil {
		return "", newErr(ErrorCodeInvalidArgument, "device is required")
	}
	t := strings.TrimSpace(targetDeviceID)
	if t == "" || t == dev.ID {
		return dev.ID, nil
	}
	if !dev.HasCapability(appdevice.CapabilityApprovals) {
		return "", newErr(ErrorCodeToolTierDenied, errMsg)
	}
	node, found, err := s.store.GetNode(ctx, t)
	if err != nil {
		return "", err
	}
	if !found || node.OwnerID != dev.OwnerID {
		return "", newErr(ErrorCodeNotFound, "device node not found")
	}
	return t, nil
}

func (s *Service) EnableCapabilityAppAPI(ctx context.Context, dev *appdevice.Device, targetDeviceID, capabilityID, policy string, cfgRaw json.RawMessage) (*EnableRequestRecord, *durable.ApprovalCard, error) {
	deviceID, err := s.resolveOwnedTargetDeviceID(ctx, dev, targetDeviceID, "managing another device requires approvals capability")
	if err != nil {
		return nil, nil, err
	}
	return s.store.CreateEnableRequest(ctx, deviceID, capabilityID, policy, cfgRaw, dev.OwnerID)
}

func (s *Service) DisableCapabilityAppAPI(ctx context.Context, dev *appdevice.Device, targetDeviceID, capabilityID string) (string, error) {
	deviceID, err := s.resolveOwnedTargetDeviceID(ctx, dev, targetDeviceID, "managing another device requires approvals capability")
	if err != nil {
		return "", err
	}
	if err := s.store.DisableCapability(ctx, deviceID, capabilityID); err != nil {
		return "", err
	}
	return deviceID, nil
}

func (s *Service) ListCapabilitiesAppAPI(ctx context.Context, dev *appdevice.Device, targetDeviceID string) (string, []CapabilityRecord, error) {
	deviceID, err := s.resolveOwnedTargetDeviceID(ctx, dev, targetDeviceID, "reading another device requires approvals capability")
	if err != nil {
		return "", nil, err
	}
	caps, err := s.store.ListCapabilities(ctx, deviceID)
	if err != nil {
		return "", nil, err
	}
	return deviceID, caps, nil
}

func (s *Service) ListAuditAppAPI(ctx context.Context, dev *appdevice.Device, deviceID, capabilityID string, limit int) ([]UsageLogRecord, error) {
	if dev == nil {
		return nil, newErr(ErrorCodeInvalidArgument, "device is required")
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}
	return s.store.ListUsageLogs(ctx, UsageLogFilter{
		OwnerID:      dev.OwnerID,
		DeviceID:     deviceID,
		CapabilityID: capabilityID,
		Limit:        limit,
	})
}

func (s *Service) AnonymizeMeetingUsageLogs(ctx context.Context, ownerID, meetingID string) error {
	if s == nil || s.store == nil {
		return newErr(ErrorCodeInvalidArgument, "nodes service is not initialized")
	}
	return s.store.AnonymizeMeetingUsageLogs(ctx, ownerID, meetingID)
}

func (s *Service) SweepExpiredLeases(ctx context.Context) int {
	if s == nil || s.store == nil {
		return 0
	}
	expired, err := s.store.ExpireStaleLeases(ctx)
	if err != nil {
		s.logger.WarnContext(ctx, "failed to sweep expired node leases", "component", "nodes", "error", err)
		return 0
	}
	for i := range expired {
		node := &expired[i]
		s.metrics.addOnline(ctx, node.NodeClass, -1)
		s.failInflightForDevice(node.DeviceID, "device heartbeat lease expired while command was in flight")
		s.broadcastPresence(ctx, node)
	}
	return len(expired)
}

func (s *Service) RunLeaseSweeper(ctx context.Context) {
	if s == nil || s.store == nil {
		return
	}
	interval := s.leaseSweepInterval
	if interval <= 0 {
		interval = DefaultLeaseSweepTick
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.SweepExpiredLeases(ctx)
		}
	}
}

func (s *Service) PanicDevice(ctx context.Context, ownerID, deviceID string) (NodeRecord, error) {
	if s == nil || s.store == nil {
		return NodeRecord{}, newErr(ErrorCodeInvalidArgument, "nodes service is not initialized")
	}
	node, found, err := s.store.GetNode(ctx, deviceID)
	if err != nil {
		return NodeRecord{}, err
	}
	if !found || node.OwnerID != strings.TrimSpace(ownerID) {
		return NodeRecord{}, newErr(ErrorCodeNotFound, "device node not found")
	}
	updated, err := s.store.SetPanicHalted(ctx, node.DeviceID, true)
	if err != nil {
		return NodeRecord{}, err
	}
	if s.transport != nil && s.transport.IsDeviceOnline(node.DeviceID) && s.signer != nil {
		now := s.clock()
		abortFrame := &AbortFrame{
			DeviceID:  node.DeviceID,
			Scope:     AbortScopeAll,
			IssuedAt:  formatUTCNano(now),
			ExpiresAt: formatUTCNano(now.Add(MaxCommandLeaseTTL)),
		}
		if err := SignAbortFrame(abortFrame, s.signer.Sign); err == nil {
			if payload, mErr := json.Marshal(abortFrame); mErr == nil {
				_ = s.transport.SendToDevice(ctx, node.DeviceID, &turn.HubFrame{
					Stream:  turn.HubStreamNode,
					Type:    FrameNodeAbort,
					Payload: payload,
				})
			}
		}
	}
	s.failInflightForDevice(node.DeviceID, "device halted by owner panic switch")
	if s.onDevicePanic != nil {
		s.onDevicePanic(ctx, node.OwnerID, node.DeviceID)
	}
	s.broadcastPresence(ctx, &updated)
	return updated, nil
}

func (s *Service) ResumeDevice(ctx context.Context, ownerID, deviceID string) (NodeRecord, error) {
	if s == nil || s.store == nil {
		return NodeRecord{}, newErr(ErrorCodeInvalidArgument, "nodes service is not initialized")
	}
	node, found, err := s.store.GetNode(ctx, deviceID)
	if err != nil {
		return NodeRecord{}, err
	}
	if !found || node.OwnerID != strings.TrimSpace(ownerID) {
		return NodeRecord{}, newErr(ErrorCodeNotFound, "device node not found")
	}
	updated, err := s.store.SetPanicHalted(ctx, node.DeviceID, false)
	if err != nil {
		return NodeRecord{}, err
	}
	s.PushPolicyUpdated(ctx, node.DeviceID, "resumed")
	s.broadcastPresence(ctx, &updated)
	return updated, nil
}

func (s *Service) ListTargets(ctx context.Context, ownerID string) ([]NodeTargetView, error) {
	if s == nil || s.store == nil {
		return nil, newErr(ErrorCodeInvalidArgument, "nodes service is not initialized")
	}
	allNodes, err := s.store.ListNodes(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	out := make([]NodeTargetView, 0, len(allNodes))
	for i := range allNodes {
		n := &allNodes[i]
		active, aErr := s.isDeviceActive(ctx, n.DeviceID)
		if aErr != nil || !active {
			continue
		}
		name := n.DeviceID
		if s.devices != nil {
			if dev, found, dErr := s.devices.GetDevice(ctx, n.DeviceID); dErr == nil && found && dev != nil && strings.TrimSpace(dev.Name) != "" {
				name = dev.Name
			}
		}
		caps, _ := s.store.ListCapabilities(ctx, n.DeviceID)
		approvedCaps := make([]string, 0, len(caps))
		manifestDrift := false
		for j := range caps {
			c := &caps[j]
			if c.ManifestDrift {
				manifestDrift = true
			}
			if c.OwnerEnabled && c.OSSupported && !c.ManifestDrift {
				approvedCaps = append(approvedCaps, c.CapabilityID)
			}
		}
		workspaces, _ := s.store.ListWorkspaces(ctx, n.DeviceID)
		if workspaces == nil {
			workspaces = []WorkspaceRecord{}
		}
		for j := range workspaces {
			if workspaces[j].ManifestDrift {
				manifestDrift = true
			}
		}
		meshStatus := ""
		if n.MeshNodeID != "" && s.meshStatusLookup != nil {
			meshStatus = s.meshStatusLookup(ctx, ownerID, n.MeshNodeID)
		}
		containment, containmentReason, containmentAt := containmentFromNode(n)
		out = append(out, NodeTargetView{
			DeviceID:             n.DeviceID,
			Name:                 name,
			DeviceRole:           n.DeviceRole,
			OSPlatform:           n.OSPlatform,
			Online:               s.isOnline(n) && n.Online,
			RemoteExecEnabled:    n.RemoteExecEnabled,
			PanicHalted:          n.PanicHalted,
			SandboxPosture:       sandboxPostureFromNode(n),
			Containment:          containment,
			ContainmentReason:    containmentReason,
			ContainmentAt:        containmentAt,
			ProtocolMajor:        protocolMajorFromNode(n),
			ManifestDrift:        manifestDrift,
			LastHeartbeatAt:      n.LastHeartbeatAt,
			MeshNodeID:           n.MeshNodeID,
			MeshStatus:           meshStatus,
			ApprovedCapabilities: approvedCaps,
			Workspaces:           workspaces,
		})
	}
	return out, nil
}

func (s *Service) ListTargetsAppAPI(ctx context.Context, dev *appdevice.Device) ([]NodeTargetView, error) {
	if dev == nil {
		return nil, newErr(ErrorCodeInvalidArgument, "device is required")
	}
	return s.ListTargets(ctx, dev.OwnerID)
}

func (s *Service) ApproveWorkspaceAppAPI(ctx context.Context, dev *appdevice.Device, targetDeviceID, alias string) (*WorkspaceRecord, *durable.ApprovalCard, error) {
	deviceID, err := s.resolveOwnedTargetDeviceID(ctx, dev, targetDeviceID, "managing another device requires approvals capability")
	if err != nil {
		return nil, nil, err
	}
	return s.store.CreateWorkspaceApprovalRequest(ctx, deviceID, alias, dev.OwnerID)
}

func (s *Service) DisableWorkspaceAppAPI(ctx context.Context, dev *appdevice.Device, targetDeviceID, alias string) (WorkspaceRecord, error) {
	deviceID, err := s.resolveOwnedTargetDeviceID(ctx, dev, targetDeviceID, "managing another device requires approvals capability")
	if err != nil {
		return WorkspaceRecord{}, err
	}
	return s.store.DisableWorkspace(ctx, deviceID, alias)
}

func (s *Service) PanicAppAPI(ctx context.Context, dev *appdevice.Device, targetDeviceID string) (NodeRecord, error) {
	deviceID, err := s.resolveOwnedTargetDeviceID(ctx, dev, targetDeviceID, "halting another device requires approvals capability")
	if err != nil {
		return NodeRecord{}, err
	}
	return s.PanicDevice(ctx, dev.OwnerID, deviceID)
}

func (s *Service) ResumeAppAPI(ctx context.Context, dev *appdevice.Device, targetDeviceID string) (NodeRecord, error) {
	deviceID, err := s.resolveOwnedTargetDeviceID(ctx, dev, targetDeviceID, "resuming another device requires approvals capability")
	if err != nil {
		return NodeRecord{}, err
	}
	return s.ResumeDevice(ctx, dev.OwnerID, deviceID)
}

func (s *Service) RunRetentionLoop(ctx context.Context) {
	if s == nil || s.store == nil {
		return
	}
	_ = s.store.ResetAllOnline(ctx)
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = s.store.PurgeExpired(ctx, time.Duration(s.cfg.AuditRetention))
		}
	}
}

func (s *Service) checkPersonaOwnerAudience(personaID string) error {
	if s.personaAudience == nil || strings.TrimSpace(personaID) == "" {
		return nil
	}
	if !s.personaAudience.IsOwnerAudience(personaID) {
		return operation.NewError(operation.ErrorCodeDenied, "device node capabilities are available only to owner personas")
	}
	return nil
}

func originatingDeviceFromReplyContext(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var payload struct {
		DeviceID string `json:"device_id"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return ""
	}
	return strings.TrimSpace(payload.DeviceID)
}

func validateDesktopActionParams(action *DesktopAction, params json.RawMessage) error {
	if action == nil || len(action.ArgsSchema) == 0 {
		return nil
	}
	var schema struct {
		Type                 string                    `json:"type"`
		Properties           map[string]map[string]any `json:"properties"`
		Required             []string                  `json:"required"`
		AdditionalProperties *bool                     `json:"additionalProperties"`
	}
	if err := json.Unmarshal(action.ArgsSchema, &schema); err != nil {
		return wrapErr(ErrorCodeInvalidArgument, "invalid desktop action args_schema", err)
	}
	if schema.Type != "" && schema.Type != "object" {
		return nil
	}
	var obj map[string]any
	if len(params) == 0 {
		obj = map[string]any{}
	} else if err := json.Unmarshal(params, &obj); err != nil {
		return newErr(ErrorCodeInvalidArgument, "desktop action params must be a JSON object")
	}
	for _, reqKey := range schema.Required {
		if _, ok := obj[reqKey]; !ok {
			return errorf(ErrorCodeInvalidArgument, "desktop action %q missing required parameter %q", action.ActionID, reqKey)
		}
	}
	if schema.AdditionalProperties != nil && !*schema.AdditionalProperties {
		for k := range obj {
			if _, ok := schema.Properties[k]; !ok {
				return errorf(ErrorCodeInvalidArgument, "desktop action %q does not accept parameter %q", action.ActionID, k)
			}
		}
	}
	for k, v := range obj {
		prop, ok := schema.Properties[k]
		if !ok {
			continue
		}
		if expectedType, ok := prop["type"].(string); ok {
			if !matchesJSONType(expectedType, v) {
				return errorf(ErrorCodeInvalidArgument, "desktop action %q parameter %q must be %s", action.ActionID, k, expectedType)
			}
		}
		if enumVals, ok := prop["enum"].([]any); ok && len(enumVals) > 0 {
			if !slices.Contains(enumVals, v) {
				return errorf(ErrorCodeInvalidArgument, "desktop action %q parameter %q is not in allowed enum", action.ActionID, k)
			}
		}
	}
	return nil
}

func matchesJSONType(expected string, v any) bool {
	switch expected {
	case "string":
		_, ok := v.(string)
		return ok
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "number":
		_, ok := v.(float64)
		return ok
	case "integer":
		f, ok := v.(float64)
		return ok && f == float64(int64(f))
	case "array":
		_, ok := v.([]any)
		return ok
	case "object":
		_, ok := v.(map[string]any)
		return ok
	default:
		return true
	}
}
