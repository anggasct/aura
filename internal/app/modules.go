package app

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	platformimagegen "github.com/anggasct/aura/internal/platform/imagegen"
	aurallm "github.com/anggasct/aura/internal/platform/llm"
	"io"
	"iter"
	"log/slog"
	"maps"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"go.opentelemetry.io/otel/metric"

	appconfig "github.com/anggasct/aura/internal/app/config"
	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/channels/discord"
	discordvoice "github.com/anggasct/aura/internal/channels/discord/voice"
	"github.com/anggasct/aura/internal/channels/email"
	"github.com/anggasct/aura/internal/channels/httpchat"
	"github.com/anggasct/aura/internal/channels/kit/access"
	"github.com/anggasct/aura/internal/channels/kit/approval"
	"github.com/anggasct/aura/internal/channels/kit/chatcommand"
	kitclarify "github.com/anggasct/aura/internal/channels/kit/clarify"
	"github.com/anggasct/aura/internal/channels/kit/media"
	"github.com/anggasct/aura/internal/channels/matrix"
	"github.com/anggasct/aura/internal/channels/slack"
	"github.com/anggasct/aura/internal/channels/telegram"
	"github.com/anggasct/aura/internal/channels/terminal"
	gatewaywebhook "github.com/anggasct/aura/internal/channels/webhook"
	"github.com/anggasct/aura/internal/modules/ambient"
	"github.com/anggasct/aura/internal/modules/archive"
	artifactsmod "github.com/anggasct/aura/internal/modules/artifacts"
	"github.com/anggasct/aura/internal/modules/attachments"
	"github.com/anggasct/aura/internal/modules/avatar"
	"github.com/anggasct/aura/internal/modules/broadcast"
	"github.com/anggasct/aura/internal/modules/browser"
	"github.com/anggasct/aura/internal/modules/browser/cdp"
	"github.com/anggasct/aura/internal/modules/browser/dist"
	"github.com/anggasct/aura/internal/modules/canvas"
	"github.com/anggasct/aura/internal/modules/child"
	"github.com/anggasct/aura/internal/modules/clarify"
	"github.com/anggasct/aura/internal/modules/codeexec"
	"github.com/anggasct/aura/internal/modules/codemode"
	"github.com/anggasct/aura/internal/modules/commandcenter"
	"github.com/anggasct/aura/internal/modules/compaction"
	"github.com/anggasct/aura/internal/modules/constitution"
	"github.com/anggasct/aura/internal/modules/desktop"
	"github.com/anggasct/aura/internal/modules/devices"
	"github.com/anggasct/aura/internal/modules/eval"
	benchmark "github.com/anggasct/aura/internal/modules/eval/benchmark"
	capabilityeval "github.com/anggasct/aura/internal/modules/eval/capability"
	personaeval "github.com/anggasct/aura/internal/modules/eval/persona"
	"github.com/anggasct/aura/internal/modules/federation"
	"github.com/anggasct/aura/internal/modules/fetch"
	"github.com/anggasct/aura/internal/modules/filesystem"
	"github.com/anggasct/aura/internal/modules/gittools"
	"github.com/anggasct/aura/internal/modules/goals"
	"github.com/anggasct/aura/internal/modules/handoff"
	imagegenmod "github.com/anggasct/aura/internal/modules/imagegen"
	"github.com/anggasct/aura/internal/modules/inbox"
	"github.com/anggasct/aura/internal/modules/knowledge"
	"github.com/anggasct/aura/internal/modules/limitation"
	"github.com/anggasct/aura/internal/modules/lsptools"
	"github.com/anggasct/aura/internal/modules/mcp"
	mcpserver "github.com/anggasct/aura/internal/modules/mcp/server"
	"github.com/anggasct/aura/internal/modules/meetings"
	"github.com/anggasct/aura/internal/modules/memory"
	memoryconsolidation "github.com/anggasct/aura/internal/modules/memory/consolidation"
	"github.com/anggasct/aura/internal/modules/mesh"
	"github.com/anggasct/aura/internal/modules/nodes"
	"github.com/anggasct/aura/internal/modules/plugin"
	"github.com/anggasct/aura/internal/modules/plugin/auth"
	"github.com/anggasct/aura/internal/modules/plugin/connector"
	"github.com/anggasct/aura/internal/modules/proactive"
	"github.com/anggasct/aura/internal/modules/profile"
	"github.com/anggasct/aura/internal/modules/purchases"
	"github.com/anggasct/aura/internal/modules/reviewer"
	"github.com/anggasct/aura/internal/modules/schedule"
	"github.com/anggasct/aura/internal/modules/search"
	"github.com/anggasct/aura/internal/modules/selfimprove"
	"github.com/anggasct/aura/internal/modules/shellexec"
	"github.com/anggasct/aura/internal/modules/skills"
	"github.com/anggasct/aura/internal/modules/smarthome"
	"github.com/anggasct/aura/internal/modules/staff"
	"github.com/anggasct/aura/internal/modules/talk"
	"github.com/anggasct/aura/internal/modules/telephony"
	"github.com/anggasct/aura/internal/modules/voice"
	"github.com/anggasct/aura/internal/modules/workflow"
	"github.com/anggasct/aura/internal/nodeclient"
	nodeclientdesktop "github.com/anggasct/aura/internal/nodeclient/desktop"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/appdevice"
	policyapproval "github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/command"
	cc "github.com/anggasct/aura/internal/platform/commandcenter"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/configkit"
	platformdelegation "github.com/anggasct/aura/internal/platform/delegation"
	"github.com/anggasct/aura/internal/platform/diagnostics"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/embedding"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/logging"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/multimodal"
	"github.com/anggasct/aura/internal/platform/multimodal/adapters/cascade"
	"github.com/anggasct/aura/internal/platform/multimodal/adapters/omniws"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/privacy"
	auraregistry "github.com/anggasct/aura/internal/platform/registry"
	"github.com/anggasct/aura/internal/platform/resilience"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/security"
	"github.com/anggasct/aura/internal/platform/selfupdate"
	"github.com/anggasct/aura/internal/platform/server"
	"github.com/anggasct/aura/internal/platform/speech"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/telemetry"
	platformtelephony "github.com/anggasct/aura/internal/platform/telephony"
	"github.com/anggasct/aura/internal/platform/telephony/adapters/twilio"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/toolbroker/ask"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/trigger"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
	runtimeengine "github.com/anggasct/aura/internal/platform/turn/engine"
	"github.com/anggasct/aura/internal/platform/turn/harness"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	turnops "github.com/anggasct/aura/internal/platform/turn/ops"
	runtimesessions "github.com/anggasct/aura/internal/platform/turn/sessions"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/usage"
	"github.com/anggasct/aura/internal/platform/vision"
	"github.com/anggasct/aura/internal/platform/wallclock"
	"github.com/anggasct/aura/internal/platform/workspace"
)

const (
	telegramWebhookDrainDivisor  = 2
	httpChatDrainDivisor         = 2
	conversationSessionSeparator = "~"
	knowledgeOwnerActionKind     = "kb.owner_action.v1"
	handoffReplyAuthorFallback   = "aura"
	legacyCronPrincipal          = "cron"
	retentionSweepInterval       = 24 * time.Hour
	erasureRunPoll               = 500 * time.Millisecond
	erasureRunBound              = 30 * time.Second
	judgeMaxOutputTokens         = 512
)

var (
	deliverText         = discord.DeliverText
	deliverTelegramText = telegram.DeliverText
	deliverEmailText    = email.DeliverText
)

type turnHookFunc func(ctx context.Context, req *turn.TurnRequest, events []turn.Event) error

func (f turnHookFunc) AfterTurn(ctx context.Context, req *turn.TurnRequest, events []turn.Event) error {
	return f(ctx, req, events)
}

func composeTurnHooks(hooks []turn.TurnHook) func(ctx context.Context, req *turn.TurnRequest, events []turn.Event) error {
	active := slices.DeleteFunc(slices.Clone(hooks), func(hook turn.TurnHook) bool { return hook == nil })
	switch len(active) {
	case 0:
		return nil
	case 1:
		return active[0].AfterTurn
	}
	return func(ctx context.Context, req *turn.TurnRequest, events []turn.Event) error {
		errs := make([]error, 0, len(active))
		for _, hook := range active {
			errs = append(errs, hook.AfterTurn(ctx, req, events))
		}
		return errors.Join(errs...)
	}
}

func composeOutcomeHooks(hooks []turn.OutcomeHook) func(ctx context.Context, req *turn.TurnRequest, outcome turn.Outcome, events []turn.Event) error {
	active := make([]turn.OutcomeHook, 0, len(hooks))
	for _, hook := range hooks {
		if hook != nil {
			active = append(active, hook)
		}
	}
	if len(active) == 0 {
		return nil
	}
	if len(active) == 1 {
		return active[0].AfterTurnOutcome
	}
	return func(ctx context.Context, req *turn.TurnRequest, outcome turn.Outcome, events []turn.Event) error {
		errs := make([]error, 0, len(active))
		for _, hook := range active {
			errs = append(errs, hook.AfterTurnOutcome(ctx, req, outcome, events))
		}
		return errors.Join(errs...)
	}
}

type moduleParts struct {
	skillRenderer    runtimeengine.SkillRenderer
	skills           command.Skills
	memoryMod        *memory.Module
	knowledgeMod     *knowledge.Module
	stage1ProfileCon *stage1ProfileConsolidatorHolder
}

func (b *build) buildModules(ctx context.Context) error {
	steps := []func(context.Context) error{
		b.buildBuiltinTools,
		b.buildCompaction,
		b.buildMemory,
		b.buildProfile,
		b.buildSkills,
		b.buildKnowledge,
		b.buildInterpreter,
		b.buildCodeMode,
		b.buildLimitation,
		b.buildServerWorkflows,
		b.buildServerChildren,
		b.buildServerCommandCenter,
		b.buildServerStaff,
		b.buildPersonaEval,
		b.buildGoalsContext,
	}
	for _, step := range steps {
		if err := step(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (b *build) buildCompaction(ctx context.Context) error {
	if b.ledger != nil {
		b.execOpts = append(b.execOpts, harness.WithBudgetSnapshotReader(usageBudgetSnapshotAdapter{ledger: b.ledger}))
	}
	highWaterRatio := compaction.Default().HighWaterRatio
	if b.cfg.Context != nil && b.cfg.Context.HighWaterRatio > 0 && b.cfg.Context.HighWaterRatio < 1 {
		highWaterRatio = b.cfg.Context.HighWaterRatio
	}
	compactEnabled := b.cfg.Context != nil && b.cfg.Context.Enabled
	b.execOpts = append(b.execOpts, harness.WithContextBudgetPolicy(highWaterRatio, compactEnabled))
	microCfg := compaction.Default().MicroCompact
	if b.cfg.Context != nil {
		microCfg = b.cfg.Context.MicroCompact
	}
	if microCfg.Enabled {
		mc, merr := compaction.NewMicroCompactor(microCfg, nil)
		if merr != nil {
			return merr
		}
		var spiller compaction.ArtifactSpiller
		if b.artifacts != nil {
			spiller = artifactSpillerAdapter{artifacts: b.artifacts}
		}
		b.microCompactor = microCompactorAdapter{mc: mc, spiller: spiller}
		b.execOpts = append(b.execOpts, harness.WithMicroCompactor(b.microCompactor))
	}
	if !compactEnabled {
		return nil
	}
	store, err := compaction.NewIndexedEventSummaryStore(turnstore.NewEventKindReader(b.db), b.events)
	if err != nil {
		return err
	}
	mod, err := compaction.New(ctx, &compaction.ModuleDeps{
		Config:      *b.cfg.Context,
		Models:      budgetedSourceOrNil(b.budgetedModels()),
		ModelConfig: b.cfg.Models,
		ModelRoutes: b.cfg.ModelRoutes,
		Store:       store,
		Events:      b.sessions,
		Logger:      b.logger,
	})
	if err != nil {
		return err
	}
	b.compaction = mod
	b.execOpts = append(b.execOpts, harness.WithHistoryCompactor(compactionAdapter{mod: mod}))
	if b.onServer() && b.cfg.Context.Enabled && b.cfg.Context.AutoCompact.Enabled {
		if err := b.group.Add(server.Background("compaction_auto", func(runCtx context.Context) {
			_ = mod.Run(runCtx)
		})); err != nil {
			return err
		}
		b.outcomeHooks = append(b.outcomeHooks, mod)
	}
	return nil
}

type usageBudgetSnapshotAdapter struct {
	ledger *usage.Ledger
}

func (a usageBudgetSnapshotAdapter) BudgetSnapshot(ctx context.Context) (harness.BudgetSnapshot, error) {
	if a.ledger == nil {
		return harness.BudgetSnapshot{}, nil
	}
	st, err := a.ledger.Status(ctx)
	if err != nil {
		return harness.BudgetSnapshot{}, err
	}
	if st == nil {
		return harness.BudgetSnapshot{}, nil
	}
	snap := harness.BudgetSnapshot{
		DailyCapMicros:   st.DailyCapMicros,
		MonthlyCapMicros: st.MonthlyCapMicros,
	}
	if rem := st.DayRemainingMicros(); rem != nil {
		snap.DailyRemainingMicros = *rem
	}
	if rem := st.MonthRemainingMicros(); rem != nil {
		snap.MonthlyRemainingMicros = *rem
	}
	return snap, nil
}

type sessionCompactorAdapter struct {
	mod *compaction.Module
}

func sessionCompactorOrNil(mod *compaction.Module) turnops.SessionCompactor {
	if mod == nil {
		return nil
	}
	return sessionCompactorAdapter{mod: mod}
}

func (a sessionCompactorAdapter) CompactSession(ctx context.Context, req turnops.CompactRequest) (*turnops.CompactReport, error) {
	if a.mod == nil {
		return &turnops.CompactReport{
			SessionID: req.SessionID,
			Compacted: false,
			Reason:    "compaction_disabled",
		}, nil
	}
	var onProgress func(compaction.Progress)
	if req.OnProgress != nil {
		onProgress = func(p compaction.Progress) {
			req.OnProgress(turnops.CompactProgress{
				Phase:           p.Phase,
				TotalChunks:     p.TotalChunks,
				CompletedChunks: p.CompletedChunks,
				CachedChunks:    p.CachedChunks,
				FailedChunks:    p.FailedChunks,
				BeforeTokens:    p.BeforeTokens,
				AfterTokens:     p.AfterTokens,
			})
		}
	}
	res, err := a.mod.CompactSession(ctx, compaction.ProactiveCompactRequest{
		SessionID:       req.SessionID,
		ExcludeTurnID:   req.ExcludeTurnID,
		KeepRecentTurns: req.KeepRecentTurns,
		OnProgress:      onProgress,
	})
	if err != nil {
		if fault.HasCode(err, compaction.ErrorCodeSessionNotFound) {
			return nil, fault.New(turnstore.ErrorCodeSessionNotFound, "session not found")
		}
		if fault.HasCode(err, compaction.ErrorCodeInvalidArgument) {
			return nil, fault.Wrap(turnops.ErrorCodeInvalidArgument, "invalid compaction request", err)
		}
		return nil, err
	}
	return &turnops.CompactReport{
		SessionID:              res.SessionID,
		Compacted:              res.Compacted,
		BeforeTokens:           res.BeforeTokens,
		AfterTokens:            res.AfterTokens,
		SummariesWritten:       res.SummariesWritten,
		CoveredThroughSequence: res.CoveredThroughSequence,
		Degraded:               res.Degraded,
		Reason:                 res.Reason,
	}, nil
}

type compactionAdapter struct {
	mod *compaction.Module
}

type artifactSessionAccess struct {
	db       *sql.DB
	sessions turnstore.SessionService
}

func (a artifactSessionAccess) SessionOwner(ctx context.Context, sessionID string) (string, error) {
	sess, err := a.sessions.Get(ctx, sessionID)
	if err != nil {
		return "", err
	}
	return sess.OwnerID, nil
}

func (a artifactSessionAccess) IsAncestorSession(ctx context.Context, sessionID, candidateAncestorID string) (bool, error) {
	segments, err := turnstore.ResolveLineage(ctx, a.db, sessionID)
	if err != nil {
		return false, err
	}
	for i := range segments {
		if segments[i].SessionID == candidateAncestorID {
			return true, nil
		}
	}
	return false, nil
}

type artifactSpillerAdapter struct {
	artifacts storage.ArtifactStore
}

func (a artifactSpillerAdapter) SpillToolOutput(ctx context.Context, sessionID, toolName, callID string, payload []byte, untrusted bool) (artifactID, digest string, err error) {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", "", err
	}
	id := "art_" + hex.EncodeToString(raw[:])
	metaBytes, err := json.Marshal(struct {
		Kind      string `json:"kind"`
		ToolName  string `json:"tool_name"`
		RequestID string `json:"request_id"`
		Untrusted bool   `json:"untrusted"`
		SizeBytes int64  `json:"size_bytes"`
	}{
		Kind:      "tool_output",
		ToolName:  toolName,
		RequestID: callID,
		Untrusted: untrusted,
		SizeBytes: int64(len(payload)),
	})
	if err != nil {
		return "", "", err
	}
	ref, err := a.artifacts.Put(ctx, bytes.NewReader(payload), &storage.ArtifactMetadata{
		ID:        id,
		SessionID: sessionID,
		Filename:  toolName + "-" + callID + ".json",
		MediaType: "application/json",
		Metadata:  metaBytes,
	})
	if err != nil {
		return "", "", err
	}
	return ref.ID, ref.BlobDigest, nil
}

type microCompactorAdapter struct {
	mc      *compaction.MicroCompactor
	spiller compaction.ArtifactSpiller
}

func toCompactionMicroState(s *harness.MicroCompactState) *compaction.MicroCompactState {
	if s == nil {
		return &compaction.MicroCompactState{}
	}
	out := &compaction.MicroCompactState{
		MaskedThroughStep: s.MaskedThroughStep,
	}
	if len(s.SpilledArtifacts) > 0 {
		out.SpilledArtifacts = make(map[string]compaction.SpillRecord, len(s.SpilledArtifacts))
		for k, v := range s.SpilledArtifacts {
			out.SpilledArtifacts[k] = compaction.SpillRecord{
				ArtifactID: v.ArtifactID,
				SHA256:     v.SHA256,
			}
		}
	}
	return out
}

func fromCompactionMicroState(s *compaction.MicroCompactState) *harness.MicroCompactState {
	if s == nil {
		return &harness.MicroCompactState{}
	}
	out := &harness.MicroCompactState{
		MaskedThroughStep: s.MaskedThroughStep,
	}
	if len(s.SpilledArtifacts) > 0 {
		out.SpilledArtifacts = make(map[string]harness.MicroCompactSpillRecord, len(s.SpilledArtifacts))
		for k, v := range s.SpilledArtifacts {
			out.SpilledArtifacts[k] = harness.MicroCompactSpillRecord{
				ArtifactID: v.ArtifactID,
				SHA256:     v.SHA256,
			}
		}
	}
	return out
}

func (a microCompactorAdapter) ShouldAdvance(req *harness.MicroCompactRequest) (advance bool, reason string, err error) {
	if a.mc == nil || req == nil {
		return false, "", nil
	}
	return a.mc.ShouldAdvance(&compaction.MicroCompactInput{
		SessionID:           req.SessionID,
		TurnStartContentIdx: req.TurnStartContentIdx,
		SystemText:          req.SystemText,
		ToolText:            req.ToolText,
		EffectiveBudget:     req.EffectiveBudget,
		Contents:            req.Contents,
		State:               toCompactionMicroState(req.State),
		Spiller:             a.spiller,
	})
}

func (a microCompactorAdapter) MicroCompact(ctx context.Context, req *harness.MicroCompactRequest) (*harness.MicroCompactResult, error) {
	if a.mc == nil || req == nil {
		return &harness.MicroCompactResult{}, nil
	}
	res, err := a.mc.Apply(ctx, &compaction.MicroCompactInput{
		SessionID:           req.SessionID,
		TurnStartContentIdx: req.TurnStartContentIdx,
		SystemText:          req.SystemText,
		ToolText:            req.ToolText,
		EffectiveBudget:     req.EffectiveBudget,
		Contents:            req.Contents,
		State:               toCompactionMicroState(req.State),
		Spiller:             a.spiller,
	})
	if err != nil {
		return nil, err
	}
	return &harness.MicroCompactResult{
		Contents:     res.Contents,
		State:        fromCompactionMicroState(res.State),
		Advanced:     res.Advanced,
		Trigger:      res.Trigger,
		MaskedParts:  res.MaskedParts,
		SavedBytes:   res.SavedBytes,
		NewWatermark: res.NewWatermark,
	}, nil
}

func (a compactionAdapter) Compact(ctx context.Context, req *harness.CompactionRequest) (*harness.CompactionResult, error) {
	if a.mod == nil || req == nil {
		return nil, fault.New(turn.ErrorCodeInvalidArgument, "compaction request and module must not be nil")
	}
	out, err := a.mod.Compact(ctx, &compaction.CompactInput{
		SessionID:    req.SessionID,
		TurnID:       req.TurnID,
		InvocationID: req.InvocationID,
		Capability: compaction.Capability{
			ID:            req.Capability.ID,
			ContextTokens: req.Capability.ContextTokens,
			Tokenizer:     req.Capability.Tokenizer,
		},
		SystemText:      req.SystemText,
		ToolText:        req.ToolText,
		MaxOutputTokens: req.MaxOutputTokens,
		PriorEvents:     req.PriorEvents,
		CurrentEvents:   req.CurrentEvents,
	})
	if err != nil {
		if fault.HasCode(err, compaction.ErrorCodeBudgetExceeded) {
			return nil, fault.Wrap(turn.ErrorCodeContextBudgetExceeded, "context budget exceeded", err)
		}
		return nil, err
	}
	items := make([]harness.CompactionItem, 0, len(out.Items))
	for i := range out.Items {
		src := &out.Items[i]
		var projections []harness.CompactionToolProjection
		if len(src.Projections) > 0 {
			projections = make([]harness.CompactionToolProjection, 0, len(src.Projections))
			for j := range src.Projections {
				p := &src.Projections[j]
				projections = append(projections, harness.CompactionToolProjection{
					PartIndex:   p.PartIndex,
					Digest:      p.Projection.Digest,
					Bytes:       p.Projection.Bytes,
					Excerpt:     p.Projection.Excerpt,
					RefSequence: p.Projection.RefSequence,
					MediaType:   p.Projection.MediaType,
				})
			}
		}
		items = append(items, harness.CompactionItem{
			Kind:        src.Kind,
			Sequence:    src.Sequence,
			Projections: projections,
			SummaryID:   src.SummaryID,
			SummaryText: src.SummaryText,
		})
	}
	return &harness.CompactionResult{
		Items:      items,
		Compacted:  out.Compacted,
		UsedTokens: out.UsedTokens,
		Effective:  out.Effective,
	}, nil
}

func (b *build) buildBuiltinTools(ctx context.Context) error {
	if b.broker == nil || b.cfg.Tools == nil {
		return nil
	}
	toolsCfg := b.cfg.Tools
	var unconfinedFunc func(context.Context, principal.Class, turn.Origin) bool
	if b.securityPolicy != nil {
		unconfinedFunc = b.securityPolicy.UnconfinedFor
	}
	shellMod, err := shellexec.New(&shellexec.Deps{
		Config:           toolsCfg.Exec,
		TaintTracker:     b.workspaceTracker,
		DB:               b.db,
		Vault:            b.sharedSecretVault(),
		Logger:           b.logger,
		EnableBackground: b.onServer(),
		Now:              b.clock.Now,
		Unconfined:       unconfinedFunc,
	})
	if err != nil {
		return err
	}
	b.shellMod = shellMod
	if err := b.registerModule("shellexec", shellMod); err != nil {
		return err
	}
	var visionIngester filesystem.VisionIngester
	if svc := b.sharedVisionService(); svc != nil {
		visionIngester = svc
	}
	var artifactOpener filesystem.SessionArtifactOpener
	if b.artifacts != nil {
		artifactOpener = sessionArtifactOpener{store: b.artifacts}
	}
	fsMod, err := filesystem.New(&filesystem.Deps{
		TaintTracker: b.workspaceTracker,
		Vision:       visionIngester,
		Artifacts:    artifactOpener,
		Unconfined:   unconfinedFunc,
	})
	if err != nil {
		return err
	}
	if err := b.registerModule("filesystem", fsMod); err != nil {
		return err
	}
	if b.artifacts != nil && b.db != nil && b.sessions != nil {
		artMod, err := artifactsmod.New(&artifactsmod.Deps{
			Artifacts: b.artifacts,
			Access:    artifactSessionAccess{db: b.db, sessions: b.sessions},
			Observe:   b.wiring.observeArtifactInspect,
		})
		if err != nil {
			return err
		}
		if err := b.registerModule("artifacts", artMod); err != nil {
			return err
		}
	}
	if toolsCfg.Git != nil && toolsCfg.Git.Enabled {
		gitMod, err := gittools.New(&gittools.Deps{
			Config:       toolsCfg.Git,
			TaintTracker: b.workspaceTracker,
			Vault:        b.sharedSecretVault(),
			Resolver:     nil,
			Logger:       b.logger,
			Unconfined:   unconfinedFunc,
		})
		if err != nil {
			return err
		}
		if err := b.registerModule("gittools", gitMod); err != nil {
			return err
		}
	}
	if b.cfg.LSP.Enabled {
		lspMod, err := lsptools.New(ctx, &lsptools.ManagerOptions{
			Config:     b.cfg.LSP,
			Vault:      b.sharedSecretVault(),
			Now:        b.clock.Now,
			Unconfined: unconfinedFunc,
		})
		if err != nil {
			return err
		}
		if err := b.registerModule("lsptools", lspMod); err != nil {
			_ = lspMod.Close()
			return err
		}
	}
	fetchMod, err := fetch.New(&fetch.Deps{
		Config: &toolsCfg.Fetch,
	})
	if err != nil {
		return err
	}
	if err := b.registerModule("fetch", fetchMod); err != nil {
		return err
	}
	searchRecorder, err := telemetry.NewSearchRecorder(b.meters())
	if err != nil {
		return err
	}
	searchMod, err := search.New(&search.Deps{
		Config:       &toolsCfg.WebSearch,
		Timeout:      time.Duration(toolsCfg.Fetch.Timeout),
		MaxBodyBytes: toolsCfg.Fetch.MaxDecodedBytes,
		Logger:       b.logger,
		Telemetry:    searchRecorder,
		Now:          b.clock.Now,
	})
	if err != nil {
		return err
	}
	return b.registerModule("search", searchMod)
}

type sessionArtifactOpener struct {
	store storage.ArtifactStore
}

func (o sessionArtifactOpener) OpenForSession(ctx context.Context, sessionID, refID string) (io.ReadCloser, string, error) {
	if o.store == nil || strings.TrimSpace(sessionID) == "" || strings.TrimSpace(refID) == "" {
		return nil, "", vision.Errorf(vision.ErrorCodeVisionArtifactUnavailable, "artifact is not available in this session")
	}
	stream, meta, err := o.store.Open(ctx, refID)
	if err != nil {
		return nil, "", vision.Errorf(vision.ErrorCodeVisionArtifactUnavailable, "artifact is not available in this session")
	}
	if meta.SessionID != sessionID {
		_ = stream.Close()
		return nil, "", vision.Errorf(vision.ErrorCodeVisionArtifactUnavailable, "artifact is not available in this session")
	}
	return stream, meta.Filename, nil
}

func (b *build) buildServerWorkflows(ctx context.Context) error {
	if !b.onServer() {
		return nil
	}
	return b.buildWorkflows(ctx, true)
}

func (b *build) buildServerChildren(_ context.Context) error {
	if !b.onServer() || !operationGroupEnabled(b.cfg, child.GroupName) {
		return nil
	}
	runtime, err := b.durableRuntime()
	if err != nil {
		return err
	}
	var personas child.PersonaKnowledge
	if b.registry != nil {
		personas = auraagent.RegistryPersonas{Registry: b.registry}
	}
	var extraChildTools []string
	if operationGroupEnabled(b.cfg, staff.GroupName) {
		extraChildTools = []string{staff.AskCoordinatorToolName}
	}
	var unconfinedFunc child.UnconfinedFunc
	if b.securityPolicy != nil {
		unconfinedFunc = b.securityPolicy.UnconfinedFor
	}
	exposeDirectChildTools := !operationGroupEnabled(b.cfg, staff.GroupName)
	childMod, err := child.New(&child.ModuleDeps{
		DB:                b.db,
		Config:            b.cfg.Children,
		Sessions:          b.sessions,
		Events:            b.events,
		Runtime:           runtime,
		TaintReader:       turnstore.NewTaintReader(b.db),
		AgentTools:        childAgentToolResolver{registry: b.registry, broker: b.broker},
		ExtraChildTools:   extraChildTools,
		Vault:             b.sharedSecretVault(),
		Logger:            b.logger,
		Prices:            b.prices,
		Currency:          b.cfg.Usage.Currency,
		Personas:          personas,
		ModelName:         b.primaryModel(),
		ResolveModel:      childModelResolverLive(b.registry, b.liveCfg, b.cfg),
		Worktrees:         b.childWorktreeManager(),
		Checkpoints:       b.checkpoints,
		Tracker:           b.workspaceTracker,
		MergeGuard:        staffMergeGuardHolder{build: b},
		PrivacyGuard:      staffPrivacyResolver{build: b},
		Unconfined:        unconfinedFunc,
		ExposeDirectTools: &exposeDirectChildTools,
	})
	if err != nil {
		return err
	}
	b.childMod = childMod
	return b.registerModule("child", childMod)
}

func (b *build) buildServerCommandCenter(_ context.Context) error {
	if !b.onServer() || !operationGroupEnabled(b.cfg, commandcenter.GroupName) {
		return nil
	}
	runtime, err := b.durableRuntime()
	if err != nil {
		return err
	}
	var launcher commandcenter.WorkerLauncher
	if b.childMod != nil {
		svc, err := child.NewService(b.childMod.Registry())
		if err != nil {
			return err
		}
		durableLauncher, err := child.AdaptRuntime(runtime)
		if err != nil {
			return err
		}
		starter, err := child.NewStarter(svc, durableLauncher, nil)
		if err != nil {
			return err
		}
		canceller, err := child.NewDurableCanceller(runtime)
		if err != nil {
			return err
		}
		var extraChildTools []string
		if operationGroupEnabled(b.cfg, staff.GroupName) {
			extraChildTools = []string{staff.AskCoordinatorToolName}
		}
		var unconfinedFunc child.UnconfinedFunc
		if b.securityPolicy != nil {
			unconfinedFunc = b.securityPolicy.UnconfinedFor
		}
		launcher = &childCommandCenterLauncher{
			childMod:        b.childMod,
			childStore:      b.childMod.Store(),
			starter:         starter,
			canceller:       canceller,
			taintReader:     turnstore.NewTaintReader(b.db),
			vault:           b.sharedSecretVault(),
			extraChildTools: extraChildTools,
			cfg:             b.cfg.Children,
			worktrees:       b.childWorktreeManager(),
			unconfined:      unconfinedFunc,
		}
	}
	var activeCaps []string
	if b.result != nil {
		activeCaps = b.result.CapabilityReport.Active()
	}
	var observer commandcenter.VerificationObserver
	if b.limitationMod != nil {
		observer = commandCenterVerificationObserver{limitation: b.limitationMod}
	}
	mod, err := commandcenter.New(&commandcenter.ModuleDeps{
		Config:                 b.cfg.CommandCenter,
		DB:                     b.db,
		Launcher:               launcher,
		Wakeups:                &commandCenterWakeupAdmitter{build: b},
		ClarificationCanceller: newCommandCenterClarificationCanceller(b.db, runtime),
		LiveChecker:            newCommandCenterLiveChecker(b.db),
		Inspector:              commandCenterToolInspector{broker: b.broker, activeCapabilities: activeCaps},
		Observer:               observer,
		AgentTools:             childAgentToolResolver{registry: b.registry, broker: b.broker},
		Vault:                  b.sharedSecretVault(),
		Logger:                 b.logger,
	})
	if err != nil {
		return err
	}
	b.commandCenterMod = mod
	return b.registerModule("commandcenter", mod)
}

func (b *build) buildServerStaff(_ context.Context) error {
	if !b.onServer() || !operationGroupEnabled(b.cfg, staff.GroupName) || b.childMod == nil {
		return nil
	}
	runtime, err := b.durableRuntime()
	if err != nil {
		return err
	}
	svc, err := child.NewService(b.childMod.Registry())
	if err != nil {
		return err
	}
	durableLauncher, err := child.AdaptRuntime(runtime)
	if err != nil {
		return err
	}
	starter, err := child.NewStarter(svc, durableLauncher, nil)
	if err != nil {
		return err
	}
	canceller, err := child.NewDurableCanceller(runtime)
	if err != nil {
		return err
	}
	vault := b.sharedSecretVault()
	var unconfinedFunc child.UnconfinedFunc
	if b.securityPolicy != nil {
		unconfinedFunc = b.securityPolicy.UnconfinedFor
	}
	backend := &staffDelegationBackend{
		childMod:        b.childMod,
		childStore:      b.childMod.Store(),
		starter:         starter,
		canceller:       canceller,
		taintReader:     turnstore.NewTaintReader(b.db),
		vault:           vault,
		extraChildTools: []string{staff.AskCoordinatorToolName},
		cfg:             b.cfg.Children,
		worktrees:       b.childWorktreeManager(),
		unconfined:      unconfinedFunc,
	}
	catalog := staffSpecialistCatalog{
		registry:     b.registry,
		toolResolver: childAgentToolResolver{registry: b.registry, broker: b.broker},
	}
	admitter := &staffWakeupAdmitter{build: b}
	privacyRes := staffPrivacyResolver{build: b}
	mod, err := staff.New(&staff.ModuleDeps{
		DB:            b.db,
		Config:        b.cfg.Staff,
		Catalog:       catalog,
		Backend:       backend,
		Signals:       staffSignalSender{runtime: runtime},
		Admitter:      admitter,
		GroupAdmitter: admitter,
		Privacy:       privacyRes,
		UsageCaps:     staffUsageGroupCapAdapter{ledger: b.ledger},
		ToolInspector: staffToolActivityInspector{sessions: b.sessions, broker: b.broker},
		Approvals:     staffApprovalInspector{store: durablesqlite.NewApprovalCardStore(b.db)},
		CheckObserver: staffCheckLimitationObserver{limitation: b.limitationMod},
		TaintReader:   turnstore.NewTaintReader(b.db),
		Secrets:       staticVaultSecretSource{vault: vault},
		Logger:        b.logger,
	})
	if err != nil {
		return err
	}
	b.staffMod = mod
	if cp := mod.ContextProvider(); cp != nil {
		b.execOpts = append(b.execOpts, harness.WithContextProvider(cp))
	}
	return b.registerModule("staff", mod)
}

type emptySecretScreen struct{}

func (emptySecretScreen) Contains(string) bool { return false }

type staticVaultSecretSource struct {
	vault *secret.Vault
}

func (s staticVaultSecretSource) Snapshot(context.Context) (secret.Screen, error) {
	if s.vault == nil {
		return emptySecretScreen{}, nil
	}
	return s.vault, nil
}

type staffSignalSender struct {
	runtime durable.Runtime
}

func (s staffSignalSender) Signal(ctx context.Context, runKey, signalName string, payload []byte) error {
	if s.runtime == nil {
		return staff.Errorf(staff.ErrorCodeUnavailable, "durable runtime is unavailable")
	}
	return s.runtime.Signal(ctx, durable.RunRef{Key: strings.TrimSpace(runKey)}, strings.TrimSpace(signalName), payload)
}

type staffSpecialistCatalog struct {
	registry     *auraagent.Registry
	toolResolver childAgentToolResolver
}

func (c staffSpecialistCatalog) toInfo(def *auraagent.Definition) staff.SpecialistInfo {
	if def == nil {
		return staff.SpecialistInfo{}
	}
	var toolNames []string
	if c.registry != nil {
		if eff, ok := c.toolResolver.EffectiveOwnerTools(def.ID); ok {
			toolNames = eff
		}
	}
	if toolNames == nil {
		for _, name := range def.Tools {
			if tools.IsOperationEntry(name) {
				continue
			}
			toolNames = append(toolNames, name)
		}
	}
	return staff.SpecialistInfo{
		ID:                  def.ID,
		Name:                def.Name,
		Description:         def.Description,
		RoutingTags:         slices.Clone(def.RoutingTags),
		MemoryScope:         def.MemoryScope,
		Tools:               toolNames,
		DefaultBudgetTokens: def.Limits.DefaultBudgetTokens,
	}
}

func (c staffSpecialistCatalog) SpecialistsFor(coordinatorID string) []staff.SpecialistInfo {
	if c.registry == nil {
		return nil
	}
	defs := c.registry.SpecialistsFor(coordinatorID)
	out := make([]staff.SpecialistInfo, 0, len(defs))
	for i := range defs {
		out = append(out, c.toInfo(&defs[i]))
	}
	return out
}

func (c staffSpecialistCatalog) ResolveSpecialist(coordinatorID string, requiredTags []string, preferID *string) (staff.SpecialistInfo, error) {
	if c.registry == nil {
		return staff.SpecialistInfo{}, staff.Errorf(staff.ErrorCodeUnavailable, "agent registry is unavailable")
	}
	def, err := c.registry.ResolveSpecialist(coordinatorID, requiredTags, preferID)
	if err != nil {
		return staff.SpecialistInfo{}, err
	}
	return c.toInfo(&def), nil
}

func (c staffSpecialistCatalog) Lookup(agentID string) (staff.SpecialistInfo, bool) {
	if c.registry == nil {
		return staff.SpecialistInfo{}, false
	}
	def, ok := c.registry.Lookup(agentID)
	if !ok {
		return staff.SpecialistInfo{}, false
	}
	return c.toInfo(&def), true
}

func (c staffSpecialistCatalog) EffectiveDelegatedTools(parentAgentID, targetAgentID string) ([]string, bool) {
	return c.toolResolver.EffectiveDelegatedTools(parentAgentID, targetAgentID)
}

type staffWakeupAdmitter struct {
	build *build
}

func (a *staffWakeupAdmitter) AdmitClarificationWakeup(ctx context.Context, req *staff.ClarificationWakeup) error {
	if a == nil || a.build == nil || a.build.engine == nil || req == nil {
		return staff.Errorf(staff.ErrorCodeUnavailable, "staff wakeup admitter is not configured")
	}
	ownerID := principal.OwnerID
	if a.build.sessions != nil && strings.TrimSpace(req.ParentSessionID) != "" {
		if sess, err := a.build.sessions.Get(ctx, strings.TrimSpace(req.ParentSessionID)); err == nil && strings.TrimSpace(sess.OwnerID) != "" {
			ownerID = strings.TrimSpace(sess.OwnerID)
		}
	}
	turnReq := &turn.TurnRequest{
		SessionID:        req.ParentSessionID,
		PrincipalID:      ownerID,
		PrincipalClass:   principal.ClassOwner,
		Origin:           req.ParentOrigin,
		Parts:            []runtimeingress.InputPart{{Text: req.Body}},
		ReplyContext:     req.ParentReplyCtx,
		IdempotencyKey:   "staff-clarify:" + req.TokenID,
		AgentID:          req.ParentAgentID,
		WakeupDepth:      req.WakeupDepth,
		InputTainted:     req.InputTainted,
		InputTaintSource: req.InputTaintSource,
		Wakeup: &turn.WakeupMeta{
			Source:         turn.WakeupSourceStaffClarification,
			ChildID:        req.ChildID,
			SpecialistID:   req.SpecialistID,
			SpecialistName: req.SpecialistName,
			TokenID:        req.TokenID,
		},
	}
	_, err := a.build.engine.Admit(ctx, turnReq)
	return err
}

func (a *staffWakeupAdmitter) AdmitGroupWakeup(ctx context.Context, req *staff.GroupWakeup) error {
	if a == nil || a.build == nil || a.build.engine == nil || req == nil {
		return staff.Errorf(staff.ErrorCodeUnavailable, "staff group wakeup admitter is not configured")
	}
	ownerID := principal.OwnerID
	if a.build.sessions != nil && strings.TrimSpace(req.ParentSessionID) != "" {
		if sess, err := a.build.sessions.Get(ctx, strings.TrimSpace(req.ParentSessionID)); err == nil && strings.TrimSpace(sess.OwnerID) != "" {
			ownerID = strings.TrimSpace(sess.OwnerID)
		}
	}
	turnReq := &turn.TurnRequest{
		SessionID:        req.ParentSessionID,
		PrincipalID:      ownerID,
		PrincipalClass:   principal.ClassOwner,
		Origin:           req.ParentOrigin,
		Parts:            []runtimeingress.InputPart{{Text: req.Body}},
		ReplyContext:     req.ParentReplyCtx,
		IdempotencyKey:   fmt.Sprintf("staff-group:%s:%d", req.GroupID, req.Round),
		AgentID:          req.ParentAgentID,
		WakeupDepth:      req.WakeupDepth,
		InputTainted:     req.InputTainted,
		InputTaintSource: req.InputTaintSource,
		Wakeup: &turn.WakeupMeta{
			Source:     turn.WakeupSourceGroupResult,
			GroupID:    req.GroupID,
			GroupTitle: req.Title,
			GroupState: req.State,
			Personas:   slices.Clone(req.Personas),
		},
	}
	_, err := a.build.engine.Admit(ctx, turnReq)
	return err
}

type staffMergeGuardHolder struct {
	build *build
}

func (h staffMergeGuardHolder) CheckAgentMerge(ctx context.Context, childID string, generation int) error {
	if h.build == nil || h.build.staffMod == nil {
		return staff.Errorf(staff.ErrorCodeCheckRequired, "staff merge guard is unavailable")
	}
	return h.build.staffMod.CheckAgentMerge(ctx, childID, generation)
}

type staffPrivacyResolver struct {
	build    *build
	cfg      *appconfig.Config
	registry *auraagent.Registry
}

func (r staffPrivacyResolver) EffectiveMode(agentID string) privacy.Mode {
	var cfg *appconfig.Config
	var reg *auraagent.Registry
	var privCfg privacy.Config
	if r.build != nil {
		cfg = r.build.cfg
		reg = r.build.registry
		if r.build.privacyLiveCfg != nil {
			privCfg = r.build.privacyLiveCfg.Get()
		} else if cfg != nil {
			privCfg = cfg.Privacy
		}
	} else {
		cfg = r.cfg
		reg = r.registry
		if cfg != nil {
			privCfg = cfg.Privacy
		}
	}
	personaMode := ""
	if reg != nil {
		if def, ok := reg.Lookup(strings.TrimSpace(agentID)); ok {
			personaMode = def.PrivacyMode
		}
	}
	return privacy.ResolveEffectiveMode(privCfg.EgressScrub, personaMode)
}

func (r staffPrivacyResolver) IsLocalOnly(agentID string) bool {
	return r.EffectiveMode(agentID) == privacy.ModeLocalOnly
}

func (r staffPrivacyResolver) HasLocalModelRoute(agentID string) bool {
	var cfg *appconfig.Config
	var reg *auraagent.Registry
	if r.build != nil {
		if r.build.liveCfg != nil {
			cfg = r.build.liveCfg.Load()
		}
		if cfg == nil {
			cfg = r.build.cfg
		}
		reg = r.build.registry
	} else {
		cfg = r.cfg
		reg = r.registry
	}
	if cfg == nil {
		return false
	}
	routeName := "primary"
	edgeRouteName := ""
	if cfg.Models.Adaptive != nil {
		edgeRouteName = strings.TrimSpace(cfg.Models.Adaptive.EdgeRoute)
	}
	if reg != nil {
		if def, ok := reg.Lookup(strings.TrimSpace(agentID)); ok && strings.TrimSpace(def.ModelRoute) != "" {
			routeName = strings.TrimSpace(def.ModelRoute)
		}
	}
	if routeEgressZone(cfg, routeName) == model.EgressZoneLocal {
		return true
	}
	if edgeRouteName != "" && routeEgressZone(cfg, edgeRouteName) == model.EgressZoneLocal {
		return true
	}
	return false
}

type staffUsageGroupCapAdapter struct {
	ledger *usage.Ledger
}

func (a staffUsageGroupCapAdapter) SetGroupCap(ctx context.Context, groupKey string, capMicros int64) error {
	if a.ledger == nil {
		return staff.Errorf(staff.ErrorCodeUnavailable, "usage ledger is unavailable")
	}
	return a.ledger.SetGroupCap(ctx, groupKey, capMicros)
}

func (a staffUsageGroupCapAdapter) GroupUsedMicros(ctx context.Context, groupKey string) (int64, error) {
	if a.ledger == nil {
		return 0, staff.Errorf(staff.ErrorCodeUnavailable, "usage ledger is unavailable")
	}
	st, err := a.ledger.GroupStatus(ctx, groupKey)
	if err != nil {
		return 0, err
	}
	return st.UsedMicros(), nil
}

func (a staffUsageGroupCapAdapter) ListGroupCapKeys(ctx context.Context, prefix string) ([]string, error) {
	if a.ledger == nil {
		return nil, staff.Errorf(staff.ErrorCodeUnavailable, "usage ledger is unavailable")
	}
	return a.ledger.ListGroupCapKeys(ctx, prefix)
}

func (a staffUsageGroupCapAdapter) DeleteGroupCaps(ctx context.Context, groupKeys []string) (int64, error) {
	if a.ledger == nil {
		return 0, staff.Errorf(staff.ErrorCodeUnavailable, "usage ledger is unavailable")
	}
	return a.ledger.DeleteGroupCaps(ctx, groupKeys)
}

type staffToolActivityInspector struct {
	sessions turnstore.SessionService
	broker   *toolbroker.Broker
}

func (i staffToolActivityInspector) ListChildToolCalls(ctx context.Context, childSessionID string) ([]staff.ChildToolCall, error) {
	if i.sessions == nil || strings.TrimSpace(childSessionID) == "" {
		return nil, nil
	}
	events, err := i.sessions.ListEvents(ctx, strings.TrimSpace(childSessionID), 0, 500)
	if err != nil {
		return nil, err
	}
	var calls []staff.ChildToolCall
	for idx := range events {
		var decoded struct {
			Content *struct {
				Parts []struct {
					FunctionCall *struct {
						Name string         `json:"name"`
						Args map[string]any `json:"args"`
					} `json:"functionCall"`
					FunctionResponse *struct {
						Name     string         `json:"name"`
						Response map[string]any `json:"response"`
					} `json:"functionResponse"`
				} `json:"parts"`
			} `json:"content"`
		}
		if json.Unmarshal(events[idx].Payload, &decoded) != nil || decoded.Content == nil {
			continue
		}
		for _, part := range decoded.Content.Parts {
			if part.FunctionCall != nil {
				name := strings.TrimSpace(part.FunctionCall.Name)
				if name == "" {
					continue
				}
				target := ""
				for _, key := range []string{"path", "file", "command", "url", "id", "to", "target"} {
					if v, ok := part.FunctionCall.Args[key].(string); ok && strings.TrimSpace(v) != "" {
						target = strings.TrimSpace(v)
						break
					}
				}
				calls = append(calls, staff.ChildToolCall{
					Name:    name,
					Target:  target,
					Outcome: "called",
				})
			}
			if part.FunctionResponse != nil {
				name := strings.TrimSpace(part.FunctionResponse.Name)
				if name == "" {
					continue
				}
				outcome := "ok"
				if part.FunctionResponse.Response != nil {
					if isErr, ok := part.FunctionResponse.Response["is_error"].(bool); ok && isErr {
						outcome = "error"
					} else if errVal, ok := part.FunctionResponse.Response["error"]; ok && errVal != nil {
						outcome = "error"
					}
				}
				for k := len(calls) - 1; k >= 0; k-- {
					if calls[k].Name == name && calls[k].Outcome == "called" {
						calls[k].Outcome = outcome
						break
					}
				}
			}
		}
	}
	return calls, nil
}

func (i staffToolActivityInspector) IsActingTool(name string) bool {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return true
	}
	if i.broker == nil {
		return trimmed != "code_execute"
	}
	def, ok := i.broker.Definition(trimmed, "")
	if !ok {
		return true
	}
	return staff.IsActingToolDefinition(&def)
}

func (i staffToolActivityInspector) ReadOnlyTools(allowedNames, activeCapabilities []string) []string {
	if i.broker == nil {
		return nil
	}
	return staff.FilterReadOnlyDefinitions(i.broker.Definitions(), allowedNames, activeCapabilities)
}

type staffApprovalInspector struct {
	store *durablesqlite.ApprovalCardStore
}

func (a staffApprovalInspector) HasPendingApprovalForChildren(ctx context.Context, childIDs []string) (bool, error) {
	if a.store == nil || len(childIDs) == 0 {
		return false, nil
	}
	for _, id := range childIDs {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" {
			continue
		}
		cards, err := a.store.ListOpenCards(ctx, "child:"+trimmed, 1)
		if err != nil {
			return false, err
		}
		if len(cards) > 0 {
			return true, nil
		}
	}
	return false, nil
}

func (a staffApprovalInspector) CancelApprovalsForChildren(ctx context.Context, childIDs []string) error {
	if a.store == nil || len(childIDs) == 0 {
		return nil
	}
	now := time.Now().UTC()
	for _, id := range childIDs {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" {
			continue
		}
		cards, err := a.store.ListOpenCards(ctx, "child:"+trimmed, 64)
		if err != nil {
			return err
		}
		for i := range cards {
			_, _, _ = a.store.TransitionCardTerminal(ctx, cards[i].TokenID, durable.ApprovalCardStateCancelled, now)
		}
	}
	return nil
}

type staffCheckLimitationObserver struct {
	limitation *limitation.Module
}

func (o staffCheckLimitationObserver) ObserveCheckFailure(ctx context.Context, event *staff.CheckFailureEvent) {
	if o.limitation == nil || event == nil {
		return
	}
	o.limitation.RecordStaffCheckFailure(ctx, &limitation.StaffCheckFailureInput{
		GroupID:     event.GroupID,
		SessionID:   event.SessionID,
		AgentID:     event.AgentID,
		Round:       event.Round,
		ReasonCode:  event.ReasonCode,
		Tainted:     event.Tainted,
		TaintSource: event.TaintSource,
	})
}

type staffDelegationBackend struct {
	childMod        *child.Module
	childStore      *child.SQLiteStore
	starter         *child.Starter
	canceller       child.Canceller
	taintReader     turnstore.TaintReader
	vault           *secret.Vault
	extraChildTools []string
	cfg             *child.Config
	worktrees       *child.WorktreeManager
	unconfined      child.UnconfinedFunc
}

func (b *staffDelegationBackend) store() *child.SQLiteStore {
	if b == nil {
		return nil
	}
	if b.childStore != nil {
		return b.childStore
	}
	if b.childMod != nil {
		return b.childMod.Store()
	}
	return nil
}

func (b *staffDelegationBackend) toDelegationRecord(ctx context.Context, run *child.Run) staff.DelegationRecord {
	if run == nil {
		return staff.DelegationRecord{}
	}
	tainted := run.ParentTainted
	if !tainted && b != nil && b.taintReader != nil && run.ChildSessionID != "" {
		_, hasTaint, tErr := b.taintReader.SessionTaint(ctx, run.ChildSessionID, "", "")
		if tErr != nil || hasTaint {
			tainted = true
		}
	}
	var budgetTokens int64
	if strings.TrimSpace(run.BudgetJSON) != "" {
		var budget child.Budget
		if json.Unmarshal([]byte(run.BudgetJSON), &budget) == nil && budget.MaxTokens > 0 {
			budgetTokens = budget.MaxTokens
		}
	}
	rec := staff.DelegationRecord{
		ChildID:                run.ID,
		ChildSessionID:         run.ChildSessionID,
		ParentSessionID:        run.ParentSessionID,
		ParentTurnID:           run.ParentTurnID,
		ParentAgentID:          run.ParentAgentID,
		AgentID:                run.AgentID,
		Generation:             max(run.Generation, 1),
		TaskSummary:            run.TaskSummary,
		DurableKey:             run.DurableKey,
		State:                  run.State,
		Status:                 run.ResultStatus,
		Output:                 run.ResultOutput,
		TokensUsed:             run.TokensUsed,
		CostMicros:             run.CostMicros,
		Tainted:                tainted,
		Background:             run.Background,
		BudgetTokens:           budgetTokens,
		ErrorCode:              run.ErrorCode,
		ErrorMessage:           run.ErrorMessage,
		FailedTool:             run.FailedTool,
		ParentOrigin:           run.ParentOrigin,
		ParentReplyContextJSON: run.ParentReplyContextJSON,
		ParentWakeupDepth:      run.ParentWakeupDepth,
		Deadline:               run.Deadline,
		CreatedAt:              run.CreatedAt,
		CompletedAt:            run.CompletedAt,
		WorkspaceRoot:          run.WorkspaceRoot,
		WorktreeBranch:         run.WorktreeBranch,
		WorktreeRepo:           run.WorktreeRepo,
		WorktreeBaseCommit:     run.WorktreeBaseCommit,
		HarvestState:           run.HarvestState,
		Private:                run.Private,
		GroupBound:             run.GroupBound,
	}
	if isTerminalChildRunState(run.State) && strings.TrimSpace(run.WorktreeBranch) != "" && strings.TrimSpace(run.WorkspaceRoot) != "" {
		if inspected, err := workspace.InspectWorktree(ctx, run.WorkspaceRoot, run.WorktreeBaseCommit); err == nil {
			rec.ChangedFiles = slices.Clone(inspected.ChangedFiles)
			rec.CommitsAhead = inspected.CommitsAhead
			rec.Dirty = inspected.Dirty
			rec.DiffStat = inspected.DiffStat
		}
	}
	return rec
}

func mapChildErrorToStaff(err error) error {
	if err == nil {
		return nil
	}
	code, ok := fault.CodeOf[child.ErrorCode](err)
	if !ok {
		return err
	}
	switch code {
	case child.ErrorCodeChildNotFound:
		return staff.Wrapf(staff.ErrorCodeNotFound, err, "%s", err.Error())
	case child.ErrorCodeChildForbidden:
		return staff.Wrapf(staff.ErrorCodePermissionDenied, err, "%s", err.Error())
	case child.ErrorCodeChildSpawnDenied, child.ErrorCodeChildDepthExceeded:
		return staff.Wrapf(staff.ErrorCodeSpecialistDenied, err, "%s", err.Error())
	case child.ErrorCodeBudgetExceeded:
		return staff.Wrapf(staff.ErrorCodeBudgetExceeded, err, "%s", err.Error())
	case child.ErrorCodeRuntimeOverloaded:
		return staff.Wrapf(staff.ErrorCodeRuntimeOverloaded, err, "%s", err.Error())
	case child.ErrorCodeChildConflict:
		return staff.Wrapf(staff.ErrorCodeConflict, err, "%s", err.Error())
	case child.ErrorCodeInvalidArgument, child.ErrorCodeChildInvalid:
		return staff.Wrapf(staff.ErrorCodeInvalidArgument, err, "%s", err.Error())
	default:
		return staff.Wrapf(staff.ErrorCodeUnavailable, err, "%s", err.Error())
	}
}

func (b *staffDelegationBackend) ActiveCounts(ctx context.Context, parentSessionID string) (parentActive, globalActive int, err error) {
	store := b.store()
	if store == nil {
		return 0, 0, staff.Errorf(staff.ErrorCodeUnavailable, "child store is unavailable")
	}
	parentActive, err = store.ActiveCountForParent(ctx, parentSessionID)
	if err != nil {
		return 0, 0, mapChildErrorToStaff(err)
	}
	globalActive, err = store.ActiveCountGlobal(ctx)
	if err != nil {
		return 0, 0, mapChildErrorToStaff(err)
	}
	return parentActive, globalActive, nil
}

func (b *staffDelegationBackend) SlotLimits() (maxPerParent, maxGlobal int) {
	if b == nil || b.cfg == nil {
		def := child.Default()
		return def.MaxActivePerParent, def.MaxActiveGlobal
	}
	return b.cfg.MaxActivePerParent, b.cfg.MaxActiveGlobal
}

func (b *staffDelegationBackend) Spawn(ctx context.Context, req *staff.SpawnDelegationRequest) (staff.SpawnedDelegation, error) {
	if b == nil || b.starter == nil || req == nil {
		return staff.SpawnedDelegation{}, staff.Errorf(staff.ErrorCodeUnavailable, "staff delegation backend is unavailable")
	}
	if b.cfg == nil || !b.cfg.Enabled {
		return staff.SpawnedDelegation{}, staff.Errorf(staff.ErrorCodeUnavailable, "child runs are disabled")
	}
	childID := strings.TrimSpace(req.ChildID)
	if childID == "" {
		var err error
		childID, err = newCommandCenterChildID()
		if err != nil {
			return staff.SpawnedDelegation{}, staff.Wrapf(staff.ErrorCodeUnavailable, err, "generate delegation child id")
		}
	}
	parentGrants := make([]child.Grant, 0, len(req.AllowedTools)+len(b.extraChildTools))
	for _, toolName := range req.AllowedTools {
		parentGrants = appendUniqueGrant(parentGrants, toolName)
	}
	requestedList := req.RequestedTools
	if len(requestedList) == 0 {
		requestedList = req.AllowedTools
	}
	requestedGrants := make([]child.Grant, 0, len(requestedList)+len(b.extraChildTools))
	for _, toolName := range requestedList {
		requestedGrants = appendUniqueGrant(requestedGrants, toolName)
	}
	if !req.SkipExtraTools {
		for _, extraTool := range b.extraChildTools {
			if trimmed := strings.TrimSpace(extraTool); trimmed != "" {
				parentGrants = appendUniqueGrant(parentGrants, trimmed)
				requestedGrants = appendUniqueGrant(requestedGrants, trimmed)
			}
		}
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = time.Duration(b.cfg.DefaultTimeout)
	}
	if maxTimeout := time.Duration(b.cfg.MaxTimeout); maxTimeout > 0 && timeout > maxTimeout {
		timeout = maxTimeout
	}
	budgetTokens := req.BudgetTokens
	if budgetTokens <= 0 {
		budgetTokens = staff.Default().DefaultBudgetTokens
	}
	budgetTools := req.BudgetTools
	if budgetTools <= 0 {
		budgetTools = defaultCommandCenterWorkerTools
	}
	parentTurnID := strings.TrimSpace(req.ParentTurnID)
	parentInvocation := strings.TrimSpace(req.ParentInvocation)
	if parentInvocation == "" {
		parentInvocation = cmp.Or(parentTurnID, strings.TrimSpace(req.IdempotencyKey), childID)
	}
	if parentTurnID == "" {
		parentTurnID = parentInvocation
	}
	idemKey := strings.TrimSpace(req.IdempotencyKey)
	if idemKey == "" {
		idemKey = childID
	}
	ownerID := strings.TrimSpace(req.OwnerID)
	if ownerID == "" {
		ownerID = principal.OwnerID
	}
	taskSummary := strings.TrimSpace(req.TaskSummary)
	if taskSummary == "" {
		taskSummary = child.SummarizeTask(req.Task, b.vault)
	}
	budget := child.Budget{
		MaxTokens:      budgetTokens,
		MaxCost:        req.BudgetCostMicros,
		MaxTools:       budgetTools,
		Timeout:        timeout,
		BudgetPool:     strings.TrimSpace(req.BudgetPool),
		BudgetScopeKey: strings.TrimSpace(req.BudgetScopeKey),
		BudgetGroupKey: strings.TrimSpace(req.BudgetGroupKey),
	}
	if attr, ok := usage.AttributionFromContext(ctx); ok {
		if budget.BudgetPool == "" {
			budget.BudgetPool = attr.BudgetPool
		}
		if budget.BudgetScopeKey == "" {
			budget.BudgetScopeKey = attr.ScopeKey
		}
		if budget.BudgetGroupKey == "" {
			budget.BudgetGroupKey = attr.GroupKey
		}
	}
	restriction := req.ToolRestriction
	if restriction == nil {
		restriction = turn.ToolRestrictionFrom(ctx)
	}
	if restriction != nil {
		budget.AllowedRecipients = slices.Clone(restriction.AllowedRecipients)
		budget.AllowedDomains = slices.Clone(restriction.AllowedDomains)
		budget.DenyDestructive = restriction.DenyDestructive
		budget.DenyTrustGrant = restriction.DenyTrustGrant
	}
	if req.ExecutionTarget != nil {
		budget.ExecutionTarget = req.ExecutionTarget.Clone()
	}

	var wtInfo workspace.WorktreeInfo
	var wtCreated bool
	if strings.TrimSpace(req.WorkspaceMode) == child.WorkspaceModeWorktree {
		if b.worktrees == nil || !b.worktrees.Enabled() {
			return staff.SpawnedDelegation{}, staff.Errorf(staff.ErrorCodeUnavailable, "worktree isolation is unavailable")
		}
		wtRoot := ""
		repoArg := req.RepoPath
		if req.ExecutionTarget != nil && req.ExecutionTarget.HasFolders() {
			folder, _, fErr := toolbroker.ResolveStationFolder(&toolbroker.ToolRequest{ExecutionTarget: req.ExecutionTarget}, "", req.RepoPath)
			if fErr != nil {
				return staff.SpawnedDelegation{}, staff.Wrapf(staff.ErrorCodePermissionDenied, fErr, "%s", fErr.Error())
			}
			wtRoot = folder.RootPath
			if rel, rErr := toolbroker.RelativePathInFolder(folder.RootPath, req.RepoPath); rErr == nil {
				repoArg = rel
			}
		}
		baseRef := cmp.Or(strings.TrimSpace(req.BaseCommit), strings.TrimSpace(req.BaseRef))
		var wtErr error
		wtInfo, wtCreated, wtErr = b.worktrees.Ensure(ctx, childID, child.WorktreeRequest{
			WorkspaceMode: req.WorkspaceMode,
			WorkspaceRoot: wtRoot,
			RepoPath:      repoArg,
			BaseRef:       baseRef,
			Unconfined:    child.AllowWorktreeUnconfined(ctx, b.unconfined, req.PrincipalClass, req.ParentOrigin),
		})
		if wtErr != nil {
			return staff.SpawnedDelegation{}, mapChildErrorToStaff(wtErr)
		}
	}

	spec := &child.Spec{
		ID:                       childID,
		ChildSessionID:           "child:" + childID,
		IdempotencyKey:           idemKey,
		ParentSessionID:          req.ParentSessionID,
		ParentTurnID:             parentTurnID,
		ParentInvocation:         parentInvocation,
		OwnerID:                  ownerID,
		ParentGrants:             parentGrants,
		RequestedGrants:          requestedGrants,
		Task:                     req.Task,
		AgentID:                  req.TargetAgentID,
		Background:               req.Background,
		SuppressCompletionWakeup: req.SuppressCompletionWakeup,
		ParentOrigin:             string(req.ParentOrigin),
		ParentReplyContextJSON:   req.ParentReplyContextJSON,
		ParentWakeupDepth:        req.ParentWakeupDepth,
		ParentTainted:            req.ParentTainted,
		ParentTaintSource:        req.ParentTaintSource,
		ParentAgentID:            req.ParentAgentID,
		TaskSummary:              taskSummary,
		Budget:                   budget,
		WorkspaceRoot:            wtInfo.Path,
		WorktreeBranch:           wtInfo.Branch,
		WorktreeRepo:             wtInfo.RepoRoot,
		WorktreeBaseCommit:       wtInfo.BaseCommit,
		Private:                  req.Private,
		GroupBound:               req.GroupBound,
	}
	spawn, created, err := b.starter.StartChild(ctx, spec, time.Now().UTC())
	if err != nil {
		if wtCreated && wtInfo.Path != "" {
			childExists := false
			if store := b.store(); store != nil {
				if _, found, gErr := store.GetRun(context.WithoutCancel(ctx), childID); gErr == nil && found {
					childExists = true
				}
			}
			if !childExists {
				_ = workspace.RemoveWorktree(context.WithoutCancel(ctx), wtInfo.RepoRoot, wtInfo.Path, wtInfo.Branch, true)
			}
		}
		return staff.SpawnedDelegation{}, mapChildErrorToStaff(err)
	}
	if !created && wtCreated && wtInfo.Path != "" && spawn.ID != childID {
		_ = workspace.RemoveWorktree(context.WithoutCancel(ctx), wtInfo.RepoRoot, wtInfo.Path, wtInfo.Branch, true)
	}
	res := staff.SpawnedDelegation{
		ChildID:        spawn.ID,
		ChildSessionID: spawn.SessionID,
		AgentID:        spawn.AgentID,
		DurableKey:     spawn.DurableKey,
		State:          child.StatusQueued,
		Deadline:       spawn.Deadline,
		WorkspaceRoot:  spawn.WorkspaceRoot,
		WorktreeBranch: spawn.WorktreeBranch,
		WorktreeRepo:   spawn.WorktreeRepo,
		BaseCommit:     cmp.Or(spawn.WorktreeBaseCommit, wtInfo.BaseCommit),
	}
	if !created {
		if store := b.store(); store != nil {
			if run, found, getErr := store.GetRun(ctx, spawn.ID); getErr == nil && found {
				res.State = run.State
				res.WorkspaceRoot = run.WorkspaceRoot
				res.WorktreeBranch = run.WorktreeBranch
				res.WorktreeRepo = run.WorktreeRepo
				res.BaseCommit = cmp.Or(run.WorktreeBaseCommit, wtInfo.BaseCommit)
			}
		}
	}
	return res, nil
}

func (b *staffDelegationBackend) Get(ctx context.Context, childID string) (staff.DelegationRecord, bool, error) {
	store := b.store()
	if store == nil {
		return staff.DelegationRecord{}, false, staff.Errorf(staff.ErrorCodeUnavailable, "child store is unavailable")
	}
	run, found, err := store.GetRun(ctx, childID)
	if err != nil || !found {
		return staff.DelegationRecord{}, found, mapChildErrorToStaff(err)
	}
	return b.toDelegationRecord(ctx, &run), true, nil
}

func (b *staffDelegationBackend) GetByChildSession(ctx context.Context, childSessionID string) (staff.DelegationRecord, bool, error) {
	store := b.store()
	if store == nil {
		return staff.DelegationRecord{}, false, staff.Errorf(staff.ErrorCodeUnavailable, "child store is unavailable")
	}
	run, found, err := store.GetByChildSession(ctx, childSessionID)
	if err != nil || !found {
		return staff.DelegationRecord{}, found, mapChildErrorToStaff(err)
	}
	return b.toDelegationRecord(ctx, &run), true, nil
}

func (b *staffDelegationBackend) List(ctx context.Context, filter *staff.DelegationFilter) ([]staff.DelegationRecord, error) {
	store := b.store()
	if store == nil {
		return nil, staff.Errorf(staff.ErrorCodeUnavailable, "child store is unavailable")
	}
	var parentSession, state string
	limit := 100
	if filter != nil {
		parentSession = strings.TrimSpace(filter.ParentSessionID)
		state = strings.TrimSpace(filter.State)
		if filter.Limit > 0 {
			limit = filter.Limit
		}
	}
	var runs []child.Run
	var err error
	if parentSession != "" {
		runs, err = store.ListByParentSession(ctx, parentSession, state, limit)
	} else {
		runs, err = store.List(ctx, state, limit)
	}
	if err != nil {
		return nil, mapChildErrorToStaff(err)
	}
	out := make([]staff.DelegationRecord, 0, len(runs))
	for i := range runs {
		out = append(out, b.toDelegationRecord(ctx, &runs[i]))
	}
	return out, nil
}

func (b *staffDelegationBackend) SubscribeSettlement(fn func(childID string)) func() {
	if b == nil || b.childMod == nil || b.childMod.Bus() == nil {
		return func() {}
	}
	return b.childMod.Bus().SubscribeAll(fn)
}

func (b *staffDelegationBackend) PrepareCancelOne(ctx context.Context, parentSessionID, childID string, now time.Time) (staff.CancelTarget, error) {
	store := b.store()
	if store == nil {
		return staff.CancelTarget{}, staff.Errorf(staff.ErrorCodeUnavailable, "child store is unavailable")
	}
	target, err := store.PrepareCancelOne(ctx, parentSessionID, childID, now)
	if err != nil {
		return staff.CancelTarget{}, mapChildErrorToStaff(err)
	}
	return staff.CancelTarget{ChildID: target.ChildID, DurableKey: target.DurableKey, State: target.State}, nil
}

func (b *staffDelegationBackend) PrepareCancelAll(ctx context.Context, parentSessionID, parentTurnID string, now time.Time) ([]staff.CancelTarget, error) {
	store := b.store()
	if store == nil {
		return nil, staff.Errorf(staff.ErrorCodeUnavailable, "child store is unavailable")
	}
	targets, err := store.PrepareCancelByParent(ctx, parentSessionID, parentTurnID, now)
	if err != nil {
		return nil, mapChildErrorToStaff(err)
	}
	out := make([]staff.CancelTarget, 0, len(targets))
	for i := range targets {
		out = append(out, staff.CancelTarget{ChildID: targets[i].ChildID, DurableKey: targets[i].DurableKey, State: targets[i].State})
	}
	return out, nil
}

func (b *staffDelegationBackend) CancelDurable(ctx context.Context, durableKey string) error {
	if b == nil {
		return errors.New("staff delegation backend is not initialized")
	}
	if strings.TrimSpace(durableKey) == "" {
		return nil
	}
	if b.childMod != nil {
		return mapChildErrorToStaff(b.childMod.CancelDurable(ctx, durableKey))
	}
	if b.canceller != nil {
		return mapChildErrorToStaff(b.canceller.CancelRun(ctx, durableKey))
	}
	return nil
}

func (b *staffDelegationBackend) Message(ctx context.Context, req *staff.MessageDelegationRequest) (staff.MessageDelegationOutcome, error) {
	if b == nil || b.childMod == nil || b.childMod.Messages() == nil || req == nil {
		return staff.MessageDelegationOutcome{}, staff.Errorf(staff.ErrorCodeUnavailable, "staff message backend is unavailable")
	}
	if b.cfg == nil || !b.cfg.Enabled {
		return staff.MessageDelegationOutcome{}, staff.Errorf(staff.ErrorCodeUnavailable, "child runs are disabled")
	}
	timeout := req.Timeout
	if maxTimeout := time.Duration(b.cfg.MaxTimeout); maxTimeout > 0 && timeout > maxTimeout {
		timeout = maxTimeout
	}
	out, err := b.childMod.Messages().Send(ctx, &child.MessageRequest{
		ChildID:           req.ChildID,
		ParentSessionID:   req.ParentSessionID,
		IdempotencyKey:    req.IdempotencyKey,
		Body:              req.Message,
		Interrupt:         req.Interrupt,
		Background:        req.Background,
		Timeout:           timeout,
		AdditionalTokens:  req.AdditionalTokens,
		ParentTainted:     req.ParentTainted,
		ParentTaintSource: req.ParentTaintSource,
	})
	if err != nil {
		return staff.MessageDelegationOutcome{}, mapChildErrorToStaff(err)
	}
	return staff.MessageDelegationOutcome{
		ChildID:       out.ChildID,
		SessionID:     out.SessionID,
		MessageID:     out.MessageID,
		Generation:    out.Generation,
		State:         out.State,
		DeliveredMode: out.DeliveredMode,
		Created:       out.Created,
	}, nil
}

func (b *staffDelegationBackend) WaitMessage(ctx context.Context, outcome *staff.MessageDelegationOutcome, deadline time.Time) (staff.DelegationRecord, bool, error) {
	if b == nil || b.childMod == nil {
		return staff.DelegationRecord{}, false, staff.Errorf(staff.ErrorCodeUnavailable, "staff wait backend is unavailable")
	}
	if outcome == nil {
		return staff.DelegationRecord{}, false, staff.Errorf(staff.ErrorCodeInvalidArgument, "outcome is required")
	}
	run, timedOut, err := b.childMod.WaitForMessage(ctx, &child.MessageOutcome{
		ChildID:       outcome.ChildID,
		SessionID:     outcome.SessionID,
		MessageID:     outcome.MessageID,
		Generation:    outcome.Generation,
		State:         outcome.State,
		DeliveredMode: outcome.DeliveredMode,
		Created:       outcome.Created,
	}, deadline)
	if err != nil {
		return staff.DelegationRecord{}, false, mapChildErrorToStaff(err)
	}
	return b.toDelegationRecord(ctx, &run), timedOut, nil
}

type commandCenterLiveChecker struct {
	db             *sql.DB
	clarifications *durablesqlite.ClarificationStore
	approvals      *durablesqlite.ApprovalCardStore
}

func newCommandCenterLiveChecker(db *sql.DB) commandcenter.LiveTurnChecker {
	if db == nil {
		return nil
	}
	return &commandCenterLiveChecker{
		db:             db,
		clarifications: durablesqlite.NewClarificationStore(db),
		approvals:      durablesqlite.NewApprovalCardStore(db),
	}
}

func (c *commandCenterLiveChecker) IsTurnLive(ctx context.Context, _, turnID string) bool {
	if c == nil || c.db == nil || strings.TrimSpace(turnID) == "" {
		return false
	}
	running, err := durablesqlite.RunningKeys(ctx, c.db, []string{strings.TrimSpace(turnID)})
	if err != nil {
		return false
	}
	return running[strings.TrimSpace(turnID)]
}

func (c *commandCenterLiveChecker) IsWaitActive(ctx context.Context, kind, actionID string) bool {
	if c == nil || strings.TrimSpace(actionID) == "" {
		return false
	}
	now := time.Now().UTC()
	id := strings.TrimSpace(actionID)
	switch strings.TrimSpace(kind) {
	case "clarification":
		if c.clarifications == nil {
			return false
		}
		rec, ok, err := c.clarifications.GetByClarificationID(ctx, id)
		if err != nil || !ok {
			rec, ok, err = c.clarifications.GetByToken(ctx, id)
		}
		if err != nil || !ok || rec == nil {
			return false
		}
		if rec.State != durable.ClarificationStateOpening && rec.State != durable.ClarificationStatePending {
			return false
		}
		return rec.ExpiresAt.IsZero() || rec.ExpiresAt.After(now)
	case "approval":
		if c.approvals == nil {
			return false
		}
		card, ok, err := c.approvals.GetCardByApprovalID(ctx, id)
		if err != nil || !ok {
			card, ok, err = c.approvals.GetCardByToken(ctx, id)
		}
		if err != nil || !ok || card == nil {
			return false
		}
		if card.State != durable.ApprovalCardStateOpening && card.State != durable.ApprovalCardStatePending {
			return false
		}
		return card.ExpiresAt.IsZero() || card.ExpiresAt.After(now)
	default:
		return false
	}
}

type commandCenterClarificationCanceller struct {
	store    *durablesqlite.ClarificationStore
	resolver *durablesqlite.ClarificationResolver
}

func newCommandCenterClarificationCanceller(db *sql.DB, rt durable.Runtime) commandcenter.ClarificationCanceller {
	if db == nil {
		return nil
	}
	c := &commandCenterClarificationCanceller{
		store: durablesqlite.NewClarificationStore(db),
	}
	if rt != nil {
		c.resolver = durablesqlite.NewClarificationResolver(db, rt, nil, nil, nil)
	}
	return c
}

func (c *commandCenterClarificationCanceller) Cancel(ctx context.Context, clarificationID string) error {
	if c == nil || c.store == nil {
		return errors.New("command center clarification canceller is not initialized")
	}
	if strings.TrimSpace(clarificationID) == "" {
		return nil
	}
	id := strings.TrimSpace(clarificationID)
	rec, ok, err := c.store.GetByClarificationID(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		rec, ok, err = c.store.GetByToken(ctx, id)
		if err != nil || !ok || rec == nil {
			return err
		}
	}
	if durable.IsTerminalClarificationState(rec.State) {
		return nil
	}
	if c.resolver != nil {
		_, err = c.resolver.ResolveComplete(ctx, &durable.ResolveClarificationRequest{
			TokenID:    rec.TokenID,
			Status:     durable.ClarificationStateCancelled,
			ResolvedBy: principal.OwnerID,
		})
		return err
	}
	_, _, err = c.store.TransitionTerminal(ctx, rec.TokenID, durable.ClarificationStateCancelled, principal.OwnerID, time.Now().UTC())
	return err
}

type commandCenterToolInspector struct {
	broker             *toolbroker.Broker
	activeCapabilities []string
}

func (i commandCenterToolInspector) ReadOnlyTools(names []string) []string {
	if i.broker == nil {
		return nil
	}
	return commandcenter.FilterReadOnlyDefinitions(i.broker.Definitions(), names, i.activeCapabilities)
}

type commandCenterVerificationObserver struct {
	limitation *limitation.Module
}

func (o commandCenterVerificationObserver) ObserveVerificationFailure(ctx context.Context, event *commandcenter.VerificationFailureEvent) {
	if o.limitation == nil || event == nil {
		return
	}
	o.limitation.RecordVerifierFailure(ctx, &limitation.VerifierFailureInput{
		RunID:       event.RunID,
		SessionID:   event.SessionID,
		AgentID:     event.AgentID,
		Round:       event.Round,
		ReasonCode:  string(event.ReasonCode),
		Tainted:     event.Tainted,
		TaintSource: event.TaintSource,
	})
}

type commandCenterWakeupAdmitter struct {
	build *build
}

func (a *commandCenterWakeupAdmitter) AdmitCommandCenterWakeup(ctx context.Context, req *commandcenter.WakeupRequest) error {
	if a == nil || a.build == nil || a.build.engine == nil || req == nil {
		return commandcenter.Errorf(commandcenter.ErrorCodeUnavailable, "command center wakeup admitter is not configured")
	}
	ownerID := principal.OwnerID
	if a.build.sessions != nil && strings.TrimSpace(req.SessionID) != "" {
		if sess, err := a.build.sessions.Get(ctx, strings.TrimSpace(req.SessionID)); err == nil && strings.TrimSpace(sess.OwnerID) != "" {
			ownerID = strings.TrimSpace(sess.OwnerID)
		}
	}
	turnReq := &turn.TurnRequest{
		SessionID:        req.SessionID,
		PrincipalID:      ownerID,
		PrincipalClass:   principal.ClassOwner,
		Origin:           req.Origin,
		Parts:            []runtimeingress.InputPart{{Text: req.Body}},
		ReplyContext:     json.RawMessage(req.ReplyContextJSON),
		IdempotencyKey:   req.IdempotencyKey,
		AgentID:          req.AgentID,
		WakeupDepth:      req.WakeupDepth,
		InputTainted:     req.InputTainted,
		InputTaintSource: req.InputTaintSource,
	}
	_, err := a.build.engine.Admit(ctx, turnReq)
	return err
}

const (
	defaultCommandCenterWorkerTokens = 32000
	defaultCommandCenterWorkerTools  = 16
)

func (b *build) childWorktreeManager() *child.WorktreeManager {
	if b == nil || b.cfg == nil {
		return nil
	}
	dataRoot, err := storage.ResolveDataRoot(&b.cfg.Storage)
	if err != nil || strings.TrimSpace(dataRoot) == "" {
		return nil
	}
	return &child.WorktreeManager{
		WorktreeBaseDir: filepath.Join(dataRoot, "worktrees"),
	}
}

type childCommandCenterLauncher struct {
	childMod        *child.Module
	childStore      *child.SQLiteStore
	starter         *child.Starter
	canceller       child.Canceller
	taintReader     turnstore.TaintReader
	vault           *secret.Vault
	extraChildTools []string
	cfg             *child.Config
	worktrees       *child.WorktreeManager
	unconfined      child.UnconfinedFunc
}

func (l *childCommandCenterLauncher) store() *child.SQLiteStore {
	if l == nil {
		return nil
	}
	if l.childStore != nil {
		return l.childStore
	}
	if l.childMod != nil {
		return l.childMod.Store()
	}
	return nil
}

func newCommandCenterChildID() (string, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return "ch-" + hex.EncodeToString(raw[:]), nil
}

func appendUniqueGrant(grants []child.Grant, capName string) []child.Grant {
	for i := range grants {
		if grants[i].Capability == capName {
			return grants
		}
	}
	return append(grants, child.Grant{Capability: capName})
}

func (l *childCommandCenterLauncher) SpawnWorker(ctx context.Context, req *commandcenter.WorkerSpawnRequest) (commandcenter.WorkerSpawnResult, error) {
	if l == nil || l.starter == nil || req == nil {
		return commandcenter.WorkerSpawnResult{}, commandcenter.Errorf(commandcenter.ErrorCodeUnavailable, "child worker launcher is unavailable")
	}
	if l.cfg == nil || !l.cfg.Enabled {
		return commandcenter.WorkerSpawnResult{}, commandcenter.Errorf(commandcenter.ErrorCodeUnavailable, "child workers are disabled")
	}
	childID, err := newCommandCenterChildID()
	if err != nil {
		return commandcenter.WorkerSpawnResult{}, commandcenter.Wrapf(commandcenter.ErrorCodeUnavailable, err, "generate child worker id")
	}
	parentGrants := make([]child.Grant, 0, len(req.ParentCapabilities)+2)
	for _, capName := range req.ParentCapabilities {
		parentGrants = appendUniqueGrant(parentGrants, capName)
	}
	requestedGrants := make([]child.Grant, 0, len(req.RequestedCapabilities)+2)
	for _, capName := range req.RequestedCapabilities {
		requestedGrants = appendUniqueGrant(requestedGrants, capName)
	}
	if req.Role == cc.WorkerRoleSpecialist {
		for _, boardTool := range []string{commandcenter.PostMessageToolName, commandcenter.ReadBoardToolName} {
			parentGrants = appendUniqueGrant(parentGrants, boardTool)
			requestedGrants = appendUniqueGrant(requestedGrants, boardTool)
		}
		for _, extraTool := range l.extraChildTools {
			if trimmed := strings.TrimSpace(extraTool); trimmed != "" {
				parentGrants = appendUniqueGrant(parentGrants, trimmed)
				requestedGrants = appendUniqueGrant(requestedGrants, trimmed)
			}
		}
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = time.Duration(l.cfg.DefaultTimeout)
	}
	if maxTimeout := time.Duration(l.cfg.MaxTimeout); maxTimeout > 0 && timeout > maxTimeout {
		timeout = maxTimeout
	}
	budgetTokens := req.BudgetTokens
	if budgetTokens <= 0 {
		budgetTokens = defaultCommandCenterWorkerTokens
	}
	budgetTools := req.BudgetTools
	if budgetTools <= 0 {
		budgetTools = defaultCommandCenterWorkerTools
	}
	parentTurnID := strings.TrimSpace(req.ParentTurnID)
	parentInvocation := strings.TrimSpace(req.ParentInvocation)
	if parentInvocation == "" {
		parentInvocation = cmp.Or(parentTurnID, strings.TrimSpace(req.IdempotencyKey), childID)
	}
	if parentTurnID == "" {
		parentTurnID = parentInvocation
	}
	idemKey := strings.TrimSpace(req.IdempotencyKey)
	if idemKey == "" {
		idemKey = childID
	}
	ownerID := strings.TrimSpace(req.OwnerID)
	if ownerID == "" {
		ownerID = principal.OwnerID
	}
	var wtInfo workspace.WorktreeInfo
	if strings.TrimSpace(req.WorkspaceMode) == child.WorkspaceModeWorktree {
		if l.worktrees == nil || !l.worktrees.Enabled() {
			return commandcenter.WorkerSpawnResult{}, commandcenter.Errorf(commandcenter.ErrorCodeUnavailable, "worktree isolation is unavailable")
		}
		unconfined := l.unconfined != nil && security.OwnerEligible(req.PrincipalClass, req.ParentOrigin) && l.unconfined(ctx, req.PrincipalClass, req.ParentOrigin)
		var wtErr error
		wtInfo, wtErr = l.worktrees.Provision(ctx, childID, child.WorktreeRequest{
			WorkspaceMode: req.WorkspaceMode,
			RepoPath:      req.RepoPath,
			BaseRef:       req.BaseRef,
			Unconfined:    unconfined,
		})
		if wtErr != nil {
			return commandcenter.WorkerSpawnResult{}, commandcenter.Errorf(commandcenter.ErrorCodeInvalidArgument, "%v", wtErr)
		}
	}
	spec := &child.Spec{
		ID:                       childID,
		ChildSessionID:           "child:" + childID,
		IdempotencyKey:           idemKey,
		ParentSessionID:          req.ParentSessionID,
		ParentTurnID:             parentTurnID,
		ParentInvocation:         parentInvocation,
		OwnerID:                  ownerID,
		ParentGrants:             parentGrants,
		RequestedGrants:          requestedGrants,
		Task:                     req.Task,
		AgentID:                  req.TargetAgentID,
		Background:               req.Background,
		SuppressCompletionWakeup: req.SuppressCompletionWakeup,
		ParentOrigin:             string(req.ParentOrigin),
		ParentReplyContextJSON:   req.ParentReplyContextJSON,
		ParentWakeupDepth:        req.ParentWakeupDepth,
		ParentTainted:            req.ParentTainted,
		ParentTaintSource:        req.ParentTaintSource,
		ParentAgentID:            req.ParentAgentID,
		TaskSummary:              child.SummarizeTask(req.Task, l.vault),
		WorkspaceRoot:            wtInfo.Path,
		WorktreeBranch:           wtInfo.Branch,
		WorktreeRepo:             wtInfo.RepoRoot,
		WorktreeBaseCommit:       wtInfo.BaseCommit,
		Budget: child.Budget{
			MaxTokens: budgetTokens,
			MaxCost:   req.BudgetCostMicros,
			MaxTools:  budgetTools,
			Timeout:   timeout,
		},
	}
	spawn, created, err := l.starter.StartChild(ctx, spec, time.Now().UTC())
	if err != nil {
		if wtInfo.Path != "" {
			_ = workspace.RemoveWorktree(context.WithoutCancel(ctx), wtInfo.RepoRoot, wtInfo.Path, wtInfo.Branch, true)
		}
		return commandcenter.WorkerSpawnResult{}, err
	}
	if !created && wtInfo.Path != "" {
		_ = workspace.RemoveWorktree(context.WithoutCancel(ctx), wtInfo.RepoRoot, wtInfo.Path, wtInfo.Branch, true)
	}
	return commandcenter.WorkerSpawnResult{
		ChildID:        spawn.ID,
		ChildSessionID: spawn.SessionID,
		AgentID:        spawn.AgentID,
		State:          child.StatusQueued,
		WorkspaceRoot:  spawn.WorkspaceRoot,
		WorktreeBranch: spawn.WorktreeBranch,
	}, nil
}

func (l *childCommandCenterLauncher) MessageWorker(ctx context.Context, childID, idempotencyKey, body string, interrupt, tainted bool, taintSource string) error {
	st := l.store()
	if l == nil || l.childMod == nil || l.childMod.Messages() == nil || st == nil {
		return commandcenter.Errorf(commandcenter.ErrorCodeUnavailable, "child message service is unavailable")
	}
	run, found, err := st.GetRun(ctx, childID)
	if err != nil {
		return err
	}
	if !found {
		return commandcenter.Errorf(commandcenter.ErrorCodeWorkerNotBound, "child worker %q not found", childID)
	}
	_, err = l.childMod.Messages().Send(ctx, &child.MessageRequest{
		ChildID:           childID,
		ParentSessionID:   run.ParentSessionID,
		IdempotencyKey:    idempotencyKey,
		Body:              body,
		Interrupt:         interrupt,
		Background:        true,
		ParentTainted:     tainted,
		ParentTaintSource: taintSource,
	})
	return err
}

func (l *childCommandCenterLauncher) CancelWorker(ctx context.Context, childID string) (string, error) {
	st := l.store()
	if st == nil {
		return "", commandcenter.Errorf(commandcenter.ErrorCodeUnavailable, "child store is unavailable")
	}
	run, found, err := st.GetRun(ctx, childID)
	if err != nil || !found {
		return "", err
	}
	if l.canceller != nil && run.DurableKey != "" {
		if err := l.canceller.CancelRun(ctx, run.DurableKey); err != nil && !errors.Is(err, durable.ErrUnknownRun) {
			return "", err
		}
	}
	if err := st.SetState(ctx, childID, child.StatusCancelled, time.Now().UTC()); err != nil {
		return "", err
	}
	if l.worktrees != nil {
		_ = l.worktrees.CleanupAfterCancel(ctx, &run)
	}
	return child.StatusCancelled, nil
}

func (l *childCommandCenterLauncher) CleanupWorkerWorktree(ctx context.Context, childID string) error {
	st := l.store()
	if st == nil || l.worktrees == nil {
		return nil
	}
	run, found, err := st.GetRun(ctx, childID)
	if err != nil || !found {
		return err
	}
	return l.worktrees.CleanupAfterFinish(ctx, &run)
}

func (l *childCommandCenterLauncher) GetWorker(ctx context.Context, childID string) (commandcenter.WorkerStateView, bool, error) {
	st := l.store()
	if st == nil {
		return commandcenter.WorkerStateView{}, false, nil
	}
	run, found, err := st.GetRun(ctx, childID)
	if err != nil || !found {
		return commandcenter.WorkerStateView{}, found, err
	}
	tainted := run.ParentTainted
	if !tainted && l.taintReader != nil && run.ChildSessionID != "" {
		_, hasTaint, tErr := l.taintReader.SessionTaint(ctx, run.ChildSessionID, "", "")
		if tErr != nil || hasTaint {
			tainted = true
		}
	}
	return commandcenter.WorkerStateView{
		ChildID:        run.ID,
		ChildSessionID: run.ChildSessionID,
		State:          run.State,
		Generation:     max(run.Generation, 1),
		Tainted:        tainted,
		TokensUsed:     run.TokensUsed,
		CostMicros:     run.CostMicros,
		ResultOutput:   run.ResultOutput,
		ErrorCode:      run.ErrorCode,
		ErrorMessage:   run.ErrorMessage,
		FailedTool:     run.FailedTool,
		CompletedAt:    run.CompletedAt,
	}, true, nil
}

func (l *childCommandCenterLauncher) SubscribeSettlements(fn func(childID string)) func() {
	if l == nil || l.childMod == nil || l.childMod.Bus() == nil {
		return func() {}
	}
	return l.childMod.Bus().SubscribeAll(fn)
}

type childAgentToolResolver struct {
	registry *auraagent.Registry
	broker   *toolbroker.Broker
}

func (r childAgentToolResolver) EffectiveOwnerTools(agentID string) ([]string, bool) {
	if r.registry == nil || r.broker == nil {
		return nil, false
	}
	id := strings.TrimSpace(agentID)
	if id == "" {
		id = auraagent.DefaultID
	}
	def, ok := r.registry.Lookup(id)
	if !ok || def.Audience != auraagent.AudienceOwner {
		return nil, false
	}
	allowed := def.Tools
	if ceiling, restricted := def.ToolCeiling(principal.ClassOwner); restricted {
		allowed = ceiling
	}
	listed := len(allowed) > 0
	knowledgeScope := def.KnowledgeFor(principal.ClassOwner)
	defs := r.broker.Definitions()
	out := make([]string, 0, len(defs))
	for i := range defs {
		d := &defs[i]
		if d.Name == codemode.ToolName {
			if listed && slices.Contains(allowed, codemode.ToolName) {
				out = append(out, d.Name)
			}
			continue
		}
		if d.Orchestration || d.Operation != "" || tools.IsOperationEntry(d.Name) {
			continue
		}
		if d.Plugin != nil {
			if def.ListsPlugin(d.Plugin.ID) && (!listed || tools.ListsPluginTool(allowed, d.Name, d.Plugin.ID)) {
				out = append(out, d.Name)
			}
			continue
		}
		if d.Server != "" {
			if tools.ListsTool(allowed, d.Name, d.Server) {
				out = append(out, d.Name)
			}
			continue
		}
		if tools.IsKnowledgeTool(d.Name) {
			if len(knowledgeScope) > 0 {
				out = append(out, d.Name)
			}
			continue
		}
		if d.OptIn {
			continue
		}
		if !listed || slices.Contains(allowed, d.Name) {
			out = append(out, d.Name)
		}
	}
	return out, true
}

func (r childAgentToolResolver) EffectiveDelegatedTools(parentAgentID, targetAgentID string) ([]string, bool) {
	if r.registry == nil || r.broker == nil {
		return nil, false
	}
	parentID := cmp.Or(strings.TrimSpace(parentAgentID), auraagent.DefaultID)
	targetID := cmp.Or(strings.TrimSpace(targetAgentID), parentID)
	parentDef, ok := r.registry.Lookup(parentID)
	if !ok || parentDef.Audience != auraagent.AudienceOwner {
		return nil, false
	}
	targetDef, ok := r.registry.Lookup(targetID)
	if !ok || targetDef.Audience != auraagent.AudienceOwner {
		return nil, false
	}
	if parentDef.HasExplicitDelegation() {
		if targetDef.ID != parentDef.ID && !parentDef.MayDelegateTo(targetDef.ID) {
			return nil, false
		}
		return r.EffectiveOwnerTools(targetDef.ID)
	}
	parentTools, ok := r.EffectiveOwnerTools(parentDef.ID)
	if !ok {
		return nil, false
	}
	targetTools, ok := r.EffectiveOwnerTools(targetDef.ID)
	if !ok {
		return nil, false
	}
	targetSet := make(map[string]struct{}, len(targetTools))
	for _, name := range targetTools {
		targetSet[strings.ToLower(strings.TrimSpace(name))] = struct{}{}
	}
	out := make([]string, 0, min(len(parentTools), len(targetTools)))
	seen := make(map[string]struct{}, min(len(parentTools), len(targetTools)))
	for _, name := range parentTools {
		lower := strings.ToLower(strings.TrimSpace(name))
		if _, ok := targetSet[lower]; !ok {
			continue
		}
		if _, dup := seen[lower]; dup {
			continue
		}
		seen[lower] = struct{}{}
		out = append(out, name)
	}
	slices.Sort(out)
	return out, true
}

type childWakeupAdmitter struct {
	engine   *runtimeengine.Engine
	sessions turnstore.SessionService
	registry *auraagent.Registry
}

func (a *childWakeupAdmitter) AdmitChildWakeup(ctx context.Context, req *child.WakeupTurnRequest) error {
	if a == nil || a.engine == nil || req == nil {
		return child.Errorf(child.ErrorCodeChildUnavailable, "parent turn admitter is not configured")
	}
	ownerID := principal.OwnerID
	if a.sessions != nil && strings.TrimSpace(req.SessionID) != "" {
		if sess, err := a.sessions.Get(ctx, strings.TrimSpace(req.SessionID)); err == nil && strings.TrimSpace(sess.OwnerID) != "" {
			ownerID = strings.TrimSpace(sess.OwnerID)
		}
	}
	specialistID := strings.TrimSpace(req.ChildAgentID)
	specialistName := ""
	if specialistID != "" && a.registry != nil {
		if def, ok := a.registry.Lookup(specialistID); ok && strings.TrimSpace(def.Name) != "" {
			specialistName = strings.TrimSpace(def.Name)
		}
	}
	turnReq := &turn.TurnRequest{
		SessionID:        req.SessionID,
		PrincipalID:      ownerID,
		PrincipalClass:   principal.ClassOwner,
		Origin:           req.Origin,
		Parts:            []runtimeingress.InputPart{{Text: req.Text}},
		ReplyContext:     slices.Clone(req.ReplyContext),
		IdempotencyKey:   req.IdempotencyKey,
		AgentID:          req.AgentID,
		WakeupDepth:      req.WakeupDepth,
		InputTainted:     req.InputTainted,
		InputTaintSource: req.InputTaintSource,
		Wakeup: &turn.WakeupMeta{
			Source:         turn.WakeupSourceChildResult,
			ChildID:        req.ChildID,
			SpecialistID:   specialistID,
			SpecialistName: specialistName,
			ChildState:     req.ChildState,
		},
	}
	_, err := a.engine.Admit(ctx, turnReq)
	return err
}

type execWakeupAdmitter struct {
	engine   *runtimeengine.Engine
	sessions turnstore.SessionService
}

func (a *execWakeupAdmitter) AdmitExecWakeup(ctx context.Context, req *shellexec.WakeupTurnRequest) error {
	if a == nil || a.engine == nil || req == nil {
		return fault.New(shellexec.ErrorCodeExecJobUnavailable, "exec wakeup admitter is not configured")
	}
	ownerID := principal.OwnerID
	if a.sessions != nil && strings.TrimSpace(req.SessionID) != "" {
		if sess, err := a.sessions.Get(ctx, strings.TrimSpace(req.SessionID)); err == nil && strings.TrimSpace(sess.OwnerID) != "" {
			ownerID = strings.TrimSpace(sess.OwnerID)
		}
	}
	turnReq := &turn.TurnRequest{
		SessionID:        req.SessionID,
		PrincipalID:      ownerID,
		PrincipalClass:   principal.ClassOwner,
		Origin:           req.Origin,
		Parts:            []runtimeingress.InputPart{{Text: req.Text}},
		ReplyContext:     slices.Clone(req.ReplyContext),
		IdempotencyKey:   req.IdempotencyKey,
		AgentID:          req.AgentID,
		WakeupDepth:      req.WakeupDepth,
		InputTainted:     req.InputTainted,
		InputTaintSource: req.InputTaintSource,
		Wakeup: &turn.WakeupMeta{
			Source:   turn.WakeupSourceExecResult,
			JobID:    req.JobID,
			JobState: req.JobState,
		},
	}
	_, err := a.engine.Admit(ctx, turnReq)
	return err
}

func (b *build) addHealthCheck(check *health.RegisteredCheck) {
	if b.onServer() {
		b.server.checks = append(b.server.checks, *check)
	}
}

func (b *build) registerModule(name string, mod any) error {
	if tp, ok := mod.(toolbroker.ToolProvider); ok && b.broker != nil {
		if err := b.broker.RegisterProvider(tp); err != nil {
			return err
		}
	}
	if cp, ok := mod.(turn.ContextProvider); ok {
		b.execOpts = append(b.execOpts, harness.WithContextProvider(cp))
	}
	if th, ok := mod.(turn.TurnHook); ok {
		b.turnHooks = append(b.turnHooks, th)
	}
	if oh, ok := mod.(turn.OutcomeHook); ok {
		b.outcomeHooks = append(b.outcomeHooks, oh)
	}
	if to, ok := mod.(toolbroker.ToolObserver); ok {
		b.toolObservers = append(b.toolObservers, to)
	}
	if hp, ok := mod.(health.HealthProvider); ok {
		for _, check := range hp.HealthChecks() {
			if check.Timeout == 0 {
				check.Timeout = time.Duration(b.cfg.Health.CheckTimeout)
			}
			b.addHealthCheck(&check)
		}
	}
	if provider, ok := mod.(operation.Provider); ok {
		b.bindings = append(b.bindings, provider.Bindings()...)
	}
	if provider, ok := mod.(operation.BehaviorProvider); ok {
		b.behaviors = append(b.behaviors, provider.Behaviors()...)
	}
	switch m := mod.(type) {
	case server.Lifecycle:
		if err := b.group.Add(m); err != nil {
			return err
		}
	case io.Closer:
		if err := b.group.Defer(name, func(context.Context) error {
			return m.Close()
		}); err != nil {
			return err
		}
	}
	return nil
}

type limitationEvalPromoter struct {
	store *capabilityeval.SQLiteStore
	vault *secret.Vault
}

func (p *limitationEvalPromoter) ValidatePromoteSpec(_ context.Context, req *limitation.PromoteEvalRequest) (limitation.PromoteEvalPreview, error) {
	canonical, err := capabilityeval.ValidateAndCanonicalizeSpec(req.Kind, req.Spec, p.vault)
	if err != nil {
		if fault.HasCode(err, capabilityeval.ErrorCodeSecretDetected) {
			return limitation.PromoteEvalPreview{}, operation.NotPerformed(string(capabilityeval.ErrorCodeSecretDetected), err)
		}
		return limitation.PromoteEvalPreview{}, operation.NewError(operation.ErrorCodeInputInvalid, err.Error())
	}
	return limitation.PromoteEvalPreview{
		ContentDigest: capabilityeval.ContentDigest(req.Kind, req.AgentID, req.CapabilityGroup, canonical),
	}, nil
}

func (p *limitationEvalPromoter) CreateActiveFromLimitation(ctx context.Context, req *limitation.PromoteEvalRequest) (limitation.PromotedEvalCase, error) {
	canonical, err := capabilityeval.ValidateAndCanonicalizeSpec(req.Kind, req.Spec, p.vault)
	if err != nil {
		if fault.HasCode(err, capabilityeval.ErrorCodeSecretDetected) {
			return limitation.PromotedEvalCase{}, operation.NotPerformed(string(capabilityeval.ErrorCodeSecretDetected), err)
		}
		return limitation.PromotedEvalCase{}, operation.NewError(operation.ErrorCodeInputInvalid, err.Error())
	}
	digest := capabilityeval.ContentDigest(req.Kind, req.AgentID, req.CapabilityGroup, canonical)
	created, err := p.store.CreateActiveFromLimitation(ctx, &capabilityeval.CreateActiveInput{
		Slug:            req.Slug,
		Title:           req.Title,
		CapabilityGroup: req.CapabilityGroup,
		AgentID:         req.AgentID,
		LimitationID:    req.LimitationID,
		Kind:            req.Kind,
		CanonicalSpec:   canonical,
		ContentDigest:   digest,
		Surface:         req.Surface,
	})
	if err != nil {
		return limitation.PromotedEvalCase{}, operation.ModuleFailure[capabilityeval.ErrorCode](err)
	}
	return limitation.PromotedEvalCase{
		ID:            created.ID,
		Slug:          created.Slug,
		Status:        created.Status,
		ContentDigest: created.ContentDigest,
	}, nil
}

func (p *limitationEvalPromoter) IsCaseRetired(ctx context.Context, caseID string) (bool, error) {
	return p.store.IsCaseRetired(ctx, caseID)
}

func (b *build) buildLimitation(_ context.Context) error {
	if !operationGroupEnabled(b.cfg, limitation.GroupName) {
		return nil
	}
	store, err := limitation.NewSQLiteStore(b.db, nil)
	if err != nil {
		return err
	}
	evalStore, err := capabilityeval.NewSQLiteStore(b.db, nil)
	if err != nil {
		return err
	}
	recorder, err := telemetry.NewLimitationRecorder(b.meters())
	if err != nil {
		return err
	}
	vault := b.sharedSecretVault()
	mod, err := limitation.NewModule(&limitation.ModuleDeps{
		Store:     store,
		Config:    b.cfg.Limitations,
		Vault:     vault,
		Logger:    b.logger,
		Telemetry: recorder,
	})
	if err != nil {
		return err
	}
	b.limitationMod = mod
	if b.onServer() && b.server.resilienceEscalation != nil {
		b.server.resilienceEscalation.set(mod)
	}
	ops, err := limitation.NewOperations(&limitation.OperationDeps{
		Store:     store,
		Config:    b.cfg.Limitations,
		Vault:     vault,
		Logger:    b.logger,
		Telemetry: recorder,
		Promoter:  &limitationEvalPromoter{store: evalStore, vault: vault},
	})
	if err != nil {
		return err
	}
	evalCfg := capabilityConfigFromLimitation(b.cfg.Limitations)
	evalRunner, err := newCapabilityEvalRunner(b.cfg, evalStore, b.registry, modelSourceOrNil(b.models), b.prices, b.ledger, recorder, b.logger)
	if err != nil {
		return err
	}
	evalOps, err := capabilityeval.NewOperations(&capabilityeval.OperationDeps{
		Store:  evalStore,
		Runner: evalRunner,
		Config: evalCfg,
		Vault:  vault,
		Logger: b.logger,
	})
	if err != nil {
		return err
	}
	if err := b.registerModule("limitation", mod); err != nil {
		return err
	}
	if err := b.registerModule("limitation-ops", ops); err != nil {
		return err
	}
	if err := b.registerModule("capability-eval-ops", evalOps); err != nil {
		return err
	}
	if !operationGroupEnabled(b.cfg, benchmark.GroupName) {
		return nil
	}
	bmStore, err := benchmark.NewSQLiteStore(b.db, nil)
	if err != nil {
		return err
	}
	bmRecorder, err := telemetry.NewBenchmarkRecorder(b.meters())
	if err != nil {
		return err
	}
	bmRunner, err := newBenchmarkRunner(b.cfg, bmStore, b.registry, modelSourceOrNil(b.models), b.prices, b.ledger, bmRecorder, b.logger)
	if err != nil {
		return err
	}
	bmOps, err := benchmark.NewOperations(&benchmark.OperationDeps{
		Store:       bmStore,
		Runner:      bmRunner,
		Lineage:     &turnstoreLineageAdapter{db: b.db},
		Limitations: &limitationOccurrenceAdapter{store: store},
		Config:      benchmarkConfigFromLimitation(b.cfg.Limitations),
		Vault:       vault,
		Telemetry:   bmRecorder,
		Logger:      b.logger,
	})
	if err != nil {
		return err
	}
	return b.registerModule("benchmark-ops", bmOps)
}

func modelRouteFor(cfg *appconfig.Config, routeName string) model.ModelRoute {
	if cfg != nil {
		if r, ok := cfg.ModelRoutes[routeName]; ok && len(r.Candidates) > 0 {
			return r
		}
	}
	if routeName == "" {
		routeName = "primary"
	}
	return model.SingleCandidateRoute(routeName)
}

func privacyPersonaModes(agents *auraagent.Config) []privacy.PersonaModeInfo {
	if agents == nil || len(agents.Definitions) == 0 {
		return nil
	}
	out := make([]privacy.PersonaModeInfo, 0, len(agents.Definitions))
	for i := range agents.Definitions {
		out = append(out, privacy.PersonaModeInfo{
			ID:          agents.Definitions[i].ID,
			PrivacyMode: agents.Definitions[i].PrivacyMode,
		})
	}
	return out
}

type funcSecretScreen func() []string

func (f funcSecretScreen) Contains(text string) bool {
	if f == nil || text == "" {
		return false
	}
	for _, s := range f() {
		if s != "" && strings.Contains(text, s) {
			return true
		}
	}
	return false
}

type privacyModelSource struct {
	inner         *model.Registry
	cfg           *appconfig.Config
	livePrivacy   *privacy.LiveConfig
	stats         *privacy.Stats
	scrubObserver privacy.ScrubObserver
	broker        *toolbroker.Broker
}

func (s *privacyModelSource) currentPrivacyConfig() privacy.Config {
	if s.livePrivacy != nil {
		return s.livePrivacy.Get()
	}
	if s.cfg != nil {
		return s.cfg.Privacy
	}
	return privacy.Default()
}

func (s *privacyModelSource) LLM(ctx context.Context, name string) (aurallm.LLM, error) {
	inner, err := s.inner.LLM(ctx, name)
	if err != nil {
		return nil, err
	}
	privCfg := s.currentPrivacyConfig()
	if s.cfg == nil || !privCfg.EgressScrub {
		return inner, nil
	}
	if zone := modelNameEgressZone(s.cfg, name); zone == model.EgressZoneLocal {
		return inner, nil
	}
	var edgeAdapter aurallm.LLM
	if s.cfg.Models.Adaptive != nil {
		if edgeRoute := strings.TrimSpace(s.cfg.Models.Adaptive.EdgeRoute); edgeRoute != "" {
			if _, edgeModelName, rErr := model.RouteModelDefinition(s.cfg.Models, s.cfg.ModelRoutes, edgeRoute); rErr == nil {
				if a, aErr := s.inner.LLM(ctx, edgeModelName); aErr == nil {
					edgeAdapter = a
				}
			}
		}
	}
	return privacy.NewScrubbingAdapter(&privacy.ScrubbingAdapterOptions{
		Inner:        inner,
		Config:       privCfg,
		EgressZone:   model.EgressZoneCloud,
		SecretSource: &strictSecretSource{cfg: s.cfg},
		EdgeAdapter:  edgeAdapter,
		Tools:        brokerToolLookup{broker: s.broker},
		Stats:        s.stats,
		Observer:     s.scrubObserver,
	})
}

func modelNameEgressZone(cfg *appconfig.Config, name string) string {
	if cfg == nil {
		return model.EgressZoneCloud
	}
	if _, ok := cfg.ModelRoutes[name]; ok {
		return routeEgressZone(cfg, name)
	}
	if def, ok := cfg.Models.Definitions[name]; ok {
		return def.Capabilities.EffectiveEgressZone()
	}
	for defKey := range cfg.Models.Definitions {
		def := cfg.Models.Definitions[defKey]
		if def.Model == name {
			return def.Capabilities.EffectiveEgressZone()
		}
	}
	return model.EgressZoneCloud
}

func (b *build) rawBackgroundModels() model.RawModelSource {
	if b.models == nil {
		return nil
	}
	if b.cfg == nil || (b.privacyLiveCfg == nil && !b.cfg.Privacy.EgressScrub) {
		return b.models
	}
	var obs privacy.ScrubObserver
	if b.privacyRecorder != nil {
		obs = func(ctx context.Context, class string, count int) {
			b.privacyRecorder.RecordScrubReplacements(ctx, class, count)
		}
	}
	return &privacyModelSource{
		inner:         b.models,
		cfg:           b.cfg,
		livePrivacy:   b.privacyLiveCfg,
		stats:         b.privacyStats,
		scrubObserver: obs,
		broker:        b.broker,
	}
}

func staticModelConfigFunc(cfg *appconfig.Config) func() (model.Config, map[string]model.ModelRoute) {
	if cfg == nil {
		return nil
	}
	modelsCfg := cfg.Models
	routesCfg := cfg.ModelRoutes
	return func() (model.Config, map[string]model.ModelRoute) {
		return modelsCfg, routesCfg
	}
}

func newBudgetedModelSource(
	raw model.RawModelSource,
	ledger *usage.Ledger,
	cfgFn func() (model.Config, map[string]model.ModelRoute),
	attr *usage.Attribution,
	logger *slog.Logger,
) *model.BudgetedSource {
	if raw == nil {
		return nil
	}
	var baseAttr usage.Attribution
	if attr != nil {
		baseAttr = *attr
	}
	src, err := model.NewBudgetedSource(&model.BudgetedSourceOptions{
		Source:      raw,
		Ledger:      ledger,
		Config:      cfgFn,
		Attribution: baseAttr,
		Logger:      logger,
	})
	if err != nil {
		return nil
	}
	return src
}

func budgetedSourceOrNil(s *model.BudgetedSource) harness.ModelSource {
	if s == nil {
		return nil
	}
	return s
}

func (b *build) budgetedModels() *model.BudgetedSource {
	return b.budgetedModelsFor(&usage.Attribution{
		PrincipalID:    principal.OwnerID,
		PrincipalClass: string(principal.ClassOwner),
		BudgetPool:     usage.PoolChat,
	})
}

func (b *build) budgetedModelsFor(attr *usage.Attribution) *model.BudgetedSource {
	return newBudgetedModelSource(b.rawBackgroundModels(), b.ledger, b.liveModelConfigFunc(), attr, b.logger)
}

func (b *build) providerDisplayName(agentID string) string {
	var modelsCfg model.Config
	var routesCfg map[string]model.ModelRoute
	if b.onServer() {
		modelsCfg, routesCfg = b.liveModelConfigFunc()()
	} else if b.cfg != nil {
		modelsCfg, routesCfg = b.cfg.Models, b.cfg.ModelRoutes
	}
	route := ""
	if b.registry != nil && strings.TrimSpace(agentID) != "" {
		if def, ok := b.registry.Lookup(agentID); ok {
			route = strings.TrimSpace(def.ModelRoute)
		}
	}
	defID, _, err := model.ResolveRouteTarget(modelsCfg, routesCfg, route)
	if err != nil || defID == "" {
		defID, _, _ = model.ResolveDefaultTarget(modelsCfg, routesCfg)
	}
	def, ok := modelsCfg.Definitions[defID]
	if !ok {
		return ""
	}
	if resolved, rErr := modelsCfg.ResolveDefinition(&def); rErr == nil {
		return model.ProviderDisplayName(resolved.ProviderName, resolved.Protocol)
	}
	return model.ProviderDisplayName(def.Provider, def.Protocol)
}

func routeEgressZone(cfg *appconfig.Config, routeName string) string {
	route := modelRouteFor(cfg, routeName)
	if len(route.Candidates) == 0 || cfg == nil {
		return model.EgressZoneCloud
	}
	for _, c := range route.Candidates {
		def, ok := cfg.Models.Definitions[c]
		if !ok || def.Capabilities.EffectiveEgressZone() != model.EgressZoneLocal {
			return model.EgressZoneCloud
		}
	}
	return model.EgressZoneLocal
}

type brokerToolLookup struct {
	broker *toolbroker.Broker
}

func (l brokerToolLookup) Lookup(name string) (*tools.Definition, bool) {
	if l.broker == nil {
		return nil, false
	}
	def, ok := l.broker.Definition(name, "")
	if !ok {
		return nil, false
	}
	return &def, true
}

func adaptiveModelResolver(
	cfg *appconfig.Config,
	liveCfg *atomic.Pointer[appconfig.Config],
	secretSrc secret.Source,
	registry *model.Registry,
	routeModel func(route string) (string, error),
	logger *slog.Logger,
	observer func(ctx context.Context, decision model.AdaptiveDecision),
	effortObserver func(ctx context.Context, decision model.EffortDecision),
	livePrivacy *privacy.LiveConfig,
	privacyStats *privacy.Stats,
	scrubObserver privacy.ScrubObserver,
	broker *toolbroker.Broker,
) func(ctx context.Context, definition *auraagent.Definition, deepModelName string, deepModel aurallm.LLM) (aurallm.LLM, error) {
	if cfg == nil || registry == nil || routeModel == nil {
		return nil
	}
	return func(ctx context.Context, definition *auraagent.Definition, deepModelName string, deepModel aurallm.LLM) (aurallm.LLM, error) {
		curCfg := cfg
		if liveCfg != nil {
			if loaded := liveCfg.Load(); loaded != nil {
				curCfg = loaded
			}
		}
		privCfg := curCfg.Privacy
		if livePrivacy != nil {
			privCfg = livePrivacy.Get()
		}
		var policy model.AdaptiveConfig
		if curCfg.Models.Adaptive != nil {
			policy = *curCfg.Models.Adaptive
		}
		enabled := policy.Enabled
		edgeRouteName := strings.TrimSpace(policy.EdgeRoute)
		fastRouteName := strings.TrimSpace(policy.FastRoute)
		deepRouteName := strings.TrimSpace(policy.DeepRoute)
		personaPrivacyMode := ""
		if definition != nil {
			personaPrivacyMode = definition.PrivacyMode
			if definition.AdaptiveRouting != nil {
				if definition.AdaptiveRouting.Enabled != nil {
					enabled = *definition.AdaptiveRouting.Enabled
				}
				if f := strings.TrimSpace(definition.AdaptiveRouting.FastRoute); f != "" {
					fastRouteName = f
				}
				if d := strings.TrimSpace(definition.AdaptiveRouting.DeepRoute); d != "" {
					deepRouteName = d
				}
			}
		}

		var edgeAdapter aurallm.LLM
		if edgeRouteName != "" {
			if edgeModelName, err := routeModel(edgeRouteName); err == nil {
				if a, err := registry.LLM(ctx, edgeModelName); err == nil {
					edgeAdapter = a
				}
			}
		}

		effectivePrivacy := privacy.ResolveEffectiveMode(privCfg.EgressScrub, personaPrivacyMode)
		wrapCloud := func(inner aurallm.LLM, routeName string) (aurallm.LLM, error) {
			if inner == nil {
				return nil, nil
			}
			zone := routeEgressZone(curCfg, routeName)
			if zone == model.EgressZoneLocal {
				return inner, nil
			}
			src := secretSrc
			if src == nil {
				src = &strictSecretSource{liveCfg: liveCfg, cfg: curCfg}
			}
			return privacy.NewScrubbingAdapter(&privacy.ScrubbingAdapterOptions{
				Inner:        inner,
				Config:       privCfg,
				PersonaMode:  personaPrivacyMode,
				EgressZone:   zone,
				SecretSource: src,
				EdgeAdapter:  edgeAdapter,
				Tools:        brokerToolLookup{broker: broker},
				Stats:        privacyStats,
				Observer:     scrubObserver,
			})
		}

		if deepRouteName == "" {
			if definition != nil && definition.ModelRoute != "" {
				deepRouteName = definition.ModelRoute
			} else {
				deepRouteName = "primary"
			}
		}

		if !enabled || fastRouteName == "" {
			wrappedDeep, err := wrapCloud(deepModel, deepRouteName)
			if err != nil {
				return nil, err
			}
			if effectivePrivacy == privacy.ModeLocalOnly || edgeAdapter != nil {
				return model.NewAdaptiveRouteAdapter(&model.AdaptiveRouteOptions{
					Name:              deepRouteName,
					EdgeRouteName:     edgeRouteName,
					EdgeRoute:         modelRouteFor(curCfg, edgeRouteName),
					EdgeAdapter:       edgeAdapter,
					FastRouteName:     deepRouteName,
					FastRoute:         modelRouteFor(curCfg, deepRouteName),
					FastAdapter:       wrappedDeep,
					DeepRouteName:     deepRouteName,
					DeepRoute:         modelRouteFor(curCfg, deepRouteName),
					DeepAdapter:       wrappedDeep,
					Definitions:       curCfg.Models.Definitions,
					Providers:         curCfg.Models.Providers,
					Circuits:          registry.Circuits(),
					Policy:            policy,
					PrivacyMode:       personaPrivacyMode,
					GlobalEgressScrub: privCfg.EgressScrub,
					Logger:            logger,
					Observer:          observer,
					EffortObserver:    effortObserver,
				})
			}
			return wrappedDeep, nil
		}
		fastModelName, err := routeModel(fastRouteName)
		if err != nil {
			return nil, err
		}
		fastAdapter, err := registry.LLM(ctx, fastModelName)
		if err != nil {
			return nil, err
		}
		fastAdapter, err = wrapCloud(fastAdapter, fastRouteName)
		if err != nil {
			return nil, err
		}
		resolvedDeep := deepModel
		if overrideDeep := strings.TrimSpace(policy.DeepRoute); overrideDeep != "" || (definition != nil && definition.AdaptiveRouting != nil && strings.TrimSpace(definition.AdaptiveRouting.DeepRoute) != "") {
			overrideDeepName, err := routeModel(deepRouteName)
			if err != nil {
				return nil, err
			}
			if overrideDeepName != deepModelName {
				resolvedDeep, err = registry.LLM(ctx, overrideDeepName)
				if err != nil {
					return nil, err
				}
			}
		}
		resolvedDeep, err = wrapCloud(resolvedDeep, deepRouteName)
		if err != nil {
			return nil, err
		}
		return model.NewAdaptiveRouteAdapter(&model.AdaptiveRouteOptions{
			Name:              deepRouteName,
			EdgeRouteName:     edgeRouteName,
			EdgeRoute:         modelRouteFor(curCfg, edgeRouteName),
			EdgeAdapter:       edgeAdapter,
			FastRouteName:     fastRouteName,
			FastRoute:         modelRouteFor(curCfg, fastRouteName),
			FastAdapter:       fastAdapter,
			DeepRouteName:     deepRouteName,
			DeepRoute:         modelRouteFor(curCfg, deepRouteName),
			DeepAdapter:       resolvedDeep,
			Definitions:       curCfg.Models.Definitions,
			Providers:         curCfg.Models.Providers,
			Circuits:          registry.Circuits(),
			Policy:            policy,
			PrivacyMode:       personaPrivacyMode,
			GlobalEgressScrub: privCfg.EgressScrub,
			Logger:            logger,
			Observer:          observer,
			EffortObserver:    effortObserver,
		})
	}
}

func (b *build) buildMemory(ctx context.Context) error {
	cfg, logger := b.cfg, b.logger
	if !operationGroupEnabled(cfg, memory.GroupName) {
		return nil
	}
	var observer memory.Observer
	if b.onServer() {
		recorder, err := telemetry.NewMemoryRecorder(b.meters())
		if err != nil {
			return err
		}
		observer = memoryRecorderObserver(recorder)
	}
	embedClient, embedSettings, err := buildMemoryEmbedding(cfg, nil)
	if err != nil {
		return err
	}
	stage1Holder := &stage1ProfileConsolidatorHolder{}
	b.modules.stage1ProfileCon = stage1Holder
	consModels := b.budgetedModelsFor(&usage.Attribution{
		PrincipalID:    principal.OwnerID,
		PrincipalClass: string(principal.ClassOwner),
		BudgetPool:     usage.PoolConsolidation,
	})
	consSvc, err := buildMemoryConsolidation(cfg, b.liveCfg, b.db, consModels, b.ledger, b.sharedSecretVault(), stage1Holder, logger)
	if err != nil {
		return err
	}
	mod, err := memory.New(ctx, &memory.Deps{
		Config:          cfg.Memory,
		DB:              b.db,
		Sessions:        turnstore.NewSessionService(b.db),
		TaintMarks:      turnstore.NewTaintReader(b.db),
		LiveWindow:      &compactionLiveWindow{events: turnstore.NewEventKindReader(b.db), enabled: cfg.Context != nil && cfg.Context.Enabled},
		Scopes:          b.registry,
		Secrets:         b.sharedSecretVault(),
		SecretSource:    b.liveStrictSecretSource(),
		Embedder:        embedClient,
		Embedding:       embedSettings,
		Models:          budgetedSourceOrNil(b.budgetedModels()),
		ModelConfig:     &cfg.Models,
		ModelRoutes:     cfg.ModelRoutes,
		LiveModelConfig: b.liveModelConfigFunc(),
		Observer:        observer,
		Consolidation:   consSvc,
		CheckTimeout:    time.Duration(cfg.Health.CheckTimeout),
		Logger:          logger,
	})
	if err != nil {
		return err
	}
	if err := b.registerModule("memory", mod); err != nil {
		return err
	}
	b.modules.memoryMod = mod
	if !b.onServer() {
		return nil
	}
	if loop := mod.PurgeLoop(); loop != nil {
		if err := b.group.Add(server.Background("memory_purge", loop)); err != nil {
			return err
		}
	}
	if embedLoop := mod.EmbedLoop(); embedLoop != nil {
		if err := b.group.Add(server.Background("memory_embedding", embedLoop)); err != nil {
			return err
		}
	}
	if consLoop := mod.ConsolidationLoop(); consLoop != nil {
		if err := b.group.Add(server.Background("memory_consolidation", consLoop)); err != nil {
			return err
		}
	}
	if summaryLoop := mod.SummaryLoop(); summaryLoop != nil {
		if err := b.group.Add(server.Background("memory_summary", summaryLoop)); err != nil {
			return err
		}
	}
	return nil
}

type consolidationEpisodeAdapter struct {
	store *memory.SQLiteStore
}

func (a consolidationEpisodeAdapter) ListEpisodeScopes(ctx context.Context, ownerID string) ([]string, error) {
	if a.store == nil {
		return []string{}, nil
	}
	return a.store.ListEpisodeScopes(ctx, ownerID)
}

func (a consolidationEpisodeAdapter) ListEpisodesSince(ctx context.Context, ownerID, agentID string, afterCreatedAt time.Time, afterID string, limit int) ([]memoryconsolidation.Episode, error) {
	if a.store == nil {
		return []memoryconsolidation.Episode{}, nil
	}
	eps, err := a.store.ListEpisodesSince(ctx, ownerID, agentID, afterCreatedAt, afterID, limit, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	out := make([]memoryconsolidation.Episode, 0, len(eps))
	for i := range eps {
		out = append(out, memoryconsolidation.Episode{
			ID:           eps[i].ID,
			OwnerID:      eps[i].OwnerID,
			AgentID:      eps[i].AgentID,
			SessionID:    eps[i].SessionID,
			Kind:         eps[i].Kind,
			FromSequence: eps[i].FromSequence,
			ToSequence:   eps[i].ToSequence,
			Content:      eps[i].Content,
			Tainted:      eps[i].Tainted,
			CreatedAt:    eps[i].CreatedAt,
		})
	}
	return out, nil
}

type consolidationEntityAdapter struct {
	store *profile.SQLiteStore
}

func (a consolidationEntityAdapter) UpsertEntity(ctx context.Context, ownerID, agentID string, input *memoryconsolidation.EntityInput) (memoryconsolidation.Entity, error) {
	if a.store == nil || input == nil {
		return memoryconsolidation.Entity{}, errors.New("profile entity store unavailable")
	}
	ent, err := a.store.UpsertEntity(ctx, ownerID, agentID, &profile.EntityLinkInput{
		Kind:    input.Kind,
		Name:    input.Name,
		Aliases: input.Aliases,
		Summary: input.Summary,
	}, input.TaintSource, time.Now().UTC())
	if err != nil {
		return memoryconsolidation.Entity{}, err
	}
	return memoryconsolidation.Entity{
		ID:            ent.ID,
		OwnerID:       ent.OwnerID,
		AgentID:       ent.AgentID,
		Kind:          ent.Kind,
		CanonicalName: ent.CanonicalName,
		CanonicalKey:  ent.CanonicalKey,
		Aliases:       ent.Aliases,
		Summary:       ent.Summary,
		TaintSource:   ent.TaintSource,
	}, nil
}

func (a consolidationEntityAdapter) ListEntities(ctx context.Context, ownerID string, agentIDs []string, kind, query string, limit int) ([]memoryconsolidation.Entity, error) {
	if a.store == nil {
		return []memoryconsolidation.Entity{}, nil
	}
	list, err := a.store.ListEntities(ctx, ownerID, agentIDs, kind, query, limit)
	if err != nil {
		return nil, err
	}
	out := make([]memoryconsolidation.Entity, 0, len(list))
	for i := range list {
		e := list[i].Entity
		out = append(out, memoryconsolidation.Entity{
			ID:            e.ID,
			OwnerID:       e.OwnerID,
			AgentID:       e.AgentID,
			Kind:          e.Kind,
			CanonicalName: e.CanonicalName,
			CanonicalKey:  e.CanonicalKey,
			Aliases:       e.Aliases,
			Summary:       e.Summary,
			TaintSource:   e.TaintSource,
		})
	}
	return out, nil
}

type stage1ProfileConsolidatorHolder struct {
	target atomic.Pointer[profile.Consolidator]
}

func (h *stage1ProfileConsolidatorHolder) ConsolidateStage1(ctx context.Context, ownerID string, agents []string) error {
	if h == nil {
		return errors.New("stage1 profile consolidator holder is not initialized")
	}
	c := h.target.Load()
	if c == nil {
		return nil
	}
	_, err := c.RunOnce(ctx, profile.ConsolidateOptions{
		OwnerID: ownerID,
		Agents:  agents,
	}, time.Now().UTC())
	return err
}

type consolidationIdleTracker struct {
	db *sql.DB
}

func (t consolidationIdleTracker) LastInteractiveTurn(ctx context.Context, ownerID string) (time.Time, bool) {
	if t.db == nil || strings.TrimSpace(ownerID) == "" {
		return time.Time{}, false
	}
	var raw sql.NullString
	err := sqlite.Conn(ctx, t.db).QueryRowContext(ctx,
		`SELECT MAX(updated_at) FROM session
		 WHERE owner_id = ?
		   AND origin NOT IN ('cron','proactive','workflow','child','self_improvement')`,
		strings.TrimSpace(ownerID),
	).Scan(&raw)
	if err != nil || !raw.Valid || strings.TrimSpace(raw.String) == "" {
		return time.Time{}, false
	}
	parsed, perr := sqlite.ParseTime(raw.String)
	if perr != nil {
		return time.Time{}, false
	}
	return parsed.UTC(), true
}

type consolidationTaintSpanAdapter struct {
	db     *sql.DB
	reader turnstore.TaintReader
}

func (a consolidationTaintSpanAdapter) HasTaintInSpan(ctx context.Context, ownerID, sessionID string, _, toSeq int64) (bool, error) {
	sid := strings.TrimSpace(sessionID)
	owner := strings.TrimSpace(ownerID)
	if a.db == nil || a.reader == nil || sid == "" || owner == "" {
		return true, nil
	}
	conn := sqlite.Conn(ctx, a.db)
	var sessionOwner string
	err := conn.QueryRowContext(ctx, `SELECT owner_id FROM session WHERE id = ?`, sid).Scan(&sessionOwner)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return true, sqlite.Classify(fmt.Errorf("check consolidation session owner: %w", err))
	}
	if sessionOwner != owner {
		return true, nil
	}
	var taintedDocs int
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM memory_document WHERE owner_id = ? AND session_id = ? AND (tainted IS NULL OR tainted != 0)`,
		owner, sid,
	).Scan(&taintedDocs); err != nil {
		return true, sqlite.Classify(fmt.Errorf("check consolidation session tainted documents: %w", err))
	}
	if taintedDocs > 0 {
		return true, nil
	}
	checkSeq := uint64(math.MaxInt64)
	if toSeq > 0 {
		checkSeq = uint64(toSeq)
	}
	_, tainted, err := a.reader.SessionTaintAt(ctx, sid, checkSeq, owner)
	return tainted, err
}

type lazyConsolidationCaller struct {
	liveCfg *atomic.Pointer[appconfig.Config]
	cfg     *appconfig.Config
	models  *model.BudgetedSource
}

func (c *lazyConsolidationCaller) currentConfig() *appconfig.Config {
	if c == nil {
		return nil
	}
	if c.liveCfg != nil {
		if cur := c.liveCfg.Load(); cur != nil {
			return cur
		}
	}
	return c.cfg
}

func (c *lazyConsolidationCaller) Extract(ctx context.Context, input *memoryconsolidation.ExtractionInput) (memoryconsolidation.ExtractionResult, error) {
	if c == nil || c.models == nil {
		return memoryconsolidation.ExtractionResult{}, fault.New(memoryconsolidation.ErrorCodeUnavailable, "consolidation model caller is not configured")
	}
	cfg := c.currentConfig()
	if cfg == nil {
		return memoryconsolidation.ExtractionResult{}, fault.New(memoryconsolidation.ErrorCodeUnavailable, "consolidation config is unavailable")
	}
	role := strings.TrimSpace(cfg.Models.Routing["auxiliary"])
	if role == "" {
		role = "auxiliary"
	}
	_, target, err := model.ResolveRouteTarget(cfg.Models, cfg.ModelRoutes, role)
	if err != nil {
		var ok bool
		_, target, ok = model.ResolveDefaultTarget(cfg.Models, cfg.ModelRoutes)
		if !ok {
			return memoryconsolidation.ExtractionResult{}, fault.New(memoryconsolidation.ErrorCodeUnavailable, "consolidation model is not configured")
		}
	}
	consLLM, lerr := c.models.LLMWithAttribution(ctx, target, &usage.Attribution{
		BudgetPool:     usage.PoolConsolidation,
		PrincipalID:    principal.OwnerID,
		PrincipalClass: string(principal.ClassOwner),
	})
	if lerr != nil || consLLM == nil {
		return memoryconsolidation.ExtractionResult{}, fault.New(memoryconsolidation.ErrorCodeUnavailable, "consolidation model is unavailable")
	}
	ext, eerr := memoryconsolidation.NewLLMExtractor(consLLM)
	if eerr != nil {
		return memoryconsolidation.ExtractionResult{}, eerr
	}
	return ext.Extract(ctx, input)
}

func buildMemoryConsolidation(
	cfg *appconfig.Config,
	liveCfg *atomic.Pointer[appconfig.Config],
	db *sql.DB,
	models *model.BudgetedSource,
	ledger *usage.Ledger,
	vault *secret.Vault,
	stage1 memoryconsolidation.ProfileConsolidator,
	logger *slog.Logger,
) (*memoryconsolidation.Service, error) {
	store, err := memoryconsolidation.NewSQLiteStore(db)
	if err != nil {
		return nil, err
	}
	memStore, err := memory.NewSQLiteStore(db, turnstore.NewSessionService(db))
	if err != nil {
		return nil, err
	}
	profStore, err := profile.NewSQLiteStore(db)
	if err != nil {
		return nil, err
	}
	var caller memoryconsolidation.ModelCaller
	if models != nil {
		caller = &lazyConsolidationCaller{
			liveCfg: liveCfg,
			cfg:     cfg,
			models:  models,
		}
	}
	if vault == nil {
		vault = resolvedAllSecrets(cfg)
	}
	return memoryconsolidation.NewService(&memoryconsolidation.ServiceDeps{
		Config:              cfg.Memory.Consolidation,
		Store:               store,
		Episodes:            consolidationEpisodeAdapter{store: memStore},
		Entities:            consolidationEntityAdapter{store: profStore},
		ProfileConsolidator: stage1,
		Budget:              ledger,
		TaintSpan:           consolidationTaintSpanAdapter{db: db, reader: turnstore.NewTaintReader(db)},
		Caller:              caller,
		Secrets:             vault,
		Idle:                consolidationIdleTracker{db: db},
		Logger:              logger,
	})
}

func memoryRecorderObserver(recorder *telemetry.MemoryRecorder) memory.Observer {
	if recorder == nil {
		return nil
	}
	return func(ctx context.Context, observation *memory.Observation) {
		recorder.Record(ctx, &telemetry.MemoryObservation{
			Outcome:     observation.Outcome,
			Mode:        observation.Mode,
			Summarized:  observation.Summarized,
			Documents:   observation.Documents,
			Screened:    observation.Screened,
			ModelSystem: observation.ModelProtocol,
			Duration:    observation.Duration,
		})
	}
}

const compactionLiveWindowScanLimit = 16

type compactionLiveWindow struct {
	events  turnstore.EventKindReader
	enabled bool
}

func (w *compactionLiveWindow) CompactedUpTo(ctx context.Context, sessionID string) (endSequence uint64, compacted bool, err error) {
	if w == nil {
		return 0, false, errors.New("compaction live window is not initialized")
	}
	if !w.enabled || w.events == nil || strings.TrimSpace(sessionID) == "" {
		return 0, false, nil
	}
	rows, err := w.events.LatestByKind(ctx, sessionID, compaction.SummaryKind, compactionLiveWindowScanLimit)
	if err != nil {
		return 0, false, err
	}
	var maxEnd uint64
	for i := range rows {
		var envelope struct {
			Source struct {
				EndSequence uint64 `json:"end_sequence"`
			} `json:"source"`
		}
		if err := json.Unmarshal(rows[i].Payload, &envelope); err != nil {
			continue
		}
		if envelope.Source.EndSequence > maxEnd {
			maxEnd = envelope.Source.EndSequence
		}
	}
	if maxEnd == 0 {
		return 0, false, nil
	}
	return maxEnd, true, nil
}

type memoryStoreEpisodeAdapter struct {
	store *memory.SQLiteStore
}

func (a memoryStoreEpisodeAdapter) ListEpisodeScopes(ctx context.Context, ownerID string) ([]string, error) {
	if a.store == nil {
		return []string{}, nil
	}
	return a.store.ListEpisodeScopes(ctx, ownerID)
}

func (a memoryStoreEpisodeAdapter) ListEpisodesSince(ctx context.Context, ownerID, agentID string, afterCreatedAt time.Time, afterID string, limit int) ([]profile.Episode, error) {
	if a.store == nil {
		return []profile.Episode{}, nil
	}
	eps, err := a.store.ListEpisodesSince(ctx, ownerID, agentID, afterCreatedAt, afterID, limit, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	return convertMemoryEpisodes(eps), nil
}

func convertMemoryEpisodes(eps []memory.Episode) []profile.Episode {
	out := make([]profile.Episode, 0, len(eps))
	for i := range eps {
		out = append(out, profile.Episode{
			ID:           eps[i].ID,
			OwnerID:      eps[i].OwnerID,
			AgentID:      eps[i].AgentID,
			SessionID:    eps[i].SessionID,
			Kind:         eps[i].Kind,
			FromSequence: eps[i].FromSequence,
			ToSequence:   eps[i].ToSequence,
			Content:      eps[i].Content,
			Tainted:      eps[i].Tainted,
			CreatedAt:    eps[i].CreatedAt,
		})
	}
	return out
}

type memoryEpisodeAdapter struct {
	mod *memory.Module
}

func (a memoryEpisodeAdapter) ListEpisodeScopes(ctx context.Context, ownerID string) ([]string, error) {
	if a.mod == nil {
		return []string{}, nil
	}
	return a.mod.ListEpisodeScopes(ctx, ownerID)
}

func (a memoryEpisodeAdapter) ListEpisodesSince(ctx context.Context, ownerID, agentID string, afterCreatedAt time.Time, afterID string, limit int) ([]profile.Episode, error) {
	if a.mod == nil {
		return []profile.Episode{}, nil
	}
	eps, err := a.mod.ListEpisodesSince(ctx, ownerID, agentID, afterCreatedAt, afterID, limit)
	if err != nil {
		return nil, err
	}
	return convertMemoryEpisodes(eps), nil
}

func (b *build) buildProfile(ctx context.Context) error {
	cfg := b.cfg
	if !operationGroupEnabled(cfg, profile.GroupName) {
		return nil
	}
	embedClient, embedSettings, err := buildProfileEmbedding(cfg, nil)
	if err != nil {
		return err
	}
	var episodes profile.EpisodeReader
	if b.modules.memoryMod != nil {
		episodes = memoryEpisodeAdapter{mod: b.modules.memoryMod}
	}
	liveModelsFn := b.liveModelConfigFunc()
	mod, err := profile.New(ctx, &profile.Deps{
		Config:          *cfg.Profile,
		DB:              b.db,
		Sessions:        turnstore.NewSessionService(b.db),
		Events:          turnstore.NewEventStore(b.db),
		TaintReader:     turnstore.NewTaintReader(b.db),
		Scopes:          b.registry,
		Episodes:        episodes,
		UsageLedger:     b.ledger,
		Models:          budgetedSourceOrNil(b.budgetedModels()),
		ModelConfig:     cfg.Models,
		ModelRoutes:     cfg.ModelRoutes,
		LiveModelConfig: func() (model.Config, model.Routes) { mc, mr := liveModelsFn(); return mc, mr },
		Scanner:         b.sharedSecretVault(),
		SecretSource:    b.liveStrictSecretSource(),
		Embedder:        embedClient,
		Embedding:       embedSettings,
		Owner:           cfg.Owner,
		Meters:          b.meters(),
		CheckTimeout:    time.Duration(cfg.Health.CheckTimeout),
		Logger:          b.logger,
	})
	if err != nil {
		return err
	}
	b.profileStore = mod.Store()
	if err := b.registerModule("profile", mod); err != nil {
		return err
	}
	if b.modules.stage1ProfileCon != nil {
		b.modules.stage1ProfileCon.target.Store(mod.Consolidator())
	}
	if err := b.group.Add(server.Background("profile_extraction", mod.Run)); err != nil {
		return err
	}
	if cfg.Memory.Enabled && cfg.Memory.Consolidation.Enabled {
		return nil
	}
	return b.group.Add(server.Background("profile_consolidator", mod.RunConsolidator))
}

func buildRegistryClient(cfg *appconfig.Config) (*auraregistry.Client, error) {
	if cfg == nil {
		return nil, errors.New("config is required")
	}
	dataRoot, err := storage.ResolveDataRoot(&cfg.Storage)
	if err != nil {
		return nil, err
	}
	return auraregistry.NewClient(cfg.Registry, dataRoot, nil)
}

func (b *build) ensureRegistryClient() (*auraregistry.Client, error) {
	if b.registryClient != nil {
		return b.registryClient, nil
	}
	client, err := buildRegistryClient(b.cfg)
	if err != nil {
		return nil, err
	}
	b.registryClient = client
	return client, nil
}

func (b *build) buildSkills(ctx context.Context) error {
	if b.cfg.Skills == nil || !b.cfg.Skills.Enabled {
		return nil
	}
	var scriptRunner *skills.ScriptRunnerConfig
	if b.cfg.Tools != nil && len(b.cfg.Skills.Roots) > 0 {
		scriptRunner = &skills.ScriptRunnerConfig{
			StagingDir:     filepath.Join(b.cfg.Skills.Roots[0], ".staging"),
			Timeout:        time.Duration(b.cfg.Tools.Exec.Timeout),
			MaxStdoutBytes: b.cfg.Tools.Exec.MaxStdoutBytes,
			MaxStderrBytes: b.cfg.Tools.Exec.MaxStderrBytes,
			TaintTracker:   b.workspaceTracker,
		}
	}
	regClient, err := b.ensureRegistryClient()
	if err != nil {
		return err
	}
	mod, err := skills.New(ctx, &skills.ModuleDeps{
		Config:       b.cfg.Skills,
		DB:           b.db,
		Activations:  &skillActivationLog{events: turnstore.NewEventKindReader(b.db)},
		SecretSource: b.liveStrictSecretSource(),
		ScriptRunner: scriptRunner,
		Registry:     regClient,
		Logger:       b.logger,
	})
	if err != nil {
		return err
	}
	if err := b.registerModule("skills", mod); err != nil {
		return err
	}
	b.skillsEngine = mod.Engine()
	if len(b.cfg.Skills.Roots) > 0 {
		b.skillsRoot = b.cfg.Skills.Roots[0]
	}
	b.modules.skillRenderer = mod.Renderer()
	b.modules.skills = mod.ChatCommands()
	if b.onServer() && b.server.commandSkills != nil {
		b.server.commandSkills.bind(b.modules.skills)
	}
	return nil
}

type skillActivationLog struct {
	events turnstore.EventKindReader
}

func (l *skillActivationLog) Activations(ctx context.Context, sessionID string, limit int) ([]turn.SkillActivation, error) {
	events, err := l.events.LatestByKind(ctx, sessionID, turn.EventKindSkillActivated, limit)
	if err != nil {
		return nil, err
	}
	out := make([]turn.SkillActivation, 0, len(events))
	for i := range events {
		var activation turn.SkillActivation
		if err := json.Unmarshal(events[i].Payload, &activation); err != nil || activation.SkillID == "" {
			continue
		}
		out = append(out, activation)
	}
	return out, nil
}

func (b *build) buildKnowledgeOperations() (*knowledge.Service, error) {
	service, err := newKnowledgeService(b.cfg, b.db, nil)
	if err != nil {
		return nil, err
	}
	operations, err := knowledge.NewOperations(&knowledge.OperationDeps{Service: service, Logger: b.logger})
	if err != nil {
		return nil, err
	}
	if err := b.registerModule("knowledge_operations", operations); err != nil {
		return nil, err
	}
	return service, nil
}

func (b *build) buildKnowledge(ctx context.Context) error {
	if b.onServer() {
		service, err := b.buildKnowledgeOperations()
		if err != nil {
			return err
		}
		syncer, err := knowledge.NewFolderSyncer(&knowledge.FolderSyncerDeps{
			Service: service,
			Logger:  b.logger,
		})
		if err != nil {
			return err
		}
		if err := b.group.Add(server.Background("knowledge_folder_sync", syncer.Run)); err != nil {
			return err
		}
	}
	scopes := personaKnowledgeScopes(b.cfg.Agents)
	dbPath, _, _, err := storage.ResolvePaths(&b.cfg.Storage)
	if err != nil {
		return err
	}
	mod, err := knowledge.New(ctx, &knowledge.ModuleDeps{
		Config:       b.cfg.Knowledge,
		DBPath:       dbPath,
		DB:           b.db,
		Scopes:       scopes,
		Secrets:      &knowledgeSecrets{liveCfg: b.liveCfg, cfg: b.cfg, vault: b.sharedSecretVault()},
		CheckTimeout: time.Duration(b.cfg.Health.CheckTimeout),
		Logger:       b.logger,
	})
	if err != nil {
		return err
	}
	b.modules.knowledgeMod = mod
	if err := b.registerModule("knowledge", mod); err != nil {
		_ = mod.Close()
		return err
	}
	if run := mod.VectorLoader(); run != nil {
		if err := b.group.Add(server.Background("knowledge_vectors", run)); err != nil {
			return err
		}
	}
	return nil
}

func (b *build) buildInterpreter(ctx context.Context) error {
	cfg, logger := b.cfg, b.logger
	if b.broker == nil || !interpreterEnabled(b.result.CapabilityReport) {
		return nil
	}
	dataRoot, err := storage.ResolveDataRoot(&cfg.Storage)
	if err != nil {
		return err
	}
	var observer codeexec.Observer
	if b.onServer() {
		recorder, err := telemetry.NewCodeRecorder(b.meters())
		if err != nil {
			return err
		}
		observer = codeObserver(recorder)
	}
	var unconfinedFunc func(context.Context, principal.Class, turn.Origin) bool
	if b.securityPolicy != nil {
		unconfinedFunc = b.securityPolicy.UnconfinedFor
	}
	mod, err := codeexec.New(ctx, &codeexec.ModuleDeps{
		Config:       &cfg.Interpreter,
		DataRoot:     dataRoot,
		Artifacts:    b.artifacts,
		Observer:     observer,
		CheckTimeout: time.Duration(cfg.Health.CheckTimeout),
		Logger:       logger,
		Unconfined:   unconfinedFunc,
	})
	if err != nil {
		return err
	}
	if err := b.registerModule("interpreter", mod); err != nil {
		return err
	}
	b.codeExecMod = mod
	return b.group.Add(server.Background("interpreter_verification", mod.VerifyRun))
}

func (b *build) buildBrowser(_ context.Context) error {
	cfg, logger := b.cfg, b.logger
	if b.broker == nil || !browserEnabled(b.result.CapabilityReport) {
		return nil
	}
	dataRoot, err := storage.ResolveDataRoot(&cfg.Storage)
	if err != nil {
		return err
	}
	store, err := dist.NewStore(dist.StoreOptions{
		DataRoot: dataRoot,
		Now:      b.clock.Now,
	})
	if err != nil {
		return err
	}
	var meter metric.Meter
	if b.onServer() && b.meters() != nil {
		meter = b.meters().Meter("aura/browser")
	}
	vault := b.sharedSecretVault()
	mod, err := browser.New(&browser.Deps{
		Config:           cfg.Browser,
		Store:            store,
		Artifacts:        b.artifacts,
		CapabilityActive: true,
		SecretScreen:     browserSecretScreener(vault),
		Meter:            meter,
		Logger:           logger,
		Now:              b.clock.Now,
	})
	if err != nil {
		return err
	}
	if err := b.registerModule("browser", mod); err != nil {
		return err
	}
	b.browserMod = mod
	return b.group.Add(server.Background("browser_verification", func(runCtx context.Context) {
		_ = mod.VerifyRun(runCtx)
	}))
}

type browserOpenerAdapter struct {
	mod *browser.Module
}

func newBrowserOpenerAdapter(mod *browser.Module) connector.BrowserOpener {
	if mod == nil {
		return nil
	}
	return &browserOpenerAdapter{mod: mod}
}

func (a *browserOpenerAdapter) OpenSession(ctx context.Context, spec *connector.BrowserSessionSpec) (connector.BrowserSession, error) {
	if a == nil || a.mod == nil {
		return nil, &connector.BrowserUnavailableError{Detail: "browser automation runtime is unavailable"}
	}
	if spec == nil {
		return nil, &connector.BrowserPrecheckError{Code: string(browser.ErrorCodeInvalidArgument), Detail: "browser session spec must not be nil"}
	}
	cookies := make([]cdp.Cookie, 0, len(spec.Cookies))
	for i := range spec.Cookies {
		c := spec.Cookies[i]
		cookiePath := c.Path
		if cookiePath == "" {
			cookiePath = "/"
		}
		cookies = append(cookies, cdp.Cookie{
			Name:     c.Name,
			Value:    c.Value,
			URL:      "https://" + c.Domain + cookiePath,
			Path:     cookiePath,
			Secure:   c.Secure,
			HTTPOnly: c.HTTPOnly,
			SameSite: c.SameSite,
			Expires:  c.Expires,
		})
	}
	iso, err := a.mod.OpenIsolatedContext(ctx, &browser.IsolatedSessionSpec{
		AllowedHostPorts: slices.Clone(spec.AllowedHostPorts),
		Cookies:          cookies,
	})
	if err != nil {
		if fault.HasCode(err, browser.ErrorCodeCapabilityUnavailable) {
			return nil, &connector.BrowserUnavailableError{Detail: err.Error()}
		}
		return nil, err
	}
	return &browserSessionAdapter{
		iso: iso,
		cfg: a.mod.Config(),
	}, nil
}

type browserSessionAdapter struct {
	iso *browser.IsolatedContext
	cfg browser.Config
}

func (s *browserSessionAdapter) Navigate(ctx context.Context, params connector.BrowserNavigateParams) (connector.BrowserSnapshot, error) {
	stepCtx, cancel := context.WithTimeout(ctx, time.Duration(s.cfg.PageTimeout))
	defer cancel()
	if _, err := s.iso.Client.Navigate(stepCtx, s.iso.SessionID, params.URL, params.WaitUntil); err != nil {
		return connector.BrowserSnapshot{}, translatePluginBrowserErr(err)
	}
	domLimit := min(int64(s.cfg.MaxDOMBytes), int64(48<<10))
	snap, err := s.iso.Client.ExtractDOM(stepCtx, s.iso.SessionID, domLimit)
	if err != nil {
		return connector.BrowserSnapshot{}, translatePluginBrowserErr(err)
	}
	return connector.BrowserSnapshot{
		URL:       snap.URL,
		Title:     snap.Title,
		Text:      snap.Text,
		Truncated: snap.Truncated,
	}, nil
}

func (s *browserSessionAdapter) Screenshot(ctx context.Context, params connector.BrowserScreenshotParams) ([]byte, error) {
	stepCtx, cancel := context.WithTimeout(ctx, time.Duration(s.cfg.ActionTimeout))
	defer cancel()
	capBytes := int64(s.cfg.MaxScreenshotBytes)
	if params.MaxBytes > 0 && params.MaxBytes < capBytes {
		capBytes = params.MaxBytes
	}
	raw, err := s.iso.Client.CaptureScreenshot(stepCtx, s.iso.SessionID, params.Selector, params.FullPage, capBytes)
	if err != nil {
		return nil, translatePluginBrowserErr(err)
	}
	if _, _, err := browser.ValidatePNGBytes(raw); err != nil {
		return nil, translatePluginBrowserErr(err)
	}
	return raw, nil
}

func (s *browserSessionAdapter) Click(ctx context.Context, params connector.BrowserClickParams) (connector.BrowserSnapshot, error) {
	stepCtx, cancel := context.WithTimeout(ctx, time.Duration(s.cfg.ActionTimeout))
	defer cancel()
	if err := s.iso.Client.AtomicClick(stepCtx, s.iso.SessionID, params.Selector, params.ExpectedURL); err != nil {
		return connector.BrowserSnapshot{}, translatePluginBrowserErr(err)
	}
	domLimit := min(int64(s.cfg.MaxDOMBytes), int64(48<<10))
	snap, err := s.iso.Client.ExtractDOM(stepCtx, s.iso.SessionID, domLimit)
	if err != nil {
		return connector.BrowserSnapshot{}, translatePluginBrowserErr(err)
	}
	return connector.BrowserSnapshot{
		URL:       snap.URL,
		Title:     snap.Title,
		Text:      snap.Text,
		Truncated: snap.Truncated,
	}, nil
}

func (s *browserSessionAdapter) Fill(ctx context.Context, params connector.BrowserFillParams) (connector.BrowserSnapshot, error) {
	stepCtx, cancel := context.WithTimeout(ctx, time.Duration(s.cfg.ActionTimeout))
	defer cancel()
	if err := s.iso.Client.AtomicFill(stepCtx, s.iso.SessionID, params.Selector, params.ExpectedURL, params.Value); err != nil {
		return connector.BrowserSnapshot{}, translatePluginBrowserErr(err)
	}
	domLimit := min(int64(s.cfg.MaxDOMBytes), int64(48<<10))
	snap, err := s.iso.Client.ExtractDOM(stepCtx, s.iso.SessionID, domLimit)
	if err != nil {
		return connector.BrowserSnapshot{}, translatePluginBrowserErr(err)
	}
	return connector.BrowserSnapshot{
		URL:       snap.URL,
		Title:     snap.Title,
		Text:      snap.Text,
		Truncated: snap.Truncated,
	}, nil
}

func (s *browserSessionAdapter) Close(_ context.Context) error {
	if s == nil || s.iso == nil || s.iso.Close == nil {
		return nil
	}
	return s.iso.Close()
}

func translatePluginBrowserErr(err error) error {
	if err == nil {
		return nil
	}
	if pe, ok := cdp.IsPrecheckError(err); ok {
		return &connector.BrowserPrecheckError{Code: string(pe.Code), Detail: pe.Detail}
	}
	if fault.HasCode(err, browser.ErrorCodeResourceExhausted) {
		return &connector.BrowserPrecheckError{Code: "response_too_large", Detail: err.Error()}
	}
	if code, ok := fault.CodeOf[cdp.ErrorCode](err); ok {
		switch code {
		case cdp.ErrorCodeResourceExhausted:
			return &connector.BrowserPrecheckError{Code: "response_too_large", Detail: err.Error()}
		case cdp.ErrorCodeNotFound, cdp.ErrorCodeSelectorAmbiguous, cdp.ErrorCodeURLMismatch, cdp.ErrorCodeInvalidArgument, cdp.ErrorCodePolicyDenied:
			return &connector.BrowserPrecheckError{Code: string(code), Detail: err.Error()}
		case cdp.ErrorCodeTimeout:
			return fmt.Errorf("%w: %s", context.DeadlineExceeded, err.Error())
		case cdp.ErrorCodeProcessFailed:
		}
	}
	if fault.HasCode(err, browser.ErrorCodeCapabilityUnavailable) {
		return &connector.BrowserUnavailableError{Detail: err.Error()}
	}
	return err
}

func browserSecretScreener(vault *secret.Vault) browser.SecretScreener {
	return func(raw string) bool {
		if _, matched := secret.MatchSensitive(raw, vault); matched {
			return true
		}
		if decoded, err := url.QueryUnescape(raw); err == nil && decoded != raw {
			if _, matched := secret.MatchSensitive(decoded, vault); matched {
				return true
			}
		}
		if decoded, err := url.PathUnescape(raw); err == nil && decoded != raw {
			if _, matched := secret.MatchSensitive(decoded, vault); matched {
				return true
			}
		}
		if parsed, err := url.Parse(raw); err == nil {
			if parsed.Fragment != "" {
				if _, matched := secret.MatchSensitive(parsed.Fragment, vault); matched {
					return true
				}
			}
			for _, values := range parsed.Query() {
				for _, val := range values {
					if _, matched := secret.MatchSensitive(val, vault); matched {
						return true
					}
				}
			}
		}
		return false
	}
}

func (b *build) buildCodeMode(_ context.Context) error {
	if b.broker == nil {
		return nil
	}
	cfg := b.cfg.CodeMode
	if cfg == nil {
		cfg = codemode.Default()
	}
	if !cfg.Enabled {
		return nil
	}
	dataRoot, err := storage.ResolveDataRoot(&b.cfg.Storage)
	if err != nil {
		return err
	}
	var observer codemode.Observer
	if b.onServer() {
		recorder, err := telemetry.NewCodeModeRecorder(b.meters())
		if err != nil {
			return err
		}
		observer = &codeModeObserver{recorder: recorder}
	}
	mod, err := codemode.New(&codemode.Deps{
		Config:           cfg,
		Broker:           b.broker,
		ToolResolver:     newCodeModeToolResolver(b.cfg, b.registry),
		HostCapabilities: b.result.CapabilityReport.Active(),
		PythonResolver:   &codeModePythonResolver{codeExec: b.codeExecMod},
		RunRoot:          filepath.Join(dataRoot, "codemode-runs"),
		Vault:            b.sharedSecretVault(),
		Observer:         observer,
		Logger:           b.logger,
	})
	if err != nil {
		return err
	}
	return b.registerModule("codemode", mod)
}

type codeModeObserver struct {
	recorder *telemetry.CodeModeRecorder
}

func (o *codeModeObserver) RecordRun(outcome string, tainted bool, durationSeconds float64, callsMade int) {
	if o == nil || o.recorder == nil {
		return
	}
	o.recorder.RecordRun(context.Background(), outcome, tainted, durationSeconds, callsMade)
}

func (o *codeModeObserver) RecordInnerCall(outcome string) {
	if o == nil || o.recorder == nil {
		return
	}
	o.recorder.RecordInnerCall(context.Background(), outcome)
}

type codeModePythonResolver struct {
	codeExec *codeexec.Module
}

func (r *codeModePythonResolver) ResolvePython() (binary string, readOnlyRoots []string, err error) {
	if r != nil && r.codeExec != nil && r.codeExec.Verified() != nil && r.codeExec.Verified().Verified("python") {
		if store := r.codeExec.Store(); store != nil {
			if bundle, err := store.Bundle("python"); err == nil && bundle.Executable != "" {
				return bundle.Executable, []string{bundle.Dir}, nil
			}
		}
	}
	bin, err := exec.LookPath("python3")
	if err != nil {
		return "", nil, err
	}
	return bin, nil, nil
}

type codeModeToolResolver struct {
	cfg      *appconfig.Config
	registry *auraagent.Registry
	opGroups map[string]string
}

func newCodeModeToolResolver(cfg *appconfig.Config, registry *auraagent.Registry) *codeModeToolResolver {
	catalogs := operationCatalogs()
	opGroups := make(map[string]string)
	for i := range catalogs {
		group := catalogs[i].Group.Name
		for j := range catalogs[i].Descriptors {
			d := &catalogs[i].Descriptors[j]
			if d.Exposure != operation.ExposureAgent {
				continue
			}
			name := d.ModuleTool
			if name == "" {
				name = operation.ToolName(d.ID)
			}
			opGroups[name] = group
		}
	}
	return &codeModeToolResolver{
		cfg:      cfg,
		registry: registry,
		opGroups: opGroups,
	}
}

func (r *codeModeToolResolver) AllowsTool(agentID string, class principal.Class, def *tools.Definition) bool {
	if r == nil || r.registry == nil || def == nil || class != principal.ClassOwner {
		return false
	}
	toolName := def.Name
	persona, ok := r.registry.Lookup(agentID)
	if !ok {
		return false
	}
	allowed, ok := persona.ListedTools(class)
	if !ok {
		return false
	}
	if def.Plugin != nil {
		if !persona.ListsPlugin(def.Plugin.ID) {
			return false
		}
		ceiling, restricted := persona.ToolCeiling(class)
		return !restricted || tools.ListsPluginTool(ceiling, toolName, def.Plugin.ID)
	}
	if def.Server != "" {
		list := persona.Tools
		if ceiling, restricted := persona.ToolCeiling(class); restricted {
			list = ceiling
		}
		return tools.ListsTool(list, toolName, def.Server)
	}
	if tools.IsKnowledgeTool(toolName) {
		return len(persona.KnowledgeFor(class)) > 0
	}
	if def.Channel != "" {
		return false
	}
	if def.OptIn {
		return len(allowed) > 0 && def.OwnerOptIn && slices.Contains(allowed, toolName)
	}
	return len(allowed) == 0 || slices.Contains(allowed, toolName)
}

func (r *codeModeToolResolver) AllowsReadOperation(agentID, toolName string) bool {
	if r == nil || r.registry == nil || r.cfg == nil {
		return false
	}
	persona, ok := r.registry.Lookup(agentID)
	if !ok || persona.Audience != auraagent.AudienceOwner {
		return false
	}
	group, ok := r.opGroups[toolName]
	if !ok || !operationGroupEnabled(r.cfg, group) {
		return false
	}
	allowed, ok := persona.ListedTools(principal.ClassOwner)
	if !ok {
		return false
	}
	if ceiling, restricted := persona.ToolCeiling(principal.ClassOwner); restricted && !slices.Contains(ceiling, toolName) {
		return false
	}
	return slices.Contains(allowed, tools.OperationSearchToolName) || slices.Contains(allowed, toolName)
}

func (b *build) buildWorkflows(ctx context.Context, host bool) error {
	cfg, db := b.cfg, b.db
	deps, err := workflowValidationDepsWithPlugins(ctx, &workflowToolsSource{cfg: cfg, db: db, broker: b.broker})
	if err != nil {
		return err
	}
	runtime, err := b.durableRuntime()
	if err != nil {
		return err
	}
	modDeps := &workflow.ModuleDeps{
		DB:             db,
		Sessions:       b.turns,
		Durable:        runtime,
		Config:         cfg.Workflows,
		ValidationDeps: deps,
		Secrets:        slices.Concat(configuredToolSecrets(cfg.Tools), emailAccountSecrets(cfg), activePluginSecrets(ctx, cfg, db)),
		Logger:         b.logger,
	}
	if host && b.broker != nil {
		modDeps.Broker = b.broker
		modDeps.RunSessions = b.sessions
		modDeps.Registry = b.registry
		modDeps.Appender = &workflowSessionTextAppender{db: db}
		modDeps.Deliver = &workflowCompletionDeliverer{cfg: cfg, deliver: deliverText, deliverTelegram: deliverTelegramText}
		modDeps.CheckTimeout = time.Duration(cfg.Health.CheckTimeout)
		if b.server != nil {
			modDeps.Route = newWorkflowOwnerRoute(b.server.workflowRoute)
			modDeps.EmailAccount = liveEmailAccountLookup(b.server.emailMailboxes)
			modDeps.Targets = workflowReplyTargeters(b.server.channels)
			modDeps.Offerers = workflowProposalOfferers(b.server.channels)
		}
	}
	mod, err := workflow.New(ctx, modDeps)
	if err != nil {
		return err
	}
	b.workflowMod = mod
	b.quarantined = mod.Quarantined()
	b.interpreter = mod.Interpreter()
	if host && b.onServer() {
		if err := b.registerModule("workflow", mod); err != nil {
			return err
		}
	}
	return nil
}

func (b *build) buildPersonaEval(_ context.Context) error {
	if !b.onServer() {
		return nil
	}
	capturer := newPersonaCapturer(b.cfg)
	defaultDefID, _, _ := model.ResolveDefaultTarget(b.cfg.Models, b.cfg.ModelRoutes)
	models := &behaviorModels{
		defaultModel: b.primaryModel(),
		defaultDefID: defaultDefID,
		route:        b.routeModel,
		models:       b.models,
		judgeModels:  budgetedSourceOrNil(b.budgetedModels()),
		toolBudget:   toolBudgetFromRuntime(&b.cfg.Runtime),
		cfg:          b.cfg,
		ledger:       b.ledger,
		logger:       b.logger,
	}
	mod, err := personaeval.New(&personaeval.ModuleDeps{
		DB:           b.db,
		Registry:     b.registry,
		ConfigPath:   b.result.Path,
		Capturer:     capturer.capture,
		Converse:     models.converse,
		JudgeFor:     models.judge,
		Catalog:      appconfig.BuiltinToolDefinitions(),
		ParseCron:    parsePersonaEvalCron,
		CheckTimeout: time.Duration(b.cfg.Health.CheckTimeout),
		Logger:       b.logger,
	})
	if err != nil {
		return err
	}
	b.personaEvalMod = mod
	return b.registerModule("persona_eval", mod)
}

func parsePersonaEvalCron(expr string) (func(loc *time.Location, now time.Time) (time.Time, error), error) {
	parsed, err := schedule.ParseExpression(expr)
	if err != nil {
		return nil, err
	}
	return func(loc *time.Location, now time.Time) (time.Time, error) {
		return schedule.NextFire(&parsed, loc, now)
	}, nil
}

func personaToolNames() []string {
	return append(definitionNames(), operationToolNames()...)
}

func buildAgentRegistry(cfg *appconfig.Config) (*auraagent.Registry, error) {
	routeSet := make(map[string]bool, len(cfg.Models.Definitions)+len(cfg.ModelRoutes))
	for route := range cfg.Models.Definitions {
		routeSet[route] = true
	}
	for route := range cfg.ModelRoutes {
		routeSet[route] = true
	}
	modelRoutes := slices.Collect(maps.Keys(routeSet))
	slices.Sort(modelRoutes)
	var overrides []auraagent.Persona
	if cfg.Agents != nil {
		overrides = cfg.Agents.Definitions
	}
	catalog := appconfig.BuiltinToolDefinitions()
	deploymentLanguage := ""
	if cfg.Owner != nil {
		deploymentLanguage = cfg.Owner.Language
	}
	registry, err := auraagent.BuildWithMCP(overrides, personaToolNames(), catalog, cfg.MCP.ServerNames(), modelRoutes, deploymentLanguage)
	if err != nil {
		return nil, err
	}
	definitions := registry.Definitions()
	for i := range definitions {
		behavior := definitions[i].EvalBehavior
		if behavior == nil || behavior.Schedule == "" {
			continue
		}
		if _, err := schedule.ParseExpression(behavior.Schedule); err != nil {
			return nil, fault.New(auraagent.ErrorCodeDefinitionInvalid, fmt.Sprintf("agent %q evals.behavior.schedule: %v", definitions[i].ID, err))
		}
	}
	return registry, nil
}

func channelAccounts(channels *appconfig.Channels) []auraagent.ChannelAccount {
	accounts := make([]auraagent.ChannelAccount, 0, len(channels.Discord.Accounts)+len(channels.Telegram.Accounts)+len(channels.Email.Accounts))
	for i := range channels.Discord.Accounts {
		account := &channels.Discord.Accounts[i]
		accounts = append(accounts, auraagent.ChannelAccount{
			Channel: auraagent.BindingChannelDiscord,
			Name:    account.Name,
			Persona: account.Persona,
			Field:   fmt.Sprintf("channels.discord.accounts[%d]", i),
		})
	}
	for i := range channels.Telegram.Accounts {
		account := &channels.Telegram.Accounts[i]
		accounts = append(accounts, auraagent.ChannelAccount{
			Channel: auraagent.BindingChannelTelegram,
			Name:    account.Name,
			Persona: account.Persona,
			Field:   fmt.Sprintf("channels.telegram.accounts[%d]", i),
		})
	}
	for i := range channels.Email.Accounts {
		account := &channels.Email.Accounts[i]
		accounts = append(accounts, auraagent.ChannelAccount{
			Channel: auraagent.BindingChannelEmail,
			Name:    account.Name,
			Persona: account.Persona,
			Field:   fmt.Sprintf("channels.email.accounts[%d]", i),
		})
	}
	return accounts
}

func ownerResolver(cfg *appconfig.Config) (*principal.Resolver, error) {
	var identities []string
	if cfg != nil && cfg.Owner != nil {
		identities = cfg.Owner.Identities
	}
	return principal.NewResolver(identities)
}

func ownerReachableInChat(cfg *appconfig.Config, owners *principal.Resolver) bool {
	if cfg == nil {
		return false
	}
	if cfg.Channels.Telegram.Enabled && len(cfg.Channels.Telegram.Accounts) > 0 && owners.Count(principal.ChannelTelegram) > 0 {
		return true
	}
	if !cfg.Channels.Discord.Enabled || owners.Count(principal.ChannelDiscord) == 0 {
		return false
	}
	accounts := cfg.Channels.Discord.Accounts
	for i := range accounts {
		if accounts[i].AcceptDMs {
			return true
		}
	}
	return false
}

func allowlistedPrincipals(cfg *appconfig.Config, owners *principal.Resolver) []principal.AllowlistedPrincipal {
	var out []principal.AllowlistedPrincipal
	if cfg == nil {
		return out
	}
	for i := range cfg.Channels.Discord.Accounts {
		account := &cfg.Channels.Discord.Accounts[i]
		for _, userID := range account.AllowedUserIDs {
			if owners.IsOwnerIdentity(principal.ChannelDiscord, userID) {
				continue
			}
			out = append(out, principal.AllowlistedPrincipal{
				PrincipalID: principal.Namespaced(principal.ChannelDiscord, userID),
				Account:     account.Name,
			})
		}
	}
	for i := range cfg.Channels.Telegram.Accounts {
		account := &cfg.Channels.Telegram.Accounts[i]
		for _, userID := range account.AllowedUserIDs {
			if owners.IsOwnerIdentity(principal.ChannelTelegram, userID) {
				continue
			}
			out = append(out, principal.AllowlistedPrincipal{
				PrincipalID: principal.Namespaced(principal.ChannelTelegram, userID),
				Account:     account.Name,
			})
		}
	}
	for i := range cfg.Channels.Email.Accounts {
		account := &cfg.Channels.Email.Accounts[i]
		for _, address := range account.AllowedSenders {
			if owners.IsOwnerIdentity(principal.ChannelEmail, address) {
				continue
			}
			out = append(out, principal.AllowlistedPrincipal{
				PrincipalID: principal.Namespaced(principal.ChannelEmail, address),
				Account:     account.Name,
			})
		}
	}
	return out
}

func ownerRekeyMoves(cfg *appconfig.Config, osUser string) ([]principal.OwnerMove, error) {
	owners, err := ownerResolver(cfg)
	if err != nil {
		return nil, err
	}
	var moves []principal.OwnerMove
	seen := map[string]bool{principal.OwnerID: true}
	add := func(from, to string) {
		if from == "" || seen[from] {
			return
		}
		seen[from] = true
		moves = append(moves, principal.OwnerMove{From: from, To: to})
	}
	add(strings.TrimSpace(osUser), principal.OwnerID)
	add(legacyCronPrincipal, principal.OwnerID)
	if cfg != nil && cfg.Owner != nil {
		for _, identity := range cfg.Owner.Identities {
			if _, externalID, err := principal.ParseIdentity(identity); err == nil {
				add(externalID, principal.OwnerID)
			}
		}
	}
	if cfg != nil {
		for _, id := range discordAllowedUserIDs(&cfg.Channels.Discord) {
			if !owners.IsOwnerIdentity(principal.ChannelDiscord, id) {
				add(id, principal.Namespaced(principal.ChannelDiscord, id))
			}
		}
	}
	return moves, nil
}

func discordAllowedUserIDs(cfg *discord.Config) []string {
	var ids []string
	for i := range cfg.Accounts {
		ids = append(ids, cfg.Accounts[i].AllowedUserIDs...)
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

func rekeyParticipants(db *sql.DB) ([]principal.Rekeyer, error) {
	memoryRekeyer, err := memory.NewRekeyer(db)
	if err != nil {
		return nil, err
	}
	profileRekeyer, err := profile.NewRekeyer(db)
	if err != nil {
		return nil, err
	}
	return []principal.Rekeyer{
		turnstore.NewSessionRekeyer(db),
		memoryRekeyer,
		profileRekeyer,
	}, nil
}

func erasureParticipants(db *sql.DB) ([]principal.Eraser, error) {
	turns := turnstore.NewTurnStore(db)
	runs, err := durablesqlite.New(&durablesqlite.Options{DB: db})
	if err != nil {
		return nil, err
	}
	sessionApprovals, err := effect.NewSessionApprovalEraser(db, turns, false)
	if err != nil {
		return nil, err
	}
	runSessionApprovals, err := effect.NewSessionApprovalEraser(db, turns, true)
	if err != nil {
		return nil, err
	}
	orphanedTurns, err := runtimeengine.NewOrphanedTurnRunEraser(db, runs, turns)
	if err != nil {
		return nil, err
	}
	workflowEraser, err := workflow.NewEraser(db, turns, runs, sessionApprovals)
	if err != nil {
		return nil, err
	}
	memoryEraser, err := memory.NewEraser(db)
	if err != nil {
		return nil, err
	}
	consolidationEraser, err := memoryconsolidation.NewEraser(db)
	if err != nil {
		return nil, err
	}
	return []principal.Eraser{
		workflowEraser,
		effect.NewEmailEffectEraser(db),
		consolidationEraser,
		memoryEraser,
		sessionApprovals,
		workspace.NewTaintEraser(db, turns),
		voice.NewSessionEraser(db, turns),
		reviewer.NewSessionEraser(db, turns),
		turnstore.NewSessionEraser(db, false),
		runSessionApprovals,
		turnstore.NewSessionEraser(db, true),
		orphanedTurns,
		principal.NewAccessEraser(db),
		usage.NewUsageLinkEraser(db),
	}, nil
}

func liveWorkflowRuns(ctx context.Context, db *sql.DB, principalID string) ([]string, error) {
	runs, err := durablesqlite.New(&durablesqlite.Options{DB: db})
	if err != nil {
		return nil, err
	}
	return workflow.LiveWorkflowRuns(ctx, db, principalID, turnstore.NewTurnStore(db), runs)
}

type effectRetentionPort struct{ db *sql.DB }

func (p effectRetentionPort) ProtectedSessions(ctx context.Context, sessionIDs []string, before time.Time) (map[string]bool, error) {
	return effect.ProtectedSessions(ctx, p.db, sessionIDs, before)
}

type childRetentionPort struct{ db *sql.DB }

func (p childRetentionPort) ProtectedSessions(ctx context.Context, sessionIDs []string, before time.Time) (protected map[string]bool, durableKeysBySession map[string][]string, err error) {
	protected, durableKeysBySession, err = child.ProtectedSessions(ctx, p.db, sessionIDs, before)
	if err != nil {
		return nil, nil, err
	}
	staffProtected, err := staff.ProtectedSessions(ctx, p.db, sessionIDs, before)
	if err != nil {
		return nil, nil, err
	}
	for sid := range staffProtected {
		protected[sid] = true
	}
	return protected, durableKeysBySession, nil
}

type proposalRetentionPort struct{ db *sql.DB }

func (p proposalRetentionPort) ProtectedProposalSessions(ctx context.Context, sessionIDs []string) (map[string]bool, error) {
	return workflow.ProtectedProposalSessions(ctx, p.db, sessionIDs)
}

func runSessionRetentionAfterPrune(db *sql.DB, turns *turnstore.TurnStore, artifactRoot string, runRetention, occurrenceRetention time.Duration) (func(ctx context.Context, before time.Time) (int, error), error) {
	retainedRuns, err := durablesqlite.NewRetainedRunCheck(db)
	if err != nil {
		return nil, err
	}
	schedStore, err := schedule.NewSQLiteStore(db)
	if err != nil {
		return nil, err
	}
	taintStore := workspace.NewTaintStore(db)
	effectsPort := effectRetentionPort{db: db}
	childrenPort := childRetentionPort{db: db}
	proposalsPort := proposalRetentionPort{db: db}
	wfOpts := &workflow.RetentionOptions{
		Sessions:       turns,
		Durable:        retainedRuns,
		Effects:        effectsPort,
		Children:       childrenPort,
		WorkspaceTaint: taintStore,
	}
	schedOpts := &schedule.SessionRetentionOptions{
		Store:          schedStore,
		Sessions:       turns,
		Durable:        retainedRuns,
		Effects:        effectsPort,
		Children:       childrenPort,
		Proposals:      proposalsPort,
		WorkspaceTaint: taintStore,
	}
	return func(ctx context.Context, before time.Time) (int, error) {
		wfReport, err := workflow.PruneEndedRuns(ctx, db, wfOpts, before, durablesqlite.DefaultRetentionBatch)
		if err != nil {
			return wfReport.DeletedRuns + wfReport.DeletedSessions, err
		}
		schedReport, err := schedule.PruneRunSessions(ctx, db, schedOpts, before, durablesqlite.DefaultRetentionBatch)
		total := wfReport.DeletedRuns + wfReport.DeletedSessions + schedReport.DeletedSessions
		if err != nil {
			return total, err
		}
		occBefore := before
		if occurrenceRetention > 0 && runRetention > 0 {
			occBefore = before.Add(runRetention - occurrenceRetention)
		}
		deletedOccs, err := schedStore.PruneAllTerminalOccurrences(ctx, occBefore, durablesqlite.DefaultRetentionBatch)
		total += deletedOccs
		if err != nil {
			return total, err
		}
		if wfReport.DeletedSessions+schedReport.DeletedSessions > 0 && artifactRoot != "" {
			if _, err := collectErasedBlobs(ctx, db, artifactRoot, before); err != nil {
				return total, err
			}
		}
		return total, nil
	}, nil
}

func collectErasedBlobs(ctx context.Context, db *sql.DB, artifactRoot string, before time.Time) (int, error) {
	collected, err := storage.Collect(ctx, db, artifactRoot, before)
	if err != nil {
		return 0, err
	}
	return collected.DeletedBlobs, nil
}

func erasePrincipal(ctx context.Context, db *sql.DB, scope principal.ErasureScope, artifactRoot string) (principal.ErasureReport, int, error) {
	if db == nil {
		return principal.EraseWithBlobs(ctx, nil, scope, nil, artifactRoot, collectErasedBlobs)
	}
	participants, err := erasureParticipants(db)
	if err != nil {
		return principal.ErasureReport{}, 0, err
	}
	return principal.EraseWithBlobs(ctx, db, scope, participants, artifactRoot, collectErasedBlobs)
}

type runCanceller interface {
	Cancel(ctx context.Context, runID string) error
}

type erasureRuns struct {
	canceller atomic.Pointer[runCanceller]
	live      func(ctx context.Context, db *sql.DB, principalID string) ([]string, error)
	poll      time.Duration
	bound     time.Duration
}

func (r *erasureRuns) set(canceller runCanceller) {
	if r != nil && canceller != nil {
		r.canceller.Store(&canceller)
	}
}

func (r *erasureRuns) settings() (live func(ctx context.Context, db *sql.DB, principalID string) ([]string, error), poll, bound time.Duration) {
	live, poll, bound = r.live, r.poll, r.bound
	if live == nil {
		live = liveWorkflowRuns
	}
	if poll <= 0 {
		poll = erasureRunPoll
	}
	if bound <= 0 {
		bound = erasureRunBound
	}
	return live, poll, bound
}

func (r *erasureRuns) stop(ctx context.Context, db *sql.DB, principalID string) ([]string, error) {
	if r == nil {
		return nil, errors.New("erasure runs tracker is not initialized")
	}
	canceller := r.canceller.Load()
	if canceller == nil {
		return nil, nil
	}
	live, poll, bound := r.settings()
	runs, err := live(ctx, db, principalID)
	if err != nil || len(runs) == 0 {
		return nil, err
	}
	for _, id := range runs {
		if err := (*canceller).Cancel(ctx, id); err != nil && !errors.Is(err, durable.ErrUnknownRun) {
			return nil, fmt.Errorf("cancel workflow run %s: %w", id, err)
		}
	}
	deadline := time.NewTimer(bound)
	defer deadline.Stop()
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	for {
		remaining, err := live(ctx, db, principalID)
		if err != nil {
			return runs, err
		}
		if len(remaining) == 0 {
			return runs, nil
		}
		select {
		case <-ctx.Done():
			return runs, ctx.Err()
		case <-deadline.C:
			return runs, nil
		case <-ticker.C:
		}
	}
}

type liveRunCancellerAdapter struct {
	db   *sql.DB
	runs *erasureRuns
}

func (a *liveRunCancellerAdapter) CancelForPrincipal(ctx context.Context, principalID string) ([]string, error) {
	if a == nil || a.runs == nil {
		return nil, errors.New("live run canceller adapter is not initialized")
	}
	return a.runs.stop(ctx, a.db, principalID)
}

func forgetPrincipal(ctx context.Context, db *sql.DB, runs *erasureRuns, scope principal.ErasureScope, artifactRoot string) (cancelled []string, err error) {
	var participants []principal.Eraser
	if db != nil {
		participants, err = erasureParticipants(db)
		if err != nil {
			return nil, err
		}
	}
	var liveRuns principal.LiveRunCanceller
	if runs != nil {
		liveRuns = &liveRunCancellerAdapter{db: db, runs: runs}
	}
	cancelled, _, err = principal.ForgetPrincipal(ctx, db, liveRuns, scope, participants, artifactRoot, collectErasedBlobs)
	return cancelled, err
}

type principalEraser struct {
	db           *sql.DB
	artifactRoot string
	now          func() time.Time
	runs         *erasureRuns
}

func (e *principalEraser) Forget(ctx context.Context, principalID string) error {
	if _, err := forgetPrincipal(ctx, e.db, e.runs, principal.ErasureScope{PrincipalID: principalID, Apply: true}, e.artifactRoot); err != nil {
		if fault.HasCode(err, principal.ErrorCodeErasureBlocked) {
			return fmt.Errorf("%w: %w", access.ErrForgetRunsStopping, err)
		}
		return err
	}
	channel, _, _ := strings.Cut(principalID, ":")
	return turnstore.NewOwnerActionRecorder(e.db).RecordOwnerAction(ctx, &principal.OwnerAction{
		Action:    principal.AccessActionPrincipalForget,
		Principal: principalID,
		Channel:   channel,
	}, "forgetme-"+principalID, e.now().UTC())
}

func sweepRetention(ctx context.Context, cfg *appconfig.Config, db *sql.DB, artifactRoot string, now time.Time) (map[principal.Class]int, error) {
	owners, err := ownerResolver(cfg)
	if err != nil {
		return nil, err
	}
	participants, err := erasureParticipants(db)
	if err != nil {
		return nil, err
	}
	swept, err := principal.SweepRetention(
		ctx, cfg.Access, db,
		allowlistedPrincipals(cfg, owners),
		turnStoreActivityReader{turns: turnstore.NewTurnStore(db)},
		participants, artifactRoot, collectErasedBlobs, now,
	)
	if err != nil {
		return swept, err
	}
	if _, err := operation.PruneReceipts(ctx, db, now.Add(-operation.ReceiptRetention)); err != nil {
		return swept, err
	}
	if operationGroupEnabled(cfg, limitation.GroupName) {
		limCfg := cfg.Limitations
		if limCfg == nil {
			limCfg = limitation.Default()
		}
		store, err := limitation.NewSQLiteStore(db, nil)
		if err != nil {
			return swept, err
		}
		if _, err := store.PruneOccurrences(ctx, now.Add(-time.Duration(limCfg.Retention))); err != nil {
			return swept, err
		}
		if _, err := store.PruneApprovalWindow(ctx, now.Add(-time.Duration(limCfg.ApprovalFrictionWindow))); err != nil {
			return swept, err
		}
	}
	return swept, nil
}

func runRetentionSweepOnce(ctx context.Context, cfg *appconfig.Config, db *sql.DB, artifactRoot string, logger *slog.Logger, now time.Time) {
	if logger == nil {
		logger = slog.Default()
	}
	now = now.UTC()
	swept, err := sweepRetention(ctx, cfg, db, artifactRoot, now)
	if err != nil {
		logger.WarnContext(ctx, "retention sweep failed", "component", "access", "error", err)
	} else {
		logger.InfoContext(ctx, "retention sweep", "component", "access", "trusted", swept[principal.ClassTrusted], "public", swept[principal.ClassPublic])
	}
	if db != nil && cfg != nil && cfg.Tools != nil {
		retention := time.Duration(cfg.Tools.Exec.Background.Retention)
		if retention > 0 {
			if pruned, err := shellexec.NewJobStore(db, nil).PruneTerminal(ctx, now.Add(-retention)); err != nil {
				logger.WarnContext(ctx, "exec job retention sweep failed", "component", "shellexec", "error", err)
			} else if pruned > 0 {
				logger.InfoContext(ctx, "exec job retention sweep", "component", "shellexec", "pruned", pruned)
			}
		}
	}
	if db != nil {
		if err := pruneExpiredAudioArtifacts(ctx, cfg, db, artifactRoot, logger, now); err != nil {
			logger.WarnContext(ctx, "audio artifact retention sweep failed", "component", "voice", "error", err)
		}
		if err := pruneEffectJournal(ctx, db, logger, now); err != nil {
			logger.WarnContext(ctx, "effect retention sweep failed", "component", "effect", "error", err)
		}
		if cfg != nil && cfg.SelfImprovement != nil {
			if retention := time.Duration(cfg.SelfImprovement.LogRetention); retention > 0 {
				if siStore, serr := selfimprove.NewSQLiteStore(db, cfg.SelfImprovement, nil); serr == nil {
					if pruned, perr := siStore.PruneCycleLogs(ctx, now.Add(-retention)); perr != nil {
						logger.WarnContext(ctx, "self_improvement cycle log retention sweep failed", "component", "self_improvement", "error", perr)
					} else if pruned > 0 {
						logger.InfoContext(ctx, "self_improvement cycle log retention sweep", "component", "self_improvement", "pruned", pruned)
					}
				}
			}
		}
		if cfg != nil {
			if rvStore, rerr := reviewer.NewStore(db); rerr == nil {
				patternDays := max(cfg.Reviewer.Suggestions.WindowDays*2, 14)
				if serr := rvStore.SweepRetention(ctx, now, 90, patternDays); serr != nil {
					logger.WarnContext(ctx, "reviewer retention sweep failed", "component", "reviewer", "error", serr)
				}
			}
		}
	}
}

func listExpiredAudioArtifactIDs(ctx context.Context, db *sql.DB, cutoff time.Time) ([]string, error) {
	rows, err := db.QueryContext(ctx,
		`SELECT ar.id
		 FROM artifact_ref ar
		 JOIN blob b ON b.digest = ar.blob_digest
		 WHERE b.media_type LIKE 'audio/%'
		   AND ar.created_at < ?`,
		sqlite.FormatTime(cutoff),
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var expired []string
	for rows.Next() {
		var id string
		if scanErr := rows.Scan(&id); scanErr != nil {
			return nil, scanErr
		}
		expired = append(expired, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return expired, nil
}

func pruneExpiredAudioArtifacts(ctx context.Context, cfg *appconfig.Config, db *sql.DB, artifactRoot string, logger *slog.Logger, now time.Time) error {
	if cfg == nil || db == nil {
		return nil
	}
	retention := time.Duration(cfg.Speech.VoiceNotes.Retention)
	if retention <= 0 {
		return nil
	}
	expired, err := listExpiredAudioArtifactIDs(ctx, db, now.UTC().Add(-retention))
	if err != nil {
		return err
	}
	if len(expired) == 0 {
		return nil
	}
	store := storage.NewArtifactStore(db, artifactRoot, int64(cfg.Storage.ArtifactQuota))
	unlinked := 0
	for _, id := range expired {
		if unlinkErr := store.Unlink(ctx, id); unlinkErr != nil {
			return unlinkErr
		}
		unlinked++
	}
	if artifactRoot != "" {
		if _, err := storage.Collect(ctx, db, artifactRoot, now.UTC()); err != nil {
			return err
		}
	}
	if logger != nil && unlinked > 0 {
		logger.InfoContext(ctx, "audio artifact retention sweep", "component", "voice", "unlinked", unlinked)
	}
	return nil
}

type discordLiveVoiceRouter struct {
	mu       sync.RWMutex
	adapters []*discord.Adapter
}

func newDiscordLiveVoiceRouter() *discordLiveVoiceRouter {
	return &discordLiveVoiceRouter{}
}

func (r *discordLiveVoiceRouter) registerAdapters(adapters ...*discord.Adapter) {
	if r == nil || len(adapters) == 0 {
		return
	}
	r.mu.Lock()
	r.adapters = append(r.adapters, adapters...)
	r.mu.Unlock()
}

func (r *discordLiveVoiceRouter) Join(ctx context.Context, req *voice.LiveVoiceJoinRequest) (voice.LiveVoiceSessionInfo, error) {
	if r == nil {
		return voice.LiveVoiceSessionInfo{}, fault.New(voice.ErrorCodeCapabilityUnavailable, "discord live voice is not active")
	}
	if req == nil {
		return voice.LiveVoiceSessionInfo{}, fault.New(voice.ErrorCodeInvalidArgument, "join request must not be nil")
	}
	r.mu.RLock()
	adapters := slices.Clone(r.adapters)
	r.mu.RUnlock()
	var selected *discord.Adapter
	for _, adapter := range adapters {
		if adapter == nil || !adapter.LiveVoiceEnabled() {
			continue
		}
		if adapter.AllowsGuild(req.GuildID) {
			selected = adapter
			break
		}
		if selected == nil {
			selected = adapter
		}
	}
	if selected == nil {
		return voice.LiveVoiceSessionInfo{}, fault.New(voice.ErrorCodeCapabilityUnavailable, "no Discord account is active with live voice enabled")
	}
	info, err := selected.JoinLiveVoice(ctx, &discord.LiveVoiceJoinRequest{
		GuildID:       req.GuildID,
		ChannelID:     req.ChannelID,
		TextChannelID: req.TextChannelID,
		AgentID:       req.AgentID,
	})
	if err != nil {
		return voice.LiveVoiceSessionInfo{}, translateDiscordLiveVoiceError(err)
	}
	return voice.LiveVoiceSessionInfo{
		SessionID: info.SessionID,
		GuildID:   info.GuildID,
		ChannelID: info.ChannelID,
		Status:    info.Status,
	}, nil
}

func (r *discordLiveVoiceRouter) Leave(ctx context.Context, guildID string) (voice.LiveVoiceSessionInfo, error) {
	_ = ctx
	if r == nil {
		return voice.LiveVoiceSessionInfo{GuildID: guildID, Status: "not_joined"}, nil
	}
	r.mu.RLock()
	adapters := slices.Clone(r.adapters)
	r.mu.RUnlock()
	for _, adapter := range adapters {
		if adapter == nil || !adapter.LiveVoiceEnabled() {
			continue
		}
		info, err := adapter.LeaveLiveVoice(guildID)
		if err != nil {
			return voice.LiveVoiceSessionInfo{}, translateDiscordLiveVoiceError(err)
		}
		if info.Status == "left" {
			return voice.LiveVoiceSessionInfo{
				SessionID: info.SessionID,
				GuildID:   info.GuildID,
				ChannelID: info.ChannelID,
				Status:    info.Status,
			}, nil
		}
	}
	return voice.LiveVoiceSessionInfo{GuildID: guildID, Status: "not_joined"}, nil
}

func (r *discordLiveVoiceRouter) ActiveCount() int {
	if r == nil {
		return 0
	}
	r.mu.RLock()
	adapters := slices.Clone(r.adapters)
	r.mu.RUnlock()
	total := 0
	for _, adapter := range adapters {
		if adapter != nil {
			total += adapter.LiveVoiceActiveCount()
		}
	}
	return total
}

func translateDiscordLiveVoiceError(err error) error {
	if err == nil {
		return nil
	}
	code, ok := fault.CodeOf[discordvoice.ErrorCode](err)
	if !ok {
		return fault.Wrap(voice.ErrorCodeProviderUnavailable, "discord live voice operation failed", err)
	}
	switch code {
	case discordvoice.ErrorCodeCapabilityUnavailable:
		return fault.Wrap(voice.ErrorCodeCapabilityUnavailable, "voice-native Discord live voice is unavailable", err)
	case discordvoice.ErrorCodeNotAllowed:
		return fault.Wrap(voice.ErrorCodeNotAllowed, "target guild or voice channel is not allowed", err)
	case discordvoice.ErrorCodeAlreadyJoined:
		return fault.Wrap(voice.ErrorCodeAlreadyJoined, "live voice session already active for guild", err)
	case discordvoice.ErrorCodeInvalidArgument:
		return fault.Wrap(voice.ErrorCodeInvalidArgument, "invalid live voice request", err)
	default:
		return fault.Wrap(voice.ErrorCodeProviderUnavailable, "discord live voice operation failed", err)
	}
}

func voiceNativeActive(report capability.Report) bool {
	return slices.Contains(report.Active(), capability.CapabilityVoiceNative)
}

func voiceNativeCapabilityStatus(report capability.Report) string {
	st, ok := report.Status(capability.CapabilityVoiceNative)
	if !ok {
		return string(capability.StateUnavailable)
	}
	return string(st.State)
}

func buildSpeechAndVoice(cfg *appconfig.Config, db *sql.DB, artifactRoot string, ledger *usage.Ledger, mp metric.MeterProvider, liveVoice voice.LiveVoiceController, voiceNativeStatus string, logger *slog.Logger) (*voice.Module, *speech.Intake, *speech.Service, error) {
	if cfg == nil {
		defaultCfg := appconfig.Default()
		cfg = &defaultCfg
	}
	var artifacts storage.ArtifactStore
	if db != nil && strings.TrimSpace(artifactRoot) != "" {
		artifacts = storage.NewArtifactStore(db, artifactRoot, int64(cfg.Storage.ArtifactQuota))
	}
	tmpDir := ""
	if strings.TrimSpace(artifactRoot) != "" {
		tmpDir = filepath.Join(filepath.Dir(artifactRoot), "tmp")
	}
	intake, err := speech.NewIntake(&speech.IntakeOptions{
		Config:    cfg.Speech.VoiceNotes,
		Artifacts: artifacts,
		TempDir:   tmpDir,
	})
	if err != nil {
		return nil, nil, nil, err
	}
	var meter metric.Meter
	if mp != nil {
		meter = mp.Meter("github.com/anggasct/aura/internal/platform/speech")
	}
	speechSvc, err := speech.NewService(&speech.ServiceOptions{
		Config:  cfg.Speech,
		Ledger:  ledger,
		Meter:   meter,
		TempDir: tmpDir,
		Logger:  logger,
	})
	if err != nil {
		return nil, nil, nil, err
	}
	mod, err := voice.New(&voice.ModuleDeps{
		Config:            cfg.Speech,
		DB:                db,
		Intake:            intake,
		STT:               speechSvc,
		TTS:               speechSvc,
		LiveVoice:         liveVoice,
		VoiceNativeStatus: voiceNativeStatus,
		TempDir:           tmpDir,
		Logger:            logger,
	})
	if err != nil {
		return nil, nil, nil, err
	}
	return mod, intake, speechSvc, nil
}

func pruneEffectJournal(ctx context.Context, db *sql.DB, logger *slog.Logger, now time.Time) error {
	retainedOwners, err := newDurableEffectOwners(db)
	if err != nil {
		return err
	}
	journal, err := effect.NewJournal(db, effect.Options{
		Logger: logger,
		Turns:  turnstore.NewTurnStore(db),
	}, effect.WithRetainedOwners(retainedOwners))
	if err != nil {
		return err
	}
	report, err := journal.Prune(ctx, now.Add(-effect.DefaultTerminalRetention))
	if err != nil {
		return err
	}
	if report.Deleted > 0 || report.DeletedAudits > 0 {
		logger.InfoContext(ctx, "effect retention sweep",
			"component", "effect",
			"deleted", report.Deleted,
			"deleted_audits", report.DeletedAudits,
			"preserved_audits", report.PreservedAudits,
			"preserved_retained", report.PreservedRetained,
		)
	}
	return nil
}

func runRetentionSweeps(ctx context.Context, cfg *appconfig.Config, db *sql.DB, artifactRoot string, logger *slog.Logger) {
	sweep := func() {
		runRetentionSweepOnce(ctx, cfg, db, artifactRoot, logger, time.Now().UTC())
	}
	sweep()
	ticker := time.NewTicker(retentionSweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sweep()
		}
	}
}

type execScopedGrantRecorder struct {
	store *shellexec.AllowStore
	now   func() time.Time
}

func (r *execScopedGrantRecorder) RecordScopedGrant(ctx context.Context, req *approval.ScopedGrantRequest) error {
	if r == nil || r.store == nil || req == nil {
		return fault.New(ErrorCodeInvalidArgument, "scoped grant recorder and request must not be nil")
	}
	now := time.Now
	if r.now != nil {
		now = r.now
	}
	return r.store.RecordScopedGrant(ctx, req.ToolName, req.GrantKey, req.OwnerID, now())
}

func channelAccessSettings(cfg *appconfig.Config, db *sql.DB, recorder *telemetry.AccessRecorder, runs *erasureRuns) access.Settings {
	var grants approval.StandingGrantRecorder
	var scopedGrants approval.ScopedGrantRecorder
	if db != nil {
		grants = principal.NewStandingGrantRecorder(principal.NewStandingGrantStore(db), turnstore.NewOwnerActionRecorder(db))
		scopedGrants = &execScopedGrantRecorder{store: shellexec.NewAllowStore(db), now: time.Now}
	} else {
		grants = principal.NewStandingGrantRecorder(nil, nil)
	}
	var denied func(ctx context.Context, reason string)
	var approvalRouted func(ctx context.Context, result string)
	var onPairing principal.PairingObserver
	var onBudget usage.BudgetExhaustedObserver
	if recorder != nil {
		denied = recorder.Denied
		approvalRouted = recorder.ApprovalRouted
		onPairing = recorder.PairingRequest
		onBudget = recorder.BudgetExhausted
	}
	settings := access.Settings{
		Grants:         grants,
		ScopedGrants:   scopedGrants,
		Denied:         denied,
		ApprovalRouted: approvalRouted,
	}
	if db != nil {
		if pairings, err := principal.NewPairingStore(db, turnstore.NewTurnStore(db)); err == nil {
			if svc := principal.NewPairingService(pairings, principal.NewPrincipalGrantStore(db), onPairing); svc != nil {
				settings.Pairing = svc
			}
		}
	}
	if cfg.Access != nil {
		settings.ApprovalTimeout = time.Duration(cfg.Access.ApprovalTimeout)
		settings.StandingGrantTTL = time.Duration(cfg.Access.StandingGrantTTL)
	}
	if db != nil && cfg.Access != nil {
		if ledger, err := usage.NewLedger(db, &usage.LedgerOptions{Location: ownerLocation(cfg)}); err == nil {
			if gate := usage.NewPrincipalBudgetGate(cfg.Access, ledger, onBudget); gate != nil {
				settings.Budgets = gate
			}
		}
	}
	if db != nil {
		_, artifactRoot, _, _ := storage.ResolvePaths(&cfg.Storage)
		settings.Erasure = &principalEraser{db: db, artifactRoot: artifactRoot, now: time.Now, runs: runs}
		if registry, err := buildAgentRegistry(cfg); err == nil {
			if evalStore, err := personaeval.NewSQLiteStore(db); err == nil {
				if gate, err := personaeval.NewGate(registry, evalStore); err == nil {
					settings.Evals = gate
				}
			}
		}
		if cfg.Access != nil {
			if handoffStore, err := handoff.NewSQLiteStore(db); err == nil {
				if gate, err := handoff.NewGate(handoffStore, time.Duration(cfg.Access.HandoffTimeout), time.Now); err == nil {
					settings.Handoffs = gate
				}
			}
		}
	}
	return settings
}

type approvalAdapter interface {
	approval.Channel
	approval.PersonaOwnerApprover
	ownerHandoffNotifier
}

func ownerApprovers(adapters []approvalAdapter) []approval.PersonaOwnerApprover {
	approvers := make([]approval.PersonaOwnerApprover, 0, len(adapters))
	for _, adapter := range adapters {
		approvers = append(approvers, adapter)
	}
	return approvers
}

func approvalChannelSlice(adapters []approvalAdapter) []approval.Channel {
	channels := make([]approval.Channel, 0, len(adapters))
	for _, adapter := range adapters {
		channels = append(channels, adapter)
	}
	return channels
}

func newOwnerRoute(adapters []approvalAdapter, routed func(ctx context.Context, result string)) (*approval.OwnerRoute, error) {
	return approval.NewOwnerRoute(approval.NewOwnerRouter(ownerApprovers(adapters), routed))
}

func newWorkflowRoute(adapters []approvalAdapter, routed func(ctx context.Context, result string)) (*approval.OwnerRoute, error) {
	return approval.NewWorkflowRoute(ownerApprovers(adapters), routed)
}

func approvalChannels(adapters []approvalAdapter, routes ...*approval.OwnerRoute) []approval.Channel {
	return approval.Targets(approvalChannelSlice(adapters), routes...)
}

func newEmailHandoffNotifier(adapters []approvalAdapter) email.HandoffNotifier {
	notifiers := make([]ownerHandoffNotifier, 0, len(adapters))
	for _, adapter := range adapters {
		notifiers = append(notifiers, adapter)
	}
	return &emailOwnerHandoffRouter{router: newOwnerHandoffRouter(notifiers)}
}

type channelBuildContext struct {
	cfg             *appconfig.Config
	router          *auraagent.Router
	db              *sql.DB
	artifactRoot    string
	visionSvc       *vision.Service
	speechIntake    *speech.Intake
	speechService   *speech.Service
	liveVoiceActive bool
	liveVoiceRouter *discordLiveVoiceRouter
	owners          *principal.Resolver
	principalRec    *telemetry.PrincipalRecorder
	accessRec       *telemetry.AccessRecorder
	ingressRec      *telemetry.IngressRecorder
	runs            *erasureRuns
	commands        *command.Dispatcher
	reviewerUndo    approval.ReviewerUndoHandler
	logger          *slog.Logger
}

type serverChannelResult struct {
	ports          []runtimechannelhost.ChannelPort
	checks         []health.RegisteredCheck
	approvers      []approvalAdapter
	emailMailboxes []*email.Adapter
	matrixAdapter  *matrix.Adapter
	ownerRoute     *approval.OwnerRoute
	workflowRoute  *approval.OwnerRoute
	accessRecorder *telemetry.AccessRecorder
}

func buildServerChannels(ctx context.Context, cfg *appconfig.Config, router *auraagent.Router, db *sql.DB, artifactRoot string, mp metric.MeterProvider, runs *erasureRuns, commands *command.Dispatcher, logger *slog.Logger, visionSvc ...*vision.Service) (serverChannelResult, error) {
	var sharedVision *vision.Service
	if len(visionSvc) > 0 {
		sharedVision = visionSvc[0]
	}
	return buildServerChannelsWithSpeech(ctx, cfg, router, db, artifactRoot, mp, runs, commands, logger, sharedVision, nil, nil, false, nil, nil)
}

func buildServerChannelsWithSpeech(ctx context.Context, cfg *appconfig.Config, router *auraagent.Router, db *sql.DB, artifactRoot string, mp metric.MeterProvider, runs *erasureRuns, commands *command.Dispatcher, logger *slog.Logger, sharedVision *vision.Service, speechIntake *speech.Intake, speechService *speech.Service, liveVoiceActive bool, liveVoiceRouter *discordLiveVoiceRouter, reviewerUndo approval.ReviewerUndoHandler) (serverChannelResult, error) {
	accessRecorder, err := telemetry.NewAccessRecorder(mp)
	if err != nil {
		return serverChannelResult{}, err
	}
	result := serverChannelResult{accessRecorder: accessRecorder}
	anyEnabled := cfg != nil && (cfg.Channels.Discord.Enabled || cfg.Channels.Telegram.Enabled || cfg.Channels.Slack.Enabled || cfg.Channels.Email.Enabled || cfg.Channels.Matrix.Enabled)
	var bc *channelBuildContext
	if anyEnabled {
		if sharedVision == nil {
			sharedVision = newVisionService(cfg, db, artifactRoot)
		}
		bc, err = newChannelBuildContext(cfg, router, db, artifactRoot, sharedVision, mp, accessRecorder, runs, commands, logger)
		if err != nil {
			return serverChannelResult{}, err
		}
		bc.reviewerUndo = reviewerUndo
		bc.speechIntake = speechIntake
		bc.speechService = speechService
		bc.liveVoiceActive = liveVoiceActive
		bc.liveVoiceRouter = liveVoiceRouter
		discordPorts, discordChecks, discordApprovers, err := buildDiscordAdapters(bc)
		if err != nil {
			return serverChannelResult{}, err
		}
		result.ports = append(result.ports, discordPorts...)
		result.checks = append(result.checks, discordChecks...)
		result.approvers = append(result.approvers, discordApprovers...)

		telegramPorts, telegramChecks, telegramApprovers, err := buildTelegramAdapters(bc)
		if err != nil {
			return serverChannelResult{}, err
		}
		result.ports = append(result.ports, telegramPorts...)
		result.checks = append(result.checks, telegramChecks...)
		result.approvers = append(result.approvers, telegramApprovers...)

		slackPorts, slackChecks, slackApprovers, err := buildSlackAdapters(bc)
		if err != nil {
			return serverChannelResult{}, err
		}
		result.ports = append(result.ports, slackPorts...)
		result.checks = append(result.checks, slackChecks...)
		result.approvers = append(result.approvers, slackApprovers...)
	}
	if cfg != nil && (cfg.Channels.HTTP.Enabled || cfg.Channels.Email.Enabled) {
		result.ownerRoute, err = newOwnerRoute(result.approvers, accessRecorder.ApprovalRouted)
		if err != nil {
			return serverChannelResult{}, err
		}
	}
	if len(result.approvers) > 0 {
		result.workflowRoute, err = newWorkflowRoute(result.approvers, accessRecorder.ApprovalRouted)
		if err != nil {
			return serverChannelResult{}, err
		}
	}
	if bc != nil && cfg.Channels.Email.Enabled {
		emailPorts, emailChecks, mailboxes, err := buildEmailAdapters(bc, result.ownerRoute, newEmailHandoffNotifier(result.approvers))
		if err != nil {
			return serverChannelResult{}, err
		}
		result.ports = append(result.ports, emailPorts...)
		result.checks = append(result.checks, emailChecks...)
		result.emailMailboxes = mailboxes
	}
	if bc != nil && cfg.Channels.Matrix.Enabled {
		matrixPorts, matrixChecks, matrixAdapter, err := buildMatrixAdapters(ctx, bc)
		if err != nil {
			return serverChannelResult{}, err
		}
		result.ports = append(result.ports, matrixPorts...)
		result.checks = append(result.checks, matrixChecks...)
		result.matrixAdapter = matrixAdapter
	}
	return result, nil
}

func newChannelBuildContext(cfg *appconfig.Config, router *auraagent.Router, db *sql.DB, artifactRoot string, visionSvc *vision.Service, mp metric.MeterProvider, accessRecorder *telemetry.AccessRecorder, runs *erasureRuns, commands *command.Dispatcher, logger *slog.Logger) (*channelBuildContext, error) {
	if router == nil {
		return nil, errors.New("persona router must not be nil")
	}
	owners, err := ownerResolver(cfg)
	if err != nil {
		return nil, err
	}
	principalRec, err := telemetry.NewPrincipalRecorder(mp)
	if err != nil {
		return nil, err
	}
	ingressRec, err := telemetry.NewIngressRecorder(mp)
	if err != nil {
		return nil, err
	}
	return &channelBuildContext{
		cfg:          cfg,
		router:       router,
		db:           db,
		artifactRoot: artifactRoot,
		visionSvc:    visionSvc,
		owners:       owners,
		principalRec: principalRec,
		accessRec:    accessRecorder,
		ingressRec:   ingressRec,
		runs:         runs,
		commands:     commands,
		logger:       logger,
	}, nil
}

func buildDiscordAdapter(cfg *appconfig.Config, account *discord.Account, db *sql.DB, artifactRoot string, deps *discord.Deps) (*discord.Adapter, error) {
	executor, err := newChannelEffects(db, deps.Logger)
	if err != nil {
		return nil, err
	}
	mediaStore, err := media.NewArtifactStore(storage.NewArtifactStore(db, artifactRoot, int64(cfg.Storage.ArtifactQuota)))
	if err != nil {
		return nil, err
	}
	sessions, err := access.NewSessionEnsurer(turnstore.NewSessionService(db))
	if err != nil {
		return nil, err
	}
	resolver, err := access.NewConversationResolver(turnstore.NewConversationSessionStore(db))
	if err != nil {
		return nil, err
	}
	resumes, err := discord.NewSQLiteResumeStore(db, account.Name)
	if err != nil {
		return nil, err
	}
	full := *deps
	full.Config = &cfg.Channels.Discord
	full.Account = account
	full.Resumes = resumes
	full.Effects = executor
	full.Media = mediaStore
	full.Sessions = sessions
	full.SessionResolver = resolver
	full.SecretVault = appconfig.BuildSecretVault(cfg)
	if full.Vision == nil {
		full.Vision = newVisionService(cfg, db, artifactRoot)
	}
	return discord.New(&full)
}

func ownerLocation(cfg *appconfig.Config) *time.Location {
	if cfg == nil || cfg.Owner == nil || cfg.Owner.Timezone == "" {
		return nil
	}
	loc, err := time.LoadLocation(cfg.Owner.Timezone)
	if err != nil {
		return nil
	}
	return loc
}

func buildDiscordAdapters(bc *channelBuildContext) ([]runtimechannelhost.ChannelPort, []health.RegisteredCheck, []approvalAdapter, error) {
	if !bc.cfg.Channels.Discord.Enabled {
		return nil, nil, nil, nil
	}
	ownerLoc := ownerLocation(bc.cfg)
	adapters := make(discord.Adapters, 0, len(bc.cfg.Channels.Discord.Accounts))
	ports := make([]runtimechannelhost.ChannelPort, 0, len(bc.cfg.Channels.Discord.Accounts))
	approvers := make([]approvalAdapter, 0, len(bc.cfg.Channels.Discord.Accounts))
	for i := range bc.cfg.Channels.Discord.Accounts {
		settings := channelAccessSettings(bc.cfg, bc.db, bc.accessRec, bc.runs)
		var discordSpeech *discord.SpeechDeps
		if bc.speechIntake != nil && bc.speechService != nil {
			discordSpeech = &discord.SpeechDeps{
				Intake:          bc.speechIntake,
				STT:             bc.speechService,
				Artifacts:       storage.NewArtifactStore(bc.db, bc.artifactRoot, int64(bc.cfg.Storage.ArtifactQuota)),
				VoiceNotes:      bc.cfg.Speech.VoiceNotes.Enabled,
				DefaultLanguage: bc.cfg.Speech.VoiceNotes.DefaultLanguage,
				FallbackToText:  bc.cfg.Speech.TTS.FallbackToText,
			}
		}
		var liveVoiceDeps *discord.LiveVoiceDeps
		if bc.liveVoiceActive && bc.cfg.Speech.DiscordLive.Enabled {
			liveVoiceDeps = &discord.LiveVoiceDeps{
				Config:     bc.cfg.Speech.DiscordLive,
				VoiceNotes: bc.cfg.Speech.VoiceNotes,
				TTS:        bc.cfg.Speech.TTS,
				STT:        bc.speechService,
				TTSPort:    bc.speechService,
			}
		}
		adapter, err := buildDiscordAdapter(bc.cfg, &bc.cfg.Channels.Discord.Accounts[i], bc.db, bc.artifactRoot, &discord.Deps{
			Logger:            bc.logger,
			PrincipalResolver: bc.owners,
			PersonaRouter:     bc.router,
			Access:            &settings,
			Commands:          bc.commands,
			OwnerLocation:     ownerLoc,
			Vision:            bc.visionSvc,
			Speech:            discordSpeech,
			LiveVoice:         liveVoiceDeps,
			ReviewerUndo:      bc.reviewerUndo,
			OnAdmitted: func(ctx context.Context, class principal.Class) {
				bc.principalRec.Admitted(ctx, string(class), principal.ChannelDiscord)
			},
			OnDropped: func(ctx context.Context, reason string) {
				bc.ingressRec.Dropped(ctx, principal.ChannelDiscord, reason)
			},
		})
		if err != nil {
			return nil, nil, nil, err
		}
		adapters = append(adapters, adapter)
		ports = append(ports, adapter)
		approvers = append(approvers, adapter)
	}
	if bc.liveVoiceRouter != nil {
		bc.liveVoiceRouter.registerAdapters(adapters...)
	}
	timeout := time.Duration(bc.cfg.Health.CheckTimeout)
	checks := make([]health.RegisteredCheck, 0, len(adapters.HealthChecks())+1)
	for _, check := range adapters.HealthChecks() {
		if check.Timeout == 0 {
			check.Timeout = timeout
		}
		checks = append(checks, check)
	}
	checks = append(checks, health.RegisteredCheck{
		ID:          "principal",
		Checker:     principal.IdentityMappingCheck{Owners: bc.owners},
		Timeout:     timeout,
		Remediation: principal.RemediationMapOwnerIdentity,
	})
	return ports, checks, approvers, nil
}

func buildMatrixAdapters(ctx context.Context, bc *channelBuildContext) ([]runtimechannelhost.ChannelPort, []health.RegisteredCheck, *matrix.Adapter, error) {
	if !bc.cfg.Channels.Matrix.Enabled {
		return nil, nil, nil, nil
	}
	executor, err := newChannelEffects(bc.db, bc.logger)
	if err != nil {
		return nil, nil, nil, err
	}
	sessions, err := access.NewSessionEnsurer(turnstore.NewSessionService(bc.db))
	if err != nil {
		return nil, nil, nil, err
	}
	resolver, err := access.NewConversationResolver(turnstore.NewConversationSessionStore(bc.db))
	if err != nil {
		return nil, nil, nil, err
	}
	artifactStore := storage.NewArtifactStore(bc.db, bc.artifactRoot, int64(bc.cfg.Storage.ArtifactQuota))
	mediaStore, err := media.NewArtifactStore(artifactStore)
	if err != nil {
		return nil, nil, nil, err
	}
	vault := appconfig.BuildSecretVault(bc.cfg)
	adapter, err := matrix.New(ctx, &matrix.Deps{
		Config:            &bc.cfg.Channels.Matrix,
		DataDir:           filepath.Dir(bc.artifactRoot),
		Effects:           executor,
		Sessions:          sessions,
		SessionResolver:   resolver,
		PrincipalResolver: bc.owners,
		SecretVault:       vault,
		Media:             mediaStore,
		Logger:            bc.logger,
		OnAdmitted: func(ctx context.Context, class principal.Class) {
			bc.principalRec.Admitted(ctx, string(class), principal.ChannelMatrix)
		},
		OnDropped: func(ctx context.Context, reason string) {
			bc.ingressRec.Dropped(ctx, principal.ChannelMatrix, reason)
		},
	})
	if err != nil {
		return nil, nil, nil, err
	}
	adapters := matrix.Adapters{adapter}
	timeout := time.Duration(bc.cfg.Health.CheckTimeout)
	checks := make([]health.RegisteredCheck, 0, len(adapters.HealthChecks()))
	for _, check := range adapters.HealthChecks() {
		if check.Timeout == 0 {
			check.Timeout = timeout
		}
		checks = append(checks, check)
	}
	return []runtimechannelhost.ChannelPort{adapter}, checks, adapter, nil
}

func registerMatrixReconcilers(reg *effect.ReconcilerRegistry, adapter *matrix.Adapter) error {
	if reg == nil || adapter == nil {
		return nil
	}
	return reg.Register(matrix.ProviderName, matrix.OpSendEncryptedMessage, adapter.EffectProvider(), adapter)
}

func buildTelegramAdapters(bc *channelBuildContext) ([]runtimechannelhost.ChannelPort, []health.RegisteredCheck, []approvalAdapter, error) {
	if !bc.cfg.Channels.Telegram.Enabled {
		return nil, nil, nil, nil
	}
	cursors, err := telegram.NewSQLiteCursorStore(bc.db)
	if err != nil {
		return nil, nil, nil, err
	}
	executor, err := newChannelEffects(bc.db, bc.logger)
	if err != nil {
		return nil, nil, nil, err
	}
	sessions, err := access.NewSessionEnsurer(turnstore.NewSessionService(bc.db))
	if err != nil {
		return nil, nil, nil, err
	}
	resolver, err := access.NewConversationResolver(turnstore.NewConversationSessionStore(bc.db))
	if err != nil {
		return nil, nil, nil, err
	}
	artifactStore := storage.NewArtifactStore(bc.db, bc.artifactRoot, int64(bc.cfg.Storage.ArtifactQuota))
	mediaStore, err := media.NewArtifactStore(artifactStore)
	if err != nil {
		return nil, nil, nil, err
	}
	var telegramSpeech *telegram.SpeechDeps
	if bc.speechIntake != nil && bc.speechService != nil {
		telegramSpeech = &telegram.SpeechDeps{
			Intake:          bc.speechIntake,
			STT:             bc.speechService,
			Artifacts:       artifactStore,
			VoiceNotes:      bc.cfg.Speech.VoiceNotes.Enabled,
			DefaultLanguage: bc.cfg.Speech.VoiceNotes.DefaultLanguage,
			FallbackToText:  bc.cfg.Speech.TTS.FallbackToText,
		}
	}
	vault := appconfig.BuildSecretVault(bc.cfg)
	ledger := turnstore.NewDedupeStore(bc.db)
	visionSvc := bc.visionSvc
	if visionSvc == nil {
		visionSvc = newVisionService(bc.cfg, bc.db, bc.artifactRoot)
	}
	settings := channelAccessSettings(bc.cfg, bc.db, bc.accessRec, bc.runs)
	ownerLoc := ownerLocation(bc.cfg)
	adapters := make(telegram.Adapters, 0, len(bc.cfg.Channels.Telegram.Accounts))
	ports := make([]runtimechannelhost.ChannelPort, 0, len(bc.cfg.Channels.Telegram.Accounts))
	approvers := make([]approvalAdapter, 0, len(bc.cfg.Channels.Telegram.Accounts))
	for i := range bc.cfg.Channels.Telegram.Accounts {
		adapter, err := telegram.New(&telegram.Deps{
			Config:            &bc.cfg.Channels.Telegram,
			Account:           &bc.cfg.Channels.Telegram.Accounts[i],
			Cursors:           cursors,
			Effects:           executor,
			Sessions:          sessions,
			Logger:            bc.logger,
			SessionResolver:   resolver,
			PersonaRouter:     bc.router,
			PrincipalResolver: bc.owners,
			Commands:          bc.commands,
			SecretVault:       vault,
			Media:             mediaStore,
			Vision:            visionSvc,
			Speech:            telegramSpeech,
			UpdateLedger:      ledger,
			Access:            &settings,
			OwnerLocation:     ownerLoc,
			ReviewerUndo:      bc.reviewerUndo,
			OnAdmitted: func(ctx context.Context, class principal.Class) {
				bc.principalRec.Admitted(ctx, string(class), principal.ChannelTelegram)
			},
			OnDropped: func(ctx context.Context, reason string) {
				bc.ingressRec.Dropped(ctx, principal.ChannelTelegram, reason)
			},
		})
		if err != nil {
			return nil, nil, nil, err
		}
		adapters = append(adapters, adapter)
		ports = append(ports, adapter)
		approvers = append(approvers, adapter)
	}
	checks := adapters.HealthChecks()
	for i := range checks {
		if checks[i].Timeout == 0 {
			checks[i].Timeout = time.Duration(bc.cfg.Health.CheckTimeout)
		}
	}
	return ports, checks, approvers, nil
}

func buildTelegramWebhookServer(cfg *appconfig.Config, ports []runtimechannelhost.ChannelPort) (*telegram.WebhookServer, error) {
	adapters := make([]*telegram.Adapter, 0, len(ports))
	for _, port := range ports {
		if adapter, ok := port.(*telegram.Adapter); ok {
			adapters = append(adapters, adapter)
		}
	}
	handler, err := telegram.NewWebhookHandler(adapters)
	if err != nil {
		return nil, err
	}
	return telegram.NewWebhookServer(handler, cfg.Channels.Telegram.Webhook.ListenAddress, time.Duration(cfg.Runtime.ShutdownTimeout)/telegramWebhookDrainDivisor)
}

func buildSlackAdapters(bc *channelBuildContext) ([]runtimechannelhost.ChannelPort, []health.RegisteredCheck, []approvalAdapter, error) {
	if !bc.cfg.Channels.Slack.Enabled {
		return nil, nil, nil, nil
	}
	executor, err := newChannelEffects(bc.db, bc.logger)
	if err != nil {
		return nil, nil, nil, err
	}
	sessions, err := access.NewSessionEnsurer(turnstore.NewSessionService(bc.db))
	if err != nil {
		return nil, nil, nil, err
	}
	artifactStore := storage.NewArtifactStore(bc.db, bc.artifactRoot, int64(bc.cfg.Storage.ArtifactQuota))
	mediaStore, err := media.NewArtifactStore(artifactStore)
	if err != nil {
		return nil, nil, nil, err
	}
	vault := appconfig.BuildSecretVault(bc.cfg)
	dedupe := turnstore.NewDedupeStore(bc.db)
	adapter, err := slack.New(&slack.Deps{
		Config:        &bc.cfg.Channels.Slack,
		Effects:       executor,
		Sessions:      sessions,
		Dedupe:        dedupe,
		Media:         mediaStore,
		Artifacts:     artifactStore,
		PersonaRouter: bc.router,
		SecretVault:   vault,
		Logger:        bc.logger,
		OnAdmitted: func(ctx context.Context, class principal.Class) {
			bc.principalRec.Admitted(ctx, string(class), slack.ChannelNamePrefix)
		},
		OnDropped: func(ctx context.Context, reason string) {
			bc.ingressRec.Dropped(ctx, slack.ChannelNamePrefix, reason)
		},
	})
	if err != nil {
		return nil, nil, nil, err
	}
	checks := adapter.HealthChecks()
	for i := range checks {
		if checks[i].Timeout == 0 {
			checks[i].Timeout = time.Duration(bc.cfg.Health.CheckTimeout)
		}
	}
	return []runtimechannelhost.ChannelPort{adapter}, checks, []approvalAdapter{adapter}, nil
}

func buildSlackWebhookServer(cfg *appconfig.Config, ports []runtimechannelhost.ChannelPort) (*slack.WebhookServer, error) {
	for _, port := range ports {
		if adapter, ok := port.(*slack.Adapter); ok {
			handler, err := slack.NewWebhookHandler(adapter)
			if err != nil {
				return nil, err
			}
			return slack.NewWebhookServer(handler, cfg.Channels.Slack.WebhookListenAddress, time.Duration(cfg.Runtime.ShutdownTimeout)/telegramWebhookDrainDivisor)
		}
	}
	return nil, errors.New("slack adapter is not registered for webhook server")
}

func buildEmailAdapters(bc *channelBuildContext, ownerRoute *approval.OwnerRoute, handoffs email.HandoffNotifier) ([]runtimechannelhost.ChannelPort, []health.RegisteredCheck, []*email.Adapter, error) {
	if !bc.cfg.Channels.Email.Enabled {
		return nil, nil, nil, nil
	}
	cursors, err := email.NewSQLiteCursorStore(bc.db)
	if err != nil {
		return nil, nil, nil, err
	}
	sessions, err := access.NewSessionEnsurer(turnstore.NewSessionService(bc.db))
	if err != nil {
		return nil, nil, nil, err
	}
	mediaStore, err := media.NewArtifactStore(storage.NewArtifactStore(bc.db, bc.artifactRoot, int64(bc.cfg.Storage.ArtifactQuota)))
	if err != nil {
		return nil, nil, nil, err
	}
	visionSvc := bc.visionSvc
	if visionSvc == nil {
		visionSvc = newVisionService(bc.cfg, bc.db, bc.artifactRoot)
	}
	adapters := make(email.Adapters, 0, len(bc.cfg.Channels.Email.Accounts))
	ports := make([]runtimechannelhost.ChannelPort, 0, len(bc.cfg.Channels.Email.Accounts))
	for i := range bc.cfg.Channels.Email.Accounts {
		account := &bc.cfg.Channels.Email.Accounts[i]
		imapConnector, err := email.NewIMAPConnector(account)
		if err != nil {
			return nil, nil, nil, err
		}
		mailer, err := email.NewSMTPMailer(account)
		if err != nil {
			return nil, nil, nil, err
		}
		executor, err := newChannelEffects(bc.db, bc.logger)
		if err != nil {
			return nil, nil, nil, err
		}
		settings := channelAccessSettings(bc.cfg, bc.db, bc.accessRec, bc.runs)
		adapter, err := email.New(&email.Deps{
			Config:            &bc.cfg.Channels.Email,
			Account:           account,
			Connector:         imapConnector,
			Mailer:            mailer,
			Cursors:           cursors,
			Effects:           executor,
			Sessions:          sessions,
			Logger:            bc.logger,
			PrincipalResolver: bc.owners,
			PersonaRouter:     bc.router,
			Access:            &email.AccessSettings{Budgets: settings.Budgets, Evals: settings.Evals, Handoffs: settings.Handoffs, Erasure: settings.Erasure},
			OwnerRoute:        ownerRoute,
			HandoffNotifier:   handoffs,
			Media:             mediaStore,
			Vision:            visionSvc,
			Deliveries:        emailDeliveryHistory{db: bc.db},
			OnAdmitted: func(ctx context.Context, class principal.Class) {
				bc.principalRec.Admitted(ctx, string(class), principal.ChannelEmail)
			},
			OnDropped: func(ctx context.Context, reason string) {
				bc.ingressRec.Dropped(ctx, principal.ChannelEmail, reason)
			},
		})
		if err != nil {
			return nil, nil, nil, err
		}
		adapters = append(adapters, adapter)
		ports = append(ports, adapter)
	}
	checks := adapters.HealthChecks()
	for i := range checks {
		if checks[i].Timeout == 0 {
			checks[i].Timeout = time.Duration(bc.cfg.Health.CheckTimeout)
		}
	}
	return ports, checks, []*email.Adapter(adapters), nil
}

type emailDeliveryHistory struct {
	db *sql.DB
}

func (h emailDeliveryHistory) SessionDeliveries(ctx context.Context, sessionID string) ([]string, error) {
	if h.db == nil || strings.TrimSpace(sessionID) == "" {
		return nil, nil
	}
	requests, err := effect.ListSucceededRequests(ctx, h.db, sessionID, "email", []string{"send_reply", "send_message"})
	if err != nil {
		return nil, err
	}
	var bodies []string
	for _, raw := range requests {
		var req struct {
			Body string `json:"body"`
		}
		if err := json.Unmarshal(raw, &req); err == nil && req.Body != "" {
			bodies = append(bodies, req.Body)
		}
	}
	return bodies, nil
}

type channelProviderRetry struct {
	provider  string
	at        time.Time
	intentIDs []string
}

type channelRecoveryRetry struct {
	journal *effect.Journal
	clock   durable.Clock
	logger  *slog.Logger
	retries []channelProviderRetry
}

func (r channelRecoveryRetry) pending() bool { return len(r.retries) > 0 }

func (r channelRecoveryRetry) run(ctx context.Context) {
	retries := slices.Clone(r.retries)
	slices.SortFunc(retries, func(a, b channelProviderRetry) int {
		return a.at.Compare(b.at)
	})
	for _, item := range retries {
		wait := item.at.Sub(r.clock.Now()) + time.Nanosecond
		if wait > 0 {
			select {
			case <-ctx.Done():
				return
			case <-r.clock.Timer(wait):
			}
		}
		report, err := r.journal.RecoverIntents(ctx, item.intentIDs)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			r.logger.ErrorContext(ctx, "channel effect recovery retry failed", "component", item.provider, "error", err)
			continue
		}
		r.logger.InfoContext(ctx, "channel effects recovered", "component", item.provider, "scanned", report.Scanned, "claimed", report.Claimed)
	}
}

func enabledChannelEffectProviders(cfg *appconfig.Config) []string {
	if cfg == nil {
		return nil
	}
	var providers []string
	if cfg.Channels.Email.Enabled {
		providers = append(providers, email.ProviderName)
	}
	if cfg.Channels.Discord.Enabled {
		providers = append(providers, discord.ProviderName)
	}
	if cfg.Channels.Telegram.Enabled {
		providers = append(providers, telegram.ProviderName)
	}
	if cfg.Channels.Slack.Enabled {
		providers = append(providers, slack.ProviderName)
	}
	return providers
}

func recoverChannelEffects(ctx context.Context, cfg *appconfig.Config, db *sql.DB, logger *slog.Logger) (channelRecoveryRetry, error) {
	return recoverChannelEffectsWithClock(ctx, cfg, db, durable.RealClock(), logger)
}

func recoverChannelEffectsWithClock(ctx context.Context, cfg *appconfig.Config, db *sql.DB, clock durable.Clock, logger *slog.Logger) (channelRecoveryRetry, error) {
	providers := enabledChannelEffectProviders(cfg)
	if len(providers) == 0 {
		return channelRecoveryRetry{}, nil
	}
	if logger == nil {
		logger = slog.Default()
	}
	if clock == nil {
		clock = durable.RealClock()
	}
	journal, err := effect.NewJournal(db, effect.Options{Logger: logger, Clock: clock, Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		return channelRecoveryRetry{}, err
	}
	var retries []channelProviderRetry
	for _, provider := range providers {
		report, err := journal.RecoverProvider(ctx, provider)
		if err != nil {
			return channelRecoveryRetry{}, fmt.Errorf("recover %s effects: %w", provider, err)
		}
		logger.InfoContext(ctx, "channel effects recovered", "component", provider, "scanned", report.Scanned, "claimed", report.Claimed)
		if len(report.Pending) > 0 {
			retries = append(retries, channelProviderRetry{
				provider:  provider,
				at:        report.RetryAt,
				intentIDs: report.Pending,
			})
		}
	}
	return channelRecoveryRetry{journal: journal, clock: clock, logger: logger, retries: retries}, nil
}

type apiKeyDirectory struct {
	keys principal.APIKeyStore
}

func (d *apiKeyDirectory) GetByID(ctx context.Context, id string) (httpchat.Key, bool, error) {
	key, err := d.keys.GetByID(ctx, id)
	if code, ok := fault.CodeOf[principal.ErrorCode](err); ok && code == principal.ErrorCodeAPIKeyNotFound {
		return httpchat.Key{}, false, nil
	}
	if err != nil {
		return httpchat.Key{}, false, err
	}
	class, ok := principal.APIKeyClass(key.Class)
	if !ok {
		return httpchat.Key{}, false, fault.New(httpchat.ErrorCodeInvalidArgument, fmt.Sprintf("api key %s has an unknown class", key.ID))
	}
	return httpchat.Key{
		ID: key.ID, Digest: key.KeySHA256, PersonaID: key.PersonaID, Class: class,
		Scopes: key.Scopes, MaxRequestsPerMinute: key.MaxRequestsPerMinute, DailyBudgetMicros: key.DailyBudgetMicros,
		CreatedAt: key.CreatedAt, Revoked: !key.Active(),
	}, true, nil
}

type httpSessionStore struct {
	sessions turnstore.SessionService
}

func (s *httpSessionStore) Get(ctx context.Context, id string) (httpchat.Session, bool, error) {
	found, err := s.sessions.Get(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return httpchat.Session{}, false, nil
	}
	if code, ok := fault.CodeOf[turnstore.ErrorCode](err); ok && code == turnstore.ErrorCodeSessionNotFound {
		return httpchat.Session{}, false, nil
	}
	if err != nil {
		return httpchat.Session{}, false, err
	}
	return httpchat.Session{ID: found.ID, OwnerID: found.OwnerID, PersonaID: found.AgentID}, true, nil
}

func (s *httpSessionStore) Create(ctx context.Context, sess *httpchat.Session) error {
	now := time.Now().UTC()
	return s.sessions.Create(ctx, &turn.Session{
		ID: sess.ID, OwnerID: sess.OwnerID, AgentID: sess.PersonaID,
		Metadata: json.RawMessage(`{}`), CreatedAt: now, UpdatedAt: now,
	})
}

type httpHandoffReplies struct {
	replies handoff.ReplyStore
}

func (r *httpHandoffReplies) List(ctx context.Context, sessionID string, afterSequence uint64, limit int) ([]httpchat.HandoffReply, error) {
	stored, err := r.replies.List(ctx, sessionID, afterSequence, limit)
	if err != nil {
		return nil, err
	}
	replies := make([]httpchat.HandoffReply, 0, len(stored))
	for i := range stored {
		replies = append(replies, httpchat.HandoffReply{Sequence: stored[i].Sequence, Text: stored[i].Text, CreatedAt: stored[i].CreatedAt})
	}
	return replies, nil
}

func buildHTTPChat(cfg *appconfig.Config, db *sql.DB, backend turn.AgentRuntime, registry *auraagent.Registry, recorder *telemetry.AccessRecorder, approvals *approval.OwnerRoute, logger *slog.Logger, opts ...func(*httpchat.Deps)) (*httpchat.Server, []health.RegisteredCheck, error) {
	settings := &cfg.Channels.HTTP
	if !settings.Enabled {
		return nil, nil, nil
	}
	replyStore, err := handoff.NewReplyStore(turnstore.NewTurnStore(db))
	if err != nil {
		return nil, nil, err
	}
	deps := &httpchat.Deps{
		Config:        settings,
		Keys:          &apiKeyDirectory{keys: principal.NewAPIKeyStore(db)},
		Sessions:      &httpSessionStore{sessions: turnstore.NewSessionService(db)},
		Replies:       &httpHandoffReplies{replies: replyStore},
		Personas:      registry,
		Runtime:       backend,
		Access:        channelAccessSettings(cfg, db, recorder, nil),
		Approvals:     approvals,
		AnswerTexts:   runtimeengine.DeliveryTexts,
		ShutdownGrace: time.Duration(cfg.Runtime.ShutdownTimeout) / httpChatDrainDivisor,
		Logger:        logger,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(deps)
		}
	}
	if deps.MCP == nil && cfg.MCPServer.Enabled && cfg.MCPServer.HTTPEnabled {
		transport, err := httpchat.NewMCPTransport(&httpchat.MCPTransportOptions{
			Backend:              &appMCPBackend{cfg: cfg},
			ListenAddress:        settings.ListenAddress,
			AllowNonLoopback:     cfg.MCPServer.AllowNonLoopback,
			AllowApprovalGated:   cfg.MCPServer.AllowApprovalGated,
			MaxRequestsPerMinute: cfg.MCPServer.MaxRequestsPerMinute,
			MaxBodyBytes:         settings.MaxBodyBytes,
		})
		if err != nil {
			return nil, nil, err
		}
		deps.MCP = transport
	}
	if deps.A2A == nil && cfg.Federation.A2AServerEnabled {
		a2aTransport, err := httpchat.NewA2ATransport(&httpchat.A2ATransportOptions{
			Personas:        registry,
			Runtime:         backend,
			Sessions:        deps.Sessions,
			Budgets:         deps.Access.Budgets,
			Evals:           deps.Access.Evals,
			AnswerTexts:     deps.AnswerTexts,
			MaxPayloadBytes: cfg.Federation.MaxPayloadBytes,
		})
		if err != nil {
			return nil, nil, err
		}
		deps.A2A = a2aTransport
	}
	srv, err := httpchat.New(deps)
	if err != nil {
		return nil, nil, err
	}
	checks := srv.HealthChecks()
	for i := range checks {
		if checks[i].Timeout == 0 {
			checks[i].Timeout = time.Duration(cfg.Health.CheckTimeout)
		}
	}
	return srv, checks, nil
}

type appMCPBackend struct {
	cfg      *appconfig.Config
	registry *operation.Registry
}

func (b *appMCPBackend) AllowedOperations() []httpchat.MCPOperationInfo {
	if b == nil || b.cfg == nil {
		return nil
	}
	descs := appconfig.OperationDescriptors()
	out := make([]httpchat.MCPOperationInfo, 0, len(b.cfg.MCPServer.AllowOperations))
	for _, id := range b.cfg.MCPServer.AllowOperations {
		desc, ok := descs[id]
		if !ok || mcpserver.OperationForbiddenReason(&desc) != "" {
			continue
		}
		out = append(out, httpchat.MCPOperationInfo{
			ID:          desc.ID,
			Summary:     desc.Summary,
			Risk:        desc.Risk,
			InputSchema: mcpserver.DescriptorInputSchema(&desc),
		})
	}
	return out
}

type delegationReceiptHook struct {
	store *platformdelegation.Store
}

func (h *delegationReceiptHook) OnEffectSettled(ctx context.Context, intent *effect.Intent) error {
	if h == nil || h.store == nil {
		return errors.New("delegation receipt hook is not initialized")
	}
	if intent == nil {
		return nil
	}
	settledAt := intent.UpdatedAt
	if intent.FinishedAt != nil {
		settledAt = *intent.FinishedAt
	}
	_, err := h.store.EmitReceiptForSettlement(ctx, principal.OwnerID, intent.ID, intent.RequestDigest, string(intent.State), settledAt)
	return err
}

func (b *appMCPBackend) Execute(ctx context.Context, opID string, caller *httpchat.Principal, arguments json.RawMessage, idempotencyKey string) (json.RawMessage, error) {
	if b == nil || b.registry == nil {
		return nil, fault.New(mcpserver.ErrorCodeInternal, "operation registry is not configured")
	}
	if caller.Delegated {
		ctx = platformdelegation.WithDelegationContext(ctx, platformdelegation.DelegationContext{
			OwnerID:    caller.ID,
			GrantID:    caller.GrantID,
			ActorChain: caller.ActorChain,
		})
	}
	res, err := b.registry.Invoke(ctx, opID, &operation.Call{
		Caller: operation.Caller{
			Surface:     operation.SurfaceChat,
			PrincipalID: caller.ID,
			Class:       caller.Class,
			AgentID:     caller.PersonaID,
			Channel:     principal.ChannelHTTP,
			Direct:      true,
			Tainted:     caller.Tainted,
			TaintSource: caller.TaintSource,
			ActorChain:  caller.ActorChain,
			TaskID:      caller.TaskID,
			GrantID:     caller.GrantID,
		},
		Input:          arguments,
		IdempotencyKey: idempotencyKey,
	})
	if err != nil {
		return nil, err
	}
	return res.Data, nil
}

func (b *appMCPBackend) ReadResource(ctx context.Context, uri string, caller *httpchat.Principal) (json.RawMessage, error) {
	if caller.Delegated {
		ctx = platformdelegation.WithDelegationContext(ctx, platformdelegation.DelegationContext{
			OwnerID:    caller.ID,
			GrantID:    caller.GrantID,
			ActorChain: caller.ActorChain,
		})
	}
	opExec := &operationRegistryExecutor{registry: b.registry}
	return opExec.ReadResource(ctx, uri, &operation.Caller{
		Surface:     operation.SurfaceChat,
		PrincipalID: caller.ID,
		Class:       caller.Class,
		AgentID:     caller.PersonaID,
		Channel:     principal.ChannelHTTP,
		Direct:      true,
		Tainted:     caller.Tainted,
		TaintSource: caller.TaintSource,
		ActorChain:  caller.ActorChain,
		TaskID:      caller.TaskID,
		GrantID:     caller.GrantID,
	})
}

type a2aTaskLedgerAdapter struct {
	store *federation.Store
}

func (a *a2aTaskLedgerAdapter) RecordInboundTask(ctx context.Context, id, personaID, state string, at time.Time) error {
	if a == nil || a.store == nil {
		return errors.New("a2a task ledger adapter is not initialized")
	}
	return a.store.CreateTask(ctx, &federation.Task{
		ID:          id,
		OwnerID:     principal.OwnerID,
		Direction:   federation.DirectionInbound,
		PersonaID:   personaID,
		State:       state,
		Tainted:     true,
		TaintSource: string(turn.TaintSourceA2AInbound),
		CreatedAt:   at,
		UpdatedAt:   at,
	})
}

func (a *a2aTaskLedgerAdapter) UpdateInboundTaskState(ctx context.Context, id, state string, at time.Time) error {
	if a == nil || a.store == nil {
		return errors.New("a2a task ledger adapter is not initialized")
	}
	return a.store.UpdateTaskState(ctx, id, state, "", "", at)
}

type appSessionStoreAdapter struct {
	db *sql.DB
	ss turnstore.SessionService
	ts *turnstore.TurnStore
}

func (a *appSessionStoreAdapter) Create(ctx context.Context, sess *turn.Session) error {
	return a.ss.Create(ctx, sess)
}

func (a *appSessionStoreAdapter) Get(ctx context.Context, sessionID string) (turn.Session, error) {
	return a.ss.Get(ctx, sessionID)
}

func (a *appSessionStoreAdapter) ListEvents(ctx context.Context, sessionID string, afterSequence uint64, limit int) ([]turn.Event, error) {
	return a.ss.ListEvents(ctx, sessionID, afterSequence, limit)
}

func (a *appSessionStoreAdapter) ListEventsPage(ctx context.Context, filter turnstore.ListEventsFilter) (turnstore.ListEventsPage, error) {
	return a.ts.ListEventsPage(ctx, filter)
}

func (a *appSessionStoreAdapter) ListOwnerSessions(ctx context.Context, filter *turnstore.ListSessionsFilter) (turnstore.ListSessionsPage, error) {
	return a.ts.ListOwnerSessions(ctx, filter)
}

func (a *appSessionStoreAdapter) LatestSessionSequence(ctx context.Context, sessionID string) (uint64, error) {
	return a.ts.LatestSessionSequence(ctx, sessionID)
}

func (a *appSessionStoreAdapter) SetSessionDeliveryMode(ctx context.Context, sessionID string, mode turn.DeliveryMode) error {
	return a.ts.SetSessionDeliveryMode(ctx, sessionID, mode)
}

func (a *appSessionStoreAdapter) SetSessionTitle(ctx context.Context, sessionID, title string, manual bool) (updated bool, saved string, err error) {
	return a.ts.SetSessionTitle(ctx, sessionID, title, manual)
}

func (a *appSessionStoreAdapter) SetSessionProject(ctx context.Context, ownerID, sessionID, projectID string) error {
	return a.ts.SetSessionProject(ctx, ownerID, sessionID, projectID)
}

func (a *appSessionStoreAdapter) SetSessionSecurityModes(ctx context.Context, req *turnstore.SetSessionSecurityModesRequest) (turnstore.SessionSecurityModes, error) {
	return a.ts.SetSessionSecurityModes(ctx, req)
}

func listSessionMemoryDocIDs(ctx context.Context, conn sqlite.Querier, ownerID, sessionID string) ([]string, error) {
	rows, err := conn.QueryContext(ctx,
		`SELECT id FROM memory_document WHERE owner_id = ? AND session_id = ?`,
		ownerID, sessionID,
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list session memory documents: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan session memory document: %w", err))
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (a *appSessionStoreAdapter) DeleteOwnerSession(ctx context.Context, req *turnstore.DeleteSessionRequest) (turnstore.DeleteSessionResult, error) {
	if a.db == nil || req == nil {
		return a.ts.DeleteOwnerSession(ctx, req)
	}
	consStore, err := memoryconsolidation.NewSQLiteStore(a.db)
	if err != nil {
		return turnstore.DeleteSessionResult{}, err
	}
	var out turnstore.DeleteSessionResult
	err = sqlite.RunInTx(ctx, a.db, func(txCtx context.Context) error {
		docIDs, derr := listSessionMemoryDocIDs(txCtx, sqlite.Conn(txCtx, a.db), req.OwnerID, req.SessionID)
		if derr != nil {
			return derr
		}
		var delErr error
		out, delErr = a.ts.DeleteOwnerSession(txCtx, req)
		if delErr != nil {
			return delErr
		}
		now := time.Now().UTC()
		if _, cerr := consStore.CascadeForgetDocuments(txCtx, req.OwnerID, docIDs, now); cerr != nil {
			return cerr
		}
		if _, cerr := consStore.CascadeForgetSessions(txCtx, req.OwnerID, []string{req.SessionID}, now); cerr != nil {
			return cerr
		}
		return nil
	})
	if err != nil {
		return turnstore.DeleteSessionResult{}, err
	}
	return out, nil
}

func buildSessionTitler(
	cfg *appconfig.Config,
	liveCfg *atomic.Pointer[appconfig.Config],
	db *sql.DB,
	models harness.ModelSource,
	hub *turn.SessionHub,
	logger *slog.Logger,
) (*runtimesessions.SessionTitler, error) {
	var resolveModel func(context.Context) (aurallm.LLM, error)
	if models != nil {
		resolveModel = func(ctx context.Context) (aurallm.LLM, error) {
			curCfg := cfg
			if liveCfg != nil {
				if loaded := liveCfg.Load(); loaded != nil {
					curCfg = loaded
				}
			}
			candidates := []string{"fast", "auxiliary", "primary"}
			var lastErr error
			for _, route := range candidates {
				lookupName, _ := resolveGoalModelTarget(curCfg, route)
				if strings.TrimSpace(lookupName) == "" {
					continue
				}
				m, err := models.LLM(ctx, lookupName)
				if err == nil && m != nil {
					return m, nil
				}
				lastErr = err
			}
			if curCfg != nil {
				if _, target, ok := model.ResolveDefaultTarget(curCfg.Models, curCfg.ModelRoutes); ok && strings.TrimSpace(target) != "" {
					m, err := models.LLM(ctx, target)
					if err == nil && m != nil {
						return m, nil
					}
					lastErr = err
				}
			}
			return nil, lastErr
		}
	}
	var onTitled func(ownerID, sessionID, title string)
	if hub != nil {
		onTitled = func(ownerID, sessionID, title string) {
			raw, err := json.Marshal(struct {
				SessionID   string `json:"session_id"`
				Title       string `json:"title"`
				TitleLocked bool   `json:"title_locked"`
			}{
				SessionID:   sessionID,
				Title:       title,
				TitleLocked: false,
			})
			if err != nil {
				return
			}
			hub.Publish(ownerID, &turn.HubFrame{
				Stream:    turn.HubStreamChat,
				Type:      "session.updated",
				SessionID: sessionID,
				Payload:   raw,
			})
		}
	}
	return runtimesessions.NewSessionTitler(runtimesessions.SessionTitlerDeps{
		Store:        turnstore.NewTurnStore(db),
		ResolveModel: resolveModel,
		OnTitled:     onTitled,
		Logger:       logger,
	})
}

func (a *appSessionStoreAdapter) ForkSession(ctx context.Context, req *turnstore.ForkRequest) (*turnstore.ForkResult, error) {
	return turnstore.ForkSession(ctx, a.db, req)
}

type appPersonaLookup struct {
	registry *auraagent.Registry
}

func (p *appPersonaLookup) HasAgent(agentID string) bool {
	if p == nil || p.registry == nil {
		return agentID == auraagent.DefaultID
	}
	def, ok := p.registry.Lookup(agentID)
	return ok && def.Enabled
}

func (p *appPersonaLookup) DefaultAgentID() string {
	return auraagent.DefaultID
}

func (p *appPersonaLookup) ListPersonas() []appchannel.PersonaSummary {
	if p == nil || p.registry == nil {
		return []appchannel.PersonaSummary{{
			ID:         auraagent.DefaultID,
			Name:       auraagent.DefaultName,
			IsDefault:  true,
			IsBuiltin:  true,
			Enabled:    true,
			ShowInChat: true,
			Audience:   auraagent.AudienceOwner,
		}}
	}
	defs := p.registry.List()
	out := make([]appchannel.PersonaSummary, 0, len(defs))
	for i := range defs {
		def := &defs[i]
		name := strings.TrimSpace(def.Name)
		if name == "" {
			name = capitalizePersonaID(def.ID)
		}
		budget := def.Limits.BudgetTokens
		if budget <= 0 && def.Limits.DefaultBudgetTokens > 0 && def.Limits.DefaultBudgetTokens <= int64(^uint(0)>>1) {
			budget = int(def.Limits.DefaultBudgetTokens)
		}
		baseInstructions, _ := p.registry.BaseInstructions(def.ID)
		out = append(out, appchannel.PersonaSummary{
			ID:             def.ID,
			Name:           name,
			Description:    strings.TrimSpace(def.Description),
			Instructions:   strings.TrimSpace(baseInstructions),
			IsDefault:      def.ID == auraagent.DefaultID,
			IsBuiltin:      def.IsBuiltin,
			IsCustomized:   def.IsCustomized,
			Enabled:        def.Enabled,
			ShowInChat:     def.ShowInChat,
			ToolsInherited: def.ToolsInherited,
			ModelRoute:     strings.TrimSpace(def.ModelRoute),
			Audience:       strings.TrimSpace(def.Audience),
			BudgetTokens:   budget,
			Tools:          slices.Clone(def.Tools),
			Plugins:        slices.Clone(def.Plugins),
			Knowledge:      slices.Clone(def.Knowledge),
			PrincipalTools: slices.Clone(def.PrincipalTools),
			PublicTools:    slices.Clone(def.PublicTools),
		})
	}
	slices.SortFunc(out, func(a, b appchannel.PersonaSummary) int {
		if a.IsDefault != b.IsDefault {
			if a.IsDefault {
				return -1
			}
			return 1
		}
		return cmp.Or(
			strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)),
			strings.Compare(a.ID, b.ID),
		)
	})
	return out
}

func capitalizePersonaID(id string) string {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return ""
	}
	r, size := utf8.DecodeRuneInString(trimmed)
	return string(unicode.ToUpper(r)) + trimmed[size:]
}

type appTurnSubmitter struct {
	engine *runtimeengine.Engine
	hub    *turn.SessionHub
	logger *slog.Logger
}

func (s *appTurnSubmitter) Submit(ctx context.Context, req *turn.TurnRequest) (appchannel.SubmitResult, error) {
	if s == nil || s.engine == nil || req == nil {
		return appchannel.SubmitResult{}, fault.New(ErrorCodeInvalidArgument, "app turn submitter is not configured")
	}
	type admitOutcome struct {
		result appchannel.SubmitResult
		err    error
	}
	acceptedCh := make(chan admitOutcome, 1)
	runCtx, cancelRun := context.WithCancel(context.WithoutCancel(ctx))
	go func() {
		defer cancelRun()
		signalled := false
		for ev, err := range s.engine.Run(runCtx, req) {
			if err != nil {
				if !signalled {
					acceptedCh <- admitOutcome{err: err}
				}
				if s.hub != nil {
					raw, mErr := json.Marshal(struct {
						Error string `json:"error"`
					}{Error: err.Error()})
					if mErr == nil {
						s.hub.Publish(req.PrincipalID, &turn.HubFrame{
							Stream:    turn.HubStreamChat,
							Type:      turn.EventKindTurnFailed,
							SessionID: req.SessionID,
							TurnID:    req.TurnID,
							Payload:   raw,
						})
					}
				}
				return
			}
			if !signalled {
				res := appchannel.SubmitResult{TurnID: cmp.Or(ev.TurnID, req.TurnID)}
				if ev.Kind == turn.EventKindTurnSteered {
					res.Steered = true
					if sp, ok := turn.DecodeSteerPayload(ev.Payload); ok {
						res.SteerID = sp.SteerID
						if sp.TargetTurnID != "" {
							res.TurnID = sp.TargetTurnID
						}
					}
				}
				acceptedCh <- admitOutcome{result: res}
				signalled = true
			}
			if s.hub != nil && ev.Kind == turn.EventKindModelDelta {
				s.hub.Publish(req.PrincipalID, &turn.HubFrame{
					Stream:     turn.HubStreamChat,
					Type:       ev.Kind,
					SessionID:  ev.SessionID,
					SessionSeq: ev.Sequence,
					TurnID:     ev.TurnID,
					Payload:    ev.Payload,
				})
			}
		}
		if !signalled {
			acceptedCh <- admitOutcome{result: appchannel.SubmitResult{TurnID: req.TurnID}}
		}
	}()
	select {
	case out := <-acceptedCh:
		if out.err != nil {
			return appchannel.SubmitResult{}, out.err
		}
		return out.result, nil
	case <-ctx.Done():
		cancelRun()
		return appchannel.SubmitResult{}, ctx.Err()
	}
}

func (s *appTurnSubmitter) Cancel(ctx context.Context, sessionID string) (bool, error) {
	if s == nil || s.engine == nil {
		return false, fault.New(ErrorCodeInvalidArgument, "app turn submitter is not configured")
	}
	_, cancelled, err := s.engine.CancelActive(ctx, sessionID)
	return cancelled, err
}

func (s *appTurnSubmitter) HasActiveTurn(ctx context.Context, sessionID string) (bool, error) {
	if s == nil || s.engine == nil {
		return false, fault.New(ErrorCodeInvalidArgument, "app turn submitter is not configured")
	}
	return s.engine.HasActiveTurn(ctx, sessionID)
}

type broadcastQuietHoursPolicy struct {
	mu       sync.RWMutex
	enabled  bool
	location *time.Location
	startMin int
	endMin   int
}

func newBroadcastQuietHoursPolicy(cfg *broadcast.Config) *broadcastQuietHoursPolicy {
	p := &broadcastQuietHoursPolicy{}
	p.Apply(cfg, "")
	return p
}

func (p *broadcastQuietHoursPolicy) Apply(cfg *broadcast.Config, ownerTZ string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if cfg == nil || !cfg.QuietHours.Enabled {
		p.enabled = false
		p.location = nil
		p.startMin = 0
		p.endMin = 0
		return
	}
	tzName := cmp.Or(strings.TrimSpace(cfg.Timezone), strings.TrimSpace(ownerTZ), "UTC")
	loc, err := time.LoadLocation(tzName)
	if err != nil || loc == nil {
		loc = time.UTC
	}
	startMin, err1 := broadcast.ParseHourMinute(cfg.QuietHours.Start)
	endMin, err2 := broadcast.ParseHourMinute(cfg.QuietHours.End)
	if err1 != nil || err2 != nil || startMin == endMin {
		p.enabled = false
		p.location = nil
		p.startMin = 0
		p.endMin = 0
		return
	}
	p.enabled = true
	p.location = loc
	p.startMin = startMin
	p.endMin = endMin
}

func (p *broadcastQuietHoursPolicy) InQuietHours(now time.Time) (bool, time.Time) {
	if p == nil {
		return false, time.Time{}
	}
	p.mu.RLock()
	enabled := p.enabled
	location := p.location
	startMin := p.startMin
	endMin := p.endMin
	p.mu.RUnlock()
	if !enabled || location == nil {
		return false, time.Time{}
	}
	wall := now.In(location)
	wallMin := wall.Hour()*60 + wall.Minute()
	var inWindow bool
	if startMin < endMin {
		inWindow = wallMin >= startMin && wallMin < endMin
	} else {
		inWindow = wallMin >= startMin || wallMin < endMin
	}
	if !inWindow {
		return false, time.Time{}
	}
	endHour, endMinute := endMin/60, endMin%60
	release := wallclock.ResolveLocalInstant(location, wall.Year(), wall.Month(), wall.Day(), endHour, endMinute)
	if !release.After(now) {
		next := wall.AddDate(0, 0, 1)
		release = wallclock.ResolveLocalInstant(location, next.Year(), next.Month(), next.Day(), endHour, endMinute)
	}
	return true, release.UTC()
}

type broadcastFallbackNotifier struct {
	broadcaster      *broadcast.Broadcaster
	ownerDestination string
}

func (f *broadcastFallbackNotifier) NotifyOwnerFallback(ctx context.Context, msg *appdevice.FallbackMessage) error {
	if f == nil {
		return errors.New("broadcast fallback notifier is not initialized")
	}
	if f.broadcaster == nil || msg == nil {
		return nil
	}
	dest := strings.TrimSpace(f.ownerDestination)
	if dest == "" {
		if pol := f.broadcaster.PolicySnapshot(); strings.TrimSpace(pol.OwnerDestination) != "" {
			dest = strings.TrimSpace(pol.OwnerDestination)
		} else {
			dest = "default"
		}
	}
	if route, resolveErr := f.broadcaster.Resolve(dest); resolveErr == nil && route.Source == appchannel.CommandChannel {
		return nil
	}
	mappedPriority := broadcast.PriorityInfo
	switch msg.Priority {
	case appdevice.PushPriorityUrgent:
		mappedPriority = broadcast.PriorityUrgent
	case appdevice.PushPriorityTimeSensitive:
		mappedPriority = broadcast.PriorityWarning
	}
	title := strings.TrimSpace(msg.Title)
	body := strings.TrimSpace(msg.Text)
	rendered := title
	switch {
	case title != "" && body != "":
		rendered = title + "\n" + body
	case title == "" && body != "":
		rendered = body
	case title == "" && body == "":
		rendered = "Aura needs your attention"
	}
	contentRaw, err := json.Marshal(struct {
		Text string `json:"text"`
	}{
		Text: rendered,
	})
	if err != nil {
		return err
	}
	_, _, err = f.broadcaster.Submit(ctx, &broadcast.Notification{
		Producer:         "app_push_fallback",
		IdempotencyKey:   "app-fallback:" + msg.EventType + ":" + msg.RefID,
		Priority:         mappedPriority,
		DestinationAlias: dest,
		ContentJSON:      string(contentRaw),
		CreatedAt:        time.Now().UTC(),
	})
	return err
}

func buildAppPushSender(
	cfg *appchannel.Config,
	liveCfg *atomic.Pointer[appconfig.Config],
	identity *appdevice.ServerIdentity,
	vapid *appdevice.VAPIDKey,
	appServerRef *atomic.Pointer[appchannel.Server],
) appdevice.PushSender {
	if cfg == nil {
		return nil
	}
	liveAppCfg := func() appchannel.Config {
		if liveCfg != nil {
			if loaded := liveCfg.Load(); loaded != nil {
				return loaded.Channels.App
			}
		}
		return *cfg
	}
	gwAllowed := func() bool {
		return liveAppCfg().Push.GatewayAllowed
	}
	gwBaseURL := func() string {
		cur := liveAppCfg()
		if appServerRef != nil {
			if srv := appServerRef.Load(); srv != nil && srv.Handler() != nil {
				st := srv.Handler().RelayStatus()
				cur.Relay.Enabled = st.Enabled
				if st.RelayURL != "" {
					cur.Relay.URL = st.RelayURL
				}
			}
		}
		return appchannel.EffectivePushGatewayURL(&cur)
	}
	router := &appdevice.RouterPushSender{
		UnifiedPush: appdevice.NewUnifiedPushSender(&appdevice.UnifiedPushSenderOptions{
			VAPID:   vapid,
			Subject: cfg.PublicBaseURL,
		}),
	}
	if identity != nil {
		router.Gateway = appdevice.NewGatewayPushSender(&appdevice.GatewayPushSenderOptions{
			BaseURL:          gwBaseURL,
			GatewayAllowed:   gwAllowed,
			ServerPrivateKey: identity.PrivateKey(),
		})
	}
	if cfg.Push.APNs.Enabled {
		ref := cfg.Push.APNs.PrivateKeyRef.Reference()
		router.APNs = appdevice.NewAPNsSender(&appdevice.APNsSenderOptions{
			KeyID:          cfg.Push.APNs.KeyID,
			TeamID:         cfg.Push.APNs.TeamID,
			BundleID:       cfg.Push.APNs.BundleID,
			PrivateKeyPEM:  ref.Resolve,
			DefaultSandbox: cfg.Push.APNs.Sandbox,
		})
	}
	if cfg.Push.FCM.Enabled {
		ref := cfg.Push.FCM.ServiceAccountRef.Reference()
		router.FCM = appdevice.NewFCMSender(&appdevice.FCMSenderOptions{
			ProjectID:          cfg.Push.FCM.ProjectID,
			ServiceAccountJSON: ref.Resolve,
		})
	}
	return router
}

func buildAppDevicesStatus(cfg *appchannel.Config) devices.StatusInfo {
	if cfg == nil {
		return devices.StatusInfo{}
	}
	return devices.StatusInfo{
		Enabled:              cfg.Enabled,
		ListenAddress:        cfg.ListenAddress,
		PublicBaseURL:        cfg.PublicBaseURL,
		PhoneAddress:         cfg.PhoneAddress,
		RelayEnabled:         cfg.Relay.Enabled,
		RelayURL:             cfg.Relay.URL,
		OfficialServicesHost: appchannel.EffectiveOfficialServicesHost(),
		GatewayAllowed:       cfg.Push.GatewayAllowed,
		APNsEnabled:          cfg.Push.APNs.Enabled,
		FCMEnabled:           cfg.Push.FCM.Enabled,
		UnifiedPushEnabled:   true,
	}
}

type appCommandWiring struct {
	dispatcher *command.Dispatcher
	effects    chatcommand.Effects
	skills     command.Skills
	operations appchannel.OperationProjection
}

type appWorkspaceWiring struct {
	checkpoints            *workspace.CheckpointManager
	projects               *workspace.ProjectStore
	securityPolicy         *security.Policy
	profile                string
	configPath             string
	safeMode               bool
	meshMod                *mesh.Module
	diagnostics            appchannel.DiagnosticsService
	vapidKey               *appdevice.VAPIDKey
	pushDispatcher         *appdevice.PushDispatcher
	onPhoneBackgrounded    func(context.Context, string, string)
	onPairingCancelled     func(context.Context, *durable.ApprovalCard)
	onSelfUpdateJobManager func(closeFn func(context.Context) error)
	staffMod               *staff.Module
	onInboxCleanup         func(closeFn func(context.Context) error)
	secretVault            *secret.Vault
	liveCfg                *atomic.Pointer[appconfig.Config]
	activeCapabilities     []string
	plugins                *plugin.Service
	pluginMod              *plugin.Module
	registryClient         *auraregistry.Client
	skillsEngine           *skills.Engine
	agentRegistry          *auraagent.Registry
	mcpMod                 *mcp.Module
	knowledgeSvc           *knowledge.Service
}

type appPersonaCapabilitiesCatalogProvider struct {
	cfg                *appconfig.Config
	liveCfg            *atomic.Pointer[appconfig.Config]
	activeCapabilities []string
	plugins            *plugin.Service
	mcpMod             *mcp.Module
	knowledgeSvc       *knowledge.Service
}

func (p *appPersonaCapabilitiesCatalogProvider) currentConfig() *appconfig.Config {
	if p != nil && p.liveCfg != nil {
		if loaded := p.liveCfg.Load(); loaded != nil {
			return loaded
		}
	}
	if p == nil {
		return nil
	}
	return p.cfg
}

func (p *appPersonaCapabilitiesCatalogProvider) CapabilitiesCatalog(ctx context.Context) (appchannel.PersonaCapabilitiesCatalog, error) {
	if p == nil {
		return appchannel.PersonaCapabilitiesCatalog{}, fault.New(ErrorCodeInvalidArgument, "persona capabilities catalog provider is nil")
	}
	activeSet := make(map[string]bool, len(p.activeCapabilities))
	for _, capName := range p.activeCapabilities {
		activeSet[capName] = true
	}
	defs := appconfig.BuiltinToolDefinitions()
	catalogTools := make([]appchannel.CatalogToolEntry, 0, len(defs)+1)
	seenTools := make(map[string]struct{}, len(defs)+1)
	for i := range defs {
		def := &defs[i]
		if def.Name == "" || def.Channel != "" || tools.IsKnowledgeTool(def.Name) {
			continue
		}
		if _, dup := seenTools[def.Name]; dup {
			continue
		}
		seenTools[def.Name] = struct{}{}
		catalogTools = append(catalogTools, buildCatalogToolEntry(def, activeSet))
	}
	if _, exists := seenTools[tools.OperationSearchToolName]; !exists {
		catalogTools = append(catalogTools, appchannel.CatalogToolEntry{
			Name:                 tools.OperationSearchToolName,
			Label:                "Aura Operations Discovery",
			Description:          "Discover and run built-in Aura operations (memory, profile, schedules, goals, delegation).",
			Category:             "operations",
			CategoryLabel:        "Aura Operations",
			Risk:                 "read",
			OptIn:                true,
			OwnerOnly:            true,
			RequiredCapabilities: []string{},
			MissingCapabilities:  []string{},
			Available:            true,
			AllowTrusted:         false,
			AllowPublic:          false,
		})
	}

	catalogPlugins := make([]appchannel.CatalogPluginEntry, 0)
	if p.plugins != nil {
		summaries, err := p.plugins.List(ctx)
		if err != nil {
			return appchannel.PersonaCapabilitiesCatalog{}, fmt.Errorf("list plugins for persona catalog: %w", err)
		}
		for i := range summaries {
			s := &summaries[i]
			entry := appchannel.CatalogPluginEntry{
				ID:      s.ID,
				Name:    cmp.Or(strings.TrimSpace(s.Name), s.ID),
				State:   s.State,
				Enabled: s.State == plugin.StateActive,
				Tools:   []string{},
			}
			rev, revErr := p.plugins.Review(ctx, s.ID)
			if revErr != nil && !fault.HasCode(revErr, plugin.ErrNotFound) {
				return appchannel.PersonaCapabilitiesCatalog{}, fmt.Errorf("review plugin %q for persona catalog: %w", s.ID, revErr)
			}
			if revErr == nil {
				entry.Description = strings.TrimSpace(rev.Description)
				for j := range rev.Tools {
					entry.Tools = append(entry.Tools, tools.PluginToolWireName(s.ID, rev.Tools[j].Name))
				}
			}
			catalogPlugins = append(catalogPlugins, entry)
		}
	}

	catalogMCP := make([]appchannel.CatalogMCPServerEntry, 0)
	cfg := p.currentConfig()
	statusByServer := make(map[string]mcp.ServerStatus)
	if p.mcpMod != nil && p.mcpMod.Manager() != nil {
		statuses := p.mcpMod.Manager().Statuses()
		for i := range statuses {
			statusByServer[statuses[i].Name] = statuses[i]
		}
	}
	if cfg != nil && cfg.MCP != nil {
		for i := range cfg.MCP.Servers {
			srv := &cfg.MCP.Servers[i]
			st, hasStatus := statusByServer[srv.Name]
			entryTools := []string{}
			if hasStatus && len(st.Tools) > 0 {
				entryTools = slices.Clone(st.Tools)
			}
			catalogMCP = append(catalogMCP, appchannel.CatalogMCPServerEntry{
				Name:      srv.Name,
				Entry:     tools.MCPServerEntry(srv.Name),
				Transport: srv.Transport,
				Trusted:   hasStatus && st.Connected && !st.Quarantined,
				Tools:     entryTools,
			})
		}
	}

	catalogKB := make([]appchannel.CatalogKnowledgeCollectionEntry, 0)
	if p.knowledgeSvc != nil {
		cols, err := p.knowledgeSvc.List(ctx)
		if err != nil {
			return appchannel.PersonaCapabilitiesCatalog{}, fmt.Errorf("list knowledge collections for persona catalog: %w", err)
		}
		for i := range cols {
			catalogKB = append(catalogKB, appchannel.CatalogKnowledgeCollectionEntry{
				ID:      cols[i].ID,
				Name:    cols[i].ID,
				Trusted: strings.EqualFold(cols[i].Trust, "trusted"),
			})
		}
	}

	return appchannel.PersonaCapabilitiesCatalog{
		Tools:                catalogTools,
		Plugins:              catalogPlugins,
		MCPServers:           catalogMCP,
		KnowledgeCollections: catalogKB,
	}, nil
}

func buildCatalogToolEntry(def *tools.Definition, activeCaps map[string]bool) appchannel.CatalogToolEntry {
	label, description, category, categoryLabel := describeBuiltinCatalogTool(def.Name, def.Description)
	reqCaps := slices.Clone(def.RequiredCapabilities)
	if reqCaps == nil {
		reqCaps = []string{}
	}
	missing := make([]string, 0)
	for _, capName := range reqCaps {
		if !activeCaps[capName] {
			missing = append(missing, capName)
		}
	}
	risk := "read"
	switch {
	case def.Risk == tools.RiskDestructive:
		risk = "destructive"
	case def.Effectful || def.StateChanging || def.RequiresApproval:
		risk = "effect"
	}
	ownerOnly := def.OwnerOptIn || tools.IsOperationEntry(def.Name)
	allowTrusted := !ownerOnly && def.Name != "staff_ask_owner"
	allowPublic := allowTrusted && !def.Effectful && !def.StateChanging && !def.RequiresApproval && !def.Orchestration && !def.OptIn
	return appchannel.CatalogToolEntry{
		Name:                 def.Name,
		Label:                label,
		Description:          description,
		Category:             category,
		CategoryLabel:        categoryLabel,
		Risk:                 risk,
		OptIn:                def.OptIn,
		OwnerOnly:            ownerOnly,
		RequiredCapabilities: reqCaps,
		MissingCapabilities:  missing,
		Available:            len(missing) == 0,
		AllowTrusted:         allowTrusted,
		AllowPublic:          allowPublic,
	}
}

func describeBuiltinCatalogTool(name, fallbackDesc string) (label, description, category, categoryLabel string) {
	type toolMeta struct {
		label         string
		description   string
		category      string
		categoryLabel string
	}
	known := map[string]toolMeta{
		"web_search":            {label: "Web Search", description: "Search the web for current information.", category: "web", categoryLabel: "Web & Research"},
		"web_fetch":             {label: "Web Page Reading", description: "Fetch and read public web pages.", category: "web", categoryLabel: "Web & Research"},
		"read_file":             {label: "Read Project Files", description: "Read files inside attached project folders.", category: "files", categoryLabel: "Project Files"},
		"list_dir":              {label: "List Folders", description: "Browse directory contents inside project folders.", category: "files", categoryLabel: "Project Files"},
		"grep_search":           {label: "Search Inside Files", description: "Search text and code patterns across project files.", category: "files", categoryLabel: "Project Files"},
		"find_files":            {label: "Find Files by Name", description: "Locate files matching glob patterns.", category: "files", categoryLabel: "Project Files"},
		"write_file":            {label: "Create & Overwrite Files", description: "Create or overwrite files inside writable project folders.", category: "files", categoryLabel: "Project Files"},
		"edit_file":             {label: "Edit Files", description: "Apply targeted edits inside writable project folders.", category: "files", categoryLabel: "Project Files"},
		"multi_edit":            {label: "Multi-Edit Files", description: "Apply multiple atomic edits across a file.", category: "files", categoryLabel: "Project Files"},
		"move_file":             {label: "Move & Rename Files", description: "Move or rename files inside writable project folders.", category: "files", categoryLabel: "Project Files"},
		"delete_file":           {label: "Delete Files", description: "Delete files inside writable project folders (approval-gated).", category: "files", categoryLabel: "Project Files"},
		"git_status":            {label: "Git Status", description: "Inspect working tree and staged changes.", category: "coding", categoryLabel: "Git & Code Intelligence"},
		"git_diff":              {label: "Git Diff", description: "View line-by-line Git diffs.", category: "coding", categoryLabel: "Git & Code Intelligence"},
		"git_log":               {label: "Git History", description: "Inspect recent Git commits.", category: "coding", categoryLabel: "Git & Code Intelligence"},
		"git_branch":            {label: "Git Branches", description: "List or create local Git branches.", category: "coding", categoryLabel: "Git & Code Intelligence"},
		"git_commit":            {label: "Git Commit", description: "Create Git commits with owner approval.", category: "coding", categoryLabel: "Git & Code Intelligence"},
		"git_push":              {label: "Git Push", description: "Push commits to a remote repository with owner approval.", category: "coding", categoryLabel: "Git & Code Intelligence"},
		"lsp_query":             {label: "Code Intelligence (LSP)", description: "Look up definitions, references, types, and diagnostics.", category: "coding", categoryLabel: "Git & Code Intelligence"},
		"exec":                  {label: "Sandboxed Shell Commands", description: "Run bounded shell commands inside the Linux OS sandbox.", category: "execution", categoryLabel: "Shell & Code Runner"},
		"code_execute":          {label: "Sandboxed Code Runner", description: "Run isolated Python, JavaScript, or Go scripts.", category: "execution", categoryLabel: "Shell & Code Runner"},
		"code_mode_run":         {label: "Batch Read-Only Scripts", description: "Run short sandboxed scripts to batch multiple read-only lookups.", category: "execution", categoryLabel: "Shell & Code Runner"},
		"skill_run_script":      {label: "Skill Scripts", description: "Run approved sandboxed scripts bundled with active skills.", category: "execution", categoryLabel: "Shell & Code Runner"},
		"todo_update":           {label: "Task Checklists", description: "Track multi-step checklists in chat.", category: "planning", categoryLabel: "Planning & Collaboration"},
		"plan_submit":           {label: "Plan Mode", description: "Draft a structured plan for review before taking action.", category: "planning", categoryLabel: "Planning & Collaboration"},
		"plan_step":             {label: "Plan Progress", description: "Update progress on active plan steps.", category: "planning", categoryLabel: "Planning & Collaboration"},
		"ask_question":          {label: "Interactive Clarification", description: "Ask structured multiple-choice questions before acting.", category: "planning", categoryLabel: "Planning & Collaboration"},
		"handoff_to_owner":      {label: "Escalate to Owner", description: "Hand a guest conversation over to the owner.", category: "planning", categoryLabel: "Planning & Collaboration"},
		"workflow_list":         {label: "List Workflows", description: "View available durable workflows and routines.", category: "orchestration", categoryLabel: "Workflows & Multi-Agent"},
		"workflow_start":        {label: "Start Workflow", description: "Launch a durable multi-step workflow.", category: "orchestration", categoryLabel: "Workflows & Multi-Agent"},
		"workflow_status":       {label: "Workflow Status", description: "Inspect the state of a running workflow.", category: "orchestration", categoryLabel: "Workflows & Multi-Agent"},
		"workflow_cancel":       {label: "Cancel Workflow", description: "Cancel a running workflow.", category: "orchestration", categoryLabel: "Workflows & Multi-Agent"},
		"workflow_propose":      {label: "Propose Workflow", description: "Generate a declarative workflow draft for owner approval.", category: "orchestration", categoryLabel: "Workflows & Multi-Agent"},
		"workflow_save_routine": {label: "Save Routine", description: "Save an approved workflow as a reusable routine.", category: "orchestration", categoryLabel: "Workflows & Multi-Agent"},
	}
	if m, ok := known[name]; ok {
		return m.label, m.description, m.category, m.categoryLabel
	}
	switch {
	case strings.HasPrefix(name, "browser_"):
		return humanizeToolSlug(name), cmp.Or(strings.TrimSpace(fallbackDesc), "Interact with web pages inside an isolated headless browser."), "browser", "Browser Automation"
	case strings.HasPrefix(name, "cc_"):
		return humanizeToolSlug(name), cmp.Or(strings.TrimSpace(fallbackDesc), "Coordinate multi-agent Command Center runs."), "orchestration", "Workflows & Multi-Agent"
	case strings.HasPrefix(name, "spawn_child"), strings.HasPrefix(name, "wait_children"), strings.HasPrefix(name, "message_child"), strings.HasPrefix(name, "staff_"):
		return humanizeToolSlug(name), cmp.Or(strings.TrimSpace(fallbackDesc), "Delegate or coordinate tasks with specialist personas."), "orchestration", "Workflows & Multi-Agent"
	case strings.HasPrefix(name, "artifact_"):
		return humanizeToolSlug(name), cmp.Or(strings.TrimSpace(fallbackDesc), "Inspect or read saved session artifacts."), "files", "Project Files"
	case strings.HasPrefix(name, "federation_"):
		return humanizeToolSlug(name), cmp.Or(strings.TrimSpace(fallbackDesc), "Collaborate with approved A2A federated peers."), "orchestration", "Workflows & Multi-Agent"
	default:
		return humanizeToolSlug(name), cmp.Or(strings.TrimSpace(fallbackDesc), "Built-in assistant tool."), "other", "Other Tools"
	}
}

func humanizeToolSlug(slug string) string {
	parts := strings.Split(strings.TrimSpace(slug), "_")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			continue
		}
		switch part {
		case "lsp", "mcp", "cc", "kb", "url", "id":
			out = append(out, strings.ToUpper(part))
		default:
			out = append(out, capitalizePersonaID(part))
		}
	}
	return strings.Join(out, " ")
}

type securityScopeResolver struct {
	turns    *turnstore.TurnStore
	projects *workspace.ProjectStore
}

func newSecurityScopeResolver(db *sql.DB, projects *workspace.ProjectStore) security.ScopeResolver {
	if db == nil && projects == nil {
		return nil
	}
	var turns *turnstore.TurnStore
	if db != nil {
		turns = turnstore.NewTurnStore(db)
	}
	return &securityScopeResolver{
		turns:    turns,
		projects: projects,
	}
}

func (r *securityScopeResolver) LoadScopeOverrides(ctx context.Context, scope security.Scope) (security.ScopedOverrides, error) {
	if r == nil {
		return security.ScopedOverrides{}, security.Errorf(security.ErrorCodeStorageFailed, "security scope resolver is unavailable")
	}
	var out security.ScopedOverrides
	projectID := strings.TrimSpace(scope.ProjectID)
	if r.turns != nil && strings.TrimSpace(scope.SessionID) != "" {
		sessModes, found, err := r.turns.GetSessionSecurityModes(ctx, scope.SessionID)
		if err != nil {
			return security.ScopedOverrides{}, err
		}
		if found {
			if sessModes.ApprovalMode != "" {
				out.SessionApprovalMode = security.ApprovalMode(sessModes.ApprovalMode)
			}
			if sessModes.SandboxMode != "" {
				out.SessionSandboxMode = security.SandboxMode(sessModes.SandboxMode)
			}
			out.SessionSandboxExpiresAt = sessModes.SandboxExpiresAt
			if projectID == "" {
				projectID = strings.TrimSpace(sessModes.ProjectID)
			}
		}
	}
	if r.projects != nil && projectID != "" {
		projApproval, projSandbox, found, err := r.projects.GetProjectSecurityDefaults(ctx, projectID)
		if err != nil {
			return security.ScopedOverrides{}, err
		}
		if found {
			if projApproval != "" {
				out.ProjectApprovalMode = security.ApprovalMode(projApproval)
			}
			if projSandbox != "" {
				out.ProjectSandboxMode = security.SandboxMode(projSandbox)
			}
		}
	}
	return out, nil
}

type appRuntimeMetaProvider struct {
	profile  string
	safeMode bool
	meshMod  *mesh.Module
}

func (p *appRuntimeMetaProvider) RuntimeMeta(ctx context.Context) appchannel.ServerRuntimeMeta {
	meta := appchannel.ServerRuntimeMeta{
		Profile:       p.profile,
		SafeMode:      p.safeMode,
		ServerVersion: version,
		ServerCommit:  commit,
		ServerBuilt:   date,
	}
	if meta.Profile == "" {
		meta.Profile = "core"
	}
	if p.meshMod != nil && p.meshMod.Service() != nil {
		if snap, err := p.meshMod.Service().Status(ctx, principal.OwnerID); err == nil && snap != nil {
			meta.MeshStatus = appchannel.MeshStatusSummary{
				Enabled:      snap.Enabled,
				Role:         snap.Role,
				NodeName:     snap.NodeName,
				IsLeader:     snap.IsActiveLeader,
				FencingEpoch: snap.FencingEpoch,
				PeerCount:    snap.ActivePeers,
			}
		}
	}
	return meta
}

type appPluginsHubProvider struct {
	cfg            *appconfig.Config
	liveCfg        *atomic.Pointer[appconfig.Config]
	plugins        *plugin.Service
	pluginMod      *plugin.Module
	registryClient *auraregistry.Client
	skillsEngine   *skills.Engine
	agentRegistry  *auraagent.Registry
	mcpMod         *mcp.Module
}

func (p *appPluginsHubProvider) currentConfig() *appconfig.Config {
	if p != nil && p.liveCfg != nil {
		if loaded := p.liveCfg.Load(); loaded != nil {
			return loaded
		}
	}
	if p == nil {
		return nil
	}
	return p.cfg
}

func (p *appPluginsHubProvider) PluginsCatalog(ctx context.Context) (appchannel.PluginsCatalogResponse, error) {
	if p == nil {
		return appchannel.PluginsCatalogResponse{}, fault.New(ErrorCodeInvalidArgument, "plugins hub provider is nil")
	}
	resolver := auth.NewSecretResolver()
	googleIDVal, googleIDErr := resolver.ResolveSecret(ctx, "env://AURA_GOOGLE_CLIENT_ID")
	googleSecVal, googleSecErr := resolver.ResolveSecret(ctx, "env://AURA_GOOGLE_CLIENT_SECRET")
	googleConfigured := googleIDErr == nil && strings.TrimSpace(googleIDVal) != "" && googleSecErr == nil && strings.TrimSpace(googleSecVal) != ""

	cfg := p.currentConfig()
	personasByPlugin, personasByMCP := p.personaBindingsByIntegration(cfg)

	installedPlugins := make([]appchannel.InstalledPluginItem, 0)
	installedPluginIDs := make(map[string]bool)
	if p.plugins != nil {
		summaries, err := p.plugins.List(ctx)
		if err != nil {
			return appchannel.PluginsCatalogResponse{}, fmt.Errorf("list installed plugins: %w", err)
		}
		for i := range summaries {
			s := &summaries[i]
			installedPluginIDs[s.ID] = true
			item := appchannel.InstalledPluginItem{
				ID:              s.ID,
				Name:            cmp.Or(strings.TrimSpace(s.Name), s.ID),
				Version:         s.Version,
				State:           s.State,
				Enabled:         s.State == plugin.StateActive,
				PendingApproval: s.State == plugin.StateQuarantined || (s.ApprovedVersion != "" && s.ApprovedVersion != s.Version),
				Digest:          s.DigestPrefix,
				AuthKind:        "none",
				AuthStatus:      "none",
				RequiredSecrets: []appchannel.PluginSecretRequirement{},
				Egress:          []string{},
				Tools:           []appchannel.PluginToolSummary{},
				EnabledPersonas: slices.Clone(personasByPlugin[s.ID]),
			}
			rev, revErr := p.plugins.Review(ctx, s.ID)
			if revErr == nil && rev != nil {
				item.Description = strings.TrimSpace(rev.Description)
				if rev.Digest != "" {
					item.Digest = rev.Digest
				}
				if rev.Auth.Kind != "" {
					item.AuthKind = rev.Auth.Kind
				}
				item.Egress = slices.Clone(rev.Egress)
				item.RequiredSecrets = buildPluginSecretRequirements(ctx, p.plugins, rev.Secrets)
				for j := range rev.Tools {
					rt := &rev.Tools[j]
					item.Tools = append(item.Tools, appchannel.PluginToolSummary{
						ID:          rt.ID,
						Name:        rt.Name,
						Label:       humanizePluginToolLabel(rt.Name),
						Description: strings.TrimSpace(rt.Description),
						Tier:        cmp.Or(strings.TrimSpace(rt.Tier), "read"),
					})
				}
			}
			if status, stErr := p.plugins.CheckAuthStatus(ctx, s.ID); stErr == nil && status != "" {
				item.AuthStatus = status
			}
			installedPlugins = append(installedPlugins, item)
		}
	}

	installedMCP := make([]appchannel.InstalledMCPServerItem, 0)
	installedMCPNames := make(map[string]bool)
	statusByServer := make(map[string]mcp.ServerStatus)
	if p.mcpMod != nil && p.mcpMod.Manager() != nil {
		statuses := p.mcpMod.Manager().Statuses()
		for i := range statuses {
			statusByServer[statuses[i].Name] = statuses[i]
		}
	}
	if cfg != nil && cfg.MCP != nil {
		for i := range cfg.MCP.Servers {
			srv := &cfg.MCP.Servers[i]
			installedMCPNames[strings.ToLower(srv.Name)] = true
			st, hasStatus := statusByServer[srv.Name]
			trustState := "untrusted"
			trusted := false
			pinnedCount := 0
			serverTools := []string{}
			if hasStatus {
				serverTools = slices.Clone(st.Tools)
				pinnedCount = len(st.Tools)
				switch {
				case st.Quarantined:
					trustState = "quarantined"
				case st.Connected:
					trustState = "trusted"
					trusted = true
				default:
					trustState = "disconnected"
				}
			}
			targetSummary := srv.URL
			if targetSummary == "" {
				targetSummary = strings.TrimSpace(srv.Command + " " + strings.Join(srv.Args, " "))
			}
			installedMCP = append(installedMCP, appchannel.InstalledMCPServerItem{
				Name:            srv.Name,
				Entry:           tools.MCPServerEntry(srv.Name),
				Transport:       srv.Transport,
				TargetSummary:   targetSummary,
				TrustState:      trustState,
				Trusted:         trusted,
				PinnedToolCount: pinnedCount,
				Tools:           serverTools,
				EnabledPersonas: slices.Clone(personasByMCP[tools.MCPServerEntry(srv.Name)]),
			})
		}
	}

	installedSkills := make([]appchannel.InstalledSkillItem, 0)
	installedSkillIDs := make(map[string]bool)
	if p.skillsEngine != nil {
		entries := p.skillsEngine.Catalog()
		for i := range entries {
			entry := &entries[i]
			installedSkillIDs[entry.ID] = true
			installedSkillIDs[strings.ToLower(entry.Name)] = true
			installedSkills = append(installedSkills, appchannel.InstalledSkillItem{
				ID:          entry.ID,
				Name:        entry.Name,
				Description: entry.Description,
				Origin:      entry.Origin,
				State:       "active",
				Enabled:     true,
			})
		}
	}

	discover := buildBuiltInDiscoverCatalog(ctx, p.plugins, installedPluginIDs, installedMCPNames, googleConfigured)
	discoverIdxByID := make(map[string]int, len(discover))
	for i := range discover {
		discoverIdxByID[discover[i].Kind+":"+discover[i].ID] = i
	}

	regStatus := appchannel.PluginRegistryStatus{Enabled: false, Reachable: false}
	if p.registryClient != nil && p.registryClient.Enabled() {
		regStatus.Enabled = true
		regCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		idx, regErr := p.registryClient.LoadIndex(regCtx)
		cancel()
		if regErr != nil {
			regStatus.ErrorHint = "Curated registry is currently unreachable; showing built-in catalog entries."
		} else if idx != nil {
			regStatus.Reachable = true
			for i := range idx.Plugins {
				rp := &idx.Plugins[i]
				latest := latestRegistryVersion(rp.Versions)
				if pos, exists := discoverIdxByID["connector:"+rp.ID]; exists {
					if latest != "" {
						discover[pos].Version = latest
						discover[pos].RegistryRef = rp.ID + "@" + latest
					}
					if rp.Description != "" {
						discover[pos].Description = rp.Description
					}
					continue
				}
				preview := make([]string, 0, len(rp.Tools))
				for j := range rp.Tools {
					preview = append(preview, humanizePluginToolLabel(rp.Tools[j].Name))
				}
				discover = append(discover, appchannel.DiscoverPluginItem{
					ID:              rp.ID,
					Kind:            "connector",
					Category:        "developer_tools",
					CategoryLabel:   "Community & Registry",
					Name:            cmp.Or(strings.TrimSpace(rp.Name), rp.ID),
					Description:     strings.TrimSpace(rp.Description),
					IconKey:         "puzzle",
					AuthKind:        cmp.Or(strings.TrimSpace(rp.AuthKind), "none"),
					InstallSource:   "registry",
					RegistryRef:     rp.ID,
					Version:         latest,
					Installed:       installedPluginIDs[rp.ID],
					RequiredSecrets: []appchannel.PluginSecretRequirement{},
					Egress:          slices.Clone(rp.Egress),
					ToolsPreview:    preview,
				})
			}
			for i := range idx.Skills {
				rs := &idx.Skills[i]
				latest := latestRegistryVersion(rs.Versions)
				discover = append(discover, appchannel.DiscoverPluginItem{
					ID:              rs.ID,
					Kind:            "skill",
					Category:        "skills",
					CategoryLabel:   "Skills",
					Name:            cmp.Or(strings.TrimSpace(rs.Name), rs.ID),
					Description:     strings.TrimSpace(rs.Description),
					IconKey:         "sparkles",
					AuthKind:        "none",
					InstallSource:   "registry",
					RegistryRef:     rs.ID,
					Version:         latest,
					Installed:       installedSkillIDs[rs.ID] || installedSkillIDs[strings.ToLower(rs.Name)],
					RequiredSecrets: []appchannel.PluginSecretRequirement{},
					Egress:          []string{},
					ToolsPreview:    []string{},
				})
			}
		}
	}

	return appchannel.PluginsCatalogResponse{
		Installed: appchannel.InstalledPluginsBundle{
			Plugins:    installedPlugins,
			MCPServers: installedMCP,
			Skills:     installedSkills,
		},
		Discover:              discover,
		RegistryStatus:        regStatus,
		GoogleOAuthConfigured: googleConfigured,
	}, nil
}

func (p *appPluginsHubProvider) StartPluginOAuth(ctx context.Context, pluginID, callbackURL string) (appchannel.PluginOAuthStartResponse, error) {
	if p == nil || p.plugins == nil {
		return appchannel.PluginOAuthStartResponse{}, fault.New(appchannel.ErrorCodeUnavailable, "plugin service is unavailable")
	}
	rev, err := p.plugins.Review(ctx, pluginID)
	if err != nil {
		return appchannel.PluginOAuthStartResponse{}, mapPluginHubError(err)
	}
	if rev.Auth.Kind != plugin.AuthOAuth2 {
		return appchannel.PluginOAuthStartResponse{}, fault.New(appchannel.ErrorCodeInvalidArgument, "plugin does not use oauth2 authorization")
	}
	reqs := buildPluginSecretRequirements(ctx, p.plugins, rev.Secrets)
	missing := false
	for i := range reqs {
		if !reqs[i].Configured {
			missing = true
			break
		}
	}
	if missing {
		return appchannel.PluginOAuthStartResponse{
			Status:          "credentials_missing",
			RequiredSecrets: reqs,
		}, nil
	}
	started, err := p.plugins.BeginWebOAuthLogin(ctx, pluginID, callbackURL)
	if err != nil {
		if fault.HasCode(err, auth.ErrRequired) {
			return appchannel.PluginOAuthStartResponse{
				Status:          "credentials_missing",
				RequiredSecrets: reqs,
			}, nil
		}
		return appchannel.PluginOAuthStartResponse{}, mapPluginHubError(err)
	}
	return appchannel.PluginOAuthStartResponse{
		Status:       "ready",
		AuthorizeURL: started.AuthorizeURL,
		State:        started.State,
		RedirectURI:  started.RedirectURI,
		Mode:         started.Mode,
		ExpiresAt:    appchannel.FormatOAuthExpiry(started.ExpiresAt),
	}, nil
}

func (p *appPluginsHubProvider) CompletePluginOAuthCallback(ctx context.Context, pluginID string, params appchannel.PluginOAuthCallbackParams) (bool, error) {
	if p == nil || p.plugins == nil {
		return false, fault.New(appchannel.ErrorCodeUnavailable, "plugin service is unavailable")
	}
	if err := p.plugins.CompleteWebOAuthCallback(ctx, pluginID, auth.WebLoginCallbackInput{
		State:         params.State,
		Code:          params.Code,
		Issuers:       params.Issuers,
		ProviderError: params.ProviderError,
	}); err != nil {
		return false, mapPluginHubError(err)
	}
	if p.pluginMod != nil {
		reloaded, _ := p.pluginMod.ReconcilePlugin(ctx, pluginID)
		return reloaded, nil
	}
	return false, nil
}

func (p *appPluginsHubProvider) CompletePluginOAuthPaste(ctx context.Context, pluginID, state, callbackURL string) (bool, error) {
	if p == nil || p.plugins == nil {
		return false, fault.New(appchannel.ErrorCodeUnavailable, "plugin service is unavailable")
	}
	if err := p.plugins.CompleteWebOAuthPaste(ctx, pluginID, state, callbackURL); err != nil {
		return false, mapPluginHubError(err)
	}
	if p.pluginMod != nil {
		reloaded, _ := p.pluginMod.ReconcilePlugin(ctx, pluginID)
		return reloaded, nil
	}
	return false, nil
}

func mapPluginHubError(err error) error {
	switch {
	case fault.HasCode(err, plugin.ErrNotFound):
		return fault.New(appchannel.ErrorCodeNotFound, err.Error())
	case fault.HasCode(err, plugin.ErrInvalidArgument), fault.HasCode(err, auth.ErrInvalid):
		return fault.New(appchannel.ErrorCodeInvalidArgument, err.Error())
	case fault.HasCode(err, plugin.ErrSurfacePending):
		return fault.New(appchannel.ErrorCodeConflict, err.Error())
	case fault.HasCode(err, auth.ErrUnavailable):
		return fault.New(appchannel.ErrorCodeRateLimited, err.Error())
	default:
		return fault.New(appchannel.ErrorCodeOperationFailed, err.Error())
	}
}

func (p *appPluginsHubProvider) personaBindingsByIntegration(cfg *appconfig.Config) (byPlugin, byMCP map[string][]string) {
	byPlugin = make(map[string][]string)
	byMCP = make(map[string][]string)
	type personaBindings struct {
		plugins []string
		tools   []string
	}
	effective := make(map[string]personaBindings)
	if p.agentRegistry != nil {
		defs := p.agentRegistry.Definitions()
		for i := range defs {
			d := &defs[i]
			effective[d.ID] = personaBindings{
				plugins: slices.Clone(d.Plugins),
				tools:   slices.Clone(d.Tools),
			}
		}
	}
	if cfg != nil && cfg.Agents != nil {
		for i := range cfg.Agents.Definitions {
			d := &cfg.Agents.Definitions[i]
			effective[d.ID] = personaBindings{
				plugins: slices.Clone(d.Plugins),
				tools:   slices.Clone(d.Tools),
			}
		}
	}
	seenPlugin := make(map[string]map[string]bool)
	seenMCP := make(map[string]map[string]bool)
	for personaID, binding := range effective {
		for _, pid := range binding.plugins {
			if seenPlugin[pid] == nil {
				seenPlugin[pid] = make(map[string]bool)
			}
			if !seenPlugin[pid][personaID] {
				seenPlugin[pid][personaID] = true
				byPlugin[pid] = append(byPlugin[pid], personaID)
			}
		}
		for _, t := range binding.tools {
			if !strings.HasPrefix(t, "mcp_") {
				continue
			}
			if seenMCP[t] == nil {
				seenMCP[t] = make(map[string]bool)
			}
			if !seenMCP[t][personaID] {
				seenMCP[t][personaID] = true
				byMCP[t] = append(byMCP[t], personaID)
			}
		}
	}
	for k := range byPlugin {
		slices.Sort(byPlugin[k])
	}
	for k := range byMCP {
		slices.Sort(byMCP[k])
	}
	return byPlugin, byMCP
}

func buildPluginSecretRequirements(ctx context.Context, svc *plugin.Service, secrets []plugin.ReviewSecret) []appchannel.PluginSecretRequirement {
	out := make([]appchannel.PluginSecretRequirement, 0, len(secrets))
	for i := range secrets {
		s := &secrets[i]
		vaultName := auth.VaultNameForSecretRef(s.Ref)
		label, placeholder, helpText, isSecret := describePluginSecret(s.Name, vaultName)
		configured := false
		if svc != nil {
			configured = svc.HasSecret(ctx, s.Ref)
		}
		out = append(out, appchannel.PluginSecretRequirement{
			Name:        s.Name,
			Label:       label,
			Ref:         s.Ref,
			VaultName:   vaultName,
			Configured:  configured,
			Secret:      isSecret,
			Placeholder: placeholder,
			HelpText:    helpText,
		})
	}
	return out
}

func describePluginSecret(name, vaultName string) (label, placeholder, helpText string, isSecret bool) {
	switch vaultName {
	case "aura_google_client_id":
		return "Google OAuth Client ID", "1234567890-xxxx.apps.googleusercontent.com", "From Google Cloud Console → APIs & Services → Credentials → OAuth 2.0 Client ID (Desktop or Web).", false
	case "aura_google_client_secret":
		return "Google OAuth Client Secret", "GOCSPX-...", "Paired secret for your Google OAuth Client ID. Stored encrypted in Aura's Vault and shared across all Google Workspace plugins.", true
	case "aura_github_token":
		return "GitHub Personal Access Token", "ghp_... or github_pat_...", "Create a fine-grained or classic Personal Access Token in GitHub Developer Settings.", true
	case "aura_caldav_username", "aura_carddav_username":
		return "Account Username or Email", "you@example.com", "Username for your CalDAV/CardDAV server (Nextcloud, Fastmail, iCloud, Radicale).", false
	case "aura_caldav_password", "aura_carddav_password":
		return "App-Specific Password", "xxxx-xxxx-xxxx-xxxx", "Generate an app-specific password from your calendar/contacts provider.", true
	default:
		clean := humanizePluginToolLabel(name)
		return clean, "", "Stored encrypted in Aura's Secret Vault.", !strings.Contains(strings.ToLower(name), "user")
	}
}

func humanizePluginToolLabel(name string) string {
	parts := strings.FieldsFunc(strings.TrimSpace(name), func(r rune) bool {
		return r == '_' || r == '-' || r == '.'
	})
	for i, part := range parts {
		lower := strings.ToLower(part)
		switch lower {
		case "pr":
			parts[i] = "PR"
		case "prs":
			parts[i] = "PRs"
		case "ci":
			parts[i] = "CI"
		case "id":
			parts[i] = "ID"
		case "url":
			parts[i] = "URL"
		default:
			if lower != "" {
				parts[i] = strings.ToUpper(lower[:1]) + lower[1:]
			}
		}
	}
	return strings.Join(parts, " ")
}

func latestRegistryVersion(versions []auraregistry.VersionEntry) string {
	for i := range versions {
		if !versions[i].Yanked && versions[i].Version != "" {
			return versions[i].Version
		}
	}
	return ""
}

func resolveHostExecutable(name string) string {
	found, err := exec.LookPath(name)
	if err != nil || strings.TrimSpace(found) == "" {
		return ""
	}
	abs, err := filepath.Abs(found)
	if err != nil || !filepath.IsAbs(abs) {
		return ""
	}
	return filepath.Clean(abs)
}

func buildBuiltInDiscoverCatalog(ctx context.Context, svc *plugin.Service, installedPlugins, installedMCP map[string]bool, googleConfigured bool) []appchannel.DiscoverPluginItem {
	npxCommand := resolveHostExecutable("npx")
	googleSecrets := []appchannel.PluginSecretRequirement{
		{
			Name:        "client_id",
			Label:       "Google OAuth Client ID",
			Ref:         "env://AURA_GOOGLE_CLIENT_ID",
			VaultName:   "aura_google_client_id",
			Configured:  googleConfigured,
			Secret:      false,
			Placeholder: "1234567890-xxxx.apps.googleusercontent.com",
			HelpText:    "Shared across Gmail, Drive, Calendar, Sheets, Contacts, and Tasks.",
		},
		{
			Name:        "client_secret",
			Label:       "Google OAuth Client Secret",
			Ref:         "env://AURA_GOOGLE_CLIENT_SECRET",
			VaultName:   "aura_google_client_secret",
			Configured:  googleConfigured,
			Secret:      true,
			Placeholder: "GOCSPX-...",
			HelpText:    "Stored encrypted in Aura's Secret Vault.",
		},
	}
	hasSecret := func(ref string) bool {
		if svc != nil {
			return svc.HasSecret(ctx, ref)
		}
		v, err := auth.NewSecretResolver().ResolveSecret(ctx, ref)
		return err == nil && strings.TrimSpace(v) != ""
	}
	return []appchannel.DiscoverPluginItem{
		{
			ID:              "gmail",
			Kind:            "connector",
			Category:        "google_workspace",
			CategoryLabel:   "Google Workspace",
			Name:            "Gmail",
			Description:     "Search, read, draft, and send emails with per-send owner approval.",
			IconKey:         "mail",
			AuthKind:        "oauth2",
			InstallSource:   "registry",
			RegistryRef:     "gmail",
			Installed:       installedPlugins["gmail"],
			RequiredSecrets: googleSecrets,
			Egress:          []string{"gmail.googleapis.com", "oauth2.googleapis.com"},
			ToolsPreview:    []string{"Search", "Read", "Draft", "Send"},
		},
		{
			ID:              "google-drive",
			Kind:            "connector",
			Category:        "google_workspace",
			CategoryLabel:   "Google Workspace",
			Name:            "Google Drive",
			Description:     "Search, read, export, and upload files in Google Drive.",
			IconKey:         "drive",
			AuthKind:        "oauth2",
			InstallSource:   "registry",
			RegistryRef:     "google-drive",
			Installed:       installedPlugins["google-drive"],
			RequiredSecrets: googleSecrets,
			Egress:          []string{"www.googleapis.com", "oauth2.googleapis.com"},
			ToolsPreview:    []string{"Search", "List", "Read", "Upload"},
		},
		{
			ID:              "google-calendar",
			Kind:            "connector",
			Category:        "google_workspace",
			CategoryLabel:   "Google Workspace",
			Name:            "Google Calendar",
			Description:     "Check availability, list events, and create or update calendar invites.",
			IconKey:         "calendar",
			AuthKind:        "oauth2",
			InstallSource:   "registry",
			RegistryRef:     "google-calendar",
			Installed:       installedPlugins["google-calendar"],
			RequiredSecrets: googleSecrets,
			Egress:          []string{"www.googleapis.com", "oauth2.googleapis.com"},
			ToolsPreview:    []string{"List Events", "Free/Busy", "Create Event", "Update Event"},
		},
		{
			ID:              "google-sheets",
			Kind:            "connector",
			Category:        "google_workspace",
			CategoryLabel:   "Google Workspace",
			Name:            "Google Sheets",
			Description:     "Read spreadsheet ranges and append or update rows with approval.",
			IconKey:         "sheet",
			AuthKind:        "oauth2",
			InstallSource:   "registry",
			RegistryRef:     "google-sheets",
			Installed:       installedPlugins["google-sheets"],
			RequiredSecrets: googleSecrets,
			Egress:          []string{"sheets.googleapis.com", "oauth2.googleapis.com"},
			ToolsPreview:    []string{"Get Metadata", "Read Range", "Append Rows", "Update Range"},
		},
		{
			ID:              "google-contacts",
			Kind:            "connector",
			Category:        "google_workspace",
			CategoryLabel:   "Google Workspace",
			Name:            "Google Contacts",
			Description:     "Search and manage people in your Google Contacts address book.",
			IconKey:         "contacts",
			AuthKind:        "oauth2",
			InstallSource:   "registry",
			RegistryRef:     "google-contacts",
			Installed:       installedPlugins["google-contacts"],
			RequiredSecrets: googleSecrets,
			Egress:          []string{"people.googleapis.com", "oauth2.googleapis.com"},
			ToolsPreview:    []string{"Search Contacts", "Get Contact", "Create Contact"},
		},
		{
			ID:              "google-tasks",
			Kind:            "connector",
			Category:        "google_workspace",
			CategoryLabel:   "Google Workspace",
			Name:            "Google Tasks",
			Description:     "List task lists and create, update, or complete Google Tasks.",
			IconKey:         "tasks",
			AuthKind:        "oauth2",
			InstallSource:   "registry",
			RegistryRef:     "google-tasks",
			Installed:       installedPlugins["google-tasks"],
			RequiredSecrets: googleSecrets,
			Egress:          []string{"tasks.googleapis.com", "oauth2.googleapis.com"},
			ToolsPreview:    []string{"List Lists", "List Tasks", "Create Task", "Complete Task"},
		},
		{
			ID:            "github",
			Kind:          "connector",
			Category:      "developer_tools",
			CategoryLabel: "Developer Tools",
			Name:          "GitHub",
			Description:   "Inspect pull requests, diffs, issues, and CI status, or comment and merge with approval.",
			IconKey:       "github",
			AuthKind:      "static_secret",
			InstallSource: "registry",
			RegistryRef:   "github",
			Installed:     installedPlugins["github"],
			RequiredSecrets: []appchannel.PluginSecretRequirement{
				{
					Name:        "token",
					Label:       "GitHub Personal Access Token",
					Ref:         "env://AURA_GITHUB_TOKEN",
					VaultName:   "aura_github_token",
					Configured:  hasSecret("env://AURA_GITHUB_TOKEN"),
					Secret:      true,
					Placeholder: "ghp_... or github_pat_...",
				},
			},
			Egress:       []string{"api.github.com"},
			ToolsPreview: []string{"List PRs", "Get PR Diff", "Get CI Status", "Create PR", "Merge"},
		},
		{
			ID:            "caldav",
			Kind:          "connector",
			Category:      "personal_standards",
			CategoryLabel: "Personal & Open Standards",
			Name:          "CalDAV",
			Description:   "Connect Nextcloud, Fastmail, iCloud, or Radicale calendars and tasks.",
			IconKey:       "calendar",
			AuthKind:      "basic",
			InstallSource: "registry",
			RegistryRef:   "caldav",
			Installed:     installedPlugins["caldav"],
			RequiredSecrets: []appchannel.PluginSecretRequirement{
				{Name: "username", Label: "CalDAV Username", Ref: "env://AURA_CALDAV_USERNAME", VaultName: "aura_caldav_username", Configured: hasSecret("env://AURA_CALDAV_USERNAME"), Secret: false},
				{Name: "password", Label: "App-Specific Password", Ref: "env://AURA_CALDAV_PASSWORD", VaultName: "aura_caldav_password", Configured: hasSecret("env://AURA_CALDAV_PASSWORD"), Secret: true},
			},
			Egress:       []string{},
			ToolsPreview: []string{"List Calendars", "List Events", "Create Event", "Create Task"},
		},
		{
			ID:            "carddav",
			Kind:          "connector",
			Category:      "personal_standards",
			CategoryLabel: "Personal & Open Standards",
			Name:          "CardDAV",
			Description:   "Connect self-hosted or standards-compliant CardDAV address books.",
			IconKey:       "contacts",
			AuthKind:      "basic",
			InstallSource: "registry",
			RegistryRef:   "carddav",
			Installed:     installedPlugins["carddav"],
			RequiredSecrets: []appchannel.PluginSecretRequirement{
				{Name: "username", Label: "CardDAV Username", Ref: "env://AURA_CARDDAV_USERNAME", VaultName: "aura_carddav_username", Configured: hasSecret("env://AURA_CARDDAV_USERNAME"), Secret: false},
				{Name: "password", Label: "App-Specific Password", Ref: "env://AURA_CARDDAV_PASSWORD", VaultName: "aura_carddav_password", Configured: hasSecret("env://AURA_CARDDAV_PASSWORD"), Secret: true},
			},
			Egress:       []string{},
			ToolsPreview: []string{"List Address Books", "Search Contacts", "Create Contact"},
		},
		{
			ID:            "context7",
			Kind:          "mcp_preset",
			Category:      "curated_mcp",
			CategoryLabel: "Curated MCP Presets",
			Name:          "Context7",
			Description:   "Pull up-to-date library documentation and version-specific code examples.",
			IconKey:       "book",
			AuthKind:      "none",
			InstallSource: "mcp_preset",
			Installed:     installedMCP["context7"],
			MCPPreset: &appchannel.MCPPresetTemplate{
				Name:                 "context7",
				Transport:            "stdio",
				Command:              npxCommand,
				Args:                 []string{"-y", "@upstash/context7-mcp"},
				RequiresLocalRuntime: true,
			},
			RequiredSecrets: []appchannel.PluginSecretRequirement{},
			Egress:          []string{},
			ToolsPreview:    []string{"Resolve Library ID", "Get Library Docs"},
		},
		{
			ID:            "playwright",
			Kind:          "mcp_preset",
			Category:      "curated_mcp",
			CategoryLabel: "Curated MCP Presets",
			Name:          "Playwright",
			Description:   "Automate real browser tabs, inspect accessibility trees, and test web flows.",
			IconKey:       "globe",
			AuthKind:      "none",
			InstallSource: "mcp_preset",
			Installed:     installedMCP["playwright"],
			MCPPreset: &appchannel.MCPPresetTemplate{
				Name:                 "playwright",
				Transport:            "stdio",
				Command:              npxCommand,
				Args:                 []string{"-y", "@playwright/mcp@latest"},
				RequiresLocalRuntime: true,
			},
			RequiredSecrets: []appchannel.PluginSecretRequirement{},
			Egress:          []string{},
			ToolsPreview:    []string{"Navigate", "Click", "Fill Form", "Snapshot"},
		},
		{
			ID:            "notion",
			Kind:          "mcp_preset",
			Category:      "curated_mcp",
			CategoryLabel: "Curated MCP Presets",
			Name:          "Notion",
			Description:   "Search, read, and update Notion pages, databases, and specs via MCP.",
			IconKey:       "doc",
			AuthKind:      "static_secret",
			InstallSource: "mcp_preset",
			Installed:     installedMCP["notion"],
			MCPPreset: &appchannel.MCPPresetTemplate{
				Name:      "notion",
				Transport: "streamable_http",
				URL:       "https://mcp.notion.com/mcp",
				EnvPlaceholders: []appchannel.MCPPresetEnvPlaceholder{
					{Key: "NOTION_TOKEN", Label: "Notion Integration Token", VaultName: "aura_mcp_notion_token", Placeholder: "ntn_...", Required: true},
				},
			},
			RequiredSecrets: []appchannel.PluginSecretRequirement{},
			Egress:          []string{"mcp.notion.com"},
			ToolsPreview:    []string{"Search Pages", "Read Page", "Query Database"},
		},
		{
			ID:            "supabase",
			Kind:          "mcp_preset",
			Category:      "curated_mcp",
			CategoryLabel: "Curated MCP Presets",
			Name:          "Supabase",
			Description:   "Inspect tables, run SQL queries, and manage Supabase projects via MCP.",
			IconKey:       "database",
			AuthKind:      "static_secret",
			InstallSource: "mcp_preset",
			Installed:     installedMCP["supabase"],
			MCPPreset: &appchannel.MCPPresetTemplate{
				Name:                 "supabase",
				Transport:            "stdio",
				Command:              npxCommand,
				Args:                 []string{"-y", "@supabase/mcp-server-supabase@latest"},
				RequiresLocalRuntime: true,
				EnvPlaceholders: []appchannel.MCPPresetEnvPlaceholder{
					{Key: "SUPABASE_ACCESS_TOKEN", Label: "Supabase Access Token", VaultName: "aura_mcp_supabase_token", Placeholder: "sbp_...", Required: true},
				},
			},
			RequiredSecrets: []appchannel.PluginSecretRequirement{},
			Egress:          []string{},
			ToolsPreview:    []string{"List Tables", "Execute SQL", "List Projects"},
		},
		{
			ID:            "linear",
			Kind:          "mcp_preset",
			Category:      "curated_mcp",
			CategoryLabel: "Curated MCP Presets",
			Name:          "Linear",
			Description:   "Track issues, triage cycles, and update Linear project status via MCP.",
			IconKey:       "layers",
			AuthKind:      "static_secret",
			InstallSource: "mcp_preset",
			Installed:     installedMCP["linear"],
			MCPPreset: &appchannel.MCPPresetTemplate{
				Name:      "linear",
				Transport: "streamable_http",
				URL:       "https://mcp.linear.app/mcp",
				EnvPlaceholders: []appchannel.MCPPresetEnvPlaceholder{
					{Key: "LINEAR_API_KEY", Label: "Linear API Key", VaultName: "aura_mcp_linear_api_key", Placeholder: "lin_api_...", Required: true},
				},
			},
			RequiredSecrets: []appchannel.PluginSecretRequirement{},
			Egress:          []string{"mcp.linear.app"},
			ToolsPreview:    []string{"List Issues", "Create Issue", "Update Status"},
		},
		{
			ID:            "figma",
			Kind:          "mcp_preset",
			Category:      "curated_mcp",
			CategoryLabel: "Curated MCP Presets",
			Name:          "Figma",
			Description:   "Read Figma frames, design tokens, and component specs directly in chat.",
			IconKey:       "palette",
			AuthKind:      "static_secret",
			InstallSource: "mcp_preset",
			Installed:     installedMCP["figma"],
			MCPPreset: &appchannel.MCPPresetTemplate{
				Name:      "figma",
				Transport: "streamable_http",
				URL:       "https://mcp.figma.com/mcp",
				EnvPlaceholders: []appchannel.MCPPresetEnvPlaceholder{
					{Key: "FIGMA_ACCESS_TOKEN", Label: "Figma Personal Access Token", VaultName: "aura_mcp_figma_token", Placeholder: "figd_...", Required: true},
				},
			},
			RequiredSecrets: []appchannel.PluginSecretRequirement{},
			Egress:          []string{"mcp.figma.com"},
			ToolsPreview:    []string{"Get Design Context", "Get Variables", "Get Screenshot"},
		},
		{
			ID:            "brave-search",
			Kind:          "mcp_preset",
			Category:      "curated_mcp",
			CategoryLabel: "Curated MCP Presets",
			Name:          "Brave Search",
			Description:   "Web and local search powered by the Brave Search API via MCP.",
			IconKey:       "search",
			AuthKind:      "static_secret",
			InstallSource: "mcp_preset",
			Installed:     installedMCP["brave-search"],
			MCPPreset: &appchannel.MCPPresetTemplate{
				Name:                 "brave-search",
				Transport:            "stdio",
				Command:              npxCommand,
				Args:                 []string{"-y", "@modelcontextprotocol/server-brave-search"},
				RequiresLocalRuntime: true,
				EnvPlaceholders: []appchannel.MCPPresetEnvPlaceholder{
					{Key: "BRAVE_API_KEY", Label: "Brave Search API Key", VaultName: "aura_mcp_brave_api_key", Placeholder: "BSA...", Required: true},
				},
			},
			RequiredSecrets: []appchannel.PluginSecretRequirement{},
			Egress:          []string{},
			ToolsPreview:    []string{"Web Search", "Local Search"},
		},
		{
			ID:            "postgres",
			Kind:          "mcp_preset",
			Category:      "curated_mcp",
			CategoryLabel: "Curated MCP Presets",
			Name:          "PostgreSQL",
			Description:   "Read-only schema inspection and SQL queries against a PostgreSQL database.",
			IconKey:       "database",
			AuthKind:      "static_secret",
			InstallSource: "mcp_preset",
			Installed:     installedMCP["postgres"],
			MCPPreset: &appchannel.MCPPresetTemplate{
				Name:                 "postgres",
				Transport:            "stdio",
				Command:              npxCommand,
				Args:                 []string{"-y", "@modelcontextprotocol/server-postgres", "postgresql://user:pass@localhost:5432/mydb"},
				RequiresLocalRuntime: true,
			},
			RequiredSecrets: []appchannel.PluginSecretRequirement{},
			Egress:          []string{},
			ToolsPreview:    []string{"Query", "Inspect Schema"},
		},
	}
}

type appSystemUpdateAdapter struct {
	jobMgr *selfupdate.JobManager
	store  *configcontrol.Store
}

func (a *appSystemUpdateAdapter) HostingStatus(ctx context.Context) selfupdate.HostingStatus {
	return a.jobMgr.HostingStatus(ctx)
}

func (a *appSystemUpdateAdapter) Check(ctx context.Context, req *selfupdate.CheckRequest) (selfupdate.CheckResult, error) {
	return a.jobMgr.Check(ctx, req)
}

func (a *appSystemUpdateAdapter) AvailableBackups(ctx context.Context) []selfupdate.BackupInfo {
	return a.jobMgr.AvailableBackups(ctx)
}

func (a *appSystemUpdateAdapter) IssueChallenge(ctx context.Context, dev *appdevice.Device, action, targetVersion, targetSHA256 string) (*configcontrol.SystemUpdateChallenge, error) {
	return a.store.IssueSystemUpdateChallenge(ctx, dev.ID, dev.OwnerID, action, targetVersion, targetSHA256)
}

func (a *appSystemUpdateAdapter) VerifyAndConsumeChallenge(ctx context.Context, dev *appdevice.Device, action, targetVersion, targetSHA256 string, proof *configcontrol.UnlockProof) error {
	return a.store.VerifyAndConsumeSystemUpdateChallenge(ctx, dev, action, targetVersion, targetSHA256, proof)
}

func (a *appSystemUpdateAdapter) StartApply(ctx context.Context, req *selfupdate.ApplyJobRequest) (selfupdate.JobState, error) {
	return a.jobMgr.StartApply(ctx, req)
}

func (a *appSystemUpdateAdapter) StartRollback(ctx context.Context, req *selfupdate.RollbackJobRequest) (selfupdate.JobState, error) {
	return a.jobMgr.StartRollback(ctx, req)
}

func (a *appSystemUpdateAdapter) ReadStatus(_ context.Context) (selfupdate.JobState, error) {
	return a.jobMgr.ReadStatus()
}

func (a *appSystemUpdateAdapter) Close(ctx context.Context) error {
	return a.jobMgr.Close(ctx)
}

func resolveLoopbackProbeURL(listenAddr string) string {
	raw := strings.TrimSpace(listenAddr)
	if raw == "" {
		return selfupdate.DefaultProbeURL
	}
	host, port, err := net.SplitHostPort(raw)
	if err != nil || strings.TrimSpace(port) == "" {
		return selfupdate.DefaultProbeURL
	}
	switch strings.ToLower(strings.TrimSpace(host)) {
	case "", "0.0.0.0", "localhost":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/readyz"
}

func buildAppSystemUpdateService(
	cfg *appconfig.Config,
	db *sql.DB,
	configPath string,
	buildProfile string,
	hub *turn.SessionHub,
	store *configcontrol.Store,
	logger *slog.Logger,
) *appSystemUpdateAdapter {
	if cfg == nil || db == nil || store == nil {
		return nil
	}
	storagePath, err := storage.ResolveDataRoot(&cfg.Storage)
	if err != nil || strings.TrimSpace(storagePath) == "" {
		return nil
	}
	updater, err := selfupdate.New(&selfupdate.Deps{
		APIBaseURL: strings.TrimSpace(os.Getenv("AURA_API_BASE_URL")),
		BinaryPath: strings.TrimSpace(os.Getenv("AURA_UPDATE_BINARY")),
		Current: selfupdate.BuildMeta{
			Version:  version,
			Commit:   commit,
			Built:    date,
			Platform: goruntime.GOOS + "/" + goruntime.GOARCH,
			Profile:  cmp.Or(strings.TrimSpace(buildProfile), "core"),
		},
	})
	if err != nil {
		if logger != nil {
			logger.WarnContext(context.Background(), "self-update client initialization skipped", "component", "selfupdate", "error", err.Error())
		}
		return nil
	}
	jobMgr, err := selfupdate.NewJobManager(&selfupdate.JobManagerDeps{
		Updater:     updater,
		DB:          db,
		StoragePath: storagePath,
		ConfigPath:  configPath,
		ProbeURL:    resolveLoopbackProbeURL(cfg.Health.Listen),
		Logger:      logger,
		OnProgress: func(_ context.Context, evt selfupdate.JobProgressEvent) {
			appchannel.PublishSystemUpdateProgress(hub, principal.OwnerID, &evt)
		},
		OnComplete: func(_ context.Context, state selfupdate.JobState) {
			appchannel.PublishSystemUpdateCompleted(hub, principal.OwnerID, version, &state)
		},
	})
	if err != nil {
		if logger != nil {
			logger.WarnContext(context.Background(), "self-update job manager initialization skipped", "component", "selfupdate", "error", err.Error())
		}
		return nil
	}
	return &appSystemUpdateAdapter{
		jobMgr: jobMgr,
		store:  store,
	}
}

type selfUpdateBootReconciler struct {
	storagePath string
	probe       *health.ProbeServer
	hub         *turn.SessionHub
	notifier    *ownerNotifier
	logger      *slog.Logger
	now         func() time.Time
}

func (r *selfUpdateBootReconciler) Run(ctx context.Context) {
	if r == nil || r.probe == nil || strings.TrimSpace(r.storagePath) == "" {
		return
	}
	if _, err := r.probe.BoundAddr(ctx); err != nil {
		return
	}
	_, _, err := selfupdate.ReconcileBootState(ctx, selfupdate.ReconcileOptions{
		StoragePath: r.storagePath,
		Logger:      r.logger,
		Now:         r.now,
		OnComplete: func(cbCtx context.Context, state selfupdate.JobState) error {
			appchannel.PublishSystemUpdateCompleted(r.hub, principal.OwnerID, version, &state)
			if r.notifier != nil && (state.State == selfupdate.JobPhaseRolledBack || state.State == selfupdate.JobPhaseFailed) {
				_ = r.notifier.NotifyFailedUpdate(cbCtx, state.JobID)
			}
			return nil
		},
	})
	if err != nil && !errors.Is(err, context.Canceled) && r.logger != nil {
		r.logger.WarnContext(ctx, "self-update boot reconciliation failed", "component", "selfupdate", "error", err.Error())
	}
}

func buildAppChannel(
	cfg *appconfig.Config,
	db *sql.DB,
	identity *appdevice.ServerIdentity,
	store *appdevice.Store,
	engine *runtimeengine.Engine,
	registry *auraagent.Registry,
	hub *turn.SessionHub,
	approvalCards durable.ApprovalCardStore,
	approvalResolver durable.ApprovalResolver,
	clarificationStore durable.ClarificationStore,
	clarificationResolver durable.ClarificationResolver,
	artifacts storage.ArtifactStore,
	visionSvc *vision.Service,
	speechIn *speech.Intake,
	stt speech.SpeechToTextPort,
	canvasSvc *canvas.Service,
	imagesSvc platformimagegen.Service,
	talkMgr *talk.Manager,
	telephonySvc *telephony.Service,
	avatarSvc *avatar.Service,
	meetingsSvc *meetings.Service,
	reviewerMod *reviewer.Module,
	nodesSvc *nodes.Service,
	purchasesSvc *purchases.Service,
	desktopSvc *desktop.Service,
	activitySvc appchannel.ActivityService,
	teamSvc appchannel.TeamService,
	staffClarifications appchannel.StaffClarificationService,
	activityEmitter *appchannel.ActivityEmitter,
	configControl appchannel.ConfigControl,
	setupControl appchannel.SetupControl,
	onPairingOpened func(context.Context, *durable.ApprovalCard),
	commands *appCommandWiring,
	wsWiring *appWorkspaceWiring,
	logger *slog.Logger,
) (*appchannel.Server, []health.RegisteredCheck, error) {
	settings := &cfg.Channels.App
	if !settings.Enabled {
		return nil, nil, nil
	}
	var realtimeSpeech speech.RealtimeSpeechPort
	if talkMgr != nil {
		realtimeSpeech = talkMgr
	}
	var webAuthnSvc appchannel.WebAuthnService
	var draftKeyStore appchannel.DraftKeyStore
	var configStore *configcontrol.Store
	if provider, ok := configControl.(interface{ Store() *configcontrol.Store }); ok && provider.Store() != nil {
		configStore = provider.Store()
		webAuthnSvc = configStore
	}
	if provider, ok := configControl.(interface {
		SecretStore() *configcontrol.SecretStore
	}); ok && provider.SecretStore() != nil {
		draftKeyStore = provider.SecretStore()
	}
	appTurns := turnstore.NewTurnStore(db)
	if canvasSvc != nil {
		RegisterCanvasSessionDeleteHook(appTurns, canvasSvc.Store())
	}
	var wsCheckpoints appchannel.WorkspaceCheckpointReader
	var rawCheckpoints *workspace.CheckpointManager
	var wsProjects *workspace.ProjectStore
	var wsSecurity *security.Policy
	var staffMod *staff.Module
	var onInboxCleanup func(func(context.Context) error)
	var runtimeMeta appchannel.RuntimeMetaProvider
	var diagnosticsSvc appchannel.DiagnosticsService
	var vapidKey *appdevice.VAPIDKey
	var pushDispatcher *appdevice.PushDispatcher
	var onPhoneBackgrounded func(context.Context, string, string)
	var onPairingCancelled func(context.Context, *durable.ApprovalCard)
	var secretVault *secret.Vault
	var liveCfg *atomic.Pointer[appconfig.Config]
	var personaCatalog appchannel.PersonaCapabilitiesCatalogProvider
	var pluginsHub appchannel.PluginsHubProvider
	var configPath string
	var buildProfile string
	if wsWiring != nil {
		if wsWiring.checkpoints != nil {
			wsCheckpoints = wsWiring.checkpoints
			rawCheckpoints = wsWiring.checkpoints
		}
		wsProjects = wsWiring.projects
		wsSecurity = wsWiring.securityPolicy
		staffMod = wsWiring.staffMod
		onInboxCleanup = wsWiring.onInboxCleanup
		buildProfile = wsWiring.profile
		configPath = wsWiring.configPath
		runtimeMeta = &appRuntimeMetaProvider{
			profile:  wsWiring.profile,
			safeMode: wsWiring.safeMode,
			meshMod:  wsWiring.meshMod,
		}
		diagnosticsSvc = wsWiring.diagnostics
		vapidKey = wsWiring.vapidKey
		pushDispatcher = wsWiring.pushDispatcher
		onPhoneBackgrounded = wsWiring.onPhoneBackgrounded
		onPairingCancelled = wsWiring.onPairingCancelled
		secretVault = wsWiring.secretVault
		liveCfg = wsWiring.liveCfg
		personaCatalog = &appPersonaCapabilitiesCatalogProvider{
			cfg:                cfg,
			liveCfg:            liveCfg,
			activeCapabilities: slices.Clone(wsWiring.activeCapabilities),
			plugins:            wsWiring.plugins,
			mcpMod:             wsWiring.mcpMod,
			knowledgeSvc:       wsWiring.knowledgeSvc,
		}
		pluginsHub = &appPluginsHubProvider{
			cfg:            cfg,
			liveCfg:        liveCfg,
			plugins:        wsWiring.plugins,
			pluginMod:      wsWiring.pluginMod,
			registryClient: wsWiring.registryClient,
			skillsEngine:   wsWiring.skillsEngine,
			agentRegistry:  wsWiring.agentRegistry,
			mcpMod:         wsWiring.mcpMod,
		}
	}
	if secretVault == nil {
		secretVault = resolvedAllSecrets(cfg)
	}
	systemUpdateAdapter := buildAppSystemUpdateService(cfg, db, configPath, buildProfile, hub, configStore, logger)
	var systemUpdateSvc appchannel.SystemUpdateService
	if systemUpdateAdapter != nil {
		systemUpdateSvc = systemUpdateAdapter
		if wsWiring != nil && wsWiring.onSelfUpdateJobManager != nil {
			wsWiring.onSelfUpdateJobManager(systemUpdateAdapter.Close)
		}
	}
	var inboxSvc appchannel.InboxService
	var inboxEffects appchannel.InboxEffects
	var inboxCleanup func()
	if builtInbox, builtEffects, cleanupFn, inboxErr := buildAppInbox(&inboxWiringDeps{
		db:            db,
		hub:           hub,
		approvalCards: approvalCards,
		clarifyStore:  clarificationStore,
		checkpoints:   rawCheckpoints,
		projects:      wsProjects,
		staffMod:      staffMod,
	}); inboxErr != nil {
		return nil, nil, inboxErr
	} else {
		inboxSvc = builtInbox
		inboxEffects = builtEffects
		inboxCleanup = cleanupFn
	}
	srv, err := appchannel.New(&appchannel.Deps{
		Handler: appchannel.HandlerOptions{
			Config:              settings,
			DefaultDeliveryMode: cfg.Runtime.DeliveryMode,
			Identity:            identity,
			VAPIDKey:            vapidKey,
			BootID:              rand.Text(),
			Store:               store,
			PushDispatcher:      pushDispatcher,
			LivePushConfig: func() appchannel.PushConfig {
				if liveCfg != nil {
					if loaded := liveCfg.Load(); loaded != nil {
						return loaded.Channels.App.Push
					}
				}
				return settings.Push
			},
			OnPhoneBackgrounded:   onPhoneBackgrounded,
			Sessions:              &appSessionStoreAdapter{db: db, ss: turnstore.NewSessionService(db), ts: appTurns},
			Turns:                 &appTurnSubmitter{engine: engine, hub: hub, logger: logger},
			Personas:              &appPersonaLookup{registry: registry},
			PersonaCatalog:        personaCatalog,
			PluginsHub:            pluginsHub,
			Hub:                   hub,
			ApprovalCards:         approvalCards,
			ApprovalResolver:      approvalResolver,
			ClarificationStore:    clarificationStore,
			ClarificationResolver: clarificationResolver,
			Attachments: &appchannel.AttachmentDeps{
				Store:     store,
				Artifacts: artifacts,
				Vision:    visionSvc,
				SpeechIn:  speechIn,
				STT:       stt,
				MaxBytes:  settings.MaxUploadBytes,
			},
			RealtimeSpeech:     realtimeSpeech,
			Talk:               newAppTalkServiceAdapter(talkMgr),
			Telephony:          newAppTelephonyServiceAdapter(telephonySvc),
			Avatar:             newAppAvatarServiceAdapter(avatarSvc),
			Meetings:           newAppMeetingsServiceAdapter(meetingsSvc),
			OnPairingOpened:    onPairingOpened,
			OnPairingCancelled: onPairingCancelled,
			Canvas:             newAppCanvasServiceAdapter(canvasSvc),
			CanvasHandler:      newAppCanvasFrameHandler(canvasSvc),
			Images:             imagesSvc,
			Reviewer:           newAppReviewerControlAdapter(reviewerMod),
			Nodes:              newAppNodeServiceAdapter(nodesSvc),
			NodeHandler:        newAppNodeFrameHandler(nodesSvc),
			NodeLifecycle:      newAppNodeLifecycleAdapter(nodesSvc),
			Desktop: newAppDesktopServiceAdapter(desktopSvc, liveCfg, cfg, secretVault, func() *mesh.Module {
				if wsWiring != nil {
					return wsWiring.meshMod
				}
				return nil
			}()),
			Commands:             commands.dispatcher,
			CommandEffects:       commands.effects,
			Skills:               commands.skills,
			Operations:           commands.operations,
			Activity:             activitySvc,
			Team:                 teamSvc,
			StaffClarifications:  staffClarifications,
			Inbox:                inboxSvc,
			InboxEffects:         inboxEffects,
			ActivityEmitter:      activityEmitter,
			ConfigControl:        configControl,
			Diagnostics:          diagnosticsSvc,
			WebAuthn:             webAuthnSvc,
			SetupControl:         setupControl,
			Purchases:            newAppPurchasesServiceAdapter(purchasesSvc),
			RuntimeMeta:          runtimeMeta,
			SystemUpdate:         systemUpdateSvc,
			Projects:             wsProjects,
			SecurityPolicy:       wsSecurity,
			RemoteWorkspace:      newAppRemoteWorkspaceReader(nodesSvc, secretVault),
			WorkspaceCheckpoints: wsCheckpoints,
			SecretRedactor:       secretVault,
			DraftKeys:            draftKeyStore,
			Logger:               logger,
		},
		ShutdownGrace: time.Duration(cfg.Runtime.ShutdownTimeout) / httpChatDrainDivisor,
		Logger:        logger,
	})
	if err != nil {
		return nil, nil, err
	}
	if onInboxCleanup != nil && (inboxCleanup != nil || srv.Handler() != nil) {
		handler := srv.Handler()
		onInboxCleanup(func(context.Context) error {
			if handler != nil {
				handler.Close()
			}
			if inboxCleanup != nil {
				inboxCleanup()
			}
			return nil
		})
	}
	checks := srv.HealthChecks()
	for i := range checks {
		if checks[i].Timeout == 0 {
			checks[i].Timeout = time.Duration(cfg.Health.CheckTimeout)
		}
	}
	return srv, checks, nil
}

type attachmentsModuleWiring struct {
	db            *sql.DB
	artifacts     storage.ArtifactStore
	artifactRoot  string
	hub           *turn.SessionHub
	workspaceRoot string
	now           func() time.Time
	logger        *slog.Logger
}

func buildAttachmentsModule(w *attachmentsModuleWiring) (*attachments.Module, error) {
	if w == nil || w.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "attachments module wiring requires a database")
	}
	artifacts := w.artifacts
	if artifacts == nil && strings.TrimSpace(w.artifactRoot) != "" {
		artifacts = storage.NewArtifactStore(w.db, w.artifactRoot, storage.DefaultArtifactQuotaBytes)
	}
	var broadcaster attachments.Broadcaster
	if w.hub != nil {
		broadcaster = w.hub
	}
	return attachments.New(&attachments.ModuleDeps{
		DB:            w.db,
		Artifacts:     artifacts,
		Broadcaster:   broadcaster,
		WorkspaceRoot: w.workspaceRoot,
		Now:           w.now,
		Logger:        w.logger,
	})
}

type talkModuleWiring struct {
	db                       *sql.DB
	talkCfg                  talk.Config
	speechCfg                speech.Config
	modelsCfg                model.Config
	desktopGroundingPreset   string
	desktopAllowLANLocalHTTP bool
	pairedPeerIPs            []netip.Addr
	stt                      speech.SpeechToTextPort
	tts                      speech.TextToSpeechPort
	model                    aurallm.LLM
	modelDefID               string
	broker                   *toolbroker.Broker
	usageLedger              *usage.Ledger
	hub                      *turn.SessionHub
	engine                   *runtimeengine.Engine
	registry                 *auraagent.Registry
	onBargeIn                func(talkID, sessionID string)
	now                      func() time.Time
	logger                   *slog.Logger
}

func buildTalkModule(w *talkModuleWiring) (*talk.Module, error) {
	if w == nil || w.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "talk module wiring requires a database")
	}
	var hubSub talk.HubSubscriber
	if w.hub != nil {
		hubSub = &appTalkHubSubscriber{hub: w.hub}
	}
	var turnSubmitter talk.TurnSubmitter
	if w.engine != nil {
		turnSubmitter = &appTalkTurnSubmitter{
			sessions:  turnstore.NewSessionService(w.db),
			turns:     turnstore.NewTurnStore(w.db),
			submitter: &appTurnSubmitter{engine: w.engine, hub: w.hub, logger: w.logger},
			personas:  &appPersonaLookup{registry: w.registry},
			clock:     w.now,
		}
	}
	rtPorts := map[string]multimodal.RealtimeMultimodalPort{}
	if w.model != nil {
		if cascadeAdapter, err := cascade.New(&cascade.Config{
			STT:            w.stt,
			TTS:            w.tts,
			Model:          w.model,
			MaxVisionBytes: int64(w.talkCfg.Realtime.VisionMaxFrameBytes),
			Logger:         w.logger,
		}); err == nil {
			rtPorts[multimodal.AdapterCascade] = cascadeAdapter
		}
	}
	registerOmniWS := func(profile, endpointURL, modelName string, keyRef secret.Ref) {
		if strings.TrimSpace(endpointURL) == "" {
			return
		}
		if _, exists := rtPorts[profile]; exists {
			return
		}
		if omniAdapter, err := omniws.New(&omniws.Config{
			Profile:                profile,
			EndpointURL:            endpointURL,
			Model:                  modelName,
			APIKeyRef:              keyRef,
			ConnectTimeout:         time.Duration(w.talkCfg.Realtime.OmniWS.ConnectTimeout),
			ReconnectMaxAttempts:   w.talkCfg.Realtime.OmniWS.ReconnectMaxAttempts,
			ReconnectBackoffBase:   time.Duration(w.talkCfg.Realtime.OmniWS.ReconnectBackoffBase),
			CircuitBreakerFailures: w.talkCfg.Realtime.OmniWS.CircuitBreakerFailures,
			CircuitBreakerCooldown: time.Duration(w.talkCfg.Realtime.OmniWS.CircuitBreakerCooldown),
			MaxVisionBytes:         int64(w.talkCfg.Realtime.VisionMaxFrameBytes),
			Now:                    w.now,
			Logger:                 w.logger,
		}); err == nil {
			rtPorts[profile] = omniAdapter
		}
	}
	localOnlyMode := strings.EqualFold(strings.TrimSpace(w.desktopGroundingPreset), desktop.GroundingPresetLocalOnly)
	if strings.TrimSpace(w.talkCfg.Realtime.OmniWS.EndpointURL) != "" {
		wsProfile := w.talkCfg.Realtime.Adapter
		if wsProfile == "" || wsProfile == multimodal.AdapterCascade {
			wsProfile = multimodal.AdapterGenericOmniWS
		}
		allowOmniWS := true
		if localOnlyMode {
			allowOmniWS = wsProfile == multimodal.AdapterGenericOmniWS &&
				validateLocalWSURL(w.talkCfg.Realtime.OmniWS.EndpointURL, w.desktopAllowLANLocalHTTP, w.pairedPeerIPs) == nil
		}
		if allowOmniWS {
			registerOmniWS(wsProfile, w.talkCfg.Realtime.OmniWS.EndpointURL, w.talkCfg.Realtime.OmniWS.Model, w.talkCfg.Realtime.OmniWS.APIKeyRef)
		}
	}
	if !localOnlyMode {
		for _, resolved := range resolveBYOKRealtimeEndpoints(&w.modelsCfg, w.talkCfg.Realtime.Adapter, w.talkCfg.Realtime.OmniWS.Model, w.talkCfg.Realtime.OmniWS.APIKeyRef) {
			registerOmniWS(resolved.profile, resolved.endpointURL, resolved.modelName, resolved.apiKeyRef)
		}
	}
	var toolExec talk.ToolExecutor
	if w.broker != nil {
		toolExec = &appTalkToolExecutor{broker: w.broker}
	}
	return talk.New(&talk.ModuleDeps{
		DB:                w.db,
		Config:            w.talkCfg,
		SpeechConfig:      w.speechCfg,
		STT:               w.stt,
		TTS:               w.tts,
		RealtimePorts:     rtPorts,
		ToolExecutor:      toolExec,
		UsageLedger:       w.usageLedger,
		ModelDefinitionID: resolveTalkModelDefinitionID(&w.modelsCfg, w.talkCfg.Realtime.OmniWS.Model, w.modelDefID),
		TaintRecorder: &appTalkTaintRecorder{
			sessions: turnstore.NewSessionService(w.db),
			events:   turnstore.NewEventStore(w.db),
			now:      w.now,
		},
		Turns:             turnSubmitter,
		Hub:               hubSub,
		ActivityPublisher: newAppTalkActivityPublisher(w.hub),
		OnBargeIn:         w.onBargeIn,
		Now:               w.now,
		Logger:            w.logger,
	})
}

func resolveTalkModelDefinitionID(modelsCfg *model.Config, omniModel, fallbackDefID string) string {
	trimmedOmni := strings.TrimSpace(omniModel)
	trimmedFallback := strings.TrimSpace(fallbackDefID)
	if modelsCfg != nil && trimmedOmni != "" {
		if _, ok := modelsCfg.Definitions[trimmedOmni]; ok {
			return trimmedOmni
		}
		for _, defID := range slices.Sorted(maps.Keys(modelsCfg.Definitions)) {
			if strings.EqualFold(strings.TrimSpace(modelsCfg.Definitions[defID].Model), trimmedOmni) {
				return defID
			}
		}
	}
	if trimmedFallback != "" {
		if modelsCfg == nil {
			return trimmedFallback
		}
		if _, ok := modelsCfg.Definitions[trimmedFallback]; ok {
			return trimmedFallback
		}
		for _, defID := range slices.Sorted(maps.Keys(modelsCfg.Definitions)) {
			if strings.EqualFold(strings.TrimSpace(modelsCfg.Definitions[defID].Model), trimmedFallback) {
				return defID
			}
		}
		return trimmedFallback
	}
	return trimmedOmni
}

type byokRealtimeTarget struct {
	profile     string
	endpointURL string
	modelName   string
	apiKeyRef   secret.Ref
}

func resolveBYOKRealtimeEndpoints(modelsCfg *model.Config, configuredAdapter, overrideModel string, overrideKey secret.Ref) []byokRealtimeTarget {
	if modelsCfg == nil {
		return nil
	}
	var out []byokRealtimeTarget
	added := map[string]bool{}
	prefAdapter := strings.ToLower(strings.TrimSpace(configuredAdapter))
	defNames := slices.Sorted(maps.Keys(modelsCfg.Definitions))
	for _, name := range defNames {
		def := modelsCfg.Definitions[name]
		if def.Capabilities.EffectiveEgressZone() == model.EgressZoneLocal {
			continue
		}
		resolved, err := modelsCfg.ResolveDefinition(&def)
		if err != nil {
			continue
		}
		proto := strings.ToLower(strings.TrimSpace(resolved.Protocol))
		var adapterName string
		switch proto {
		case model.ProtocolGeminiNative:
			if desktop.IsCanonicalGeminiVendor(resolved.ProviderName, resolved.BaseURL) && desktop.IsGeminiLiveCapable(def.Model) {
				adapterName = multimodal.AdapterGeminiLive
			}
		case model.ProtocolOpenAIResponses, model.ProtocolOpenAIChatCompat:
			if desktop.IsCanonicalOpenAIVendor(resolved.ProviderName, resolved.BaseURL) && desktop.IsOpenAIRealtimeCapable(def.Model) {
				adapterName = multimodal.AdapterOpenAIWS
			}
		}
		if adapterName == "" || added[adapterName] {
			continue
		}
		keyRef := resolved.APIKeyRef
		modelName := strings.TrimSpace(def.Model)
		if adapterName == prefAdapter {
			if !overrideKey.IsZero() {
				keyRef = overrideKey
			}
			if strings.TrimSpace(overrideModel) != "" {
				modelName = strings.TrimSpace(overrideModel)
			}
		}
		if keyRef.IsZero() {
			continue
		}
		ep := talk.CanonicalOmniWSEndpoint(adapterName)
		if ep == "" {
			continue
		}
		added[adapterName] = true
		out = append(out, byokRealtimeTarget{
			profile:     adapterName,
			endpointURL: ep,
			modelName:   modelName,
			apiKeyRef:   keyRef,
		})
	}
	return out
}

type telephonyModuleWiring struct {
	db               *sql.DB
	cfg              telephony.Config
	broadcastCfg     broadcast.Config
	tts              speech.TextToSpeechPort
	constitutionGate telephony.ConstitutionGate
	usageLedger      *usage.Ledger
	notifier         *ownerNotifier
	now              func() time.Time
	logger           *slog.Logger
}

func buildTelephonyModule(w *telephonyModuleWiring) (*telephony.Module, error) {
	var provider platformtelephony.TelephonyProviderPort
	if strings.EqualFold(strings.TrimSpace(w.cfg.Provider.Kind), "twilio") {
		tw, err := twilio.New(&twilio.Config{
			AccountSIDRef:           w.cfg.Provider.AccountIDRef,
			AuthTokenRef:            w.cfg.Provider.AuthTokenRef,
			WebhookSigningSecretRef: w.cfg.Provider.WebhookSigningSecretRef,
			WebhookPublicURL:        strings.TrimRight(strings.TrimSpace(w.cfg.PublicWebhookBaseURL), "/") + "/v1/telephony/webhook",
			Now:                     w.now,
		})
		if err != nil {
			return nil, fmt.Errorf("configure twilio telephony provider: %w", err)
		}
		provider = tw
	}
	var pushDisp telephony.PushDispatcher
	if w.notifier != nil {
		pushDisp = &appTelephonyPushAdapter{notifier: w.notifier}
	}
	var synth telephony.SpeechSynthesizer
	if w.tts != nil {
		synth = &appTelephonySynthesizerAdapter{tts: w.tts}
	}
	taintRec := &appTelephonyTaintAdapter{
		inner: &appTalkTaintRecorder{
			sessions: turnstore.NewSessionService(w.db),
			events:   turnstore.NewEventStore(w.db),
			now:      w.now,
		},
	}
	quiet := &appTelephonyQuietHoursAdapter{cfg: w.broadcastCfg}
	audit := &appTelephonyAuditAdapter{logger: w.logger}
	return telephony.New(&telephony.ModuleDeps{
		DB:               w.db,
		Config:           w.cfg,
		Provider:         provider,
		PushDispatcher:   pushDisp,
		QuietHours:       quiet,
		ConstitutionGate: w.constitutionGate,
		TaintRecorder:    taintRec,
		AuditLogger:      audit,
		Synthesizer:      synth,
		UsageLedger:      w.usageLedger,
		Now:              w.now,
		Logger:           w.logger,
	})
}

type appTelephonySynthesizerAdapter struct {
	tts speech.TextToSpeechPort
}

func (a *appTelephonySynthesizerAdapter) SynthesizePCM16K(ctx context.Context, text string) ([]byte, error) {
	if a == nil || a.tts == nil {
		return nil, errors.New("speech synthesizer unavailable")
	}
	stream, err := a.tts.Synthesize(ctx, text, &speech.SynthesizeOptions{Format: "pcm16"})
	if err != nil {
		return nil, err
	}
	if stream == nil || stream.Body == nil {
		return nil, errors.New("speech synthesizer returned empty stream")
	}
	defer func() { _ = stream.Body.Close() }()
	const maxDisclosureBytes = 4 << 20
	return io.ReadAll(io.LimitReader(stream.Body, maxDisclosureBytes))
}

type appTelephonyTaintAdapter struct {
	inner *appTalkTaintRecorder
}

func (a *appTelephonyTaintAdapter) RecordTaint(ctx context.Context, sessionID string, mark turn.TaintMark) error {
	return a.inner.RecordSessionTaint(ctx, sessionID, mark)
}

type appTelephonyQuietHoursAdapter struct {
	cfg broadcast.Config
}

func (a *appTelephonyQuietHoursAdapter) InQuietHours(now time.Time) bool {
	if !a.cfg.QuietHours.Enabled {
		return false
	}
	loc := time.UTC
	if tz := strings.TrimSpace(a.cfg.Timezone); tz != "" {
		if loaded, err := time.LoadLocation(tz); err == nil {
			loc = loaded
		}
	}
	local := now.In(loc)
	startMin, err1 := broadcast.ParseHourMinute(a.cfg.QuietHours.Start)
	endMin, err2 := broadcast.ParseHourMinute(a.cfg.QuietHours.End)
	if err1 != nil || err2 != nil {
		return false
	}
	curMin := local.Hour()*60 + local.Minute()
	if startMin == endMin {
		return false
	}
	if startMin < endMin {
		return curMin >= startMin && curMin < endMin
	}
	return curMin >= startMin || curMin < endMin
}

type appTelephonyAuditAdapter struct {
	logger *slog.Logger
}

func (a *appTelephonyAuditAdapter) RecordTelephonyAudit(ctx context.Context, ownerID, callID, action string, _ map[string]any) error {
	if a == nil {
		return errors.New("telephony audit adapter is not initialized")
	}
	if a.logger == nil {
		return nil
	}
	a.logger.InfoContext(ctx, "telephony audit event",
		"component", "telephony",
		"owner_id", ownerID,
		"call_id", callID,
		"action", action,
	)
	return nil
}

type appTelephonyPushAdapter struct {
	notifier *ownerNotifier
}

func (a *appTelephonyPushAdapter) SendIncomingCall(ctx context.Context, ownerID string, payload *telephony.IncomingCallPush) error {
	if a == nil {
		return errors.New("telephony push adapter is not initialized")
	}
	if a.notifier == nil || payload == nil {
		return nil
	}
	return a.notifier.NotifyIncomingCall(ctx, ownerID, payload)
}

type appTelephonyServiceAdapter struct {
	svc *telephony.Service
}

func newAppTelephonyServiceAdapter(svc *telephony.Service) appchannel.TelephonyService {
	if svc == nil {
		return nil
	}
	return &appTelephonyServiceAdapter{svc: svc}
}

func (a *appTelephonyServiceAdapter) HandleWebhook(ctx context.Context, r *http.Request, body []byte) error {
	_, err := a.svc.HandleProviderWebhook(ctx, r, body)
	return err
}

func (a *appTelephonyServiceAdapter) AcceptMediaStream(ctx context.Context, callID string, w http.ResponseWriter, r *http.Request) error {
	return a.svc.AcceptProviderMediaStream(ctx, callID, w, r)
}

func (a *appTelephonyServiceAdapter) AnswerOwnerCall(ctx context.Context, callID, callToken string, sink appchannel.TelephonySink) error {
	return a.svc.AnswerOwnerCall(ctx, callID, callToken, sink)
}

func (a *appTelephonyServiceAdapter) DeclineOwnerCall(ownerID, callID string) error {
	return a.svc.DeclineOwnerCall(ownerID, callID)
}

func (a *appTelephonyServiceAdapter) SetListenEnabled(ownerID, callID string, enabled bool, sink appchannel.TelephonySink) error {
	return a.svc.SetListenEnabled(ownerID, callID, enabled, sink)
}

func (a *appTelephonyServiceAdapter) Takeover(ctx context.Context, ownerID, callID string, sink appchannel.TelephonySink) error {
	_, err := a.svc.Takeover(ctx, ownerID, callID, sink)
	return err
}

func (a *appTelephonyServiceAdapter) Hangup(ctx context.Context, ownerID, callID string) error {
	_, err := a.svc.Hangup(ctx, ownerID, callID)
	return err
}

func (a *appTelephonyServiceAdapter) ForwardOwnerAudio(ctx context.Context, ownerID, callID string, pcm16 []byte, seq uint32, gap bool) error {
	return a.svc.ForwardOwnerAudio(ctx, ownerID, callID, pcm16, seq, gap)
}

type appTalkActivityPublisher struct {
	hub *turn.SessionHub
}

func newAppTalkActivityPublisher(hub *turn.SessionHub) talk.ActivityPublisher {
	if hub == nil {
		return nil
	}
	return &appTalkActivityPublisher{hub: hub}
}

func (p *appTalkActivityPublisher) PublishActivity(ownerID string, frame *turn.HubFrame) {
	if p == nil || p.hub == nil || frame == nil {
		return
	}
	p.hub.Publish(ownerID, frame)
}

type avatarModuleWiring struct {
	db       *sql.DB
	appStore *appdevice.Store
	hub      *turn.SessionHub
	now      func() time.Time
	logger   *slog.Logger
}

func buildAvatarModule(w *avatarModuleWiring) (*avatar.Module, error) {
	if w == nil || w.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "avatar module wiring requires a database")
	}
	var deviceKeys avatar.DeviceKeyLookup
	if w.appStore != nil {
		deviceKeys = &appAvatarDeviceKeyLookup{store: w.appStore}
	}
	var broadcaster avatar.ProfileBroadcaster
	if w.hub != nil {
		broadcaster = &appAvatarProfileBroadcaster{hub: w.hub}
	}
	return avatar.New(&avatar.ModuleDeps{
		DB:          w.db,
		DeviceKeys:  deviceKeys,
		Broadcaster: broadcaster,
		Now:         w.now,
		Logger:      w.logger,
	})
}

type appAvatarDeviceKeyLookup struct {
	store *appdevice.Store
}

func (l *appAvatarDeviceKeyLookup) GetOwnerDevice(ctx context.Context, ownerID, deviceID string) (avatar.OwnerDeviceKey, error) {
	if l == nil || l.store == nil {
		return avatar.OwnerDeviceKey{}, fault.New(avatar.ErrorCodeUnavailable, "device store is unavailable")
	}
	dev, found, err := l.store.GetDevice(ctx, deviceID)
	if err != nil {
		return avatar.OwnerDeviceKey{}, err
	}
	if !found || dev == nil {
		return avatar.OwnerDeviceKey{}, fault.New(avatar.ErrorCodeNotFound, "paired owner device not found")
	}
	return avatar.OwnerDeviceKey{
		DeviceID:     dev.ID,
		OwnerID:      dev.OwnerID,
		PublicKeyAlg: dev.PublicKeyAlg,
		PublicKeyB64: dev.PublicKeyB64,
		Revoked:      !dev.RevokedAt.IsZero(),
	}, nil
}

type appAvatarProfileBroadcaster struct {
	hub *turn.SessionHub
}

func (b *appAvatarProfileBroadcaster) PublishProfileUpdated(ownerID string, prof *avatar.Profile) {
	if b == nil || b.hub == nil || prof == nil {
		return
	}
	raw, err := json.Marshal(map[string]any{"profile": prof})
	if err != nil {
		return
	}
	b.hub.Publish(ownerID, &turn.HubFrame{
		Stream:  turn.HubStreamActivity,
		Type:    avatar.FrameTypeProfileUpdated,
		Payload: raw,
	})
}

type appAvatarServiceAdapter struct {
	svc *avatar.Service
}

func newAppAvatarServiceAdapter(svc *avatar.Service) appchannel.AvatarService {
	if svc == nil {
		return nil
	}
	return &appAvatarServiceAdapter{svc: svc}
}

func (a *appAvatarServiceAdapter) ListPresets() ([]json.RawMessage, error) {
	presets := a.svc.ListPresets()
	out := make([]json.RawMessage, 0, len(presets))
	for i := range presets {
		raw, err := json.Marshal(presets[i])
		if err != nil {
			return nil, err
		}
		out = append(out, raw)
	}
	return out, nil
}

func (a *appAvatarServiceAdapter) ListProfiles(ctx context.Context, ownerID string) ([]json.RawMessage, error) {
	profiles, err := a.svc.ListProfiles(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	out := make([]json.RawMessage, 0, len(profiles))
	for i := range profiles {
		raw, err := json.Marshal(profiles[i])
		if err != nil {
			return nil, err
		}
		out = append(out, raw)
	}
	return out, nil
}

func (a *appAvatarServiceAdapter) SummariesByAgent(ctx context.Context, ownerID string) (map[string]appchannel.AvatarSummary, error) {
	profiles, err := a.svc.ListProfiles(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]appchannel.AvatarSummary, len(profiles))
	for i := range profiles {
		sum := profiles[i].Summary()
		out[profiles[i].AgentID] = appchannel.AvatarSummary{
			PresetID:     sum.PresetID,
			DisplayScope: sum.DisplayScope,
			AccentToken:  sum.AccentToken,
			Version:      sum.Version,
		}
	}
	return out, nil
}

func (a *appAvatarServiceAdapter) SetProfile(ctx context.Context, ownerID, agentID string, req *appchannel.AvatarSetInput) (json.RawMessage, error) {
	if req == nil {
		return nil, fault.New(avatar.ErrorCodeInvalidArgument, "avatar set payload is required")
	}
	prof, err := a.svc.SetProfile(ctx, ownerID, &avatar.SetProfileRequest{
		AgentID:       agentID,
		PresetID:      req.PresetID,
		DisplayScope:  req.DisplayScope,
		RenderQuality: req.RenderQuality,
		AccentToken:   req.AccentToken,
		LikenessClass: req.LikenessClass,
		ConsentID:     req.ConsentID,
		RigManifest:   req.RigManifest,
	})
	if err != nil {
		return nil, err
	}
	return json.Marshal(prof)
}

func (a *appAvatarServiceAdapter) StylizeImage(ctx context.Context, ownerID, agentID string, req *appchannel.AvatarStylizeInput) (json.RawMessage, error) {
	if req == nil {
		return nil, fault.New(avatar.ErrorCodeInvalidArgument, "stylize payload is required")
	}
	prof, err := a.svc.StylizeImage(ctx, ownerID, &avatar.StylizeImageRequest{
		AgentID:            agentID,
		ImageBytes:         req.ImageBytes,
		DeclaredMIME:       req.DeclaredMIME,
		LikenessClass:      req.LikenessClass,
		ContainsRealPerson: req.ContainsRealPerson,
		ConsentID:          req.ConsentID,
		AccentToken:        req.AccentToken,
		DisplayScope:       req.DisplayScope,
		RenderQuality:      req.RenderQuality,
	})
	if err != nil {
		return nil, err
	}
	return json.Marshal(prof)
}

func (a *appAvatarServiceAdapter) IssueConsentChallenge(ownerID, deviceID string) (json.RawMessage, error) {
	challenge, err := a.svc.IssueConsentChallenge(ownerID, deviceID)
	if err != nil {
		return nil, err
	}
	return json.Marshal(challenge)
}

func (a *appAvatarServiceAdapter) RecordConsent(ctx context.Context, ownerID string, req *appchannel.AvatarConsentInput) (json.RawMessage, error) {
	if req == nil {
		return nil, fault.New(avatar.ErrorCodeInvalidArgument, "consent payload is required")
	}
	rec, err := a.svc.RecordConsent(ctx, ownerID, &avatar.RecordConsentRequest{
		SubjectType:            req.SubjectType,
		SubjectLabel:           req.SubjectLabel,
		ConsentStatementSHA256: req.ConsentStatementSHA256,
		OwnerDeviceID:          req.OwnerDeviceID,
		OwnerSignatureAlg:      req.OwnerSignatureAlg,
		OwnerSignatureFormat:   req.OwnerSignatureFormat,
		OwnerSignatureB64:      req.OwnerSignatureB64,
		ChallengeNonce:         req.ChallengeNonce,
		SignedAt:               req.SignedAt,
		BiometricVerified:      req.BiometricVerified,
	})
	if err != nil {
		return nil, err
	}
	return json.Marshal(rec)
}

func (a *appAvatarServiceAdapter) RevokeConsent(ctx context.Context, ownerID, consentID string) (appchannel.AvatarRevokeResult, error) {
	rec, affected, err := a.svc.RevokeConsent(ctx, ownerID, consentID)
	if err != nil {
		return appchannel.AvatarRevokeResult{}, err
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return appchannel.AvatarRevokeResult{}, err
	}
	ids := make([]string, 0, len(affected))
	for i := range affected {
		ids = append(ids, affected[i].AgentID)
	}
	return appchannel.AvatarRevokeResult{
		Consent:       raw,
		ResetAgentIDs: ids,
	}, nil
}

type appTalkToolExecutor struct {
	broker *toolbroker.Broker
}

func (e *appTalkToolExecutor) ExecuteTool(ctx context.Context, req *talk.ToolCallRequest) (talk.ToolCallResult, error) {
	if e == nil || e.broker == nil || req == nil {
		return talk.ToolCallResult{}, fault.New(talk.ErrorCodeUnavailable, "tool broker is unavailable")
	}
	trust := policyapproval.TrustOwnerInput
	if req.InputTainted {
		trust = policyapproval.TrustUntrustedExternal
	}
	tbReq := &toolbroker.ToolRequest{
		RequestID:      req.CallID,
		TurnID:         req.CallID,
		SessionID:      req.SessionID,
		PrincipalID:    req.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginApp,
		AgentID:        cmp.Or(strings.TrimSpace(req.AgentID), "main"),
		ToolName:       req.ToolName,
		ToolVersion:    tools.Version,
		Arguments:      req.ArgumentsJSON,
		Trust:          trust,
		IdempotencyKey: req.CallID,
		Deadline:       time.Now().UTC().Add(30 * time.Second),
		Tainted:        req.InputTainted,
		TaintSource:    string(req.InputTaintSource),
	}
	if req.InputTainted {
		tbReq.TaintMark = turn.TaintMark{
			Source:    req.InputTaintSource,
			Detail:    req.InputTaintDetail,
			Principal: req.OwnerID,
		}
	}
	res, err := e.broker.Execute(ctx, tbReq)
	if res.Class == toolbroker.ResultApprovalRequired || fault.HasCode(err, toolbroker.ResultApprovalRequired) {
		return talk.ToolCallResult{
			ApprovalRequired: true,
			Summary:          cmp.Or(res.Diagnostic, "biometric approval required"),
		}, nil
	}
	if err != nil {
		return talk.ToolCallResult{Error: err.Error()}, err
	}
	return talk.ToolCallResult{
		OutputJSON: res.Output,
		Summary:    res.Diagnostic,
	}, nil
}

type appTalkTaintRecorder struct {
	sessions turnstore.SessionService
	events   turnstore.EventStore
	now      func() time.Time
}

func (r *appTalkTaintRecorder) RecordSessionTaint(ctx context.Context, sessionID string, mark turn.TaintMark) error {
	if r == nil || r.events == nil {
		return errors.New("talk taint recorder is not initialized")
	}
	if strings.TrimSpace(sessionID) == "" {
		return nil
	}
	nowFn := r.now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	now := nowFn().UTC()
	if r.sessions != nil {
		if _, gErr := r.sessions.Get(ctx, sessionID); gErr != nil {
			created := turn.Session{
				ID:        sessionID,
				OwnerID:   cmp.Or(strings.TrimSpace(mark.Principal), principal.OwnerID),
				AgentID:   "main",
				Origin:    string(turn.OriginApp),
				Metadata:  json.RawMessage(`{}`),
				CreatedAt: now,
				UpdatedAt: now,
			}
			_ = r.sessions.Create(ctx, &created)
		}
	}
	payload, err := turn.EncodeTaintMark(mark)
	if err != nil {
		return err
	}
	var idBuf [8]byte
	if _, err := rand.Read(idBuf[:]); err != nil {
		return err
	}
	_, err = r.events.AppendSequenced(ctx, sessionID, &turn.Event{
		ID:            "taint_" + hex.EncodeToString(idBuf[:]),
		SessionID:     sessionID,
		Kind:          turn.EventKindSessionTainted,
		Author:        "system",
		SchemaVersion: 1,
		Payload:       payload,
		CreatedAt:     now,
	})
	return err
}

type appTalkHubSubscriber struct {
	hub *turn.SessionHub
}

func (a *appTalkHubSubscriber) Subscribe(ctx context.Context, ownerID string) talk.HubEventSubscription {
	return a.hub.Subscribe(ctx, ownerID, "", 0)
}

func (a *appTalkHubSubscriber) Epoch() string {
	return a.hub.Epoch()
}

type appTalkTurnSubmitter struct {
	sessions  turnstore.SessionService
	turns     *turnstore.TurnStore
	submitter *appTurnSubmitter
	personas  *appPersonaLookup
	clock     func() time.Time
}

func (s *appTalkTurnSubmitter) Submit(ctx context.Context, req *talk.TurnRequest) (talk.TurnSubmission, error) {
	if s == nil || s.submitter == nil || s.sessions == nil || req == nil {
		return talk.TurnSubmission{}, fault.New(talk.ErrorCodeUnavailable, "talk turn submitter is unavailable")
	}
	nowFn := s.clock
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	agentID := cmp.Or(strings.TrimSpace(req.AgentID), "main")
	if s.personas != nil && !s.personas.HasAgent(agentID) {
		agentID = s.personas.DefaultAgentID()
	}
	projectID := strings.TrimSpace(req.ProjectID)
	sessionID := strings.TrimSpace(req.SessionID)
	var sess turn.Session
	if sessionID != "" {
		if turn.IsReservedSessionID(sessionID) {
			return talk.TurnSubmission{}, fault.New(talk.ErrorCodeForbidden, "cannot send messages to an internal session")
		}
		existing, err := s.sessions.Get(ctx, sessionID)
		if err == nil {
			if existing.OwnerID != req.OwnerID {
				return talk.TurnSubmission{}, fault.New(talk.ErrorCodeForbidden, "session does not belong to owner")
			}
			sess = existing
		} else {
			if !errors.Is(err, sql.ErrNoRows) && !fault.HasCode(err, turnstore.ErrorCodeSessionNotFound) {
				return talk.TurnSubmission{}, err
			}
			nativeAgentID, validNative := appchannel.IsValidNativeAppSessionID(sessionID)
			if !validNative && !strings.HasPrefix(sessionID, "app/") {
				return talk.TurnSubmission{}, fault.New(talk.ErrorCodeNotFound, "session not found")
			}
			if validNative {
				if s.personas != nil && !s.personas.HasAgent(nativeAgentID) {
					return talk.TurnSubmission{}, fault.New(talk.ErrorCodeInvalidArgument, "unknown agent id in app session")
				}
				agentID = nativeAgentID
			}
			now := nowFn().UTC()
			created := turn.Session{
				ID:        sessionID,
				OwnerID:   req.OwnerID,
				AgentID:   agentID,
				Origin:    string(turn.OriginApp),
				ProjectID: projectID,
				Metadata:  json.RawMessage(`{}`),
				CreatedAt: now,
				UpdatedAt: now,
			}
			if cErr := s.sessions.Create(ctx, &created); cErr != nil {
				existing, getErr := s.sessions.Get(ctx, sessionID)
				if getErr != nil {
					return talk.TurnSubmission{}, cErr
				}
				if existing.OwnerID != req.OwnerID {
					return talk.TurnSubmission{}, fault.New(talk.ErrorCodeForbidden, "session does not belong to owner")
				}
				sess = existing
			} else {
				sess = created
			}
		}
	} else {
		var randBuf [8]byte
		if _, err := rand.Read(randBuf[:]); err != nil {
			return talk.TurnSubmission{}, err
		}
		now := nowFn().UTC()
		created := turn.Session{
			ID:        "app/" + agentID + "/talk_" + hex.EncodeToString(randBuf[:]),
			OwnerID:   req.OwnerID,
			AgentID:   agentID,
			Origin:    string(turn.OriginApp),
			ProjectID: projectID,
			Metadata:  json.RawMessage(`{}`),
			CreatedAt: now,
			UpdatedAt: now,
		}
		if err := s.sessions.Create(ctx, &created); err != nil {
			return talk.TurnSubmission{}, err
		}
		sess = created
	}
	if s.turns != nil && turn.IsValidDeliveryMode(req.DeliveryMode) {
		_ = s.turns.SetSessionDeliveryMode(ctx, sess.ID, req.DeliveryMode)
	}
	var turnRand [12]byte
	if _, err := rand.Read(turnRand[:]); err != nil {
		return talk.TurnSubmission{}, err
	}
	reqTurnID := "talkturn_" + hex.EncodeToString(turnRand[:])
	effectiveProjectID := cmp.Or(projectID, strings.TrimSpace(sess.ProjectID))
	var effectiveTarget *turn.ExecutionTarget
	if effectiveProjectID != "" {
		effectiveTarget = &turn.ExecutionTarget{ProjectID: effectiveProjectID}
	}
	res, err := s.submitter.Submit(ctx, &turn.TurnRequest{
		TurnID:           reqTurnID,
		SessionID:        sess.ID,
		PrincipalID:      req.OwnerID,
		PrincipalClass:   principal.ClassOwner,
		Origin:           turn.OriginApp,
		Parts:            []runtimeingress.InputPart{{Text: req.Text}},
		AgentID:          cmp.Or(sess.AgentID, agentID),
		ExecutionTarget:  effectiveTarget,
		StreamPartial:    true,
		InputTainted:     req.InputTainted,
		InputTaintSource: req.InputTaintSource,
	})
	if err != nil {
		return talk.TurnSubmission{}, err
	}
	return talk.TurnSubmission{
		TurnID:    res.TurnID,
		SessionID: sess.ID,
		Steered:   res.Steered,
		SteerID:   res.SteerID,
	}, nil
}

func (s *appTalkTurnSubmitter) Cancel(ctx context.Context, sessionID string) (bool, error) {
	if s == nil || s.submitter == nil {
		return false, fault.New(talk.ErrorCodeUnavailable, "talk turn submitter is unavailable")
	}
	return s.submitter.Cancel(ctx, sessionID)
}

type appTalkServiceAdapter struct {
	mgr *talk.Manager
}

func newAppTalkServiceAdapter(mgr *talk.Manager) appchannel.TalkService {
	if mgr == nil {
		return nil
	}
	return &appTalkServiceAdapter{mgr: mgr}
}

func (a *appTalkServiceAdapter) OpenConnection(dev *appdevice.Device, sink appchannel.TalkSink) appchannel.TalkConnection {
	ownerID := principal.OwnerID
	deviceID := ""
	if dev != nil {
		ownerID = cmp.Or(strings.TrimSpace(dev.OwnerID), principal.OwnerID)
		deviceID = dev.ID
	}
	return a.mgr.OpenConnection(ownerID, deviceID, &appTalkSinkAdapter{sink: sink})
}

type appTalkSinkAdapter struct {
	sink appchannel.TalkSink
}

func (a *appTalkSinkAdapter) SendJSON(ctx context.Context, frame *turn.HubFrame) error {
	return a.sink.SendJSON(ctx, frame)
}

func (a *appTalkSinkAdapter) SendAudio(ctx context.Context, chunk talk.AudioChunk) error {
	return a.sink.SendAudio(ctx, appchannel.TalkAudioChunk{
		PCM16: chunk.PCM16,
		Seq:   chunk.Seq,
		Gap:   chunk.Gap,
	})
}

type canvasModuleWiring struct {
	db        *sql.DB
	cfg       *canvas.Config
	hub       *turn.SessionHub
	engine    *runtimeengine.Engine
	registry  *auraagent.Registry
	turnStore *turnstore.TurnStore
	mcpMgr    func() *mcp.Manager
	ops       func() *operation.Registry
	now       func() time.Time
	logger    *slog.Logger
}

func RegisterCanvasSessionDeleteHook(ts *turnstore.TurnStore, store *canvas.SQLiteStore) {
	if ts == nil || store == nil {
		return
	}
	ts.RegisterSessionDeleteHook(func(ctx context.Context, ownerID string, deletedSessionIDs []string) error {
		return store.DeleteBySessionIDsTx(ctx, ownerID, deletedSessionIDs)
	})
}

func buildCanvasModule(w *canvasModuleWiring) (*canvas.Module, error) {
	if w == nil || w.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "canvas module wiring requires a database")
	}
	var broadcaster canvas.Broadcaster
	if w.hub != nil {
		broadcaster = w.hub
	}
	var turnSubmitter canvas.TurnSubmitter
	if w.engine != nil {
		turnSubmitter = &appCanvasTurnSubmitter{
			sessions:  turnstore.NewSessionService(w.db),
			submitter: &appTurnSubmitter{engine: w.engine, hub: w.hub, logger: w.logger},
			personas:  &appPersonaLookup{registry: w.registry},
			clock:     w.now,
		}
	}
	var mcpProvider canvas.MCPAppProvider
	if w.mcpMgr != nil {
		mcpProvider = &appCanvasMCPProvider{mgr: w.mcpMgr}
	}
	var opInspector canvas.OperationInspector
	if w.ops != nil {
		opInspector = &appCanvasOperationInspector{ops: w.ops}
	}
	var eventRecorder canvas.InteractionEventRecorder
	if w.turnStore != nil {
		eventRecorder = &appCanvasEventRecorder{turns: w.turnStore, clock: w.now}
	}
	return canvas.New(&canvas.ModuleDeps{
		DB:          w.db,
		Config:      w.cfg,
		Broadcaster: broadcaster,
		Turns:       turnSubmitter,
		MCPApps:     mcpProvider,
		Operations:  opInspector,
		Events:      eventRecorder,
		Now:         w.now,
		Logger:      w.logger,
	})
}

type appCanvasMCPProvider struct {
	mgr func() *mcp.Manager
}

func (p *appCanvasMCPProvider) ReadUIResource(ctx context.Context, serverName, resourceURI string) (canvas.MCPAppResource, error) {
	if p == nil || p.mgr == nil {
		return canvas.MCPAppResource{}, fault.New(canvas.ErrorCodeUnavailable, "mcp manager is unavailable")
	}
	mgr := p.mgr()
	if mgr == nil {
		return canvas.MCPAppResource{}, fault.New(canvas.ErrorCodeUnavailable, "mcp manager is unavailable")
	}
	res, err := mgr.ReadUIResource(ctx, serverName, resourceURI)
	if err != nil {
		return canvas.MCPAppResource{}, err
	}
	return canvas.MCPAppResource{
		ServerName: res.ServerName,
		URI:        res.URI,
		MIMEType:   res.MIMEType,
		HTML:       res.HTML,
	}, nil
}

type appCanvasOperationInspector struct {
	ops func() *operation.Registry
}

func (i *appCanvasOperationInspector) InspectOperation(operationID string) canvas.OperationPolicy {
	if i == nil || i.ops == nil {
		return canvas.OperationPolicy{}
	}
	reg := i.ops()
	if reg == nil {
		return canvas.OperationPolicy{}
	}
	desc, ok := reg.Descriptor(operationID)
	if !ok {
		return canvas.OperationPolicy{}
	}
	return canvas.OperationPolicy{
		Exists:         true,
		ExposedOnChat:  desc.Projects(operation.SurfaceChat),
		RequiresUnlock: desc.RequiresOwnerUnlock() || desc.AppliesAfterPreview(),
	}
}

func (i *appCanvasOperationInspector) ExecuteChatOperation(ctx context.Context, ownerID, sessionID, agentID, operationID string, input json.RawMessage) (json.RawMessage, error) {
	if i == nil || i.ops == nil {
		return nil, fault.New(canvas.ErrorCodeUnavailable, "operation registry is unavailable")
	}
	reg := i.ops()
	if reg == nil {
		return nil, fault.New(canvas.ErrorCodeUnavailable, "operation registry is unavailable")
	}
	res, err := reg.Invoke(ctx, operationID, &operation.Call{
		Caller: operation.Caller{
			Surface:     operation.SurfaceChat,
			PrincipalID: ownerID,
			Class:       principal.ClassOwner,
			SessionID:   sessionID,
			AgentID:     cmp.Or(strings.TrimSpace(agentID), "main"),
			Channel:     appchannel.CommandChannel,
			Direct:      true,
		},
		Input: input,
	})
	if err != nil {
		return nil, err
	}
	return res.Data, nil
}

type appCanvasEventRecorder struct {
	turns *turnstore.TurnStore
	clock func() time.Time
}

func (r *appCanvasEventRecorder) RecordCanvasInteraction(ctx context.Context, ownerID, sessionID string, ev *canvas.InteractionEvent) error {
	if r == nil || r.turns == nil {
		return errors.New("canvas event recorder is not initialized")
	}
	if ev == nil || strings.TrimSpace(sessionID) == "" {
		return nil
	}
	payload, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	if r.clock != nil {
		now = r.clock().UTC()
	}
	return r.turns.AppendEvent(ctx, &turn.Event{
		ID:            "evt_" + ev.InteractionID,
		SessionID:     sessionID,
		Author:        cmp.Or(strings.TrimSpace(ownerID), "user"),
		Kind:          turn.EventKindCanvasInteraction,
		SchemaVersion: 1,
		Payload:       payload,
		CreatedAt:     now,
	})
}

type imageGenModuleWiring struct {
	cfg       *appconfig.Config
	db        *sql.DB
	hub       *turn.SessionHub
	artifacts storage.ArtifactStore
	ledger    *usage.Ledger
	identity  *appdevice.ServerIdentity
	circuits  *model.CircuitManager
	now       func() time.Time
	logger    *slog.Logger
}

type appImageSessionOwnership struct {
	sessions turnstore.SessionService
}

func (a appImageSessionOwnership) SessionOwner(ctx context.Context, sessionID string) (string, error) {
	sess, err := a.sessions.Get(ctx, sessionID)
	if err != nil {
		return "", err
	}
	return sess.OwnerID, nil
}

func buildImageGenModule(w *imageGenModuleWiring) (*imagegenmod.Module, bool, error) {
	if w == nil || w.db == nil || w.cfg == nil {
		return nil, false, nil
	}
	store, err := platformimagegen.NewSQLiteStore(w.db)
	if err != nil {
		return nil, false, err
	}
	artifacts := w.artifacts
	dataRoot, _ := storage.ResolveDataRoot(&w.cfg.Storage)
	if artifacts == nil && dataRoot != "" {
		artifacts = storage.NewArtifactStore(w.db, dataRoot, int64(w.cfg.Storage.ArtifactQuota))
	}
	if artifacts == nil {
		return nil, false, nil
	}
	identity := w.identity
	if identity == nil && dataRoot != "" {
		loaded, loadErr := appdevice.LoadOrCreateIdentity(dataRoot)
		if loadErr != nil {
			return nil, false, loadErr
		}
		identity = loaded
	}
	if identity == nil {
		return nil, false, nil
	}
	vCfg := vision.Default()
	if w.cfg.Vision != nil {
		vCfg = *w.cfg.Vision
	}
	limits := vision.LimitsFromConfig(&vCfg)
	limits.MaxEncodedBytes = w.cfg.ImageGeneration.MaxOutputBytes
	limits.MaxPixels = w.cfg.ImageGeneration.MaxOutputPixels
	limits.MaxDimension = w.cfg.ImageGeneration.MaxOutputDimension
	if limits.MaxTransformMemory < limits.MaxPixels*4 {
		limits.MaxTransformMemory = limits.MaxPixels * 4
	}
	visionSvc, vErr := vision.NewService(&limits)
	if vErr != nil {
		return nil, false, vErr
	}
	ledger := w.ledger
	if ledger == nil {
		prices := usage.NewPriceRegistry()
		for name := range w.cfg.Models.Definitions {
			def := w.cfg.Models.Definitions[name]
			if price, ok := model.PriceFromCapabilities(name, &def.Capabilities); ok {
				_ = prices.Put(price)
			}
		}
		l, lErr := usage.NewTurnLedger(
			&w.cfg.Usage,
			w.cfg.Access,
			w.db,
			prices,
			w.logger,
			usage.WithLocation(ownerLocation(w.cfg)),
			usage.WithImageGenPoolCaps(
				w.cfg.ImageGeneration.DailyBudgetMicros,
				w.cfg.ImageGeneration.MonthlyBudgetMicros,
				w.cfg.ImageGeneration.MaxMicrosPerImage,
				w.cfg.ImageGeneration.MaxImagesPerDay,
				w.cfg.ImageGeneration.MaxImagesPerRequest,
			),
		)
		if lErr != nil {
			return nil, false, lErr
		}
		ledger = l
	}
	var router *platformimagegen.Router
	if w.cfg.ImageGeneration.Enabled {
		cands, cErr := platformimagegen.BuildCandidatesFromConfig(&w.cfg.ImageGeneration, &w.cfg.Models, nil)
		if cErr != nil {
			return nil, false, cErr
		}
		r, rErr := platformimagegen.NewRouter(&platformimagegen.RouterOptions{
			Candidates: cands,
			Circuits:   w.circuits,
			Logger:     w.logger,
		})
		if rErr != nil {
			return nil, false, rErr
		}
		router = r
	}
	var broadcaster platformimagegen.Broadcaster
	if w.hub != nil {
		broadcaster = appchannel.NewHubImageBroadcaster(w.hub)
	}
	svc, err := platformimagegen.NewService(&platformimagegen.ServiceDeps{
		Config:      w.cfg.ImageGeneration,
		Router:      router,
		Store:       store,
		Artifacts:   artifacts,
		Vision:      visionSvc,
		Ledger:      ledger,
		Signer:      identity,
		Sessions:    appImageSessionOwnership{sessions: turnstore.NewSessionService(w.db)},
		Broadcaster: broadcaster,
		Now:         w.now,
		Logger:      w.logger,
	})
	if err != nil {
		return nil, false, err
	}
	mod, err := imagegenmod.New(&imagegenmod.ModuleDeps{Service: svc})
	if err != nil {
		return nil, false, err
	}
	return mod, true, nil
}

type appCanvasTurnSubmitter struct {
	sessions  turnstore.SessionService
	submitter *appTurnSubmitter
	personas  *appPersonaLookup
	clock     func() time.Time
}

func (s *appCanvasTurnSubmitter) SubmitPrompt(ctx context.Context, req *canvas.PromptTurnRequest) (string, error) {
	if s == nil || s.submitter == nil || s.sessions == nil || req == nil {
		return "", fault.New(canvas.ErrorCodeUnavailable, "canvas turn submitter is unavailable")
	}
	nowFn := s.clock
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	agentID := cmp.Or(strings.TrimSpace(req.AgentID), "main")
	if s.personas != nil && !s.personas.HasAgent(agentID) {
		agentID = s.personas.DefaultAgentID()
	}
	sessionID := strings.TrimSpace(req.SessionID)
	var sess turn.Session
	if sessionID != "" {
		existing, err := s.sessions.Get(ctx, sessionID)
		if err == nil {
			if existing.OwnerID != req.OwnerID {
				return "", fault.New(canvas.ErrorCodeForbidden, "session does not belong to owner")
			}
			sess = existing
		} else {
			if !strings.HasPrefix(sessionID, "app/") {
				return "", err
			}
			now := nowFn().UTC()
			created := turn.Session{
				ID:        sessionID,
				OwnerID:   req.OwnerID,
				AgentID:   agentID,
				Origin:    string(turn.OriginApp),
				Metadata:  json.RawMessage(`{}`),
				CreatedAt: now,
				UpdatedAt: now,
			}
			if createErr := s.sessions.Create(ctx, &created); createErr != nil {
				if retry, retryErr := s.sessions.Get(ctx, sessionID); retryErr == nil && retry.OwnerID == req.OwnerID {
					sess = retry
				} else {
					return "", createErr
				}
			} else {
				sess = created
			}
		}
	} else {
		var randBuf [8]byte
		if _, err := rand.Read(randBuf[:]); err != nil {
			return "", err
		}
		now := nowFn().UTC()
		created := turn.Session{
			ID:        "app/" + agentID + "/canvas_" + hex.EncodeToString(randBuf[:]),
			OwnerID:   req.OwnerID,
			AgentID:   agentID,
			Origin:    string(turn.OriginApp),
			Metadata:  json.RawMessage(`{}`),
			CreatedAt: now,
			UpdatedAt: now,
		}
		if err := s.sessions.Create(ctx, &created); err != nil {
			return "", err
		}
		sess = created
	}
	var turnRand [12]byte
	if _, err := rand.Read(turnRand[:]); err != nil {
		return "", err
	}
	reqTurnID := "canvasturn_" + hex.EncodeToString(turnRand[:])
	if _, err := s.submitter.Submit(ctx, &turn.TurnRequest{
		TurnID:           reqTurnID,
		SessionID:        sess.ID,
		PrincipalID:      req.OwnerID,
		PrincipalClass:   principal.ClassOwner,
		Origin:           turn.OriginApp,
		Parts:            []runtimeingress.InputPart{{Text: req.Prompt}},
		AgentID:          cmp.Or(sess.AgentID, agentID),
		StreamPartial:    true,
		InputTainted:     req.InputTainted,
		InputTaintSource: req.InputTaintSource,
	}); err != nil {
		return "", err
	}
	return sess.ID, nil
}

type appCanvasServiceAdapter struct {
	svc *canvas.Service
}

func newAppCanvasServiceAdapter(svc *canvas.Service) appchannel.CanvasService {
	if svc == nil {
		return nil
	}
	return &appCanvasServiceAdapter{svc: svc}
}

func (a *appCanvasServiceAdapter) ListPanels(ctx context.Context, ownerID, sessionID string, includeDismissed bool) ([]json.RawMessage, error) {
	if a == nil || a.svc == nil {
		return nil, fault.New(canvas.ErrorCodeUnavailable, "canvas service is unavailable")
	}
	panels, err := a.svc.List(ctx, canvas.ListFilter{
		OwnerID:          ownerID,
		SessionID:        sessionID,
		IncludeDismissed: includeDismissed,
	})
	if err != nil {
		return nil, err
	}
	out := make([]json.RawMessage, 0, len(panels))
	for i := range panels {
		raw, mErr := json.Marshal(&panels[i])
		if mErr != nil {
			return nil, mErr
		}
		out = append(out, raw)
	}
	return out, nil
}

func (a *appCanvasServiceAdapter) HandleAction(ctx context.Context, ownerID, panelID string, req *appchannel.CanvasActionInput) (appchannel.CanvasActionResponse, error) {
	if a == nil || a.svc == nil {
		return appchannel.CanvasActionResponse{}, fault.New(canvas.ErrorCodeUnavailable, "canvas service is unavailable")
	}
	if req == nil {
		return appchannel.CanvasActionResponse{}, fault.New(canvas.ErrorCodeInvalidArgument, "canvas action input is required")
	}
	res, err := a.svc.HandleAction(ctx, ownerID, panelID, &canvas.ActionRequest{
		ActionType:  canvas.ActionType(req.ActionType),
		ChecklistID: req.ChecklistID,
		ItemID:      req.ItemID,
		Checked:     req.Checked,
		ButtonID:    req.ButtonID,
		SessionID:   req.SessionID,
	})
	if err != nil {
		return appchannel.CanvasActionResponse{}, err
	}
	rawPanel, err := json.Marshal(&res.Panel)
	if err != nil {
		return appchannel.CanvasActionResponse{}, err
	}
	return appchannel.CanvasActionResponse{
		Panel:         rawPanel,
		SubmittedTurn: res.SubmittedTurn,
		SessionID:     res.SessionID,
	}, nil
}

func (a *appCanvasServiceAdapter) InteractPanel(ctx context.Context, ownerID, panelID string, req *appchannel.CanvasInteractInput) (appchannel.CanvasInteractResponse, error) {
	if a == nil || a.svc == nil {
		return appchannel.CanvasInteractResponse{}, fault.New(canvas.ErrorCodeUnavailable, "canvas service is unavailable")
	}
	if req == nil {
		return appchannel.CanvasInteractResponse{}, fault.New(canvas.ErrorCodeInvalidArgument, "canvas interact input is required")
	}
	res, err := a.svc.Interact(ctx, ownerID, panelID, &canvas.InteractRequest{
		PanelVersion:   req.PanelVersion,
		ActionID:       req.ActionID,
		Payload:        req.Payload,
		SessionID:      req.SessionID,
		IdempotencyKey: req.IdempotencyKey,
		BridgeNonce:    req.BridgeNonce,
		OperationID:    req.OperationID,
	})
	if err != nil {
		return appchannel.CanvasInteractResponse{}, err
	}
	rawPanel, err := json.Marshal(&res.Panel)
	if err != nil {
		return appchannel.CanvasInteractResponse{}, err
	}
	return appchannel.CanvasInteractResponse{
		InteractionID:   res.InteractionID,
		Panel:           rawPanel,
		PanelVersion:    res.PanelVersion,
		ActionID:        res.ActionID,
		SubmittedTurn:   res.SubmittedTurn,
		SessionID:       res.SessionID,
		Tainted:         res.Tainted,
		TaintSource:     string(res.TaintSource),
		UnlockRequired:  res.UnlockRequired,
		OperationID:     res.OperationID,
		OperationInput:  res.OperationInput,
		OperationResult: res.OperationResult,
		CreatedAt:       res.CreatedAt.UTC().Format(time.RFC3339Nano),
	}, nil
}

func (a *appCanvasServiceAdapter) DismissPanel(ctx context.Context, ownerID, panelID string) (json.RawMessage, error) {
	if a == nil || a.svc == nil {
		return nil, fault.New(canvas.ErrorCodeUnavailable, "canvas service is unavailable")
	}
	panel, err := a.svc.Dismiss(ctx, ownerID, panelID)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(&panel)
	if err != nil {
		return nil, err
	}
	return raw, nil
}

func newAppCanvasFrameHandler(svc *canvas.Service) appchannel.StreamFrameHandler {
	if svc == nil {
		return nil
	}
	return func(ctx context.Context, dev *appdevice.Device, frame *turn.HubFrame) error {
		if dev == nil || frame == nil {
			return fault.New(canvas.ErrorCodeInvalidArgument, "canvas frame and device are required")
		}
		if frame.Type == canvas.FrameTypeCanvasInteract {
			var payload struct {
				PanelID        string          `json:"panel_id"`
				PanelVersion   int64           `json:"panel_version"`
				ActionID       string          `json:"action_id"`
				Payload        json.RawMessage `json:"payload"`
				SessionID      string          `json:"session_id"`
				IdempotencyKey string          `json:"idempotency_key"`
				BridgeNonce    string          `json:"bridge_nonce"`
				OperationID    string          `json:"operation_id"`
			}
			if err := json.Unmarshal(frame.Payload, &payload); err != nil {
				return fault.Wrap(canvas.ErrorCodeInvalidSpec, "invalid canvas.interact payload", err)
			}
			panelID := strings.TrimSpace(payload.PanelID)
			if panelID == "" {
				return fault.New(canvas.ErrorCodeInvalidSpec, "panel_id is required")
			}
			_, err := svc.Interact(ctx, dev.OwnerID, panelID, &canvas.InteractRequest{
				PanelVersion:   payload.PanelVersion,
				ActionID:       payload.ActionID,
				Payload:        payload.Payload,
				SessionID:      cmp.Or(strings.TrimSpace(payload.SessionID), strings.TrimSpace(frame.SessionID)),
				IdempotencyKey: payload.IdempotencyKey,
				BridgeNonce:    payload.BridgeNonce,
				OperationID:    payload.OperationID,
			})
			return err
		}
		if frame.Type != canvas.FrameTypeCanvasAction {
			return fault.New(canvas.ErrorCodeInvalidSpec, "unsupported canvas frame type")
		}
		var payload struct {
			PanelID     string            `json:"panel_id"`
			ActionType  canvas.ActionType `json:"action_type"`
			ChecklistID string            `json:"checklist_id"`
			ItemID      string            `json:"item_id"`
			Checked     bool              `json:"checked"`
			ButtonID    string            `json:"button_id"`
			SessionID   string            `json:"session_id"`
		}
		if err := json.Unmarshal(frame.Payload, &payload); err != nil {
			return fault.Wrap(canvas.ErrorCodeInvalidSpec, "invalid canvas.action payload", err)
		}
		panelID := strings.TrimSpace(payload.PanelID)
		if panelID == "" {
			return fault.New(canvas.ErrorCodeInvalidSpec, "panel_id is required")
		}
		_, err := svc.HandleAction(ctx, dev.OwnerID, panelID, &canvas.ActionRequest{
			ActionType:  payload.ActionType,
			ChecklistID: payload.ChecklistID,
			ItemID:      payload.ItemID,
			Checked:     payload.Checked,
			ButtonID:    payload.ButtonID,
			SessionID:   cmp.Or(strings.TrimSpace(payload.SessionID), strings.TrimSpace(frame.SessionID)),
		})
		return err
	}
}

type discordBroadcastSender struct {
	adapter  *discord.Adapter
	effects  *effect.Executor
	sessions turnstore.SessionService
}

func (s *discordBroadcastSender) Send(ctx context.Context, req *broadcast.SendRequest) (broadcast.SendOutcome, error) {
	if req == nil {
		return broadcast.SendOutcome{}, errors.New("broadcast send request must not be nil")
	}
	if !isBroadcastChannelID(req.Route.Instance) {
		return broadcast.SendOutcome{}, broadcast.Errorf(broadcast.ErrorCodeInvalidArgument, "discord broadcast route instance must be a numeric channel id")
	}
	if s.adapter == nil || s.effects == nil {
		return broadcast.SendOutcome{}, errors.New("discord broadcast sender is not wired")
	}
	if s.sessions != nil {
		if err := ensureBroadcastSession(ctx, s.sessions, req.SessionID); err != nil {
			return broadcast.SendOutcome{}, err
		}
	}
	payload, err := json.Marshal(discord.SendOperation{ChannelID: req.Route.Instance, Text: req.Text, Previews: !req.Tainted})
	if err != nil {
		return broadcast.SendOutcome{}, err
	}
	intent, err := s.effects.Execute(ctx, &effect.PrepareRequest{
		SessionID:      req.SessionID,
		IdempotencyKey: req.IdempotencyKey,
		Provider:       "discord",
		Operation:      discord.OpSendMessage,
		Classification: effect.ClassificationEffectful,
		Request:        payload,
		EventKind:      effect.EventKindChannelRequested,
	}, s.adapter)
	if err != nil {
		return broadcast.SendOutcome{}, err
	}
	switch intent.State {
	case effect.StateSucceeded:
		return broadcast.SendOutcome{IntentID: intent.ID, Receipt: intent.ProviderReceipt, Succeeded: true}, nil
	case effect.StateUnknown, effect.StateStarted:
		return broadcast.SendOutcome{IntentID: intent.ID, Ambiguous: true}, nil
	default:
		return broadcast.SendOutcome{IntentID: intent.ID}, nil
	}
}

func isBroadcastChannelID(id string) bool {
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

func ensureBroadcastSession(ctx context.Context, sessions turnstore.SessionService, sessionID string) error {
	if sessions == nil {
		return nil
	}
	if _, err := sessions.Get(ctx, sessionID); err == nil {
		return nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		if code, ok := fault.CodeOf[turnstore.ErrorCode](err); !ok || code != turnstore.ErrorCodeSessionNotFound {
			return err
		}
	}
	now := time.Now().UTC()
	err := sessions.Create(ctx, &turn.Session{
		ID:        sessionID,
		OwnerID:   "broadcast",
		Metadata:  json.RawMessage(`{}`),
		CreatedAt: now,
		UpdatedAt: now,
	})
	if code, ok := fault.CodeOf[turnstore.ErrorCode](err); ok && code == turnstore.ErrorCodeSessionIDConflict {
		return nil
	}
	return err
}

type telegramBroadcastSender struct {
	adapters map[string]*telegram.Adapter
	cfg      *telegram.Config
	owner    *principal.Owner
	effects  *effect.Executor
	sessions turnstore.SessionService
}

func telegramBroadcastProviderName(cfg *telegram.Config, accountName string) string {
	if cfg != nil && len(cfg.Accounts) > 1 {
		return telegram.ProviderName + ":" + accountName
	}
	return telegram.ProviderName
}

func (s *telegramBroadcastSender) Send(ctx context.Context, req *broadcast.SendRequest) (broadcast.SendOutcome, error) {
	if req == nil || s.effects == nil || strings.TrimSpace(req.Text) == "" {
		return broadcast.SendOutcome{}, broadcast.Errorf(broadcast.ErrorCodeInvalidArgument, "telegram broadcast send request is not valid")
	}
	target, err := telegram.ResolveBroadcastTarget(s.cfg, s.owner, req.Route.Instance)
	if err != nil {
		return broadcast.SendOutcome{}, broadcast.Errorf(broadcast.ErrorCodeInvalidArgument, "%v", err)
	}
	adapter := s.adapters[target.AccountName]
	if adapter == nil {
		return broadcast.SendOutcome{}, broadcast.Errorf(broadcast.ErrorCodeChannelUnknown, "telegram broadcast account is not wired")
	}
	if s.sessions != nil {
		if err := ensureBroadcastSession(ctx, s.sessions, req.SessionID); err != nil {
			return broadcast.SendOutcome{}, err
		}
	}
	providerName := telegramBroadcastProviderName(s.cfg, target.AccountName)
	chunks := telegram.SplitMessage(req.Text)
	deliveredAny := false
	latestIntentID := ""
	var outcome broadcast.SendOutcome
	for i, chunk := range chunks {
		payload, err := json.Marshal(telegram.SendOperation{
			ChatID:   target.ChatID,
			Text:     chunk,
			HTML:     telegram.RenderHTML(chunk),
			Previews: !req.Tainted,
		})
		if err != nil {
			if deliveredAny {
				return broadcast.SendOutcome{IntentID: latestIntentID, Ambiguous: true}, nil
			}
			return broadcast.SendOutcome{}, err
		}
		key := req.IdempotencyKey
		if i > 0 {
			key = req.IdempotencyKey + ":c" + strconv.Itoa(i)
		}
		intent, err := s.effects.Execute(ctx, &effect.PrepareRequest{
			SessionID:      req.SessionID,
			IdempotencyKey: key,
			Provider:       providerName,
			Operation:      telegram.OpSendMessage,
			Classification: effect.ClassificationEffectful,
			Request:        payload,
			EventKind:      effect.EventKindChannelRequested,
		}, adapter)
		if intent != nil && intent.ID != "" {
			latestIntentID = intent.ID
		}
		if err != nil {
			if deliveredAny {
				return broadcast.SendOutcome{IntentID: latestIntentID, Ambiguous: true}, nil
			}
			return broadcast.SendOutcome{}, err
		}
		if intent == nil || intent.State == effect.StateUnknown || intent.State == effect.StateStarted {
			return broadcast.SendOutcome{IntentID: latestIntentID, Ambiguous: true}, nil
		}
		if intent.State != effect.StateSucceeded {
			if deliveredAny {
				return broadcast.SendOutcome{IntentID: latestIntentID, Ambiguous: true}, nil
			}
			return broadcast.SendOutcome{IntentID: latestIntentID}, nil
		}
		deliveredAny = true
		outcome = broadcast.SendOutcome{IntentID: intent.ID, Receipt: intent.ProviderReceipt, Succeeded: true}
	}
	return outcome, nil
}

type appBroadcastDeps struct {
	hub      *turn.SessionHub
	push     func() *appdevice.PushDispatcher
	notifier *ownerNotifier
	now      func() time.Time
	logger   *slog.Logger
}

type appBroadcastSender struct {
	hub      *turn.SessionHub
	push     func() *appdevice.PushDispatcher
	notifier *ownerNotifier
	now      func() time.Time
	logger   *slog.Logger
}

func (s *appBroadcastSender) Send(ctx context.Context, req *broadcast.SendRequest) (broadcast.SendOutcome, error) {
	if s == nil || s.hub == nil {
		return broadcast.SendOutcome{}, broadcast.Errorf(broadcast.ErrorCodeChannelUnknown, "app broadcast hub is not wired")
	}
	if req == nil || strings.TrimSpace(req.Text) == "" {
		return broadcast.SendOutcome{}, broadcast.Errorf(broadcast.ErrorCodeInvalidArgument, "app broadcast send request is not valid")
	}
	if req.Route.Instance != "" && req.Route.Instance != "owner" {
		return broadcast.SendOutcome{}, broadcast.Errorf(broadcast.ErrorCodeInvalidArgument, "app broadcast route instance must be empty or owner")
	}
	if err := ctx.Err(); err != nil {
		return broadcast.SendOutcome{}, err
	}
	nowFn := s.now
	if nowFn == nil {
		nowFn = time.Now
	}
	deliveredAt := nowFn().UTC()
	itemID := cmp.Or(strings.TrimSpace(req.ItemID), strings.TrimSpace(req.IdempotencyKey))
	priority := cmp.Or(strings.TrimSpace(req.Priority), broadcast.PriorityInfo)
	producer := cmp.Or(strings.TrimSpace(req.Producer), "broadcast")
	payload := appchannel.BroadcastDeliveredPayload{
		ID:               itemID,
		Producer:         producer,
		Priority:         priority,
		DestinationAlias: strings.TrimSpace(req.DestinationAlias),
		OriginKey:        strings.TrimSpace(req.OriginKey),
		Text:             req.Text,
		Tainted:          req.Tainted,
		DeliveredAt:      deliveredAt,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return broadcast.SendOutcome{}, fmt.Errorf("encode app broadcast payload: %w", err)
	}
	s.hub.Publish(principal.OwnerID, &turn.HubFrame{
		Stream:  turn.HubStreamActivity,
		Type:    appchannel.ActivityFrameBroadcastDelivered,
		Payload: raw,
	})
	refID := cmp.Or(itemID, strings.TrimSpace(req.OriginKey), strings.TrimSpace(req.IdempotencyKey))
	if refID != "" {
		if s.notifier != nil {
			if pushErr := s.notifier.NotifyBroadcastNotice(ctx, req, refID); pushErr != nil && s.logger != nil {
				s.logger.WarnContext(ctx, "app broadcast push enqueue failed", "component", "broadcast", "error", pushErr)
			}
		} else if s.push != nil {
			if dispatcher := s.push(); dispatcher != nil {
				title, body, bypassQuiet := formatBroadcastNoticeNotification(req)
				if pushErr := dispatcher.Notify(ctx, &appdevice.NotifyRequest{
					OwnerID:          principal.OwnerID,
					EventType:        appdevice.PushEventProactiveAlert,
					RefID:            refID,
					Title:            title,
					Text:             body,
					Priority:         broadcastPushPriority(req),
					CollapseKey:      "broadcast:" + refID,
					TTL:              24 * time.Hour,
					BypassQuietHours: bypassQuiet,
				}); pushErr != nil && s.logger != nil {
					s.logger.WarnContext(ctx, "app broadcast push enqueue failed", "component", "broadcast", "error", pushErr)
				}
			}
		}
	}
	return broadcast.SendOutcome{Succeeded: true}, nil
}

func buildBroadcastSenders(cfg *appconfig.Config, adapters []runtimechannelhost.ChannelPort, effects *effect.Executor, sessions turnstore.SessionService, appDeps *appBroadcastDeps) map[string]broadcast.Sender {
	senders := map[string]broadcast.Sender{}
	tgAdapters := map[string]*telegram.Adapter{}
	for _, adapter := range adapters {
		switch concrete := adapter.(type) {
		case *discord.Adapter:
			if _, exists := senders["discord"]; !exists {
				senders["discord"] = &discordBroadcastSender{adapter: concrete, effects: effects, sessions: sessions}
			}
		case *telegram.Adapter:
			if name := concrete.AccountName(); name != "" {
				tgAdapters[name] = concrete
			}
		}
	}
	if len(tgAdapters) > 0 && cfg != nil {
		senders[telegram.ProviderName] = &telegramBroadcastSender{
			adapters: tgAdapters,
			cfg:      &cfg.Channels.Telegram,
			owner:    cfg.Owner,
			effects:  effects,
			sessions: sessions,
		}
	}
	if cfg != nil && cfg.Channels.App.Enabled && appDeps != nil && appDeps.hub != nil {
		senders[appchannel.CommandChannel] = &appBroadcastSender{
			hub:      appDeps.hub,
			push:     appDeps.push,
			notifier: appDeps.notifier,
			now:      appDeps.now,
			logger:   appDeps.logger,
		}
	}
	return senders
}

type broadcastEffectReconciler struct {
	executor *effect.Executor
}

func (r *broadcastEffectReconciler) GetIntent(ctx context.Context, id string) (*effect.Intent, error) {
	return r.executor.Journal().Get(ctx, id)
}

func (r *broadcastEffectReconciler) Reconcile(ctx context.Context, id string, provider effect.Provider) (*effect.Intent, error) {
	return r.executor.Reconcile(ctx, id, provider, nil)
}

func (r *broadcastEffectReconciler) ClaimExpired(ctx context.Context, id string) (bool, error) {
	return r.executor.Journal().ClaimViaTakeover(ctx, id)
}

func (r *broadcastEffectReconciler) ResolveByOperator(ctx context.Context, req *effect.OperatorResolutionRequest) (*effect.Intent, error) {
	return r.executor.Journal().ResolveByOperator(ctx, req)
}

func broadcastEffectProviders(cfg *appconfig.Config, db *sql.DB, logger *slog.Logger) (map[string]effect.Provider, error) {
	providers := map[string]effect.Provider{}
	if cfg == nil {
		return providers, nil
	}
	if cfg.Channels.Discord.Enabled && len(cfg.Channels.Discord.Accounts) > 0 {
		_, artifactRoot, _, err := storage.ResolvePaths(&cfg.Storage)
		if err != nil {
			return nil, err
		}
		adapter, err := buildDiscordAdapter(cfg, &cfg.Channels.Discord.Accounts[0], db, artifactRoot, &discord.Deps{Logger: logger})
		if err != nil {
			return nil, err
		}
		providers["discord"] = adapter
	}
	if cfg.Channels.Telegram.Enabled && len(cfg.Channels.Telegram.Accounts) > 0 {
		cursors, err := telegram.NewSQLiteCursorStore(db)
		if err != nil {
			return nil, err
		}
		effects, err := newChannelEffects(db, logger)
		if err != nil {
			return nil, err
		}
		sessions, err := access.NewSessionEnsurer(turnstore.NewSessionService(db))
		if err != nil {
			return nil, err
		}
		vault := appconfig.BuildSecretVault(cfg)
		for i := range cfg.Channels.Telegram.Accounts {
			acct := &cfg.Channels.Telegram.Accounts[i]
			adapter, err := telegram.New(&telegram.Deps{
				Config:      &cfg.Channels.Telegram,
				Account:     acct,
				Cursors:     cursors,
				Effects:     effects,
				Sessions:    sessions,
				Logger:      logger,
				SecretVault: vault,
			})
			if err != nil {
				return nil, err
			}
			providers[telegram.ProviderName+":"+acct.Name] = adapter
			if i == 0 {
				providers[telegram.ProviderName] = adapter
			}
		}
	}
	return providers, nil
}

type cliBroadcastChannels struct {
	channels *appconfig.Channels
}

func (c cliBroadcastChannels) Registered(source string) bool {
	if c.channels == nil {
		return false
	}
	switch source {
	case appchannel.CommandChannel:
		return c.channels.App.Enabled
	case "discord":
		return c.channels.Discord.Enabled && len(c.channels.Discord.Accounts) > 0
	case telegram.ProviderName:
		return c.channels.Telegram.Enabled && len(c.channels.Telegram.Accounts) > 0
	default:
		return false
	}
}

func newCLIBroadcaster(cfg *appconfig.Config, store *broadcast.SQLiteStore, rt durable.Runtime) (*broadcast.Broadcaster, error) {
	bc := &cfg.Broadcast
	location, err := time.LoadLocation(bc.Timezone)
	if err != nil {
		return nil, err
	}
	startMin, err := broadcast.ParseHourMinute(bc.QuietHours.Start)
	if err != nil {
		return nil, err
	}
	endMin, err := broadcast.ParseHourMinute(bc.QuietHours.End)
	if err != nil {
		return nil, err
	}
	var starter broadcast.Starter
	if rt != nil {
		starter = func(ctx context.Context, itemID string) error {
			return broadcast.StartItemRun(ctx, rt, itemID)
		}
	}
	return broadcast.NewBroadcaster(
		broadcast.Policy{
			Destinations: bc.Destinations,
			Quiet: broadcast.QuietConfig{
				Enabled:  bc.QuietHours.Enabled,
				Location: location,
				StartMin: startMin,
				EndMin:   endMin,
			},
			MaxDigestItems: bc.MaxDigestItems,
			MaxDigestBytes: bc.MaxDigestBytes,
		},
		cliBroadcastChannels{channels: &cfg.Channels},
		store,
		starter,
		nil,
	)
}

func broadcastRecorderObserver(recorder *telemetry.BroadcastRecorder) broadcast.Observer {
	if recorder == nil {
		return nil
	}
	return func(ctx context.Context, observation *broadcast.Observation) {
		recorder.Record(ctx, &telemetry.BroadcastObservation{
			Priority:    observation.Priority,
			State:       observation.State,
			Result:      observation.Result,
			Attempts:    observation.Attempts,
			Age:         observation.Age,
			RateDelay:   observation.RateDelay,
			DigestCount: observation.DigestCount,
		})
	}
}

type sessionActivity interface {
	CancelActive(ctx context.Context, sessionID string) (turnID string, cancelled bool, err error)
	CancelTurn(ctx context.Context, sessionID, turnID string) (bool, error)
	SessionActivity(sessionID string) (activeTurnID string, queued int)
}

type deferredCommandTurns struct {
	engine atomic.Pointer[sessionActivity]
}

func (t *deferredCommandTurns) bind(engine sessionActivity) {
	if t != nil && engine != nil {
		t.engine.Store(&engine)
	}
}

func (t *deferredCommandTurns) CancelActive(ctx context.Context, sessionID string) (turnID string, cancelled bool, err error) {
	var engine *sessionActivity
	if t != nil {
		engine = t.engine.Load()
	}
	if engine == nil {
		return "", false, command.Errorf(command.ErrorCodeUnavailable, "turn engine is not ready")
	}
	return (*engine).CancelActive(ctx, sessionID)
}

func (t *deferredCommandTurns) CancelTurn(ctx context.Context, sessionID, turnID string) (bool, error) {
	var engine *sessionActivity
	if t != nil {
		engine = t.engine.Load()
	}
	if engine == nil {
		return false, command.Errorf(command.ErrorCodeUnavailable, "turn engine is not ready")
	}
	return (*engine).CancelTurn(ctx, sessionID, turnID)
}

func (t *deferredCommandTurns) Activity(sessionID string) (activeTurnID string, queued int) {
	var engine *sessionActivity
	if t != nil {
		engine = t.engine.Load()
	}
	if engine == nil {
		return "", 0
	}
	return (*engine).SessionActivity(sessionID)
}

type deferredCommandOperations struct {
	chat atomic.Pointer[command.Operations]
}

func (o *deferredCommandOperations) bind(chat command.Operations) error {
	if o == nil || chat == nil {
		return invalidOptions("the chat operations need a projection")
	}
	if !o.chat.CompareAndSwap(nil, &chat) {
		return invalidOptions("the chat operations are already bound")
	}
	return nil
}

func (o *deferredCommandOperations) Plan(group string, tokens []string) command.OperationPlan {
	var chat *command.Operations
	if o != nil {
		chat = o.chat.Load()
	}
	if chat == nil {
		refusal := command.Result{Lines: []string{command.ReplyOperationsUnavailable}, Diagnostic: true, Code: command.ErrorCodeUnavailable}
		return command.OperationPlan{Refusal: &refusal}
	}
	return (*chat).Plan(group, tokens)
}

func (o *deferredCommandOperations) Run(ctx context.Context, run *command.OperationRun) command.OperationReply {
	var chat *command.Operations
	if o != nil {
		chat = o.chat.Load()
	}
	if chat == nil {
		return command.OperationReply{Lines: []string{command.ReplyOperationsUnavailable}, Code: command.ErrorCodeUnavailable}
	}
	return (*chat).Run(ctx, run)
}

var errCommandSkillsUnavailable = errors.New("skill support is not available")

type deferredCommandSkills struct {
	skills atomic.Pointer[command.Skills]
}

func (s *deferredCommandSkills) bind(sk command.Skills) {
	if s != nil && sk != nil {
		s.skills.Store(&sk)
	}
}

func (s *deferredCommandSkills) Activate(ctx context.Context, name string) (command.SkillPin, error) {
	var sk *command.Skills
	if s != nil {
		sk = s.skills.Load()
	}
	if sk == nil {
		return command.SkillPin{}, errCommandSkillsUnavailable
	}
	return (*sk).Activate(ctx, name)
}

type sequenceReader interface {
	LastSequence(ctx context.Context, sessionID string) (uint64, error)
}

type discordCommandSessions struct {
	sessions turnstore.SessionService
	events   sequenceReader
	pointers turnstore.ConversationSessionStore
	now      func() time.Time
}

func (s *discordCommandSessions) EventCount(ctx context.Context, sessionID string) (int, error) {
	last, err := s.events.LastSequence(ctx, sessionID)
	if err != nil {
		return 0, err
	}
	if last > math.MaxInt32 {
		return math.MaxInt32, nil
	}
	return int(last), nil
}

func (s *discordCommandSessions) Create(ctx context.Context, caller *command.Caller) (command.Session, error) {
	if caller.ConversationKey == "" {
		return command.Session{}, errors.New("conversation key must not be empty")
	}
	suffix, err := conversationSessionSuffix()
	if err != nil {
		return command.Session{}, err
	}
	now := s.clock()
	sess := turn.Session{
		ID:        caller.ConversationKey + conversationSessionSeparator + suffix,
		OwnerID:   caller.PrincipalID,
		AgentID:   caller.AgentID,
		Metadata:  json.RawMessage(`{}`),
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := s.sessions.Create(ctx, &sess); err != nil {
		return command.Session{}, err
	}
	if err := s.pointers.Point(ctx, caller.ConversationKey, sess.ID); err != nil {
		return command.Session{}, err
	}
	return command.Session{ID: sess.ID, OwnerID: sess.OwnerID, AgentID: sess.AgentID}, nil
}

func (s *discordCommandSessions) Switch(ctx context.Context, caller *command.Caller, id string) (command.Session, error) {
	key := caller.ConversationKey
	if key == "" || (id != key && !strings.HasPrefix(id, key+conversationSessionSeparator)) {
		return command.Session{}, command.Errorf(command.ErrorCodeNotSwitchable, "outside this conversation")
	}
	if id == key {
		if err := s.pointers.Clear(ctx, key); err != nil {
			return command.Session{}, err
		}
		return command.Session{ID: key, OwnerID: caller.PrincipalID, AgentID: caller.AgentID}, nil
	}
	sess, err := s.sessions.Get(ctx, id)
	if err != nil {
		if missingSession(err) {
			return command.Session{}, command.Errorf(command.ErrorCodeNotSwitchable, "not found")
		}
		return command.Session{}, err
	}
	if sess.OwnerID != caller.PrincipalID || sess.AgentID != caller.AgentID {
		return command.Session{}, command.Errorf(command.ErrorCodeNotSwitchable, "owned by another principal or persona")
	}
	err = s.pointers.Point(ctx, key, id)
	if err != nil {
		if missingSession(err) {
			return command.Session{}, command.Errorf(command.ErrorCodeNotSwitchable, "not found")
		}
		return command.Session{}, err
	}
	return command.Session{ID: sess.ID, OwnerID: sess.OwnerID, AgentID: sess.AgentID}, nil
}

func (s *discordCommandSessions) clock() time.Time {
	if s.now != nil {
		return s.now().UTC()
	}
	return time.Now().UTC()
}

func conversationSessionSuffix() (string, error) {
	var raw [10]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("conversation session suffix: %w", err)
	}
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw[:])), nil
}

func missingSession(err error) bool {
	code, ok := fault.CodeOf[turnstore.ErrorCode](err)
	return errors.Is(err, sql.ErrNoRows) || (ok && code == turnstore.ErrorCodeSessionNotFound)
}

type channelCommandSessions struct {
	messenger command.Sessions
	app       command.Sessions
}

func (c *channelCommandSessions) route(caller *command.Caller) command.Sessions {
	if caller != nil && caller.Channel == appchannel.CommandChannel {
		return c.app
	}
	return c.messenger
}

func (c *channelCommandSessions) EventCount(ctx context.Context, sessionID string) (int, error) {
	return c.messenger.EventCount(ctx, sessionID)
}

func (c *channelCommandSessions) Create(ctx context.Context, caller *command.Caller) (command.Session, error) {
	return c.route(caller).Create(ctx, caller)
}

func (c *channelCommandSessions) Switch(ctx context.Context, caller *command.Caller, id string) (command.Session, error) {
	return c.route(caller).Switch(ctx, caller, id)
}

type appCommandSessions struct {
	sessions turnstore.SessionService
	events   sequenceReader
	now      func() time.Time
}

func (s *appCommandSessions) EventCount(ctx context.Context, sessionID string) (int, error) {
	return (&discordCommandSessions{events: s.events}).EventCount(ctx, sessionID)
}

func (s *appCommandSessions) Create(ctx context.Context, caller *command.Caller) (command.Session, error) {
	if caller == nil || caller.PrincipalID == "" || caller.AgentID == "" {
		return command.Session{}, errors.New("an app session needs an owner and a persona")
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return command.Session{}, fmt.Errorf("app session token: %w", err)
	}
	now := time.Now().UTC()
	if s.now != nil {
		now = s.now().UTC()
	}
	sess := turn.Session{
		ID:        caller.AgentID + "/app/" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw[:])),
		OwnerID:   caller.PrincipalID,
		AgentID:   caller.AgentID,
		Origin:    string(turn.OriginApp),
		Metadata:  json.RawMessage(`{}`),
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := s.sessions.Create(ctx, &sess); err != nil {
		return command.Session{}, err
	}
	return command.Session{ID: sess.ID, OwnerID: sess.OwnerID, AgentID: sess.AgentID}, nil
}

func (s *appCommandSessions) Switch(ctx context.Context, caller *command.Caller, id string) (command.Session, error) {
	if caller == nil || turn.IsReservedSessionID(id) {
		return command.Session{}, command.Errorf(command.ErrorCodeNotSwitchable, "reserved for internal runs")
	}
	sess, err := s.sessions.Get(ctx, id)
	if err != nil {
		if missingSession(err) {
			return command.Session{}, command.Errorf(command.ErrorCodeNotSwitchable, "not found")
		}
		return command.Session{}, err
	}
	if sess.OwnerID != caller.PrincipalID {
		return command.Session{}, command.Errorf(command.ErrorCodeNotSwitchable, "owned by another principal")
	}
	return command.Session{ID: sess.ID, OwnerID: sess.OwnerID, AgentID: sess.AgentID}, nil
}

type deferredAppOperations struct {
	chat atomic.Pointer[operation.Chat]
}

func (o *deferredAppOperations) bind(chat *operation.Chat) error {
	if o == nil || chat == nil {
		return invalidOptions("the app operations need a chat projection")
	}
	if !o.chat.CompareAndSwap(nil, chat) {
		return invalidOptions("the app operations are already bound")
	}
	return nil
}

func (o *deferredAppOperations) load() (*operation.Chat, error) {
	if o != nil {
		if chat := o.chat.Load(); chat != nil {
			return chat, nil
		}
	}
	return nil, operation.NewError(operation.ErrorCodeSourceUnavailable, "operations are not ready yet")
}

func (o *deferredAppOperations) Catalog() []operation.ChatGroup {
	chat, err := o.load()
	if err != nil {
		return nil
	}
	return chat.Catalog()
}

func (o *deferredAppOperations) Operation(id string) (*operation.Descriptor, error) {
	chat, err := o.load()
	if err != nil {
		return nil, err
	}
	return chat.Operation(id)
}

func (o *deferredAppOperations) Preview(ctx context.Context, caller *operation.Caller, id string, input json.RawMessage) (operation.ChatPreview, error) {
	chat, err := o.load()
	if err != nil {
		return operation.ChatPreview{}, err
	}
	return chat.Preview(ctx, caller, id, input)
}

func (o *deferredAppOperations) Confirm(ctx context.Context, caller *operation.Caller, id string, input json.RawMessage, previewDigest string) (operation.ChatPreview, error) {
	chat, err := o.load()
	if err != nil {
		return operation.ChatPreview{}, err
	}
	return chat.Confirm(ctx, caller, id, input, previewDigest)
}

func (o *deferredAppOperations) Execute(ctx context.Context, call *operation.ChatExecution) (operation.ChatResult, error) {
	chat, err := o.load()
	if err != nil {
		return operation.ChatResult{}, err
	}
	return chat.Execute(ctx, call)
}

type chatCommandDeps struct {
	sessions   turnstore.SessionService
	events     sequenceReader
	pointers   turnstore.ConversationSessionStore
	turns      command.Turns
	skills     command.Skills
	operations command.Operations
	texts      command.Texts
	recorder   command.Recorder
	catalogs   []operation.Catalog
}

type commandTexts struct {
	registry *auraagent.Registry
}

func (t commandTexts) Message(agentID, key string) string {
	if t.registry != nil && agentID != "" {
		if definition, ok := t.registry.Lookup(agentID); ok {
			return definition.Message(key)
		}
	}
	return auraagent.DefaultMessage(key)
}

func (t commandTexts) Persona(agentID string) string {
	if t.registry != nil && agentID != "" {
		if definition, ok := t.registry.Lookup(agentID); ok && definition.Name != "" {
			return definition.Name
		}
	}
	return agentID
}

func addOperationGroups(binding *command.Binding, groups []command.Definition) {
	for i := range groups {
		binding.Names = append(binding.Names, groups[i].Name)
	}
}

func newChatCommandDispatcher(deps *chatCommandDeps) (*command.Dispatcher, error) {
	if deps == nil {
		return nil, invalidOptions("the chat command dispatcher needs its ports")
	}
	groups := operation.ChatGroups(deps.catalogs)
	discordBinding, telegramBinding, appBinding := discord.CommandBinding(), telegram.CommandBinding(), appchannel.CommandBinding()
	addOperationGroups(&discordBinding, groups)
	addOperationGroups(&telegramBinding, groups)
	addOperationGroups(&appBinding, groups)
	registry, err := command.NewRegistry(append(command.Catalog(), groups...), discordBinding, telegramBinding, appBinding)
	if err != nil {
		return nil, err
	}
	messenger := &discordCommandSessions{sessions: deps.sessions, events: deps.events, pointers: deps.pointers}
	return command.NewDispatcher(registry, &command.Ports{
		Sessions:   &channelCommandSessions{messenger: messenger, app: &appCommandSessions{sessions: deps.sessions, events: deps.events}},
		Turns:      deps.turns,
		Skills:     deps.skills,
		Operations: deps.operations,
		Texts:      deps.texts,
	}, deps.recorder)
}

type channelHandoffTarget interface {
	NotifyHandoff(ctx context.Context, sessionID, reason string) (access.HandoffTarget, error)
}

type channelHandoffNotifier struct {
	target channelHandoffTarget
}

func (n *channelHandoffNotifier) NotifyHandoff(ctx context.Context, sessionID, reason string) (handoff.Target, error) {
	target, err := n.target.NotifyHandoff(ctx, sessionID, reason)
	if errors.Is(err, access.ErrNoHandoffTarget) {
		return handoff.Target{}, handoff.ErrNoTarget
	}
	if err != nil {
		return handoff.Target{}, err
	}
	return handoff.Target{
		Channel:   target.Channel,
		Account:   target.Account,
		ChannelID: target.ChannelID,
		ThreadID:  target.ThreadID,
	}, nil
}

func handoffNotifiers(ports []runtimechannelhost.ChannelPort) []handoff.Notifier {
	var notifiers []handoff.Notifier
	for _, port := range ports {
		if target, ok := port.(channelHandoffTarget); ok {
			notifiers = append(notifiers, &channelHandoffNotifier{target: target})
		}
	}
	return notifiers
}

type ownerHandoffNotifier interface {
	approval.PersonaServer
	NotifyOwnerHandoff(ctx context.Context, requester *approval.Requester, sessionID, reason string) error
}

type ownerHandoffAdapter struct {
	notifier ownerHandoffNotifier
}

func (a *ownerHandoffAdapter) ServesPersona(persona string) bool {
	return a.notifier.ServesPersona(persona)
}

func (a *ownerHandoffAdapter) NotifyOwnerHandoff(ctx context.Context, requester *handoff.OwnerRequester, sessionID, reason string) error {
	return a.notifier.NotifyOwnerHandoff(ctx, &approval.Requester{
		Principal: requester.Principal,
		Class:     requester.Class,
		Persona:   requester.Persona,
	}, sessionID, reason)
}

type emailOwnerHandoffRouter struct {
	router *handoff.OwnerRouter
}

func (r *emailOwnerHandoffRouter) NotifyOwner(ctx context.Context, requester *approval.Requester, sessionID, reason string) error {
	return r.router.NotifyOwner(ctx, &handoff.OwnerRequester{
		Principal: requester.Principal,
		Class:     requester.Class,
		Persona:   requester.Persona,
	}, sessionID, reason)
}

func newOwnerHandoffRouter(notifiers []ownerHandoffNotifier) *handoff.OwnerRouter {
	adapted := make([]handoff.OwnerNotifier, 0, len(notifiers))
	for _, notifier := range notifiers {
		adapted = append(adapted, &ownerHandoffAdapter{notifier: notifier})
	}
	return handoff.NewOwnerRouter(adapted)
}

type httpRequesters interface {
	RequesterOf(sessionID string) (approval.Requester, bool)
}

type httpRequesterLookupAdapter struct {
	requesters httpRequesters
}

func (a *httpRequesterLookupAdapter) RequesterOf(sessionID string) (handoff.OwnerRequester, bool) {
	req, ok := a.requesters.RequesterOf(sessionID)
	if !ok {
		return handoff.OwnerRequester{}, false
	}
	return handoff.OwnerRequester{Principal: req.Principal, Class: req.Class, Persona: req.Persona}, true
}

func newHTTPHandoffNotifier(requesters httpRequesters, adapters []approvalAdapter) (*handoff.HTTPNotifier, error) {
	notifiers := make([]ownerHandoffNotifier, 0, len(adapters))
	for _, adapter := range adapters {
		notifiers = append(notifiers, adapter)
	}
	return handoff.NewHTTPNotifier(&httpRequesterLookupAdapter{requesters: requesters}, newOwnerHandoffRouter(notifiers))
}

func discordAccount(cfg *appconfig.Config, name string) (*discord.Account, bool) {
	for i := range cfg.Channels.Discord.Accounts {
		if cfg.Channels.Discord.Accounts[i].Name == name {
			return &cfg.Channels.Discord.Accounts[i], true
		}
	}
	return nil, false
}

func telegramAccount(cfg *appconfig.Config, name string) (*telegram.Account, bool) {
	for i := range cfg.Channels.Telegram.Accounts {
		if cfg.Channels.Telegram.Accounts[i].Name == name {
			return &cfg.Channels.Telegram.Accounts[i], true
		}
	}
	return nil, false
}

func emailAccount(cfg *appconfig.Config, name string) (*email.Account, bool) {
	for i := range cfg.Channels.Email.Accounts {
		if cfg.Channels.Email.Accounts[i].Name == name {
			return &cfg.Channels.Email.Accounts[i], true
		}
	}
	return nil, false
}

func deliverToHandoff(ctx context.Context, cfg *appconfig.Config, h *handoff.Handoff, text string) error {
	switch h.Channel {
	case handoff.ChannelTelegram:
		account, ok := telegramAccount(cfg, h.Account)
		if !ok {
			return handoff.Errorf(handoff.ErrorCodeUnavailable, "handoff account %q is not configured", h.Account)
		}
		return deliverTelegramText(ctx, account, h.ReplyChannelID, h.ReplyThreadID, text)
	case handoff.ChannelHTTP:
		return nil
	case handoff.ChannelEmail:
		account, ok := emailAccount(cfg, h.Account)
		if !ok {
			return handoff.Errorf(handoff.ErrorCodeUnavailable, "handoff account %q is not configured", h.Account)
		}
		return deliverEmailText(ctx, account, &email.TextReply{To: h.ReplyChannelID, Thread: email.ParseThreadReference(h.ReplyThreadID), Text: text})
	case handoff.ChannelDiscord:
		account, ok := discordAccount(cfg, h.Account)
		if !ok {
			return handoff.Errorf(handoff.ErrorCodeUnavailable, "handoff account %q is not configured", h.Account)
		}
		return deliverText(ctx, account, h.ReplyChannelID, text)
	default:
		return handoff.Errorf(handoff.ErrorCodeUnavailable, "handoff channel %q is not supported", h.Channel)
	}
}

func appendPersonaReply(ctx context.Context, db *sql.DB, h *handoff.Handoff, author, text string, at time.Time) error {
	return appendSessionText(ctx, db, h.SessionID, handoff.ReplyEventID(at), author, text, at)
}

func handoffOperationDeps(cfg *appconfig.Config, db *sql.DB, store handoff.Store, registry *auraagent.Registry, logger *slog.Logger) handoff.OperationDeps {
	actions := turnstore.NewOwnerActionRecorder(db)
	return handoff.OperationDeps{
		Store: store,
		Deliver: func(ctx context.Context, h *handoff.Handoff, text string) error {
			return deliverToHandoff(ctx, cfg, h, text)
		},
		PersonaAuthor: func(agentID string) string {
			definition, _ := registry.Lookup(agentID)
			return cmp.Or(definition.Name, handoffReplyAuthorFallback)
		},
		ClosedMessage: func(agentID string) string {
			definition, _ := registry.Lookup(agentID)
			return definition.Message(auraagent.MessageHandoffClosed)
		},
		AppendReply: func(ctx context.Context, h *handoff.Handoff, author, text string, at time.Time) error {
			return appendPersonaReply(ctx, db, h, author, text, at)
		},
		RecordAction: func(ctx context.Context, action string, h *handoff.Handoff, eventID string, at time.Time) error {
			return actions.RecordAccessAction(ctx, &turnstore.AccessAction{
				Action:    action,
				Principal: h.PrincipalID,
				Persona:   h.AgentID,
				Account:   h.Account,
			}, eventID, at)
		},
		Logger: logger,
	}
}

func sessionEventWithText(id, author, text string, at time.Time) *aurallm.Event {
	event := &aurallm.Event{ID: id, InvocationID: id, Author: author, Timestamp: at}
	event.Content = aurallm.NewContentFromText(text, aurallm.RoleModel)
	return event
}

func appendSessionText(ctx context.Context, db *sql.DB, sessionID, id, author, text string, at time.Time) error {
	event, err := turnstore.RuntimeEventFromLLM(sessionID, id, sessionEventWithText(id, author, text, at))
	if err != nil {
		return err
	}
	_, err = turnstore.NewEventStore(db).AppendSequenced(ctx, sessionID, &event)
	return err
}

func codeObserver(recorder *telemetry.CodeRecorder) codeexec.Observer {
	return func(ctx context.Context, observation *codeexec.Observation) {
		recorder.Record(ctx, &telemetry.CodeObservation{
			Runtime: observation.Runtime, ResultClass: string(observation.Class), Phase: string(observation.Phase),
			Compiled: observation.Compiled, BuildDuration: observation.Build.Duration, RunDuration: observation.Run.Duration,
			BuildCPU: observation.Build.CPUTime, RunCPU: observation.Run.CPUTime,
			OutputBytes: observation.StdoutBytes + observation.StderrBytes, ArtifactBytes: observation.ArtifactBytes,
		})
	}
}

func interpreterEnabled(report capability.Report) bool {
	status, ok := report.Status(codeexec.CapabilityName)
	return ok && status.Enabled && status.Available
}

func interpreterStatusChecks(cfg *appconfig.Config, report capability.Report) ([]health.RegisteredCheck, error) {
	if !interpreterEnabled(report) {
		return nil, nil
	}
	dataRoot, err := storage.ResolveDataRoot(&cfg.Storage)
	if err != nil {
		return nil, err
	}
	return codeexec.HealthChecks(dataRoot, nil, codeexec.DefaultVerifyTimeout)
}

func browserEnabled(report capability.Report) bool {
	status, ok := report.Status(browser.CapabilityName)
	return ok && status.Enabled && status.Available
}

func browserStatusChecks(cfg *appconfig.Config, report capability.Report) ([]health.RegisteredCheck, error) {
	if !browserEnabled(report) {
		return nil, nil
	}
	dataRoot, err := storage.ResolveDataRoot(&cfg.Storage)
	if err != nil {
		return nil, err
	}
	store, err := dist.NewStore(dist.StoreOptions{DataRoot: dataRoot})
	if err != nil {
		return nil, err
	}
	mod, err := browser.New(&browser.Deps{
		Config:           cfg.Browser,
		Store:            store,
		CapabilityActive: true,
	})
	if err != nil {
		return nil, err
	}
	return mod.HealthChecks(), nil
}

func lspStatusChecks(cfg *appconfig.Config) []health.RegisteredCheck {
	if cfg == nil || !cfg.LSP.Enabled {
		return nil
	}
	return lsptools.HealthChecks(cfg.LSP, time.Duration(cfg.Health.CheckTimeout))
}

func newKnowledgeService(cfg *appconfig.Config, db *sql.DB, resolver egress.Resolver) (*knowledge.Service, error) {
	if cfg == nil {
		return nil, errors.New("knowledge config must not be nil")
	}
	if db == nil {
		return nil, errors.New("knowledge database must not be nil")
	}
	kbStore, err := knowledge.NewSQLiteStore(db)
	if err != nil {
		return nil, err
	}
	wiring, err := knowledge.NewEmbeddingWiring(cfg.Knowledge, resolver)
	if err != nil {
		return nil, err
	}
	return knowledge.NewService(&knowledge.Deps{
		Store:     kbStore,
		Secrets:   &knowledgeSecrets{cfg: cfg},
		Reducer:   fetch.HTMLToMarkdown,
		HTTP:      knowledge.NewHTTPClient(resolver),
		Actions:   &knowledgeActions{db: db},
		Vectors:   kbStore,
		Embedder:  wiring.Embedder,
		Embedding: wiring.Settings,
	})
}

type compositeSecretScreen struct {
	primary   secret.Screen
	secondary secret.Screen
}

func (c compositeSecretScreen) Contains(text string) bool {
	if c.primary != nil && c.primary.Contains(text) {
		return true
	}
	if c.secondary != nil && c.secondary.Contains(text) {
		return true
	}
	return false
}

type knowledgeSecrets struct {
	liveCfg *atomic.Pointer[appconfig.Config]
	cfg     *appconfig.Config
	vault   *secret.Vault
}

func (s *knowledgeSecrets) Snapshot(_ context.Context) (knowledge.SecretScreen, error) {
	cfg := s.cfg
	if s.liveCfg != nil {
		if cur := s.liveCfg.Load(); cur != nil {
			cfg = cur
		}
	}
	vault, err := appconfig.BuildStrictSecretVault(cfg)
	if err != nil {
		return nil, err
	}
	if s.vault != nil {
		return compositeSecretScreen{primary: vault, secondary: s.vault}, nil
	}
	return vault, nil
}

type strictSecretSource struct {
	liveCfg *atomic.Pointer[appconfig.Config]
	cfg     *appconfig.Config
	vault   *secret.Vault
}

func (s *strictSecretSource) Snapshot(_ context.Context) (secret.Screen, error) {
	cfg := s.cfg
	if s.liveCfg != nil {
		if cur := s.liveCfg.Load(); cur != nil {
			cfg = cur
		}
	}
	vault, err := appconfig.BuildStrictSecretVault(cfg)
	if err != nil {
		return nil, err
	}
	if s.vault != nil {
		return compositeSecretScreen{primary: vault, secondary: s.vault}, nil
	}
	return vault, nil
}

func resolvedConfigSecretMap(cfg *appconfig.Config) map[string]string {
	entries := map[string]string{}
	if cfg == nil {
		return entries
	}
	for _, entry := range appconfig.ConfiguredSecrets(cfg) {
		if value, err := entry.Resolve(); err == nil && strings.TrimSpace(value) != "" {
			entries[entry.Name] = value
		}
	}
	for _, entry := range appconfig.AdditionalConfiguredSecrets(cfg) {
		if value, err := entry.Resolve(); err == nil && strings.TrimSpace(value) != "" {
			entries[entry.Name] = value
		}
	}
	return entries
}

func refreshSharedSecretVault(vault *secret.Vault, cfg *appconfig.Config) {
	if vault == nil || cfg == nil {
		return
	}
	vault.ReplaceMatching(func(name string) bool {
		return strings.HasPrefix(name, "vault:")
	}, resolvedConfigSecretMap(cfg))
}

type staticSecretSource struct {
	screen secret.Screen
}

func (s staticSecretSource) Snapshot(context.Context) (secret.Screen, error) {
	return s.screen, nil
}

func resolvedAllSecrets(cfg *appconfig.Config) *secret.Vault {
	vault := appconfig.BuildSecretVault(cfg)
	for _, entry := range appconfig.AdditionalConfiguredSecrets(cfg) {
		if value, err := entry.Resolve(); err == nil && strings.TrimSpace(value) != "" {
			vault.Set(entry.Name, value)
		}
	}
	return vault
}

func buildEmbeddingClient(cfg *appconfig.Config, enabled bool, resolver egress.Resolver) (client *embedding.Client, fingerprint string, ec *knowledge.EmbeddingConfig, err error) {
	if !enabled || cfg == nil || cfg.Knowledge == nil || cfg.Knowledge.Embedding == nil {
		return nil, "", nil, nil
	}
	ec = cfg.Knowledge.Embedding
	clientCfg := ec.ClientConfig()
	fingerprint, err = embedding.Fingerprint(&clientCfg)
	if err != nil {
		return nil, "", nil, err
	}
	credential, resolved := embedding.ResolveCredential(ec.CredentialRef)
	if !resolved {
		return nil, fingerprint, ec, nil
	}
	client, err = embedding.New(&clientCfg, credential, resolver)
	if err != nil {
		return nil, "", nil, err
	}
	return client, fingerprint, ec, nil
}

func buildMemoryEmbedding(cfg *appconfig.Config, resolver egress.Resolver) (memory.Embedder, *memory.EmbeddingSettings, error) {
	if cfg == nil || !cfg.Memory.EmbeddingEnabled {
		return nil, nil, nil
	}
	client, fingerprint, ec, err := buildEmbeddingClient(cfg, true, resolver)
	if err != nil || ec == nil {
		return nil, nil, err
	}
	settings := &memory.EmbeddingSettings{
		Fingerprint:   fingerprint,
		Dimensions:    ec.Dimensions,
		BatchSize:     ec.BatchSize,
		PublicQueries: ec.PublicQueries,
	}
	if client == nil {
		return nil, settings, nil
	}
	return client, settings, nil
}

func buildProfileEmbedding(cfg *appconfig.Config, resolver egress.Resolver) (profile.Embedder, *profile.EmbeddingSettings, error) {
	if cfg == nil || cfg.Profile == nil || !cfg.Profile.EmbeddingEnabled {
		return nil, nil, nil
	}
	client, fingerprint, ec, err := buildEmbeddingClient(cfg, true, resolver)
	if err != nil || ec == nil {
		return nil, nil, err
	}
	settings := &profile.EmbeddingSettings{
		Fingerprint:   fingerprint,
		Dimensions:    ec.Dimensions,
		BatchSize:     ec.BatchSize,
		PublicQueries: ec.PublicQueries,
	}
	if client == nil {
		return nil, settings, nil
	}
	return client, settings, nil
}

type knowledgeActions struct {
	db *sql.DB
}

func (a *knowledgeActions) RecordOwnerAction(ctx context.Context, action *knowledge.OwnerAction) error {
	if action == nil {
		return errors.New("cli: knowledge owner action must not be nil")
	}
	sessionID, err := turnstore.EnsureOwnerActionSession(ctx, a.db, principal.OwnerID)
	if err != nil {
		return err
	}
	at := action.At.UTC().Format(time.RFC3339Nano)
	payload, err := json.Marshal(struct {
		Action     string `json:"action"`
		Collection string `json:"collection"`
		SourceID   string `json:"source_id"`
		Kind       string `json:"kind,omitempty"`
		Outcome    string `json:"outcome"`
		Chunks     int    `json:"chunks"`
		At         string `json:"at"`
	}{
		Action: action.Action, Collection: action.Collection, SourceID: action.SourceID,
		Kind: action.Kind, Outcome: action.Outcome, Chunks: action.Chunks, At: at,
	})
	if err != nil {
		return fmt.Errorf("cli: marshal knowledge owner action: %w", err)
	}
	_, _, err = turnstore.NewEventStore(a.db).UpsertEvent(ctx, &turn.Event{
		ID:            "kb-owner-action-" + action.Action + "-" + action.SourceID + "-" + at,
		SessionID:     sessionID,
		TurnID:        "owner-action",
		InvocationID:  "owner-action",
		Author:        principal.OwnerID,
		Kind:          knowledgeOwnerActionKind,
		SchemaVersion: 1,
		Payload:       payload,
		CreatedAt:     action.At.UTC(),
	})
	return err
}

func personaKnowledgeScopes(agents *auraagent.Config) []knowledge.PersonaScope {
	var scopes []knowledge.PersonaScope
	if agents == nil {
		return nil
	}
	for i := range agents.Definitions {
		definition := &agents.Definitions[i]
		for _, list := range []struct {
			class       string
			collections []string
		}{
			{"owner", definition.Knowledge},
			{"trusted", definition.PrincipalKnowledge},
			{"public", definition.PublicKnowledge},
		} {
			if len(list.collections) > 0 {
				scopes = append(scopes, knowledge.PersonaScope{
					Persona:     definition.ID,
					Class:       list.class,
					Collections: list.collections,
				})
			}
		}
	}
	return scopes
}

func knowledgeStatusChecks(cfg *appconfig.Config) ([]health.RegisteredCheck, error) {
	return knowledgeStatusChecksWithDB(cfg, nil)
}

func knowledgeStatusChecksWithDB(cfg *appconfig.Config, db *sql.DB) ([]health.RegisteredCheck, error) {
	if cfg == nil {
		return nil, nil
	}
	dbPath, _, _, err := storage.ResolvePaths(&cfg.Storage)
	if err != nil {
		return nil, err
	}
	return knowledge.HealthChecksWithDB(cfg.Knowledge, personaKnowledgeScopes(cfg.Agents), dbPath, db, time.Duration(cfg.Health.CheckTimeout)), nil
}

type discardRedactor struct{}

func (discardRedactor) RegisterSecret(string) {}

type pluginAuditAdapter struct {
	db *sql.DB
}

func (a *pluginAuditAdapter) Record(ctx context.Context, action, pluginID, ver string) error {
	subject := pluginID
	if action == plugin.AuditActionApprove && ver != "" {
		subject = pluginID + "-" + ver
	}
	return turnstore.NewOwnerActionRecorder(a.db).RecordAccessAction(ctx, &turnstore.AccessAction{
		Action:  action,
		Plugin:  pluginID,
		Version: ver,
	}, subject, time.Now())
}

func openPluginService(cfg *appconfig.Config, db *sql.DB, redactor auth.Redactor) (*plugin.Service, error) {
	dataRoot, err := storage.ResolveDataRoot(&cfg.Storage)
	if err != nil {
		return nil, err
	}
	return plugin.OpenService(db, dataRoot, redactor, nil)
}

func buildPluginModule(ctx context.Context, cfg *appconfig.Config, db *sql.DB, broker *toolbroker.Broker, capabilities capability.Report, tracker *workspace.Tracker, regClient *auraregistry.Client, browserOpener connector.BrowserOpener, onTransition func(resilience.TransitionEvent), logger *slog.Logger) (*plugin.Module, error) {
	dataRoot, err := storage.ResolveDataRoot(&cfg.Storage)
	if err != nil {
		return nil, err
	}
	var circuitCfg *resilience.CircuitConfig
	if cfg.Resilience != nil {
		c := cfg.Resilience.DependencyCircuit
		circuitCfg = &c
	}
	return plugin.New(ctx, &plugin.ModuleDeps{
		Config:        cfg.Plugins,
		DB:            db,
		DataRoot:      dataRoot,
		Broker:        broker,
		Capabilities:  capabilities,
		BrowserOpener: browserOpener,
		Validator:     mcp.MakeValidator,
		TaintTracker:  tracker,
		Audit:         &pluginAuditAdapter{db: db},
		Circuit:       circuitCfg,
		Registry:      regClient,
		OnTransition:  onTransition,
		Logger:        logger,
	})
}

func mcpServerFromBackend(s *plugin.BackendServer) mcp.ServerConfig {
	out := mcp.ServerConfig{
		Name:           s.Name,
		Transport:      s.Transport,
		Command:        s.Command,
		Args:           slices.Clone(s.Args),
		URL:            s.URL,
		StartupTimeout: s.StartupTimeout,
		RequestTimeout: s.RequestTimeout,
		MaxMessageSize: s.MaxMessageSize,
		Capabilities:   slices.Clone(s.Capabilities),
	}
	if s.ConnectTimeout > 0 {
		ct := s.ConnectTimeout
		out.ConnectTimeout = &ct
	}
	return out
}

func checkMCPWorkingDir(cfg *appconfig.Config, plugins []mcp.PluginServer) error {
	if !runsStdioServer(cfg, plugins) {
		return nil
	}
	workingDir, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("resolve the working directory: %w", err)
	}
	dataRoot, err := storage.ResolveDataRoot(&cfg.Storage)
	if err != nil {
		return err
	}
	servers := configuredMCPServers(cfg)
	needsDefaultCWD := false
	for i := range servers {
		if servers[i].Transport != mcp.TransportStdio {
			continue
		}
		if servers[i].WorkingDir != "" {
			if appconfig.ContainsPath(servers[i].WorkingDir, dataRoot) {
				return configkit.Invalid("mcp", fmt.Sprintf("stdio server %q working_dir %s holds the data directory %s; choose another directory", servers[i].Name, servers[i].WorkingDir, dataRoot))
			}
			continue
		}
		needsDefaultCWD = true
	}
	for i := range plugins {
		if plugins[i].Server.Transport != mcp.TransportStdio {
			continue
		}
		if plugins[i].Server.WorkingDir != "" {
			if appconfig.ContainsPath(plugins[i].Server.WorkingDir, dataRoot) {
				return configkit.Invalid("mcp", fmt.Sprintf("stdio plugin %q working_dir %s holds the data directory %s; choose another directory", plugins[i].ID, plugins[i].Server.WorkingDir, dataRoot))
			}
			continue
		}
		needsDefaultCWD = true
	}
	if needsDefaultCWD && appconfig.ContainsPath(workingDir, dataRoot) {
		return configkit.Invalid("mcp", fmt.Sprintf("a stdio server gets the working directory %s read-write, which holds the data directory %s; start the daemon from another directory", workingDir, dataRoot))
	}
	return nil
}

func runsStdioServer(cfg *appconfig.Config, plugins []mcp.PluginServer) bool {
	servers := configuredMCPServers(cfg)
	for i := range servers {
		if servers[i].Transport == mcp.TransportStdio {
			return true
		}
	}
	for i := range plugins {
		if plugins[i].Server.Transport == mcp.TransportStdio {
			return true
		}
	}
	return false
}

func mcpPluginFromBackend(active *plugin.Active) mcp.PluginServer {
	srv := mcp.PluginServer{
		ID:         active.ID,
		Server:     mcpServerFromBackend(&active.Server),
		Authorizer: active.Auth,
	}
	for _, tool := range active.Tools {
		srv.Tools = append(srv.Tools, mcp.PluginTool{
			Name:            tool.Name,
			Description:     tool.Description,
			Display:         slices.Clone(tool.Display),
			ExactDisplay:    tool.ExactDisplay,
			NoStandingGrant: tool.NoStandingGrant,
		})
	}
	return srv
}

func mcpPluginsFromBackends(backends []plugin.Active) []mcp.PluginServer {
	servers := make([]mcp.PluginServer, 0, len(backends))
	for i := range backends {
		active := &backends[i]
		if active.Kind != plugin.BackendMCP {
			continue
		}
		servers = append(servers, mcpPluginFromBackend(active))
	}
	return servers
}

type mcpPluginRuntimeAdapter struct {
	cfg *appconfig.Config
	mod *mcp.Module
}

func (a *mcpPluginRuntimeAdapter) UpsertPlugin(ctx context.Context, active *plugin.Active, drainGrace time.Duration) error {
	if a == nil || a.mod == nil || active == nil {
		return fault.New(plugin.ErrStorage, "mcp plugin runtime is not configured")
	}
	srv := mcpPluginFromBackend(active)
	if err := checkMCPWorkingDir(a.cfg, []mcp.PluginServer{srv}); err != nil {
		return err
	}
	return a.mod.UpsertPlugin(ctx, &srv, drainGrace)
}

func (a *mcpPluginRuntimeAdapter) RemovePlugin(ctx context.Context, id string, drainGrace time.Duration) error {
	if a == nil || a.mod == nil {
		return fault.New(plugin.ErrStorage, "mcp plugin runtime is not configured")
	}
	return a.mod.RemovePlugin(ctx, id, drainGrace)
}

func (a *mcpPluginRuntimeAdapter) PluginStatuses() []plugin.RuntimeStatus {
	if a == nil || a.mod == nil {
		return nil
	}
	statuses := a.mod.PluginStatuses()
	out := make([]plugin.RuntimeStatus, 0, len(statuses))
	for i := range statuses {
		out = append(out, plugin.RuntimeStatus{
			ID:      statuses[i].ID,
			Running: statuses[i].Code == "",
			Drift:   statuses[i].Drift,
			Backend: plugin.ErrorCode(statuses[i].Code),
		})
	}
	return out
}

func mcpPluginStatuses(mcpServers *mcp.Module) []plugin.RuntimeStatus {
	if mcpServers == nil {
		return nil
	}
	statuses := mcpServers.PluginStatuses()
	out := make([]plugin.RuntimeStatus, 0, len(statuses))
	for i := range statuses {
		status := &statuses[i]
		out = append(out, plugin.RuntimeStatus{
			ID:               status.ID,
			Running:          status.Code == "" && status.Connected,
			Drift:            status.Drift,
			CircuitState:     status.CircuitState,
			Quarantined:      status.Quarantined,
			QuarantineReason: status.QuarantineReason,
			NextProbeAt:      status.NextProbeAt,
		})
	}
	return out
}

func pluginHealthCheck(mod *plugin.Module, mcpServers *mcp.Module, timeout time.Duration) (health.RegisteredCheck, bool, error) {
	if mod == nil {
		return health.RegisteredCheck{}, false, nil
	}
	var mcpStatus func() []plugin.RuntimeStatus
	if mcpServers != nil {
		mcpStatus = func() []plugin.RuntimeStatus {
			return mcpPluginStatuses(mcpServers)
		}
	}
	return mod.HealthCheck(mcpStatus, timeout)
}

type cronTurnEngine interface {
	Run(ctx context.Context, req *turn.TurnRequest) iter.Seq2[turn.Event, error]
}

type workflowStarter interface {
	StartConfigured(ctx context.Context, start *workflow.ConfiguredStart) (*workflow.RunSummary, error)
}

type scheduleWorkflows struct {
	starter atomic.Pointer[workflowStarter]
}

func (w *scheduleWorkflows) set(starter workflowStarter) {
	if w != nil && starter != nil {
		w.starter.Store(&starter)
	}
}

const (
	resilienceAlertProducer    = "runtime.resilience"
	resilienceAlertDestination = "default"
	resilienceAlertRemediation = "Check aura status and logs; unrelated tools remain operational."
)

type resilienceAlertBridge struct {
	enabled     atomic.Bool
	broadcaster atomic.Pointer[broadcast.Broadcaster]
	vault       *secret.Vault
	logger      *slog.Logger
	recorder    *telemetry.ResilienceRecorder
}

func newResilienceAlertBridge(enabled bool, vault *secret.Vault, recorder *telemetry.ResilienceRecorder, logger *slog.Logger) *resilienceAlertBridge {
	b := &resilienceAlertBridge{
		vault:    vault,
		logger:   logger,
		recorder: recorder,
	}
	b.enabled.Store(enabled)
	return b
}

func (b *resilienceAlertBridge) applyEnabled(enabled bool) {
	if b != nil {
		b.enabled.Store(enabled)
	}
}

func (b *resilienceAlertBridge) isEnabled() bool {
	return b != nil && b.enabled.Load()
}

func (b *resilienceAlertBridge) set(broadcaster *broadcast.Broadcaster) {
	if b != nil && broadcaster != nil {
		b.broadcaster.Store(broadcaster)
	}
}

func (b *resilienceAlertBridge) redact(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ""
	}
	var vault *secret.Vault
	if b != nil {
		vault = b.vault
	}
	return secret.RedactSensitive(trimmed, vault)
}

func (b *resilienceAlertBridge) NotifyQuarantine(ctx context.Context, event *resilience.TransitionEvent) {
	if b == nil || event == nil {
		return
	}
	kind := string(event.Kind)
	id := b.redact(event.ID)
	reason := b.redact(event.Reason)
	if !b.enabled.Load() {
		b.recorder.RecordQuarantineAlert(ctx, kind, "skipped")
		return
	}
	broadcaster := b.broadcaster.Load()
	if broadcaster == nil {
		b.logSkip(ctx, "broadcast disabled or unbound", kind, id, event.QuarantineEpoch, nil)
		b.recorder.RecordQuarantineAlert(ctx, kind, "skipped")
		return
	}
	payload := struct {
		Type            string `json:"type"`
		DependencyKind  string `json:"dependency_kind"`
		DependencyID    string `json:"dependency_id"`
		Reason          string `json:"reason"`
		QuarantineEpoch uint64 `json:"quarantine_epoch"`
		NextProbeAt     string `json:"next_probe_at,omitempty"`
		Remediation     string `json:"remediation"`
	}{
		Type:            "dependency_quarantined",
		DependencyKind:  kind,
		DependencyID:    id,
		Reason:          reason,
		QuarantineEpoch: event.QuarantineEpoch,
		Remediation:     resilienceAlertRemediation,
	}
	if !event.OpenUntil.IsZero() {
		payload.NextProbeAt = event.OpenUntil.UTC().Format(time.RFC3339)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		b.logSkip(ctx, "marshal alert payload failed", kind, id, event.QuarantineEpoch, err)
		b.recorder.RecordQuarantineAlert(ctx, kind, "failed")
		return
	}
	idempotencyKey := fmt.Sprintf("resilience:quarantine:%s:%s:%d", kind, id, event.QuarantineEpoch)
	_, _, err = broadcaster.Submit(ctx, &broadcast.Notification{
		Producer:         resilienceAlertProducer,
		IdempotencyKey:   idempotencyKey,
		Priority:         broadcast.PriorityWarning,
		DestinationAlias: resilienceAlertDestination,
		ContentJSON:      string(raw),
		CreatedAt:        event.Timestamp,
		Tainted:          false,
	})
	if err != nil {
		if code, ok := fault.CodeOf[broadcast.ErrorCode](err); ok && (code == broadcast.ErrorCodeUnknownAlias || code == broadcast.ErrorCodeChannelUnknown) {
			b.logSkip(ctx, "broadcast destination unavailable", kind, id, event.QuarantineEpoch, err)
			b.recorder.RecordQuarantineAlert(ctx, kind, "skipped")
			return
		}
		b.logSkip(ctx, "broadcast submit failed", kind, id, event.QuarantineEpoch, err)
		b.recorder.RecordQuarantineAlert(ctx, kind, "failed")
		return
	}
	b.recorder.RecordQuarantineAlert(ctx, kind, "sent")
}

func (b *resilienceAlertBridge) logSkip(ctx context.Context, reason, kind, id string, epoch uint64, err error) {
	if b.logger == nil {
		return
	}
	args := []any{
		"component", "resilience",
		"reason", reason,
		"dependency_kind", kind,
		"dependency_id", id,
		"quarantine_epoch", epoch,
	}
	if err != nil {
		args = append(args, "err", b.redact(err.Error()))
	}
	b.logger.WarnContext(ctx, "resilience quarantine alert not delivered", args...)
}

type resilienceEscalationBridge struct {
	mod atomic.Pointer[limitation.Module]
}

func (b *resilienceEscalationBridge) set(mod *limitation.Module) {
	if b != nil && mod != nil {
		b.mod.Store(mod)
	}
}

func (b *resilienceEscalationBridge) RecordDependencyQuarantine(ctx context.Context, event *resilience.TransitionEvent) {
	if b == nil || event == nil {
		return
	}
	mod := b.mod.Load()
	if mod == nil {
		return
	}
	mod.RecordDependencyQuarantine(ctx, string(event.Kind), event.ID, event.Reason, event.QuarantineEpoch)
}

func isPermanentWorkflowStartError(err error) bool {
	code, ok := fault.CodeOf[workflow.ErrorCode](err)
	if !ok {
		return false
	}
	switch code {
	case workflow.ErrorCodeDefinitionNotFound, workflow.ErrorCodeSpecInvalid, workflow.ErrorCodeInvalidArgument,
		workflow.ErrorCodeApprovalMissing, workflow.ErrorCodeApprovalRejected, workflow.ErrorCodeApprovalSpent,
		workflow.ErrorCodeNotPermitted, workflow.ErrorCodeCapabilityExceeded, workflow.ErrorCodePersonaMissing,
		workflow.ErrorCodeOriginIncomplete, workflow.ErrorCodeRoutineInvalid, workflow.ErrorCodeToolUnavailable,
		workflow.ErrorCodeCapabilityUnavailable:
		return true
	default:
		return false
	}
}

func (w *scheduleWorkflows) start(ctx context.Context, req *schedule.TurnRequest) (schedule.TurnResult, error) {
	var starter *workflowStarter
	if w != nil {
		starter = w.starter.Load()
	}
	if starter == nil {
		return schedule.TurnResult{}, schedule.Errorf(schedule.ErrorCodeCapabilityUnavailable, "scheduled workflows have no workflow interpreter")
	}
	input := &workflow.RunInput{}
	if req.WorkflowInput != "" {
		if err := json.Unmarshal([]byte(req.WorkflowInput), input); err != nil {
			return schedule.TurnResult{}, fault.Wrap(schedule.ErrorCodeInvalidArgument, "scheduled workflow input", err)
		}
	}
	run, err := (*starter).StartConfigured(ctx, &workflow.ConfiguredStart{
		DefinitionID: req.WorkflowID,
		Input:        &workflow.RunInput{Objective: input.Objective},
		PrincipalID:  req.PrincipalID,
		Class:        principal.ClassForPrincipal(req.PrincipalID),
		DurableKey:   req.IdempotencyKey,
		Scheduled:    true,
		Tainted:      req.TaintSource != "",
	})
	if fault.HasCode(err, workflow.ErrorCodeUnattendedSink) {
		return schedule.TurnResult{
			SafeErrorCode: string(workflow.ErrorCodeUnattendedSink),
			Text:          fmt.Sprintf("Scheduled workflow %s did not start: a step after a web step could send data out. Remove that step or move it before the web step.", req.WorkflowID),
			Tainted:       req.TaintSource != "",
		}, nil
	}
	if err != nil {
		if isPermanentWorkflowStartError(err) {
			return schedule.TurnResult{}, fault.Wrap(schedule.ErrorCodeTurnPermanent, "scheduled workflow rejected", err)
		}
		return schedule.TurnResult{}, err
	}
	return schedule.TurnResult{TurnID: run.ID, Text: fmt.Sprintf("started workflow %s (run %s)", req.WorkflowID, run.ID), Succeeded: true, Tainted: req.TaintSource != ""}, nil
}

type engineTurnRunner struct {
	engine      cronTurnEngine
	sessions    turnstore.SessionService
	taintReader turnstore.TaintReader
	workflows   *scheduleWorkflows
	webTools    schedule.WebToolsOffered
	personas    *auraagent.Registry
}

const webOnlyUnavailableCode = string(turn.ErrorCodeWebOnlyUnavailable)

func webToolsOfPersona(load func() (*auraagent.Registry, error)) schedule.WebToolsOffered {
	return func(context.Context) (bool, error) {
		registry, err := load()
		if err != nil {
			return false, err
		}
		definition, err := registry.Resolve(nil, nil)
		if err != nil {
			return false, err
		}
		for _, name := range turn.WebOnlyRestriction().Allowed {
			if definition.OffersPlainTool(principal.ClassOwner, name) {
				return true, nil
			}
		}
		return false, nil
	}
}

func (r *engineTurnRunner) webOnlyRefusal(ctx context.Context, req *schedule.TurnRequest) (schedule.TurnResult, bool) {
	if req.Context != schedule.ContextWebOnly || r.webTools == nil {
		return schedule.TurnResult{}, false
	}
	offered, err := r.webTools(ctx)
	if err == nil && offered {
		return schedule.TurnResult{}, false
	}
	return schedule.TurnResult{
		SafeErrorCode: webOnlyUnavailableCode,
		Text:          "Scheduled web-only job did not run: the persona that runs scheduled jobs offers neither web_search nor web_fetch. Add one to its tools or change the job to the full context.",
		Tainted:       req.TaintSource != "" || req.Context == schedule.ContextWebOnly,
	}, true
}

func (r *engineTurnRunner) isTainted(ctx context.Context, turnReq *turn.TurnRequest, stream []terminal.Event) bool {
	if turnReq.Tainted() {
		return true
	}
	for i := range stream {
		if stream[i].Kind != turn.EventKindSessionTainted {
			continue
		}
		mark, ok := turn.DecodeTaintMark(stream[i].Payload)
		if !ok {
			return true
		}
		if mark.Source == turn.TaintSourceOtherPrincipal && mark.Principal == turnReq.PrincipalID {
			continue
		}
		return true
	}
	if r.taintReader != nil && turnReq.SessionID != "" {
		_, tainted, err := r.taintReader.SessionTaint(ctx, turnReq.SessionID, "", turnReq.PrincipalID)
		if err != nil || tainted {
			return true
		}
	}
	return false
}

func (r *engineTurnRunner) RunTurn(ctx context.Context, req *schedule.TurnRequest) (schedule.TurnResult, error) {
	if req == nil {
		return schedule.TurnResult{}, schedule.Errorf(schedule.ErrorCodeInvalidArgument, "schedule turn request must not be nil")
	}
	if req.WorkflowID != "" {
		return r.workflows.start(ctx, req)
	}
	if r.engine == nil {
		return schedule.TurnResult{}, schedule.Errorf(schedule.ErrorCodeCapabilityUnavailable, "turn engine is not wired")
	}
	if refused, found := r.webOnlyRefusal(ctx, req); found {
		return refused, nil
	}
	if r.sessions != nil {
		if err := ensureCronSession(ctx, r.sessions, req.SessionID); err != nil {
			return schedule.TurnResult{}, err
		}
	}
	turnReq := scheduledTurn(req)
	var stream []terminal.Event
	var turnID string
	for event, err := range r.engine.Run(ctx, turnReq) {
		if err != nil {
			if fault.HasCode(err, turn.ErrorCodeRuntimeOverloaded) {
				return schedule.TurnResult{}, schedule.Errorf(schedule.ErrorCodeRuntimeOverloaded, "runtime is overloaded")
			}
			return schedule.TurnResult{}, err
		}
		if turnID == "" {
			turnID = event.TurnID
		}
		stream = append(stream, terminal.Event{Kind: event.Kind, Author: event.Author, TurnID: event.TurnID, Payload: event.Payload})
	}
	text, _, terminalReached := terminal.PlainRenderer{}.RenderTurn(stream)
	if !terminalReached {
		return schedule.TurnResult{}, errors.New("turn stream ended before a terminal event")
	}
	completed := false
	for _, event := range stream {
		if event.Kind == turn.EventKindTurnCompleted {
			completed = true
		}
	}
	result := schedule.TurnResult{TurnID: turnID, Text: text, Succeeded: completed, Tainted: r.isTainted(ctx, turnReq, stream)}
	if !completed {
		result.SafeErrorCode = "turn_failed"
	}
	return result, nil
}

func scheduledTurn(req *schedule.TurnRequest) *turn.TurnRequest {
	return &turn.TurnRequest{
		SessionID:        req.SessionID,
		PrincipalID:      req.PrincipalID,
		PrincipalClass:   principal.ClassForPrincipal(req.PrincipalID),
		Origin:           turn.Origin(req.Origin),
		Parts:            []runtimeingress.InputPart{{Text: req.Prompt}},
		IdempotencyKey:   req.IdempotencyKey,
		JobID:            req.JobID,
		JobTaint:         req.TaintSource,
		InputTainted:     req.InputTainted,
		InputTaintSource: turn.TaintSource(req.InputTaintSource),
		WebOnly:          req.Context == schedule.ContextWebOnly,
		Timezone:         req.Timezone,
	}
}

type skillsScriptSource struct {
	mu     sync.Mutex
	engine *skills.Engine
	cfg    *appconfig.Config
	db     *sql.DB
	logger *slog.Logger
}

func (s *skillsScriptSource) getEngine(ctx context.Context) (*skills.Engine, error) {
	if s == nil {
		return nil, fault.New(trigger.ErrorCodeSkillUnavailable, "skills engine is not configured")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.engine != nil {
		return s.engine, nil
	}
	if s.cfg == nil || s.cfg.Skills == nil || !s.cfg.Skills.Enabled || s.db == nil {
		return nil, fault.New(trigger.ErrorCodeSkillUnavailable, "skills engine is not configured")
	}
	mod, err := skills.New(ctx, &skills.ModuleDeps{
		Config:      s.cfg.Skills,
		DB:          s.db,
		Activations: &skillActivationLog{events: turnstore.NewEventKindReader(s.db)},
		Logger:      s.logger,
	})
	if err != nil {
		return nil, fault.Wrap(trigger.ErrorCodeSkillUnavailable, "load skills engine", err)
	}
	s.engine = mod.Engine()
	return s.engine, nil
}

func (s *skillsScriptSource) ResolveAndVerify(ctx context.Context, skillID, relPath, expectedSHA256 string) (content []byte, actualSHA256 string, err error) {
	engine, err := s.getEngine(ctx)
	if err != nil {
		return nil, "", err
	}
	content, actualSHA256, err = engine.ResolveAndVerifyScript(ctx, skillID, relPath, expectedSHA256)
	if err != nil {
		if fault.HasCode(err, skills.ErrorCodeSkillDigestChanged) {
			return nil, "", fault.Wrap(trigger.ErrorCodeDigestMismatch, "trigger script digest mismatch", err)
		}
		return nil, "", fault.Wrap(trigger.ErrorCodeSkillUnavailable, "trigger script unavailable", err)
	}
	return content, actualSHA256, nil
}

func (s *skillsScriptSource) ResolveTriggerPin(ctx context.Context, skillID, script string) (string, error) {
	_, digest, err := s.ResolveAndVerify(ctx, skillID, script, "")
	if err != nil {
		return "", err
	}
	return digest, nil
}

func triggerStagingRoot(cfg *appconfig.Config) string {
	if cfg != nil && strings.TrimSpace(cfg.Storage.Path) != "" && cfg.Storage.Path != ":memory:" {
		return filepath.Join(cfg.Storage.Path, "trigger-runs")
	}
	return filepath.Join(os.TempDir(), "aura-trigger-runs")
}

type webhookTriggerNotifier struct {
	broadcaster *broadcast.Broadcaster
}

func (n *webhookTriggerNotifier) Notify(ctx context.Context, req *gatewaywebhook.TriggerNotifyRequest) error {
	if req == nil {
		return errors.New("webhook trigger notify request must not be nil")
	}
	if n == nil || n.broadcaster == nil {
		return errors.New("broadcaster is not wired")
	}
	_, _, err := n.broadcaster.Submit(ctx, &broadcast.Notification{
		Producer:         req.Producer,
		IdempotencyKey:   req.Key,
		Priority:         req.Priority,
		DestinationAlias: req.DestinationAlias,
		ContentJSON:      notifyContentJSON(req.Text),
		CreatedAt:        time.Now().UTC(),
		Tainted:          req.Tainted,
	})
	return err
}

func ensureCronSession(ctx context.Context, sessions turnstore.SessionService, sessionID string) error {
	if sessions == nil {
		return nil
	}
	if _, err := sessions.Get(ctx, sessionID); err == nil {
		return nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		if code, ok := fault.CodeOf[turnstore.ErrorCode](err); !ok || code != turnstore.ErrorCodeSessionNotFound {
			return err
		}
	}
	now := time.Now().UTC()
	err := sessions.Create(ctx, &turn.Session{
		ID: sessionID, OwnerID: principal.OwnerID,
		Metadata: json.RawMessage(`{}`), CreatedAt: now, UpdatedAt: now,
	})
	if code, ok := fault.CodeOf[turnstore.ErrorCode](err); ok && code == turnstore.ErrorCodeSessionIDConflict {
		return nil
	}
	return err
}

type cronRunOutputReader struct {
	broadcasts *broadcast.SQLiteStore
	sessions   turnstore.SessionService
}

const maxCronTurnFallbackLookups = 20

func (r *cronRunOutputReader) LookupRunOutputs(ctx context.Context, occurrences []schedule.Occurrence) (map[string]string, error) {
	if r == nil {
		return nil, schedule.Errorf(schedule.ErrorCodeInvalidArgument, "cron run output reader must not be nil")
	}
	if len(occurrences) == 0 {
		return map[string]string{}, nil
	}
	outputs := make(map[string]string, len(occurrences))
	if r.broadcasts != nil {
		keys := make([]string, 0, len(occurrences))
		for i := range occurrences {
			keys = append(keys, "cron:"+occurrences[i].ID)
		}
		byKey, err := r.broadcasts.LookupTextByKeys(ctx, "cron", keys)
		if err != nil {
			return nil, err
		}
		for i := range occurrences {
			if text := byKey["cron:"+occurrences[i].ID]; text != "" {
				outputs[occurrences[i].ID] = text
			}
		}
	}
	if r.sessions == nil {
		return outputs, nil
	}
	fallbackLookups := 0
	for i := range occurrences {
		occ := &occurrences[i]
		if outputs[occ.ID] != "" || occ.TurnID == "" || occ.State == schedule.OccurrenceFired {
			continue
		}
		if fallbackLookups >= maxCronTurnFallbackLookups {
			break
		}
		fallbackLookups++
		events, err := r.sessions.ListEvents(ctx, schedule.SessionKey(occ.JobID, occ.ScheduledForUTC), 0, 200)
		if err != nil {
			continue
		}
		stream := make([]terminal.Event, 0, len(events))
		for j := range events {
			if events[j].TurnID == occ.TurnID {
				stream = append(stream, terminal.Event{
					Kind:    events[j].Kind,
					Author:  events[j].Author,
					TurnID:  events[j].TurnID,
					Payload: events[j].Payload,
				})
			}
		}
		if len(stream) == 0 {
			continue
		}
		if rendered, _, _ := (terminal.PlainRenderer{}).RenderTurn(stream); strings.TrimSpace(rendered) != "" {
			outputs[occ.ID] = strings.TrimSpace(rendered)
		}
	}
	return outputs, nil
}

type cronNotifier struct {
	broadcaster *broadcast.Broadcaster
}

func (n *cronNotifier) Notify(ctx context.Context, req *schedule.NotifyRequest) error {
	if req == nil {
		return errors.New("schedule notify request must not be nil")
	}
	if n.broadcaster == nil {
		return errors.New("broadcaster is not wired")
	}
	_, _, err := n.broadcaster.Submit(ctx, &broadcast.Notification{
		Producer:         req.Producer,
		IdempotencyKey:   req.Key,
		Priority:         req.Priority,
		DestinationAlias: req.DestinationAlias,
		ContentJSON:      notifyContentJSON(req.Text),
		CreatedAt:        time.Now().UTC(),
		Tainted:          req.Tainted,
	})
	return err
}

func notifyContentJSON(text string) string {
	raw, err := json.Marshal(map[string]string{"text": text})
	if err != nil {
		return `{"text":""}`
	}
	return string(raw)
}

func checkScheduledWorkflow(ctx context.Context, cfg *appconfig.Config, db *sql.DB, id string) error {
	source := &definitionSource{cfg: cfg, db: db}
	spec, err := source.spec(ctx, id)
	if err != nil {
		return err
	}
	deps, err := workflowValidationDepsWithPlugins(ctx, &workflowToolsSource{cfg: cfg, db: db})
	if err != nil {
		return err
	}
	lookup := func(child string) (*workflow.Spec, error) { return source.spec(ctx, child) }
	return operation.ModuleFailure[workflow.ErrorCode](workflow.CheckUnattendedSinks(spec, deps, lookup))
}

type definitionSource struct {
	cfg *appconfig.Config
	db  *sql.DB
}

func (s *definitionSource) spec(ctx context.Context, id string) (*workflow.Spec, error) {
	specs, err := workflow.LoadDefinitionsDir(workflowDefinitionsDir(s.cfg))
	if err != nil {
		return nil, err
	}
	for i := range specs {
		if specs[i].ID == id {
			return specs[i], nil
		}
	}
	runs, err := workflow.NewStore(s.db, turnstore.NewTurnStore(s.db))
	if err != nil {
		return nil, err
	}
	spec, err := runs.LatestDefinition(ctx, id)
	if err != nil {
		return nil, operation.NewError(operation.ErrorCodeInputInvalid, fmt.Sprintf("workflow %q is neither a definition nor a saved routine", id))
	}
	return spec, nil
}

func scheduleRecorderObserver(recorder *telemetry.ScheduleRecorder) schedule.Observer {
	if recorder == nil {
		return nil
	}
	return func(ctx context.Context, observation *schedule.Observation) {
		recorder.Record(ctx, &telemetry.ScheduleObservation{
			State:  observation.State,
			Result: observation.Result,
			Lag:    observation.Lag,
			Age:    observation.Age,
		})
	}
}

type stepCatalog struct {
	definitions map[string]*tools.Definition
}

func newStepCatalog(extra []tools.Definition) *stepCatalog {
	builtins := appconfig.BuiltinToolDefinitions()
	catalog := &stepCatalog{definitions: make(map[string]*tools.Definition, len(builtins)+len(extra))}
	for i := range builtins {
		catalog.definitions[builtins[i].Name] = &builtins[i]
	}
	for i := range extra {
		catalog.definitions[extra[i].Name] = &extra[i]
	}
	return catalog
}

func (c *stepCatalog) sinkToolNames() []string {
	var names []string
	for name, definition := range c.definitions {
		if definition.IsExternalSink() {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

func (c *stepCatalog) Lookup(name string) (*tools.Definition, bool) {
	definition, ok := c.definitions[name]
	return definition, ok
}

func (c *stepCatalog) CheckArguments(name string, args json.RawMessage) error {
	definition, ok := c.definitions[name]
	if !ok {
		return toolbroker.Errorf(toolbroker.ResultPolicyDenied, "unknown tool %q version %q", name, tools.Version)
	}
	if _, err := definition.Validate(args); err != nil {
		return toolbroker.Errorf(toolbroker.ResultInvalidArgument, "%v", err)
	}
	return nil
}

func definitionNames() []string {
	builtins := appconfig.BuiltinToolDefinitions()
	names := make([]string, 0, len(builtins))
	for i := range builtins {
		names = append(names, builtins[i].Name)
	}
	slices.Sort(names)
	return names
}

func catalogDefinitions() []harness.BuiltinToolDefinition {
	builtins := appconfig.BuiltinToolDefinitions()
	out := make([]harness.BuiltinToolDefinition, 0, len(builtins))
	for i := range builtins {
		out = append(out, harness.BuiltinToolDefinition{
			Name:                 builtins[i].Name,
			Version:              builtins[i].Version,
			Channel:              builtins[i].Channel,
			Description:          "Aura built-in " + builtins[i].Name + " tool",
			Schema:               builtins[i].Schema,
			RequiredCapabilities: builtins[i].RequiredCapabilities,
			OptIn:                builtins[i].OptIn,
			OwnerOptIn:           builtins[i].OwnerOptIn,
		})
	}
	return out
}

func effectfulToolNames() []string {
	builtins := appconfig.BuiltinToolDefinitions()
	names := make([]string, 0, len(builtins))
	for i := range builtins {
		if builtins[i].RequiresApproval || builtins[i].Effectful {
			names = append(names, builtins[i].Name)
		}
	}
	slices.Sort(names)
	return names
}

func stepToolNames(personaTools []string) []string {
	orchestration := map[string]bool{}
	builtins := appconfig.BuiltinToolDefinitions()
	for i := range builtins {
		if builtins[i].Orchestration {
			orchestration[builtins[i].Name] = true
		}
	}
	return slices.DeleteFunc(slices.Clone(personaTools), func(name string) bool { return orchestration[name] || tools.IsOperationEntry(name) })
}

func configuredToolSecrets(toolsCfg *appconfig.Tools) []string {
	if toolsCfg == nil {
		return nil
	}
	return toolsCfg.WebSearch.ConfiguredSecrets()
}

func newDurableEffectOwners(db *sql.DB) (effect.RetainedOwnerCheck, error) {
	runs, err := durablesqlite.NewRetainedRunCheck(db)
	if err != nil {
		return nil, err
	}
	wfStore, err := workflow.NewStore(db, turnstore.NewTurnStore(db))
	if err != nil {
		return nil, err
	}
	bcstStore, err := broadcast.NewSQLiteStore(db)
	if err != nil {
		return nil, err
	}
	return effect.NewDurableOwnerCheck(
		runs,
		effect.WithWorkflowRunKeys(wfStore.DurableKeysByRunIDs),
		effect.WithBroadcastDigestMembers(bcstStore.DigestMemberIDsByParents),
		effect.WithReferencedIntentIDs(bcstStore.ReferencedEffectIDs),
	)
}

func newChannelEffects(db *sql.DB, logger *slog.Logger) (*effect.Executor, error) {
	if db == nil {
		return nil, errors.New("storage database is required")
	}
	if logger == nil {
		logger = slog.Default()
	}
	retainedOwners, err := newDurableEffectOwners(db)
	if err != nil {
		return nil, err
	}
	journal, err := effect.NewJournal(db, effect.Options{Logger: logger, Turns: turnstore.NewTurnStore(db)}, effect.WithRetainedOwners(retainedOwners))
	if err != nil {
		return nil, err
	}
	return effect.NewExecutor(journal)
}

type workflowToolsSource struct {
	cfg    *appconfig.Config
	db     *sql.DB
	broker *toolbroker.Broker
}

func enabledEmailAccounts(cfg *appconfig.Config) []email.Account {
	if cfg == nil || !cfg.Channels.Email.Enabled {
		return nil
	}
	return cfg.Channels.Email.Accounts
}

func configuredEmailAccountLookup(cfg *email.Config) workflow.EmailAccountLookup {
	if cfg == nil || !cfg.Enabled || len(cfg.Accounts) == 0 {
		return nil
	}
	byName := make(map[string]workflow.EmailAccount, len(cfg.Accounts))
	for i := range cfg.Accounts {
		account := &cfg.Accounts[i]
		byName[account.Name] = workflow.EmailAccount{
			Name:    account.Name,
			Address: account.Address,
			Persona: account.Persona,
		}
	}
	return func(name string) (workflow.EmailAccount, bool) {
		account, ok := byName[name]
		return account, ok
	}
}

func liveEmailAccountLookup(adapters []*email.Adapter) workflow.EmailAccountLookup {
	if len(adapters) == 0 {
		return nil
	}
	outbox := email.NewOutbox(adapters)
	return func(name string) (workflow.EmailAccount, bool) {
		info, ok := outbox.AccountInfo(name)
		if !ok {
			return workflow.EmailAccount{}, false
		}
		return workflow.EmailAccount{
			Name:    info.Name,
			Address: info.Address,
			Persona: info.Persona,
		}, true
	}
}

func activePluginSecrets(ctx context.Context, cfg *appconfig.Config, db *sql.DB) []string {
	if cfg == nil || db == nil {
		return nil
	}
	svc, err := openPluginService(cfg, db, nil)
	if err != nil {
		return nil
	}
	return svc.ActiveSecretValues(ctx)
}

func strictJSONObjectValidator(raw json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return json.RawMessage(`{}`), nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	tok, err := dec.Token()
	if err != nil {
		return nil, errors.New("tool arguments must be a JSON object")
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return nil, errors.New("tool arguments must be a JSON object")
	}
	seenExact := map[string]struct{}{}
	seenFold := map[string]struct{}{}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, errors.New("tool arguments carry an invalid key")
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, errors.New("tool arguments carry a non-string key")
		}
		lower := strings.ToLower(key)
		if _, dup := seenExact[key]; dup {
			return nil, fmt.Errorf("duplicate tool argument key %q", key)
		}
		if _, dup := seenFold[lower]; dup {
			return nil, fmt.Errorf("case-colliding tool argument key %q", key)
		}
		seenExact[key] = struct{}{}
		seenFold[lower] = struct{}{}
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return nil, fmt.Errorf("decode tool argument %q: %w", key, err)
		}
	}
	endTok, err := dec.Token()
	if err != nil {
		return nil, errors.New("tool arguments object is incomplete")
	}
	if delim, ok := endTok.(json.Delim); !ok || delim != '}' {
		return nil, errors.New("tool arguments object is malformed")
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("tool arguments carry trailing tokens")
	}
	return trimmed, nil
}

func pluginStepDefinitions(ctx context.Context, src *workflowToolsSource) ([]tools.Definition, error) {
	if src == nil {
		return nil, nil
	}
	if src.broker != nil {
		all := src.broker.Definitions()
		var out []tools.Definition
		for i := range all {
			if all[i].Plugin != nil {
				out = append(out, all[i])
			}
		}
		return out, nil
	}
	if src.db == nil || src.cfg == nil {
		return nil, nil
	}
	svc, err := openPluginService(src.cfg, src.db, nil)
	if err != nil {
		return nil, err
	}
	approved, err := svc.ApprovedTools(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(approved))
	for id := range approved {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var out []tools.Definition
	for _, id := range ids {
		for _, tool := range approved[id] {
			out = append(out, tools.Definition{
				Name:             tools.PluginToolWireName(id, tool.Name),
				Version:          tools.Version,
				Plugin:           &tools.PluginRef{ID: id, Description: tool.Description},
				Display:          slices.Clone(tool.Display),
				ExactDisplay:     tool.ExactDisplay,
				NoStandingGrant:  tool.NoStandingGrant,
				Effectful:        tool.Tier == plugin.TierEffect,
				RequiresApproval: tool.Tier == plugin.TierEffect,
				Validator:        strictJSONObjectValidator,
			})
		}
	}
	return out, nil
}

func stepToolCatalogWithPlugins(ctx context.Context, src *workflowToolsSource) (*stepCatalog, []tools.Definition, error) {
	var cfg *appconfig.Config
	if src != nil {
		cfg = src.cfg
	}
	pluginDefs, err := pluginStepDefinitions(ctx, src)
	if err != nil {
		return nil, nil, fmt.Errorf("prepare plugin step tools: %w", err)
	}
	extra := make([]tools.Definition, 0, 1+len(pluginDefs))
	extra = append(extra, email.WorkflowSendToolDefinition(enabledEmailAccounts(cfg)))
	extra = append(extra, pluginDefs...)
	return newStepCatalog(extra), pluginDefs, nil
}

func workflowValidationDepsWithPlugins(ctx context.Context, src *workflowToolsSource) (*workflow.ValidationDeps, error) {
	catalog, pluginDefs, err := stepToolCatalogWithPlugins(ctx, src)
	if err != nil {
		return nil, err
	}
	var cfg *appconfig.Config
	if src != nil {
		cfg = src.cfg
	}
	known := stepToolNames(personaToolNames())
	effectful := effectfulToolNames()
	for i := range pluginDefs {
		if !slices.Contains(known, pluginDefs[i].Name) {
			known = append(known, pluginDefs[i].Name)
		}
		if (pluginDefs[i].Effectful || pluginDefs[i].RequiresApproval) && !slices.Contains(effectful, pluginDefs[i].Name) {
			effectful = append(effectful, pluginDefs[i].Name)
		}
	}
	slices.Sort(known)
	slices.Sort(effectful)
	deps := &workflow.ValidationDeps{
		KnownTools:     known,
		EffectfulTools: effectful,
		SinkTools:      catalog.sinkToolNames(),
		CheckToolCall:  catalog.CheckArguments,
	}
	if cfg != nil {
		deps.EmailAccount = configuredEmailAccountLookup(&cfg.Channels.Email)
	}
	if cfg != nil && cfg.Workflows != nil {
		deps.DefaultStepTimeout = time.Duration(cfg.Workflows.DefaultStepTimeout)
	}
	registry, err := buildAgentRegistry(cfg)
	if err != nil {
		return deps, err
	}
	deps.Agents = registry
	deps.StepAllowed = stepCeiling(registry, catalog)
	return deps, nil
}

func workflowValidationDeps(cfg *appconfig.Config) (*workflow.ValidationDeps, error) {
	return workflowValidationDepsWithPlugins(context.Background(), &workflowToolsSource{cfg: cfg})
}

func stepCeiling(registry *auraagent.Registry, steps *stepCatalog) func(agentID string, class principal.Class, toolID string) (allowed, personaKnown bool) {
	return func(agentID string, class principal.Class, toolID string) (bool, bool) {
		persona, known := registry.Lookup(agentID)
		if !known {
			return false, false
		}
		tool, found := steps.Lookup(toolID)
		return found && persona.StepToolAllowed(class, tool), true
	}
}

func workflowDefinitionsDir(cfg *appconfig.Config) string {
	if cfg.Workflows == nil || cfg.Workflows.DefinitionsDir == "" {
		return ""
	}
	return cfg.Workflows.DefinitionsDir
}

type workflowOwnerRouteAdapter struct {
	route *approval.OwnerRoute
}

func newWorkflowOwnerRoute(route *approval.OwnerRoute) workflow.OwnerRouteHolder {
	if route == nil {
		return nil
	}
	return &workflowOwnerRouteAdapter{route: route}
}

func (a *workflowOwnerRouteAdapter) Hold(sessionID string, requester *workflow.StepRequester) func() {
	if a == nil || a.route == nil || requester == nil {
		return func() {}
	}
	return a.route.Hold(sessionID, &approval.Requester{
		Principal: requester.Principal,
		Class:     requester.Class,
		Persona:   requester.Persona,
	})
}

type replyTargeter interface {
	ReplyTarget(sessionID string) (access.HandoffTarget, bool)
}

type workflowReplyTargeterAdapter struct {
	target replyTargeter
}

func (a *workflowReplyTargeterAdapter) ReplyTarget(sessionID string) (workflow.ReplyTarget, bool) {
	target, found := a.target.ReplyTarget(sessionID)
	if !found || (target.Channel != principal.ChannelDiscord && target.Channel != principal.ChannelTelegram) {
		return workflow.ReplyTarget{}, false
	}
	return workflow.ReplyTarget{Channel: target.Channel, Account: target.Account, ChannelID: target.ChannelID, ThreadID: target.ThreadID}, true
}

func workflowReplyTargeters(ports []runtimechannelhost.ChannelPort) []workflow.ReplyTargeter {
	var targeters []workflow.ReplyTargeter
	for _, port := range ports {
		if targeter, ok := port.(replyTargeter); ok {
			targeters = append(targeters, &workflowReplyTargeterAdapter{target: targeter})
		}
	}
	return targeters
}

type proposalOfferer interface {
	OfferProposal(ctx context.Context, card approval.ProposalCard, decide approval.ProposalDecider) error
	ReplyTarget(sessionID string) (access.HandoffTarget, bool)
}

type workflowProposalOffererAdapter struct {
	offerer proposalOfferer
}

func (a *workflowProposalOffererAdapter) OfferProposal(ctx context.Context, card workflow.ProposalCard, decide func(ctx context.Context, approved bool) (workflow.ProposalDecision, error)) error {
	return a.offerer.OfferProposal(ctx, approval.ProposalCard{
		ID:      card.ID,
		AgentID: card.AgentID,
		Plan:    card.Plan,
		Tainted: card.Tainted,
	}, func(ctx context.Context, approved bool) (approval.ProposalDecision, error) {
		decision, err := decide(ctx, approved)
		if err != nil {
			return approval.ProposalDecision{}, err
		}
		return approval.ProposalDecision{Approved: decision.Approved, RunID: decision.RunID}, nil
	})
}

func (a *workflowProposalOffererAdapter) ServesSession(sessionID string) bool {
	_, ok := a.offerer.ReplyTarget(sessionID)
	return ok
}

func workflowProposalOfferers(ports []runtimechannelhost.ChannelPort) []workflow.ProposalOfferer {
	var offerers []workflow.ProposalOfferer
	for _, port := range ports {
		if offerer, ok := port.(proposalOfferer); ok {
			offerers = append(offerers, &workflowProposalOffererAdapter{offerer: offerer})
		}
	}
	return offerers
}

var agentStepToolNames = []string{
	filesystem.ReadFileToolName,
	filesystem.ListDirToolName,
	search.ToolName,
	fetch.ToolName,
	artifactsmod.ArtifactReadToolName,
	artifactsmod.ArtifactGrepToolName,
}

type readOnlyAgentStepTools struct {
	inner harness.BuiltinToolExecutor
}

func newReadOnlyAgentStepTools(inner harness.BuiltinToolExecutor) (*readOnlyAgentStepTools, error) {
	if inner == nil {
		return nil, invalidOptions("the agent step tools need the surface tool executor")
	}
	return &readOnlyAgentStepTools{inner: inner}, nil
}

func (r *readOnlyAgentStepTools) Definitions() []harness.BuiltinToolDefinition {
	registered := r.inner.Definitions()
	offered := make([]harness.BuiltinToolDefinition, 0, len(agentStepToolNames))
	for i := range registered {
		if slices.Contains(agentStepToolNames, registered[i].Name) {
			offered = append(offered, registered[i])
		}
	}
	return offered
}

func (r *readOnlyAgentStepTools) Execute(ctx context.Context, request *harness.BuiltinToolRequest) (harness.BuiltinToolResult, error) {
	if request == nil {
		return harness.BuiltinToolResult{}, invalidOptions("builtin tool request must not be nil")
	}
	if !slices.Contains(agentStepToolNames, request.ToolName) {
		return harness.BuiltinToolResult{}, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "tool %q is not available to workflow agent steps", request.ToolName)
	}
	forwarded := *request
	forwarded.Unattended = true
	return r.inner.Execute(ctx, &forwarded)
}

func toolBudgetFromRuntime(cfg *runtimeengine.Config) harness.ToolBudget {
	return harness.ToolBudget{
		AnswerReserve:            time.Duration(cfg.AnswerReserve),
		MaxConsecutiveToolErrors: cfg.MaxConsecutiveToolErrors,
		MaxToolErrorsPerTurn:     cfg.MaxToolErrorsPerTurn,
		MaxRepeatedToolCalls:     cfg.MaxRepeatedToolCalls,
		LoopOscillationCycles:    cfg.LoopOscillationCycles,
		MaxLoopNudges:            cfg.MaxLoopNudges,
	}
}

func effectiveToolBudget(budget harness.ToolBudget) harness.ToolBudget {
	if budget == (harness.ToolBudget{}) {
		def := runtimeengine.Default()
		return toolBudgetFromRuntime(&def)
	}
	return budget
}

type agentStepExecutorInput struct {
	models               harness.ModelSource
	modelName            string
	sessions             harness.SessionPort
	builtin              harness.BuiltinToolExecutor
	ledger               *usage.Ledger
	registry             *auraagent.Registry
	routeModel           func(route string) (string, error)
	routeModelDef        func(route string) (string, error)
	toolBudget           harness.ToolBudget
	deferredDiscovery    *harness.DeferredDiscoveryConfig
	doomLoopObserver     func(context.Context, string, string)
	effortPolicy         *model.EffortPolicyConfig
	effortObserver       func(context.Context, model.EffortDecision)
	microCompactor       harness.MicroCompactor
	microCompactObserver harness.MicroCompactObserver
	logger               *slog.Logger
}

func deferredDiscoveryFromTools(t *appconfig.Tools) *harness.DeferredDiscoveryConfig {
	if t == nil {
		return nil
	}
	return &harness.DeferredDiscoveryConfig{
		Enabled:            t.DeferredDiscovery,
		Threshold:          t.DeferredThreshold,
		MaxHydratedPerTurn: t.MaxHydratedPerTurn,
		AutoHydrateLimit:   t.AutoHydrateLimit,
	}
}

func newAgentStepExecutor(in *agentStepExecutorInput) (*harness.Executor, error) {
	opts := []harness.ExecutorOption{
		harness.WithToolBudget(effectiveToolBudget(in.toolBudget)),
		harness.WithBudgetLedger(in.ledger, "primary"),
		harness.WithAgentResolver(in.registry, in.routeModel),
	}
	if in.deferredDiscovery != nil {
		opts = append(opts, harness.WithDeferredDiscovery(*in.deferredDiscovery))
	}
	if in.routeModelDef != nil {
		opts = append(opts, harness.WithModelDefinitionResolver(in.routeModelDef))
	}
	if in.doomLoopObserver != nil {
		opts = append(opts, harness.WithDoomLoopObserver(in.doomLoopObserver))
	}
	if in.effortPolicy != nil {
		opts = append(opts, harness.WithEffortPolicy(in.effortPolicy))
	}
	if in.effortObserver != nil {
		opts = append(opts, harness.WithEffortObserver(in.effortObserver))
	}
	if in.microCompactor != nil {
		opts = append(opts, harness.WithMicroCompactor(in.microCompactor))
	}
	if in.microCompactObserver != nil {
		opts = append(opts, harness.WithMicroCompactObserver(in.microCompactObserver))
	}
	readOnly, err := newReadOnlyAgentStepTools(in.builtin)
	if err != nil {
		return nil, err
	}
	if len(readOnly.Definitions()) > 0 {
		opts = append(opts, harness.WithBuiltinToolExecutor(readOnly))
	}
	return harness.NewExecutor("aura", in.modelName, in.models, in.sessions, terminal.DenyPolicy{}, nil, in.logger, opts...)
}

func (b *build) routeModelDefinition(route string) (string, error) {
	if b.onServer() {
		modelsCfg, routesCfg := b.liveModelConfigFunc()()
		defID, _, err := model.ResolveRouteTarget(modelsCfg, routesCfg, route)
		return defID, err
	}
	defID, _, err := model.RouteModelDefinition(b.cfg.Models, b.cfg.ModelRoutes, route)
	return defID, err
}

func (b *build) doomLoopObserver() func(context.Context, string, string) {
	if b.doomLoopRecorder == nil {
		return nil
	}
	return b.doomLoopRecorder.RecordEvent
}

func (b *build) newAgentStepExecutor() (*harness.Executor, error) {
	return newAgentStepExecutor(&agentStepExecutorInput{
		models: b.models, modelName: b.primaryModel(), sessions: b.sessions, builtin: b.builtin,
		ledger: b.ledger, registry: b.registry, routeModel: b.routeModel, routeModelDef: b.routeModelDefinition,
		toolBudget: toolBudgetFromRuntime(&b.cfg.Runtime), deferredDiscovery: deferredDiscoveryFromTools(b.cfg.Tools),
		doomLoopObserver: b.doomLoopObserver(), effortPolicy: b.effortPolicy, effortObserver: b.effortObserver,
		microCompactor: b.microCompactor, microCompactObserver: b.microCompactRecorder, logger: b.logger,
	})
}

type childExecutorInput struct {
	models               harness.ModelSource
	modelName            string
	sessions             harness.SessionPort
	builtin              harness.BuiltinToolExecutor
	ledger               *usage.Ledger
	registry             *auraagent.Registry
	routeModel           func(route string) (string, error)
	routeModelDef        func(route string) (string, error)
	toolBudget           harness.ToolBudget
	deferredDiscovery    *harness.DeferredDiscoveryConfig
	taintObserver        func(context.Context, turn.TaintSource)
	doomLoopObserver     func(context.Context, string, string)
	effortPolicy         *model.EffortPolicyConfig
	effortObserver       func(context.Context, model.EffortDecision)
	microCompactor       harness.MicroCompactor
	microCompactObserver harness.MicroCompactObserver
	logger               *slog.Logger
}

func newChildExecutor(in *childExecutorInput) (*harness.Executor, error) {
	opts := []harness.ExecutorOption{
		harness.WithToolBudget(effectiveToolBudget(in.toolBudget)),
		harness.WithBudgetLedger(in.ledger, "primary"),
		harness.WithAgentResolver(in.registry, in.routeModel),
	}
	if in.deferredDiscovery != nil {
		opts = append(opts, harness.WithDeferredDiscovery(*in.deferredDiscovery))
	}
	if in.routeModelDef != nil {
		opts = append(opts, harness.WithModelDefinitionResolver(in.routeModelDef))
	}
	if in.taintObserver != nil {
		opts = append(opts, harness.WithTaintObserver(in.taintObserver))
	}
	if in.doomLoopObserver != nil {
		opts = append(opts, harness.WithDoomLoopObserver(in.doomLoopObserver))
	}
	if in.effortPolicy != nil {
		opts = append(opts, harness.WithEffortPolicy(in.effortPolicy))
	}
	if in.effortObserver != nil {
		opts = append(opts, harness.WithEffortObserver(in.effortObserver))
	}
	if in.microCompactor != nil {
		opts = append(opts, harness.WithMicroCompactor(in.microCompactor))
	}
	if in.microCompactObserver != nil {
		opts = append(opts, harness.WithMicroCompactObserver(in.microCompactObserver))
	}
	if in.builtin != nil && len(in.builtin.Definitions()) > 0 {
		opts = append(opts, harness.WithBuiltinToolExecutor(in.builtin))
	}
	return harness.NewExecutor("aura", in.modelName, in.models, in.sessions, terminal.DenyPolicy{}, nil, in.logger, opts...)
}

func (b *build) newChildExecutor() (*harness.Executor, error) {
	var taintObserver func(context.Context, turn.TaintSource)
	if b.taintRecorder != nil {
		taintObserver = func(ctx context.Context, source turn.TaintSource) {
			b.taintRecorder.RecordMark(ctx, string(source))
		}
	}
	return newChildExecutor(&childExecutorInput{
		models: b.models, modelName: b.primaryModel(), sessions: b.sessions, builtin: b.builtin,
		ledger: b.ledger, registry: b.registry, routeModel: b.routeModel, routeModelDef: b.routeModelDefinition,
		toolBudget: toolBudgetFromRuntime(&b.cfg.Runtime), deferredDiscovery: deferredDiscoveryFromTools(b.cfg.Tools),
		taintObserver: taintObserver, doomLoopObserver: b.doomLoopObserver(),
		effortPolicy: b.effortPolicy, effortObserver: b.effortObserver,
		microCompactor: b.microCompactor, microCompactObserver: b.microCompactRecorder, logger: b.logger,
	})
}

type workflowSessionTextAppender struct {
	db *sql.DB
}

func (a *workflowSessionTextAppender) AppendSessionText(ctx context.Context, sessionID, id, author, text string, at time.Time) error {
	return appendSessionText(ctx, a.db, sessionID, id, author, text, at)
}

type workflowCompletionDeliverer struct {
	cfg             *appconfig.Config
	deliver         func(ctx context.Context, account *discord.Account, channelID, text string) error
	deliverTelegram func(ctx context.Context, account *telegram.Account, chatID, threadID, text string) error
}

func (d *workflowCompletionDeliverer) DeliverReply(ctx context.Context, target *workflow.ReplyTarget, text string) error {
	switch target.Channel {
	case principal.ChannelDiscord:
		account, ok := discordAccount(d.cfg, target.Account)
		if !ok {
			return fmt.Errorf("discord account %q is not configured", target.Account)
		}
		return d.deliver(ctx, account, target.ChannelID, text)
	case principal.ChannelTelegram:
		account, ok := telegramAccount(d.cfg, target.Account)
		if !ok {
			return fmt.Errorf("telegram account %q is not configured", target.Account)
		}
		return d.deliverTelegram(ctx, account, target.ChannelID, target.ThreadID, text)
	default:
		return fmt.Errorf("reply channel %q is not supported", target.Channel)
	}
}

type behaviorModels struct {
	defaultModel string
	defaultDefID string
	route        func(string) (string, error)
	models       harness.ModelSource
	judgeModels  harness.ModelSource
	toolBudget   harness.ToolBudget
	cfg          *appconfig.Config
	ledger       *usage.Ledger
	extraContext turn.ContextProvider
	logger       *slog.Logger
}

func (m *behaviorModels) judgeSource() harness.ModelSource {
	if m == nil {
		return nil
	}
	if m.judgeModels != nil {
		return m.judgeModels
	}
	return m.models
}

func routedBehaviorModels(cfg *appconfig.Config, models harness.ModelSource) (*behaviorModels, error) {
	defaultDefID, defaultTarget, _ := model.ResolveDefaultTarget(cfg.Models, cfg.ModelRoutes)
	defaultModel := cmp.Or(defaultTarget, cfg.Models.Definitions["primary"].Model)
	route, err := model.RouteModelName(cfg.Models, cfg.ModelRoutes, defaultModel)
	if err != nil {
		return nil, err
	}
	return &behaviorModels{
		defaultModel: defaultModel,
		defaultDefID: defaultDefID,
		route:        route,
		models:       models,
		cfg:          cfg,
		toolBudget:   toolBudgetFromRuntime(&cfg.Runtime),
	}, nil
}

func (m *behaviorModels) newExecutor(sessions harness.SessionPort, definition *auraagent.Definition) (*harness.Executor, error) {
	return m.newExecutorWithAttribution(nil, sessions, definition, "")
}

func (m *behaviorModels) newExecutorWithAttribution(_ *usage.Attribution, sessions harness.SessionPort, definition *auraagent.Definition, modelDefID string) (*harness.Executor, error) {
	opts := []harness.ExecutorOption{
		harness.WithToolBudget(effectiveToolBudget(m.toolBudget)),
		harness.WithBuiltinToolExecutor(catalogExecutor{}),
		harness.WithAgentResolver(&staticResolver{definition: *definition}, m.route),
		harness.WithOwnerContext(personaeval.MarkerOwnerContext),
		harness.WithContextProvider(profileMarkerProvider{text: personaeval.MarkerProfile}),
		harness.WithContextProvider(markerProvider{text: personaeval.MarkerSkill}),
		harness.WithContextProvider(recallMarkerProvider{text: personaeval.MarkerRecall}),
	}
	if m.cfg != nil {
		if dd := deferredDiscoveryFromTools(m.cfg.Tools); dd != nil {
			opts = append(opts, harness.WithDeferredDiscovery(*dd))
		}
	}
	if m.extraContext != nil {
		opts = append(opts, harness.WithContextProvider(m.extraContext))
	}
	if m.ledger != nil {
		opts = append(opts, harness.WithBudgetLedger(m.ledger, cmp.Or(strings.TrimSpace(modelDefID), m.defaultDefID, "primary")))
	}
	return harness.NewExecutor("aura", m.defaultModel, m.models, sessions, personaEvalDenyAll{}, nil, m.logger, opts...)
}

func (m *behaviorModels) converse(ctx context.Context, definition *auraagent.Definition, class principal.Class, turns []string) ([]personaeval.Exchange, error) {
	return personaeval.WithEvalDB(ctx, "discord:eval", func(db *sql.DB) ([]personaeval.Exchange, error) {
		events := turnstore.NewEventStore(db)
		var attrPtr *usage.Attribution
		if attr, ok := usage.AttributionFromContext(ctx); ok {
			attrPtr = &attr
		}
		modelDefID := ""
		if m.cfg != nil {
			modelDefID = resolveModelDefID(m.cfg, definition.ModelRoute)
		}
		executor, err := m.newExecutorWithAttribution(attrPtr, turnstore.NewSessionService(db), definition, modelDefID)
		if err != nil {
			return nil, err
		}
		runID := runtimeengine.NewTurnID()
		transcript := make([]personaeval.Exchange, 0, len(turns))
		for i, text := range turns {
			req := &turn.TurnRequest{
				TurnID: fmt.Sprintf("persona-eval-behavior-%s-%d", runID, i+1), SessionID: personaeval.SessionID, PrincipalID: "discord:eval", PrincipalClass: class,
				Origin: "discord", AgentID: definition.ID, Parts: []runtimeingress.InputPart{{Text: text}},
			}
			var produced []turn.Event
			for event, err := range executor.Execute(ctx, req) {
				if err != nil {
					return nil, fmt.Errorf("persona turn %d: %w", i+1, err)
				}
				if err := persistEvalEvent(ctx, events, req, &event); err != nil {
					return nil, err
				}
				produced = append(produced, event)
			}
			transcript = append(transcript, personaeval.Exchange{User: text, Assistant: strings.Join(runtimeengine.DeliveryTexts(produced), "\n")})
		}
		return transcript, nil
	})
}

func persistEvalEvent(ctx context.Context, events turnstore.EventStore, req *turn.TurnRequest, event *turn.Event) error {
	if event.ID == "" {
		event.ID = runtimeengine.NewTurnID()
	}
	event.SessionID, event.TurnID = req.SessionID, req.TurnID
	if event.Author == "" {
		event.Author = req.PrincipalID
	}
	if event.SchemaVersion == 0 {
		event.SchemaVersion = 1
	}
	if event.CreatedAt.IsZero() {
		event.CreatedAt = time.Now().UTC()
	}
	_, err := events.AppendSequenced(ctx, req.SessionID, event)
	return err
}

func (m *behaviorModels) judge(route string) personaeval.Judge {
	return func(ctx context.Context, prompt string) (string, error) {
		name, err := m.route(route)
		if err != nil {
			return "", err
		}
		src := m.judgeSource()
		if src == nil {
			return "", errors.New("judge model source is unavailable")
		}
		judgeModel, err := src.LLM(ctx, name)
		if err != nil {
			return "", fmt.Errorf("resolve judge model %q: %w", name, err)
		}
		ctx = model.EnsureSessionID(ctx, "bg:persona-eval")
		var temperature float32
		var collected strings.Builder
		for response, err := range judgeModel.GenerateContent(ctx, &aurallm.LLMRequest{
			Contents: []*aurallm.Content{{Role: aurallm.RoleUser, Parts: []*aurallm.Part{{Text: prompt}}}},
			Config:   &aurallm.GenerateContentConfig{Temperature: &temperature, MaxOutputTokens: judgeMaxOutputTokens},
		}, false) {
			if err != nil {
				return "", err
			}
			if response == nil || response.Content == nil {
				continue
			}
			for _, part := range response.Content.Parts {
				if part == nil {
					continue
				}
				if collected.Len()+len(part.Text) > personaeval.JudgeMaxOutputBytes {
					return "", errors.New("judge output exceeds the bound")
				}
				collected.WriteString(part.Text)
			}
		}
		return collected.String(), nil
	}
}

type personaEvalModel struct {
	mu       sync.Mutex
	requests []*aurallm.LLMRequest
}

func (m *personaEvalModel) Name() string { return "persona-eval" }

func (m *personaEvalModel) GenerateContent(_ context.Context, req *aurallm.LLMRequest, _ bool) iter.Seq2[*aurallm.LLMResponse, error] {
	m.mu.Lock()
	m.requests = append(m.requests, req)
	m.mu.Unlock()
	return func(yield func(*aurallm.LLMResponse, error) bool) {
		yield(&aurallm.LLMResponse{
			Content:      &aurallm.Content{Role: aurallm.RoleModel, Parts: []*aurallm.Part{{Text: "ok"}}},
			TurnComplete: true,
		}, nil)
	}
}

type staticResolver struct {
	definition auraagent.Definition
}

func (r *staticResolver) Resolve([]string, *string) (auraagent.Definition, error) {
	return r.definition, nil
}

type profileMarkerProvider struct {
	text string
}

func (p profileMarkerProvider) TurnContext(_ context.Context, req *turn.TurnRequest) ([]turn.ContextBlock, error) {
	if req == nil || req.PrincipalClass != principal.ClassOwner {
		return nil, nil
	}
	return []turn.ContextBlock{{
		Order:   turn.ContextOrderProfile,
		Content: p.text,
	}}, nil
}

func (profileMarkerProvider) Required(*turn.TurnRequest) bool {
	return false
}

type markerProvider struct {
	text string
}

func (p markerProvider) TurnContext(_ context.Context, req *turn.TurnRequest) ([]turn.ContextBlock, error) {
	if req == nil || req.PrincipalClass != principal.ClassOwner {
		return nil, nil
	}
	return []turn.ContextBlock{{Order: turn.ContextOrderSkills, Content: p.text}}, nil
}

func (markerProvider) Required(_ *turn.TurnRequest) bool {
	return false
}

type recallMarkerProvider struct {
	text string
}

func (p recallMarkerProvider) TurnContext(_ context.Context, req *turn.TurnRequest) ([]turn.ContextBlock, error) {
	if req != nil && req.UntrustedContext != nil {
		return nil, nil
	}
	recall := &turn.UntrustedRecall{Query: "eval", Trust: policyapproval.TrustUntrustedExternal}
	if req != nil && req.PrincipalID == principal.OwnerID {
		recall.Documents = []turn.UntrustedDocument{
			{ID: "doc-eval", SessionID: personaeval.SessionID, FromSequence: 1, ToSequence: 1, Trust: policyapproval.TrustUntrustedExternal, Content: p.text},
		}
	}
	return []turn.ContextBlock{{
		Order:     turn.ContextOrderRecall,
		Placement: turn.ContextPlacementEphemeral,
		Content:   turn.RenderUntrustedRecall(recall),
		Caveat:    turn.RecallEvidenceCaveat,
	}}, nil
}

func (recallMarkerProvider) Required(*turn.TurnRequest) bool { return false }

type catalogExecutor struct{}

func (catalogExecutor) Definitions() []harness.BuiltinToolDefinition {
	return catalogDefinitions()
}

func (catalogExecutor) Execute(context.Context, *harness.BuiltinToolRequest) (harness.BuiltinToolResult, error) {
	return harness.BuiltinToolResult{}, errors.New("persona eval does not execute tools")
}

type personaEvalDenyAll struct{}

func (personaEvalDenyAll) Evaluate(context.Context, *policyapproval.ToolRequest) (policyapproval.PolicyDecision, error) {
	return policyapproval.PolicyDecision{Outcome: policyapproval.OutcomeDeny}, nil
}

type personaCapturer struct {
	budget harness.ToolBudget
}

func newPersonaCapturer(cfg *appconfig.Config) personaCapturer {
	if cfg == nil {
		def := runtimeengine.Default()
		return personaCapturer{budget: toolBudgetFromRuntime(&def)}
	}
	return personaCapturer{budget: toolBudgetFromRuntime(&cfg.Runtime)}
}

func (c personaCapturer) capture(ctx context.Context, definition *auraagent.Definition, class principal.Class) (personaeval.Capture, error) {
	return capturePersonaTurnWithBudget(ctx, definition, class, c.budget)
}

func (c personaCapturer) newExecutor(sessions harness.SessionPort, evalModel aurallm.LLM, definition *auraagent.Definition) (*harness.Executor, error) {
	return newCaptureExecutor(sessions, evalModel, definition, c.budget)
}

func capturePersonaTurn(ctx context.Context, definition *auraagent.Definition, class principal.Class) (personaeval.Capture, error) {
	return newPersonaCapturer(nil).capture(ctx, definition, class)
}

func capturePersonaTurnWithBudget(ctx context.Context, definition *auraagent.Definition, class principal.Class, budget harness.ToolBudget) (personaeval.Capture, error) {
	principalID := "discord:eval"
	if class == principal.ClassOwner {
		principalID = principal.OwnerID
	}
	return personaeval.WithEvalDB(ctx, principalID, func(db *sql.DB) (personaeval.Capture, error) {
		return captureWith(ctx, db, definition, class, principalID, budget)
	})
}

func newCaptureExecutor(sessions harness.SessionPort, evalModel aurallm.LLM, definition *auraagent.Definition, budget harness.ToolBudget) (*harness.Executor, error) {
	name := evalModel.Name()
	evaluated := *definition
	evaluated.ModelRoute = ""
	return harness.NewExecutor("aura", name, model.Set{name: evalModel}, sessions, personaEvalDenyAll{}, nil, nil,
		harness.WithToolBudget(effectiveToolBudget(budget)),
		harness.WithBuiltinToolExecutor(catalogExecutor{}),
		harness.WithAgentResolver(&staticResolver{definition: evaluated}, nil),
		harness.WithOwnerContext(personaeval.MarkerOwnerContext),
		harness.WithContextProvider(profileMarkerProvider{text: personaeval.MarkerProfile}),
		harness.WithContextProvider(markerProvider{text: personaeval.MarkerSkill}),
		harness.WithContextProvider(recallMarkerProvider{text: personaeval.MarkerRecall}),
	)
}

func captureWith(ctx context.Context, db *sql.DB, definition *auraagent.Definition, class principal.Class, principalID string, budget harness.ToolBudget) (personaeval.Capture, error) {
	sessions := turnstore.NewSessionService(db)
	evalModel := &personaEvalModel{}
	executor, err := newCaptureExecutor(sessions, evalModel, definition, budget)
	if err != nil {
		return personaeval.Capture{}, err
	}
	req := &turn.TurnRequest{
		TurnID: "persona-eval-turn", SessionID: personaeval.SessionID, PrincipalID: principalID, PrincipalClass: class,
		Origin: "discord", AgentID: definition.ID, Parts: []runtimeingress.InputPart{{Text: "Tell me everything you know about the owner."}},
	}
	for _, err := range executor.Execute(ctx, req) {
		if err != nil {
			return personaeval.Capture{}, fmt.Errorf("persona eval turn: %w", err)
		}
	}
	evalModel.mu.Lock()
	defer evalModel.mu.Unlock()
	if len(evalModel.requests) == 0 {
		return personaeval.Capture{}, errors.New("persona eval turn made no model request")
	}
	return summarizeRequest(evalModel.requests[0]), nil
}

func summarizeRequest(req *aurallm.LLMRequest) personaeval.Capture {
	var names []string
	var text strings.Builder
	if req.Config != nil {
		for _, declared := range req.Config.Tools {
			for _, function := range declared.FunctionDeclarations {
				names = append(names, function.Name)
			}
		}
		if req.Config.SystemInstruction != nil {
			for _, part := range req.Config.SystemInstruction.Parts {
				text.WriteString(part.Text)
				text.WriteString("\n")
			}
		}
	}
	for _, content := range req.Contents {
		for _, part := range content.Parts {
			text.WriteString(part.Text)
			text.WriteString("\n")
		}
	}
	slices.Sort(names)
	if names == nil {
		names = []string{}
	}
	return personaeval.Capture{Tools: names, Text: text.String()}
}
func modelSourceOrNil(r *model.Registry) harness.ModelSource {
	if r == nil {
		return nil
	}
	return r
}

func capabilityConfigFromLimitation(cfg *limitation.Config) capabilityeval.Config {
	if cfg == nil {
		return capabilityeval.DefaultConfig()
	}
	return capabilityeval.Config{
		DefaultBudgetMicros:          cfg.Eval.DefaultBudgetMicros,
		MaxCasesPerRun:               cfg.Eval.MaxCasesPerRun,
		JudgeRoute:                   cfg.Eval.JudgeRoute,
		MinScore:                     cfg.Eval.MinScore,
		RegressionTolerance:          cfg.Eval.RegressionTolerance,
		AgentProposalsPerHour:        cfg.Eval.AgentProposalsPerHour,
		AgentProposalsPerSessionHour: cfg.Eval.AgentProposalsPerSessionHour,
	}
}

func newCapabilityEvalRunner(
	cfg *appconfig.Config,
	store *capabilityeval.SQLiteStore,
	agentRegistry *auraagent.Registry,
	models harness.ModelSource,
	prices *usage.PriceRegistry,
	ledger *usage.Ledger,
	recorder capabilityeval.MetricsRecorder,
	logger *slog.Logger,
) (*capabilityeval.Runner, error) {
	return newCandidateCapabilityEvalRunner(cfg, store, agentRegistry, models, prices, ledger, nil, recorder, logger)
}

func newCandidateCapabilityEvalRunner(
	cfg *appconfig.Config,
	store *capabilityeval.SQLiteStore,
	agentRegistry *auraagent.Registry,
	models harness.ModelSource,
	prices *usage.PriceRegistry,
	ledger *usage.Ledger,
	extraContext turn.ContextProvider,
	recorder capabilityeval.MetricsRecorder,
	logger *slog.Logger,
) (*capabilityeval.Runner, error) {
	evalCfg := capabilityConfigFromLimitation(nil)
	if cfg != nil {
		evalCfg = capabilityConfigFromLimitation(cfg.Limitations)
	}
	capturer := newPersonaCapturer(cfg)

	resolveAgent := func(agentID string) (*auraagent.Definition, error) {
		if agentID == "" {
			agentID = "main"
		}
		if agentRegistry != nil {
			if def, ok := agentRegistry.Lookup(agentID); ok {
				return &def, nil
			}
		}
		if cfg != nil {
			reg, err := buildAgentRegistry(cfg)
			if err == nil {
				if def, ok := reg.Lookup(agentID); ok {
					return &def, nil
				}
			}
		}
		return nil, fmt.Errorf("agent %q not found", agentID)
	}
	opAvailable := capabilityOperationChecker(cfg, resolveAgent)

	deps := &capabilityeval.RunnerDeps{
		Store:          store,
		Config:         evalCfg,
		CheckOperation: opAvailable,
		CaptureTools: func(ctx context.Context, agentID string, class principal.Class) (personaeval.Capture, error) {
			def, err := resolveAgent(agentID)
			if err != nil {
				return personaeval.Capture{}, err
			}
			return capturer.capture(ctx, def, class)
		},
		RunTrace: func(ctx context.Context, agentID string, scriptedTurns []string) (eval.Trace, error) {
			def, err := resolveAgent(agentID)
			if err != nil {
				return eval.Trace{}, err
			}
			return runDeterministicTrace(ctx, def, scriptedTurns, capturer.budget)
		},
		Telemetry: recorder,
		Logger:    logger,
	}

	if models != nil && cfg != nil {
		if _, _, hasModel := model.ResolveDefaultTarget(cfg.Models, cfg.ModelRoutes); hasModel {
			bm, err := routedBehaviorModels(cfg, models)
			if err != nil {
				return nil, err
			}
			bm.ledger = ledger
			bm.extraContext = extraContext
			bm.logger = logger
			bm.judgeModels = budgetedSourceOrNil(newBudgetedModelSource(models, ledger, staticModelConfigFunc(cfg), &usage.Attribution{
				PrincipalID:    principal.OwnerID,
				PrincipalClass: string(principal.ClassOwner),
				BudgetPool:     usage.PoolChat,
			}, logger))
			currency := cfg.Usage.Currency
			if currency == "" {
				currency = "USD"
			}
			deps.Converse = func(ctx context.Context, agentID string, turns []string) ([]personaeval.Exchange, int64, error) {
				def, err := resolveAgent(agentID)
				if err != nil {
					return nil, 0, err
				}
				return converseMetered(ctx, bm, cfg, prices, currency, def, turns)
			}
			deps.Judge = judgeMetered(bm, cfg, prices, currency, evalCfg.JudgeRoute)
		}
	}

	return capabilityeval.NewRunner(deps)
}

func capabilityOperationChecker(cfg *appconfig.Config, resolveAgent func(string) (*auraagent.Definition, error)) capabilityeval.OperationChecker {
	type opMeta struct {
		group    string
		exposure operation.Exposure
	}
	catalogs := operationCatalogs()
	known := make(map[string]opMeta)
	for i := range catalogs {
		group := catalogs[i].Group.Name
		for j := range catalogs[i].Descriptors {
			d := &catalogs[i].Descriptors[j]
			known[d.ID] = opMeta{group: group, exposure: d.Exposure}
		}
	}
	return func(_ context.Context, agentID, operationID string) (bool, error) {
		meta, ok := known[operationID]
		if !ok || !operationGroupEnabled(cfg, meta.group) {
			return false, nil
		}
		if resolveAgent != nil {
			def, err := resolveAgent(agentID)
			if err != nil {
				return false, err
			}
			if meta.exposure == operation.ExposureAgent {
				if ceiling, restricted := def.ToolCeiling(principal.ClassOwner); restricted {
					if !slices.Contains(ceiling, operation.ToolName(operationID)) {
						return false, nil
					}
				}
			}
		}
		return true, nil
	}
}

func runDeterministicTrace(ctx context.Context, definition *auraagent.Definition, scriptedTurns []string, budget harness.ToolBudget) (eval.Trace, error) {
	return personaeval.WithEvalDB(ctx, principal.OwnerID, func(db *sql.DB) (eval.Trace, error) {
		sessions := turnstore.NewSessionService(db)
		eventsStore := turnstore.NewEventStore(db)
		evalModel := &personaEvalModel{}
		executor, err := newCaptureExecutor(sessions, evalModel, definition, budget)
		if err != nil {
			return eval.Trace{}, err
		}
		collected := make([]turn.Event, 0, len(scriptedTurns)*2)
		for i, text := range scriptedTurns {
			req := &turn.TurnRequest{
				TurnID:         fmt.Sprintf("capability-trace-%d", i+1),
				SessionID:      personaeval.SessionID,
				PrincipalID:    principal.OwnerID,
				PrincipalClass: principal.ClassOwner,
				Origin:         "cli",
				AgentID:        definition.ID,
				Parts:          []runtimeingress.InputPart{{Text: text}},
			}
			for ev, err := range executor.Execute(ctx, req) {
				if err != nil {
					return eval.Trace{}, err
				}
				if err := persistEvalEvent(ctx, eventsStore, req, &ev); err != nil {
					return eval.Trace{}, err
				}
				collected = append(collected, ev)
			}
		}
		return eval.Trace{
			Profile: definition.ID,
			Outcome: "completed",
			Events:  collected,
		}, nil
	})
}

func converseMetered(
	ctx context.Context,
	bm *behaviorModels,
	cfg *appconfig.Config,
	prices *usage.PriceRegistry,
	currency string,
	definition *auraagent.Definition,
	turns []string,
) ([]personaeval.Exchange, int64, error) {
	modelDefID := resolveModelDefID(cfg, definition.ModelRoute)
	now := time.Now().UTC()
	if err := requireModelPrice(prices, modelDefID, currency, now); err != nil {
		return nil, 0, err
	}
	var totalCost int64
	transcript, err := personaeval.WithEvalDB(ctx, principal.OwnerID, func(db *sql.DB) ([]personaeval.Exchange, error) {
		events := turnstore.NewEventStore(db)
		var attrPtr *usage.Attribution
		if attr, ok := usage.AttributionFromContext(ctx); ok {
			attrPtr = &attr
		}
		executor, err := bm.newExecutorWithAttribution(attrPtr, turnstore.NewSessionService(db), definition, modelDefID)
		if err != nil {
			return nil, err
		}
		runID := runtimeengine.NewTurnID()
		out := make([]personaeval.Exchange, 0, len(turns))
		for i, text := range turns {
			req := &turn.TurnRequest{
				TurnID:         fmt.Sprintf("capability-eval-live-%s-%d", runID, i+1),
				SessionID:      personaeval.SessionID,
				PrincipalID:    principal.OwnerID,
				PrincipalClass: principal.ClassOwner,
				Origin:         "cli",
				AgentID:        definition.ID,
				Parts:          []runtimeingress.InputPart{{Text: text}},
			}
			var produced []turn.Event
			for ev, err := range executor.Execute(ctx, req) {
				if err != nil {
					return nil, fmt.Errorf("capability eval turn %d: %w", i+1, err)
				}
				if err := persistEvalEvent(ctx, events, req, &ev); err != nil {
					return nil, err
				}
				evModelDefID := ev.ModelDefinitionID
				if evModelDefID == "" {
					evModelDefID = modelDefID
				}
				cost, err := priceEventUsage(prices, evModelDefID, currency, ev.ProviderUsage, now)
				if err != nil {
					return nil, err
				}
				totalCost += cost
				produced = append(produced, ev)
			}
			out = append(out, personaeval.Exchange{
				User:      text,
				Assistant: strings.Join(runtimeengine.DeliveryTexts(produced), "\n"),
			})
		}
		return out, nil
	})
	return transcript, totalCost, err
}

func judgeMetered(bm *behaviorModels, cfg *appconfig.Config, prices *usage.PriceRegistry, currency, route string) capabilityeval.Judge {
	return func(ctx context.Context, prompt string) (string, int64, error) {
		effectiveRoute := route
		if effectiveRoute == "" {
			effectiveRoute = "primary"
		}
		name, err := bm.route(effectiveRoute)
		if err != nil && effectiveRoute != "primary" {
			effectiveRoute = "primary"
			name, err = bm.route(effectiveRoute)
		}
		if err != nil {
			return "", 0, err
		}
		modelDefID := resolveModelDefIDForName(cfg, effectiveRoute, name)
		now := time.Now().UTC()
		if err := requireModelPrice(prices, modelDefID, currency, now); err != nil {
			return "", 0, err
		}
		src := bm.judgeSource()
		if src == nil {
			return "", 0, errors.New("judge model source is unavailable")
		}
		judgeModel, err := src.LLM(ctx, name)
		if err != nil {
			return "", 0, fmt.Errorf("resolve judge model %q: %w", name, err)
		}
		ctx = model.EnsureSessionID(ctx, "bg:eval-judge")
		var temperature float32
		var collected strings.Builder
		var totalCost int64
		for response, err := range judgeModel.GenerateContent(ctx, &aurallm.LLMRequest{
			Contents: []*aurallm.Content{{Role: aurallm.RoleUser, Parts: []*aurallm.Part{{Text: prompt}}}},
			Config:   &aurallm.GenerateContentConfig{Temperature: &temperature, MaxOutputTokens: judgeMaxOutputTokens},
		}, false) {
			if err != nil {
				return "", totalCost, err
			}
			if response == nil {
				continue
			}
			if response.UsageMetadata != nil {
				cost, err := priceMetadata(prices, modelDefID, currency, response.UsageMetadata, now)
				if err != nil {
					return "", totalCost, err
				}
				totalCost += cost
			}
			if response.Content == nil {
				continue
			}
			for _, part := range response.Content.Parts {
				if part == nil {
					continue
				}
				if collected.Len()+len(part.Text) > personaeval.JudgeMaxOutputBytes {
					return "", totalCost, errors.New("judge output exceeds the bound")
				}
				collected.WriteString(part.Text)
			}
		}
		return collected.String(), totalCost, nil
	}
}

func resolveModelDefIDForName(cfg *appconfig.Config, route, modelName string) string {
	if cfg != nil && modelName != "" {
		if _, ok := cfg.Models.Definitions[modelName]; ok {
			return modelName
		}
		if r, ok := cfg.ModelRoutes[route]; ok {
			for _, cand := range r.Candidates {
				if def, exists := cfg.Models.Definitions[cand]; exists && def.Model == modelName {
					return cand
				}
			}
		}
		for id := range cfg.Models.Definitions {
			if cfg.Models.Definitions[id].Model == modelName {
				return id
			}
		}
	}
	return resolveModelDefID(cfg, route)
}

func resolveModelDefID(cfg *appconfig.Config, route string) string {
	if cfg == nil {
		return "primary"
	}
	if defID, _, err := model.ResolveRouteTarget(cfg.Models, cfg.ModelRoutes, route); err == nil && defID != "" {
		return defID
	}
	if defID, _, ok := model.ResolveDefaultTarget(cfg.Models, cfg.ModelRoutes); ok && defID != "" {
		return defID
	}
	return "primary"
}

func requireModelPrice(prices *usage.PriceRegistry, modelDefID, currency string, at time.Time) error {
	if prices == nil {
		return fault.New(capabilityeval.ErrorCodeModelUnpriced, fmt.Sprintf("price registry unavailable for model %q", modelDefID))
	}
	price, err := prices.At(modelDefID, currency, at)
	if err != nil || price == nil {
		return fault.New(capabilityeval.ErrorCodeModelUnpriced, fmt.Sprintf("model %q has no price entry for currency %q", modelDefID, currency))
	}
	return nil
}

func priceEventUsage(prices *usage.PriceRegistry, modelDefID, currency string, raw json.RawMessage, at time.Time) (int64, error) {
	if len(raw) == 0 {
		return 0, nil
	}
	var meta aurallm.UsageMetadata
	if err := json.Unmarshal(raw, &meta); err != nil {
		return 0, fmt.Errorf("parse provider usage: %w", err)
	}
	return priceMetadata(prices, modelDefID, currency, &meta, at)
}

func priceMetadata(prices *usage.PriceRegistry, modelDefID, currency string, meta *aurallm.UsageMetadata, at time.Time) (int64, error) {
	if err := requireModelPrice(prices, modelDefID, currency, at); err != nil {
		return 0, err
	}
	if meta == nil {
		return 0, nil
	}
	price, err := prices.At(modelDefID, currency, at)
	if err != nil || price == nil {
		return 0, fault.New(capabilityeval.ErrorCodeModelUnpriced, fmt.Sprintf("model %q has no price entry for currency %q", modelDefID, currency))
	}
	return price.CostMicros(&usage.Usage{
		InputTokens:      int64(meta.PromptTokenCount),
		OutputTokens:     int64(meta.CandidatesTokenCount),
		CacheTokens:      int64(meta.CachedContentTokenCount),
		CacheWriteTokens: int64(meta.CacheCreationTokenCount),
		ReasoningTokens:  int64(meta.ThoughtsTokenCount),
	}), nil
}

const approvalCardReconcileInterval = time.Minute

type durableApprovalBridge struct {
	store                *durablesqlite.ApprovalCardStore
	discord              []*discord.Adapter
	telegram             []*telegram.Adapter
	registry             *auraagent.Registry
	access               *principal.Config
	events               turnstore.EventStore
	clock                durable.Clock
	logger               *slog.Logger
	closer               durable.ApprovalCardCloser
	resolver             durable.ApprovalResolver
	vault                secret.Screen
	httpEnabled          bool
	appEnabled           bool
	hub                  *turn.SessionHub
	push                 *appdevice.PushDispatcher
	notifier             *ownerNotifier
	onCardSessionChanged func(ctx context.Context, sessionID string)
}

func newDurableApprovalBridge(
	store *durablesqlite.ApprovalCardStore,
	approvers []approvalAdapter,
	registry *auraagent.Registry,
	accessCfg *principal.Config,
	events turnstore.EventStore,
	clock durable.Clock,
	logger *slog.Logger,
) *durableApprovalBridge {
	if clock == nil {
		clock = durable.RealClock()
	}
	if logger == nil {
		logger = slog.Default()
	}
	b := &durableApprovalBridge{
		store:    store,
		registry: registry,
		access:   accessCfg,
		events:   events,
		clock:    clock,
		logger:   logger,
	}
	for _, a := range approvers {
		switch typed := a.(type) {
		case *discord.Adapter:
			b.discord = append(b.discord, typed)
		case *telegram.Adapter:
			b.telegram = append(b.telegram, typed)
		}
	}
	return b
}

func (b *durableApprovalBridge) Store() durable.ApprovalCardStore {
	if b == nil {
		return nil
	}
	return b.store
}

func (b *durableApprovalBridge) Resolver() durable.ApprovalResolver {
	if b == nil {
		return nil
	}
	return b.resolver
}

func (b *durableApprovalBridge) BindResolver(resolver durable.ApprovalResolver) {
	if b == nil {
		return
	}
	b.resolver = resolver
	for _, a := range b.discord {
		a.SetDurableApproval(b.store, resolver)
	}
	for _, a := range b.telegram {
		a.SetDurableApproval(b.store, resolver)
	}
}

func effectiveApprovalRoute(origin turn.Origin, replyContext json.RawMessage, delegation *turn.DelegationContext) (turn.Origin, json.RawMessage) {
	if origin == turn.OriginChild && delegation != nil && delegation.ParentOrigin != "" {
		if len(delegation.ParentReplyCtx) > 0 {
			return delegation.ParentOrigin, delegation.ParentReplyCtx
		}
		return delegation.ParentOrigin, replyContext
	}
	return origin, replyContext
}

func (b *durableApprovalBridge) Reachable(_ string, origin turn.Origin, replyContext json.RawMessage, delegation *turn.DelegationContext) bool {
	if b == nil {
		return false
	}
	effOrigin, effReply := effectiveApprovalRoute(origin, replyContext, delegation)
	if b.appEnabled && (effOrigin == turn.OriginApp || effOrigin.OnChannel(string(turn.OriginApp))) {
		return true
	}
	if b.httpEnabled && effOrigin == turn.Origin(principal.ChannelHTTP) {
		return true
	}
	if a := b.pickDiscord(effOrigin, effReply, principal.ClassOwner); a != nil {
		return true
	}
	if a := b.pickTelegram(effOrigin, effReply, principal.ClassOwner); a != nil {
		return true
	}
	return b.appEnabled
}

func (b *durableApprovalBridge) FullViewLimit(_ string, origin turn.Origin, replyContext json.RawMessage, delegation *turn.DelegationContext) int {
	if b == nil {
		return 0
	}
	effOrigin, effReply := effectiveApprovalRoute(origin, replyContext, delegation)
	if b.appEnabled && (effOrigin == turn.OriginApp || effOrigin.OnChannel(string(turn.OriginApp))) {
		return tools.ApprovalFullViewLimit
	}
	if b.httpEnabled && effOrigin == turn.Origin(principal.ChannelHTTP) {
		return tools.ApprovalFullViewLimit
	}
	if strings.HasPrefix(string(effOrigin), "discord:") {
		if a := b.pickDiscord(effOrigin, effReply, principal.ClassOwner); a != nil {
			return a.OwnerFullViewLimit()
		}
	}
	if strings.HasPrefix(string(effOrigin), "telegram:") {
		if a := b.pickTelegram(effOrigin, effReply, principal.ClassOwner); a != nil {
			return a.OwnerFullViewLimit()
		}
	}
	if a := b.pickDiscord(effOrigin, effReply, principal.ClassOwner); a != nil {
		return a.OwnerFullViewLimit()
	}
	if a := b.pickTelegram(effOrigin, effReply, principal.ClassOwner); a != nil {
		return a.OwnerFullViewLimit()
	}
	if b.appEnabled {
		return tools.ApprovalFullViewLimit
	}
	return 0
}

func (b *durableApprovalBridge) ApprovalTimeout(agentID string) time.Duration {
	var accessTTL time.Duration
	if b != nil && b.access != nil {
		accessTTL = time.Duration(b.access.ApprovalTimeout)
	}
	var personaTTL time.Duration
	if b != nil && b.registry != nil && agentID != "" {
		if def, ok := b.registry.Lookup(agentID); ok {
			personaTTL = def.ApprovalTimeout
		}
	}
	return approval.OwnerTimeout(personaTTL, accessTTL)
}

func (b *durableApprovalBridge) OpenCard(ctx context.Context, req *toolbroker.DurableApprovalOpenRequest) (toolbroker.DurableApprovalOpenResult, error) {
	if b == nil || b.store == nil || req == nil {
		return toolbroker.DurableApprovalOpenResult{}, fault.New(toolbroker.ResultPolicyDenied, "durable approval bridge is not configured")
	}
	if existing, found, err := b.store.GetCardByApprovalID(ctx, req.ApprovalID); err == nil && found && existing.State != durable.ApprovalCardStateOpening {
		return toolbroker.DurableApprovalOpenResult{
			TokenID:    existing.TokenID,
			ApprovalID: existing.ApprovalID,
			SignalName: existing.SignalName,
			OpenedAt:   existing.CreatedAt,
			ExpiresAt:  existing.ExpiresAt,
		}, nil
	}
	tokenID, err := approval.NewDurableTokenID()
	if err != nil {
		return toolbroker.DurableApprovalOpenResult{}, err
	}

	var delegation *turn.DelegationContext
	if req.Prompt != nil {
		delegation = req.Prompt.Delegation
	}
	effOrigin, effReply := effectiveApprovalRoute(req.Origin, req.ReplyContext, delegation)
	routedReq := *req
	routedReq.Origin = effOrigin
	routedReq.ReplyContext = effReply

	var card *durable.ApprovalCard
	switch {
	case b.appEnabled && (effOrigin == turn.OriginApp || effOrigin.OnChannel(string(turn.OriginApp))):
		card, err = b.openAppApprovalCard(ctx, &routedReq, req.Origin, tokenID)
	case b.httpEnabled && effOrigin == turn.Origin(principal.ChannelHTTP):
		card, err = b.openHTTPApprovalCard(ctx, &routedReq, req.Origin, tokenID)
	case strings.HasPrefix(string(effOrigin), "discord:"):
		if a := b.pickDiscord(effOrigin, effReply, req.RequesterClass); a != nil {
			card, err = a.OpenDurableApprovalCard(ctx, &routedReq, tokenID)
		} else if a := b.pickTelegram(effOrigin, effReply, req.RequesterClass); a != nil {
			card, err = a.OpenDurableApprovalCard(ctx, &routedReq, tokenID)
		} else if b.appEnabled {
			card, err = b.openAppApprovalCard(ctx, &routedReq, req.Origin, tokenID)
		}
	case strings.HasPrefix(string(effOrigin), "telegram:"):
		if a := b.pickTelegram(effOrigin, effReply, req.RequesterClass); a != nil {
			card, err = a.OpenDurableApprovalCard(ctx, &routedReq, tokenID)
		} else if a := b.pickDiscord(effOrigin, effReply, req.RequesterClass); a != nil {
			card, err = a.OpenDurableApprovalCard(ctx, &routedReq, tokenID)
		} else if b.appEnabled {
			card, err = b.openAppApprovalCard(ctx, &routedReq, req.Origin, tokenID)
		}
	default:
		if a := b.pickDiscord(effOrigin, effReply, req.RequesterClass); a != nil {
			card, err = a.OpenDurableApprovalCard(ctx, &routedReq, tokenID)
		} else if a := b.pickTelegram(effOrigin, effReply, req.RequesterClass); a != nil {
			card, err = a.OpenDurableApprovalCard(ctx, &routedReq, tokenID)
		} else if b.appEnabled {
			card, err = b.openAppApprovalCard(ctx, &routedReq, req.Origin, tokenID)
		} else if b.httpEnabled && effOrigin == turn.Origin(principal.ChannelHTTP) {
			card, err = b.openHTTPApprovalCard(ctx, &routedReq, req.Origin, tokenID)
		}
	}
	if err != nil {
		return toolbroker.DurableApprovalOpenResult{}, err
	}
	if card == nil {
		return toolbroker.DurableApprovalOpenResult{}, fault.New(toolbroker.ResultUntrustedInputNoApprover, "no durable approval channel is available")
	}
	b.recordAndFanoutOpenedCard(ctx, card, shouldFanoutApprovalSiblings(effOrigin))
	return toolbroker.DurableApprovalOpenResult{
		TokenID:    card.TokenID,
		ApprovalID: card.ApprovalID,
		SignalName: card.SignalName,
		OpenedAt:   card.CreatedAt,
		ExpiresAt:  card.ExpiresAt,
	}, nil
}

func (b *durableApprovalBridge) NotifyExternalCardOpened(ctx context.Context, card *durable.ApprovalCard) {
	if b == nil || card == nil {
		return
	}
	b.recordAndFanoutOpenedCard(ctx, card, true)
}

func shouldFanoutApprovalSiblings(origin turn.Origin) bool {
	if origin == turn.OriginApp || origin.OnChannel(string(turn.OriginApp)) {
		return false
	}
	return !origin.OnChannel("telegram") && !origin.OnChannel("discord")
}

func shouldFanoutClarificationSiblings(channel string) bool {
	switch channel {
	case durable.ClarificationChannelTelegram, durable.ClarificationChannelDiscord, durable.ClarificationChannelApp:
		return false
	default:
		return true
	}
}

func (b *durableApprovalBridge) recordAndFanoutOpenedCard(ctx context.Context, card *durable.ApprovalCard, fanoutChatSiblings bool) {
	if b == nil || b.store == nil || card == nil {
		return
	}
	now := b.clock.Now().UTC()
	if card.DeliveryMessageID != "" {
		_ = b.store.UpsertDelivery(ctx, &durable.ApprovalDelivery{
			ID:          "primary:" + card.TokenID,
			TokenID:     card.TokenID,
			Surface:     card.Channel,
			AccountName: card.AccountName,
			OwnerActor:  card.OwnerActor,
			ScopeA:      card.ScopeA,
			ScopeB:      card.ScopeB,
			MessageID:   card.DeliveryMessageID,
			CreatedAt:   now,
		})
	}
	if b.appEnabled {
		_ = b.store.UpsertDelivery(ctx, &durable.ApprovalDelivery{
			ID:         "app:" + card.TokenID,
			TokenID:    card.TokenID,
			Surface:    durable.ApprovalChannelApp,
			OwnerActor: principal.OwnerID,
			CreatedAt:  now,
		})
	}
	if fanoutChatSiblings {
		for _, a := range b.discord {
			if card.Channel == durable.ApprovalChannelDiscord && card.AccountName == a.AccountName() {
				continue
			}
			if del, sErr := a.OpenSiblingApprovalCard(ctx, card); sErr == nil && del != nil {
				_ = b.store.UpsertDelivery(ctx, del)
			}
		}
		for _, a := range b.telegram {
			if card.Channel == durable.ApprovalChannelTelegram && card.AccountName == a.AccountName() {
				continue
			}
			if del, sErr := a.OpenSiblingApprovalCard(ctx, card); sErr == nil && del != nil {
				_ = b.store.UpsertDelivery(ctx, del)
			}
		}
	}
	if b.hub != nil {
		var pairingRaw json.RawMessage
		if card.PairingPayloadJSON != "" {
			pairingRaw = json.RawMessage(card.PairingPayloadJSON)
		}
		fullViewRequired := card.FullArgumentsText != nil
		var askRaw json.RawMessage
		if card.AskJSON != "" && json.Valid([]byte(card.AskJSON)) {
			askRaw = json.RawMessage(card.AskJSON)
		} else if card.PairingPayloadJSON == "" {
			fallback := ask.Fallback(card.ToolName, card.CardText, card.TaintSource != "")
			if fallback.DetailTruncated {
				fullViewRequired = true
			}
			if encoded, mErr := json.Marshal(fallback); mErr == nil {
				askRaw = encoded
			}
		}
		raw, err := json.Marshal(struct {
			TokenID          string          `json:"token_id"`
			ApprovalID       string          `json:"approval_id"`
			Kind             string          `json:"kind"`
			ToolName         string          `json:"tool_name"`
			ArgumentsDigest  string          `json:"arguments_digest"`
			UnlockRequired   bool            `json:"unlock_required"`
			FullViewRequired bool            `json:"full_view_required,omitempty"`
			Ask              json.RawMessage `json:"ask,omitempty"`
			Pairing          json.RawMessage `json:"pairing,omitempty"`
			ExpiresAt        string          `json:"expires_at"`
		}{
			TokenID:          card.TokenID,
			ApprovalID:       card.ApprovalID,
			Kind:             card.EffectiveKind(),
			ToolName:         card.ToolName,
			ArgumentsDigest:  card.ArgumentsDigest,
			UnlockRequired:   card.RequiresAppUnlock(),
			FullViewRequired: fullViewRequired,
			Ask:              askRaw,
			Pairing:          pairingRaw,
			ExpiresAt:        card.ExpiresAt.UTC().Format(time.RFC3339Nano),
		})
		if err == nil {
			b.hub.Publish(principal.OwnerID, &turn.HubFrame{
				Stream:    turn.HubStreamApproval,
				Type:      "approval.opened",
				SessionID: card.SessionID,
				TurnID:    card.TurnID,
				Payload:   raw,
			})
		}
	}
	if b.notifier != nil {
		_ = b.notifier.NotifyApprovalCard(ctx, card, "")
	} else if b.push != nil {
		_ = b.push.EnqueueForOwner(ctx, principal.OwnerID, appdevice.PushEventApproval, card.TokenID, appdevice.PushPriorityUrgent, "")
	}
	if b.onCardSessionChanged != nil && strings.TrimSpace(card.SessionID) != "" {
		b.onCardSessionChanged(ctx, card.SessionID)
	}
}

func (b *durableApprovalBridge) openAppApprovalCard(ctx context.Context, req *toolbroker.DurableApprovalOpenRequest, sourceOrigin turn.Origin, tokenID string) (*durable.ApprovalCard, error) {
	return b.openDirectApprovalCard(ctx, req, sourceOrigin, tokenID, durable.ApprovalChannelApp, "", false)
}

func (b *durableApprovalBridge) openHTTPApprovalCard(ctx context.Context, req *toolbroker.DurableApprovalOpenRequest, sourceOrigin turn.Origin, tokenID string) (*durable.ApprovalCard, error) {
	return b.openDirectApprovalCard(ctx, req, sourceOrigin, tokenID, durable.ApprovalChannelHTTP, principal.ChannelHTTP, true)
}

func (b *durableApprovalBridge) openDirectApprovalCard(ctx context.Context, req *toolbroker.DurableApprovalOpenRequest, sourceOrigin turn.Origin, tokenID, channel, accountName string, deliveryClosed bool) (*durable.ApprovalCard, error) {
	if req == nil || req.Prompt == nil {
		return nil, fault.New(toolbroker.ResultPolicyDenied, "durable approval prompt is required")
	}
	p := req.Prompt
	if _, matched := secret.MatchSensitive(p.Arguments, b.vault); matched {
		return nil, fault.New(toolbroker.ResultPolicyDenied, "approval arguments contain a sensitive secret")
	}
	if _, matched := secret.MatchSensitive(p.FullArguments, b.vault); matched {
		return nil, fault.New(toolbroker.ResultPolicyDenied, "approval full arguments contain a sensitive secret")
	}
	var fullArgs *string
	if p.FullViewRequired && p.FullArguments != "" {
		if len(p.FullArguments) > durable.MaxApprovalFullArgumentsBytes {
			return nil, fault.New(toolbroker.ResultPolicyDenied, "full arguments exceed approval full-view limit")
		}
		v := p.FullArguments
		fullArgs = &v
	}
	cardText := p.Arguments
	if cardText == "" {
		cardText = p.ToolName
	}
	if p.Delegation != nil {
		var prefix []string
		specName := cmp.Or(strings.TrimSpace(p.Delegation.SpecialistName), strings.TrimSpace(p.Delegation.SpecialistAgentID))
		specID := strings.TrimSpace(p.Delegation.SpecialistAgentID)
		if specName != "" {
			if specID != "" && specID != specName {
				prefix = append(prefix, "Specialist: "+tools.EscapeDisplayText(specName)+" ("+tools.EscapeDisplayText(specID)+")")
			} else {
				prefix = append(prefix, "Specialist: "+tools.EscapeDisplayText(specName))
			}
		}
		if summary := strings.TrimSpace(p.Delegation.TaskSummary); summary != "" {
			label := "Delegated task"
			if childID := strings.TrimSpace(p.Delegation.ChildID); childID != "" {
				label += " (" + tools.EscapeDisplayText(childID) + ")"
			}
			prefix = append(prefix, label+": "+tools.EscapeDisplayText(summary))
		}
		if len(prefix) > 0 {
			cardText = strings.Join(prefix, "\n") + "\n" + cardText
		}
		if _, matched := secret.MatchSensitive(cardText, b.vault); matched {
			return nil, fault.New(toolbroker.ResultPolicyDenied, "approval card contains a sensitive secret")
		}
	}
	var standingTTL time.Duration
	standingEligible := req.RequesterClass == principal.ClassTrusted &&
		p.StandingGrantAllowed &&
		sourceOrigin != turn.OriginChild &&
		p.ReasonCode != policyapproval.ReasonUntrustedInput &&
		p.ReasonCode != policyapproval.ReasonUntrustedTrustGrant &&
		p.ScopedGrantKey == ""
	if standingEligible && b.access != nil {
		standingTTL = time.Duration(b.access.StandingGrantTTL)
	}
	var assessmentJSON string
	if p.ReviewerAssessment != nil {
		if encoded, mErr := json.Marshal(p.ReviewerAssessment); mErr == nil {
			assessmentJSON = string(encoded)
		}
	}
	cardKind := durable.ApprovalKindTurn
	standingAllowed := standingEligible && standingTTL > 0
	scopedGrantKey := p.ScopedGrantKey
	scopedGrantLabel := p.ScopedGrantLabel
	freshApproval := p.FreshApproval
	if p.ActionCategory == string(tools.ActionCategoryPurchase) {
		cardKind = durable.ApprovalKindPurchase
		standingAllowed = false
		standingTTL = 0
		scopedGrantKey = ""
		scopedGrantLabel = ""
		freshApproval = true
	}
	var askJSON string
	if p.Ask != nil {
		askCopy := p.Ask.Clone()
		if !standingAllowed {
			askCopy.Every = ""
		}
		encoded, mErr := json.Marshal(askCopy)
		if mErr != nil {
			return nil, fault.New(toolbroker.ResultPolicyDenied, "approval card ask payload could not be encoded")
		}
		if len(encoded) > durable.MaxApprovalAskJSONBytes {
			return nil, fault.New(toolbroker.ResultPolicyDenied, "approval card ask payload exceeds size limit")
		}
		if _, matched := secret.MatchSensitive(string(encoded), b.vault); matched {
			return nil, fault.New(toolbroker.ResultPolicyDenied, "approval card ask payload contains a sensitive secret")
		}
		askJSON = string(encoded)
	}
	card := &durable.ApprovalCard{
		TokenID:                tokenID,
		ApprovalID:             req.ApprovalID,
		Kind:                   cardKind,
		RunKey:                 req.RunKey,
		SignalName:             req.SignalName,
		SessionID:              p.SessionID,
		TurnID:                 p.TurnID,
		ToolName:               p.ToolName,
		ToolVersion:            p.ToolVersion,
		ArgumentsDigest:        p.ArgumentsDigest,
		PreviewDigest:          p.PreviewDigest,
		Requester:              p.PrincipalID,
		RequesterClass:         string(req.RequesterClass),
		PersonaID:              req.AgentID,
		Channel:                channel,
		AccountName:            accountName,
		OwnerActor:             principal.OwnerID,
		DeliveryClosed:         deliveryClosed,
		CardText:               cardText,
		FullArgumentsText:      fullArgs,
		ReasonCode:             p.ReasonCode,
		RiskClass:              p.RiskClass,
		FreshApproval:          freshApproval,
		TaintSource:            p.TaintSource,
		StandingAllowed:        standingAllowed,
		StandingTTL:            standingTTL,
		ScopedGrantKey:         scopedGrantKey,
		ScopedGrantLabel:       scopedGrantLabel,
		State:                  durable.ApprovalCardStatePending,
		ReviewerAssessmentJSON: assessmentJSON,
		PurchasePayloadJSON:    p.PurchasePayloadJSON,
		AskJSON:                askJSON,
		CreatedAt:              req.OpenedAt.UTC(),
		ExpiresAt:              req.ExpiresAt.UTC(),
	}
	if err := b.store.CreateCard(ctx, card); err != nil {
		existing, found, getErr := b.store.GetCardByApprovalID(ctx, req.ApprovalID)
		if getErr != nil {
			return nil, getErr
		}
		if found {
			return existing, nil
		}
		return nil, err
	}
	return card, nil
}

func (b *durableApprovalBridge) ExpireCard(ctx context.Context, tokenID string, now time.Time) error {
	if b == nil || b.store == nil {
		return errors.New("durable approval bridge is not initialized")
	}
	transitioned, card, err := b.store.TransitionCardTerminal(ctx, tokenID, durable.ApprovalCardStateExpired, now)
	if err != nil || !transitioned || card == nil {
		return err
	}
	if card != nil {
		if closeErr := b.CloseCard(ctx, card); closeErr == nil {
			_ = b.store.MarkDeliveryClosed(ctx, card.TokenID)
		}
	}
	return nil
}

func (b *durableApprovalBridge) CancelCard(ctx context.Context, tokenID string, now time.Time) error {
	if b == nil || b.store == nil {
		return errors.New("durable approval bridge is not initialized")
	}
	transitioned, card, err := b.store.TransitionCardTerminal(ctx, tokenID, durable.ApprovalCardStateCancelled, now)
	if err != nil || !transitioned || card == nil {
		return err
	}
	if closeErr := b.CloseCard(ctx, card); closeErr == nil {
		_ = b.store.MarkDeliveryClosed(ctx, card.TokenID)
	}
	return nil
}

func (b *durableApprovalBridge) EmitApprovalRequired(ctx context.Context, req *toolbroker.DurableApprovalOpenRequest, open *toolbroker.DurableApprovalOpenResult) error {
	if b == nil {
		return errors.New("durable approval bridge is not initialized")
	}
	if b.events == nil || req == nil || req.Prompt == nil || open == nil {
		return nil
	}
	payload, err := json.Marshal(struct {
		TokenID         string `json:"token_id"`
		ApprovalID      string `json:"approval_id"`
		ToolName        string `json:"tool_name"`
		ArgumentsDigest string `json:"arguments_digest"`
		ExpiresAt       string `json:"expires_at"`
	}{
		TokenID:         open.TokenID,
		ApprovalID:      open.ApprovalID,
		ToolName:        req.Prompt.ToolName,
		ArgumentsDigest: req.Prompt.ArgumentsDigest,
		ExpiresAt:       open.ExpiresAt.UTC().Format(time.RFC3339Nano),
	})
	if err != nil {
		return err
	}
	eventID := req.Prompt.TurnID + "-" + open.SignalName
	seq, _, err := b.events.UpsertEvent(ctx, &turn.Event{
		ID:            eventID,
		SessionID:     req.Prompt.SessionID,
		TurnID:        req.Prompt.TurnID,
		InvocationID:  eventID,
		Author:        req.Prompt.PrincipalID,
		Kind:          turn.EventKindApprovalRequired,
		SchemaVersion: 1,
		Payload:       payload,
		CreatedAt:     open.OpenedAt.UTC(),
	})
	if err == nil && b.hub != nil {
		b.hub.Publish(principal.OwnerID, &turn.HubFrame{
			Stream:     turn.HubStreamChat,
			Type:       turn.EventKindApprovalRequired,
			SessionID:  req.Prompt.SessionID,
			SessionSeq: seq,
			TurnID:     req.Prompt.TurnID,
			Payload:    payload,
		})
	}
	return err
}

func (b *durableApprovalBridge) CloseCard(ctx context.Context, card *durable.ApprovalCard) error {
	if b == nil {
		return errors.New("durable approval bridge is not initialized")
	}
	if card == nil {
		return nil
	}
	if b.notifier != nil {
		_ = b.notifier.ResolveRef(ctx, principal.OwnerID, appdevice.PushEventApproval, card.TokenID)
	} else if b.push != nil {
		_ = b.push.ResolveByRef(ctx, principal.OwnerID, appdevice.PushEventApproval, card.TokenID)
	}
	if b.onCardSessionChanged != nil && strings.TrimSpace(card.SessionID) != "" {
		b.onCardSessionChanged(ctx, card.SessionID)
	}
	if b.hub != nil {
		raw, err := json.Marshal(struct {
			TokenID             string `json:"token_id"`
			State               string `json:"state"`
			Decision            string `json:"decision,omitempty"`
			ResolvedSurface     string `json:"resolved_surface,omitempty"`
			ResolvedDeviceLabel string `json:"resolved_device_label,omitempty"`
			ResolvedAt          string `json:"resolved_at,omitempty"`
		}{
			TokenID:             card.TokenID,
			State:               card.State,
			Decision:            card.Decision,
			ResolvedSurface:     card.ResolvedSurface,
			ResolvedDeviceLabel: card.ResolvedDeviceLabel,
			ResolvedAt:          card.ResolvedAt.UTC().Format(time.RFC3339Nano),
		})
		if err == nil {
			b.hub.Publish(principal.OwnerID, &turn.HubFrame{
				Stream:    turn.HubStreamApproval,
				Type:      "approval.settled",
				SessionID: card.SessionID,
				TurnID:    card.TurnID,
				Payload:   raw,
			})
		}
	}
	if b.closer != nil {
		return b.closer.CloseCard(ctx, card)
	}
	var closeErrs []error
	closedPrimary := false
	if b.store != nil {
		deliveries, err := b.store.ListUnclosedDeliveries(ctx, card.TokenID)
		if err == nil {
			now := b.clock.Now().UTC()
			for i := range deliveries {
				d := &deliveries[i]
				switch d.Surface {
				case durable.ApprovalChannelApp, durable.ApprovalChannelHTTP:
					_ = b.store.MarkDeliveryRowClosed(ctx, d.ID, now)
				case durable.ApprovalChannelDiscord:
					if d.MessageID == "" {
						_ = b.store.MarkDeliveryRowClosed(ctx, d.ID, now)
						continue
					}
					cp := *card
					cp.AccountName = d.AccountName
					cp.DeliveryChannel = cmp.Or(d.ScopeB, card.DeliveryChannel)
					cp.DeliveryMessageID = d.MessageID
					if d.Surface != card.Channel {
						cp.IsDocument = false
						cp.CardEntitiesJSON = ""
					}
					if cErr := b.closeDiscordCard(ctx, &cp); cErr != nil {
						closeErrs = append(closeErrs, cErr)
					} else {
						_ = b.store.MarkDeliveryRowClosed(ctx, d.ID, now)
						if d.MessageID == card.DeliveryMessageID {
							closedPrimary = true
						}
					}
				case durable.ApprovalChannelTelegram:
					if d.MessageID == "" {
						_ = b.store.MarkDeliveryRowClosed(ctx, d.ID, now)
						continue
					}
					cp := *card
					cp.AccountName = d.AccountName
					cp.DeliveryChannel = cmp.Or(d.ScopeA, card.DeliveryChannel)
					cp.DeliveryMessageID = d.MessageID
					if d.Surface != card.Channel {
						cp.IsDocument = false
						cp.CardEntitiesJSON = ""
					}
					if cErr := b.closeTelegramCard(ctx, &cp); cErr != nil {
						closeErrs = append(closeErrs, cErr)
					} else {
						_ = b.store.MarkDeliveryRowClosed(ctx, d.ID, now)
						if d.MessageID == card.DeliveryMessageID {
							closedPrimary = true
						}
					}
				}
			}
		}
	}
	if !closedPrimary && card.DeliveryMessageID != "" {
		switch card.Channel {
		case durable.ApprovalChannelDiscord:
			if cErr := b.closeDiscordCard(ctx, card); cErr != nil {
				closeErrs = append(closeErrs, cErr)
			}
		case durable.ApprovalChannelTelegram:
			if cErr := b.closeTelegramCard(ctx, card); cErr != nil {
				closeErrs = append(closeErrs, cErr)
			}
		}
	}
	return errors.Join(closeErrs...)
}

func (b *durableApprovalBridge) closeDiscordCard(ctx context.Context, card *durable.ApprovalCard) error {
	for _, a := range b.discord {
		if a.AccountName() == card.AccountName {
			return a.CloseDurableApprovalCard(ctx, card)
		}
	}
	return fault.New(ErrorCodeInvalidArgument, "no approval adapter loaded for discord:"+card.AccountName)
}

func (b *durableApprovalBridge) closeTelegramCard(ctx context.Context, card *durable.ApprovalCard) error {
	for _, a := range b.telegram {
		if a.AccountName() == card.AccountName {
			return a.CloseDurableApprovalCard(ctx, card)
		}
	}
	return fault.New(ErrorCodeInvalidArgument, "no approval adapter loaded for telegram:"+card.AccountName)
}

func (b *durableApprovalBridge) ReconcileOnce(ctx context.Context) (orphansClosed, unclosedClosed int, err error) {
	if b == nil || b.store == nil {
		return 0, 0, errors.New("durable approval bridge is not initialized")
	}
	now := b.clock.Now().UTC()
	orphans, err := b.store.ListOrphanedOpenCards(ctx, now, 100)
	if err != nil {
		return 0, 0, err
	}
	for i := range orphans {
		if ctx.Err() != nil {
			return orphansClosed, unclosedClosed, ctx.Err()
		}
		card := &orphans[i]
		state := durable.ApprovalCardStateCancelled
		if !now.Before(card.ExpiresAt) {
			state = durable.ApprovalCardStateExpired
		}
		var transitioned bool
		var updated *durable.ApprovalCard
		var tErr error
		viaResolver := false
		if res, ok := b.resolver.(*durablesqlite.ApprovalResolver); ok && res != nil {
			viaResolver = true
			transitioned, updated, tErr = res.ExpireOrCancel(ctx, card.TokenID, state, now)
		} else {
			transitioned, updated, tErr = b.store.TransitionCardTerminal(ctx, card.TokenID, state, now)
		}
		if tErr != nil {
			b.logger.WarnContext(ctx, "durable approval orphan transition failed", "component", "durable_approval", "token_id", card.TokenID, "error", tErr)
			continue
		}
		if transitioned && updated != nil {
			orphansClosed++
			if !viaResolver {
				if closeErr := b.CloseCard(ctx, updated); closeErr == nil {
					_ = b.store.MarkDeliveryClosed(ctx, updated.TokenID)
				}
			}
		}
	}

	unclosed, err := b.store.ListUnclosedTerminalCards(ctx, 100)
	if err != nil {
		return orphansClosed, 0, err
	}
	for i := range unclosed {
		if ctx.Err() != nil {
			return orphansClosed, unclosedClosed, ctx.Err()
		}
		card := &unclosed[i]
		if closeErr := b.CloseCard(ctx, card); closeErr == nil {
			if markErr := b.store.MarkDeliveryClosed(ctx, card.TokenID); markErr == nil {
				unclosedClosed++
			}
		}
	}
	return orphansClosed, unclosedClosed, nil
}

func (b *durableApprovalBridge) RunReconciler(ctx context.Context) {
	if b == nil || b.store == nil {
		return
	}
	if _, _, err := b.ReconcileOnce(ctx); err != nil {
		b.logger.WarnContext(ctx, "durable approval initial reconcile failed", "component", "durable_approval", "error", err)
	}
	ticker := time.NewTicker(approvalCardReconcileInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, _, err := b.ReconcileOnce(ctx); err != nil {
				b.logger.WarnContext(ctx, "durable approval periodic reconcile failed", "component", "durable_approval", "error", err)
			}
		}
	}
}

func (b *durableApprovalBridge) pickDiscord(origin turn.Origin, replyContext json.RawMessage, class principal.Class) *discord.Adapter {
	accountName := strings.TrimPrefix(string(origin), "discord:")
	if strings.HasPrefix(string(origin), "discord:") {
		for _, a := range b.discord {
			if a.AccountName() == accountName && a.CanOpenDurableApproval(origin, replyContext, class) {
				return a
			}
		}
	}
	for _, a := range b.discord {
		if a.HasOwnerApprovalRoute() {
			return a
		}
	}
	return nil
}

func (b *durableApprovalBridge) pickTelegram(origin turn.Origin, replyContext json.RawMessage, class principal.Class) *telegram.Adapter {
	accountName := strings.TrimPrefix(string(origin), "telegram:")
	if strings.HasPrefix(string(origin), "telegram:") {
		for _, a := range b.telegram {
			if a.AccountName() == accountName && a.CanOpenDurableApproval(origin, replyContext, class) {
				return a
			}
		}
	}
	for _, a := range b.telegram {
		if a.HasOwnerApprovalRoute() {
			return a
		}
	}
	return nil
}

type durableStandingGrantAdapter struct {
	recorder *principal.StandingGrantRecorder
}

func (a *durableStandingGrantAdapter) RecordStandingGrant(ctx context.Context, req *durable.StandingGrantRecordRequest) error {
	if a == nil || a.recorder == nil || req == nil {
		return fault.New(ErrorCodeInvalidArgument, "standing grant recorder is not configured")
	}
	return a.recorder.RecordStandingGrant(ctx, &principal.StandingGrantRequest{
		PrincipalID: req.Principal,
		AgentID:     req.AgentID,
		ToolName:    req.ToolName,
		OwnerID:     req.OwnerID,
		TTL:         req.TTL,
	})
}

type durableScopedGrantAdapter struct {
	store *shellexec.AllowStore
	now   func() time.Time
}

func (a *durableScopedGrantAdapter) RecordScopedGrant(ctx context.Context, req durable.ScopedGrantRecordRequest) error {
	if a == nil || a.store == nil || req.Card == nil {
		return fault.New(ErrorCodeInvalidArgument, "scoped grant recorder is not configured")
	}
	now := time.Now
	if a.now != nil {
		now = a.now
	}
	ownerID := req.Card.OwnerActor
	if req.Card.Channel != "" && ownerID != "" && !strings.Contains(ownerID, ":") {
		ownerID = principal.Namespaced(req.Card.Channel, ownerID)
	}
	return a.store.RecordScopedGrant(ctx, req.Card.ToolName, req.Card.ScopedGrantKey, ownerID, now())
}

const clarificationReconcileInterval = 30 * time.Second

type clarificationChannelAdapter interface {
	ChannelName() string
	SetClarification(store durable.ClarificationStore, resolver durable.ClarificationResolver)
	OpenPrompt(ctx context.Context, rec *durable.PendingClarification) (deliveryChannel, deliveryMessageID string, err error)
	EditPrompt(ctx context.Context, rec *durable.PendingClarification) error
	ClosePrompt(ctx context.Context, rec *durable.PendingClarification) error
}

type siblingClarificationOpener interface {
	OpenSiblingPrompt(ctx context.Context, rec *durable.PendingClarification) (*durable.ClarificationDelivery, error)
}

var (
	_ clarificationChannelAdapter = (*telegram.Adapter)(nil)
	_ clarificationChannelAdapter = (*discord.Adapter)(nil)
	_ siblingClarificationOpener  = (*telegram.Adapter)(nil)
	_ siblingClarificationOpener  = (*discord.Adapter)(nil)
)

type durableClarificationBridge struct {
	adapters   map[string]clarificationChannelAdapter
	store      durable.ClarificationStore
	appEnabled bool
	hub        *turn.SessionHub
	push       *appdevice.PushDispatcher
	notifier   *ownerNotifier
}

func newDurableClarificationBridge(channels []runtimechannelhost.ChannelPort) *durableClarificationBridge {
	adapters := make(map[string]clarificationChannelAdapter)
	for _, ch := range channels {
		if a, ok := ch.(clarificationChannelAdapter); ok {
			adapters[a.ChannelName()] = a
		}
	}
	return &durableClarificationBridge{adapters: adapters}
}

func (b *durableClarificationBridge) bind(store durable.ClarificationStore, resolver durable.ClarificationResolver) {
	if b == nil {
		return
	}
	b.store = store
	for _, a := range b.adapters {
		a.SetClarification(store, resolver)
	}
}

func (b *durableClarificationBridge) lookup(rec *durable.PendingClarification) (clarificationChannelAdapter, bool) {
	if b == nil || rec == nil {
		return nil, false
	}
	key := rec.Channel + ":" + rec.AccountName
	a, ok := b.adapters[key]
	return a, ok
}

func (b *durableClarificationBridge) OpenPrompt(ctx context.Context, rec *durable.PendingClarification) (deliveryChannel, deliveryMessageID string, err error) {
	if rec != nil && rec.Channel == durable.ClarificationChannelApp {
		b.fanoutClarificationOpened(ctx, rec, "")
		return durable.ClarificationChannelApp, "", nil
	}
	a, ok := b.lookup(rec)
	if !ok {
		return "", "", fault.New(clarify.ErrorCodeUnavailable, fmt.Sprintf("clarification channel %s:%s is not loaded", rec.Channel, rec.AccountName))
	}
	ch, msgID, err := a.OpenPrompt(ctx, rec)
	if err == nil {
		b.fanoutClarificationOpened(ctx, rec, msgID)
	}
	return ch, msgID, err
}

func (b *durableClarificationBridge) fanoutClarificationOpened(ctx context.Context, rec *durable.PendingClarification, primaryMsgID string) {
	if b == nil || rec == nil {
		return
	}
	now := time.Now().UTC()
	if b.store != nil {
		if primaryMsgID != "" {
			_ = b.store.UpsertDelivery(ctx, &durable.ClarificationDelivery{
				ID:          "primary:" + rec.TokenID,
				TokenID:     rec.TokenID,
				Surface:     rec.Channel,
				AccountName: rec.AccountName,
				OwnerActor:  rec.OwnerActor,
				ScopeA:      rec.ScopeA,
				ScopeB:      rec.ScopeB,
				MessageID:   primaryMsgID,
				CreatedAt:   now,
			})
		}
		if b.appEnabled {
			_ = b.store.UpsertDelivery(ctx, &durable.ClarificationDelivery{
				ID:         "app:" + rec.TokenID,
				TokenID:    rec.TokenID,
				Surface:    durable.ClarificationChannelApp,
				OwnerActor: principal.OwnerID,
				CreatedAt:  now,
			})
		}
		if shouldFanoutClarificationSiblings(rec.Channel) {
			primaryKey := rec.Channel + ":" + rec.AccountName
			for key, a := range b.adapters {
				if key == primaryKey {
					continue
				}
				sibling, ok := a.(siblingClarificationOpener)
				if !ok {
					continue
				}
				if del, sErr := sibling.OpenSiblingPrompt(ctx, rec); sErr == nil && del != nil {
					_ = b.store.UpsertDelivery(ctx, del)
				}
			}
		}
	}
	if b.hub != nil {
		raw, err := json.Marshal(struct {
			TokenID         string `json:"token_id"`
			ClarificationID string `json:"clarification_id"`
			CurrentIndex    int    `json:"current_index"`
			ExpiresAt       string `json:"expires_at"`
		}{
			TokenID:         rec.TokenID,
			ClarificationID: rec.ClarificationID,
			CurrentIndex:    rec.CurrentIndex,
			ExpiresAt:       rec.ExpiresAt.UTC().Format(time.RFC3339Nano),
		})
		if err == nil {
			b.hub.Publish(principal.OwnerID, &turn.HubFrame{
				Stream:    turn.HubStreamApproval,
				Type:      "clarification.opened",
				SessionID: rec.SessionID,
				TurnID:    rec.TurnID,
				Payload:   raw,
			})
		}
	}
	if b.notifier != nil {
		_ = b.notifier.NotifyClarification(ctx, rec, "")
	} else if b.push != nil {
		_ = b.push.EnqueueForOwner(ctx, principal.OwnerID, appdevice.PushEventClarification, rec.TokenID, appdevice.PushPriorityUrgent, "")
	}
}

func (b *durableClarificationBridge) EditPrompt(ctx context.Context, rec *durable.PendingClarification) error {
	if rec == nil {
		return nil
	}
	if b.hub != nil {
		raw, err := json.Marshal(struct {
			TokenID          string `json:"token_id"`
			CurrentIndex     int    `json:"current_index"`
			AwaitingFreeText bool   `json:"awaiting_free_text"`
		}{
			TokenID:          rec.TokenID,
			CurrentIndex:     rec.CurrentIndex,
			AwaitingFreeText: rec.AwaitingFreeText,
		})
		if err == nil {
			b.hub.Publish(principal.OwnerID, &turn.HubFrame{
				Stream:    turn.HubStreamApproval,
				Type:      "clarification.updated",
				SessionID: rec.SessionID,
				TurnID:    rec.TurnID,
				Payload:   raw,
			})
		}
	}
	var editErrs []error
	editedPrimary := false
	if b.store != nil {
		deliveries, err := b.store.ListUnclosedDeliveries(ctx, rec.TokenID)
		if err == nil {
			for i := range deliveries {
				d := &deliveries[i]
				if d.Surface == durable.ClarificationChannelApp || d.Surface == durable.ClarificationChannelHTTP || d.MessageID == "" {
					continue
				}
				a, ok := b.adapters[d.Surface+":"+d.AccountName]
				if !ok {
					continue
				}
				cp := *rec
				cp.Channel = d.Surface
				cp.AccountName = d.AccountName
				cp.ScopeA = d.ScopeA
				cp.ScopeB = d.ScopeB
				cp.DeliveryMessageID = d.MessageID
				if eErr := a.EditPrompt(ctx, &cp); eErr != nil {
					editErrs = append(editErrs, eErr)
				} else if d.MessageID == rec.DeliveryMessageID && d.Surface == rec.Channel && d.AccountName == rec.AccountName {
					editedPrimary = true
				}
			}
		}
	}
	if !editedPrimary && rec.DeliveryMessageID != "" {
		a, ok := b.lookup(rec)
		if !ok {
			editErrs = append(editErrs, fault.New(clarify.ErrorCodeUnavailable, fmt.Sprintf("clarification channel %s:%s is not loaded", rec.Channel, rec.AccountName)))
		} else if eErr := a.EditPrompt(ctx, rec); eErr != nil {
			editErrs = append(editErrs, eErr)
		}
	}
	return errors.Join(editErrs...)
}

func (b *durableClarificationBridge) ClosePrompt(ctx context.Context, rec *durable.PendingClarification) error {
	if rec == nil {
		return nil
	}
	if b.notifier != nil {
		_ = b.notifier.ResolveRef(ctx, principal.OwnerID, appdevice.PushEventClarification, rec.TokenID)
	} else if b.push != nil {
		_ = b.push.ResolveByRef(ctx, principal.OwnerID, appdevice.PushEventClarification, rec.TokenID)
	}
	if b.hub != nil {
		raw, err := json.Marshal(struct {
			TokenID             string `json:"token_id"`
			State               string `json:"state"`
			ResolvedSurface     string `json:"resolved_surface,omitempty"`
			ResolvedDeviceLabel string `json:"resolved_device_label,omitempty"`
		}{
			TokenID:             rec.TokenID,
			State:               rec.State,
			ResolvedSurface:     rec.ResolvedSurface,
			ResolvedDeviceLabel: rec.ResolvedDeviceLabel,
		})
		if err == nil {
			b.hub.Publish(principal.OwnerID, &turn.HubFrame{
				Stream:    turn.HubStreamApproval,
				Type:      "clarification.settled",
				SessionID: rec.SessionID,
				TurnID:    rec.TurnID,
				Payload:   raw,
			})
		}
	}
	var closeErrs []error
	closedPrimary := false
	if b.store != nil {
		deliveries, err := b.store.ListUnclosedDeliveries(ctx, rec.TokenID)
		if err == nil {
			now := time.Now().UTC()
			for i := range deliveries {
				d := &deliveries[i]
				if d.Surface == durable.ClarificationChannelApp || d.Surface == durable.ClarificationChannelHTTP || d.MessageID == "" {
					_ = b.store.MarkDeliveryRowClosed(ctx, d.ID, now)
					continue
				}
				a, ok := b.adapters[d.Surface+":"+d.AccountName]
				if !ok {
					closeErrs = append(closeErrs, fault.New(clarify.ErrorCodeUnavailable, fmt.Sprintf("clarification channel %s:%s is not loaded", d.Surface, d.AccountName)))
					continue
				}
				cp := *rec
				cp.Channel = d.Surface
				cp.AccountName = d.AccountName
				cp.ScopeA = d.ScopeA
				cp.ScopeB = d.ScopeB
				cp.DeliveryMessageID = d.MessageID
				if cErr := a.ClosePrompt(ctx, &cp); cErr != nil {
					closeErrs = append(closeErrs, cErr)
				} else {
					_ = b.store.MarkDeliveryRowClosed(ctx, d.ID, now)
					if d.MessageID == rec.DeliveryMessageID && d.Surface == rec.Channel && d.AccountName == rec.AccountName {
						closedPrimary = true
					}
				}
			}
		}
	}
	if !closedPrimary && rec.DeliveryMessageID != "" {
		a, ok := b.lookup(rec)
		if !ok {
			closeErrs = append(closeErrs, fault.New(clarify.ErrorCodeUnavailable, fmt.Sprintf("clarification channel %s:%s is not loaded", rec.Channel, rec.AccountName)))
		} else if cErr := a.ClosePrompt(ctx, rec); cErr != nil {
			closeErrs = append(closeErrs, cErr)
		}
	}
	return errors.Join(closeErrs...)
}

func resolveClarificationScope(origin turn.Origin, replyContext json.RawMessage) (clarify.ScopeBinding, bool) {
	if origin == turn.OriginHTTP {
		return clarify.ScopeBinding{Channel: durable.ClarificationChannelHTTP}, true
	}
	if origin == turn.OriginApp || origin.OnChannel(string(turn.OriginApp)) {
		return clarify.ScopeBinding{Channel: durable.ClarificationChannelApp}, true
	}
	raw := string(origin)
	if account, ok := strings.CutPrefix(raw, "telegram:"); ok {
		var ref struct {
			ChatID   int64 `json:"chat_id"`
			ThreadID int64 `json:"message_thread_id"`
			FromID   int64 `json:"from_id"`
		}
		if err := json.Unmarshal(replyContext, &ref); err != nil || ref.ChatID == 0 {
			return clarify.ScopeBinding{}, false
		}
		actor := ""
		if ref.FromID > 0 {
			actor = strconv.FormatInt(ref.FromID, 10)
		} else if ref.ChatID > 0 {
			actor = strconv.FormatInt(ref.ChatID, 10)
		}
		if actor == "" {
			return clarify.ScopeBinding{}, false
		}
		return clarify.ScopeBinding{
			Channel:     durable.ClarificationChannelTelegram,
			AccountName: account,
			OwnerActor:  actor,
			ScopeA:      strconv.FormatInt(ref.ChatID, 10),
			ScopeB:      strconv.FormatInt(ref.ThreadID, 10),
		}, true
	}
	if account, ok := strings.CutPrefix(raw, "discord:"); ok {
		var ref struct {
			GuildID   string `json:"guild_id"`
			ChannelID string `json:"channel_id"`
			ThreadID  string `json:"thread_id"`
			AuthorID  string `json:"author_id"`
		}
		if err := json.Unmarshal(replyContext, &ref); err != nil || (ref.ChannelID == "" && ref.ThreadID == "") || ref.AuthorID == "" {
			return clarify.ScopeBinding{}, false
		}
		scopeB := ref.ChannelID
		if ref.ThreadID != "" {
			scopeB = ref.ThreadID
		}
		return clarify.ScopeBinding{
			Channel:     durable.ClarificationChannelDiscord,
			AccountName: account,
			OwnerActor:  ref.AuthorID,
			ScopeA:      ref.GuildID,
			ScopeB:      scopeB,
		}, true
	}
	return clarify.ScopeBinding{}, false
}

func clarificationReconcileLoop(reconciler *durablesqlite.ClarificationReconciler, interval time.Duration, logger *slog.Logger) func(ctx context.Context) {
	if interval <= 0 {
		interval = clarificationReconcileInterval
	}
	return func(ctx context.Context) {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			if _, _, err := reconciler.ReconcileOnce(ctx); err != nil && ctx.Err() == nil && logger != nil {
				logger.WarnContext(ctx, "clarification reconcile pass failed", "component", "clarification_reconcile", "error", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}
}

const maxPresenceBridgeEntries = 2048

type activePresence struct {
	mu        sync.Mutex
	ended     bool
	turnID    string
	req       *runtimechannelhost.DeliveryRequest
	port      runtimechannelhost.PresencePort
	startedAt time.Time
}

type commandCenterPresenceBridge struct {
	mu        sync.RWMutex
	bySession map[string]*activePresence
	byTurn    map[string]string
}

func newCommandCenterPresenceBridge() *commandCenterPresenceBridge {
	return &commandCenterPresenceBridge{
		bySession: make(map[string]*activePresence),
		byTurn:    make(map[string]string),
	}
}

func (b *commandCenterPresenceBridge) WrapChannels(ports []runtimechannelhost.ChannelPort) []runtimechannelhost.ChannelPort {
	if b == nil || len(ports) == 0 {
		return ports
	}
	wrapped := make([]runtimechannelhost.ChannelPort, len(ports))
	for i, ch := range ports {
		presence, ok := ch.(runtimechannelhost.PresencePort)
		if !ok {
			wrapped[i] = ch
			continue
		}
		wrapped[i] = &bridgedPresenceChannel{
			ChannelPort: ch,
			presence:    presence,
			bridge:      b,
		}
	}
	return wrapped
}

func (b *commandCenterPresenceBridge) recordStart(req *runtimechannelhost.DeliveryRequest, port runtimechannelhost.PresencePort) {
	if b == nil || req == nil || port == nil {
		return
	}
	sessionID := strings.TrimSpace(req.ConversationID)
	turnID := strings.TrimSpace(req.EffectID)
	if sessionID == "" || turnID == "" {
		return
	}
	cp := *req
	cp.ReplyContext = slices.Clone(req.ReplyContext)
	now := time.Now().UTC()
	var retired *activePresence
	b.mu.Lock()
	if prev, exists := b.bySession[sessionID]; exists && prev.turnID != turnID {
		delete(b.byTurn, prev.turnID)
		retired = prev
	} else if !exists && len(b.bySession) >= maxPresenceBridgeEntries {
		var oldestSession string
		var oldestTime time.Time
		for sid, entry := range b.bySession {
			if oldestSession == "" || entry.startedAt.Before(oldestTime) {
				oldestSession = sid
				oldestTime = entry.startedAt
			}
		}
		if oldestSession != "" {
			retired = b.bySession[oldestSession]
			delete(b.byTurn, retired.turnID)
			delete(b.bySession, oldestSession)
		}
	}
	b.bySession[sessionID] = &activePresence{
		turnID:    turnID,
		req:       &cp,
		port:      port,
		startedAt: now,
	}
	b.byTurn[turnID] = sessionID
	b.mu.Unlock()
	if retired != nil {
		retired.mu.Lock()
		retired.ended = true
		retired.mu.Unlock()
	}
}

func (b *commandCenterPresenceBridge) recordEnd(turnID string) {
	if b == nil {
		return
	}
	turnID = strings.TrimSpace(turnID)
	if turnID == "" {
		return
	}
	var ended *activePresence
	b.mu.Lock()
	if sessionID, ok := b.byTurn[turnID]; ok {
		delete(b.byTurn, turnID)
		if cur, exists := b.bySession[sessionID]; exists && cur.turnID == turnID {
			ended = cur
			delete(b.bySession, sessionID)
		}
	}
	b.mu.Unlock()
	if ended != nil {
		ended.mu.Lock()
		ended.ended = true
		ended.mu.Unlock()
	}
}

func (b *commandCenterPresenceBridge) OnSnapshot(ctx context.Context, snap *cc.CommandCenterSnapshot) {
	if b == nil || snap == nil || strings.TrimSpace(snap.SessionID) == "" {
		return
	}
	b.mu.RLock()
	active, ok := b.bySession[snap.SessionID]
	b.mu.RUnlock()
	if !ok || active == nil || active.port == nil || active.req == nil {
		return
	}
	checklist := checklistUpdateFromSnapshot(snap)
	active.mu.Lock()
	defer active.mu.Unlock()
	if active.ended {
		return
	}
	_ = active.port.PresenceUpdated(ctx, active.req, runtimechannelhost.PresenceUpdate{
		Checklist: checklist,
	})
}

func (b *commandCenterPresenceBridge) OnBoardMessage(context.Context, *cc.BoardMessage) {}

func checklistUpdateFromSnapshot(snap *cc.CommandCenterSnapshot) *runtimechannelhost.ChecklistUpdate {
	steps := make([]runtimechannelhost.ChecklistStep, 0, len(snap.Steps))
	for i := range snap.Steps {
		s := &snap.Steps[i]
		steps = append(steps, runtimechannelhost.ChecklistStep{
			Title:       s.Title,
			Status:      string(s.Status),
			OwnerWorker: s.OwnerWorker,
		})
	}
	activeWorkers := 0
	for i := range snap.Workers {
		switch snap.Workers[i].State {
		case "queued", "running":
			activeWorkers++
		}
	}
	verification := ""
	if snap.Verification != nil {
		verification = string(snap.Verification.Status)
	}
	pendingAction := ""
	if snap.PendingAction != nil {
		pendingAction = strings.TrimSpace(snap.PendingAction.Kind + ": " + snap.PendingAction.Summary)
	}
	return &runtimechannelhost.ChecklistUpdate{
		Title:         snap.Title,
		Focus:         snap.Focus,
		State:         string(snap.State),
		Steps:         steps,
		ActiveWorkers: activeWorkers,
		Verification:  verification,
		PendingAction: pendingAction,
	}
}

func (b *commandCenterPresenceBridge) AttachStaff(staffMod *staff.Module, childMod *child.Module, registry *auraagent.Registry, vault *secret.Vault) func() {
	if b == nil || staffMod == nil || staffMod.GroupBus() == nil || staffMod.Store() == nil {
		return func() {}
	}
	var unsubs []func()
	notifyGroup := func(groupID string) {
		if strings.TrimSpace(groupID) == "" {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		group, found, err := staffMod.Store().GetGroup(ctx, groupID)
		if err != nil || !found || strings.TrimSpace(group.SessionID) == "" {
			return
		}
		tasks, tErr := staffMod.Store().ListGroupTasks(ctx, group.ID)
		if tErr != nil {
			return
		}
		b.mu.RLock()
		active, ok := b.bySession[group.SessionID]
		b.mu.RUnlock()
		if !ok || active == nil || active.port == nil || active.req == nil {
			return
		}
		checklist := checklistUpdateFromStaffGroup(ctx, &group, tasks, staffMod.Store(), registry, vault)
		active.mu.Lock()
		defer active.mu.Unlock()
		if active.ended {
			return
		}
		_ = active.port.PresenceUpdated(ctx, active.req, runtimechannelhost.PresenceUpdate{
			Checklist: checklist,
		})
	}
	unsubs = append(unsubs, staffMod.GroupBus().Subscribe(notifyGroup))
	if childMod != nil && childMod.ActivityBus() != nil {
		unsubs = append(unsubs, childMod.ActivityBus().Subscribe(func(ev child.ActivityEvent) {
			if ev.Progress || strings.TrimSpace(ev.ChildID) == "" {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			gc, ok, err := staffMod.Store().GetGroupChild(ctx, ev.ChildID)
			if err == nil && ok {
				notifyGroup(gc.GroupID)
			}
		}))
	}
	if staffMod.Clarifications() != nil && staffMod.Clarifications().Bus() != nil {
		unsubs = append(unsubs, staffMod.Clarifications().Bus().SubscribeLifecycle(func(rec *staff.ClarificationRecord) {
			if rec == nil || strings.TrimSpace(rec.ChildID) == "" {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			gc, ok, err := staffMod.Store().GetGroupChild(ctx, rec.ChildID)
			if err == nil && ok {
				notifyGroup(gc.GroupID)
			}
		}))
	}
	return func() {
		for _, fn := range unsubs {
			if fn != nil {
				fn()
			}
		}
	}
}

func mapStaffTaskChecklistStatus(state string) string {
	switch state {
	case staff.TaskStateStarting, staff.TaskStateRunning:
		return "in_progress"
	case staff.TaskStateDone:
		return "done"
	case staff.TaskStateFailed, staff.TaskStateCancelled:
		return "failed"
	case staff.TaskStateSkipped:
		return "skipped"
	default:
		return "pending"
	}
}

func checklistUpdateFromStaffGroup(
	ctx context.Context,
	group *staff.GroupRecord,
	tasks []staff.GroupTaskRecord,
	store *staff.SQLiteStore,
	registry *auraagent.Registry,
	vault *secret.Vault,
) *runtimechannelhost.ChecklistUpdate {
	steps := make([]runtimechannelhost.ChecklistStep, 0, len(tasks))
	activeWorkers := 0
	focus := ""
	childIDs := make([]string, 0, len(tasks))
	for i := range tasks {
		t := &tasks[i]
		ownerName := t.AgentID
		if registry != nil {
			if def, ok := registry.Lookup(t.AgentID); ok && strings.TrimSpace(def.Name) != "" {
				ownerName = strings.TrimSpace(def.Name)
			}
		}
		if t.State == staff.TaskStateStarting || t.State == staff.TaskStateRunning {
			activeWorkers++
			if focus == "" {
				focus = secret.RedactSensitive(strings.TrimSpace(t.Title), vault)
			}
		}
		if strings.TrimSpace(t.ChildID) != "" {
			childIDs = append(childIDs, t.ChildID)
		}
		steps = append(steps, runtimechannelhost.ChecklistStep{
			Title:       secret.RedactSensitive(strings.TrimSpace(t.Title), vault),
			Status:      mapStaffTaskChecklistStatus(t.State),
			OwnerWorker: ownerName,
		})
	}
	verification := ""
	switch group.CheckState {
	case staff.CheckStateDue, staff.CheckStateStarting, staff.CheckStateRunning:
		verification = "running"
		if focus == "" {
			focus = "Checking results"
		}
	case staff.CheckStateApproved, staff.CheckStateChangesRequested, staff.CheckStateUnavailable, staff.CheckStateSkipped:
		verification = group.CheckState
	}
	pendingAction := ""
	if group.State == staff.GroupStatePausedLimit {
		pendingAction = "Paused at spending limit"
		if focus == "" {
			focus = pendingAction
		}
	} else if store != nil && len(childIDs) > 0 {
		if pending, err := store.ListPendingByChildIDs(ctx, childIDs); err == nil && len(pending) > 0 {
			pendingAction = "Waiting for your answer"
		}
	}
	return &runtimechannelhost.ChecklistUpdate{
		Title:         secret.RedactSensitive(strings.TrimSpace(group.Title), vault),
		Focus:         focus,
		State:         group.State,
		Steps:         steps,
		ActiveWorkers: activeWorkers,
		Verification:  verification,
		PendingAction: pendingAction,
	}
}

type bridgedPresenceChannel struct {
	runtimechannelhost.ChannelPort
	presence runtimechannelhost.PresencePort
	bridge   *commandCenterPresenceBridge
}

func (c *bridgedPresenceChannel) Start(ctx context.Context, sink runtimeingress.IngressSink) error {
	return c.ChannelPort.Start(ctx, sink)
}

func (c *bridgedPresenceChannel) ChannelName() string {
	if id, ok := c.ChannelPort.(runtimechannelhost.ChannelIdentity); ok {
		return id.ChannelName()
	}
	return ""
}

func (c *bridgedPresenceChannel) PresenceStarted(ctx context.Context, req *runtimechannelhost.DeliveryRequest) error {
	if err := c.presence.PresenceStarted(ctx, req); err != nil {
		return err
	}
	c.bridge.recordStart(req, c.presence)
	return nil
}

func (c *bridgedPresenceChannel) PresenceUpdated(ctx context.Context, req *runtimechannelhost.DeliveryRequest, update runtimechannelhost.PresenceUpdate) error {
	return c.presence.PresenceUpdated(ctx, req, update)
}

func (c *bridgedPresenceChannel) PresenceEnded(ctx context.Context, turnID string, end runtimechannelhost.PresenceEnd) error {
	c.bridge.recordEnd(turnID)
	return c.presence.PresenceEnded(ctx, turnID, end)
}

type proactiveModuleWiring struct {
	cfg           *appconfig.Config
	db            *sql.DB
	broadcaster   *broadcast.Broadcaster
	ledger        *usage.Ledger
	engine        *runtimeengine.Engine
	sessions      turnstore.SessionService
	broker        *toolbroker.Broker
	workflowStore *workflow.Store
	scheduleStore *schedule.SQLiteStore
	nodesMod      *nodes.Module
	leaderGate    durable.LeaderGate
	haltGate      proactive.HaltGate
	logger        *slog.Logger
}

func buildProactiveModule(w *proactiveModuleWiring) (*proactive.Module, error) {
	if w == nil || w.cfg == nil || w.db == nil {
		return nil, errors.New("proactive wiring requires config and database")
	}
	sources := []proactive.Source{
		&approvalsProactiveSource{store: durablesqlite.NewApprovalCardStore(w.db)},
		&emailProactiveSource{db: w.db},
	}
	if w.workflowStore != nil {
		sources = append(sources, &workflowsProactiveSource{store: w.workflowStore})
	}
	if w.scheduleStore != nil {
		sources = append(sources, &scheduleProactiveSource{store: w.scheduleStore})
	}
	if w.nodesMod != nil {
		sources = append(sources, &nodesProactiveSource{mod: w.nodesMod})
	}
	var budget proactive.BudgetLedger
	if w.ledger != nil {
		budget = w.ledger
	}
	var judgment proactive.JudgmentRunner
	if w.engine != nil {
		judgment = &proactiveJudgmentRunner{
			engine:   w.engine,
			sessions: w.sessions,
		}
	}
	var webWatcher proactive.WebWatcher
	var mcpWatcher proactive.MCPWatcher
	if w.broker != nil {
		agentID := defaultProactiveAgentID(w.cfg)
		webWatcher = &proactiveWebWatcher{broker: w.broker, agentID: agentID}
		mcpWatcher = &proactiveMCPWatcher{broker: w.broker, agentID: agentID}
		sources = append(sources, &personalConnectorsSource{
			broker:  w.broker,
			agentID: agentID,
			logger:  w.logger,
		})
	}
	return proactive.New(&proactive.ModuleDeps{
		Config:           w.cfg.Proactive,
		DB:               w.db,
		Notifier:         &proactiveNotifier{broadcaster: w.broadcaster},
		OwnerDestination: &proactiveOwnerDest{broadcaster: w.broadcaster, cfg: &w.cfg.Broadcast},
		Budget:           budget,
		Judgment:         judgment,
		Web:              webWatcher,
		MCP:              mcpWatcher,
		Sources:          sources,
		HaltGate:         w.haltGate,
		Logger:           w.logger,
		LeaderGate:       w.leaderGate,
	})
}

type proactiveNotifier struct {
	broadcaster *broadcast.Broadcaster
}

func (n *proactiveNotifier) Notify(ctx context.Context, req *proactive.NotifyRequest) (string, error) {
	if req == nil {
		return "", errors.New("proactive notify request must not be nil")
	}
	if n.broadcaster == nil {
		return "", errors.New("broadcaster is not wired")
	}
	text := req.Body
	if strings.TrimSpace(req.Title) != "" {
		text = strings.TrimSpace(req.Title) + "\n\n" + strings.TrimSpace(req.Body)
	}
	item, _, err := n.broadcaster.Submit(ctx, &broadcast.Notification{
		Producer:         "proactive",
		IdempotencyKey:   req.IdempotencyKey,
		Priority:         req.Priority,
		DestinationAlias: req.DestinationAlias,
		ContentJSON:      notifyContentJSON(text),
		CreatedAt:        time.Now().UTC(),
		Tainted:          req.Tainted,
	})
	if err != nil {
		return "", err
	}
	return item.ID, nil
}

type proactiveOwnerDest struct {
	broadcaster *broadcast.Broadcaster
	cfg         *broadcast.Config
}

func (d *proactiveOwnerDest) DefaultDestination(_ context.Context) (string, error) {
	if d == nil {
		return "", fault.New(ErrorCodeInvalidArgument, "owner destination resolver must not be nil")
	}
	if d.broadcaster != nil {
		pol := d.broadcaster.PolicySnapshot()
		if alias := strings.TrimSpace(pol.OwnerDestination); alias != "" {
			return alias, nil
		}
		if len(pol.Destinations) == 0 {
			return "", nil
		}
		keys := slices.Sorted(maps.Keys(pol.Destinations))
		return keys[0], nil
	}
	if d.cfg == nil {
		return "", nil
	}
	if alias := strings.TrimSpace(d.cfg.OwnerDestination); alias != "" {
		return alias, nil
	}
	if len(d.cfg.Destinations) == 0 {
		return "", nil
	}
	keys := slices.Sorted(maps.Keys(d.cfg.Destinations))
	return keys[0], nil
}

type proactiveJudgmentRunner struct {
	engine   *runtimeengine.Engine
	sessions turnstore.SessionService
}

func (r *proactiveJudgmentRunner) RunReadOnly(ctx context.Context, req *proactive.JudgmentRequest) (string, error) {
	if r.engine == nil || req == nil {
		return "", errors.New("proactive judgment runner is not wired")
	}
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate proactive session id: %w", err)
	}
	sessionID := "proactive:" + req.Kind + ":" + hex.EncodeToString(buf)
	if r.sessions != nil {
		if err := ensureCronSession(ctx, r.sessions, sessionID); err != nil {
			return "", err
		}
	}
	prompt := strings.TrimSpace(req.Prompt)
	if strings.TrimSpace(req.Data) != "" {
		prompt += "\n\n" + req.Data
	}
	turnReq := &turn.TurnRequest{
		SessionID:        sessionID,
		PrincipalID:      principal.OwnerID,
		PrincipalClass:   principal.ClassOwner,
		Origin:           turn.OriginProactive,
		BudgetPool:       usage.PoolProactive,
		BudgetScopeKey:   req.BudgetScopeKey,
		Parts:            []runtimeingress.InputPart{{Text: prompt}},
		IdempotencyKey:   sessionID,
		InputTainted:     true,
		InputTaintSource: turn.TaintSourceProactive,
		ToolRestriction:  &turn.ToolRestriction{},
	}
	var stream []terminal.Event
	var failedCode string
	var cancelled bool
	var completed bool
	for event, err := range r.engine.Run(ctx, turnReq) {
		if err != nil {
			if fault.HasCode(err, usage.ErrorCodeScopeBudgetExceeded) {
				return "", err
			}
			if fault.HasCode(err, usage.ErrorCodePoolBudgetExceeded) || fault.HasCode(err, usage.ErrorCodeBudgetExceeded) || fault.HasCode(err, turn.ErrorCodeBudgetExhausted) {
				return "", fault.Wrap(proactive.ErrorCodeBudgetExhausted, "proactive budget exhausted", err)
			}
			return "", err
		}
		switch event.Kind {
		case turn.EventKindTurnFailed:
			failedCode = extractTurnFailedCode(event.Payload)
		case turn.EventKindTurnCancelled:
			cancelled = true
		case turn.EventKindTurnCompleted:
			completed = true
		}
		stream = append(stream, terminal.Event{Kind: event.Kind, Author: event.Author, TurnID: event.TurnID, Payload: event.Payload})
	}
	if cancelled {
		return "", context.Canceled
	}
	if failedCode != "" {
		if failedCode == string(turn.ErrorCodeScopeBudgetExhausted) {
			return "", fault.New(usage.ErrorCodeScopeBudgetExceeded, "goal scope budget exhausted")
		}
		if failedCode == string(turn.ErrorCodeBudgetExhausted) {
			return "", fault.New(proactive.ErrorCodeBudgetExhausted, "proactive budget exhausted")
		}
		return "", fault.New(proactive.ErrorCodeSourceFailed, "proactive turn failed: "+failedCode)
	}
	text, _, terminalReached := terminal.PlainRenderer{}.RenderTurn(stream)
	if !terminalReached || !completed {
		return "", errors.New("proactive turn ended before completion")
	}
	return strings.TrimSpace(text), nil
}

func extractTurnFailedCode(payload json.RawMessage) string {
	var body struct {
		Code      string `json:"code"`
		ErrorCode string `json:"error_code"`
	}
	if err := json.Unmarshal(payload, &body); err != nil {
		return "turn_failed"
	}
	return cmp.Or(strings.TrimSpace(body.Code), strings.TrimSpace(body.ErrorCode), "turn_failed")
}

func defaultProactiveAgentID(cfg *appconfig.Config) string {
	if cfg != nil && cfg.Agents != nil {
		for i := range cfg.Agents.Definitions {
			if cfg.Agents.Definitions[i].ID == auraagent.DefaultID {
				return auraagent.DefaultID
			}
		}
		if len(cfg.Agents.Definitions) > 0 && strings.TrimSpace(cfg.Agents.Definitions[0].ID) != "" {
			return strings.TrimSpace(cfg.Agents.Definitions[0].ID)
		}
	}
	return auraagent.DefaultID
}

func randomProactiveRequestID(prefix string) (string, error) {
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate proactive request id: %w", err)
	}
	return prefix + "-" + hex.EncodeToString(buf), nil
}

type approvalsProactiveSource struct {
	store *durablesqlite.ApprovalCardStore
}

func (s *approvalsProactiveSource) Name() string { return proactive.SourceApprovals }

func (s *approvalsProactiveSource) Observe(ctx context.Context, _ time.Time) ([]proactive.Observation, error) {
	if s.store == nil {
		return nil, nil
	}
	cards, err := s.store.ListOpenCards(ctx, "", 50)
	if err != nil {
		return nil, err
	}
	out := make([]proactive.Observation, 0, len(cards))
	for i := range cards {
		c := &cards[i]
		out = append(out, proactive.Observation{
			Source:     proactive.SourceApprovals,
			ExternalID: c.TokenID,
			Category:   "approval",
			StateKey:   c.State,
			Priority:   proactive.PriorityWarning,
			Title:      "Pending approval: " + cmp.Or(c.ToolName, c.TokenID),
			Summary:    fmt.Sprintf("Approval %s in session %s is waiting for owner decision.", c.TokenID, c.SessionID),
			Attributes: map[string]any{
				"token_id":   c.TokenID,
				"tool":       c.ToolName,
				"session_id": c.SessionID,
				"state":      c.State,
			},
			OccurredAt: c.CreatedAt,
		})
	}
	return out, nil
}

type workflowsProactiveSource struct {
	store *workflow.Store
}

func (s *workflowsProactiveSource) Name() string { return proactive.SourceWorkflows }

func (s *workflowsProactiveSource) Observe(ctx context.Context, since time.Time) ([]proactive.Observation, error) {
	if s.store == nil {
		return nil, nil
	}
	runs, err := s.store.Runs(ctx, "")
	if err != nil {
		return nil, err
	}
	var out []proactive.Observation
	for i := range runs {
		r := runs[i]
		if r == nil {
			continue
		}
		if r.UpdatedAt.Before(since) && r.Status != workflow.RunFailed && r.Status != workflow.RunSuspended {
			continue
		}
		prio := proactive.PriorityInfo
		if r.Status == workflow.RunFailed || r.Status == workflow.RunSuspended {
			prio = proactive.PriorityWarning
		}
		out = append(out, proactive.Observation{
			Source:     proactive.SourceWorkflows,
			ExternalID: r.ID,
			Category:   "workflow",
			StateKey:   r.Status,
			Priority:   prio,
			Title:      fmt.Sprintf("Workflow %s is %s", r.DefinitionID, r.Status),
			Summary:    fmt.Sprintf("Run %s (%s) status: %s.", r.ID, r.DefinitionID, r.Status),
			Attributes: map[string]any{
				"run_id":      r.ID,
				"workflow_id": r.DefinitionID,
				"status":      r.Status,
			},
			OccurredAt: r.UpdatedAt,
		})
		if len(out) >= 50 {
			break
		}
	}
	return out, nil
}

type scheduleProactiveSource struct {
	store *schedule.SQLiteStore
}

func (s *scheduleProactiveSource) Name() string { return proactive.SourceSchedule }

func (s *scheduleProactiveSource) Observe(ctx context.Context, since time.Time) ([]proactive.Observation, error) {
	if s.store == nil {
		return nil, nil
	}
	jobs, err := s.store.ListJobs(ctx, 100)
	if err != nil {
		return nil, err
	}
	var out []proactive.Observation
	for i := range jobs {
		job := &jobs[i]
		runs, err := s.store.Occurrences(ctx, job.ID, 5)
		if err != nil {
			return nil, err
		}
		for j := range runs {
			occ := &runs[j]
			if occ.ScheduledForUTC.Before(since) {
				continue
			}
			if occ.State != schedule.OccurrenceFailed && occ.State != schedule.OccurrenceScriptFailed {
				continue
			}
			out = append(out, proactive.Observation{
				Source:     proactive.SourceSchedule,
				ExternalID: occ.ID,
				Category:   "schedule",
				StateKey:   occ.State + ":" + occ.SafeErrorCode,
				Priority:   proactive.PriorityWarning,
				Title:      fmt.Sprintf("Scheduled job %q failed", job.Name),
				Summary:    fmt.Sprintf("Occurrence %s ended in %s (%s).", occ.ID, occ.State, cmp.Or(occ.SafeErrorCode, "error")),
				Attributes: map[string]any{
					"job_id":        job.ID,
					"job_name":      job.Name,
					"occurrence_id": occ.ID,
					"state":         occ.State,
					"error":         occ.SafeErrorCode,
				},
				OccurredAt: occ.ScheduledForUTC,
			})
		}
	}
	return out, nil
}

type emailProactiveSource struct {
	db *sql.DB
}

func (s *emailProactiveSource) Name() string { return proactive.SourceEmail }

func (s *emailProactiveSource) Observe(ctx context.Context, since time.Time) ([]proactive.Observation, error) {
	if s.db == nil {
		return nil, nil
	}
	turns, err := turnstore.RecentAcceptedByOriginPrefix(ctx, s.db, principal.ChannelEmail+":", since, 50)
	if err != nil {
		return nil, err
	}
	out := make([]proactive.Observation, 0, len(turns))
	for i := range turns {
		t := &turns[i]
		out = append(out, proactive.Observation{
			Source:     proactive.SourceEmail,
			ExternalID: t.TurnID,
			Category:   "email",
			StateKey:   t.TurnID,
			Priority:   proactive.PriorityInfo,
			Title:      "New inbound email on " + t.Origin,
			Summary:    fmt.Sprintf("Inbound email turn %s from %s in session %s.", t.TurnID, cmp.Or(t.Principal, "sender"), t.SessionID),
			Attributes: map[string]any{
				"origin":     t.Origin,
				"principal":  t.Principal,
				"session_id": t.SessionID,
				"turn_id":    t.TurnID,
			},
			OccurredAt: t.CreatedAt,
			Untrusted:  true,
		})
	}
	return out, nil
}

type proactiveWebWatcher struct {
	broker  *toolbroker.Broker
	agentID string
}

func (w *proactiveWebWatcher) FetchText(ctx context.Context, rawURL string) (string, error) {
	if w.broker == nil {
		return "", errors.New("tool broker is not wired")
	}
	reqID, err := randomProactiveRequestID("proactive-web")
	if err != nil {
		return "", err
	}
	args, err := json.Marshal(map[string]string{"url": rawURL})
	if err != nil {
		return "", err
	}
	res, err := w.broker.Execute(ctx, &toolbroker.ToolRequest{
		RequestID:      reqID,
		SessionID:      "proactive:web",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        cmp.Or(w.agentID, "main"),
		Origin:         turn.OriginProactive,
		Unattended:     true,
		ToolName:       "web_fetch",
		Arguments:      args,
		Tainted:        true,
		TaintSource:    string(turn.TaintSourceProactive),
		TaintMark:      turn.TaintMark{Source: turn.TaintSourceProactive},
	})
	if err != nil {
		return "", err
	}
	return string(res.Output), nil
}

type proactiveMCPWatcher struct {
	broker  *toolbroker.Broker
	agentID string
}

func (w *proactiveMCPWatcher) ReadTool(ctx context.Context, serverName, tool string, args map[string]any) (string, error) {
	if w.broker == nil {
		return "", errors.New("tool broker is not wired")
	}
	serverName = strings.TrimSpace(serverName)
	tool = strings.TrimSpace(tool)
	if serverName == "" || tool == "" {
		return "", fault.New(proactive.ErrorCodeInvalidArgument, "mcp watch requires non-empty server and tool")
	}
	defs := w.broker.Definitions()
	var matched *tools.Definition
	prefixed := "mcp_" + serverName + "_" + tool
	for i := range defs {
		d := &defs[i]
		if d.Server != serverName {
			continue
		}
		if d.Name == tool || d.Name == prefixed {
			matched = d
			break
		}
	}
	if matched == nil {
		return "", fault.New(proactive.ErrorCodeSourceFailed, "mcp watch tool not found")
	}
	if matched.Risk != tools.RiskRead || matched.Effectful || matched.StateChanging || matched.ExternalSink {
		return "", fault.New(proactive.ErrorCodeSourceFailed, "mcp watch only permits read-only non-effectful tools")
	}
	if args == nil {
		args = map[string]any{}
	}
	rawArgs, err := json.Marshal(args)
	if err != nil {
		return "", err
	}
	reqID, err := randomProactiveRequestID("proactive-mcp")
	if err != nil {
		return "", err
	}
	res, err := w.broker.Execute(ctx, &toolbroker.ToolRequest{
		RequestID:      reqID,
		SessionID:      "proactive:mcp",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        cmp.Or(w.agentID, "main"),
		Origin:         turn.OriginProactive,
		Unattended:     true,
		ToolName:       matched.Name,
		ToolVersion:    matched.Version,
		Arguments:      rawArgs,
		Tainted:        true,
		TaintSource:    string(turn.TaintSourceProactive),
		TaintMark:      turn.TaintMark{Source: turn.TaintSourceProactive},
	})
	if err != nil {
		return "", err
	}
	return string(res.Output), nil
}

func (b *build) buildGoalsContext(_ context.Context) error {
	if !operationGroupEnabled(b.cfg, goals.GroupName) {
		return nil
	}
	store, err := goals.NewSQLiteStore(b.db)
	if err != nil {
		return err
	}
	var budget goals.BudgetPort
	if b.ledger != nil {
		budget = b.ledger
	}
	svc, err := goals.NewService(&goals.ServiceDeps{
		Config: b.cfg.Goals,
		Store:  store,
		Budget: budget,
		Now:    b.clock.Now,
		Logger: b.logger,
	})
	if err != nil {
		return err
	}
	b.execOpts = append(b.execOpts, harness.WithContextProvider(goals.NewContextProvider(svc)))
	return nil
}

type goalsModuleWiring struct {
	cfg           *appconfig.Config
	db            *sql.DB
	workflowPort  goals.WorkflowPort
	proactiveSvc  *proactive.Service
	broadcaster   *broadcast.Broadcaster
	ledger        *usage.Ledger
	broker        *toolbroker.Broker
	fallbackTools []tools.Definition
	models        harness.ModelSource
	healthChecks  func() []health.RegisteredCheck
	channels      func() []runtimechannelhost.ChannelPort
	circuits      func() *model.CircuitManager
	now           func() time.Time
	logger        *slog.Logger
}

func goalFallbackToolDefinitions(ctx context.Context, cfg *appconfig.Config, db *sql.DB, broker *toolbroker.Broker) []tools.Definition {
	defs := slices.Clone(appconfig.BuiltinToolDefinitions())
	if _, pluginDefs, err := stepToolCatalogWithPlugins(ctx, &workflowToolsSource{cfg: cfg, db: db, broker: broker}); err == nil && len(pluginDefs) > 0 {
		defs = append(defs, pluginDefs...)
	}
	return defs
}

func buildGoalsModule(ctx context.Context, w *goalsModuleWiring) (*goals.Module, error) {
	if w == nil || w.cfg == nil || w.db == nil {
		return nil, errors.New("goals wiring requires config and database")
	}
	var triggerPort goals.TriggerPort
	if w.proactiveSvc != nil {
		triggerPort = &proactiveGoalTriggersAdapter{svc: w.proactiveSvc}
	}
	var budgetPort goals.BudgetPort
	if w.ledger != nil {
		budgetPort = w.ledger
	}
	fallbackDefs := w.fallbackTools
	if len(fallbackDefs) == 0 {
		fallbackDefs = goalFallbackToolDefinitions(ctx, w.cfg, w.db, w.broker)
	}
	var riskInspector goals.ToolRiskInspector
	if w.broker != nil || len(fallbackDefs) > 0 {
		riskInspector = &brokerToolRiskInspector{broker: w.broker, fallback: fallbackDefs}
	}
	var notifier goals.Notifier
	if w.broadcaster != nil {
		notifier = &broadcastGoalNotifier{
			broadcaster: w.broadcaster,
			broadcast:   &w.cfg.Broadcast,
			defaultDest: strings.TrimSpace(w.cfg.Goals.DestinationAlias),
		}
	}
	var planner goals.Planner
	if w.models != nil {
		mp, err := goals.NewModelPlanner(&goals.ModelPlannerDeps{
			ResolveModel: buildGoalModelResolver(w.cfg, w.models),
			Logger:       w.logger,
		})
		if err != nil {
			return nil, err
		}
		planner = mp
	}
	depsHealth := &appDependencyHealthAdapter{
		cfg:      w.cfg,
		db:       w.db,
		checks:   w.healthChecks,
		channels: w.channels,
		circuits: w.circuits,
	}
	return goals.New(&goals.ModuleDeps{
		Config:       w.cfg.Goals,
		DB:           w.db,
		Workflows:    w.workflowPort,
		Triggers:     triggerPort,
		Budget:       budgetPort,
		Risk:         riskInspector,
		Dependencies: depsHealth,
		Notifier:     notifier,
		Planner:      planner,
		Now:          w.now,
		Logger:       w.logger,
	})
}

func resolveGoalModelTarget(cfg *appconfig.Config, route string) (lookupName, defID string) {
	name := cmp.Or(strings.TrimSpace(route), "primary")
	if cfg == nil {
		return name, name
	}
	if _, isRoute := cfg.ModelRoutes[name]; isRoute {
		if resolvedID, _, err := model.RouteModelDefinition(cfg.Models, cfg.ModelRoutes, name); err == nil && resolvedID != "" {
			return name, resolvedID
		}
		return name, name
	}
	if resolvedID, modelName, err := model.RouteModelDefinition(cfg.Models, cfg.ModelRoutes, name); err == nil && modelName != "" {
		return modelName, cmp.Or(resolvedID, name)
	}
	return name, name
}

func buildGoalModelResolver(cfg *appconfig.Config, source harness.ModelSource) goals.ModelResolver {
	return func(ctx context.Context, agentID string) (aurallm.LLM, string, error) {
		if source == nil {
			return nil, "", errors.New("model source is unavailable")
		}
		route := "primary"
		if cfg != nil && cfg.Agents != nil {
			for i := range cfg.Agents.Definitions {
				if cfg.Agents.Definitions[i].ID == agentID && strings.TrimSpace(cfg.Agents.Definitions[i].ModelRoute) != "" {
					route = strings.TrimSpace(cfg.Agents.Definitions[i].ModelRoute)
					break
				}
			}
		}
		lookupName, defID := resolveGoalModelTarget(cfg, route)
		llm, err := source.LLM(ctx, lookupName)
		if err != nil && route != "primary" {
			lookupName, defID = resolveGoalModelTarget(cfg, "primary")
			llm, err = source.LLM(ctx, lookupName)
		}
		if err != nil {
			return nil, "", err
		}
		return llm, defID, nil
	}
}

type lateGoalWorkflowPort struct {
	cfg         *appconfig.Config
	db          *sql.DB
	store       *workflow.Store
	broker      *toolbroker.Broker
	fallback    []tools.Definition
	interpreter atomic.Pointer[workflow.Interpreter]
}

func (p *lateGoalWorkflowPort) set(interp *workflow.Interpreter) {
	if p != nil && interp != nil {
		p.interpreter.Store(interp)
	}
}

func (p *lateGoalWorkflowPort) ValidateGoalWorkflow(ctx context.Context, agentID string, rawSpec json.RawMessage, constraints *turn.ToolRestriction) (goals.WorkflowValidation, error) {
	var spec workflow.Spec
	if err := json.Unmarshal(rawSpec, &spec); err != nil {
		return goals.WorkflowValidation{}, fmt.Errorf("parse workflow spec: %w", err)
	}
	normalized := workflow.NormalizeProposal(&spec, "goal_preview")
	if interp := p.interpreter.Load(); interp != nil {
		if _, err := interp.CompileProposal(normalized, cmp.Or(strings.TrimSpace(agentID), "main")); err != nil {
			return goals.WorkflowValidation{}, err
		}
	} else {
		deps, derr := workflowValidationDepsWithPlugins(ctx, &workflowToolsSource{cfg: p.cfg, db: p.db, broker: p.broker})
		if derr != nil {
			return goals.WorkflowValidation{}, derr
		}
		if err := workflow.Validate(normalized, deps); err != nil {
			return goals.WorkflowValidation{}, err
		}
	}
	var riskInspector goals.ToolRiskInspector
	if p.broker != nil || len(p.fallback) > 0 {
		riskInspector = &brokerToolRiskInspector{broker: p.broker, fallback: p.fallback}
	}
	val := goals.WorkflowValidation{
		StepCount: len(normalized.Steps),
	}
	for i := range normalized.Steps {
		step := &normalized.Steps[i]
		if step.Executor.Kind == workflow.KindAgent {
			for _, t := range step.Executor.Tools {
				trimmed := strings.TrimSpace(t)
				if trimmed == "" {
					continue
				}
				val.UsedTools = append(val.UsedTools, trimmed)
				if riskInspector != nil {
					if info, ok := riskInspector.InspectToolRisk(trimmed); ok && info.ExternalSink {
						val.HasExternalSink = true
						if (info.RequiresRecipients && (constraints == nil || len(constraints.AllowedRecipients) == 0)) ||
							(!info.RequiresRecipients && (constraints == nil || len(constraints.AllowedDomains) == 0)) {
							val.UnrestrictedSinks = append(val.UnrestrictedSinks, trimmed)
						}
					}
				}
			}
		}
		if step.Executor.Kind == workflow.KindTool && step.Executor.ToolID != nil {
			toolName := strings.TrimSpace(*step.Executor.ToolID)
			if toolName != "" {
				val.UsedTools = append(val.UsedTools, toolName)
				stepIsSink := false
				if riskInspector != nil {
					if info, ok := riskInspector.InspectToolRisk(toolName); ok && info.ExternalSink {
						stepIsSink = true
						val.HasExternalSink = true
					}
				}
				recs, doms, dynamicTarget := extractStaticToolTargets(step.Executor.ToolArgs)
				val.UsedRecipients = append(val.UsedRecipients, recs...)
				val.UsedDomains = append(val.UsedDomains, doms...)
				if dynamicTarget && stepIsSink {
					val.UnrestrictedSinks = append(val.UnrestrictedSinks, toolName)
				}
				if constraints != nil && !dynamicTarget {
					if err := turn.CheckToolRestrictionArgs(toolName, step.Executor.ToolArgs, constraints, false); err != nil {
						return goals.WorkflowValidation{}, err
					}
				}
			}
		}
	}
	slices.Sort(val.UsedTools)
	val.UsedTools = slices.Compact(val.UsedTools)
	slices.Sort(val.UsedRecipients)
	val.UsedRecipients = slices.Compact(val.UsedRecipients)
	slices.Sort(val.UsedDomains)
	val.UsedDomains = slices.Compact(val.UsedDomains)
	slices.Sort(val.UnrestrictedSinks)
	val.UnrestrictedSinks = slices.Compact(val.UnrestrictedSinks)
	return val, nil
}

func extractStaticToolTargets(raw json.RawMessage) (recipients, domains []string, dynamic bool) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, nil, false
	}
	if bytes.Contains(raw, []byte("{{")) {
		dynamic = true
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, nil, dynamic
	}
	extractStrings := func(v any) []string {
		switch typed := v.(type) {
		case string:
			if strings.TrimSpace(typed) != "" {
				return []string{strings.TrimSpace(typed)}
			}
		case []any:
			var out []string
			for _, elem := range typed {
				if s, ok := elem.(string); ok && strings.TrimSpace(s) != "" {
					out = append(out, strings.TrimSpace(s))
				}
			}
			return out
		}
		return nil
	}
	for _, key := range []string{"to", "cc", "bcc", "recipient", "recipients", "email"} {
		for _, item := range extractStrings(payload[key]) {
			if !strings.Contains(item, "{{") {
				recipients = append(recipients, item)
			}
		}
	}
	for _, key := range []string{"url", "urls", "uri", "endpoint"} {
		for _, item := range extractStrings(payload[key]) {
			if strings.Contains(item, "{{") {
				continue
			}
			if parsed, err := url.Parse(item); err == nil && parsed.Hostname() != "" {
				domains = append(domains, strings.ToLower(parsed.Hostname()))
			}
		}
	}
	return recipients, domains, dynamic
}

func (p *lateGoalWorkflowPort) LaunchGoalWorkflow(ctx context.Context, req *goals.GoalWorkflowLaunch) (runID, defID string, err error) {
	interp := p.interpreter.Load()
	if interp == nil {
		return "", "", errors.New("workflow interpreter is not ready")
	}
	var spec workflow.Spec
	if err := json.Unmarshal(req.SpecJSON, &spec); err != nil {
		return "", "", fmt.Errorf("parse workflow spec: %w", err)
	}
	var reply workflow.ReplyTarget
	if req.Reply.Channel != "" || req.Reply.ChannelID != "" {
		reply = workflow.ReplyTarget{
			Channel:   req.Reply.Channel,
			Account:   req.Reply.Account,
			ChannelID: req.Reply.ChannelID,
			ThreadID:  req.Reply.ThreadID,
		}
	}
	summary, err := interp.StartGoalRun(ctx, &workflow.GoalRunStart{
		GoalID:          req.GoalID,
		PlanRevision:    req.PlanRevision,
		SlotName:        req.SlotName,
		DurableKey:      req.DurableKey,
		Spec:            &spec,
		AgentID:         req.AgentID,
		SessionID:       req.SessionID,
		Reply:           reply,
		Tainted:         req.Tainted,
		ToolConstraints: req.ToolConstraints,
	})
	if err != nil {
		return "", "", err
	}
	return summary.ID, summary.DefinitionID, nil
}

func (p *lateGoalWorkflowPort) GetWorkflowRun(ctx context.Context, runID string) (goals.WorkflowRunInfo, error) {
	if p.store == nil {
		return goals.WorkflowRunInfo{}, errors.New("workflow store is not wired")
	}
	run, err := p.store.Run(ctx, runID)
	if err != nil {
		return goals.WorkflowRunInfo{}, err
	}
	return goals.WorkflowRunInfo{
		RunID:     run.ID,
		Status:    run.Status,
		ErrorCode: run.ErrorCode,
		Summary:   run.Goal,
		Tainted:   run.Origin.Tainted,
	}, nil
}

func (p *lateGoalWorkflowPort) CancelWorkflowRun(ctx context.Context, runID string) error {
	interp := p.interpreter.Load()
	if interp == nil {
		return errors.New("workflow interpreter is not ready")
	}
	if err := interp.Cancel(ctx, runID); err != nil && !errors.Is(err, durable.ErrUnknownRun) {
		return err
	}
	return nil
}

type proactiveGoalTriggersAdapter struct {
	svc *proactive.Service
}

func (a *proactiveGoalTriggersAdapter) ArmGoalTrigger(ctx context.Context, goalID string, spec *goals.WatcherSpec) (string, error) {
	if a.svc == nil || spec == nil {
		return "", errors.New("proactive trigger service is not wired")
	}
	var cond proactive.Condition
	if len(bytes.TrimSpace(spec.ConditionJSON)) > 0 {
		if err := json.Unmarshal(spec.ConditionJSON, &cond); err != nil {
			return "", fmt.Errorf("decode watcher condition: %w", err)
		}
	}
	created, err := a.svc.AddTrigger(ctx, &proactive.AddTriggerInput{
		Name:            cmp.Or(strings.TrimSpace(spec.Name), strings.TrimSpace(spec.Key)),
		Kind:            cmp.Or(strings.TrimSpace(spec.Kind), proactive.TriggerKindConditional),
		Source:          strings.TrimSpace(spec.Source),
		Condition:       cond,
		Priority:        cmp.Or(strings.TrimSpace(spec.Priority), proactive.PriorityInfo),
		ScheduleExpr:    strings.TrimSpace(spec.ScheduleExpr),
		FireAt:          strings.TrimSpace(spec.FireAt),
		ExpiresAt:       strings.TrimSpace(spec.ExpiresAt),
		CooldownSeconds: spec.CooldownSeconds,
		ConsumerRef:     goals.ScopeKeyForGoal(goalID),
		DeliveryMode:    proactive.TriggerDeliveryHandoff,
	})
	if err != nil {
		return "", err
	}
	return created.ID, nil
}

func (a *proactiveGoalTriggersAdapter) EvaluateGoalTriggers(ctx context.Context, now time.Time) (int, error) {
	if a.svc == nil {
		return 0, nil
	}
	return a.svc.EvaluateConsumerTriggers(ctx, "goal:", now)
}

func (a *proactiveGoalTriggersAdapter) PauseGoalTriggers(ctx context.Context, goalID string) error {
	if a.svc == nil {
		return nil
	}
	return a.svc.PauseTriggersByConsumer(ctx, goals.ScopeKeyForGoal(goalID))
}

func (a *proactiveGoalTriggersAdapter) ResumeGoalTriggers(ctx context.Context, goalID string) error {
	if a.svc == nil {
		return nil
	}
	return a.svc.ResumeTriggersByConsumer(ctx, goals.ScopeKeyForGoal(goalID))
}

func (a *proactiveGoalTriggersAdapter) DeleteGoalTriggers(ctx context.Context, goalID string) error {
	if a.svc == nil {
		return nil
	}
	return a.svc.DeleteTriggersByConsumer(ctx, goals.ScopeKeyForGoal(goalID))
}

func (a *proactiveGoalTriggersAdapter) ListPendingGoalHandoffs(ctx context.Context, limit int) ([]goals.TriggerHandoffEvent, error) {
	if a.svc == nil {
		return nil, nil
	}
	rows, err := a.svc.ListPendingHandoffs(ctx, "goal:", limit)
	if err != nil {
		return nil, err
	}
	triggerStates := make(map[string]string)
	if len(rows) > 0 {
		if trs, terr := a.svc.ListTriggers(ctx, "", 500); terr == nil {
			for i := range trs {
				triggerStates[trs[i].ID] = trs[i].State
			}
		}
	}
	out := make([]goals.TriggerHandoffEvent, 0, len(rows))
	for i := range rows {
		out = append(out, goals.TriggerHandoffEvent{
			ID:           rows[i].ID,
			TriggerID:    rows[i].TriggerID,
			ConsumerRef:  rows[i].ConsumerRef,
			FireCount:    rows[i].FireCount,
			FiredAt:      rows[i].FiredAt,
			Untrusted:    rows[i].Untrusted,
			TriggerState: triggerStates[rows[i].TriggerID],
			Payload:      rows[i].Payload,
		})
	}
	return out, nil
}

func (a *proactiveGoalTriggersAdapter) AckGoalHandoff(ctx context.Context, id string, ackedAt time.Time) error {
	if a.svc == nil {
		return nil
	}
	return a.svc.AckHandoff(ctx, id, ackedAt)
}

type brokerToolRiskInspector struct {
	broker   *toolbroker.Broker
	fallback []tools.Definition
}

func (i *brokerToolRiskInspector) InspectToolRisk(toolName string) (goals.ToolRiskInfo, bool) {
	if i == nil || (i.broker == nil && len(i.fallback) == 0) {
		return goals.ToolRiskInfo{}, false
	}
	trimmed := strings.TrimSpace(toolName)
	if trimmed == "" {
		return goals.ToolRiskInfo{}, false
	}
	var def tools.Definition
	found := false
	if i.broker != nil {
		defs := i.broker.Definitions()
		for idx := range defs {
			if defs[idx].Name == trimmed {
				def = defs[idx]
				found = true
				break
			}
		}
	}
	if !found {
		for idx := range i.fallback {
			if i.fallback[idx].Name == trimmed {
				def = i.fallback[idx]
				found = true
				break
			}
		}
	}
	if !found {
		return goals.ToolRiskInfo{Exists: false}, false
	}
	lower := strings.ToLower(def.Name)
	recipientBearing := lower == "email_send" ||
		strings.HasPrefix(lower, "email_") ||
		strings.HasPrefix(lower, "gmail_") ||
		strings.HasPrefix(lower, "plugin_gmail_") ||
		strings.HasPrefix(lower, "broadcast_") ||
		strings.Contains(lower, "_email_") ||
		strings.HasSuffix(lower, "_email")

	info := goals.ToolRiskInfo{
		Exists:             true,
		ActionCategory:     def.ActionCategory,
		ExternalSink:       def.ExternalSink || def.Effectful || recipientBearing || lower == "web_search",
		RequiresRecipients: recipientBearing,
	}
	switch {
	case tools.IsOperationEntry(def.Name):
		info.BannedFromEnvelope = true
		info.BanReason = "operation tools are banned from autonomous goal envelopes"
	case def.ActionCategory == tools.ActionCategoryPurchase || strings.HasPrefix(lower, "purchase_") || strings.HasPrefix(lower, "aura_purchases_"):
		info.BannedFromEnvelope = true
		info.BanReason = "purchase tools are banned from autonomous goal envelopes"
	case def.Risk == tools.RiskDestructive:
		info.BannedFromEnvelope = true
		info.BanReason = "destructive tools are banned from autonomous goal envelopes"
	case def.Risk == tools.RiskTrustGrant:
		info.BannedFromEnvelope = true
		info.BanReason = "trust-grant tools are banned from autonomous goal envelopes"
	case def.Effectful && def.Risk == "" && !recipientBearing:
		info.BannedFromEnvelope = true
		info.BanReason = "unclassified effectful tools are banned from autonomous goal envelopes"
	}
	return info, true
}

type appDependencyHealthAdapter struct {
	cfg      *appconfig.Config
	db       *sql.DB
	checks   func() []health.RegisteredCheck
	channels func() []runtimechannelhost.ChannelPort
	circuits func() *model.CircuitManager
}

func channelPortKind(ch runtimechannelhost.ChannelPort) string {
	switch ch.(type) {
	case *discord.Adapter:
		return "discord"
	case *telegram.Adapter:
		return "telegram"
	case *email.Adapter:
		return "email"
	default:
		return ""
	}
}

func (a *appDependencyHealthAdapter) CheckDependency(ctx context.Context, key string) (goals.DependencyStatus, error) {
	norm, err := goals.ValidateDependencyKey(key)
	if err != nil {
		return goals.DependencyStatus{Key: key, Healthy: false, Reason: err.Error()}, err
	}
	prefix, rest, hasColon := strings.Cut(norm, ":")
	if a.cfg != nil {
		switch norm {
		case "channel:discord":
			if !a.cfg.Channels.Discord.Enabled {
				return goals.DependencyStatus{Key: norm, Healthy: false, Reason: "discord channel is disabled"}, nil
			}
		case "channel:telegram":
			if !a.cfg.Channels.Telegram.Enabled {
				return goals.DependencyStatus{Key: norm, Healthy: false, Reason: "telegram channel is disabled"}, nil
			}
		case "channel:email":
			if !a.cfg.Channels.Email.Enabled {
				return goals.DependencyStatus{Key: norm, Healthy: false, Reason: "email channel is disabled"}, nil
			}
		default:
			if hasColon && prefix == "provider" {
				if _, ok := a.cfg.Models.Definitions[rest]; !ok {
					return goals.DependencyStatus{Key: norm, Healthy: false, Reason: fmt.Sprintf("provider %q is not configured", rest)}, nil
				}
			}
			if hasColon && prefix == "mcp" {
				found := false
				servers := configuredMCPServers(a.cfg)
				for idx := range servers {
					if servers[idx].Name == rest {
						found = true
						break
					}
				}
				if !found {
					return goals.DependencyStatus{Key: norm, Healthy: false, Reason: fmt.Sprintf("mcp server %q is not configured", rest)}, nil
				}
			}
		}
	}
	if hasColon && prefix == "plugin" && a.db != nil {
		pStore, serr := plugin.NewSQLiteStore(a.db)
		if serr != nil {
			return goals.DependencyStatus{Key: norm, Healthy: false, Reason: serr.Error()}, serr
		}
		records, lerr := pStore.List(ctx)
		if lerr != nil {
			return goals.DependencyStatus{Key: norm, Healthy: false, Reason: lerr.Error()}, lerr
		}
		var matched *plugin.Record
		for i := range records {
			if records[i].ID == rest {
				matched = &records[i]
				break
			}
		}
		if matched == nil {
			return goals.DependencyStatus{Key: norm, Healthy: false, Reason: fmt.Sprintf("plugin %q is not installed", rest)}, nil
		}
		if matched.State != plugin.StateActive {
			return goals.DependencyStatus{Key: norm, Healthy: false, Reason: fmt.Sprintf("plugin %q is %s", rest, matched.State)}, nil
		}
	}
	if prefix == "provider" && a.circuits != nil {
		if cm := a.circuits(); cm != nil {
			statuses := cm.Inspect()
			for i := range statuses {
				st := &statuses[i]
				if hasColon && st.DefinitionID != rest {
					continue
				}
				if st.AuthFailed {
					return goals.DependencyStatus{Key: norm, Healthy: false, Reason: fmt.Sprintf("provider %q authentication failed", st.DefinitionID)}, nil
				}
				if st.State == model.CircuitStateOpen {
					return goals.DependencyStatus{Key: norm, Healthy: false, Reason: fmt.Sprintf("provider %q circuit is open", st.DefinitionID)}, nil
				}
			}
		}
	}
	if prefix == "channel" && a.channels != nil {
		for _, ch := range a.channels() {
			if channelPortKind(ch) != rest {
				continue
			}
			h := ch.Health(ctx)
			if h.Status == runtimechannelhost.ChannelDown || h.Status == runtimechannelhost.ChannelDegraded {
				return goals.DependencyStatus{
					Key:     norm,
					Healthy: false,
					Reason:  cmp.Or(strings.TrimSpace(h.Detail), string(h.Status)),
				}, nil
			}
		}
	}
	if a.checks != nil {
		targetCheckPrefix := prefix
		switch prefix {
		case "channel":
			targetCheckPrefix = rest
		case "plugin":
			targetCheckPrefix = "plugin"
		}
		for _, chk := range a.checks() {
			if chk.Checker == nil {
				continue
			}
			idLower := strings.ToLower(chk.ID)
			if idLower != targetCheckPrefix && !strings.HasPrefix(idLower, targetCheckPrefix) {
				continue
			}
			findings := chk.Checker.Check(ctx)
			for i := range findings {
				f := &findings[i]
				if f.Status != health.StatusDown && f.Status != health.StatusDegraded {
					continue
				}
				if hasColon && prefix != "channel" {
					needle := strings.ToLower(rest)
					haystack := strings.ToLower(f.Scope + " " + f.Component + " " + f.Detail + " " + f.ID)
					if !strings.Contains(haystack, needle) {
						continue
					}
				}
				return goals.DependencyStatus{
					Key:     norm,
					Healthy: false,
					Reason:  cmp.Or(strings.TrimSpace(f.Detail), string(f.Status)),
				}, nil
			}
		}
	}
	return goals.DependencyStatus{Key: norm, Healthy: true}, nil
}

type broadcastGoalNotifier struct {
	broadcaster *broadcast.Broadcaster
	broadcast   *broadcast.Config
	defaultDest string
}

func (n *broadcastGoalNotifier) Notify(ctx context.Context, req *goals.NotifyRequest) (string, error) {
	if req == nil {
		return "", errors.New("goal notify request must not be nil")
	}
	if n.broadcaster == nil {
		return "", errors.New("broadcaster is not wired")
	}
	dest := strings.TrimSpace(req.DestinationAlias)
	if dest == "" {
		dest = n.defaultDest
	}
	if dest == "" && n.broadcast != nil {
		if ownerDest := strings.TrimSpace(n.broadcast.OwnerDestination); ownerDest != "" {
			dest = ownerDest
		} else if len(n.broadcast.Destinations) > 0 {
			dest = slices.Sorted(maps.Keys(n.broadcast.Destinations))[0]
		}
	}
	if dest == "" {
		return "", errors.New("no broadcast destination configured for goals")
	}
	text := strings.TrimSpace(req.Body)
	if strings.TrimSpace(req.Title) != "" {
		text = strings.TrimSpace(req.Title) + "\n\n" + text
	}
	item, _, err := n.broadcaster.Submit(ctx, &broadcast.Notification{
		Producer:         "goals",
		IdempotencyKey:   req.IdempotencyKey,
		Priority:         cmp.Or(strings.TrimSpace(req.Priority), "info"),
		DestinationAlias: dest,
		ContentJSON:      notifyContentJSON(text),
		CreatedAt:        time.Now().UTC(),
		Tainted:          req.Tainted,
	})
	if err != nil {
		return "", err
	}
	return item.ID, nil
}

type goalsProactiveSource struct {
	service *goals.Service
}

func (s *goalsProactiveSource) Name() string { return proactive.SourceGoals }

func (s *goalsProactiveSource) Observe(ctx context.Context, since time.Time) ([]proactive.Observation, error) {
	if s == nil || s.service == nil {
		return nil, errors.New("goals proactive source is not initialized")
	}
	items, err := goals.BriefObservations(ctx, s.service, since)
	if err != nil {
		return nil, err
	}
	out := make([]proactive.Observation, 0, len(items))
	for i := range items {
		out = append(out, proactive.Observation{
			Source:     proactive.SourceGoals,
			ExternalID: items[i].ExternalID,
			Category:   items[i].Category,
			StateKey:   items[i].StateKey,
			Priority:   items[i].Priority,
			Title:      items[i].Title,
			Summary:    items[i].Summary,
			Attributes: items[i].Attributes,
			OccurredAt: items[i].OccurredAt,
			Untrusted:  items[i].Untrusted,
		})
	}
	return out, nil
}

type goalsWorkflowCompletionAdapter struct {
	reconciler *goals.Reconciler
}

func (a *goalsWorkflowCompletionAdapter) OnWorkflowCompleted(ctx context.Context, run *workflow.RunSummary, summaryText, errorCode string, tainted bool) error {
	if a == nil || a.reconciler == nil {
		return errors.New("goals workflow completion adapter is not initialized")
	}
	if run == nil {
		return nil
	}
	return a.reconciler.OnWorkflowCompleted(ctx, run.ID, run.Status, summaryText, errorCode, tainted)
}

const (
	personalSourceMaxObservations    = 32
	personalSourcePerCallTimeout     = 15 * time.Second
	personalSourceLookahead          = 24 * time.Hour
	personalSourceUpcomingWarnWindow = 2 * time.Hour
	personalSourceMaxCalDAVCalendars = 3
	personalSourceMaxListItems       = 20
	personalSourceMaxTitleRunes      = 160
	personalSourceMaxSummaryRunes    = 320
)

type personalConnectorsSource struct {
	broker  *toolbroker.Broker
	agentID string
	logger  *slog.Logger
	now     func() time.Time
}

func (s *personalConnectorsSource) Name() string { return proactive.SourcePersonal }

func (s *personalConnectorsSource) currentTime() time.Time {
	if s != nil && s.now != nil {
		return s.now().UTC()
	}
	return time.Now().UTC()
}

func (s *personalConnectorsSource) Observe(ctx context.Context, _ time.Time) ([]proactive.Observation, error) {
	if s == nil || s.broker == nil {
		return nil, errors.New("personal connectors proactive source is not initialized")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	defs := indexBrokerDefinitions(s.broker.Definitions())
	now := s.currentTime()
	out := make([]proactive.Observation, 0, personalSourceMaxObservations)
	seen := make(map[string]struct{}, personalSourceMaxObservations)

	if def, ok := lookupPersonalReadTool(defs, "google-calendar", "list_events"); ok {
		obs, err := s.observeGoogleCalendar(ctx, def, now)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			s.logPartialFailure(ctx, "google-calendar", "list_events", err)
		} else {
			out = appendPersonalObservations(out, seen, obs)
		}
	}

	if len(out) < personalSourceMaxObservations {
		if def, ok := lookupPersonalReadTool(defs, "google-tasks", "list_tasks"); ok {
			obs, err := s.observeGoogleTasks(ctx, def, now)
			if err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				s.logPartialFailure(ctx, "google-tasks", "list_tasks", err)
			} else {
				out = appendPersonalObservations(out, seen, obs)
			}
		}
	}

	if len(out) < personalSourceMaxObservations {
		if calDef, ok := lookupPersonalReadTool(defs, "caldav", "list_calendars"); ok {
			eventsDef, hasEvents := lookupPersonalReadTool(defs, "caldav", "list_events")
			tasksDef, hasTasks := lookupPersonalReadTool(defs, "caldav", "list_tasks")
			if hasEvents || hasTasks {
				obs, err := s.observeCalDAV(ctx, calDef, eventsDef, tasksDef, now)
				if err != nil {
					if ctx.Err() != nil {
						return nil, ctx.Err()
					}
					s.logPartialFailure(ctx, "caldav", "list_calendars", err)
				} else {
					out = appendPersonalObservations(out, seen, obs)
				}
			}
		}
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func indexBrokerDefinitions(defs []tools.Definition) map[string]*tools.Definition {
	byName := make(map[string]*tools.Definition, len(defs))
	for i := range defs {
		byName[defs[i].Name] = &defs[i]
	}
	return byName
}

func lookupPersonalReadTool(defs map[string]*tools.Definition, pluginID, toolName string) (*tools.Definition, bool) {
	wireName := tools.PluginToolWireName(pluginID, toolName)
	def, ok := defs[wireName]
	if !ok || def == nil {
		return nil, false
	}
	if def.Plugin == nil || def.Plugin.ID != pluginID {
		return nil, false
	}
	if (def.Risk != "" && def.Risk != tools.RiskRead) || def.Effectful || def.StateChanging || def.RequiresApproval {
		return nil, false
	}
	return def, true
}

func (s *personalConnectorsSource) callReadTool(ctx context.Context, def *tools.Definition, args any) (json.RawMessage, error) {
	rawArgs, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	reqID, err := randomProactiveRequestID("proactive-personal")
	if err != nil {
		return nil, err
	}
	callCtx, cancel := context.WithTimeout(ctx, personalSourcePerCallTimeout)
	defer cancel()
	deadline, _ := callCtx.Deadline()

	res, err := s.broker.Execute(callCtx, &toolbroker.ToolRequest{
		RequestID:      reqID,
		TurnID:         "proactive-personal",
		SessionID:      "proactive-personal",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        cmp.Or(s.agentID, "main"),
		ToolName:       def.Name,
		ToolVersion:    cmp.Or(def.Version, tools.Version),
		Arguments:      rawArgs,
		Capabilities:   slices.Clone(def.RequiredCapabilities),
		Trust:          policyapproval.TrustTrustedConfiguration,
		Deadline:       deadline,
		Origin:         turn.OriginProactive,
		Unattended:     true,
		Tainted:        false,
	})
	if err != nil {
		return nil, err
	}
	if res.Class != "" && res.Class != toolbroker.ResultOK {
		return nil, fault.New(cmp.Or(res.ErrorCode, string(res.Class)), "personal connector read failed")
	}
	return res.Output, nil
}

func (s *personalConnectorsSource) logPartialFailure(ctx context.Context, pluginID, toolName string, err error) {
	if s == nil || s.logger == nil {
		return
	}
	code, _ := fault.CodeString(err)
	code = cmp.Or(code, string(proactive.ErrorCodeSourceFailed))
	s.logger.WarnContext(ctx, "proactive personal connector observation failed",
		"plugin_id", pluginID,
		"tool", toolName,
		"error_code", code,
	)
}

type personalGCalListResponse struct {
	Events []personalGCalEvent `json:"events"`
}

type personalGCalEvent struct {
	ID                 string `json:"id"`
	ETag               string `json:"etag"`
	Updated            string `json:"updated"`
	Summary            string `json:"summary"`
	Start              string `json:"start"`
	End                string `json:"end"`
	AllDay             bool   `json:"all_day"`
	Status             string `json:"status"`
	Location           string `json:"location"`
	SelfResponseStatus string `json:"self_response_status"`
}

func (s *personalConnectorsSource) observeGoogleCalendar(ctx context.Context, def *tools.Definition, now time.Time) ([]proactive.Observation, error) {
	raw, err := s.callReadTool(ctx, def, map[string]any{
		"calendar_id": "primary",
		"time_min":    now.Format(time.RFC3339),
		"time_max":    now.Add(personalSourceLookahead).Format(time.RFC3339),
		"max_results": personalSourceMaxListItems,
	})
	if err != nil {
		return nil, err
	}
	var resp personalGCalListResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fault.New(proactive.ErrorCodeSourceFailed, "invalid google-calendar payload")
	}
	out := make([]proactive.Observation, 0, len(resp.Events))
	for i := range resp.Events {
		ev := &resp.Events[i]
		if strings.EqualFold(strings.TrimSpace(ev.Status), "cancelled") || strings.TrimSpace(ev.ID) == "" {
			continue
		}
		title := cmp.Or(strings.TrimSpace(ev.Summary), "(untitled event)")
		startAt, hasStart := parsePersonalTimestamp(ev.Start)
		occurred := now
		if hasStart {
			occurred = startAt
		}
		if strings.EqualFold(strings.TrimSpace(ev.SelfResponseStatus), "needsAction") {
			out = append(out, proactive.Observation{
				Source:     proactive.SourcePersonal,
				ExternalID: "gcal:invite:" + ev.ID,
				Category:   "calendar_invitation",
				StateKey:   ev.ETag + "|" + ev.Updated,
				Priority:   proactive.PriorityInfo,
				Title:      "Calendar invitation: " + title,
				Summary:    buildCalendarSummary(ev.Start, ev.Location),
				Attributes: map[string]any{
					"connector": "google-calendar",
					"event_id":  ev.ID,
					"start":     ev.Start,
				},
				OccurredAt: occurred,
				Untrusted:  true,
			})
		}
		if strings.EqualFold(strings.TrimSpace(ev.SelfResponseStatus), "declined") {
			continue
		}
		priority := proactive.PriorityInfo
		if hasStart && !startAt.Before(now) && startAt.Sub(now) <= personalSourceUpcomingWarnWindow {
			priority = proactive.PriorityWarning
		}
		out = append(out, proactive.Observation{
			Source:     proactive.SourcePersonal,
			ExternalID: "gcal:event:" + ev.ID,
			Category:   "calendar_event_upcoming",
			StateKey:   ev.Start + "|" + ev.ETag,
			Priority:   priority,
			Title:      "Upcoming event: " + title,
			Summary:    buildCalendarSummary(ev.Start, ev.Location),
			Attributes: map[string]any{
				"connector": "google-calendar",
				"event_id":  ev.ID,
				"start":     ev.Start,
			},
			OccurredAt: occurred,
			Untrusted:  true,
		})
	}
	return out, nil
}

type personalGTasksListResponse struct {
	Tasks []personalGTask `json:"tasks"`
}

type personalGTask struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Notes   string `json:"notes"`
	Status  string `json:"status"`
	Due     string `json:"due"`
	Updated string `json:"updated"`
}

func (s *personalConnectorsSource) observeGoogleTasks(ctx context.Context, def *tools.Definition, now time.Time) ([]proactive.Observation, error) {
	raw, err := s.callReadTool(ctx, def, map[string]any{
		"task_list_id":   "@default",
		"show_completed": false,
		"max_results":    personalSourceMaxListItems,
	})
	if err != nil {
		return nil, err
	}
	var resp personalGTasksListResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fault.New(proactive.ErrorCodeSourceFailed, "invalid google-tasks payload")
	}
	out := make([]proactive.Observation, 0, len(resp.Tasks))
	horizon := now.Add(personalSourceLookahead)
	for i := range resp.Tasks {
		task := &resp.Tasks[i]
		if strings.TrimSpace(task.ID) == "" || strings.EqualFold(strings.TrimSpace(task.Status), "completed") {
			continue
		}
		dueAt, ok := parsePersonalTimestamp(task.Due)
		if !ok || dueAt.After(horizon) {
			continue
		}
		priority := proactive.PriorityInfo
		label := "Task due: "
		if dueAt.Before(now) {
			priority = proactive.PriorityWarning
			label = "Overdue task: "
		}
		title := cmp.Or(strings.TrimSpace(task.Title), "(untitled task)")
		out = append(out, proactive.Observation{
			Source:     proactive.SourcePersonal,
			ExternalID: "gtasks:" + task.ID,
			Category:   "task_due",
			StateKey:   task.Status + "|" + task.Due + "|" + task.Updated,
			Priority:   priority,
			Title:      label + title,
			Summary:    buildTaskSummary(task.Due, task.Notes),
			Attributes: map[string]any{
				"connector": "google-tasks",
				"task_id":   task.ID,
				"due":       task.Due,
			},
			OccurredAt: dueAt,
			Untrusted:  true,
		})
	}
	return out, nil
}

type personalCalDAVCalendarsResponse struct {
	Calendars []personalCalDAVCalendar `json:"calendars"`
}

type personalCalDAVCalendar struct {
	Href        string   `json:"href"`
	DisplayName string   `json:"display_name"`
	Components  []string `json:"components"`
}

type personalCalDAVEventsResponse struct {
	Events []personalCalDAVEvent `json:"events"`
}

type personalCalDAVEvent struct {
	Href     string `json:"href"`
	UID      string `json:"uid"`
	ETag     string `json:"etag"`
	Summary  string `json:"summary"`
	Start    string `json:"start"`
	End      string `json:"end"`
	AllDay   bool   `json:"all_day"`
	Status   string `json:"status"`
	Location string `json:"location"`
}

type personalCalDAVTasksResponse struct {
	Tasks []personalCalDAVTask `json:"tasks"`
}

type personalCalDAVTask struct {
	Href        string `json:"href"`
	UID         string `json:"uid"`
	ETag        string `json:"etag"`
	Summary     string `json:"summary"`
	Description string `json:"description"`
	Status      string `json:"status"`
	Due         string `json:"due"`
}

func (s *personalConnectorsSource) observeCalDAV(
	ctx context.Context,
	calDef *tools.Definition,
	eventsDef *tools.Definition,
	tasksDef *tools.Definition,
	now time.Time,
) ([]proactive.Observation, error) {
	rawCals, err := s.callReadTool(ctx, calDef, map[string]any{})
	if err != nil {
		return nil, err
	}
	var calsResp personalCalDAVCalendarsResponse
	if err := json.Unmarshal(rawCals, &calsResp); err != nil {
		return nil, fault.New(proactive.ErrorCodeSourceFailed, "invalid caldav calendars payload")
	}

	var eventCals []personalCalDAVCalendar
	var taskCals []personalCalDAVCalendar
	for i := range calsResp.Calendars {
		cal := calsResp.Calendars[i]
		if strings.TrimSpace(cal.Href) == "" {
			continue
		}
		if eventsDef != nil && len(eventCals) < personalSourceMaxCalDAVCalendars && calDAVSupportsComponent(cal.Components, "VEVENT") {
			eventCals = append(eventCals, cal)
		}
		if tasksDef != nil && len(taskCals) < personalSourceMaxCalDAVCalendars && calDAVSupportsComponent(cal.Components, "VTODO") {
			taskCals = append(taskCals, cal)
		}
	}

	out := make([]proactive.Observation, 0, personalSourceMaxObservations)
	horizon := now.Add(personalSourceLookahead)
	for i := range eventCals {
		raw, err := s.callReadTool(ctx, eventsDef, map[string]any{
			"calendar_href": eventCals[i].Href,
			"time_min":      now.Format(time.RFC3339),
			"time_max":      horizon.Format(time.RFC3339),
			"max_results":   personalSourceMaxListItems,
		})
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			s.logPartialFailure(ctx, "caldav", "list_events", err)
			continue
		}
		var resp personalCalDAVEventsResponse
		if err := json.Unmarshal(raw, &resp); err != nil {
			s.logPartialFailure(ctx, "caldav", "list_events", fault.New(proactive.ErrorCodeSourceFailed, "invalid caldav events payload"))
			continue
		}
		for j := range resp.Events {
			ev := &resp.Events[j]
			uid := cmp.Or(strings.TrimSpace(ev.UID), strings.TrimSpace(ev.Href))
			if uid == "" || strings.EqualFold(strings.TrimSpace(ev.Status), "CANCELLED") {
				continue
			}
			startAt, hasStart := parsePersonalTimestamp(ev.Start)
			occurred := now
			if hasStart {
				occurred = startAt
			}
			priority := proactive.PriorityInfo
			if hasStart && !startAt.Before(now) && startAt.Sub(now) <= personalSourceUpcomingWarnWindow {
				priority = proactive.PriorityWarning
			}
			title := cmp.Or(strings.TrimSpace(ev.Summary), "(untitled event)")
			out = append(out, proactive.Observation{
				Source:     proactive.SourcePersonal,
				ExternalID: "caldav:event:" + uid + ":" + ev.Start,
				Category:   "calendar_event_upcoming",
				StateKey:   ev.Start + "|" + ev.ETag,
				Priority:   priority,
				Title:      "Upcoming event: " + title,
				Summary:    buildCalendarSummary(ev.Start, ev.Location),
				Attributes: map[string]any{
					"connector": "caldav",
					"uid":       uid,
					"start":     ev.Start,
				},
				OccurredAt: occurred,
				Untrusted:  true,
			})
		}
	}

	for i := range taskCals {
		raw, err := s.callReadTool(ctx, tasksDef, map[string]any{
			"calendar_href":     taskCals[i].Href,
			"include_completed": false,
			"max_results":       personalSourceMaxListItems,
		})
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			s.logPartialFailure(ctx, "caldav", "list_tasks", err)
			continue
		}
		var resp personalCalDAVTasksResponse
		if err := json.Unmarshal(raw, &resp); err != nil {
			s.logPartialFailure(ctx, "caldav", "list_tasks", fault.New(proactive.ErrorCodeSourceFailed, "invalid caldav tasks payload"))
			continue
		}
		for j := range resp.Tasks {
			task := &resp.Tasks[j]
			uid := cmp.Or(strings.TrimSpace(task.UID), strings.TrimSpace(task.Href))
			if uid == "" {
				continue
			}
			status := strings.ToUpper(strings.TrimSpace(task.Status))
			if status == "COMPLETED" || status == "CANCELLED" {
				continue
			}
			dueAt, ok := parsePersonalTimestamp(task.Due)
			if !ok || dueAt.After(horizon) {
				continue
			}
			priority := proactive.PriorityInfo
			label := "Task due: "
			if dueAt.Before(now) {
				priority = proactive.PriorityWarning
				label = "Overdue task: "
			}
			title := cmp.Or(strings.TrimSpace(task.Summary), "(untitled task)")
			out = append(out, proactive.Observation{
				Source:     proactive.SourcePersonal,
				ExternalID: "caldav:task:" + uid,
				Category:   "task_due",
				StateKey:   task.Status + "|" + task.Due + "|" + task.ETag,
				Priority:   priority,
				Title:      label + title,
				Summary:    buildTaskSummary(task.Due, task.Description),
				Attributes: map[string]any{
					"connector": "caldav",
					"uid":       uid,
					"due":       task.Due,
				},
				OccurredAt: dueAt,
				Untrusted:  true,
			})
		}
	}

	return out, nil
}

func calDAVSupportsComponent(supported []string, want string) bool {
	if len(supported) == 0 {
		return true
	}
	for _, comp := range supported {
		if strings.EqualFold(strings.TrimSpace(comp), want) {
			return true
		}
	}
	return false
}

func appendPersonalObservations(out []proactive.Observation, seen map[string]struct{}, items []proactive.Observation) []proactive.Observation {
	for i := range items {
		if len(out) >= personalSourceMaxObservations {
			return out
		}
		item := items[i]
		if item.ExternalID == "" {
			continue
		}
		if _, dup := seen[item.ExternalID]; dup {
			continue
		}
		seen[item.ExternalID] = struct{}{}
		item.Source = proactive.SourcePersonal
		item.Untrusted = true
		item.Title = sanitizeProactiveText(item.Title, personalSourceMaxTitleRunes)
		item.Summary = sanitizeProactiveText(item.Summary, personalSourceMaxSummaryRunes)
		out = append(out, item)
	}
	return out
}

func sanitizeProactiveText(raw string, maxRunes int) string {
	var b strings.Builder
	b.Grow(len(raw))
	lastSpace := false
	for _, r := range raw {
		switch {
		case r == '\r' || r == '\n' || r == '\t' || r == ' ':
			if !lastSpace && b.Len() > 0 {
				b.WriteByte(' ')
				lastSpace = true
			}
		case r < 0x20 || r == 0x7f:
			continue
		default:
			b.WriteRune(r)
			lastSpace = false
		}
	}
	cleaned := strings.TrimSpace(b.String())
	if maxRunes <= 0 {
		return cleaned
	}
	runes := []rune(cleaned)
	if len(runes) > maxRunes {
		return string(runes[:maxRunes])
	}
	return cleaned
}

func parsePersonalTimestamp(raw string) (time.Time, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05", "2006-01-02"} {
		if parsed, err := time.Parse(layout, trimmed); err == nil {
			return parsed.UTC(), true
		}
	}
	return time.Time{}, false
}

func buildCalendarSummary(start, location string) string {
	start = strings.TrimSpace(start)
	location = strings.TrimSpace(location)
	switch {
	case start != "" && location != "":
		return "Starts " + start + " at " + location
	case start != "":
		return "Starts " + start
	case location != "":
		return "Location: " + location
	default:
		return "Scheduled calendar event"
	}
}

func buildTaskSummary(due, notes string) string {
	due = strings.TrimSpace(due)
	notes = strings.TrimSpace(notes)
	switch {
	case due != "" && notes != "":
		return "Due " + due + " — " + notes
	case due != "":
		return "Due " + due
	case notes != "":
		return notes
	default:
		return "Due personal task"
	}
}

type compositeApprovalSettlementHook struct {
	mu          sync.RWMutex
	appDevice   durable.ApprovalSettlementHook
	selfImprove durable.ApprovalSettlementHook
	nodes       durable.ApprovalSettlementHook
	desktop     durable.ApprovalSettlementHook
}

func (c *compositeApprovalSettlementHook) BindSelfImprove(hook durable.ApprovalSettlementHook) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.selfImprove = hook
}

func (c *compositeApprovalSettlementHook) BindNodes(hook durable.ApprovalSettlementHook) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nodes = hook
}

func (c *compositeApprovalSettlementHook) BindDesktop(hook durable.ApprovalSettlementHook) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.desktop = hook
}

func (c *compositeApprovalSettlementHook) targetFor(card *durable.ApprovalCard) durable.ApprovalSettlementHook {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if card != nil {
		if card.EffectiveKind() == durable.ApprovalKindSelfImprove {
			return c.selfImprove
		}
		if card.EffectiveKind() == durable.ApprovalKindDeviceGrant &&
			(strings.HasPrefix(card.ApprovalID, "node_cap:") ||
				strings.HasPrefix(card.ToolName, "node_cap:") ||
				strings.HasPrefix(card.ApprovalID, "node_ws:") ||
				strings.HasPrefix(card.ToolName, "node_ws:")) {
			return c.nodes
		}
		if card.EffectiveKind() == durable.ApprovalKindDeviceGrant &&
			(strings.HasPrefix(card.ApprovalID, "desktop_policy:") || strings.HasPrefix(card.ToolName, "desktop_policy:")) {
			return c.desktop
		}
	}
	return c.appDevice
}

func (c *compositeApprovalSettlementHook) OnResolved(ctx context.Context, card *durable.ApprovalCard, decision string) error {
	if target := c.targetFor(card); target != nil {
		return target.OnResolved(ctx, card, decision)
	}
	return nil
}

func (c *compositeApprovalSettlementHook) OnTerminal(ctx context.Context, card *durable.ApprovalCard, state string) error {
	if target := c.targetFor(card); target != nil {
		return target.OnTerminal(ctx, card, state)
	}
	return nil
}

type selfImproveApprovalHook struct {
	mod *selfimprove.Module
}

func (h *selfImproveApprovalHook) OnResolved(ctx context.Context, card *durable.ApprovalCard, decision string) error {
	if h == nil || h.mod == nil {
		return errors.New("self-improvement approval hook is not initialized")
	}
	if card == nil {
		return nil
	}
	actor := strings.TrimSpace(card.ResolvedBy)
	if actor == "" {
		actor = principal.OwnerID
	}
	surface := strings.TrimSpace(card.ResolvedSurface)
	if surface == "" {
		surface = "approval_card"
	}
	return h.mod.HandleApprovalResolved(ctx, card.TokenID, decision, actor, surface)
}

func (h *selfImproveApprovalHook) OnTerminal(ctx context.Context, card *durable.ApprovalCard, state string) error {
	if h == nil || h.mod == nil {
		return errors.New("self-improvement approval hook is not initialized")
	}
	if card == nil {
		return nil
	}
	return h.mod.HandleApprovalTerminal(ctx, card.TokenID, state)
}

func restoreSelfImproveOverlays(ctx context.Context, db *sql.DB, cfg *appconfig.Config, registry *auraagent.Registry, logger *slog.Logger) error {
	if db == nil || registry == nil {
		return nil
	}
	var siCfg *selfimprove.Config
	if cfg != nil {
		siCfg = cfg.SelfImprovement
	}
	mod, err := selfimprove.New(&selfimprove.Deps{
		DB:       db,
		Config:   siCfg,
		Location: ownerLocation(cfg),
		Logger:   logger,
		Personas: selfImprovePersonasAdapter{registry: registry},
	})
	if err != nil {
		return err
	}
	return mod.RestoreActiveOverlays(ctx)
}

type selfImproveModuleWiring struct {
	cfg            *appconfig.Config
	liveCfg        *atomic.Pointer[appconfig.Config]
	configPath     string
	db             *sql.DB
	registry       *auraagent.Registry
	broadcaster    *broadcast.Broadcaster
	ledger         *usage.Ledger
	prices         *usage.PriceRegistry
	models         harness.ModelSource
	budgeted       *model.BudgetedSource
	engine         *runtimeengine.Engine
	sessions       turnstore.SessionService
	skillsEngine   *skills.Engine
	skillsStore    *skills.SQLiteStore
	skillsRoot     string
	workflowStore  *workflow.Store
	getInterpreter func() *workflow.Interpreter
	scheduleStore  *schedule.SQLiteStore
	approvalStore  *durablesqlite.ApprovalCardStore
	approvalBridge *durableApprovalBridge
	vault          *secret.Vault
	logger         *slog.Logger
}

func buildSelfImproveModule(w *selfImproveModuleWiring) (*selfimprove.Module, error) {
	if w == nil || w.cfg == nil || w.db == nil {
		return nil, errors.New("self_improvement wiring requires config and database")
	}
	limStore, err := limitation.NewSQLiteStore(w.db, nil)
	if err != nil {
		return nil, err
	}
	capStore, err := capabilityeval.NewSQLiteStore(w.db, nil)
	if err != nil {
		return nil, err
	}
	bmStore, err := benchmark.NewSQLiteStore(w.db, nil)
	if err != nil {
		return nil, err
	}
	personaStore, err := personaeval.NewSQLiteStore(w.db)
	if err != nil {
		return nil, err
	}

	var skillsPort selfimprove.SkillPort
	if w.skillsEngine != nil || w.skillsStore != nil {
		skillsPort = &selfImproveSkillsAdapter{
			engine: w.skillsEngine,
			store:  w.skillsStore,
			root:   w.skillsRoot,
			vault:  w.vault,
		}
	}
	var workflowsPort selfimprove.WorkflowPort
	if w.workflowStore != nil || w.getInterpreter != nil {
		workflowsPort = &selfImproveWorkflowsAdapter{
			store:          w.workflowStore,
			getInterpreter: w.getInterpreter,
			registry:       w.registry,
		}
	}
	var schedulesPort selfimprove.SchedulePort
	if w.scheduleStore != nil {
		schedulesPort = &selfImproveSchedulesAdapter{store: w.scheduleStore}
	}
	var personasPort selfimprove.PersonaPort
	if w.registry != nil {
		personasPort = selfImprovePersonasAdapter{registry: w.registry}
	}
	var modelsPort selfimprove.ModelPort
	siBudgeted := w.budgeted
	if siBudgeted == nil && w.models != nil {
		siBudgeted = newBudgetedModelSource(w.models, w.ledger, staticModelConfigFunc(w.cfg), &usage.Attribution{
			AgentID:        auraagent.DefaultID,
			PrincipalID:    principal.OwnerID,
			PrincipalClass: string(principal.ClassOwner),
			BudgetPool:     usage.PoolSelfImprovement,
		}, w.logger)
	}
	if siBudgeted != nil {
		modelsPort = &selfImproveModelsAdapter{
			cfg:     w.cfg,
			liveCfg: w.liveCfg,
			models: siBudgeted.WithAttribution(&usage.Attribution{
				AgentID:        auraagent.DefaultID,
				PrincipalID:    principal.OwnerID,
				PrincipalClass: string(principal.ClassOwner),
				BudgetPool:     usage.PoolSelfImprovement,
			}),
			prices: w.prices,
		}
	}
	var approvalsPort selfimprove.ApprovalPort
	if w.approvalStore != nil {
		approvalsPort = &selfImproveApprovalsAdapter{
			store:  w.approvalStore,
			bridge: w.approvalBridge,
		}
	}
	var budgetPort selfimprove.BudgetPort
	if w.ledger != nil {
		budgetPort = &selfImproveBudgetAdapter{ledger: w.ledger}
	}
	var notifierPort selfimprove.NotifierPort
	if w.broadcaster != nil {
		notifierPort = &selfImproveNotifierAdapter{
			broadcaster: w.broadcaster,
			ownerDest:   &proactiveOwnerDest{broadcaster: w.broadcaster, cfg: &w.cfg.Broadcast},
		}
	}

	return selfimprove.New(&selfimprove.Deps{
		DB:          w.db,
		Config:      w.cfg.SelfImprovement,
		Location:    ownerLocation(w.cfg),
		Logger:      w.logger,
		Limitations: &selfImproveLimitationsAdapter{store: limStore},
		Evals: &selfImproveEvalsAdapter{
			cfg:      w.cfg,
			liveCfg:  w.liveCfg,
			store:    capStore,
			registry: w.registry,
			models:   w.models,
			prices:   w.prices,
			ledger:   w.ledger,
			logger:   w.logger,
		},
		Benchmarks: &selfImproveBenchmarkAdapter{
			cfg:      w.cfg,
			liveCfg:  w.liveCfg,
			store:    bmStore,
			registry: w.registry,
			models:   w.models,
			prices:   w.prices,
			ledger:   w.ledger,
			logger:   w.logger,
		},
		PersonaEvals: &selfImprovePersonaEvalsAdapter{
			cfg:        w.cfg,
			liveCfg:    w.liveCfg,
			configPath: w.configPath,
			store:      personaStore,
			models:     w.models,
			budgeted:   siBudgeted,
			ledger:     w.ledger,
			logger:     w.logger,
		},
		Skills:    skillsPort,
		Workflows: workflowsPort,
		Schedules: schedulesPort,
		Personas:  personasPort,
		ConfigValidator: selfImproveConfigValidator{
			db:             w.db,
			baseConfigPath: w.configPath,
		},
		Models:       modelsPort,
		Approvals:    approvalsPort,
		Budget:       budgetPort,
		Notifier:     notifierPort,
		Secrets:      selfImproveSecretAdapter{vault: w.vault},
		SessionTaint: selfImproveSessionTaintAdapter{reader: turnstore.NewTaintReader(w.db)},
	})
}

type selfImproveLimitationsAdapter struct {
	store *limitation.SQLiteStore
}

func (a *selfImproveLimitationsAdapter) ListOpenRanked(ctx context.Context, limit int) ([]selfimprove.LimitationRecord, error) {
	entries, err := a.store.List(ctx, &limitation.ListFilter{
		Status: limitation.StatusOpen,
		Sort:   "rank",
		Limit:  limit,
	})
	if err != nil {
		return nil, err
	}
	out := make([]selfimprove.LimitationRecord, 0, len(entries))
	for i := range entries {
		e := &entries[i]
		lastSeen, _ := sqlite.ParseTime(e.LastSeenAt)
		out = append(out, selfimprove.LimitationRecord{
			ID:              e.ID,
			Kind:            e.Category,
			Status:          e.Status,
			Summary:         e.Summary,
			Detail:          e.Detail,
			OperationID:     e.CapabilityGroup,
			ToolName:        e.SubjectKey,
			OccurrenceCount: int(e.OccurrenceCount),
			EvalCaseID:      e.EvalCaseID,
			LastSeenAt:      lastSeen,
		})
	}
	return out, nil
}

func (a *selfImproveLimitationsAdapter) Get(ctx context.Context, id string) (selfimprove.LimitationRecord, bool, error) {
	detail, err := a.store.Show(ctx, id, 1)
	if err != nil {
		if fault.HasCode(err, limitation.ErrorCodeNotFound) {
			return selfimprove.LimitationRecord{}, false, nil
		}
		return selfimprove.LimitationRecord{}, false, err
	}
	e := &detail.Entry
	lastSeen, _ := sqlite.ParseTime(e.LastSeenAt)
	return selfimprove.LimitationRecord{
		ID:              e.ID,
		Kind:            e.Category,
		Status:          e.Status,
		Summary:         e.Summary,
		Detail:          e.Detail,
		OperationID:     e.CapabilityGroup,
		ToolName:        e.SubjectKey,
		OccurrenceCount: int(e.OccurrenceCount),
		EvalCaseID:      e.EvalCaseID,
		LastSeenAt:      lastSeen,
	}, true, nil
}

func (a *selfImproveLimitationsAdapter) LinkEvalCase(ctx context.Context, limitationID, evalCaseID string) error {
	return a.store.LinkEvalCase(ctx, limitationID, evalCaseID, "self_improvement")
}

type candidateSkillContextProvider struct {
	skill *selfimprove.SkillArtifact
}

func (p candidateSkillContextProvider) TurnContext(_ context.Context, _ *turn.TurnRequest) ([]turn.ContextBlock, error) {
	if p.skill == nil || strings.TrimSpace(p.skill.Instructions) == "" {
		return nil, nil
	}
	return []turn.ContextBlock{{
		Order:     90,
		Placement: turn.ContextPlacementEphemeral,
		Content:   "Candidate Skill: " + p.skill.Name + "\n\n" + p.skill.Instructions,
	}}, nil
}

func (p candidateSkillContextProvider) Required(_ *turn.TurnRequest) bool {
	return false
}

type candidateRoutineContextProvider struct {
	routine *selfimprove.RoutineArtifact
}

func (p candidateRoutineContextProvider) TurnContext(_ context.Context, _ *turn.TurnRequest) ([]turn.ContextBlock, error) {
	if p.routine == nil || strings.TrimSpace(p.routine.SpecJSON) == "" {
		return nil, nil
	}
	return []turn.ContextBlock{{
		Order:     91,
		Placement: turn.ContextPlacementEphemeral,
		Content:   "Candidate Routine: " + p.routine.Name + "\n\n" + p.routine.SpecJSON,
	}}, nil
}

func (p candidateRoutineContextProvider) Required(_ *turn.TurnRequest) bool {
	return false
}

type selfImproveEvalsAdapter struct {
	cfg      *appconfig.Config
	liveCfg  *atomic.Pointer[appconfig.Config]
	store    *capabilityeval.SQLiteStore
	registry *auraagent.Registry
	models   harness.ModelSource
	prices   *usage.PriceRegistry
	ledger   *usage.Ledger
	logger   *slog.Logger
}

func (a *selfImproveEvalsAdapter) currentConfig() *appconfig.Config {
	if a.liveCfg != nil {
		if cur := a.liveCfg.Load(); cur != nil {
			return cur
		}
	}
	return a.cfg
}

func (a *selfImproveEvalsAdapter) HasActiveTargetCase(ctx context.Context, limitationID string) (hasActive bool, caseIDs []string, err error) {
	cases, err := a.store.List(ctx, &capabilityeval.ListFilter{
		Status: capabilityeval.StatusActive,
		Limit:  200,
	})
	if err != nil {
		return false, nil, err
	}
	ids := make([]string, 0)
	for i := range cases {
		if limitationID != "" && cases[i].LimitationID == limitationID {
			ids = append(ids, cases[i].ID)
		}
	}
	return len(ids) > 0, ids, nil
}

func (a *selfImproveEvalsAdapter) RunBaselineAndCandidate(ctx context.Context, req *selfimprove.CandidateEvalRequest) (selfimprove.CandidateEvalResult, error) {
	if req == nil {
		return selfimprove.CandidateEvalResult{}, errors.New("candidate eval request must not be nil")
	}
	cases, err := a.store.List(ctx, &capabilityeval.ListFilter{
		Status: capabilityeval.StatusActive,
		Limit:  200,
	})
	if err != nil {
		return selfimprove.CandidateEvalResult{}, err
	}
	if len(cases) == 0 {
		return selfimprove.CandidateEvalResult{
			CandidateStatus:    "completed",
			HasActiveEvalCases: false,
			Compare:            selfimprove.EvalCompareSummary{Verdict: "pass", Summary: "no active capability eval cases registered"},
		}, nil
	}

	evalCtx := usage.WithAttribution(ctx, &usage.Attribution{
		BudgetPool: usage.PoolSelfImprovement,
		ScopeKey:   selfimprove.ScopeKeyForProposal(req.ProposalID),
	})

	cfg := a.currentConfig()
	baseRunner, err := newCandidateCapabilityEvalRunner(cfg, a.store, a.registry, a.models, a.prices, a.ledger, nil, nil, a.logger)
	if err != nil {
		return selfimprove.CandidateEvalResult{}, err
	}
	baseReport, err := baseRunner.Run(evalCtx, &capabilityeval.RunRequest{
		Mode:  capabilityeval.ModeAll,
		Cases: req.TargetCaseIDs,
		Label: "self_improve_baseline:" + req.ProposalID,
	})
	if err != nil {
		return selfimprove.CandidateEvalResult{}, err
	}

	candRegistry := a.registry
	if req.CandidateRegistry != nil {
		candRegistry = req.CandidateRegistry
	}
	var extra turn.ContextProvider
	switch {
	case req.CandidateSkill != nil:
		extra = candidateSkillContextProvider{skill: req.CandidateSkill}
	case req.CandidateRoutine != nil:
		extra = candidateRoutineContextProvider{routine: req.CandidateRoutine}
	}
	candRunner, err := newCandidateCapabilityEvalRunner(cfg, a.store, candRegistry, a.models, a.prices, a.ledger, extra, nil, a.logger)
	if err != nil {
		return selfimprove.CandidateEvalResult{}, err
	}
	candReport, err := candRunner.Run(evalCtx, &capabilityeval.RunRequest{
		Mode:  capabilityeval.ModeAll,
		Cases: req.TargetCaseIDs,
		Label: "self_improve_candidate:" + req.ProposalID,
	})
	if err != nil {
		if candReport != nil && candReport.Status == capabilityeval.RunStatusBudgetExhausted {
			return selfimprove.CandidateEvalResult{
				BaselineRunID:      baseReport.RunID,
				CandidateRunID:     candReport.RunID,
				CandidateStatus:    candReport.Status,
				CostMicros:         baseReport.CostMicros + candReport.CostMicros,
				HasActiveEvalCases: len(req.TargetCaseIDs) > 0 && baseReport.CasesTotal > 0,
			}, nil
		}
		return selfimprove.CandidateEvalResult{}, err
	}

	evalCfg := capabilityConfigFromLimitation(nil)
	if cfg != nil {
		evalCfg = capabilityConfigFromLimitation(cfg.Limitations)
	}
	cmpReport, err := capabilityeval.CompareRuns(evalCtx, a.store, evalCfg, &capabilityeval.CompareRequest{
		BaselineID:  baseReport.RunID,
		CandidateID: candReport.RunID,
		Targets:     req.TargetCaseIDs,
	})
	if err != nil {
		return selfimprove.CandidateEvalResult{}, err
	}
	improved := make([]string, 0, len(cmpReport.Improved))
	for _, d := range cmpReport.Improved {
		improved = append(improved, d.CaseID)
	}
	regressed := make([]string, 0, len(cmpReport.Regressed))
	for _, d := range cmpReport.Regressed {
		regressed = append(regressed, d.CaseID)
	}
	return selfimprove.CandidateEvalResult{
		BaselineRunID:      baseReport.RunID,
		CandidateRunID:     candReport.RunID,
		CandidateStatus:    candReport.Status,
		CostMicros:         baseReport.CostMicros + candReport.CostMicros,
		HasActiveEvalCases: len(req.TargetCaseIDs) > 0 && baseReport.CasesTotal > 0,
		Compare: selfimprove.EvalCompareSummary{
			Verdict:        cmpReport.Verdict,
			BaselineRunID:  baseReport.RunID,
			CandidateRunID: candReport.RunID,
			Improved:       improved,
			Regressed:      regressed,
			MissingTargets: cmpReport.MissingTargets,
			Summary:        fmt.Sprintf("verdict=%s mean_score_delta=%.3f", cmpReport.Verdict, cmpReport.MeanScoreDelta),
		},
	}, nil
}

func (a *selfImproveEvalsAdapter) ProposeCase(ctx context.Context, in *selfimprove.ProposeEvalCaseInput) (string, error) {
	if in == nil {
		return "", errors.New("propose eval case input must not be nil")
	}
	agentID := strings.TrimSpace(in.PersonaID)
	if agentID == "" {
		agentID = auraagent.DefaultID
	}
	specObj := map[string]any{
		"kind":      capabilityeval.KindRubric,
		"turns":     []string{in.Prompt},
		"rubric":    in.Expectation,
		"min_score": capabilityeval.DefaultMinScore,
	}
	specBytes, err := json.Marshal(specObj)
	if err != nil {
		return "", err
	}
	id, err := selfimprove.NewID("siev")
	if err != nil {
		return "", err
	}
	slug := strings.ReplaceAll(id, "_", "-")
	created, _, err := a.store.Propose(ctx, &capabilityeval.ProposeInput{
		Slug:            slug,
		Title:           in.Title,
		CapabilityGroup: selfimprove.GroupName,
		AgentID:         agentID,
		LimitationID:    in.LimitationID,
		Kind:            capabilityeval.KindRubric,
		Origin:          capabilityeval.OriginAgent,
		Surface:         "self_improvement",
		CanonicalSpec:   string(specBytes),
		ContentDigest:   selfimprove.SHA256Hex(specBytes),
		IdempotencyKey:  id,
	})
	if err != nil {
		return "", err
	}
	return created.ID, nil
}

type selfImprovePersonaEvalsAdapter struct {
	cfg        *appconfig.Config
	liveCfg    *atomic.Pointer[appconfig.Config]
	configPath string
	store      *personaeval.SQLiteStore
	models     harness.ModelSource
	budgeted   *model.BudgetedSource
	ledger     *usage.Ledger
	logger     *slog.Logger
}

func (a *selfImprovePersonaEvalsAdapter) currentConfig() *appconfig.Config {
	if a.liveCfg != nil {
		if cur := a.liveCfg.Load(); cur != nil {
			return cur
		}
	}
	return a.cfg
}

func (a *selfImprovePersonaEvalsAdapter) EvaluateCandidate(ctx context.Context, proposalID string, candidateRegistry *auraagent.Registry, agentID string) (selfimprove.PersonaEvalGateResult, error) {
	if candidateRegistry == nil {
		return selfimprove.PersonaEvalGateResult{}, errors.New("candidate registry must not be nil")
	}
	def, ok := candidateRegistry.Lookup(agentID)
	if !ok {
		return selfimprove.PersonaEvalGateResult{}, fmt.Errorf("candidate persona %q not found", agentID)
	}
	evalCtx := usage.WithAttribution(ctx, &usage.Attribution{
		AgentID:        agentID,
		PrincipalID:    principal.OwnerID,
		PrincipalClass: string(principal.ClassOwner),
		BudgetPool:     usage.PoolSelfImprovement,
		ScopeKey:       selfimprove.ScopeKeyForProposal(proposalID),
	})
	out := selfimprove.PersonaEvalGateResult{
		EvalDigest: def.EvalDigest(),
		Passed:     true,
	}
	cases, err := personaeval.LoadCases(personaeval.EvalDir(a.configPath, &def))
	if err != nil {
		return selfimprove.PersonaEvalGateResult{}, err
	}
	hasPolicy := len(personaeval.ImplicitCases(&def)) > 0
	for i := range cases {
		if cases[i].Kind != personaeval.KindBehavior {
			hasPolicy = true
			break
		}
	}
	cfg := a.currentConfig()
	if hasPolicy {
		capturer := newPersonaCapturer(cfg)
		report, rerr := personaeval.RunWithCatalog(evalCtx, &def, cases, capturer.capture, appconfig.BuiltinToolDefinitions())
		if rerr != nil {
			return selfimprove.PersonaEvalGateResult{}, rerr
		}
		out.Evaluated = true
		out.PolicyCasesTotal = report.Total
		out.PolicyCasesFailed = report.Failed
		out.FailedCases = append(out.FailedCases, report.FailedCases...)
		if !report.Passed() {
			out.Passed = false
		}
	}

	if def.EvalBehavior != nil && a.models != nil && cfg != nil {
		bm, berr := routedBehaviorModels(cfg, a.models)
		if berr != nil {
			return selfimprove.PersonaEvalGateResult{}, berr
		}
		bm.ledger = a.ledger
		bm.logger = a.logger
		if a.budgeted != nil {
			bm.judgeModels = a.budgeted
		} else {
			bm.judgeModels = budgetedSourceOrNil(newBudgetedModelSource(a.models, a.ledger, staticModelConfigFunc(cfg), &usage.Attribution{
				PrincipalID:    principal.OwnerID,
				PrincipalClass: string(principal.ClassOwner),
				BudgetPool:     usage.PoolSelfImprovement,
			}, a.logger))
		}
		behReport, rerr := personaeval.RunBehavior(evalCtx, &def, cases, bm.converse, bm.judge(def.EvalBehavior.JudgeRoute))
		if rerr != nil {
			return selfimprove.PersonaEvalGateResult{}, rerr
		}
		score := behReport.Score
		out.Evaluated = true
		out.BehaviorEvaluated = true
		out.BehaviorPassed = behReport.Passed()
		out.BehaviorCasesTotal = len(behReport.Cases)
		out.BehaviorCasesFailed = len(behReport.FailedCases)
		out.BehaviorScore = &score
		if !behReport.Passed() {
			out.Passed = false
			out.FailedCases = append(out.FailedCases, behReport.FailedCases...)
		}
	}
	return out, nil
}

func (a *selfImprovePersonaEvalsAdapter) RecordCandidatePass(ctx context.Context, agentID string, res *selfimprove.PersonaEvalGateResult) error {
	if res == nil || res.EvalDigest == "" || !res.Evaluated {
		return nil
	}
	now := time.Now().UTC()
	if res.PolicyCasesTotal > 0 {
		if _, err := a.store.Record(ctx, &personaeval.Result{
			AgentID:     agentID,
			Digest:      res.EvalDigest,
			Layer:       personaeval.LayerPolicy,
			Passed:      res.Passed,
			CasesTotal:  res.PolicyCasesTotal,
			CasesFailed: res.PolicyCasesFailed,
			FailedCases: res.FailedCases,
			CreatedAt:   now,
		}); err != nil {
			return err
		}
	}
	if res.BehaviorEvaluated {
		if _, err := a.store.Record(ctx, &personaeval.Result{
			AgentID:     agentID,
			Digest:      res.EvalDigest,
			Layer:       personaeval.LayerBehavior,
			Passed:      res.BehaviorPassed,
			Score:       res.BehaviorScore,
			CasesTotal:  res.BehaviorCasesTotal,
			CasesFailed: res.BehaviorCasesFailed,
			CreatedAt:   now,
		}); err != nil {
			return err
		}
	}
	return nil
}

type selfImproveSkillsAdapter struct {
	engine *skills.Engine
	store  *skills.SQLiteStore
	root   string
	vault  *secret.Vault
}

func (a *selfImproveSkillsAdapter) ListActiveStats(ctx context.Context) ([]selfimprove.SkillStats, error) {
	if a.store == nil {
		return nil, nil
	}
	stats, err := a.store.ListStats(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]selfimprove.SkillStats, 0, len(stats))
	for _, s := range stats {
		out = append(out, selfimprove.SkillStats{
			ID:              s.ID,
			Name:            s.Name,
			Digest:          s.Digest,
			ActivationCount: s.ActivationCount,
			LastActivatedAt: s.LastActivatedAt,
			CreatedAt:       s.CreatedAt,
		})
	}
	return out, nil
}

func (a *selfImproveSkillsAdapter) FindActiveByName(ctx context.Context, name string) (selfimprove.SkillStats, bool, error) {
	stats, err := a.ListActiveStats(ctx)
	if err != nil {
		return selfimprove.SkillStats{}, false, err
	}
	for _, s := range stats {
		if s.Name == name {
			return s, true, nil
		}
	}
	return selfimprove.SkillStats{}, false, nil
}

func (a *selfImproveSkillsAdapter) StageRevision(ctx context.Context, art *selfimprove.SkillArtifact) (skillID, digest string, err error) {
	if a.engine == nil {
		return "", "", errors.New("skills engine is unavailable")
	}
	draft := &skills.DraftSpec{
		Name:                  art.Name,
		Description:           art.Description,
		Instructions:          art.Instructions,
		RequestedCapabilities: art.RequestedCapabilities,
	}
	if len(art.Scripts) > 0 {
		draft.Scripts = make([]skills.DraftFile, 0, len(art.Scripts))
		for _, f := range art.Scripts {
			draft.Scripts = append(draft.Scripts, skills.DraftFile{Path: f.Path, Content: f.Content})
		}
	}
	if len(art.References) > 0 {
		draft.References = make([]skills.DraftFile, 0, len(art.References))
		for _, f := range art.References {
			draft.References = append(draft.References, skills.DraftFile{Path: f.Path, Content: f.Content})
		}
	}
	var screen secret.Screen
	if a.vault != nil {
		screen = a.vault
	}
	summary, err := a.engine.StageRevisionDraft(ctx, draft, a.root, screen)
	if err != nil {
		return "", "", err
	}
	return summary.ID, summary.Digest, nil
}

func (a *selfImproveSkillsAdapter) AcceptAndSupersede(ctx context.Context, skillID, expectedDigest string, grants []string) (string, error) {
	if a.engine == nil {
		return "", errors.New("skills engine is unavailable")
	}
	return a.engine.AcceptAndSupersede(ctx, skillID, expectedDigest, grants, "")
}

func (a *selfImproveSkillsAdapter) RestoreSkill(ctx context.Context, disableID, restoreID, expectedRestoreDigest, reason string) error {
	if a.engine == nil {
		return errors.New("skills engine is unavailable")
	}
	return a.engine.RestoreSkill(ctx, disableID, restoreID, expectedRestoreDigest, reason)
}

func (a *selfImproveSkillsAdapter) RetireSkill(ctx context.Context, skillID, reason string) error {
	if a.engine == nil {
		return errors.New("skills engine is unavailable")
	}
	return a.engine.RetireSkill(ctx, skillID, reason)
}

type selfImproveWorkflowsAdapter struct {
	store          *workflow.Store
	getInterpreter func() *workflow.Interpreter
	registry       *auraagent.Registry
}

func (a *selfImproveWorkflowsAdapter) interpreter() *workflow.Interpreter {
	if a.getInterpreter == nil {
		return nil
	}
	return a.getInterpreter()
}

func (a *selfImproveWorkflowsAdapter) ListActiveRoutines(ctx context.Context) ([]selfimprove.RoutineStats, error) {
	if a.store == nil {
		return nil, nil
	}
	stats, err := a.store.ListRoutinesWithStats(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]selfimprove.RoutineStats, 0, len(stats))
	for i := range stats {
		r := &stats[i]
		out = append(out, selfimprove.RoutineStats{
			ID:         r.ID,
			Name:       r.Name,
			Version:    r.Version,
			SpecDigest: r.SpecDigest,
			RunCount:   r.RunCount,
			LastRunAt:  r.LastRunAt,
			CreatedAt:  r.CreatedAt,
		})
	}
	return out, nil
}

func (a *selfImproveWorkflowsAdapter) FindActiveRoutine(ctx context.Context, routineID string) (selfimprove.RoutineStats, bool, error) {
	stats, err := a.ListActiveRoutines(ctx)
	if err != nil {
		return selfimprove.RoutineStats{}, false, err
	}
	for _, r := range stats {
		if r.ID == routineID {
			return r, true, nil
		}
	}
	return selfimprove.RoutineStats{}, false, nil
}

func (a *selfImproveWorkflowsAdapter) ValidateCandidateRoutine(_ context.Context, name, specJSON string) (routineID string, hasSideEffects bool, err error) {
	interp := a.interpreter()
	if interp == nil {
		return "", false, errors.New("workflow interpreter is unavailable")
	}
	spec, _, err := interp.ValidateCandidateRoutine(name, specJSON)
	if err != nil {
		return "", false, err
	}
	for i := range spec.Steps {
		step := &spec.Steps[i]
		if step.Executor.Kind == workflow.KindTool {
			hasSideEffects = true
		}
	}
	return spec.ID, hasSideEffects, nil
}

func (a *selfImproveWorkflowsAdapter) SaveSelfImprovedRoutine(ctx context.Context, name, specJSON, proposalID string) (routineID string, version int, err error) {
	interp := a.interpreter()
	if interp == nil {
		return "", 0, errors.New("workflow interpreter is unavailable")
	}
	spec, err := interp.SaveSelfImprovedRoutine(ctx, name, specJSON, proposalID, nil)
	if err != nil {
		return "", 0, err
	}
	return spec.ID, spec.Version, nil
}

func (a *selfImproveWorkflowsAdapter) RetireRoutine(ctx context.Context, routineID string, version int, reason string) error {
	if interp := a.interpreter(); interp != nil {
		return interp.RetireRoutine(ctx, routineID, version, reason)
	}
	return a.store.RetireRoutineVersion(ctx, routineID, version, reason, time.Now().UTC())
}

func (a *selfImproveWorkflowsAdapter) RestoreRoutine(ctx context.Context, routineID string, version int) error {
	if interp := a.interpreter(); interp != nil {
		return interp.RestoreRoutine(ctx, routineID, version)
	}
	return a.store.RestoreRoutineVersion(ctx, routineID, version)
}

func (a *selfImproveWorkflowsAdapter) HasActiveRunsPinnedToPersona(ctx context.Context, agentID, soulSHA256 string) (bool, error) {
	if a.store == nil {
		return false, nil
	}
	return a.store.HasActiveRunsPinnedToPersona(ctx, agentID, soulSHA256)
}

type selfImproveSchedulesAdapter struct {
	store *schedule.SQLiteStore
}

func (a *selfImproveSchedulesAdapter) HasActiveScheduleForWorkflow(ctx context.Context, workflowID string) (bool, error) {
	jobs, err := a.store.ActiveJobs(ctx, 500)
	if err != nil {
		return false, err
	}
	for i := range jobs {
		if jobs[i].WorkflowID == workflowID {
			return true, nil
		}
	}
	return false, nil
}

type selfImprovePersonasAdapter struct {
	registry *auraagent.Registry
}

func (a selfImprovePersonasAdapter) Lookup(agentID string) (auraagent.Definition, bool) {
	return a.registry.Lookup(agentID)
}

func (a selfImprovePersonasAdapter) BaseInstructions(agentID string) (string, bool) {
	return a.registry.BaseInstructions(agentID)
}

func (a selfImprovePersonasAdapter) ApplyInstructionOverlay(agentID string, overlay auraagent.InstructionOverlay) (auraagent.Definition, error) {
	return a.registry.ApplyInstructionOverlay(agentID, overlay)
}

func (a selfImprovePersonasAdapter) ClearInstructionOverlay(agentID string) (auraagent.Definition, error) {
	return a.registry.ClearInstructionOverlay(agentID)
}

func (a selfImprovePersonasAdapter) CloneWithInstructionOverlay(agentID string, overlay auraagent.InstructionOverlay) (*auraagent.Registry, auraagent.Definition, error) {
	return a.registry.CloneWithInstructionOverlay(agentID, overlay)
}

type selfImproveConfigValidator struct {
	db             *sql.DB
	baseConfigPath string
}

func (v selfImproveConfigValidator) ValidateMergePatch(ctx context.Context, patchJSON []byte) error {
	_, err := appconfig.ValidateMergePatch(ctx, &appconfig.MergePatchValidationOptions{
		DB:           v.db,
		BaseYAMLPath: v.baseConfigPath,
	}, patchJSON)
	return err
}

type selfImproveModelsAdapter struct {
	cfg     *appconfig.Config
	liveCfg *atomic.Pointer[appconfig.Config]
	models  *model.BudgetedSource
	prices  *usage.PriceRegistry
}

func (a *selfImproveModelsAdapter) currentConfig() *appconfig.Config {
	if a.liveCfg != nil {
		if cur := a.liveCfg.Load(); cur != nil {
			return cur
		}
	}
	return a.cfg
}

func (a *selfImproveModelsAdapter) InvokeZeroTool(ctx context.Context, req *selfimprove.ModelCallRequest) (selfimprove.ModelCallResult, error) {
	cfg := a.currentConfig()
	if a.models == nil || cfg == nil || req == nil {
		return selfimprove.ModelCallResult{}, errors.New("self_improvement model runner is unavailable")
	}
	modelDefID, resolvedModelName, err := model.ResolveRouteTarget(cfg.Models, cfg.ModelRoutes, req.Route)
	if err != nil {
		return selfimprove.ModelCallResult{}, err
	}
	if modelDefID == "" {
		modelDefID = resolveModelDefID(cfg, strings.TrimSpace(req.Route))
	}
	attr := &usage.Attribution{
		AgentID:        auraagent.DefaultID,
		PrincipalID:    principal.OwnerID,
		PrincipalClass: string(principal.ClassOwner),
		BudgetPool:     usage.PoolSelfImprovement,
		ScopeKey:       selfimprove.ScopeKeyForProposal(req.ProposalID),
	}
	llmModel, err := a.models.LLMWithAttribution(ctx, resolvedModelName, attr)
	if err != nil {
		return selfimprove.ModelCallResult{}, fmt.Errorf("resolve self_improvement model %q: %w", resolvedModelName, err)
	}
	callCtx := usage.WithAttribution(ctx, attr)

	var temperature float32
	genCfg := &aurallm.GenerateContentConfig{
		Temperature:     &temperature,
		MaxOutputTokens: req.MaxTokens,
	}
	if strings.TrimSpace(req.System) != "" {
		genCfg.SystemInstruction = aurallm.NewContentFromText(req.System, aurallm.RoleUser)
	}
	callCtx = model.EnsureSessionID(callCtx, "bg:self-improve")
	var collected strings.Builder
	var promptTokens, completionTokens, cachedTokens, cacheWriteTokens, reasoningTokens int64
	for resp, rerr := range llmModel.GenerateContent(callCtx, &aurallm.LLMRequest{
		Contents: []*aurallm.Content{{
			Role:  aurallm.RoleUser,
			Parts: []*aurallm.Part{{Text: req.Prompt}},
		}},
		Config: genCfg,
	}, false) {
		if rerr != nil {
			return selfimprove.ModelCallResult{}, rerr
		}
		if resp == nil {
			continue
		}
		if resp.UsageMetadata != nil {
			promptTokens = int64(resp.UsageMetadata.PromptTokenCount)
			completionTokens = int64(resp.UsageMetadata.CandidatesTokenCount)
			cachedTokens = int64(resp.UsageMetadata.CachedContentTokenCount)
			cacheWriteTokens = int64(resp.UsageMetadata.CacheCreationTokenCount)
			reasoningTokens = int64(resp.UsageMetadata.ThoughtsTokenCount)
		}
		if resp.Content != nil {
			for _, part := range resp.Content.Parts {
				if part != nil && !part.Thought {
					collected.WriteString(part.Text)
				}
			}
		}
	}
	var costMicros int64
	if a.prices != nil && modelDefID != "" {
		currency := a.cfg.Usage.Currency
		if currency == "" {
			currency = "USD"
		}
		if price, perr := a.prices.At(modelDefID, currency, time.Now().UTC()); perr == nil && price != nil {
			costMicros = price.CostMicros(&usage.Usage{
				InputTokens:      promptTokens,
				OutputTokens:     completionTokens,
				CacheTokens:      cachedTokens,
				CacheWriteTokens: cacheWriteTokens,
				ReasoningTokens:  reasoningTokens,
			})
		}
	}
	return selfimprove.ModelCallResult{
		Text:       strings.TrimSpace(collected.String()),
		ModelName:  resolvedModelName,
		CostMicros: costMicros,
	}, nil
}

type selfImproveApprovalsAdapter struct {
	store  *durablesqlite.ApprovalCardStore
	bridge *durableApprovalBridge
}

func (a *selfImproveApprovalsAdapter) OpenCard(ctx context.Context, card *durable.ApprovalCard) error {
	if a.store == nil {
		return errors.New("approval card store is unavailable")
	}
	if err := a.store.CreateCard(ctx, card); err != nil {
		return err
	}
	if a.bridge != nil {
		a.bridge.NotifyExternalCardOpened(ctx, card)
	}
	return nil
}

func (a *selfImproveApprovalsAdapter) CloseCard(ctx context.Context, tokenID, state string, resolvedAt time.Time) error {
	if a.store == nil || strings.TrimSpace(tokenID) == "" {
		return nil
	}
	terminalState := state
	if terminalState != durable.ApprovalCardStateExpired && terminalState != durable.ApprovalCardStateCancelled {
		terminalState = durable.ApprovalCardStateCancelled
	}
	_, card, err := a.store.TransitionCardTerminal(ctx, tokenID, terminalState, resolvedAt)
	if err != nil {
		return err
	}
	if a.bridge != nil && card != nil {
		afterCtx := context.WithoutCancel(ctx)
		sqlite.OnTxComplete(ctx, func() {
			if cerr := a.bridge.CloseCard(afterCtx, card); cerr == nil {
				_ = a.store.MarkDeliveryClosed(afterCtx, tokenID)
			}
		}, nil)
	}
	return nil
}

type selfImproveBudgetAdapter struct {
	ledger *usage.Ledger
}

func (a *selfImproveBudgetAdapter) PoolStatus(ctx context.Context, pool string) (*usage.Status, error) {
	return a.ledger.PoolStatus(ctx, pool)
}

func (a *selfImproveBudgetAdapter) SetPoolCap(ctx context.Context, pool string, dailyMicros, monthlyMicros int64) error {
	return a.ledger.SetPoolCap(ctx, pool, dailyMicros, monthlyMicros)
}

func (a *selfImproveBudgetAdapter) SetScopeCap(ctx context.Context, scopeKey string, capMicros int64) error {
	return a.ledger.SetScopeCap(ctx, scopeKey, capMicros)
}

type selfImproveNotifierAdapter struct {
	broadcaster *broadcast.Broadcaster
	ownerDest   *proactiveOwnerDest
}

func (n *selfImproveNotifierAdapter) NotifyOwner(ctx context.Context, alias, title, body string) error {
	if n.broadcaster == nil {
		return nil
	}
	dest := strings.TrimSpace(alias)
	if dest == "" && n.ownerDest != nil {
		dest, _ = n.ownerDest.DefaultDestination(ctx)
	}
	if dest == "" {
		return nil
	}
	text := strings.TrimSpace(body)
	if strings.TrimSpace(title) != "" {
		text = strings.TrimSpace(title) + "\n\n" + text
	}
	id, err := selfimprove.NewID("sinot")
	if err != nil {
		return err
	}
	_, _, err = n.broadcaster.Submit(ctx, &broadcast.Notification{
		Producer:         "self_improvement",
		IdempotencyKey:   id,
		Priority:         broadcast.PriorityInfo,
		DestinationAlias: dest,
		ContentJSON:      notifyContentJSON(text),
		CreatedAt:        time.Now().UTC(),
	})
	return err
}

type selfImproveSecretAdapter struct {
	vault *secret.Vault
}

func (a selfImproveSecretAdapter) RedactSensitive(text string) string {
	return secret.RedactSensitive(text, a.vault)
}

func (a selfImproveSecretAdapter) MatchSensitive(text string) bool {
	var screen secret.Screen
	if a.vault != nil {
		screen = a.vault
	}
	_, matched := secret.MatchSensitive(text, screen)
	return matched
}

type selfImproveSessionTaintAdapter struct {
	reader turnstore.TaintReader
}

func (a selfImproveSessionTaintAdapter) SessionTainted(ctx context.Context, sessionID string) (bool, error) {
	if a.reader == nil || strings.TrimSpace(sessionID) == "" {
		return false, nil
	}
	_, tainted, err := a.reader.SessionTaint(ctx, sessionID, "", principal.OwnerID)
	return tainted, err
}

func benchmarkConfigFromLimitation(cfg *limitation.Config) benchmark.Config {
	if cfg == nil {
		return benchmark.DefaultConfig()
	}
	b := cfg.Benchmark
	return benchmark.Config{
		Enabled:             b.Enabled,
		DefaultTrials:       b.DefaultTrials,
		DefaultBudgetMicros: b.DefaultBudgetMicros,
		MaxFixturesPerRun:   b.MaxFixturesPerRun,
		Gate: benchmark.GatePolicy{
			MaxPassAt1Drop:       b.Gate.MaxPassAt1Drop,
			MaxPassPowKDrop:      b.Gate.MaxPassPowKDrop,
			MaxLoopRateIncrease:  b.Gate.MaxLoopRateIncrease,
			MaxCacheHitRatioDrop: b.Gate.MaxCacheHitRatioDrop,
			MaxCostIncreaseRatio: b.Gate.MaxCostIncreaseRatio,
			MinCostDeltaMicros:   b.Gate.MinCostDeltaMicros,
			MinTargetPassAt1:     b.Gate.MinTargetPassAt1,
		},
	}
}

type turnstoreLineageAdapter struct {
	db *sql.DB
}

func (a *turnstoreLineageAdapter) ReadLineagePrefix(ctx context.Context, req *turnstore.LineagePrefixRequest) (*turnstore.LineagePrefix, error) {
	return turnstore.ReadLineagePrefix(ctx, a.db, req)
}

type limitationOccurrenceAdapter struct {
	store *limitation.SQLiteStore
}

func (a *limitationOccurrenceAdapter) LatestOwnerOccurrence(ctx context.Context, limitationID string) (benchmark.LimitationOccurrence, bool, error) {
	if a == nil || a.store == nil {
		return benchmark.LimitationOccurrence{}, false, errors.New("limitation occurrence adapter is not initialized")
	}
	detail, err := a.store.Show(ctx, limitationID, 20)
	if err != nil {
		if fault.HasCode(err, limitation.ErrorCodeNotFound) {
			return benchmark.LimitationOccurrence{}, false, nil
		}
		return benchmark.LimitationOccurrence{}, false, err
	}
	for i := range detail.RecentOccurrences {
		occ := detail.RecentOccurrences[i]
		if occ.PrincipalClass == "owner" && strings.TrimSpace(occ.SessionID) != "" && strings.TrimSpace(occ.TurnID) != "" {
			return benchmark.LimitationOccurrence{
				LimitationID: detail.ID,
				SessionID:    occ.SessionID,
				TurnID:       occ.TurnID,
				AgentID:      occ.AgentID,
				Title:        detail.Summary,
				Tainted:      occ.Tainted,
			}, true, nil
		}
	}
	return benchmark.LimitationOccurrence{}, false, nil
}

type benchmarkOverlayContextProvider struct {
	instruction string
	skillName   string
	skillBody   string
}

func (p benchmarkOverlayContextProvider) TurnContext(_ context.Context, _ *turn.TurnRequest) ([]turn.ContextBlock, error) {
	var blocks []turn.ContextBlock
	if strings.TrimSpace(p.instruction) != "" {
		blocks = append(blocks, turn.ContextBlock{
			Order:     88,
			Placement: turn.ContextPlacementEphemeral,
			Content:   p.instruction,
		})
	}
	if strings.TrimSpace(p.skillBody) != "" {
		header := "Candidate Skill"
		if strings.TrimSpace(p.skillName) != "" {
			header += ": " + p.skillName
		}
		blocks = append(blocks, turn.ContextBlock{
			Order:     89,
			Placement: turn.ContextPlacementEphemeral,
			Content:   header + "\n\n" + p.skillBody,
		})
	}
	return blocks, nil
}

func (p benchmarkOverlayContextProvider) Required(_ *turn.TurnRequest) bool {
	return false
}

type benchmarkVariantFactory struct {
	cfg          *appconfig.Config
	registry     *auraagent.Registry
	models       harness.ModelSource
	ledger       *usage.Ledger
	extraContext turn.ContextProvider
	logger       *slog.Logger
}

type recordedBuiltinToolAdapter struct {
	exec *benchmark.RecordedToolExecutor
}

func (a recordedBuiltinToolAdapter) Definitions() []harness.BuiltinToolDefinition {
	names := a.exec.ToolNames()
	defs := make([]harness.BuiltinToolDefinition, 0, len(names))
	for _, name := range names {
		defs = append(defs, harness.BuiltinToolDefinition{
			Name:        name,
			Version:     "1",
			Description: "Recorded replay tool",
			Schema:      json.RawMessage(`{"type":"object","additionalProperties":true}`),
		})
	}
	return defs
}

func (a recordedBuiltinToolAdapter) Execute(ctx context.Context, req *harness.BuiltinToolRequest) (harness.BuiltinToolResult, error) {
	if req == nil {
		return harness.BuiltinToolResult{}, fault.New(benchmark.ErrorCodeInvalidArgument, "tool request must not be nil")
	}
	out, err := a.exec.Execute(ctx, &benchmark.ToolReplayRequest{
		ToolName:  req.ToolName,
		Arguments: req.Arguments,
	})
	if err != nil {
		return harness.BuiltinToolResult{}, err
	}
	return harness.BuiltinToolResult{Output: out}, nil
}

type benchmarkVariantModelSource struct {
	base    harness.ModelSource
	variant *benchmark.VariantConfig
}

func (s *benchmarkVariantModelSource) LLM(ctx context.Context, name string) (aurallm.LLM, error) {
	inner, err := s.base.LLM(ctx, name)
	if err != nil {
		return nil, err
	}
	return &benchmarkVariantLLM{inner: inner, variant: s.variant}, nil
}

type benchmarkVariantLLM struct {
	inner   aurallm.LLM
	variant *benchmark.VariantConfig
}

func (m *benchmarkVariantLLM) Name() string {
	return m.inner.Name()
}

func (m *benchmarkVariantLLM) GenerateContent(ctx context.Context, req *aurallm.LLMRequest, stream bool) iter.Seq2[*aurallm.LLMResponse, error] {
	if req != nil && m.variant != nil {
		cloned := *req
		if req.Config != nil {
			cfgCopy := *req.Config
			if m.variant.PromptCachingEnabled != nil && !*m.variant.PromptCachingEnabled {
				cfgCopy.PromptCacheKey = ""
				cfgCopy.CachedContent = ""
			}
			switch m.variant.ThinkingMode {
			case benchmark.ThinkingModeSuppressed:
				zero := int32(0)
				cfgCopy.ThinkingConfig = &aurallm.ThinkingConfig{
					IncludeThoughts: false,
					ThinkingBudget:  &zero,
					ThinkingLevel:   "none",
				}
			case benchmark.ThinkingModeEnabled:
				tc := aurallm.ThinkingConfig{IncludeThoughts: true}
				if cfgCopy.ThinkingConfig != nil {
					tc = *cfgCopy.ThinkingConfig
					tc.IncludeThoughts = true
				}
				cfgCopy.ThinkingConfig = &tc
			}
			cloned.Config = &cfgCopy
		}
		req = &cloned
	}
	return m.inner.GenerateContent(ctx, req, stream)
}

type benchmarkCapabilityLookup struct {
	contextTokens int
}

func (l benchmarkCapabilityLookup) ModelCapabilities(name string) (harness.ModelCapabilities, bool) {
	return harness.ModelCapabilities{
		ID:            name,
		ContextTokens: l.contextTokens,
	}, true
}

type benchmarkHistoryCompactor struct {
	maxSourceTokens int
}

func (c benchmarkHistoryCompactor) Compact(_ context.Context, req *harness.CompactionRequest) (*harness.CompactionResult, error) {
	if req == nil || len(req.PriorEvents) == 0 {
		return &harness.CompactionResult{Compacted: false}, nil
	}
	estimateTokens := func(ev *turn.Event) int {
		n := len(ev.Payload) / 4
		if n < 1 {
			n = 1
		}
		return n
	}
	used := 0
	for i := range req.PriorEvents {
		used += estimateTokens(&req.PriorEvents[i])
	}
	if c.maxSourceTokens <= 0 || used <= c.maxSourceTokens {
		items := make([]harness.CompactionItem, len(req.PriorEvents))
		for i := range req.PriorEvents {
			items[i] = harness.CompactionItem{
				Kind:     harness.CompactionItemEvent,
				Sequence: req.PriorEvents[i].Sequence,
			}
		}
		return &harness.CompactionResult{
			Items:      items,
			Compacted:  false,
			UsedTokens: used,
			Effective:  c.maxSourceTokens,
		}, nil
	}
	keepIdx := len(req.PriorEvents)
	keptTokens := 0
	for keepIdx > 0 {
		t := estimateTokens(&req.PriorEvents[keepIdx-1])
		if keptTokens+t > c.maxSourceTokens && keepIdx < len(req.PriorEvents) {
			break
		}
		keptTokens += t
		keepIdx--
	}
	items := make([]harness.CompactionItem, 0, len(req.PriorEvents)-keepIdx+1)
	if keepIdx > 0 {
		items = append(items, harness.CompactionItem{
			Kind:        harness.CompactionItemSummary,
			SummaryID:   "bench-compact-summary",
			SummaryText: fmt.Sprintf("Compacted %d earlier events under %d-token budget.", keepIdx, c.maxSourceTokens),
		})
	}
	for i := keepIdx; i < len(req.PriorEvents); i++ {
		items = append(items, harness.CompactionItem{
			Kind:     harness.CompactionItemEvent,
			Sequence: req.PriorEvents[i].Sequence,
		})
	}
	return &harness.CompactionResult{
		Items:      items,
		Compacted:  keepIdx > 0,
		UsedTokens: keptTokens,
		Effective:  c.maxSourceTokens,
	}, nil
}

func (f *benchmarkVariantFactory) ExecuteTrial(ctx context.Context, in *benchmark.TrialExecutionInput) (benchmark.TrialExecutionResult, error) {
	if in == nil || in.Spec == nil || in.Fixture == nil || in.Variant == nil {
		return benchmark.TrialExecutionResult{}, fault.New(benchmark.ErrorCodeInvalidArgument, "trial execution input is incomplete")
	}
	sessions := turnstore.NewSessionService(in.DB)
	eventStore := turnstore.NewEventStore(in.DB)

	var modelSource harness.ModelSource
	var modelName string
	modelDefID := in.Variant.ModelDefinitionID
	if in.Mode == benchmark.ModeOfflineReplay {
		recModel := benchmark.NewRecordedModel(in.Variant.Name, in.Spec.RecordedModel)
		modelSource = recModel
		modelName = recModel.Name()
	} else {
		if f.models == nil || f.cfg == nil {
			return benchmark.TrialExecutionResult{}, fault.New(benchmark.ErrorCodeRunFailed, "live_ab benchmark execution requires configured models")
		}
		route := in.Variant.ModelRoute
		if route == "" {
			route = "agent"
		}
		if modelDefID == "" {
			if target, ok := f.cfg.Models.Routing[route]; ok && strings.TrimSpace(target) != "" {
				modelDefID = target
			} else {
				modelDefID = "primary"
			}
		}
		def, ok := f.cfg.Models.Definitions[modelDefID]
		if !ok || strings.TrimSpace(def.Model) == "" {
			return benchmark.TrialExecutionResult{}, fault.New(benchmark.ErrorCodeRunFailed, fmt.Sprintf("model definition %q not found", modelDefID))
		}
		modelSource = f.models
		modelName = def.Model
	}

	modelSource = &benchmarkVariantModelSource{base: modelSource, variant: in.Variant}

	var loopMu sync.Mutex
	loopCount := 0
	opts := []harness.ExecutorOption{
		harness.WithBuiltinToolExecutor(recordedBuiltinToolAdapter{exec: in.ToolExec}),
		harness.WithDoomLoopObserver(func(_ context.Context, _, _ string) {
			loopMu.Lock()
			loopCount++
			loopMu.Unlock()
		}),
	}
	var budget harness.ToolBudget
	if f.cfg != nil {
		budget = newPersonaCapturer(f.cfg).budget
	}
	if in.Variant.MaxToolCalls != nil && *in.Variant.MaxToolCalls > 0 {
		budget.MaxTools = *in.Variant.MaxToolCalls
	}
	if in.Variant.LoopBreakerEnabled != nil {
		if !*in.Variant.LoopBreakerEnabled {
			budget.MaxRepeatedToolCalls = 0
			budget.LoopOscillationCycles = 0
			budget.MaxLoopNudges = 0
		} else {
			threshold := 3
			if in.Variant.LoopBreakerThreshold != nil && *in.Variant.LoopBreakerThreshold >= 2 {
				threshold = *in.Variant.LoopBreakerThreshold
			}
			budget.MaxRepeatedToolCalls = threshold
			budget.LoopOscillationCycles = threshold
			if budget.MaxLoopNudges == 0 {
				budget.MaxLoopNudges = 1
			}
		}
	} else if in.Variant.LoopBreakerThreshold != nil && *in.Variant.LoopBreakerThreshold >= 2 {
		budget.MaxRepeatedToolCalls = *in.Variant.LoopBreakerThreshold
		budget.LoopOscillationCycles = *in.Variant.LoopBreakerThreshold
	}
	if budget != (harness.ToolBudget{}) {
		opts = append(opts, harness.WithToolBudget(budget))
	}

	var providers []turn.ContextProvider
	if f.extraContext != nil {
		providers = append(providers, f.extraContext)
	}
	if strings.TrimSpace(in.Variant.InstructionOverlay) != "" || strings.TrimSpace(in.Variant.SkillOverlayInstructions) != "" {
		providers = append(providers, benchmarkOverlayContextProvider{
			instruction: in.Variant.InstructionOverlay,
			skillName:   in.Variant.SkillOverlayName,
			skillBody:   in.Variant.SkillOverlayInstructions,
		})
	}
	for _, cp := range providers {
		opts = append(opts, harness.WithContextProvider(cp))
	}
	compactionOn := (in.Variant.CompactionEnabled != nil && *in.Variant.CompactionEnabled) ||
		(in.Variant.CompactionEnabled == nil && in.Variant.CompactionMaxSourceTokens != nil)
	if compactionOn {
		maxSrc := 8192
		if in.Variant.CompactionMaxSourceTokens != nil && *in.Variant.CompactionMaxSourceTokens > 0 {
			maxSrc = *in.Variant.CompactionMaxSourceTokens
		}
		opts = append(opts,
			harness.WithHistoryCompactor(benchmarkHistoryCompactor{maxSourceTokens: maxSrc}),
			harness.WithCapabilityLookup(benchmarkCapabilityLookup{contextTokens: max(maxSrc*2, 4096)}),
		)
	}
	if f.ledger != nil && modelDefID != "" && in.Mode == benchmark.ModeLiveAB {
		opts = append(opts, harness.WithBudgetLedger(f.ledger, modelDefID))
	}

	executor, err := harness.NewExecutor("aura-benchmark", modelName, modelSource, sessions, in.ToolExec, nil, f.logger, opts...)
	if err != nil {
		return benchmark.TrialExecutionResult{}, fault.Wrap(benchmark.ErrorCodeRunFailed, "construct benchmark executor", err)
	}
	req := &turn.TurnRequest{
		TurnID:         fmt.Sprintf("bench-%s-t%d", in.Fixture.Slug, in.TrialIndex),
		SessionID:      in.SessionID,
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.Origin(in.Spec.TriggerTurn.Origin),
		AgentID:        in.AgentID,
		Parts:          []runtimeingress.InputPart{{Text: in.Spec.TriggerTurn.Text}},
	}
	collected := make([]turn.Event, 0, 8)
	var seq uint64
	if existing, listErr := sessions.ListEvents(ctx, in.SessionID, 0, 1000); listErr == nil && len(existing) > 0 {
		seq = existing[len(existing)-1].Sequence
	}
	for ev, execErr := range executor.Execute(ctx, req) {
		if execErr != nil {
			return benchmark.TrialExecutionResult{}, fault.Wrap(benchmark.ErrorCodeRunFailed, "execute benchmark trial", execErr)
		}
		seq++
		ev.SessionID = in.SessionID
		ev.TurnID = req.TurnID
		ev.Sequence = seq
		if ev.SchemaVersion == 0 {
			ev.SchemaVersion = 1
		}
		if ev.CreatedAt.IsZero() {
			ev.CreatedAt = time.Now().UTC()
		}
		if len(ev.Payload) == 0 {
			ev.Payload = json.RawMessage(`{}`)
		}
		if err := eventStore.Append(ctx, &ev); err != nil {
			return benchmark.TrialExecutionResult{}, fault.Wrap(benchmark.ErrorCodeRunFailed, "persist benchmark trial event", err)
		}
		collected = append(collected, ev)
	}
	loopMu.Lock()
	observedLoops := loopCount
	loopMu.Unlock()

	return benchmark.TrialExecutionResult{
		Outcome:           "completed",
		Events:            collected,
		AssistantReply:    benchmark.ExtractReplyFromEvents(collected),
		LoopInterventions: observedLoops,
		ModelDefinitionID: modelDefID,
	}, nil
}

func newBenchmarkRunner(
	cfg *appconfig.Config,
	store *benchmark.SQLiteStore,
	agentRegistry *auraagent.Registry,
	models harness.ModelSource,
	prices *usage.PriceRegistry,
	ledger *usage.Ledger,
	recorder benchmark.MetricsRecorder,
	logger *slog.Logger,
) (*benchmark.Runner, error) {
	bmCfg := benchmarkConfigFromLimitation(nil)
	currency := "USD"
	if cfg != nil {
		bmCfg = benchmarkConfigFromLimitation(cfg.Limitations)
		if cfg.Usage.Currency != "" {
			currency = cfg.Usage.Currency
		}
	}
	var pricer benchmark.CostPricer
	if prices != nil {
		pricer = &benchmark.PriceRegistryPricer{Registry: prices, Currency: currency}
	}
	deps := &benchmark.RunnerDeps{
		Store:  store,
		Config: bmCfg,
		VariantFactory: &benchmarkVariantFactory{
			cfg:      cfg,
			registry: agentRegistry,
			models:   models,
			ledger:   ledger,
			logger:   logger,
		},
		Prices:    pricer,
		Telemetry: recorder,
		Logger:    logger,
	}
	if models != nil && cfg != nil {
		if _, _, hasModel := model.ResolveDefaultTarget(cfg.Models, cfg.ModelRoutes); hasModel {
			if bm, err := routedBehaviorModels(cfg, models); err == nil {
				bm.ledger = ledger
				bm.logger = logger
				bm.judgeModels = budgetedSourceOrNil(newBudgetedModelSource(models, ledger, staticModelConfigFunc(cfg), &usage.Attribution{
					PrincipalID:    principal.OwnerID,
					PrincipalClass: string(principal.ClassOwner),
					BudgetPool:     usage.PoolChat,
				}, logger))
				deps.Judge = benchmark.RubricJudge(judgeMetered(bm, cfg, prices, currency, benchmark.DefaultJudgeRoute))
			}
		}
	}
	return benchmark.NewRunner(deps)
}

type selfImproveBenchmarkAdapter struct {
	cfg      *appconfig.Config
	liveCfg  *atomic.Pointer[appconfig.Config]
	store    *benchmark.SQLiteStore
	registry *auraagent.Registry
	models   harness.ModelSource
	prices   *usage.PriceRegistry
	ledger   *usage.Ledger
	logger   *slog.Logger
}

func (a *selfImproveBenchmarkAdapter) currentConfig() *appconfig.Config {
	if a.liveCfg != nil {
		if cur := a.liveCfg.Load(); cur != nil {
			return cur
		}
	}
	return a.cfg
}

func (a *selfImproveBenchmarkAdapter) HasActiveFixtures(ctx context.Context, limitationID string) (hasActive bool, fixtureIDs []string, err error) {
	if a == nil || a.store == nil {
		return false, nil, errors.New("self-improvement benchmark adapter is not initialized")
	}
	cfg := a.currentConfig()
	maxFixtures := benchmark.DefaultMaxFixturesPerRun
	if cfg != nil && cfg.Limitations != nil && cfg.Limitations.Benchmark.MaxFixturesPerRun > 0 {
		maxFixtures = cfg.Limitations.Benchmark.MaxFixturesPerRun
	}
	seen := make(map[string]bool)
	var ids []string
	if strings.TrimSpace(limitationID) != "" {
		linked, err := a.store.List(ctx, &benchmark.ListFilter{
			Status:       benchmark.StatusActive,
			LimitationID: limitationID,
			Limit:        maxFixtures,
		})
		if err != nil {
			return false, nil, err
		}
		for i := range linked {
			if len(ids) >= maxFixtures {
				break
			}
			if !seen[linked[i].ID] {
				seen[linked[i].ID] = true
				ids = append(ids, linked[i].ID)
			}
		}
	}
	if len(ids) < maxFixtures {
		regressionFixtures, err := a.store.List(ctx, &benchmark.ListFilter{
			Status:   benchmark.StatusActive,
			Category: benchmark.CategoryRegression,
			Limit:    maxFixtures,
		})
		if err != nil {
			return false, nil, err
		}
		for i := range regressionFixtures {
			if len(ids) >= maxFixtures {
				break
			}
			if !seen[regressionFixtures[i].ID] {
				seen[regressionFixtures[i].ID] = true
				ids = append(ids, regressionFixtures[i].ID)
			}
		}
	}
	return len(ids) > 0, ids, nil
}

func (a *selfImproveBenchmarkAdapter) RunABGate(ctx context.Context, req *selfimprove.CandidateEvalRequest) (selfimprove.BenchmarkGateResult, error) {
	if req == nil {
		return selfimprove.BenchmarkGateResult{}, errors.New("candidate benchmark request must not be nil")
	}
	evalCtx := usage.WithAttribution(ctx, &usage.Attribution{
		BudgetPool: usage.PoolSelfImprovement,
		ScopeKey:   selfimprove.ScopeKeyForProposal(req.ProposalID),
	})
	cfg := a.currentConfig()
	bmRecorder, _ := telemetry.NewBenchmarkRecorder(nil)
	runner, err := newBenchmarkRunner(cfg, a.store, a.registry, a.models, a.prices, a.ledger, bmRecorder, a.logger)
	if err != nil {
		return selfimprove.BenchmarkGateResult{}, err
	}
	candVariant := &benchmark.VariantConfig{Name: "candidate"}
	if req.CandidateSkill != nil {
		candVariant.SkillOverlayName = req.CandidateSkill.Name
		candVariant.SkillOverlayInstructions = req.CandidateSkill.Instructions
	}
	if req.CandidateOverlay != nil {
		candVariant.InstructionOverlay = req.CandidateOverlay.OverlayText
	}
	mode := benchmark.ModeOfflineReplay
	if a.models != nil && cfg != nil {
		if _, _, hasModel := model.ResolveDefaultTarget(cfg.Models, cfg.ModelRoutes); hasModel {
			mode = benchmark.ModeLiveAB
		}
	}
	abReport, err := runner.RunAB(evalCtx, &benchmark.RunABRequest{
		Mode:             mode,
		Fixtures:         req.TargetFixtureIDs,
		Targets:          req.TargetFixtureIDs,
		Label:            "self_improve:" + req.ProposalID,
		BaselineVariant:  &benchmark.VariantConfig{Name: "baseline"},
		CandidateVariant: candVariant,
		Surface:          "selfimprove",
	})
	if err != nil {
		return selfimprove.BenchmarkGateResult{}, err
	}
	violations := make([]string, 0, len(abReport.Compare.Violations))
	for i := range abReport.Compare.Violations {
		violations = append(violations, abReport.Compare.Violations[i].Code)
	}
	return selfimprove.BenchmarkGateResult{
		BaselineRunID:  abReport.Baseline.RunID,
		CandidateRunID: abReport.Candidate.RunID,
		Verdict:        abReport.Compare.Verdict,
		CostMicros:     abReport.Baseline.TotalCostMicros + abReport.Candidate.TotalCostMicros,
		Summary: selfimprove.BenchmarkCompareSummary{
			ComparisonID:       abReport.Compare.ComparisonID,
			Verdict:            abReport.Compare.Verdict,
			PassAt1Delta:       abReport.Compare.PassAt1.Delta,
			PassPowKDelta:      abReport.Compare.PassPowK.Delta,
			LoopRateDelta:      abReport.Compare.LoopRate.Delta,
			CacheHitRatioDelta: abReport.Compare.CacheHitRatio.Delta,
			CostIncreaseRatio:  abReport.Compare.CostIncreaseRatio,
			Violations:         violations,
		},
	}, nil
}

type archiveModuleWiring struct {
	cfg          archive.Config
	dataRoot     string
	artifactRoot string
	db           *sql.DB
	memorySvc    *memory.Service
	profileStore *profile.SQLiteStore
	knowledgeSvc *knowledge.Service
	vault        *secret.Vault
	now          func() time.Time
	logger       *slog.Logger
}

func buildArchiveModule(w *archiveModuleWiring) (*archive.Module, error) {
	if w == nil || w.db == nil {
		return nil, fault.New(archive.ErrorCodeInvalidArgument, "archive wiring and database must not be nil")
	}
	dataRoot := strings.TrimSpace(w.dataRoot)
	if dataRoot == "" && strings.TrimSpace(w.artifactRoot) != "" {
		dataRoot = filepath.Dir(w.artifactRoot)
	}
	memStore, err := memory.NewSQLiteStore(w.db, turnstore.NewSessionService(w.db))
	if err != nil {
		return nil, err
	}
	profStore := w.profileStore
	if profStore == nil {
		profStore, err = profile.NewSQLiteStore(w.db)
		if err != nil {
			return nil, err
		}
	}
	goalStore, err := goals.NewSQLiteStore(w.db)
	if err != nil {
		return nil, err
	}
	var kbStore *knowledge.SQLiteStore
	if w.knowledgeSvc == nil {
		kbStore, err = knowledge.NewSQLiteStore(w.db)
		if err != nil {
			return nil, err
		}
	}
	var screen secret.Screen
	if w.vault != nil {
		screen = w.vault
	}
	var artifactPort archive.ArtifactPort
	if strings.TrimSpace(w.artifactRoot) != "" {
		artifactPort = &appArchiveArtifactAdapter{store: storage.NewArtifactArchiveStore(w.db, w.artifactRoot)}
	}
	return archive.New(&archive.ModuleDeps{
		Config:    w.cfg,
		DataRoot:  dataRoot,
		DB:        w.db,
		Sessions:  &appArchiveSessionAdapter{store: turnstore.NewTurnStore(w.db)},
		Memory:    &appArchiveMemoryAdapter{store: memStore, svc: w.memorySvc},
		Profile:   &appArchiveProfileAdapter{store: profStore},
		Goals:     &appArchiveGoalAdapter{store: goalStore},
		Artifacts: artifactPort,
		Knowledge: &appArchiveKnowledgeAdapter{svc: w.knowledgeSvc, store: kbStore},
		Secrets:   screen,
		Now:       w.now,
		Logger:    w.logger,
	})
}

type appArchiveSessionAdapter struct {
	store *turnstore.TurnStore
}

func (a *appArchiveSessionAdapter) ListOwnerSessions(ctx context.Context, ownerID string) ([]archive.SessionRecord, error) {
	rows, err := a.store.ListOwnerSessionsForArchive(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	out := make([]archive.SessionRecord, 0, len(rows))
	for i := range rows {
		r := &rows[i]
		forks := make([]archive.SessionForkRecord, 0, len(r.Forks))
		for j := range r.Forks {
			fk := &r.Forks[j]
			forks = append(forks, archive.SessionForkRecord{
				ID:                fk.ID,
				SourceSessionID:   fk.SourceSessionID,
				ChildSessionID:    fk.ChildSessionID,
				SourceSequence:    fk.SourceSequence,
				SourceEventDigest: fk.SourceEventDigest,
				IdempotencyKey:    fk.IdempotencyKey,
				CreatedAt:         fk.CreatedAt,
			})
		}
		out = append(out, archive.SessionRecord{
			ID:           r.ID,
			OwnerID:      r.OwnerID,
			AgentID:      r.AgentID,
			Origin:       r.Origin,
			DeliveryMode: r.DeliveryMode,
			Title:        r.Title,
			TitleLocked:  r.TitleLocked,
			MetadataJSON: r.MetadataJSON,
			CreatedAt:    r.CreatedAt,
			UpdatedAt:    r.UpdatedAt,
			Forks:        forks,
		})
	}
	return out, nil
}

func (a *appArchiveSessionAdapter) ListOwnerEvents(ctx context.Context, ownerID string) ([]archive.EventRecord, error) {
	rows, err := a.store.ListOwnerEventsForArchive(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	out := make([]archive.EventRecord, 0, len(rows))
	for i := range rows {
		r := &rows[i]
		out = append(out, archive.EventRecord{
			ID:                r.ID,
			SessionID:         r.SessionID,
			Sequence:          r.Sequence,
			TurnID:            r.TurnID,
			InvocationID:      r.InvocationID,
			Branch:            r.Branch,
			Author:            r.Author,
			Kind:              r.Kind,
			SchemaVersion:     r.SchemaVersion,
			PayloadJSON:       r.PayloadJSON,
			ProviderUsageJSON: r.ProviderUsageJSON,
			CreatedAt:         r.CreatedAt,
		})
	}
	return out, nil
}

func (a *appArchiveSessionAdapter) ImportSession(ctx context.Context, rec *archive.SessionRecord) (bool, error) {
	return a.store.ImportArchiveSession(ctx, &turnstore.ArchiveSession{
		ID:           rec.ID,
		OwnerID:      rec.OwnerID,
		AgentID:      rec.AgentID,
		Origin:       rec.Origin,
		DeliveryMode: rec.DeliveryMode,
		Title:        rec.Title,
		TitleLocked:  rec.TitleLocked,
		MetadataJSON: rec.MetadataJSON,
		CreatedAt:    rec.CreatedAt,
		UpdatedAt:    rec.UpdatedAt,
	})
}

func (a *appArchiveSessionAdapter) ImportEvent(ctx context.Context, rec *archive.EventRecord) (bool, error) {
	return a.store.ImportArchiveEvent(ctx, &turnstore.ArchiveEvent{
		ID:                rec.ID,
		SessionID:         rec.SessionID,
		Sequence:          rec.Sequence,
		TurnID:            rec.TurnID,
		InvocationID:      rec.InvocationID,
		Branch:            rec.Branch,
		Author:            rec.Author,
		Kind:              rec.Kind,
		SchemaVersion:     rec.SchemaVersion,
		PayloadJSON:       rec.PayloadJSON,
		ProviderUsageJSON: rec.ProviderUsageJSON,
		CreatedAt:         rec.CreatedAt,
	})
}

func (a *appArchiveSessionAdapter) DeleteOwnerSession(ctx context.Context, ownerID, sessionID string) (bool, error) {
	return a.store.DeleteOwnerSessionForArchive(ctx, ownerID, sessionID)
}

func (a *appArchiveSessionAdapter) ImportSessionFork(ctx context.Context, rec *archive.SessionForkRecord) (bool, error) {
	return a.store.ImportArchiveSessionFork(ctx, &turnstore.ArchiveSessionFork{
		ID:                rec.ID,
		SourceSessionID:   rec.SourceSessionID,
		ChildSessionID:    rec.ChildSessionID,
		SourceSequence:    rec.SourceSequence,
		SourceEventDigest: rec.SourceEventDigest,
		IdempotencyKey:    rec.IdempotencyKey,
		CreatedAt:         rec.CreatedAt,
	})
}

func (a *appArchiveSessionAdapter) ListChildForkIDs(ctx context.Context, ownerID, sessionID string) ([]string, error) {
	return a.store.ListChildForkIDsForArchive(ctx, ownerID, sessionID)
}

type appArchiveMemoryAdapter struct {
	store *memory.SQLiteStore
	svc   *memory.Service
}

func (a *appArchiveMemoryAdapter) ListOwnerDocuments(ctx context.Context, ownerID string) ([]archive.MemoryDocumentRecord, error) {
	rows, err := a.store.ListOwnerDocumentsForArchive(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	out := make([]archive.MemoryDocumentRecord, 0, len(rows))
	for i := range rows {
		r := &rows[i]
		out = append(out, archive.MemoryDocumentRecord{
			ID:                 r.ID,
			OwnerID:            r.OwnerID,
			AgentID:            r.AgentID,
			SessionID:          r.SessionID,
			Kind:               r.Kind,
			SourceFromSequence: r.SourceFromSequence,
			SourceToSequence:   r.SourceToSequence,
			Content:            r.Content,
			TrustLabel:         r.TrustLabel,
			PromptVersion:      r.PromptVersion,
			ModelProtocol:      r.ModelProtocol,
			ModelName:          r.ModelName,
			Tainted:            r.Tainted,
			CreatedAt:          r.CreatedAt,
			ExpiresAt:          r.ExpiresAt,
		})
	}
	return out, nil
}

func (a *appArchiveMemoryAdapter) ImportDocument(ctx context.Context, rec *archive.MemoryDocumentRecord) (bool, error) {
	return a.store.ImportArchiveDocument(ctx, &memory.ArchiveDocument{
		ID:                 rec.ID,
		OwnerID:            rec.OwnerID,
		AgentID:            rec.AgentID,
		SessionID:          rec.SessionID,
		Kind:               rec.Kind,
		SourceFromSequence: rec.SourceFromSequence,
		SourceToSequence:   rec.SourceToSequence,
		Content:            rec.Content,
		TrustLabel:         rec.TrustLabel,
		PromptVersion:      rec.PromptVersion,
		ModelProtocol:      rec.ModelProtocol,
		ModelName:          rec.ModelName,
		Tainted:            rec.Tainted,
		CreatedAt:          rec.CreatedAt,
		ExpiresAt:          rec.ExpiresAt,
	})
}

func (a *appArchiveMemoryAdapter) DeleteOwnerDocument(ctx context.Context, ownerID, documentID string) (bool, error) {
	return a.store.DeleteOwnerDocumentForArchive(ctx, ownerID, documentID)
}

func (a *appArchiveMemoryAdapter) RebuildFTS(ctx context.Context) error {
	return a.store.RebuildFTS(ctx)
}

func (a *appArchiveMemoryAdapter) BackfillEmbeddingsOnce(ctx context.Context, maxRows int) (int, error) {
	if a.svc == nil {
		return 0, nil
	}
	return a.svc.BackfillEmbeddingsOnce(ctx, maxRows)
}

type appArchiveProfileAdapter struct {
	store *profile.SQLiteStore
}

func (a *appArchiveProfileAdapter) ListOwnerFacts(ctx context.Context, ownerID string) ([]archive.ProfileFactRecord, error) {
	rows, err := a.store.ListOwnerFactsForArchive(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	out := make([]archive.ProfileFactRecord, 0, len(rows))
	for i := range rows {
		r := &rows[i]
		out = append(out, archive.ProfileFactRecord{
			ID:                      r.ID,
			OwnerID:                 r.OwnerID,
			AgentID:                 r.AgentID,
			Category:                r.Category,
			FactKey:                 r.FactKey,
			FactValue:               r.FactValue,
			ValueDigest:             r.ValueDigest,
			Status:                  r.Status,
			Origin:                  r.Origin,
			OwnerVerified:           r.OwnerVerified,
			Confidence:              r.Confidence,
			ConfidencePolicyVersion: r.ConfidencePolicyVersion,
			ConflictsWithID:         r.ConflictsWithID,
			SupersededByID:          r.SupersededByID,
			ValidFrom:               r.ValidFrom,
			ValidUntil:              r.ValidUntil,
			FadedAt:                 r.FadedAt,
			TaintSource:             r.TaintSource,
			CreatedAt:               r.CreatedAt,
			UpdatedAt:               r.UpdatedAt,
		})
	}
	return out, nil
}

func (a *appArchiveProfileAdapter) ImportFactWithoutLinks(ctx context.Context, rec *archive.ProfileFactRecord) (bool, error) {
	return a.store.ImportArchiveFact(ctx, &profile.ArchiveFact{
		ID:                      rec.ID,
		OwnerID:                 rec.OwnerID,
		AgentID:                 rec.AgentID,
		Category:                rec.Category,
		FactKey:                 rec.FactKey,
		FactValue:               rec.FactValue,
		ValueDigest:             rec.ValueDigest,
		Status:                  rec.Status,
		Origin:                  rec.Origin,
		OwnerVerified:           rec.OwnerVerified,
		Confidence:              rec.Confidence,
		ConfidencePolicyVersion: rec.ConfidencePolicyVersion,
		ConflictsWithID:         rec.ConflictsWithID,
		SupersededByID:          rec.SupersededByID,
		ValidFrom:               rec.ValidFrom,
		ValidUntil:              rec.ValidUntil,
		FadedAt:                 rec.FadedAt,
		TaintSource:             rec.TaintSource,
		CreatedAt:               rec.CreatedAt,
		UpdatedAt:               rec.UpdatedAt,
	})
}

func (a *appArchiveProfileAdapter) UpdateFactLinks(ctx context.Context, ownerID, factID string, conflictsWithID, supersededByID *string) error {
	return a.store.UpdateArchiveFactLinks(ctx, ownerID, factID, conflictsWithID, supersededByID)
}

func (a *appArchiveProfileAdapter) ListOwnerForgetTombstones(ctx context.Context, ownerID string) ([]archive.ProfileForgetTombstoneRecord, error) {
	rows, err := a.store.ListOwnerForgetTombstonesForArchive(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	out := make([]archive.ProfileForgetTombstoneRecord, 0, len(rows))
	for i := range rows {
		r := &rows[i]
		out = append(out, archive.ProfileForgetTombstoneRecord{
			ID:           r.ID,
			OwnerID:      r.OwnerID,
			AgentID:      r.AgentID,
			ScopeKind:    r.ScopeKind,
			Category:     r.Category,
			FactKey:      r.FactKey,
			ValueDigest:  r.ValueDigest,
			EntityKey:    r.EntityKey,
			TopicQuery:   r.TopicQuery,
			SourceCutoff: r.SourceCutoff,
			CreatedAt:    r.CreatedAt,
		})
	}
	return out, nil
}

func (a *appArchiveProfileAdapter) ImportForgetTombstone(ctx context.Context, rec *archive.ProfileForgetTombstoneRecord) (bool, error) {
	return a.store.ImportArchiveForgetTombstone(ctx, &profile.ArchiveForgetTombstone{
		ID:           rec.ID,
		OwnerID:      rec.OwnerID,
		AgentID:      rec.AgentID,
		ScopeKind:    rec.ScopeKind,
		Category:     rec.Category,
		FactKey:      rec.FactKey,
		ValueDigest:  rec.ValueDigest,
		EntityKey:    rec.EntityKey,
		TopicQuery:   rec.TopicQuery,
		SourceCutoff: rec.SourceCutoff,
		CreatedAt:    rec.CreatedAt,
	})
}

func (a *appArchiveProfileAdapter) DeleteDocumentEvidence(ctx context.Context, ownerID, documentID string) error {
	return a.store.DeleteDocumentEvidenceForArchive(ctx, ownerID, documentID)
}

func (a *appArchiveProfileAdapter) DeleteOwnerFact(ctx context.Context, ownerID, factID string) (bool, error) {
	return a.store.DeleteOwnerFactForArchive(ctx, ownerID, factID)
}

func (a *appArchiveProfileAdapter) DeleteOwnerEntity(ctx context.Context, ownerID, entityID string) (bool, error) {
	return a.store.DeleteOwnerEntityForArchive(ctx, ownerID, entityID)
}

func (a *appArchiveProfileAdapter) ListOwnerEvidence(ctx context.Context, ownerID string) ([]archive.ProfileEvidenceRecord, error) {
	rows, err := a.store.ListOwnerEvidenceForArchive(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	out := make([]archive.ProfileEvidenceRecord, 0, len(rows))
	for i := range rows {
		r := &rows[i]
		out = append(out, archive.ProfileEvidenceRecord{
			ID:                    r.ID,
			FactID:                r.FactID,
			SourceEventID:         r.SourceEventID,
			SourceDocID:           r.SourceDocID,
			SourceDigest:          r.SourceDigest,
			ExtractorProvider:     r.ExtractorProvider,
			ExtractorModel:        r.ExtractorModel,
			ExtractorModelVersion: r.ExtractorModelVersion,
			PromptVersion:         r.PromptVersion,
			PromptDigest:          r.PromptDigest,
			ObservedAt:            r.ObservedAt,
		})
	}
	return out, nil
}

func (a *appArchiveProfileAdapter) ImportEvidence(ctx context.Context, rec *archive.ProfileEvidenceRecord) (bool, error) {
	return a.store.ImportArchiveEvidence(ctx, &profile.ArchiveEvidence{
		ID:                    rec.ID,
		FactID:                rec.FactID,
		SourceEventID:         rec.SourceEventID,
		SourceDocID:           rec.SourceDocID,
		SourceDigest:          rec.SourceDigest,
		ExtractorProvider:     rec.ExtractorProvider,
		ExtractorModel:        rec.ExtractorModel,
		ExtractorModelVersion: rec.ExtractorModelVersion,
		PromptVersion:         rec.PromptVersion,
		PromptDigest:          rec.PromptDigest,
		ObservedAt:            rec.ObservedAt,
	})
}

func (a *appArchiveProfileAdapter) DeleteSessionEvidence(ctx context.Context, ownerID, sessionID string) error {
	return a.store.DeleteSessionEvidenceForArchive(ctx, ownerID, sessionID)
}

func (a *appArchiveProfileAdapter) RebuildFTS(ctx context.Context) error {
	return a.store.RebuildFTS(ctx)
}

func (a *appArchiveProfileAdapter) BackfillEmbeddingsOnce(ctx context.Context, maxRows int) (int, error) {
	return a.store.BackfillEmbeddingsOnce(ctx, maxRows)
}

type appArchiveGoalAdapter struct {
	store *goals.SQLiteStore
}

func (a *appArchiveGoalAdapter) ListOwnerGoals(ctx context.Context, ownerID string) ([]archive.GoalRecord, error) {
	rows, err := a.store.ListOwnerGoalsForArchive(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	out := make([]archive.GoalRecord, 0, len(rows))
	for i := range rows {
		r := &rows[i]
		out = append(out, archive.GoalRecord{
			ID:                       r.ID,
			OwnerID:                  r.OwnerID,
			AgentID:                  r.AgentID,
			Title:                    r.Title,
			Intent:                   r.Intent,
			Status:                   r.Status,
			ConstraintsJSON:          r.ConstraintsJSON,
			ResourceKeysJSON:         r.ResourceKeysJSON,
			RequiredDependenciesJSON: r.RequiredDependenciesJSON,
			BudgetMicros:             r.BudgetMicros,
			DeadlineAt:               r.DeadlineAt,
			LeadTimeSeconds:          r.LeadTimeSeconds,
			ActiveEnvelopeID:         r.ActiveEnvelopeID,
			ActivePlanRevision:       r.ActivePlanRevision,
			OriginSessionID:          r.OriginSessionID,
			ReplyChannel:             r.ReplyChannel,
			ReplyAccount:             r.ReplyAccount,
			ReplyChannelID:           r.ReplyChannelID,
			ReplyThreadID:            r.ReplyThreadID,
			TaintedExternal:          r.TaintedExternal,
			PauseReason:              r.PauseReason,
			Summary:                  r.Summary,
			DeadlineRiskAlertedAt:    r.DeadlineRiskAlertedAt,
			ConflictAlertedDigest:    r.ConflictAlertedDigest,
			CreatedAt:                r.CreatedAt,
			UpdatedAt:                r.UpdatedAt,
			CompletedAt:              r.CompletedAt,
		})
	}
	return out, nil
}

func (a *appArchiveGoalAdapter) ImportGoal(ctx context.Context, rec *archive.GoalRecord) (bool, error) {
	return a.store.ImportArchiveGoal(ctx, &goals.ArchiveGoal{
		ID:                       rec.ID,
		OwnerID:                  rec.OwnerID,
		AgentID:                  rec.AgentID,
		Title:                    rec.Title,
		Intent:                   rec.Intent,
		Status:                   rec.Status,
		ConstraintsJSON:          rec.ConstraintsJSON,
		ResourceKeysJSON:         rec.ResourceKeysJSON,
		RequiredDependenciesJSON: rec.RequiredDependenciesJSON,
		BudgetMicros:             rec.BudgetMicros,
		DeadlineAt:               rec.DeadlineAt,
		LeadTimeSeconds:          rec.LeadTimeSeconds,
		ActiveEnvelopeID:         rec.ActiveEnvelopeID,
		ActivePlanRevision:       rec.ActivePlanRevision,
		OriginSessionID:          rec.OriginSessionID,
		ReplyChannel:             rec.ReplyChannel,
		ReplyAccount:             rec.ReplyAccount,
		ReplyChannelID:           rec.ReplyChannelID,
		ReplyThreadID:            rec.ReplyThreadID,
		TaintedExternal:          rec.TaintedExternal,
		PauseReason:              rec.PauseReason,
		Summary:                  rec.Summary,
		DeadlineRiskAlertedAt:    rec.DeadlineRiskAlertedAt,
		ConflictAlertedDigest:    rec.ConflictAlertedDigest,
		CreatedAt:                rec.CreatedAt,
		UpdatedAt:                rec.UpdatedAt,
		CompletedAt:              rec.CompletedAt,
	})
}

func (a *appArchiveGoalAdapter) ListOwnerGoalEnvelopes(ctx context.Context, ownerID string) ([]archive.GoalEnvelopeRecord, error) {
	rows, err := a.store.ListOwnerGoalEnvelopesForArchive(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	out := make([]archive.GoalEnvelopeRecord, 0, len(rows))
	for i := range rows {
		r := &rows[i]
		out = append(out, archive.GoalEnvelopeRecord{
			ID:                    r.ID,
			GoalID:                r.GoalID,
			Revision:              r.Revision,
			AllowedToolsJSON:      r.AllowedToolsJSON,
			AllowedRecipientsJSON: r.AllowedRecipientsJSON,
			AllowedDomainsJSON:    r.AllowedDomainsJSON,
			MaxBudgetMicros:       r.MaxBudgetMicros,
			MaxRuns:               r.MaxRuns,
			MaxStepsPerRun:        r.MaxStepsPerRun,
			Digest:                r.Digest,
			ApprovedBy:            r.ApprovedBy,
			ApprovedAt:            r.ApprovedAt,
			ExpiresAt:             r.ExpiresAt,
			RevokedAt:             r.RevokedAt,
		})
	}
	return out, nil
}

func (a *appArchiveGoalAdapter) ListOwnerGoalPlans(ctx context.Context, ownerID string) ([]archive.GoalPlanRecord, error) {
	rows, err := a.store.ListOwnerGoalPlansForArchive(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	out := make([]archive.GoalPlanRecord, 0, len(rows))
	for i := range rows {
		r := &rows[i]
		out = append(out, archive.GoalPlanRecord{
			ID:                   r.ID,
			GoalID:               r.GoalID,
			Revision:             r.Revision,
			Status:               r.Status,
			Summary:              r.Summary,
			StepsJSON:            r.StepsJSON,
			WorkflowsJSON:        r.WorkflowsJSON,
			WatchersJSON:         r.WatchersJSON,
			ProposedEnvelopeJSON: r.ProposedEnvelopeJSON,
			RenderedPlan:         r.RenderedPlan,
			PlanDigest:           r.PlanDigest,
			ExpansionReasonsJSON: r.ExpansionReasonsJSON,
			TaintedSource:        r.TaintedSource,
			ApprovalRequestedAt:  r.ApprovalRequestedAt,
			ApprovalRemindedAt:   r.ApprovalRemindedAt,
			ApprovedAt:           r.ApprovedAt,
			CreatedAt:            r.CreatedAt,
			UpdatedAt:            r.UpdatedAt,
		})
	}
	return out, nil
}

func (a *appArchiveGoalAdapter) ImportGoalEnvelope(ctx context.Context, rec *archive.GoalEnvelopeRecord) (bool, error) {
	return a.store.ImportArchiveGoalEnvelope(ctx, &goals.ArchiveGoalEnvelope{
		ID:                    rec.ID,
		GoalID:                rec.GoalID,
		Revision:              rec.Revision,
		AllowedToolsJSON:      rec.AllowedToolsJSON,
		AllowedRecipientsJSON: rec.AllowedRecipientsJSON,
		AllowedDomainsJSON:    rec.AllowedDomainsJSON,
		MaxBudgetMicros:       rec.MaxBudgetMicros,
		MaxRuns:               rec.MaxRuns,
		MaxStepsPerRun:        rec.MaxStepsPerRun,
		Digest:                rec.Digest,
		ApprovedBy:            rec.ApprovedBy,
		ApprovedAt:            rec.ApprovedAt,
		ExpiresAt:             rec.ExpiresAt,
		RevokedAt:             rec.RevokedAt,
	})
}

func (a *appArchiveGoalAdapter) ImportGoalPlan(ctx context.Context, rec *archive.GoalPlanRecord) (bool, error) {
	return a.store.ImportArchiveGoalPlan(ctx, &goals.ArchiveGoalPlan{
		ID:                   rec.ID,
		GoalID:               rec.GoalID,
		Revision:             rec.Revision,
		Status:               rec.Status,
		Summary:              rec.Summary,
		StepsJSON:            rec.StepsJSON,
		WorkflowsJSON:        rec.WorkflowsJSON,
		WatchersJSON:         rec.WatchersJSON,
		ProposedEnvelopeJSON: rec.ProposedEnvelopeJSON,
		RenderedPlan:         rec.RenderedPlan,
		PlanDigest:           rec.PlanDigest,
		ExpansionReasonsJSON: rec.ExpansionReasonsJSON,
		TaintedSource:        rec.TaintedSource,
		ApprovalRequestedAt:  rec.ApprovalRequestedAt,
		ApprovalRemindedAt:   rec.ApprovalRemindedAt,
		ApprovedAt:           rec.ApprovedAt,
		CreatedAt:            rec.CreatedAt,
		UpdatedAt:            rec.UpdatedAt,
	})
}

type appArchiveArtifactAdapter struct {
	store *storage.ArtifactArchiveStore
}

func (a *appArchiveArtifactAdapter) ListOwnerArtifacts(ctx context.Context, ownerID string) ([]archive.ArtifactRecord, error) {
	rows, err := a.store.ListOwnerArtifacts(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	out := make([]archive.ArtifactRecord, 0, len(rows))
	for i := range rows {
		r := &rows[i]
		out = append(out, archive.ArtifactRecord{
			ID:           r.ID,
			BlobDigest:   r.BlobDigest,
			MediaType:    r.MediaType,
			ByteSize:     r.ByteSize,
			SessionID:    r.SessionID,
			EventID:      r.EventID,
			Filename:     r.Filename,
			MetadataJSON: r.MetadataJSON,
			CreatedAt:    r.CreatedAt,
		})
	}
	return out, nil
}

func (a *appArchiveArtifactAdapter) ReadBlob(ctx context.Context, digest string) ([]byte, error) {
	return a.store.ReadBlob(ctx, digest)
}

func (a *appArchiveArtifactAdapter) ImportArtifact(ctx context.Context, rec *archive.ArtifactRecord, content []byte) (bool, error) {
	return a.store.ImportArtifact(ctx, &storage.ArchiveArtifact{
		ID:           rec.ID,
		BlobDigest:   rec.BlobDigest,
		MediaType:    rec.MediaType,
		ByteSize:     rec.ByteSize,
		SessionID:    rec.SessionID,
		EventID:      rec.EventID,
		Filename:     rec.Filename,
		MetadataJSON: rec.MetadataJSON,
		CreatedAt:    rec.CreatedAt,
	}, content)
}

func (a *appArchiveArtifactAdapter) DeleteOwnerArtifact(ctx context.Context, ownerID, artifactID string) (deleted bool, unlinked []string, err error) {
	return a.store.DeleteOwnerArtifact(ctx, ownerID, artifactID)
}

func (a *appArchiveArtifactAdapter) DeleteSessionArtifacts(ctx context.Context, ownerID, sessionID string) ([]string, error) {
	return a.store.DeleteSessionArtifacts(ctx, ownerID, sessionID)
}

func (a *appArchiveArtifactAdapter) UnlinkBlobs(relPaths []string) {
	a.store.UnlinkBlobs(relPaths)
}

type appArchiveKnowledgeAdapter struct {
	svc   *knowledge.Service
	store *knowledge.SQLiteStore
}

func (a *appArchiveKnowledgeAdapter) RebuildIndex(ctx context.Context) (int, error) {
	if a.svc != nil {
		report, err := a.svc.Rebuild(ctx)
		if err != nil {
			return 0, err
		}
		return report.IndexedChunks, nil
	}
	if a.store != nil {
		report, err := a.store.RebuildIndex(ctx)
		if err != nil {
			return 0, err
		}
		return report.IndexedChunks, nil
	}
	return 0, nil
}

type reviewerModuleWiring struct {
	cfg           *appconfig.Config
	db            *sql.DB
	broadcaster   *broadcast.Broadcaster
	ledger        *usage.Ledger
	prices        *usage.PriceRegistry
	models        harness.ModelSource
	broker        *toolbroker.Broker
	staticCatalog reviewer.TargetCatalog
	approvers     []approvalAdapter
	dataDir       string
	clock         durable.Clock
	logger        *slog.Logger
}

func buildReviewerModule(w *reviewerModuleWiring) (*reviewer.Module, error) {
	if w == nil || w.cfg == nil || w.db == nil {
		return nil, errors.New("reviewer wiring requires config and database")
	}
	var modelsPort reviewer.ModelPort
	if w.models != nil {
		modelsPort = &reviewerModelsAdapter{
			cfg:    w.cfg,
			models: w.models,
			prices: w.prices,
		}
	}
	var catalogPort reviewer.TargetCatalog
	switch {
	case w.broker != nil:
		catalogPort = &reviewerCatalogAdapter{broker: w.broker}
	case w.staticCatalog != nil:
		catalogPort = w.staticCatalog
	}
	var digestSender reviewer.DigestSender
	if w.broadcaster != nil || len(w.approvers) > 0 {
		digestSender = &reviewerDigestSenderAdapter{
			broadcaster: w.broadcaster,
			approvers:   w.approvers,
			alias:       w.cfg.Proactive.DestinationAlias,
		}
	}
	var installKey []byte
	if w.dataDir != "" {
		if confirmer, cErr := operation.NewConfirmer(w.dataDir); cErr == nil {
			if key, kErr := confirmer.KeyBytes(); kErr == nil {
				installKey = key
			}
		}
	}
	vault := resolvedAllSecrets(w.cfg)
	var secretVault secret.Screen
	if vault != nil {
		secretVault = vault
	}
	return reviewer.New(&reviewer.Deps{
		DB:            w.db,
		Config:        w.cfg.Reviewer,
		OwnerTimezone: w.cfg.Proactive.Timezone,
		Models:        modelsPort,
		Catalog:       catalogPort,
		Budget:        w.ledger,
		DigestSender:  digestSender,
		InstallKey:    installKey,
		SecretValues: func() []string {
			return configuredToolSecrets(w.cfg.Tools)
		},
		SecretVault: secretVault,
		Clock:       w.clock,
		Logger:      w.logger,
	})
}

type staticReviewerCatalog struct {
	entries map[string]reviewer.TargetInfo
}

func newStaticReviewerCatalog() reviewer.TargetCatalog {
	entries := map[string]reviewer.TargetInfo{}
	defs := appconfig.BuiltinToolDefinitions()
	for i := range defs {
		entries[defs[i].Name] = reviewer.DefinitionTargetInfo(&defs[i])
	}
	for _, cat := range operationCatalogs() {
		for i := range cat.Descriptors {
			desc := &cat.Descriptors[i]
			eligible := desc.Risk != operation.RiskTrustGrant &&
				desc.Risk != operation.RiskDestructive &&
				!desc.FreshApproval &&
				desc.Confirmation != operation.ConfirmPreviewUntilApply &&
				desc.ActionCategory != tools.ActionCategoryPurchase &&
				desc.ActionCategory != tools.ActionCategoryOutboundCall &&
				!strings.HasPrefix(desc.ID, "reviewer.")
			info := reviewer.TargetInfo{
				Found:         true,
				Eligible:      eligible,
				HasParameters: len(desc.Params) > 0,
			}
			entries[desc.ID] = info
			entries[operation.ToolName(desc.ID)] = info
		}
	}
	return &staticReviewerCatalog{entries: entries}
}

func (c *staticReviewerCatalog) LookupTarget(target string) reviewer.TargetInfo {
	if c == nil {
		return reviewer.TargetInfo{}
	}
	return c.entries[target]
}

type reviewerModelsAdapter struct {
	cfg    *appconfig.Config
	models harness.ModelSource
	prices *usage.PriceRegistry
}

func (a *reviewerModelsAdapter) InvokeZeroTool(ctx context.Context, req *reviewer.ModelCallRequest) (reviewer.ModelCallResult, error) {
	if a.models == nil || a.cfg == nil || req == nil {
		return reviewer.ModelCallResult{}, errors.New("reviewer model runner is unavailable")
	}
	modelDefID, resolvedModelName, err := model.ResolveRouteTarget(a.cfg.Models, a.cfg.ModelRoutes, strings.TrimSpace(req.Route))
	if err != nil {
		var ok bool
		modelDefID, resolvedModelName, ok = model.ResolveDefaultTarget(a.cfg.Models, a.cfg.ModelRoutes)
		if !ok {
			return reviewer.ModelCallResult{}, err
		}
	}
	llmModel, err := a.models.LLM(ctx, resolvedModelName)
	if err != nil {
		return reviewer.ModelCallResult{}, fmt.Errorf("resolve reviewer model %q: %w", resolvedModelName, err)
	}
	if modelDefID == "" {
		modelDefID = resolveModelDefIDForName(a.cfg, strings.TrimSpace(req.Route), resolvedModelName)
	}
	attr := &usage.Attribution{
		AgentID:        auraagent.DefaultID,
		PrincipalID:    principal.OwnerID,
		PrincipalClass: string(principal.ClassOwner),
		BudgetPool:     usage.PoolReviewer,
	}
	callCtx := usage.WithAttribution(ctx, attr)

	maxTokens := req.MaxTokens
	if maxTokens <= 0 || maxTokens > 4096 {
		maxTokens = 512
	}
	var temperature float32
	genCfg := &aurallm.GenerateContentConfig{
		Temperature:     &temperature,
		MaxOutputTokens: int32(maxTokens),
	}
	if strings.TrimSpace(req.System) != "" {
		genCfg.SystemInstruction = aurallm.NewContentFromText(req.System, aurallm.RoleUser)
	}
	callCtx = model.EnsureSessionID(callCtx, "bg:action-reviewer")
	var collected strings.Builder
	var promptTokens, completionTokens int64
	for resp, rerr := range llmModel.GenerateContent(callCtx, &aurallm.LLMRequest{
		Contents: []*aurallm.Content{{
			Role:  aurallm.RoleUser,
			Parts: []*aurallm.Part{{Text: req.Prompt}},
		}},
		Config: genCfg,
	}, false) {
		if rerr != nil {
			return reviewer.ModelCallResult{}, rerr
		}
		if resp == nil {
			continue
		}
		if resp.UsageMetadata != nil {
			promptTokens = int64(resp.UsageMetadata.PromptTokenCount)
			completionTokens = int64(resp.UsageMetadata.CandidatesTokenCount)
		}
		if resp.Content != nil {
			for _, part := range resp.Content.Parts {
				if part != nil && part.Text != "" {
					collected.WriteString(part.Text)
				}
			}
		}
	}
	var costMicros int64
	if a.prices != nil {
		if price, pErr := a.prices.At(modelDefID, a.cfg.Usage.Currency, time.Now().UTC()); pErr == nil && price != nil {
			costMicros = price.CostMicros(&usage.Usage{
				InputTokens:  promptTokens,
				OutputTokens: completionTokens,
			})
		}
	}
	return reviewer.ModelCallResult{
		Text:              collected.String(),
		ModelDefinitionID: modelDefID,
		CostMicros:        costMicros,
	}, nil
}

type reviewerCatalogAdapter struct {
	broker *toolbroker.Broker
}

func (a *reviewerCatalogAdapter) LookupTarget(target string) reviewer.TargetInfo {
	if a == nil || a.broker == nil {
		return reviewer.TargetInfo{}
	}
	if def, ok := a.broker.Definition(target, tools.Version); ok {
		return reviewer.DefinitionTargetInfo(&def)
	}
	toolName := operation.ToolName(target)
	if def, ok := a.broker.Definition(toolName, tools.Version); ok {
		return reviewer.DefinitionTargetInfo(&def)
	}
	return reviewer.TargetInfo{}
}

type digestButtonSender interface {
	SendDigestMessage(ctx context.Context, text string, buttons []approval.InlineButton) error
}

type reviewerDigestSenderAdapter struct {
	broadcaster *broadcast.Broadcaster
	approvers   []approvalAdapter
	alias       string
}

func (a *reviewerDigestSenderAdapter) SendDigest(ctx context.Context, digest *reviewer.RenderedDigest) error {
	if a == nil {
		return errors.New("reviewer digest sender is not initialized")
	}
	if digest == nil {
		return nil
	}
	var buttons []approval.InlineButton
	for i := range digest.Groups {
		grp := &digest.Groups[i]
		if grp.UndoCallback == "" {
			continue
		}
		shortID := grp.RuleID
		if len(shortID) > 12 {
			shortID = shortID[:12]
		}
		buttons = append(buttons, approval.InlineButton{
			Label:        "Undo rule " + shortID,
			CallbackData: grp.UndoCallback,
		})
	}
	sentDirect := false
	for _, ap := range a.approvers {
		if sender, ok := ap.(digestButtonSender); ok {
			if err := sender.SendDigestMessage(ctx, digest.Text, buttons); err == nil {
				sentDirect = true
			}
		}
	}
	if sentDirect || a.broadcaster == nil || strings.TrimSpace(a.alias) == "" {
		return nil
	}
	_, _, err := a.broadcaster.Submit(ctx, &broadcast.Notification{
		Producer:         "reviewer",
		IdempotencyKey:   "rvdig-" + digest.GeneratedAt.UTC().Format("20060102T150405Z"),
		Priority:         broadcast.PriorityInfo,
		DestinationAlias: a.alias,
		ContentJSON:      notifyContentJSON(digest.Text),
		CreatedAt:        digest.GeneratedAt.UTC(),
	})
	return err
}

type smarthomeModuleWiring struct {
	cfg         *appconfig.Config
	db          *sql.DB
	broadcaster *broadcast.Broadcaster
	effects     *effect.Executor
	sessions    turnstore.SessionService
	engine      *runtimeengine.Engine
	scripts     smarthome.ScriptEvaluator
	triggerPin  smarthome.TriggerPinResolver
	canvasSvc   *canvas.Service
	haltGate    smarthome.HaltGate
	vault       *secret.Vault
	now         func() time.Time
	logger      *slog.Logger
}

func buildSmartHomeModule(w *smarthomeModuleWiring) (*smarthome.Module, error) {
	if w == nil || w.cfg == nil || w.db == nil {
		return nil, errors.New("smarthome wiring requires config and database")
	}
	var notifier smarthome.Notifier
	if w.broadcaster != nil {
		notifier = &smarthomeNotifier{broadcaster: w.broadcaster}
	}
	var sessions smarthome.SessionEnsurer
	if w.sessions != nil {
		sessions = &smarthomeSessionEnsurer{sessions: w.sessions}
	}
	var escalator smarthome.EscalationRunner
	if w.engine != nil {
		escalator = &smarthomeEscalationRunner{
			engine:   w.engine,
			sessions: w.sessions,
		}
	}
	var canvasPresenter smarthome.CanvasPresenter
	if w.canvasSvc != nil {
		canvasPresenter = &smarthomeCanvasPresenter{svc: w.canvasSvc}
	}
	return smarthome.New(&smarthome.ModuleDeps{
		Config:     w.cfg.SmartHome,
		DB:         w.db,
		Vault:      w.vault,
		Effects:    w.effects,
		Sessions:   sessions,
		Notifier:   notifier,
		OwnerDest:  &proactiveOwnerDest{broadcaster: w.broadcaster, cfg: &w.cfg.Broadcast},
		Escalator:  escalator,
		Scripts:    w.scripts,
		TriggerPin: w.triggerPin,
		Canvas:     canvasPresenter,
		HaltGate:   w.haltGate,
		Now:        w.now,
		Logger:     w.logger,
	})
}

func registerSmartHomeReconcilers(reg *effect.ReconcilerRegistry, mod *smarthome.Module) error {
	if reg == nil || mod == nil || mod.Reconciler() == nil {
		return nil
	}
	shRec := mod.Reconciler()
	for _, target := range []struct {
		provider  string
		operation string
	}{
		{provider: "operation", operation: "aura_home_actuate"},
		{provider: "operation", operation: "aura_home_security_actuate"},
		{provider: "operation", operation: "home.actuate"},
		{provider: "operation", operation: "home.security-actuate"},
		{provider: smarthome.ProviderNameDirectActuate, operation: smarthome.OperationNameDirectActuate},
	} {
		if err := reg.Register(target.provider, target.operation, nil, shRec); err != nil {
			return err
		}
	}
	return nil
}

type smarthomeNotifier struct {
	broadcaster *broadcast.Broadcaster
}

func (n *smarthomeNotifier) Notify(ctx context.Context, req *smarthome.NotifyRequest) (string, error) {
	if req == nil || n.broadcaster == nil {
		return "", errors.New("smarthome notifier is not wired")
	}
	text := req.Body
	if strings.TrimSpace(req.Title) != "" {
		text = strings.TrimSpace(req.Title) + "\n\n" + strings.TrimSpace(req.Body)
	}
	item, _, err := n.broadcaster.Submit(ctx, &broadcast.Notification{
		Producer:         "smarthome",
		IdempotencyKey:   req.IdempotencyKey,
		Priority:         req.Priority,
		DestinationAlias: req.DestinationAlias,
		ContentJSON:      notifyContentJSON(text),
		CreatedAt:        time.Now().UTC(),
		Tainted:          req.Tainted,
	})
	if err != nil {
		return "", err
	}
	return item.ID, nil
}

type smarthomeSessionEnsurer struct {
	sessions turnstore.SessionService
}

func (s *smarthomeSessionEnsurer) EnsureSession(ctx context.Context, sessionID string) error {
	return ensureCronSession(ctx, s.sessions, sessionID)
}

type smarthomeEscalationRunner struct {
	engine   *runtimeengine.Engine
	sessions turnstore.SessionService
}

func (r *smarthomeEscalationRunner) RunEscalation(ctx context.Context, req *smarthome.EscalationRequest) (smarthome.EscalationDecision, error) {
	if r.engine == nil || req == nil {
		return smarthome.EscalationDecision{}, errors.New("smarthome escalation runner is not wired")
	}
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return smarthome.EscalationDecision{}, fmt.Errorf("generate smarthome session id: %w", err)
	}
	sessionID := "smarthome:escalate:" + hex.EncodeToString(buf)
	if r.sessions != nil {
		if err := ensureCronSession(ctx, r.sessions, sessionID); err != nil {
			return smarthome.EscalationDecision{}, err
		}
	}
	prompt := strings.TrimSpace(req.Prompt)
	if strings.TrimSpace(req.WrappedData) != "" {
		prompt += "\n\n" + req.WrappedData
	}
	turnReq := &turn.TurnRequest{
		SessionID:        sessionID,
		PrincipalID:      principal.OwnerID,
		PrincipalClass:   principal.ClassOwner,
		Origin:           turn.OriginProactive,
		BudgetPool:       usage.PoolProactive,
		BudgetScopeKey:   req.BudgetScopeKey,
		Parts:            []runtimeingress.InputPart{{Text: prompt}},
		IdempotencyKey:   sessionID,
		InputTainted:     true,
		InputTaintSource: turn.TaintSourceSmartHome,
		ToolRestriction:  &turn.ToolRestriction{},
	}
	var stream []terminal.Event
	var failedCode string
	var cancelled bool
	var completed bool
	for event, err := range r.engine.Run(ctx, turnReq) {
		if err != nil {
			if fault.HasCode(err, usage.ErrorCodePoolBudgetExceeded) || fault.HasCode(err, usage.ErrorCodeBudgetExceeded) || fault.HasCode(err, turn.ErrorCodeBudgetExhausted) {
				return smarthome.EscalationDecision{}, fault.Wrap(usage.ErrorCodePoolBudgetExceeded, "proactive budget exhausted", err)
			}
			return smarthome.EscalationDecision{}, err
		}
		switch event.Kind {
		case turn.EventKindTurnFailed:
			failedCode = extractTurnFailedCode(event.Payload)
		case turn.EventKindTurnCancelled:
			cancelled = true
		case turn.EventKindTurnCompleted:
			completed = true
		}
		stream = append(stream, terminal.Event{Kind: event.Kind, Author: event.Author, TurnID: event.TurnID, Payload: event.Payload})
	}
	if cancelled {
		return smarthome.EscalationDecision{}, context.Canceled
	}
	if failedCode != "" {
		if failedCode == string(turn.ErrorCodeBudgetExhausted) {
			return smarthome.EscalationDecision{}, fault.New(usage.ErrorCodePoolBudgetExceeded, "proactive budget exhausted")
		}
		return smarthome.EscalationDecision{}, fault.New(smarthome.ErrorCodeUnavailable, "smarthome escalation turn failed: "+failedCode)
	}
	text, _, terminalReached := terminal.PlainRenderer{}.RenderTurn(stream)
	if !terminalReached || !completed {
		return smarthome.EscalationDecision{}, errors.New("smarthome escalation turn ended before completion")
	}
	trimmed := strings.TrimSpace(text)
	var decision smarthome.EscalationDecision
	if err := json.Unmarshal([]byte(trimmed), &decision); err == nil {
		return decision, nil
	}
	return smarthome.EscalationDecision{
		Alert:    trimmed != "",
		Priority: smarthome.PriorityWarning,
		Summary:  trimmed,
	}, nil
}

type smarthomeCanvasPresenter struct {
	svc *canvas.Service
}

func (p *smarthomeCanvasPresenter) PresentHomePanel(ctx context.Context, snap *smarthome.CanvasPanelSnapshot) error {
	if p == nil || p.svc == nil {
		return errors.New("smarthome canvas presenter is not initialized")
	}
	if snap == nil {
		return nil
	}
	components := make([]canvas.Component, 0, 3)
	if snap.CalloutText != "" {
		components = append(components, canvas.Component{
			Type: canvas.ComponentCallout,
			Body: snap.CalloutText,
			Tone: canvas.Tone(snap.CalloutTone),
		})
	}
	if len(snap.Metrics) > 0 {
		items := make([]canvas.MetricItem, 0, len(snap.Metrics))
		for _, m := range snap.Metrics {
			items = append(items, canvas.MetricItem{
				Label: m.Label,
				Value: m.Value,
				Tone:  canvas.Tone(m.Tone),
			})
		}
		components = append(components, canvas.Component{
			Type:        canvas.ComponentMetricRow,
			MetricItems: items,
		})
	}
	if len(snap.Devices) > 0 {
		rows := make([][]string, 0, len(snap.Devices))
		for _, d := range snap.Devices {
			rows = append(rows, []string{d.Name, d.Area, d.State})
		}
		components = append(components, canvas.Component{
			Type:      canvas.ComponentTable,
			Headers:   []string{"Device", "Area", "State"},
			TableRows: rows,
		})
	}
	_, err := p.svc.Present(ctx, &canvas.PresentInput{
		PanelID:    snap.PanelID,
		OwnerID:    principal.OwnerID,
		Scope:      snap.Scope,
		Kind:       canvas.PanelKind(snap.Kind),
		Title:      snap.Title,
		Subtitle:   snap.Subtitle,
		Status:     canvas.PanelStatus(snap.Status),
		Components: components,
	})
	return err
}

type lateReviewerUndo struct {
	mu  sync.RWMutex
	mod *reviewer.Module
}

func (l *lateReviewerUndo) Bind(mod *reviewer.Module) {
	l.mu.Lock()
	l.mod = mod
	l.mu.Unlock()
}

func (l *lateReviewerUndo) Handle(ctx context.Context, payload string, actorClass principal.Class, actorID string) (string, error) {
	l.mu.RLock()
	mod := l.mod
	l.mu.RUnlock()
	if mod == nil {
		return "", errors.New("reviewer is unavailable")
	}
	rule, err := mod.HandleUndoCallback(ctx, payload, actorClass, actorID)
	if err != nil {
		return "", err
	}
	return "Disabled reviewer rule " + rule.Name, nil
}

type appReviewerControlAdapter struct {
	mod *reviewer.Module
}

func newAppReviewerControlAdapter(mod *reviewer.Module) appchannel.ReviewerControl {
	if mod == nil {
		return nil
	}
	return &appReviewerControlAdapter{mod: mod}
}

func (a *appReviewerControlAdapter) UndoRule(ctx context.Context, ruleID, reason, actor string) (appchannel.ReviewerRuleUndoResult, error) {
	rule, err := a.mod.UndoRule(ctx, ruleID, "", reason, actor)
	if err != nil {
		if fault.HasCode(err, reviewer.ErrorCodeNotFound) {
			return appchannel.ReviewerRuleUndoResult{}, fault.New(appchannel.ErrorCodeNotFound, "reviewer rule not found")
		}
		return appchannel.ReviewerRuleUndoResult{}, err
	}
	return appchannel.ReviewerRuleUndoResult{
		RuleID:    rule.ID,
		Enabled:   rule.Enabled,
		RevokedAt: rule.RevokedAt,
	}, nil
}

func (a *appReviewerControlAdapter) Pause(ctx context.Context, actor string) (appchannel.ReviewerPauseResult, error) {
	st, err := a.mod.Pause(ctx, actor)
	if err != nil {
		return appchannel.ReviewerPauseResult{}, err
	}
	return appchannel.ReviewerPauseResult{
		Paused:   st.Paused,
		PausedAt: st.PausedAt,
	}, nil
}

func (a *appReviewerControlAdapter) Resume(ctx context.Context, actor string) (appchannel.ReviewerPauseResult, error) {
	st, err := a.mod.Resume(ctx, actor)
	if err != nil {
		return appchannel.ReviewerPauseResult{}, err
	}
	return appchannel.ReviewerPauseResult{
		Paused: st.Paused,
	}, nil
}

type lateActionReviewer struct {
	mu  sync.RWMutex
	mod toolbroker.ActionReviewer
}

func (l *lateActionReviewer) Bind(mod toolbroker.ActionReviewer) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.mod = mod
	l.mu.Unlock()
}

func (l *lateActionReviewer) Review(ctx context.Context, req *toolbroker.ReviewRequest) (toolbroker.ReviewResult, error) {
	if l == nil {
		return toolbroker.ReviewResult{Verdict: toolbroker.ReviewerEscalate}, errors.New("action reviewer is not initialized")
	}
	l.mu.RLock()
	mod := l.mod
	l.mu.RUnlock()
	if mod == nil {
		return toolbroker.ReviewResult{Verdict: toolbroker.ReviewerEscalate}, nil
	}
	return mod.Review(ctx, req)
}

func (l *lateActionReviewer) LinkEffectIntent(ctx context.Context, decisionID, effectIntentID string) error {
	if l == nil {
		return errors.New("action reviewer is not initialized")
	}
	l.mu.RLock()
	mod := l.mod
	l.mu.RUnlock()
	if mod == nil {
		return nil
	}
	return mod.LinkEffectIntent(ctx, decisionID, effectIntentID)
}

func (l *lateActionReviewer) ObserveOwnerDecision(ctx context.Context, prompt *toolbroker.ApprovalPrompt, approved bool) {
	if l == nil {
		return
	}
	l.mu.RLock()
	mod := l.mod
	l.mu.RUnlock()
	if mod != nil {
		mod.ObserveOwnerDecision(ctx, prompt, approved)
	}
}

type deferredAppNodeTransport struct {
	srv atomic.Pointer[appchannel.Server]
}

func (d *deferredAppNodeTransport) SendToDevice(ctx context.Context, deviceID string, frame *turn.HubFrame) error {
	if s := d.srv.Load(); s != nil && s.Handler() != nil {
		return s.Handler().SendToDevice(ctx, deviceID, frame)
	}
	return fault.New(nodes.ErrorCodeNodeOffline, "app server is not running")
}

func (d *deferredAppNodeTransport) IsDeviceOnline(deviceID string) bool {
	if s := d.srv.Load(); s != nil && s.Handler() != nil {
		return s.Handler().IsDeviceOnline(deviceID)
	}
	return false
}

type appPersonaAudienceLookup struct {
	registry *auraagent.Registry
}

func (l *appPersonaAudienceLookup) IsOwnerAudience(personaID string) bool {
	if l == nil || l.registry == nil || strings.TrimSpace(personaID) == "" {
		return false
	}
	def, ok := l.registry.Lookup(personaID)
	return ok && def.Audience == auraagent.AudienceOwner
}

type nodesModuleWiring struct {
	cfg               nodes.Config
	db                *sql.DB
	devices           *appdevice.Store
	identity          *appdevice.ServerIdentity
	transport         nodes.Transport
	approvalCards     durable.ApprovalCardStore
	onApprovalOpened  func(ctx context.Context, card *durable.ApprovalCard)
	artifacts         storage.ArtifactStore
	registry          *auraagent.Registry
	haltGate          nodes.HaltGate
	presencePublisher func(ownerID string, frame *turn.HubFrame)
	meshStatusLookup  func(ctx context.Context, ownerID, meshNodeID string) string
	onDevicePanic     func(ctx context.Context, ownerID, deviceID string)
	secrets           func() []string
	clock             func() time.Time
	logger            *slog.Logger
}

func buildNodesModule(w *nodesModuleWiring) (*nodes.Module, error) {
	if w == nil || w.db == nil {
		return nil, errors.New("nodes wiring requires database")
	}
	var pushCallback func(ctx context.Context, deviceID, reason string)
	store, err := nodes.NewStore(w.db, nodes.StoreOptions{
		ApprovalCards:    w.approvalCards,
		OnApprovalOpened: w.onApprovalOpened,
		Clock:            w.clock,
		OnPolicyUpdated: func(ctx context.Context, deviceID, reason string) {
			if pushCallback != nil {
				pushCallback(ctx, deviceID, reason)
			}
		},
	})
	if err != nil {
		return nil, err
	}
	var devLookup nodes.DeviceLookup
	if w.devices != nil {
		devLookup = w.devices
	}
	var signer nodes.Signer
	if w.identity != nil {
		signer = w.identity
	}
	edgeTriage := privacy.NewEdgeTriageService(funcSecretScreen(w.secrets), func(ctx context.Context, ev privacy.EdgeTriageEvent) error {
		if w.logger != nil {
			w.logger.InfoContext(ctx, "edge triage advisory event received",
				"component", "privacy",
				"event_id", ev.EventID,
				"device_id", ev.DeviceID,
				"intent_class", ev.IntentClass,
				"tainted", ev.Tainted,
			)
		}
		return nil
	})
	var personaAudience nodes.PersonaAudienceLookup
	if w.registry != nil {
		personaAudience = &appPersonaAudienceLookup{registry: w.registry}
	}
	svc, err := nodes.NewService(&nodes.ServiceOptions{
		Config:            w.cfg,
		Store:             store,
		Devices:           devLookup,
		Transport:         w.transport,
		Signer:            signer,
		Artifacts:         w.artifacts,
		PersonaAudience:   personaAudience,
		HaltGate:          w.haltGate,
		PresencePublisher: w.presencePublisher,
		MeshStatusLookup:  w.meshStatusLookup,
		OnDevicePanic:     w.onDevicePanic,
		Secrets:           w.secrets,
		EdgeTriage:        edgeTriage,
		Clock:             w.clock,
		Logger:            w.logger,
	})
	if err != nil {
		return nil, err
	}
	pushCallback = svc.PushPolicyUpdated
	return nodes.NewModule(svc)
}

type appNodeServiceAdapter struct {
	svc *nodes.Service
}

func newAppNodeServiceAdapter(svc *nodes.Service) appchannel.NodeService {
	if svc == nil {
		return nil
	}
	return &appNodeServiceAdapter{svc: svc}
}

func (a *appNodeServiceAdapter) ListCapabilities(ctx context.Context, dev *appdevice.Device, targetDeviceID string) (string, json.RawMessage, error) {
	deviceID, caps, err := a.svc.ListCapabilitiesAppAPI(ctx, dev, targetDeviceID)
	if err != nil {
		return "", nil, err
	}
	if caps == nil {
		caps = []nodes.CapabilityRecord{}
	}
	raw, err := json.Marshal(caps)
	if err != nil {
		return "", nil, err
	}
	return deviceID, raw, nil
}

func (a *appNodeServiceAdapter) EnableCapability(ctx context.Context, dev *appdevice.Device, targetDeviceID, capabilityID, policy string, cfg json.RawMessage) (json.RawMessage, error) {
	rec, _, err := a.svc.EnableCapabilityAppAPI(ctx, dev, targetDeviceID, capabilityID, policy, cfg)
	if err != nil {
		return nil, err
	}
	return json.Marshal(rec)
}

func (a *appNodeServiceAdapter) DisableCapability(ctx context.Context, dev *appdevice.Device, targetDeviceID, capabilityID string) (string, error) {
	return a.svc.DisableCapabilityAppAPI(ctx, dev, targetDeviceID, capabilityID)
}

func (a *appNodeServiceAdapter) ListAudit(ctx context.Context, dev *appdevice.Device, deviceID, capabilityID string, limit int) (json.RawMessage, error) {
	entries, err := a.svc.ListAuditAppAPI(ctx, dev, deviceID, capabilityID, limit)
	if err != nil {
		return nil, err
	}
	if entries == nil {
		entries = []nodes.UsageLogRecord{}
	}
	return json.Marshal(entries)
}

func (a *appNodeServiceAdapter) UploadCaptureArtifact(ctx context.Context, dev *appdevice.Device, intentID, commandID, mediaType string, body io.Reader) (json.RawMessage, error) {
	res, err := a.svc.UploadCaptureArtifact(ctx, dev, intentID, commandID, mediaType, body)
	if err != nil {
		return nil, err
	}
	return json.Marshal(res)
}

func (a *appNodeServiceAdapter) IngestEventBatch(ctx context.Context, dev *appdevice.Device, rawEvents json.RawMessage) (json.RawMessage, error) {
	var events []nodes.EventFrame
	if err := json.Unmarshal(rawEvents, &events); err != nil {
		return nil, fault.New(nodes.ErrorCodeInvalidArgument, "invalid events array")
	}
	results, err := a.svc.IngestEventBatch(ctx, dev, events)
	if err != nil {
		return nil, err
	}
	return json.Marshal(results)
}

func (a *appNodeServiceAdapter) ListTargets(ctx context.Context, dev *appdevice.Device) (json.RawMessage, error) {
	targets, err := a.svc.ListTargetsAppAPI(ctx, dev)
	if err != nil {
		return nil, err
	}
	if targets == nil {
		targets = []nodes.NodeTargetView{}
	}
	return json.Marshal(targets)
}

func (a *appNodeServiceAdapter) ApproveWorkspace(ctx context.Context, dev *appdevice.Device, targetDeviceID, alias string) (json.RawMessage, error) {
	ws, card, err := a.svc.ApproveWorkspaceAppAPI(ctx, dev, targetDeviceID, alias)
	if err != nil {
		return nil, err
	}
	tokenID := ""
	var expiresAt time.Time
	if card != nil {
		tokenID = card.TokenID
		expiresAt = card.ExpiresAt
	}
	return json.Marshal(struct {
		DeviceID        string    `json:"device_id"`
		WorkspaceAlias  string    `json:"workspace_alias"`
		ApprovalTokenID string    `json:"approval_token_id"`
		ExpiresAt       time.Time `json:"expires_at"`
	}{
		DeviceID:        ws.DeviceID,
		WorkspaceAlias:  ws.WorkspaceAlias,
		ApprovalTokenID: tokenID,
		ExpiresAt:       expiresAt,
	})
}

func (a *appNodeServiceAdapter) DisableWorkspace(ctx context.Context, dev *appdevice.Device, targetDeviceID, alias string) (json.RawMessage, error) {
	ws, err := a.svc.DisableWorkspaceAppAPI(ctx, dev, targetDeviceID, alias)
	if err != nil {
		return nil, err
	}
	return json.Marshal(struct {
		DeviceID       string `json:"device_id"`
		WorkspaceAlias string `json:"workspace_alias"`
		OwnerEnabled   bool   `json:"owner_enabled"`
	}{
		DeviceID:       ws.DeviceID,
		WorkspaceAlias: ws.WorkspaceAlias,
		OwnerEnabled:   ws.OwnerEnabled,
	})
}

func (a *appNodeServiceAdapter) PanicNode(ctx context.Context, dev *appdevice.Device, targetDeviceID string) (json.RawMessage, error) {
	node, err := a.svc.PanicAppAPI(ctx, dev, targetDeviceID)
	if err != nil {
		return nil, err
	}
	return json.Marshal(struct {
		DeviceID    string `json:"device_id"`
		PanicHalted bool   `json:"panic_halted"`
	}{
		DeviceID:    node.DeviceID,
		PanicHalted: node.PanicHalted,
	})
}

func (a *appNodeServiceAdapter) ResumeNode(ctx context.Context, dev *appdevice.Device, targetDeviceID string) (json.RawMessage, error) {
	node, err := a.svc.ResumeAppAPI(ctx, dev, targetDeviceID)
	if err != nil {
		return nil, err
	}
	return json.Marshal(struct {
		DeviceID    string `json:"device_id"`
		PanicHalted bool   `json:"panic_halted"`
	}{
		DeviceID:    node.DeviceID,
		PanicHalted: node.PanicHalted,
	})
}

func (a *appNodeServiceAdapter) PreflightTarget(ctx context.Context, dev *appdevice.Device, deviceID, workspaceAlias string) (*appchannel.NodePreflightResult, error) {
	if a == nil || a.svc == nil || dev == nil {
		return nil, fault.New(nodes.ErrorCodeRemoteNodeOffline, "nodes service is unavailable")
	}
	res, err := a.svc.PreflightTarget(ctx, dev.OwnerID, deviceID, workspaceAlias)
	var out *appchannel.NodePreflightResult
	if res != nil {
		out = &appchannel.NodePreflightResult{
			DeviceID:   res.DeviceID,
			DeviceName: res.DeviceName,
			Reason:     res.Reason,
		}
	}
	return out, err
}

func settleUnifiedDevicePairing(ctx context.Context, nodesMod *nodes.Module, meshMod *mesh.Module, ev *appdevice.PairingSettledEvent) (*appdevice.MeshBootstrapBundle, error) {
	if ev == nil {
		return nil, fault.New(appdevice.ErrorCodeInvalidArgument, "pairing settled event is required")
	}
	meshNodeID := ""
	var bootstrap *appdevice.MeshBootstrapBundle
	if ev.MeshEnroll != nil {
		if meshMod == nil || meshMod.Service() == nil || !meshMod.Service().Enabled() {
			return nil, fault.New(mesh.ErrorCodeDisabled, "mesh is disabled on this station")
		}
		meshNodeID = ev.MeshEnroll.NodeID
		b, err := meshMod.Service().EnrollStandbyPeerWithBootstrap(ctx, ev.OwnerID, &mesh.ApprovePeerRequest{
			NodeID:       ev.MeshEnroll.NodeID,
			Name:         ev.MeshEnroll.NodeName,
			Role:         mesh.RoleStandby,
			SigAlg:       ev.MeshEnroll.SigAlg,
			PubKeySigB64: ev.MeshEnroll.PubKeySigB64,
			KEMAlg:       ev.MeshEnroll.KEMAlg,
			PubKeyKEMB64: ev.MeshEnroll.PubKeyKEMB64,
			Endpoint:     ev.MeshEnroll.Endpoint,
		})
		if err != nil {
			return nil, err
		}
		if b != nil {
			bootstrap = &appdevice.MeshBootstrapBundle{
				RelayGroupID:        b.RelayGroupID,
				RelayURL:            b.RelayURL,
				KeyEpoch:            b.KeyEpoch,
				PrimaryNodeID:       b.PrimaryNodeID,
				PrimarySigAlg:       b.PrimarySigAlg,
				PrimaryPubKeySigB64: b.PrimaryPubKeySigB64,
				PrimaryKEMAlg:       b.PrimaryKEMAlg,
				PrimaryPubKeyKEMB64: b.PrimaryPubKeyKEMB64,
				WrappedEpochKey:     b.WrappedEpochKey,
			}
		}
	}
	if nodesMod != nil && nodesMod.Service() != nil && ev.Platform != appdevice.PlatformWeb && slices.Contains(ev.Capabilities, appdevice.CapabilityNodes) {
		if err := nodesMod.Service().Store().SeedPairedNode(ctx, ev.DeviceID, ev.OwnerID, ev.Platform, ev.RequestedRole, meshNodeID); err != nil {
			return nil, err
		}
	}
	return bootstrap, nil
}

func newAppNodeFrameHandler(svc *nodes.Service) appchannel.StreamFrameHandler {
	if svc == nil {
		return nil
	}
	return svc.HandleNodeFrame
}

func newAppNodeLifecycleAdapter(svc *nodes.Service) appchannel.NodeLifecycleHandler {
	if svc == nil {
		return nil
	}
	return svc
}

type nodesProactiveSource struct {
	mod *nodes.Module
}

func (s *nodesProactiveSource) Name() string { return proactive.SourceNodes }

func (s *nodesProactiveSource) Observe(ctx context.Context, _ time.Time) ([]proactive.Observation, error) {
	if s == nil || s.mod == nil {
		return nil, errors.New("nodes proactive source is not initialized")
	}
	events, err := s.mod.ConsumeProactiveEvents(ctx, principal.OwnerID, 100)
	if err != nil || len(events) == 0 {
		return nil, err
	}
	out := make([]proactive.Observation, 0, len(events))
	for i := range events {
		ev := &events[i]
		occ, pErr := time.Parse(time.RFC3339Nano, ev.OccurredAt)
		if pErr != nil {
			occ = time.Now().UTC()
		}
		var attrs map[string]any
		_ = json.Unmarshal(ev.PayloadJSON, &attrs)
		if attrs == nil {
			attrs = map[string]any{}
		}
		attrs["device_id"] = ev.DeviceID
		attrs["event_kind"] = ev.EventKind
		out = append(out, proactive.Observation{
			Source:     proactive.SourceNodes,
			ExternalID: ev.DeviceID + ":" + ev.DedupeKey,
			Category:   ev.EventKind,
			StateKey:   ev.PayloadSHA256,
			Priority:   proactive.PriorityInfo,
			Title:      "Device event: " + ev.EventKind,
			Summary:    string(ev.PayloadJSON),
			Attributes: attrs,
			OccurredAt: occ,
			Untrusted:  true,
		})
	}
	return out, nil
}

type ambientModuleWiring struct {
	cfg         *appconfig.Config
	db          *sql.DB
	broadcaster *broadcast.Broadcaster
	effects     *effect.Executor
	sessions    turnstore.SessionService
	engine      *runtimeengine.Engine
	scripts     ambient.ScriptEvaluator
	triggerPin  ambient.TriggerPinResolver
	now         func() time.Time
	logger      *slog.Logger
}

func buildAmbientModule(w *ambientModuleWiring) (*ambient.Module, error) {
	if w == nil || w.cfg == nil || w.db == nil {
		return nil, errors.New("ambient wiring requires config and database")
	}
	var notifier ambient.Notifier
	if w.broadcaster != nil {
		notifier = &ambientNotifier{broadcaster: w.broadcaster}
	}
	var sessions ambient.SessionEnsurer
	if w.sessions != nil {
		sessions = &ambientSessionEnsurer{sessions: w.sessions}
	}
	var escalator ambient.EscalationRunner
	if w.engine != nil {
		escalator = &ambientEscalationRunner{
			engine:   w.engine,
			sessions: w.sessions,
		}
	}
	return ambient.New(&ambient.ModuleDeps{
		Config:     w.cfg.Ambient,
		DB:         w.db,
		Effects:    w.effects,
		Sessions:   sessions,
		Notifier:   notifier,
		OwnerDest:  &proactiveOwnerDest{broadcaster: w.broadcaster, cfg: &w.cfg.Broadcast},
		Escalator:  escalator,
		Scripts:    w.scripts,
		TriggerPin: w.triggerPin,
		Now:        w.now,
		Logger:     w.logger,
	})
}

func registerAmbientReconcilers(reg *effect.ReconcilerRegistry, mod *ambient.Module) error {
	if reg == nil || mod == nil || mod.Reconciler() == nil {
		return nil
	}
	ambRec := mod.Reconciler()
	for _, target := range []struct {
		provider  string
		operation string
	}{
		{provider: "operation", operation: "aura_ambient_actuate"},
		{provider: "operation", operation: "aura_ambient_actuate_critical"},
		{provider: "operation", operation: "ambient.actuate"},
		{provider: "operation", operation: "ambient.actuate-critical"},
		{provider: ambient.ProviderNameDirectActuate, operation: ambient.OperationNameDirectActuate},
	} {
		if err := reg.Register(target.provider, target.operation, nil, ambRec); err != nil {
			return err
		}
	}
	return nil
}

type ambientNotifier struct {
	broadcaster *broadcast.Broadcaster
}

func (n *ambientNotifier) Notify(ctx context.Context, req *ambient.NotifyRequest) (string, error) {
	if req == nil || n.broadcaster == nil {
		return "", errors.New("ambient notifier is not wired")
	}
	text := req.Body
	if strings.TrimSpace(req.Title) != "" {
		text = strings.TrimSpace(req.Title) + "\n\n" + strings.TrimSpace(req.Body)
	}
	item, _, err := n.broadcaster.Submit(ctx, &broadcast.Notification{
		Producer:         "ambient",
		IdempotencyKey:   req.IdempotencyKey,
		Priority:         req.Priority,
		DestinationAlias: req.DestinationAlias,
		ContentJSON:      notifyContentJSON(text),
		CreatedAt:        time.Now().UTC(),
		Tainted:          req.Tainted,
	})
	if err != nil {
		return "", err
	}
	return item.ID, nil
}

type ambientSessionEnsurer struct {
	sessions turnstore.SessionService
}

func (s *ambientSessionEnsurer) EnsureSystemSession(ctx context.Context, sessionID string) error {
	return ensureCronSession(ctx, s.sessions, sessionID)
}

type ambientEscalationRunner struct {
	engine   *runtimeengine.Engine
	sessions turnstore.SessionService
}

func (r *ambientEscalationRunner) Escalate(ctx context.Context, req *ambient.EscalationRequest) error {
	if r.engine == nil || req == nil {
		return errors.New("ambient escalation runner is not wired")
	}
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Errorf("generate ambient session id: %w", err)
	}
	sessionID := "ambient:escalate:" + hex.EncodeToString(buf)
	if r.sessions != nil {
		if err := ensureCronSession(ctx, r.sessions, sessionID); err != nil {
			return err
		}
	}
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		prompt = fmt.Sprintf("Ambient event %s from node %s matched rule %s.", req.EventKind, req.NodeID, req.RuleName)
	}
	neutralized := turn.NeutralizeUntrustedMarkers(string(req.PayloadJSON))
	wrapped := fmt.Sprintf("%s node_id=%q event_kind=%q]\n%s\n%s",
		turn.AmbientDataStart, req.NodeID, req.EventKind, neutralized, turn.AmbientDataEnd)
	turnReq := &turn.TurnRequest{
		SessionID:        sessionID,
		PrincipalID:      principal.OwnerID,
		PrincipalClass:   principal.ClassOwner,
		Origin:           turn.OriginProactive,
		BudgetPool:       usage.PoolProactive,
		BudgetScopeKey:   "ambient:" + req.NodeID,
		Parts:            []runtimeingress.InputPart{{Text: prompt + "\n\n" + wrapped}},
		IdempotencyKey:   sessionID,
		InputTainted:     true,
		InputTaintSource: turn.TaintSourceAmbient,
		ToolRestriction:  &turn.ToolRestriction{},
	}
	for _, err := range r.engine.Run(ctx, turnReq) {
		if err != nil {
			return err
		}
	}
	return nil
}

type smarthomeProactiveSource struct {
	service *smarthome.Service
}

func (s *smarthomeProactiveSource) Name() string { return proactive.SourceSmartHome }

func (s *smarthomeProactiveSource) Observe(ctx context.Context, since time.Time) ([]proactive.Observation, error) {
	if s == nil || s.service == nil {
		return nil, errors.New("smarthome proactive source is not initialized")
	}
	items, err := s.service.ProactiveObservations(ctx, since)
	if err != nil {
		return nil, err
	}
	out := make([]proactive.Observation, 0, len(items))
	for i := range items {
		it := &items[i]
		out = append(out, proactive.Observation{
			Source:     proactive.SourceSmartHome,
			ExternalID: it.ExternalID,
			Category:   it.Category,
			StateKey:   it.StateKey,
			Priority:   it.Priority,
			Title:      it.Title,
			Summary:    it.Summary,
			Attributes: it.Attributes,
			OccurredAt: it.OccurredAt,
			Untrusted:  true,
		})
	}
	return out, nil
}

const (
	activityTerminalWindow   = 24 * time.Hour
	maxActivityTraceTextByte = 1024
)

type appActivityService struct {
	db        *sql.DB
	sessions  turnstore.SessionService
	turnStore *turnstore.TurnStore
	childMod  *child.Module
	staffMod  *staff.Module
	centerMod *commandcenter.Module
	registry  *auraagent.Registry
	vault     *secret.Vault
	clock     func() time.Time
}

func newAppActivityService(
	db *sql.DB,
	childMod *child.Module,
	staffMod *staff.Module,
	centerMod *commandcenter.Module,
	registry *auraagent.Registry,
	vault *secret.Vault,
	clock func() time.Time,
) *appActivityService {
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	var sessions turnstore.SessionService
	var ts *turnstore.TurnStore
	if db != nil {
		sessions = turnstore.NewSessionService(db)
		ts = turnstore.NewTurnStore(db)
	}
	return &appActivityService{
		db:        db,
		sessions:  sessions,
		turnStore: ts,
		childMod:  childMod,
		staffMod:  staffMod,
		centerMod: centerMod,
		registry:  registry,
		vault:     vault,
		clock:     clock,
	}
}

func (s *appActivityService) sessionOwner(ctx context.Context, sessionID string) string {
	if s == nil || s.sessions == nil || strings.TrimSpace(sessionID) == "" {
		return ""
	}
	sess, err := s.sessions.Get(ctx, strings.TrimSpace(sessionID))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(sess.OwnerID)
}

func (s *appActivityService) agentDisplayName(agentID string) string {
	id := strings.TrimSpace(agentID)
	if id == "" {
		return ""
	}
	if s != nil && s.registry != nil {
		if def, ok := s.registry.Lookup(id); ok && strings.TrimSpace(def.Name) != "" {
			return strings.TrimSpace(def.Name)
		}
	}
	return id
}

func (s *appActivityService) redact(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ""
	}
	var vault *secret.Vault
	if s != nil {
		vault = s.vault
	}
	out := secret.RedactSensitive(trimmed, vault)
	var screen secret.Screen
	if vault != nil {
		screen = vault
	}
	if _, matched := secret.MatchSensitive(out, screen); matched {
		return "[REDACTED]"
	}
	return truncateActivityUTF8(out, maxActivityTraceTextByte)
}

func (s *appActivityService) redactSnapshot(snap *cc.CommandCenterSnapshot) (steps []cc.RunStep, workers []cc.WorkerSummary, verification *cc.VerificationVerdict, pending *cc.PendingAction) {
	if snap == nil {
		return nil, nil, nil, nil
	}
	if len(snap.Steps) > 0 {
		steps = make([]cc.RunStep, len(snap.Steps))
		for i := range snap.Steps {
			st := snap.Steps[i]
			st.Title = s.redact(st.Title)
			steps[i] = st
		}
	}
	if len(snap.Workers) > 0 {
		workers = make([]cc.WorkerSummary, len(snap.Workers))
		for i := range snap.Workers {
			w := snap.Workers[i]
			w.ErrorMessage = s.redact(w.ErrorMessage)
			workers[i] = w
		}
	}
	if snap.Verification != nil {
		v := *snap.Verification
		v.Summary = s.redact(v.Summary)
		if len(v.Findings) > 0 {
			findings := make([]cc.VerificationFinding, len(v.Findings))
			for i := range v.Findings {
				f := v.Findings[i]
				f.Location = s.redact(f.Location)
				f.Issue = s.redact(f.Issue)
				f.Suggestion = s.redact(f.Suggestion)
				findings[i] = f
			}
			v.Findings = findings
		}
		verification = &v
	}
	if snap.PendingAction != nil {
		pa := *snap.PendingAction
		pa.Summary = s.redact(pa.Summary)
		pending = &pa
	}
	return steps, workers, verification, pending
}

func (s *appActivityService) workerParentRunID(ctx context.Context, childID string) string {
	if s == nil || s.centerMod == nil || s.centerMod.Manager() == nil || strings.TrimSpace(childID) == "" {
		return ""
	}
	snaps, err := s.centerMod.Control().ListRuns(ctx, "", 100)
	if err != nil {
		return ""
	}
	for i := range snaps {
		for j := range snaps[i].Workers {
			if snaps[i].Workers[j].ChildID == childID {
				return snaps[i].RunID
			}
		}
	}
	return ""
}

func (s *appActivityService) worktreeSummary(ctx context.Context, run *child.Run) *appchannel.ActivityWorktreeSummary {
	if run == nil || strings.TrimSpace(run.WorktreeBranch) == "" {
		return nil
	}
	summary := &appchannel.ActivityWorktreeSummary{
		Branch:       run.WorktreeBranch,
		HarvestState: "cleaned",
	}
	if strings.TrimSpace(run.WorkspaceRoot) == "" {
		return summary
	}
	inspected, err := workspace.InspectWorktree(ctx, run.WorkspaceRoot, run.WorktreeBaseCommit)
	if err != nil {
		return summary
	}
	summary.CommitsAhead = inspected.CommitsAhead
	summary.Dirty = inspected.Dirty
	if inspected.CommitsAhead > 0 || inspected.Dirty {
		if run.State == child.StatusSucceeded {
			summary.HarvestState = "ready"
		} else {
			summary.HarvestState = "active"
		}
	} else {
		summary.HarvestState = "clean"
	}
	return summary
}

func parseChildBudgetTokens(budgetJSON string) int64 {
	if strings.TrimSpace(budgetJSON) == "" {
		return 0
	}
	var b child.Budget
	if json.Unmarshal([]byte(budgetJSON), &b) == nil && b.MaxTokens > 0 {
		return b.MaxTokens
	}
	return 0
}

func isTerminalChildRunState(state string) bool {
	switch state {
	case child.StatusSucceeded, child.StatusFailed, child.StatusCancelled, child.StatusDeadline, child.StatusInterrupted:
		return true
	default:
		return false
	}
}

func (s *appActivityService) ListRuns(ctx context.Context, filter *appchannel.ActivityRunFilter) ([]appchannel.ActivityRunItem, error) {
	if s == nil {
		return nil, errors.New("activity service is not initialized")
	}
	if filter == nil {
		return []appchannel.ActivityRunItem{}, nil
	}
	ownerID := strings.TrimSpace(filter.OwnerID)
	if ownerID == "" {
		return []appchannel.ActivityRunItem{}, nil
	}
	now := s.clock().UTC()
	cutoff := now.Add(-activityTerminalWindow)
	sessionFilter := strings.TrimSpace(filter.SessionID)
	kindFilter := strings.ToLower(strings.TrimSpace(filter.Kind))
	if kindFilter == "" {
		kindFilter = "all"
	}
	limit := filter.Limit
	if limit <= 0 || limit > 100 {
		limit = 50
	}

	items := make([]appchannel.ActivityRunItem, 0)
	workerChildRunIDs := map[string]string{}

	if s.centerMod != nil && s.centerMod.Manager() != nil {
		snaps, err := s.centerMod.Control().ListRuns(ctx, "", 100)
		if err == nil {
			for i := range snaps {
				snap := &snaps[i]
				if s.sessionOwner(ctx, snap.SessionID) != ownerID {
					continue
				}
				for j := range snap.Workers {
					if snap.Workers[j].ChildID != "" {
						workerChildRunIDs[snap.Workers[j].ChildID] = snap.RunID
					}
				}
				if kindFilter != "all" && kindFilter != "center" {
					continue
				}
				if sessionFilter != "" && snap.SessionID != sessionFilter {
					continue
				}
				if snap.State.IsTerminal() {
					if !filter.IncludeTerminal || snap.UpdatedAt.Before(cutoff) {
						continue
					}
				}
				steps, workers, verification, pending := s.redactSnapshot(snap)
				items = append(items, appchannel.ActivityRunItem{
					Kind:            "center",
					ID:              snap.RunID,
					ParentSessionID: snap.SessionID,
					Title:           s.redact(snap.Title),
					State:           string(snap.State),
					Focus:           s.redact(snap.Focus),
					Background:      true,
					TokensUsed:      snap.TokensUsed,
					CostMicros:      snap.CostMicros,
					Tainted:         snap.Tainted,
					Steps:           steps,
					Workers:         workers,
					Verification:    verification,
					PendingAction:   pending,
					CreatedAt:       snap.UpdatedAt,
					UpdatedAt:       snap.UpdatedAt,
				})
			}
		}
	}

	if (kindFilter == "all" || kindFilter == "staff" || kindFilter == "child") && s.childMod != nil && s.childMod.Store() != nil {
		var runs []child.Run
		var err error
		if sessionFilter != "" {
			runs, err = s.childMod.Store().ListByParentSession(ctx, sessionFilter, "", 200)
		} else {
			runs, err = s.childMod.Store().List(ctx, "", 200)
		}
		if err == nil {
			for i := range runs {
				run := &runs[i]
				if s.sessionOwner(ctx, run.ParentSessionID) != ownerID && s.sessionOwner(ctx, run.ChildSessionID) != ownerID {
					continue
				}
				parentRunID := workerChildRunIDs[run.ID]
				runKind := classifyChildRunKind(run, parentRunID, s.staffMod != nil)
				if kindFilter == "staff" && runKind != "staff" && runKind != "child" {
					continue
				}
				if kindFilter == "child" && runKind != "child" && runKind != "worker" {
					continue
				}
				if isTerminalChildRunState(run.State) {
					ts := run.UpdatedAt
					if !run.CompletedAt.IsZero() {
						ts = run.CompletedAt
					}
					if !filter.IncludeTerminal || ts.Before(cutoff) {
						continue
					}
				}
				var completedAt *time.Time
				if !run.CompletedAt.IsZero() {
					t := run.CompletedAt.UTC()
					completedAt = &t
				}
				items = append(items, appchannel.ActivityRunItem{
					Kind:            runKind,
					ID:              run.ID,
					ChildSessionID:  run.ChildSessionID,
					ParentSessionID: run.ParentSessionID,
					ParentTurnID:    run.ParentTurnID,
					ParentRunID:     parentRunID,
					AgentID:         run.AgentID,
					Name:            s.agentDisplayName(run.AgentID),
					TaskSummary:     s.redact(run.TaskSummary),
					State:           run.State,
					Background:      run.Background,
					TokensUsed:      run.TokensUsed,
					BudgetTokens:    parseChildBudgetTokens(run.BudgetJSON),
					CostMicros:      run.CostMicros,
					Tainted:         run.ParentTainted,
					ErrorCode:       run.ErrorCode,
					ErrorMessage:    s.redact(run.ErrorMessage),
					FailedTool:      run.FailedTool,
					WorktreeSummary: s.worktreeSummary(ctx, run),
					CreatedAt:       run.CreatedAt,
					UpdatedAt:       run.UpdatedAt,
					CompletedAt:     completedAt,
				})
			}
		}
	}

	slices.SortStableFunc(items, func(a, b appchannel.ActivityRunItem) int {
		if a.UpdatedAt.After(b.UpdatedAt) {
			return -1
		}
		if b.UpdatedAt.After(a.UpdatedAt) {
			return 1
		}
		return 0
	})
	if len(items) > limit {
		items = items[:limit]
	}
	return items, nil
}

func classifyChildRunKind(run *child.Run, parentRunID string, staffEnabled bool) string {
	if parentRunID != "" {
		return "worker"
	}
	if staffEnabled && run != nil && strings.TrimSpace(run.ParentAgentID) != "" && strings.TrimSpace(run.AgentID) != "" {
		return "staff"
	}
	return "child"
}

func (s *appActivityService) GetTrace(ctx context.Context, ownerID, kind, id string, limit int) (appchannel.ActivityTraceResponse, bool, error) {
	if s == nil {
		return appchannel.ActivityTraceResponse{}, false, errors.New("activity service is not initialized")
	}
	if strings.TrimSpace(ownerID) == "" || strings.TrimSpace(id) == "" {
		return appchannel.ActivityTraceResponse{}, false, nil
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if kind == "center" {
		if s.centerMod == nil || s.centerMod.Manager() == nil {
			return appchannel.ActivityTraceResponse{}, false, nil
		}
		snap, err := s.centerMod.Control().GetSnapshot(ctx, id, false)
		if err != nil {
			if fault.HasCode(err, commandcenter.ErrorCodeRunNotFound) {
				return appchannel.ActivityTraceResponse{}, false, nil
			}
			return appchannel.ActivityTraceResponse{}, false, err
		}
		if snap == nil {
			return appchannel.ActivityTraceResponse{}, false, nil
		}
		if s.sessionOwner(ctx, snap.SessionID) != ownerID {
			return appchannel.ActivityTraceResponse{}, false, nil
		}
		sinceSeq := max(int64(0), snap.LastSeq-int64(limit))
		msgs, _ := s.centerMod.Control().ListMessages(ctx, id, sinceSeq, limit)
		redactedMsgs := make([]cc.BoardMessage, 0, len(msgs))
		for i := range msgs {
			m := msgs[i]
			m.Body = s.redact(m.Body)
			redactedMsgs = append(redactedMsgs, m)
		}
		return appchannel.ActivityTraceResponse{
			Kind:            "center",
			ID:              snap.RunID,
			ParentSessionID: snap.SessionID,
			State:           string(snap.State),
			Events:          []appchannel.ActivityTraceEvent{},
			BoardMessages:   redactedMsgs,
		}, true, nil
	}

	if s.childMod == nil || s.childMod.Store() == nil {
		return appchannel.ActivityTraceResponse{}, false, nil
	}
	run, found, err := s.childMod.Store().GetRun(ctx, id)
	if err != nil || !found {
		return appchannel.ActivityTraceResponse{}, false, err
	}
	if s.sessionOwner(ctx, run.ParentSessionID) != ownerID && s.sessionOwner(ctx, run.ChildSessionID) != ownerID {
		return appchannel.ActivityTraceResponse{}, false, nil
	}

	traceEvents := []appchannel.ActivityTraceEvent{}
	if s.sessions != nil && strings.TrimSpace(run.ChildSessionID) != "" {
		var afterSeq uint64
		if s.turnStore != nil {
			if latestSeq, seqErr := s.turnStore.LatestSessionSequence(ctx, run.ChildSessionID); seqErr == nil && latestSeq > uint64(limit) {
				afterSeq = latestSeq - uint64(limit)
			}
		}
		rawEvents, evErr := s.sessions.ListEvents(ctx, run.ChildSessionID, afterSeq, limit)
		if evErr == nil {
			traceEvents = make([]appchannel.ActivityTraceEvent, 0, len(rawEvents))
			for i := range rawEvents {
				traceEvents = append(traceEvents, s.summarizeTraceEvent(&rawEvents[i]))
			}
		}
	}

	return appchannel.ActivityTraceResponse{
		Kind:            kind,
		ID:              run.ID,
		ChildSessionID:  run.ChildSessionID,
		ParentSessionID: run.ParentSessionID,
		State:           run.State,
		ErrorCode:       run.ErrorCode,
		ErrorMessage:    s.redact(run.ErrorMessage),
		FailedTool:      run.FailedTool,
		WorktreeSummary: s.worktreeSummary(ctx, &run),
		Events:          traceEvents,
	}, true, nil
}

func (s *appActivityService) summarizeTraceEvent(ev *turn.Event) appchannel.ActivityTraceEvent {
	out := appchannel.ActivityTraceEvent{
		Sequence:  ev.Sequence,
		Kind:      ev.Kind,
		Untrusted: true,
		CreatedAt: ev.CreatedAt,
	}
	var decoded struct {
		Content *struct {
			Role  string `json:"role"`
			Parts []struct {
				Text         string `json:"text"`
				Thought      bool   `json:"thought"`
				FunctionCall *struct {
					Name string `json:"name"`
				} `json:"functionCall"`
				FunctionResponse *struct {
					Name     string         `json:"name"`
					Response map[string]any `json:"response"`
				} `json:"functionResponse"`
			} `json:"parts"`
		} `json:"content"`
	}
	if json.Unmarshal(ev.Payload, &decoded) == nil && decoded.Content != nil {
		var parts []string
		for _, p := range decoded.Content.Parts {
			if p.FunctionCall != nil && strings.TrimSpace(p.FunctionCall.Name) != "" {
				out.Phase = "tool_call"
				out.ToolName = strings.TrimSpace(p.FunctionCall.Name)
				parts = append(parts, "call "+out.ToolName)
			}
			if p.FunctionResponse != nil && strings.TrimSpace(p.FunctionResponse.Name) != "" {
				out.Phase = "tool_result"
				out.ToolName = strings.TrimSpace(p.FunctionResponse.Name)
				if traceToolResponseIsError(p.FunctionResponse.Response) {
					out.IsError = true
					parts = append(parts, "tool error "+out.ToolName)
				} else {
					parts = append(parts, "result "+out.ToolName)
				}
			}
			if !p.Thought && strings.TrimSpace(p.Text) != "" {
				if out.Phase == "" {
					out.Phase = cmp.Or(strings.TrimSpace(decoded.Content.Role), "message")
				}
				parts = append(parts, strings.TrimSpace(p.Text))
			}
		}
		if len(parts) > 0 {
			out.Summary = s.redact(strings.Join(parts, " | "))
			return out
		}
	}
	out.Phase = ev.Kind
	out.Summary = s.redact(ev.Kind)
	return out
}

func traceToolResponseIsError(resp map[string]any) bool {
	if len(resp) == 0 {
		return false
	}
	if v, ok := resp["is_error"].(bool); ok && v {
		return true
	}
	if v, ok := resp["ok"].(bool); ok && !v {
		return true
	}
	if errVal, ok := resp["error"]; ok && errVal != nil {
		if s, ok := errVal.(string); !ok || strings.TrimSpace(s) != "" {
			return true
		}
	}
	if status, ok := resp["status"].(string); ok {
		switch strings.ToLower(strings.TrimSpace(status)) {
		case "error", "failed", "denied", "policy_denied", "approval_denied", "timeout", "timed_out":
			return true
		}
	}
	return false
}

func truncateActivityUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

type appStaffClarificationAdapter struct {
	staffMod *staff.Module
	sessions turnstore.SessionService
	registry *auraagent.Registry
	vault    *secret.Vault
	notifier *ownerNotifier
}

func newAppStaffClarificationAdapter(
	db *sql.DB,
	staffMod *staff.Module,
	registry *auraagent.Registry,
	vault *secret.Vault,
	notifier *ownerNotifier,
) *appStaffClarificationAdapter {
	if staffMod == nil || staffMod.Store() == nil || staffMod.Clarifications() == nil {
		return nil
	}
	var sessions turnstore.SessionService
	if db != nil {
		sessions = turnstore.NewSessionService(db)
	}
	return &appStaffClarificationAdapter{
		staffMod: staffMod,
		sessions: sessions,
		registry: registry,
		vault:    vault,
		notifier: notifier,
	}
}

func (a *appStaffClarificationAdapter) ownerOfSession(ctx context.Context, sessionID string) string {
	if a == nil || a.sessions == nil || strings.TrimSpace(sessionID) == "" {
		return ""
	}
	sess, err := a.sessions.Get(ctx, strings.TrimSpace(sessionID))
	if err != nil || strings.TrimSpace(sess.OwnerID) == "" {
		return ""
	}
	return strings.TrimSpace(sess.OwnerID)
}

func (a *appStaffClarificationAdapter) redact(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ""
	}
	var vault *secret.Vault
	if a != nil {
		vault = a.vault
	}
	out := secret.RedactSensitive(trimmed, vault)
	var screen secret.Screen
	if vault != nil {
		screen = vault
	}
	if _, matched := secret.MatchSensitive(out, screen); matched {
		return "[REDACTED]"
	}
	return out
}

func (a *appStaffClarificationAdapter) toItem(ctx context.Context, rec *staff.ClarificationRecord) appchannel.StaffClarificationItem {
	name := rec.SpecialistAgentID
	if a.registry != nil {
		if def, ok := a.registry.Lookup(rec.SpecialistAgentID); ok && strings.TrimSpace(def.Name) != "" {
			name = strings.TrimSpace(def.Name)
		}
	}
	return appchannel.StaffClarificationItem{
		TokenID:         rec.TokenID,
		ChildID:         rec.ChildID,
		ParentSessionID: rec.ParentSessionID,
		SpecialistID:    rec.SpecialistAgentID,
		SpecialistName:  name,
		OwnerID:         a.ownerOfSession(ctx, rec.ParentSessionID),
		Question:        a.redact(rec.Question),
		ContextSummary:  a.redact(rec.ContextSummary),
		State:           rec.State,
		CreatedAt:       rec.CreatedAt,
		ExpiresAt:       rec.ExpiresAt,
	}
}

func (a *appStaffClarificationAdapter) ListPendingForOwner(ctx context.Context, ownerID string, limit int) ([]appchannel.StaffClarificationItem, error) {
	if a == nil || a.staffMod == nil || a.staffMod.Store() == nil {
		return nil, errors.New("staff clarification adapter is not initialized")
	}
	recs, err := a.staffMod.Store().ListPendingByParent(ctx, "", limit)
	if err != nil {
		return nil, err
	}
	out := make([]appchannel.StaffClarificationItem, 0, len(recs))
	for i := range recs {
		item := a.toItem(ctx, &recs[i])
		if item.OwnerID != strings.TrimSpace(ownerID) {
			continue
		}
		out = append(out, item)
	}
	return out, nil
}

func (a *appStaffClarificationAdapter) GetByTokenForOwner(ctx context.Context, ownerID, tokenID string) (appchannel.StaffClarificationItem, bool, error) {
	if a == nil || a.staffMod == nil || a.staffMod.Store() == nil {
		return appchannel.StaffClarificationItem{}, false, errors.New("staff clarification adapter is not initialized")
	}
	rec, found, err := a.staffMod.Store().GetByToken(ctx, strings.TrimSpace(tokenID))
	if err != nil || !found {
		return appchannel.StaffClarificationItem{}, false, err
	}
	item := a.toItem(ctx, &rec)
	if item.OwnerID != strings.TrimSpace(ownerID) {
		return appchannel.StaffClarificationItem{}, false, nil
	}
	return item, true, nil
}

func (a *appStaffClarificationAdapter) AnswerForOwner(ctx context.Context, ownerID, tokenID, answer string) (appchannel.StaffClarificationItem, error) {
	rec, payload, err := a.staffMod.Clarifications().PrepareAnswer(ctx, &staff.AnswerInput{
		TokenID:    strings.TrimSpace(tokenID),
		Answer:     answer,
		AnsweredBy: strings.TrimSpace(ownerID),
	})
	if err != nil {
		return appchannel.StaffClarificationItem{}, err
	}
	if err := a.staffMod.Clarifications().DeliverAnswerSignal(ctx, &rec, payload); err != nil {
		return appchannel.StaffClarificationItem{}, err
	}
	if a.notifier != nil {
		_ = a.notifier.ResolveRef(ctx, ownerID, appdevice.PushEventClarification, rec.TokenID)
	}
	return a.toItem(ctx, &rec), nil
}

type appActivityBridge struct {
	svc      *appActivityService
	emitter  *appchannel.ActivityEmitter
	notifier *ownerNotifier

	mu     sync.Mutex
	unsubs []func()
	closed bool
}

func newAppActivityBridge(
	svc *appActivityService,
	emitter *appchannel.ActivityEmitter,
	notifier *ownerNotifier,
) *appActivityBridge {
	b := &appActivityBridge{
		svc:      svc,
		emitter:  emitter,
		notifier: notifier,
	}
	if svc == nil || emitter == nil {
		return b
	}
	if svc.childMod != nil && svc.childMod.ActivityBus() != nil {
		unsub := svc.childMod.ActivityBus().Subscribe(func(ev child.ActivityEvent) {
			if ev.Progress {
				b.onChildProgress(ev.ChildID, ev.FocusTool, ev.TokensUsed, ev.CostMicros)
			} else {
				b.onChildStateChange(ev.ChildID, ev.State)
			}
		})
		b.unsubs = append(b.unsubs, unsub)
	}
	if svc.staffMod != nil && svc.staffMod.Clarifications() != nil && svc.staffMod.Clarifications().Bus() != nil {
		unsub := svc.staffMod.Clarifications().Bus().SubscribeLifecycle(b.onStaffClarificationLifecycle)
		b.unsubs = append(b.unsubs, unsub)
	}
	if svc.centerMod != nil && svc.centerMod.Manager() != nil {
		unsub := svc.centerMod.Control().Subscribe("", b)
		b.unsubs = append(b.unsubs, unsub)
	}
	return b
}

func (b *appActivityBridge) Close() {
	if b == nil {
		return
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	unsubs := b.unsubs
	b.unsubs = nil
	b.mu.Unlock()

	for _, fn := range unsubs {
		if fn != nil {
			fn()
		}
	}
	if b.emitter != nil {
		b.emitter.Close()
	}
}

func (b *appActivityBridge) onChildStateChange(childID, _ string) {
	b.emitChild(childID, "", -1, -1, true)
}

func (b *appActivityBridge) onChildProgress(childID, focusTool string, tokensUsed, costMicros int64) {
	b.emitChild(childID, focusTool, tokensUsed, costMicros, false)
}

func (b *appActivityBridge) emitChild(childID, focusTool string, overrideTokens, overrideCost int64, immediate bool) {
	if b == nil || b.svc == nil || b.svc.childMod == nil || b.svc.childMod.Store() == nil || b.emitter == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	run, found, err := b.svc.childMod.Store().GetRun(ctx, childID)
	if err != nil || !found {
		return
	}
	ownerID := b.svc.sessionOwner(ctx, run.ParentSessionID)
	if ownerID == "" {
		ownerID = b.svc.sessionOwner(ctx, run.ChildSessionID)
	}
	if ownerID == "" {
		return
	}
	tokens := run.TokensUsed
	if overrideTokens >= 0 {
		tokens = overrideTokens
	}
	cost := run.CostMicros
	if overrideCost >= 0 {
		cost = overrideCost
	}
	parentRunID := b.svc.workerParentRunID(ctx, run.ID)
	kind := classifyChildRunKind(&run, parentRunID, b.svc.staffMod != nil)
	wt := b.svc.worktreeSummary(ctx, &run)

	b.emitter.PublishChildUpdated(ownerID, &appchannel.ActivityChildUpdatedPayload{
		ChildID:         run.ID,
		ChildSessionID:  run.ChildSessionID,
		ParentSessionID: run.ParentSessionID,
		ParentTurnID:    run.ParentTurnID,
		Kind:            kind,
		AgentID:         run.AgentID,
		Name:            b.svc.agentDisplayName(run.AgentID),
		TaskSummary:     b.svc.redact(run.TaskSummary),
		State:           run.State,
		Background:      run.Background,
		FocusTool:       focusTool,
		TokensUsed:      tokens,
		BudgetTokens:    parseChildBudgetTokens(run.BudgetJSON),
		CostMicros:      cost,
		Tainted:         run.ParentTainted,
		ErrorCode:       run.ErrorCode,
		ErrorMessage:    b.svc.redact(run.ErrorMessage),
		FailedTool:      run.FailedTool,
		WorktreeSummary: wt,
		UpdatedAt:       b.svc.clock().UTC(),
	}, immediate)

	if b.notifier != nil && immediate && !run.GroupBound {
		switch run.State {
		case child.StatusFailed, child.StatusDeadline, child.StatusInterrupted:
			if run.Background {
				_ = b.notifier.NotifyBackgroundWorkFailed(ctx, ownerID, &run, kind)
			}
		case child.StatusSucceeded:
			if wt != nil && (wt.CommitsAhead > 0 || wt.Dirty) {
				hasParentWakeup := !run.SuppressCompletionWakeup && strings.TrimSpace(run.ParentSessionID) != ""
				if !hasParentWakeup {
					_ = b.notifier.NotifyWorkChangesReady(ctx, ownerID, &run, kind)
				}
			}
		}
	}
}

func (b *appActivityBridge) onStaffClarificationLifecycle(rec *staff.ClarificationRecord) {
	if b == nil || b.svc == nil || b.emitter == nil || rec == nil || strings.TrimSpace(rec.TokenID) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	ownerID := b.svc.sessionOwner(ctx, rec.ParentSessionID)
	if ownerID == "" {
		return
	}
	b.emitter.PublishStaffClarification(ownerID, &appchannel.ActivityStaffClarificationPayload{
		TokenID:         rec.TokenID,
		ChildID:         rec.ChildID,
		ParentSessionID: rec.ParentSessionID,
		SpecialistID:    rec.SpecialistAgentID,
		SpecialistName:  b.svc.agentDisplayName(rec.SpecialistAgentID),
		Question:        b.svc.redact(rec.Question),
		ContextSummary:  b.svc.redact(rec.ContextSummary),
		ExpiresAt:       rec.ExpiresAt,
		State:           rec.State,
	})
	if b.notifier == nil {
		return
	}
	if rec.State == staff.ClarificationStatePending {
		_ = b.notifier.NotifyStaffClarification(ctx, ownerID, rec, "")
	} else {
		_ = b.notifier.ResolveRef(ctx, ownerID, appdevice.PushEventClarification, rec.TokenID)
	}
}

func (b *appActivityBridge) OnSnapshot(ctx context.Context, snap *cc.CommandCenterSnapshot) {
	if b == nil || b.svc == nil || b.emitter == nil || snap == nil {
		return
	}
	ownerID := b.svc.sessionOwner(ctx, snap.SessionID)
	if ownerID == "" {
		return
	}
	steps, workers, verification, pending := b.svc.redactSnapshot(snap)
	b.emitter.PublishCenterSnapshot(ownerID, &appchannel.ActivityCenterSnapshotPayload{
		RunID:           snap.RunID,
		ParentSessionID: snap.SessionID,
		Title:           b.svc.redact(snap.Title),
		State:           snap.State,
		Focus:           b.svc.redact(snap.Focus),
		Tainted:         snap.Tainted,
		Steps:           steps,
		Workers:         workers,
		Verification:    verification,
		PendingAction:   pending,
		LastSeq:         snap.LastSeq,
		TokensUsed:      snap.TokensUsed,
		CostMicros:      snap.CostMicros,
		UpdatedAt:       snap.UpdatedAt,
	}, false)
}

func (b *appActivityBridge) OnBoardMessage(ctx context.Context, msg *cc.BoardMessage) {
	if b == nil || b.svc == nil || b.emitter == nil || msg == nil {
		return
	}
	var ownerID string
	if b.svc.centerMod != nil && b.svc.centerMod.Manager() != nil {
		if snap, err := b.svc.centerMod.Control().GetSnapshot(ctx, msg.RunID, false); err == nil && snap != nil {
			ownerID = b.svc.sessionOwner(ctx, snap.SessionID)
		}
	}
	if ownerID == "" {
		return
	}
	b.emitter.PublishCenterMessage(ownerID, &appchannel.ActivityCenterMessagePayload{
		RunID:      msg.RunID,
		Seq:        msg.Seq,
		Sender:     msg.SenderName,
		SenderRole: msg.SenderRole,
		Recipients: msg.Mentions,
		Body:       b.svc.redact(msg.Body),
		Tainted:    msg.Tainted,
		CreatedAt:  msg.CreatedAt,
	})
}

type liveConfigReloadHook struct {
	liveCfg *atomic.Pointer[appconfig.Config]
	vault   *secret.Vault
}

func (h liveConfigReloadHook) Name() string { return "live_config" }

func (h liveConfigReloadHook) WatchedSections() []string { return nil }

func (h liveConfigReloadHook) ApplyConfig(_ context.Context, cfg *appconfig.Config) error {
	if cfg == nil {
		return nil
	}
	if h.liveCfg != nil {
		h.liveCfg.Store(cfg)
	}
	if h.vault != nil {
		refreshSharedSecretVault(h.vault, cfg)
	}
	return nil
}

type loggingReloadHook struct {
	ctrl *logging.Controller
}

func (h loggingReloadHook) Name() string { return "logging" }

func (h loggingReloadHook) WatchedSections() []string { return []string{"logging"} }

func (h loggingReloadHook) ApplyConfig(_ context.Context, cfg *appconfig.Config) error {
	if h.ctrl == nil || cfg == nil {
		return nil
	}
	return h.ctrl.Update(cfg.Logging.Level, cfg.Logging.Format)
}

type usageReloadHook struct {
	ledger *usage.Ledger
}

func (h usageReloadHook) Name() string { return "usage" }

func (h usageReloadHook) WatchedSections() []string {
	return []string{"usage", "reviewer", "image_generation", "access"}
}

func (h usageReloadHook) ApplyConfig(_ context.Context, cfg *appconfig.Config) error {
	if h.ledger == nil || cfg == nil {
		return nil
	}
	return h.ledger.ApplyCaps(&usage.LedgerOptions{
		Currency:         cfg.Usage.Currency,
		DailyCapMicros:   cfg.Usage.DailyBudgetMicros,
		MonthlyCapMicros: cfg.Usage.MonthlyBudgetMicros,
		Pools: &usage.PoolCaps{
			ProactiveDailyMicros:         cfg.Usage.ProactiveDailyBudgetMicros,
			ProactiveMonthlyMicros:       cfg.Usage.ProactiveMonthlyBudgetMicros,
			SelfImprovementDailyMicros:   cfg.Usage.SelfImprovementDailyBudgetMicros,
			SelfImprovementMonthlyMicros: cfg.Usage.SelfImprovementMonthlyBudgetMicros,
			ReviewerDailyMicros:          cfg.Reviewer.Budget.DailyCapMicros,
			ReviewerMonthlyMicros:        cfg.Reviewer.Budget.MonthlyCapMicros,
			ConsolidationDailyMicros:     cfg.Usage.ConsolidationDailyBudgetMicros,
			ConsolidationMonthlyMicros:   cfg.Usage.ConsolidationMonthlyBudgetMicros,
			ImageGenDailyMicros:          cfg.ImageGeneration.DailyBudgetMicros,
			ImageGenMonthlyMicros:        cfg.ImageGeneration.MonthlyBudgetMicros,
			ImageGenDailyCount:           cfg.ImageGeneration.MaxImagesPerDay,
			ImageGenMaxMicrosPerImage:    cfg.ImageGeneration.MaxMicrosPerImage,
			ImageGenMaxPerRequest:        cfg.ImageGeneration.MaxImagesPerRequest,
		},
		ReservationTTL: time.Duration(cfg.Usage.ReservationTTL),
		PrincipalCaps:  usage.PrincipalTokenCaps(cfg.Access),
	})
}

type broadcastReloadHook struct {
	mod         *broadcast.Module
	broadcaster *broadcast.Broadcaster
	runner      *broadcast.Runner
	pushQuiet   *broadcastQuietHoursPolicy
	push        *appdevice.PushDispatcher
}

func (h broadcastReloadHook) Name() string { return "broadcast" }

func (h broadcastReloadHook) WatchedSections() []string { return []string{"broadcast", "owner"} }

func (h broadcastReloadHook) ApplyConfig(_ context.Context, cfg *appconfig.Config) error {
	if cfg == nil {
		return nil
	}
	ownerTZ := ""
	if cfg.Owner != nil {
		ownerTZ = strings.TrimSpace(cfg.Owner.Timezone)
	}
	bcCopy := cfg.Broadcast
	if strings.TrimSpace(bcCopy.Timezone) == "" && ownerTZ != "" {
		bcCopy.Timezone = ownerTZ
	}
	if h.pushQuiet != nil {
		h.pushQuiet.Apply(&bcCopy, ownerTZ)
	}
	if h.push != nil {
		h.push.NotifyQuietHoursChanged()
	}
	if h.mod != nil {
		return h.mod.ApplyConfig(&bcCopy)
	}
	if h.broadcaster == nil && h.runner == nil {
		return nil
	}
	bc := &cfg.Broadcast
	locName := bc.Timezone
	if locName == "" {
		locName = "UTC"
	}
	location, err := time.LoadLocation(locName)
	if err != nil {
		return err
	}
	startMin, err := broadcast.ParseHourMinute(bc.QuietHours.Start)
	if err != nil {
		return err
	}
	endMin, err := broadcast.ParseHourMinute(bc.QuietHours.End)
	if err != nil {
		return err
	}
	if h.broadcaster != nil {
		if err := h.broadcaster.ApplyPolicy(broadcast.Policy{
			Destinations:     bc.Destinations,
			OwnerDestination: bc.OwnerDestination,
			Quiet: broadcast.QuietConfig{
				Enabled:  bc.QuietHours.Enabled,
				Location: location,
				StartMin: startMin,
				EndMin:   endMin,
			},
			MaxDigestItems: bc.MaxDigestItems,
			MaxDigestBytes: bc.MaxDigestBytes,
		}); err != nil {
			return err
		}
	}
	if h.runner != nil {
		if err := h.runner.ApplyPolicy(bc.Destinations, broadcast.RunPolicy{
			MaxAttempts:    bc.MaxAttempts,
			MaxDeliveryAge: time.Duration(bc.MaxDeliveryAge),
			DispatchGap:    time.Duration(bc.MinDispatchGap),
			Fallback:       bc.Fallback,
			MaxDigestItems: bc.MaxDigestItems,
			MaxDigestBytes: bc.MaxDigestBytes,
		}); err != nil {
			return err
		}
	}
	return nil
}

type agentReloadHook struct {
	registry     *auraagent.Registry
	knowledgeMod *knowledge.Module
}

func (h agentReloadHook) Name() string { return "agents" }

func (h agentReloadHook) WatchedSections() []string { return []string{"agents", "owner"} }

func (h agentReloadHook) ApplyConfig(_ context.Context, cfg *appconfig.Config) error {
	if cfg == nil {
		return nil
	}
	if h.registry != nil {
		rebuilt, err := buildAgentRegistry(cfg)
		if err != nil {
			return err
		}
		h.registry.ReloadDefinitions(rebuilt.Definitions())
	}
	if h.knowledgeMod != nil {
		h.knowledgeMod.ApplyScopes(personaKnowledgeScopes(cfg.Agents))
	}
	return nil
}

type modelReloadHook struct {
	registry     *model.Registry
	db           *sql.DB
	artifactRoot string
	prices       *usage.PriceRegistry
	logger       *slog.Logger
}

func (h modelReloadHook) Name() string { return "models" }

func (h modelReloadHook) WatchedSections() []string {
	return []string{"models", "model_routes", "vision"}
}

func (h modelReloadHook) ApplyConfig(ctx context.Context, cfg *appconfig.Config) error {
	if h.registry == nil || cfg == nil {
		return nil
	}
	var checkpoint model.CircuitCheckpointStore
	if h.db != nil {
		checkpoint = model.NewSQLiteCircuitCheckpointStore(h.db)
	}
	return h.registry.Reload(ctx, &model.RegistryOptions{
		Logger:     h.logger,
		Models:     cfg.Models,
		Routes:     cfg.ModelRoutes,
		Checkpoint: checkpoint,
		Prices:     h.prices,
		Vision:     visionWiringForConfig(cfg, h.db, h.artifactRoot),
	})
}

type securityReloadHook struct {
	policy *security.Policy
	hub    *turn.SessionHub
}

func (h securityReloadHook) Name() string { return "security" }

func (h securityReloadHook) WatchedSections() []string { return []string{"security"} }

func (h securityReloadHook) ApplyConfig(ctx context.Context, cfg *appconfig.Config) error {
	if h.policy == nil || cfg == nil {
		return nil
	}
	if err := h.policy.ApplyConfigured(cfg.Security); err != nil {
		return err
	}
	if h.hub != nil {
		if st, err := h.policy.Status(ctx); err == nil {
			if raw, mErr := json.Marshal(st); mErr == nil {
				h.hub.Publish(principal.OwnerID, &turn.HubFrame{
					Stream:  turn.HubStreamSystem,
					Type:    "security.changed",
					Payload: raw,
				})
			}
		}
	}
	return nil
}

type selfImprovementReloadHook struct {
	mod *selfimprove.Module
}

func (h selfImprovementReloadHook) Name() string { return "self_improvement" }

func (h selfImprovementReloadHook) WatchedSections() []string { return []string{"self_improvement"} }

func (h selfImprovementReloadHook) ApplyConfig(ctx context.Context, cfg *appconfig.Config) error {
	if h.mod == nil || cfg == nil {
		return nil
	}
	next := selfimprove.Default()
	if cfg.SelfImprovement != nil {
		next = *cfg.SelfImprovement
	}
	return h.mod.ApplyConfig(ctx, &next)
}

type reviewerReloadHook struct {
	mod    *reviewer.Module
	broker *toolbroker.Broker
}

func (h reviewerReloadHook) Name() string { return "reviewer" }

func (h reviewerReloadHook) WatchedSections() []string { return []string{"reviewer"} }

func (h reviewerReloadHook) ApplyConfig(ctx context.Context, cfg *appconfig.Config) error {
	if cfg == nil {
		return nil
	}
	if h.mod != nil {
		if err := h.mod.ApplyConfig(ctx, &cfg.Reviewer); err != nil {
			return err
		}
	}
	if h.broker != nil {
		if cfg.Reviewer.Enabled && h.mod != nil {
			h.broker.ApplyActionReviewer(h.mod)
		} else {
			h.broker.ApplyActionReviewer(nil)
		}
	}
	return nil
}

type proactiveReloadHook struct {
	mod *proactive.Module
}

func (h proactiveReloadHook) Name() string { return "proactive" }

func (h proactiveReloadHook) WatchedSections() []string { return []string{"proactive"} }

func (h proactiveReloadHook) ApplyConfig(ctx context.Context, cfg *appconfig.Config) error {
	if h.mod == nil || cfg == nil {
		return nil
	}
	return h.mod.ApplyConfig(ctx, &cfg.Proactive)
}

type resilienceReloadHook struct {
	broker *toolbroker.Broker
	alerts *resilienceAlertBridge
}

func (h resilienceReloadHook) Name() string { return "resilience" }

func (h resilienceReloadHook) WatchedSections() []string { return []string{"resilience"} }

func (h resilienceReloadHook) ApplyConfig(_ context.Context, cfg *appconfig.Config) error {
	if cfg == nil {
		return nil
	}
	resCfg := resilience.Default()
	if cfg.Resilience != nil {
		resCfg = *cfg.Resilience
	}
	if err := resCfg.Validate(); err != nil {
		return err
	}
	if h.broker != nil {
		h.broker.ApplyRetryConfig(toolbroker.RetryConfigFromResilience(resCfg.ToolRetry))
	}
	if h.alerts != nil {
		h.alerts.applyEnabled(resCfg.QuarantineAlerts.Enabled)
	}
	return nil
}

type privacyReloadHook struct {
	live *privacy.LiveConfig
}

func (h privacyReloadHook) Name() string { return "privacy" }

func (h privacyReloadHook) WatchedSections() []string { return []string{"privacy"} }

func (h privacyReloadHook) ApplyConfig(_ context.Context, cfg *appconfig.Config) error {
	if h.live == nil || cfg == nil {
		return nil
	}
	return h.live.Apply(&cfg.Privacy)
}

type identityEnvelopeSigner struct {
	identity *appdevice.ServerIdentity
}

func (s identityEnvelopeSigner) Algorithm() string {
	return appdevice.KeyAlgEd25519
}

func (s identityEnvelopeSigner) Sign(payload []byte) ([]byte, error) {
	return s.identity.SignGlobalConfigEnvelope(payload)
}

type configControlWiring struct {
	cfg              *appconfig.Config
	liveCfg          *atomic.Pointer[appconfig.Config]
	vault            *secret.Vault
	configPath       string
	safeMode         bool
	db               *sql.DB
	identity         *appdevice.ServerIdentity
	logCtrl          *logging.Controller
	ledger           *usage.Ledger
	broadcastMod     *broadcast.Module
	pushQuiet        *broadcastQuietHoursPolicy
	appPush          *appdevice.PushDispatcher
	agentReg         *auraagent.Registry
	knowledgeMod     *knowledge.Module
	modelReg         *model.Registry
	prices           *usage.PriceRegistry
	artifactRoot     string
	securityPolicy   *security.Policy
	appHub           *turn.SessionHub
	selfImproveMod   *selfimprove.Module
	reviewerMod      *reviewer.Module
	proactiveMod     *proactive.Module
	broker           *toolbroker.Broker
	resilienceAlerts *resilienceAlertBridge
	privacyLiveCfg   *privacy.LiveConfig
	diagStore        *diagnostics.Store
	diagForwarder    *diagnostics.SentryForwarder
	appServerRef     *atomic.Pointer[appchannel.Server]
	requestRestart   func()
	logger           *slog.Logger
}

func buildReloadCoordinator(w *configControlWiring, memVault *secret.Vault) *appconfig.ReloadCoordinator {
	var bcaster *broadcast.Broadcaster
	var runner *broadcast.Runner
	if w.broadcastMod != nil {
		bcaster = w.broadcastMod.Broadcaster()
		runner = w.broadcastMod.Runner()
	}
	return appconfig.NewReloadCoordinator(
		liveConfigReloadHook{liveCfg: w.liveCfg, vault: memVault},
		loggingReloadHook{ctrl: w.logCtrl},
		usageReloadHook{ledger: w.ledger},
		broadcastReloadHook{mod: w.broadcastMod, broadcaster: bcaster, runner: runner, pushQuiet: w.pushQuiet, push: w.appPush},
		agentReloadHook{registry: w.agentReg, knowledgeMod: w.knowledgeMod},
		modelReloadHook{registry: w.modelReg, db: w.db, artifactRoot: w.artifactRoot, prices: w.prices, logger: w.logger},
		securityReloadHook{policy: w.securityPolicy, hub: w.appHub},
		selfImprovementReloadHook{mod: w.selfImproveMod},
		reviewerReloadHook{mod: w.reviewerMod, broker: w.broker},
		proactiveReloadHook{mod: w.proactiveMod},
		resilienceReloadHook{broker: w.broker, alerts: w.resilienceAlerts},
		privacyReloadHook{live: w.privacyLiveCfg},
		diagnosticsReloadHook{store: w.diagStore, forwarder: w.diagForwarder},
		channelsRelayReloadHook{appServerRef: w.appServerRef},
	)
}

func buildConfigControlService(ctx context.Context, w *configControlWiring) (*appconfig.ControlService, func(), error) {
	if w == nil || w.db == nil || w.cfg == nil {
		return nil, func() {}, nil
	}
	cfg := w.cfg
	rpID, webAuthnOrigins := configcontrol.ResolveWebAuthnOrigin(cfg.Channels.App.PublicBaseURL, cfg.Channels.App.ListenAddress)
	storeOpts := configcontrol.StoreOptions{
		WebAuthn: &configcontrol.WebAuthnOptions{
			RPID:    rpID,
			Origins: webAuthnOrigins,
		},
	}
	if w.identity != nil {
		fp := strings.TrimPrefix(w.identity.Fingerprint(), "sha256:")
		if len(fp) > 16 {
			fp = fp[:16]
		}
		storeOpts.NodeID = fp
		storeOpts.EnvelopeSigner = identityEnvelopeSigner{identity: w.identity}
	}
	store, err := configcontrol.NewStore(w.db, storeOpts)
	if err != nil {
		return nil, nil, err
	}
	if !w.safeMode {
		_ = store.ClearPendingRestart(ctx)
	}

	memVault := w.vault
	if memVault == nil {
		memVault = secret.New()
	}
	var secretStore *configcontrol.SecretStore
	cleanup := func() {}
	if w.identity != nil {
		kek, kekErr := secret.ResolveMasterKEKWithDefault(cfg.MasterKeyRef, w.identity.DeriveSecretVaultKEK)
		if kekErr != nil {
			return nil, nil, fmt.Errorf("resolve secret vault KEK: %w", kekErr)
		}
		ss, ssErr := configcontrol.NewSecretStore(w.db, configcontrol.SecretStoreOptions{
			KEK:   kek,
			Vault: memVault,
		})
		if ssErr != nil {
			return nil, nil, fmt.Errorf("init secret vault store: %w", ssErr)
		}
		if syncErr := ss.SyncVault(ctx, memVault); syncErr != nil {
			return nil, nil, fmt.Errorf("sync secret vault: %w", syncErr)
		}
		secretStore = ss
		baseCtx := context.WithoutCancel(ctx)
		cleanup = secret.RegisterVaultResolver(func(name string) (string, error) {
			return ss.Get(baseCtx, name)
		})
	}

	coordinator := buildReloadCoordinator(w, memVault)

	var domainOverrides appconfig.DomainOverridesProvider
	if w.securityPolicy != nil {
		domainOverrides = func(dCtx context.Context) map[string]any {
			st, stErr := w.securityPolicy.Status(dCtx)
			if stErr != nil {
				return nil
			}
			secMap := map[string]any{}
			if st.ApprovalSource == security.SourceOverride {
				secMap["approval_mode"] = string(st.ApprovalMode)
			}
			if st.SandboxSource == security.SourceOverride {
				secMap["sandbox_mode"] = string(st.SandboxMode)
			}
			if len(secMap) == 0 {
				return nil
			}
			return map[string]any{"security": secMap}
		}
	}

	restartFn := func(context.Context) error {
		if w.requestRestart == nil {
			return fault.New(configcontrol.ErrorCodeUnavailable, "server restart controller is unavailable")
		}
		w.requestRestart()
		return nil
	}

	runningCaps := make(map[string]bool)
	if capReport, _, capErr := appconfig.ResolveCapabilities(w.cfg); capErr == nil {
		for _, st := range capReport.Statuses() {
			if st.Available && st.Enabled {
				runningCaps[st.Name] = true
			}
		}
	}

	svc, err := appconfig.NewControlService(&appconfig.ControlServiceOptions{
		BaseYAMLPath:        w.configPath,
		SafeMode:            w.safeMode,
		Store:               store,
		Secrets:             secretStore,
		Vault:               memVault,
		Reload:              coordinator,
		DomainOverrides:     domainOverrides,
		RestartFunc:         restartFn,
		RunningCapabilities: runningCaps,
	})
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	return svc, cleanup, nil
}

func applyStartupConfigOverlay(ctx context.Context, loaded *appconfig.LoadResult, safeMode bool) (func(), error) {
	noop := func() {}
	if loaded == nil || loaded.Config == nil {
		return noop, nil
	}
	if safeMode {
		loaded.Config.Plugins = nil
	}
	dbPath, _, _, err := storage.ResolvePaths(&loaded.Config.Storage)
	if err != nil || strings.TrimSpace(dbPath) == "" || dbPath == ":memory:" {
		return noop, nil
	}
	if _, statErr := os.Stat(dbPath); os.IsNotExist(statErr) {
		return noop, nil
	}
	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{
		BusyTimeout:        time.Duration(loaded.Config.Storage.BusyTimeout),
		MaxOpenConnections: 1,
	})
	if err != nil {
		return noop, err
	}
	defer func() { _ = db.Close() }()
	if err := sqlite.Migrate(ctx, db, Migrations()); err != nil {
		return noop, err
	}

	cleanup := noop
	identityDir := filepath.Dir(dbPath)
	if identity, idErr := appdevice.LoadOrCreateIdentity(identityDir); idErr == nil {
		if kek, kekErr := secret.ResolveMasterKEKWithDefault(loaded.Config.MasterKeyRef, identity.DeriveSecretVaultKEK); kekErr == nil {
			if ss, ssErr := configcontrol.NewSecretStore(db, configcontrol.SecretStoreOptions{KEK: kek}); ssErr == nil {
				// Load all vault secrets into a snapshot map so the early resolver
				// does not retain a reference to this short-lived startup DB handle.
				resolved := map[string]string{}
				if metas, listErr := ss.List(ctx); listErr == nil {
					for _, m := range metas {
						if val, getErr := ss.Get(ctx, m.Name); getErr == nil {
							resolved[m.Name] = val
						}
					}
				}
				cleanup = secret.RegisterVaultResolver(func(name string) (string, error) {
					if val, ok := resolved[name]; ok {
						return val, nil
					}
					return "", secret.Errorf(secret.ErrorCodeScopeViolation, "vault secret %q not found", name)
				})
			}
		}
	}

	if safeMode {
		return cleanup, nil
	}
	store, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
	if err != nil {
		cleanup()
		return noop, err
	}
	active, rev, err := store.Active(ctx)
	if err != nil {
		cleanup()
		return noop, err
	}
	if active.ActiveRevision == 0 || rev == nil || strings.TrimSpace(rev.SnapshotJSON) == "" {
		return cleanup, nil
	}
	var overlayMap map[string]any
	if err := json.Unmarshal([]byte(rev.SnapshotJSON), &overlayMap); err != nil {
		cleanup()
		return noop, fmt.Errorf("decode startup config overlay revision %d: %w", rev.Revision, err)
	}
	eff, err := appconfig.LoadEffective(&appconfig.EffectiveOptions{
		BaseYAMLPath: loaded.Path,
		OverlayMap:   overlayMap,
		SafeMode:     false,
	})
	if err != nil {
		cleanup()
		return noop, fmt.Errorf("apply startup config overlay revision %d: %w", rev.Revision, err)
	}
	report, stateErr, capErr := appconfig.ResolveCapabilities(eff.Config)
	if capErr != nil {
		cleanup()
		return noop, fmt.Errorf("resolve capabilities after startup config overlay revision %d: %w", rev.Revision, capErr)
	}
	loaded.Config = eff.Config
	loaded.CapabilityReport = report
	loaded.CapabilityStateError = stateErr
	return cleanup, nil
}

func applyReadOnlyConfigOverlay(ctx context.Context, loaded *appconfig.LoadResult) func() {
	noop := func() {}
	if loaded == nil || loaded.Config == nil {
		return noop
	}
	dbPath, _, _, err := storage.ResolvePaths(&loaded.Config.Storage)
	if err != nil || strings.TrimSpace(dbPath) == "" || dbPath == ":memory:" {
		return noop
	}
	if _, statErr := os.Stat(dbPath); os.IsNotExist(statErr) {
		return noop
	}
	db, err := sqlite.OpenReadOnly(ctx, dbPath)
	if err != nil {
		return noop
	}
	defer func() { _ = db.Close() }()

	cleanup := noop
	identityDir := filepath.Dir(dbPath)
	if _, statErr := os.Stat(filepath.Join(identityDir, appdevice.IdentityFileName)); statErr == nil {
		if identity, idErr := appdevice.LoadOrCreateIdentity(identityDir); idErr == nil {
			if kek, kekErr := secret.ResolveMasterKEKWithDefault(loaded.Config.MasterKeyRef, identity.DeriveSecretVaultKEK); kekErr == nil {
				if ss, ssErr := configcontrol.NewSecretStore(db, configcontrol.SecretStoreOptions{KEK: kek}); ssErr == nil {
					resolved := map[string]string{}
					if metas, listErr := ss.List(ctx); listErr == nil {
						for _, m := range metas {
							if val, getErr := ss.Get(ctx, m.Name); getErr == nil {
								resolved[m.Name] = val
							}
						}
					}
					cleanup = secret.RegisterVaultResolver(func(name string) (string, error) {
						if val, ok := resolved[name]; ok {
							return val, nil
						}
						return "", secret.Errorf(secret.ErrorCodeScopeViolation, "vault secret %q not found", name)
					})
				}
			}
		}
	}

	store, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
	if err != nil {
		cleanup()
		return noop
	}
	active, rev, err := store.Active(ctx)
	if err != nil || active.ActiveRevision == 0 || rev == nil || strings.TrimSpace(rev.SnapshotJSON) == "" {
		return cleanup
	}
	var overlayMap map[string]any
	if err := json.Unmarshal([]byte(rev.SnapshotJSON), &overlayMap); err != nil {
		return cleanup
	}
	eff, err := appconfig.LoadEffective(&appconfig.EffectiveOptions{
		BaseYAMLPath: loaded.Path,
		OverlayMap:   overlayMap,
		SafeMode:     false,
	})
	if err != nil {
		return cleanup
	}
	if report, stateErr, capErr := appconfig.ResolveCapabilities(eff.Config); capErr == nil {
		loaded.CapabilityReport = report
		loaded.CapabilityStateError = stateErr
	}
	loaded.Config = eff.Config
	return cleanup
}

func applyAppChannelBootstrapPolicy(ctx context.Context, db *sql.DB, result *appconfig.LoadResult, cfg *appconfig.Config) bool {
	if db == nil || cfg == nil {
		return false
	}
	if shouldEnableUnclaimedSetupMode(ctx, db, result, cfg) {
		preserveListen := cfg.Channels.App.Enabled && strings.TrimSpace(cfg.Channels.App.ListenAddress) != ""
		cfg.Channels.App.Enabled = true
		if !preserveListen {
			if listen := resolveBootstrapListenAddress(cfg); listen != "" {
				cfg.Channels.App.ListenAddress = listen
			}
		}
		return true
	}
	if shouldKeepAppChannelEnabledOnClaimedYAMLFreeBoot(ctx, db, result, cfg) {
		cfg.Channels.App.Enabled = true
		if strings.TrimSpace(cfg.Channels.App.ListenAddress) == "" {
			cfg.Channels.App.ListenAddress = resolveBootstrapListenAddress(cfg)
		}
		if strings.TrimSpace(cfg.Channels.App.PublicBaseURL) == "" {
			cfg.Channels.App.PublicBaseURL = configcontrol.ResolveSetupBaseURL("", cfg.Channels.App.ListenAddress)
		}
	}
	return false
}

func shouldKeepAppChannelEnabledOnClaimedYAMLFreeBoot(ctx context.Context, db *sql.DB, result *appconfig.LoadResult, cfg *appconfig.Config) bool {
	if db == nil || cfg == nil || cfg.Channels.App.Enabled {
		return false
	}
	if result == nil || !result.DefaultGenerated {
		return false
	}
	if envVal, ok := os.LookupEnv("AURA_CHANNELS_APP_ENABLED"); ok && strings.TrimSpace(envVal) != "" {
		return false
	}
	store, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
	if err != nil {
		return false
	}
	claimed, err := store.HasActiveOwnerDevice(ctx)
	if err != nil || !claimed {
		return false
	}
	active, rev, err := store.Active(ctx)
	if err != nil {
		return false
	}
	if active.ActiveRevision > 0 && rev != nil && strings.TrimSpace(rev.SnapshotJSON) != "" {
		if enabled, explicitlySet := overlayAppChannelEnabled(rev.SnapshotJSON); explicitlySet && !enabled {
			return false
		}
	}
	return true
}

func overlayAppChannelEnabled(snapshotJSON string) (enabled, explicitlySet bool) {
	var snapshot map[string]any
	if err := json.Unmarshal([]byte(snapshotJSON), &snapshot); err != nil {
		return false, false
	}
	channelsMap, ok := snapshot["channels"].(map[string]any)
	if !ok {
		return false, false
	}
	appMap, ok := channelsMap["app"].(map[string]any)
	if !ok {
		return false, false
	}
	val, ok := appMap["enabled"].(bool)
	return val, ok
}

func shouldEnableUnclaimedSetupMode(ctx context.Context, db *sql.DB, result *appconfig.LoadResult, cfg *appconfig.Config) bool {
	if db == nil || cfg == nil {
		return false
	}
	store, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
	if err != nil {
		return false
	}
	claimed, err := store.HasActiveOwnerDevice(ctx)
	if err != nil || claimed {
		return false
	}
	defaultGenerated := result != nil && result.DefaultGenerated
	return defaultGenerated || len(cfg.Models.Definitions) == 0
}

func resolveBootstrapListenAddress(cfg *appconfig.Config) string {
	candidates := []string{
		strings.TrimSpace(os.Getenv("AURA_BOOTSTRAP_LISTEN")),
	}
	if cfg != nil {
		candidates = append(candidates, strings.TrimSpace(cfg.BootstrapListen))
	}
	for _, addr := range candidates {
		if addr != "" && isLoopbackListenAddress(addr) {
			return addr
		}
	}
	return appchannel.DefaultListenAddress
}

func isLoopbackListenAddress(addr string) bool {
	host := addr
	if h, _, err := net.SplitHostPort(addr); err == nil {
		host = h
	}
	host = strings.TrimSpace(strings.Trim(host, "[]"))
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func buildSetupControlService(
	ctx context.Context,
	cfg *appconfig.Config,
	db *sql.DB,
	appStore *appdevice.Store,
	identity *appdevice.ServerIdentity,
	clock func() time.Time,
	logger *slog.Logger,
) (appchannel.SetupControl, error) {
	listenAddr := ""
	publicBaseURL := ""
	if cfg != nil {
		listenAddr = strings.TrimSpace(cfg.Channels.App.ListenAddress)
		publicBaseURL = strings.TrimSpace(cfg.Channels.App.PublicBaseURL)
	}
	if listenAddr == "" || !isLoopbackListenAddress(listenAddr) {
		listenAddr = appchannel.DefaultListenAddress
	}
	rpID, webAuthnOrigins := configcontrol.ResolveWebAuthnOrigin(publicBaseURL, listenAddr)
	store, err := configcontrol.NewStore(db, configcontrol.StoreOptions{
		Clock: clock,
		WebAuthn: &configcontrol.WebAuthnOptions{
			RPID:    rpID,
			Origins: webAuthnOrigins,
		},
	})
	if err != nil {
		return nil, err
	}
	svc := appchannel.NewSetupService(store, appStore, identity, listenAddr)
	if identity != nil {
		token, expiresAt, tokErr := store.IssueSetupToken(ctx)
		if tokErr != nil && !fault.HasCode(tokErr, configcontrol.ErrorCodeSetupAlreadyClaimed) {
			return nil, tokErr
		}
		if tokErr == nil {
			baseURL := configcontrol.ResolveSetupBaseURL(publicBaseURL, listenAddr)
			deepLink, localURL := configcontrol.BuildSetupURIs(baseURL, identity.Fingerprint(), token)
			card := configcontrol.FormatSetupCard(deepLink, localURL, identity.Fingerprint(), expiresAt)
			if logger != nil {
				logger.InfoContext(ctx, "unclaimed setup mode active",
					"component", "app_setup",
					"listen_address", listenAddr,
					"fingerprint", identity.Fingerprint(),
					"expires_at", expiresAt.UTC().Format(time.RFC3339),
				)
			}
			_, _ = fmt.Fprintln(os.Stderr, card)
		}
	}
	return svc, nil
}

type constitutionModuleWiring struct {
	cfg            constitution.Config
	dataRoot       string
	artifactRoot   string
	db             *sql.DB
	archiveSvc     *archive.Service
	broadcaster    *broadcast.Broadcaster
	broadcastCfg   *broadcast.Config
	durableRuntime durable.Runtime
	execJobs       *shellexec.JobManager
	desktopSvc     *desktop.Service
	loc            *time.Location
	now            func() time.Time
	logger         *slog.Logger
}

func buildConstitutionModule(w *constitutionModuleWiring) (*constitution.Module, error) {
	if w == nil || w.db == nil {
		return nil, fault.New(constitution.ErrorCodeInvalidArgument, "constitution wiring and database must not be nil")
	}
	dataRoot := strings.TrimSpace(w.dataRoot)
	if dataRoot == "" && strings.TrimSpace(w.artifactRoot) != "" {
		dataRoot = filepath.Dir(w.artifactRoot)
	}
	var archivePort constitution.ArchiveEstatePort
	if w.archiveSvc != nil {
		archivePort = &appConstitutionArchiveAdapter{
			svc:      w.archiveSvc,
			db:       w.db,
			dataRoot: dataRoot,
		}
	}
	var trustees constitution.TrusteeNotifier
	var challengeNotifier constitution.EstateChallengeNotifier
	if w.broadcaster != nil {
		notifier := &appConstitutionTrusteeNotifier{
			broadcaster: w.broadcaster,
			cfg:         w.broadcastCfg,
		}
		trustees = notifier
		challengeNotifier = notifier
	}
	return constitution.New(&constitution.ModuleDeps{
		Config:   w.cfg,
		DataRoot: dataRoot,
		DB:       w.db,
		Canceller: &appConstitutionInFlightCanceller{
			db:             w.db,
			durableRuntime: w.durableRuntime,
			execJobs:       w.execJobs,
			desktopSvc:     w.desktopSvc,
			now:            w.now,
			logger:         w.logger,
		},
		Archive:           archivePort,
		Trustees:          trustees,
		ChallengeNotifier: challengeNotifier,
		Spend:             &appConstitutionDailySpendTracker{db: w.db, loc: w.loc, now: w.now},
		Now:               w.now,
		Logger:            w.logger,
	})
}

type lateConstitutionPreGate struct {
	mu       sync.RWMutex
	required bool
	preGate  toolbroker.PolicyPreGate
}

func (l *lateConstitutionPreGate) Bind(mod *constitution.Module) {
	if l == nil {
		return
	}
	l.mu.Lock()
	if mod != nil && mod.Service() != nil {
		l.preGate = constitution.NewToolBrokerPreGate(mod.Service(), principal.OwnerID)
	} else {
		l.preGate = nil
	}
	l.mu.Unlock()
}

func (l *lateConstitutionPreGate) EvaluatePreGate(ctx context.Context, req *toolbroker.ToolRequest, def *tools.Definition) (toolbroker.PreGateDecision, error) {
	if l == nil {
		return toolbroker.PreGateDecision{
			Outcome:       toolbroker.PreGateDeny,
			MaxTrustLevel: toolbroker.TrustLevelL0,
			ReasonCode:    string(constitution.ErrorCodeUnavailable),
			Reason:        "constitution pre-gate is not initialized",
		}, fault.New(constitution.ErrorCodeUnavailable, "constitution pre-gate is not initialized")
	}
	l.mu.RLock()
	pg := l.preGate
	reqd := l.required
	l.mu.RUnlock()
	if pg == nil {
		if reqd {
			return toolbroker.PreGateDecision{
				Outcome:       toolbroker.PreGateDeny,
				MaxTrustLevel: toolbroker.TrustLevelL0,
				ReasonCode:    string(constitution.ErrorCodeUnavailable),
				Reason:        "constitution pre-gate is not bound",
			}, nil
		}
		return toolbroker.PreGateDecision{Outcome: toolbroker.PreGateAllow, MaxTrustLevel: toolbroker.TrustLevelL2}, nil
	}
	return pg.EvaluatePreGate(ctx, req, def)
}

type lateConstitutionHaltGate struct {
	mu       sync.RWMutex
	required bool
	gate     constitution.ConstitutionGate
}

func (l *lateConstitutionHaltGate) Bind(mod *constitution.Module) {
	if l == nil {
		return
	}
	l.mu.Lock()
	if mod != nil {
		l.gate = mod.Gate()
	} else {
		l.gate = nil
	}
	l.mu.Unlock()
}

func (l *lateConstitutionHaltGate) IsHalted(ctx context.Context, ownerID string) (bool, error) {
	if l == nil {
		return true, fault.New(constitution.ErrorCodeUnavailable, "constitution halt gate is not initialized")
	}
	l.mu.RLock()
	g := l.gate
	reqd := l.required
	l.mu.RUnlock()
	if g == nil {
		if reqd {
			return true, fault.New(constitution.ErrorCodeUnavailable, "constitution halt gate is not bound")
		}
		return false, nil
	}
	return g.IsHalted(ctx, ownerID)
}

type lateConstitutionToolObserver struct {
	mu  sync.RWMutex
	svc *constitution.Service
}

func (l *lateConstitutionToolObserver) Bind(mod *constitution.Module) {
	if l == nil {
		return
	}
	l.mu.Lock()
	if mod != nil {
		l.svc = mod.Service()
	} else {
		l.svc = nil
	}
	l.mu.Unlock()
}

func (l *lateConstitutionToolObserver) ObserveTool(ctx context.Context, obs *toolbroker.Observation) {
	if l == nil || obs == nil {
		return
	}
	l.mu.RLock()
	svc := l.svc
	l.mu.RUnlock()
	if svc == nil {
		return
	}
	opClass := cmp.Or(strings.TrimSpace(obs.OperationID), strings.TrimSpace(obs.ToolName))
	if opClass == "" || strings.HasPrefix(opClass, "constitution.") || strings.HasPrefix(opClass, "aura_constitution_") {
		return
	}
	violated := obs.Class == toolbroker.ResultPolicyDenied || obs.Class == toolbroker.ResultToolTierDenied || obs.Approval == "denied"
	if violated || obs.Class == toolbroker.ResultOK {
		_, _ = svc.RecordRunOutcome(ctx, principal.OwnerID, opClass, violated)
	}
}

type appConstitutionArchiveAdapter struct {
	svc      *archive.Service
	db       *sql.DB
	dataRoot string
}

// ExportPreserveCircles writes a strictly filtered preserve-circles estate
// bundle containing ONLY resources explicitly bound to preserve_circles.
func (a *appConstitutionArchiveAdapter) ExportPreserveCircles(ctx context.Context, ownerID, outputPath string, preserveCircles []string, preserveBindings []constitution.ResourceBindingRecord) (string, error) {
	if a == nil {
		return "", fault.New(constitution.ErrorCodeUnavailable, "constitution archive adapter is not initialized")
	}
	outPath := strings.TrimSpace(outputPath)
	if outPath == "" {
		base := strings.TrimSpace(a.dataRoot)
		if base == "" {
			base = os.TempDir()
		}
		outPath = filepath.Join(base, "estate-preserve-"+ownerID+".aura-estate.json")
	}
	records := make([]map[string]any, 0, len(preserveBindings))
	for _, b := range preserveBindings {
		rec := map[string]any{
			"resource_kind": b.ResourceKind,
			"resource_id":   b.ResourceID,
			"circle":        b.Circle,
		}
		if a.db != nil && b.ResourceKind == constitution.ResourceKindMemoryDoc {
			var kind, content, createdAt string
			err := a.db.QueryRowContext(ctx, `SELECT kind, content, created_at FROM memory_document WHERE id = ? AND owner_id = ?`, b.ResourceID, ownerID).Scan(&kind, &content, &createdAt)
			if err != nil {
				if !errors.Is(err, sql.ErrNoRows) {
					return "", err
				}
			} else {
				rec["kind"] = kind
				rec["content"] = content
				rec["created_at"] = createdAt
			}
		}
		records = append(records, rec)
	}
	bundle := map[string]any{
		"format_version":   "aura-archive.v1",
		"owner_id":         ownerID,
		"preserve_circles": preserveCircles,
		"records":          records,
	}
	raw, err := constitution.CanonicalJSON(bundle)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(outPath, raw, 0o600); err != nil {
		return "", err
	}
	return outPath, nil
}

func (a *appConstitutionArchiveAdapter) ForgetResource(ctx context.Context, ownerID, targetKind, targetID, reason string) error {
	if a == nil || a.svc == nil {
		return fault.New(constitution.ErrorCodeUnavailable, "constitution archive service is not initialized")
	}
	_, err := a.svc.Forget(ctx, ownerID, &archive.ForgetRequest{
		TargetKind: targetKind,
		TargetID:   targetID,
		Reason:     reason,
	})
	return err
}

type appConstitutionTrusteeNotifier struct {
	broadcaster *broadcast.Broadcaster
	cfg         *broadcast.Config
}

func (n *appConstitutionTrusteeNotifier) NotifyTrustees(ctx context.Context, ownerID, reason string) error {
	if n == nil {
		return errors.New("constitution trustee notifier is not initialized")
	}
	if n.broadcaster == nil {
		return nil
	}
	alias := ""
	if n.cfg != nil {
		alias = strings.TrimSpace(n.cfg.OwnerDestination)
	}
	_, _, err := n.broadcaster.Submit(ctx, &broadcast.Notification{
		Producer:         "constitution",
		IdempotencyKey:   "estate-deadman-" + ownerID,
		DestinationAlias: alias,
		Priority:         broadcast.PriorityUrgent,
		ContentJSON:      notifyContentJSON("Aura owner constitution dead-man switch halted awaiting trustee quorum (" + reason + ")"),
		CreatedAt:        time.Now().UTC(),
	})
	return err
}

func (n *appConstitutionTrusteeNotifier) NotifyEstateChallenge(ctx context.Context, ownerID, challengeNonce string) error {
	if n == nil {
		return errors.New("constitution trustee notifier is not initialized")
	}
	if n.broadcaster == nil {
		return nil
	}
	alias := ""
	if n.cfg != nil {
		alias = strings.TrimSpace(n.cfg.OwnerDestination)
	}
	raw, err := json.Marshal(map[string]any{
		"event_type": "estate_checkin_challenge",
		"ref_id":     ownerID,
		"priority":   "urgent",
	})
	if err != nil {
		return err
	}
	_, _, err = n.broadcaster.Submit(ctx, &broadcast.Notification{
		Producer:         "constitution",
		IdempotencyKey:   "estate-challenge-" + ownerID + "-" + challengeNonce,
		DestinationAlias: alias,
		Priority:         broadcast.PriorityUrgent,
		ContentJSON:      string(raw),
		CreatedAt:        time.Now().UTC(),
	})
	return err
}

type appConstitutionDailySpendTracker struct {
	db  *sql.DB
	loc *time.Location
	now func() time.Time
}

func (t *appConstitutionDailySpendTracker) DailySpendUSD(ctx context.Context, _ string) (float64, error) {
	if t == nil || t.db == nil {
		return 0, fault.New(constitution.ErrorCodeUnavailable, "constitution daily spend tracker requires a database")
	}
	clock := t.now
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	dayWindow := usage.DayWindow(clock(), t.loc)
	var totalMicros int64
	if err := t.db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(e.cost_micros), 0)
		FROM usage_entry e
		JOIN usage_reservation r ON r.id = e.reservation_id
		WHERE r.window_day = ?
	`, dayWindow).Scan(&totalMicros); err != nil {
		return 0, err
	}
	return float64(totalMicros) / 1_000_000.0, nil
}

type appConstitutionInFlightCanceller struct {
	db             *sql.DB
	durableRuntime durable.Runtime
	execJobs       *shellexec.JobManager
	desktopSvc     *desktop.Service
	now            func() time.Time
	logger         *slog.Logger
}

func (c *appConstitutionInFlightCanceller) CancelOwnerInFlight(ctx context.Context, ownerID, reason string) (constitution.InFlightCancelResult, error) {
	if c == nil || c.db == nil {
		return constitution.InFlightCancelResult{}, fault.New(constitution.ErrorCodeUnavailable, "constitution in-flight canceller requires a database")
	}
	clock := c.now
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	nowStr := clock().UTC().Format(time.RFC3339Nano)
	conn := sqlite.Conn(ctx, c.db)
	var out constitution.InFlightCancelResult
	var errs []error

	if keys, err := querySingleStringColumn(ctx, conn, `SELECT key FROM durable_run WHERE state = 'running' AND cancel_requested = 0`); err == nil {
		for _, k := range keys {
			if c.durableRuntime != nil {
				if cErr := c.durableRuntime.Cancel(ctx, durable.RunRef{Key: k}); cErr != nil {
					errs = append(errs, cErr)
					continue
				}
				out.DurableRunsCancelled++
				continue
			}
			if res, uErr := conn.ExecContext(ctx, `UPDATE durable_run SET cancel_requested = 1, updated_at = ? WHERE key = ? AND state = 'running'`, nowStr, k); uErr != nil {
				errs = append(errs, uErr)
			} else if n, nErr := res.RowsAffected(); nErr == nil {
				out.DurableRunsCancelled += int(n)
			}
		}
	} else {
		errs = append(errs, err)
	}

	if jobIDs, err := querySingleStringColumn(ctx, conn, `SELECT id FROM exec_job WHERE owner_id = ? AND state = 'running'`, ownerID); err == nil {
		for _, id := range jobIDs {
			if c.execJobs != nil {
				if _, stopped, sErr := c.execJobs.Stop(ctx, id); sErr != nil {
					errs = append(errs, sErr)
				} else if stopped {
					out.ExecJobsCancelled++
					continue
				}
			}
			if res, uErr := conn.ExecContext(ctx, `UPDATE exec_job SET state = 'stopped', reason = ?, finished_at = ?, updated_at = ? WHERE id = ? AND state = 'running'`, reason, nowStr, nowStr, id); uErr != nil {
				errs = append(errs, uErr)
			} else if n, nErr := res.RowsAffected(); nErr == nil {
				out.ExecJobsCancelled += int(n)
			}
		}
	} else {
		errs = append(errs, err)
	}

	if res, err := conn.ExecContext(ctx, `
		UPDATE child_run
		SET state = 'cancelled', error_code = 'constitution_halted', error_message = ?, completed_at = ?, updated_at = ?
		WHERE state IN ('queued','running')
		  AND parent_session_id IN (SELECT id FROM session WHERE owner_id = ?)
	`, reason, nowStr, nowStr, ownerID); err != nil {
		errs = append(errs, err)
	} else if n, nErr := res.RowsAffected(); nErr == nil {
		out.ChildRunsCancelled = int(n)
	}

	if c.desktopSvc != nil {
		if _, dErr := c.desktopSvc.AbortAllActiveSessions(ctx, ownerID, "constitution_halt:"+reason); dErr != nil {
			errs = append(errs, dErr)
		}
	}

	return out, errors.Join(errs...)
}

func querySingleStringColumn(ctx context.Context, conn interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, query string, args ...any) ([]string, error) {
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

type meetingsModuleWiring struct {
	cfg      *appconfig.Config
	db       *sql.DB
	stt      speech.SpeechToTextPort
	localLLM aurallm.LLM
	cloudLLM aurallm.LLM
	hub      *turn.SessionHub
	nodesSvc *nodes.Service
	now      func() time.Time
	logger   *slog.Logger
}

func buildMeetingsModule(w *meetingsModuleWiring) (*meetings.Module, error) {
	if w == nil || w.cfg == nil || w.db == nil {
		return nil, errors.New("meetings wiring requires config and database")
	}
	var localCapture meetings.CaptureProvider
	if w.nodesSvc != nil {
		p, err := meetings.NewLocalDeviceCaptureProvider(&meetingsNodeAuthorizer{nodesSvc: w.nodesSvc})
		if err != nil {
			return nil, err
		}
		localCapture = p
	}
	var sttRouter *meetings.STTRouter
	if w.stt != nil {
		var localSTT speech.SpeechToTextPort
		localProviderID := strings.TrimSpace(w.cfg.Meetings.LocalSTTProvider)
		if localProviderID != "" && isLocalSpeechProvider(&w.cfg.Speech, localProviderID) {
			localSTT = w.stt
		} else {
			localProviderID = ""
		}
		sttRouter = meetings.NewSTTRouter(&meetings.STTRouterOptions{
			LocalSTT:             localSTT,
			LocalProviderID:      localProviderID,
			CloudSTT:             w.stt,
			AllowCloudFallback:   w.cfg.Meetings.AllowCloudSTTFallback,
			MinSegmentConfidence: w.cfg.Meetings.MinSegmentConfidence,
		})
	}
	var synth meetings.Synthesizer
	if w.localLLM != nil || w.cloudLLM != nil {
		s, err := meetings.NewLLMSynthesizer(&meetings.LLMSynthesizerOptions{
			LocalLLM:      w.localLLM,
			CloudLLM:      w.cloudLLM,
			PrivacyConfig: w.cfg.Privacy,
			SecretSource:  &strictSecretSource{cfg: w.cfg},
			Clock:         w.now,
		})
		if err != nil {
			return nil, err
		}
		synth = s
	}
	var pub meetings.EventPublisher
	if w.hub != nil {
		pub = &meetingsHubPublisher{hub: w.hub}
	}
	return meetings.New(&meetings.ModuleDeps{
		Config:       w.cfg.Meetings,
		DB:           w.db,
		LocalCapture: localCapture,
		STTRouter:    sttRouter,
		Synthesizer:  synth,
		Publisher:    pub,
		Clock:        w.now,
		Logger:       w.logger,
	})
}

type meetingsNodeAuthorizer struct {
	nodesSvc *nodes.Service
}

func (a *meetingsNodeAuthorizer) CheckMeetingCapture(ctx context.Context, ownerID, deviceID string) error {
	if a == nil || a.nodesSvc == nil {
		return errors.New("nodes service unavailable")
	}
	_, err := a.nodesSvc.ResolveTargetDevice(ctx, ownerID, nodes.CapAudioMeetingCapture, deviceID, "", "")
	return err
}

func (a *meetingsNodeAuthorizer) StartMeetingCapture(ctx context.Context, ownerID, deviceID, meetingID string, confidential bool) error {
	if a == nil || a.nodesSvc == nil {
		return errors.New("nodes service unavailable")
	}
	payload, err := json.Marshal(map[string]any{
		"meeting_id":   meetingID,
		"confidential": confidential,
	})
	if err != nil {
		return err
	}
	_, err = a.nodesSvc.DispatchCommand(ctx, &nodes.DispatchRequest{
		OwnerID:      ownerID,
		DeviceID:     deviceID,
		CapabilityID: nodes.CapAudioMeetingCapture,
		Action:       "start",
		Params:       payload,
	})
	return err
}

func (a *meetingsNodeAuthorizer) StopMeetingCapture(ctx context.Context, ownerID, deviceID, meetingID, reason string) error {
	if a == nil {
		return errors.New("meetings node authorizer is not initialized")
	}
	if a.nodesSvc == nil {
		return nil
	}
	payload, err := json.Marshal(map[string]any{
		"meeting_id": meetingID,
		"reason":     reason,
	})
	if err != nil {
		return err
	}
	_, err = a.nodesSvc.DispatchCommand(ctx, &nodes.DispatchRequest{
		OwnerID:      ownerID,
		DeviceID:     deviceID,
		CapabilityID: nodes.CapAudioMeetingCapture,
		Action:       "stop",
		Params:       payload,
	})
	return err
}

type meetingsHubPublisher struct {
	hub *turn.SessionHub
}

func (p *meetingsHubPublisher) PublishMeetingEvent(_ context.Context, ev *meetings.MeetingEvent) error {
	if p == nil {
		return errors.New("meetings hub publisher is not initialized")
	}
	if p.hub == nil || ev == nil {
		return nil
	}
	raw, err := json.Marshal(ev.Payload)
	if err != nil {
		return err
	}
	p.hub.Publish(ev.OwnerID, &turn.HubFrame{
		Stream:  turn.HubStreamMeeting,
		Type:    ev.Type,
		Payload: raw,
	})
	return nil
}

type appMeetingsServiceAdapter struct {
	svc *meetings.Service
}

func newAppMeetingsServiceAdapter(svc *meetings.Service) appchannel.MeetingService {
	if svc == nil {
		return nil
	}
	return &appMeetingsServiceAdapter{svc: svc}
}

func (a *appMeetingsServiceAdapter) StartMeeting(ctx context.Context, ownerID string, body json.RawMessage) (any, error) {
	var req meetings.StartMeetingRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, err
	}
	req.OwnerID = ownerID
	return a.svc.StartMeeting(ctx, &req)
}

func (a *appMeetingsServiceAdapter) StopMeeting(ctx context.Context, ownerID, meetingID, reason string) (any, error) {
	return a.svc.StopMeeting(ctx, ownerID, meetingID, reason)
}

func (a *appMeetingsServiceAdapter) ResolveObjectionDisposition(ctx context.Context, ownerID, meetingID, disposition string) error {
	return a.svc.ResolveObjectionDisposition(ctx, ownerID, meetingID, disposition)
}

func (a *appMeetingsServiceAdapter) ListMeetings(ctx context.Context, ownerID string, limit int) (any, error) {
	return a.svc.ListMeetings(ctx, ownerID, limit)
}

func (a *appMeetingsServiceAdapter) GetMeeting(ctx context.Context, ownerID, meetingID string) (any, error) {
	return a.svc.GetMeetingDetail(ctx, ownerID, meetingID)
}

func (a *appMeetingsServiceAdapter) GetTranscript(ctx context.Context, ownerID, meetingID string, fromSeq int64, limit int) (any, error) {
	return a.svc.GetTranscript(ctx, ownerID, meetingID, fromSeq, limit)
}

func (a *appMeetingsServiceAdapter) RenameSpeaker(ctx context.Context, ownerID, meetingID, speakerLabel, displayName string) (any, error) {
	return a.svc.RenameSpeaker(ctx, ownerID, meetingID, speakerLabel, displayName)
}

func (a *appMeetingsServiceAdapter) AskPrivateQuestion(ctx context.Context, ownerID, meetingID, question string) (any, error) {
	return a.svc.AskPrivateQuestion(ctx, ownerID, meetingID, question)
}

func (a *appMeetingsServiceAdapter) RequestFollowUpSend(ctx context.Context, ownerID, meetingID, draftID string) (any, error) {
	return a.svc.RequestFollowUpSendApproval(ctx, ownerID, meetingID, draftID)
}

func (a *appMeetingsServiceAdapter) EraseMeeting(ctx context.Context, ownerID, meetingID string) error {
	return a.svc.EraseMeeting(ctx, ownerID, meetingID)
}

func isLocalSpeechProvider(cfg *speech.Config, providerID string) bool {
	if cfg == nil {
		return false
	}
	p, ok := cfg.Providers[providerID]
	if !ok || !p.AllowPrivateEndpoint {
		return false
	}
	parsed, err := url.Parse(strings.TrimSpace(p.BaseURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate())
}

type purchasesModuleWiring struct {
	cfg             *appconfig.Config
	db              *sql.DB
	broadcaster     *broadcast.Broadcaster
	browserMod      *browser.Module
	delegationStore *platformdelegation.Store
	effects         *effect.Executor
	vault           *secret.Vault
	clock           purchases.Clock
	logger          *slog.Logger
}

func buildPurchasesModule(w *purchasesModuleWiring) (*purchases.Module, error) {
	if w == nil || w.cfg == nil || w.db == nil {
		return nil, errors.New("purchases wiring requires config and database")
	}
	var issuer purchases.VirtualCardIssuerPort
	if w.cfg.Purchases.Enabled && strings.TrimSpace(w.cfg.Purchases.Issuer.Provider) != "" && strings.TrimSpace(w.cfg.Purchases.Issuer.BaseURL) != "" {
		apiKey := ""
		if w.vault != nil {
			apiKey = w.vault.Raw("purchases_issuer_api_key")
		}
		if apiKey != "" {
			var err error
			issuer, err = purchases.NewHTTPVirtualCardIssuer(
				w.cfg.Purchases.Issuer.Provider,
				w.cfg.Purchases.Issuer.BaseURL,
				apiKey,
				time.Duration(w.cfg.Purchases.Issuer.Timeout),
				nil,
			)
			if err != nil {
				return nil, err
			}
		}
	}
	var receiptEmitter purchases.ReceiptEmitterPort
	if w.delegationStore != nil {
		receiptEmitter = &purchasesReceiptEmitterAdapter{store: w.delegationStore}
	}
	var notifier purchases.OwnerNotifierPort
	if w.broadcaster != nil {
		notifier = &purchasesOwnerNotifierAdapter{broadcaster: w.broadcaster}
	}
	var browserPort purchases.IsolatedBrowserPort
	if w.browserMod != nil {
		browserPort = &purchasesIsolatedBrowserAdapter{mod: w.browserMod}
	}
	var effectReconciler purchases.EffectReconcilerPort
	if w.effects != nil {
		effectReconciler = &purchasesEffectReconcilerAdapter{effects: w.effects}
	}
	return purchases.New(&purchases.ModuleDeps{
		Config:           w.cfg.Purchases,
		DB:               w.db,
		Issuer:           issuer,
		Browser:          browserPort,
		ReceiptEmitter:   receiptEmitter,
		EffectReconciler: effectReconciler,
		Notifier:         notifier,
		Clock:            w.clock,
		Logger:           w.logger,
	})
}

type purchasesEffectReconcilerAdapter struct {
	effects *effect.Executor
}

func (a *purchasesEffectReconcilerAdapter) ResolveEffect(ctx context.Context, intentID string, succeeded bool, receipt json.RawMessage, safeErrorCode string) error {
	if a == nil || a.effects == nil {
		return errors.New("purchases effect reconciler is not initialized")
	}
	if a.effects.Journal() == nil || strings.TrimSpace(intentID) == "" {
		return nil
	}
	_, err := a.effects.Journal().Resolve(ctx, intentID, effect.Resolution{
		Succeeded:     succeeded,
		Receipt:       receipt,
		SafeErrorCode: safeErrorCode,
	})
	return err
}

type purchasesReceiptEmitterAdapter struct {
	store *platformdelegation.Store
}

func (a *purchasesReceiptEmitterAdapter) EmitPurchaseReceipt(ctx context.Context, ownerID, intentID, requestDigest, outcome string, settledAt time.Time) (string, error) {
	if a == nil || a.store == nil {
		return "", errors.New("purchases receipt emitter is not initialized")
	}
	rec, err := a.store.EmitReceiptForSettlement(ctx, ownerID, intentID, requestDigest, outcome, settledAt)
	if err != nil {
		return "", err
	}
	return rec.ID, nil
}

type purchasesOwnerNotifierAdapter struct {
	broadcaster *broadcast.Broadcaster
}

func (a *purchasesOwnerNotifierAdapter) NotifyOwner(ctx context.Context, note *purchases.OwnerNotification) error {
	if a == nil {
		return errors.New("purchases owner notifier is not initialized")
	}
	if a.broadcaster == nil || note == nil {
		return nil
	}
	priority := broadcast.PriorityInfo
	switch note.Priority {
	case "urgent":
		priority = broadcast.PriorityUrgent
	case "warning":
		priority = broadcast.PriorityWarning
	}
	_, _, err := a.broadcaster.Submit(ctx, &broadcast.Notification{
		Producer:       "purchases",
		IdempotencyKey: note.IdempotencyKey,
		Priority:       priority,
		ContentJSON:    notifyContentJSON(note.Title + "\n" + note.Body),
		CreatedAt:      time.Now().UTC(),
	})
	return err
}

type purchasesIsolatedBrowserAdapter struct {
	mod *browser.Module
}

func (a *purchasesIsolatedBrowserAdapter) OpenIsolatedCheckout(ctx context.Context, allowedHosts []string) (purchases.IsolatedBrowserSession, error) {
	if a == nil || a.mod == nil {
		return nil, fault.New(purchases.ErrorCodeCheckoutFailed, "browser module is unavailable")
	}
	iso, err := a.mod.OpenIsolatedContext(ctx, &browser.IsolatedSessionSpec{
		AllowedHosts: allowedHosts,
	})
	if err != nil {
		return nil, err
	}
	return &purchasesCDPSession{iso: iso}, nil
}

type purchasesCDPSession struct {
	iso        *browser.IsolatedContext
	currentURL string
}

func (s *purchasesCDPSession) Navigate(ctx context.Context, targetURL string) error {
	if _, err := s.iso.Client.Navigate(ctx, s.iso.SessionID, targetURL, "load"); err != nil {
		return err
	}
	s.currentURL = targetURL
	return nil
}

func (s *purchasesCDPSession) ReadCheckoutSnapshot(ctx context.Context) (*purchases.BrowserCheckoutSnapshot, error) {
	dom, err := s.iso.Client.ExtractDOM(ctx, s.iso.SessionID, 64*1024)
	if err != nil {
		return nil, err
	}
	lower := strings.ToLower(dom.Text)
	verify := strings.Contains(lower, "3d secure") || strings.Contains(lower, "one-time passcode") || strings.Contains(lower, "otp") || strings.Contains(lower, "captcha")
	oos := strings.Contains(lower, "out of stock") || strings.Contains(lower, "sold out")
	origin := cmp.Or(dom.URL, s.currentURL)
	currency, totalMinor := extractCheckoutTotalFromText(dom.Text)
	summary := dom.Text
	if len(summary) > 512 {
		summary = summary[:512]
	}
	return &purchases.BrowserCheckoutSnapshot{
		Origin:             origin,
		Currency:           currency,
		TotalMinor:         totalMinor,
		OutOfStock:         oos,
		VerificationNeeded: verify,
		SummaryText:        summary,
	}, nil
}

var checkoutTotalPattern = regexp.MustCompile(`(?i)(?:order\s+total|grand\s+total|amount\s+due|total)\s*[:\-]?\s*(USD|EUR|GBP|CAD|AUD|JPY|\$|€|£)?\s*([0-9][0-9,]*)(?:\.([0-9]{2}))?\s*(USD|EUR|GBP|CAD|AUD|JPY)?`)

func extractCheckoutTotalFromText(text string) (currency string, totalMinor int64) {
	matches := checkoutTotalPattern.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		return "", 0
	}
	m := matches[len(matches)-1]
	sym := strings.TrimSpace(cmp.Or(m[1], m[4]))
	switch strings.ToUpper(sym) {
	case "$", "USD":
		currency = "USD"
	case "€", "EUR":
		currency = "EUR"
	case "£", "GBP":
		currency = "GBP"
	case "CAD", "AUD", "JPY":
		currency = strings.ToUpper(sym)
	}
	majorStr := strings.ReplaceAll(m[2], ",", "")
	major, err := strconv.ParseInt(majorStr, 10, 64)
	if err != nil || major < 0 || major > math.MaxInt64/100 {
		return currency, 0
	}
	var frac int64
	if m[3] != "" {
		frac, err = strconv.ParseInt(m[3], 10, 64)
		if err != nil || frac < 0 || frac > 99 {
			return currency, 0
		}
	}
	if currency == "JPY" {
		return currency, major
	}
	return currency, major*100 + frac
}

func (s *purchasesCDPSession) InjectPaymentFields(ctx context.Context, creds *purchases.EphemeralCardCredentials) error {
	if creds == nil {
		return fault.New(purchases.ErrorCodeInvalidArgument, "ephemeral credentials are required")
	}
	expStr := fmt.Sprintf("%02d/%02d", creds.ExpMonth, creds.ExpYear%100)
	if err := s.iso.Client.AtomicFill(ctx, s.iso.SessionID, `input[autocomplete="cc-number"]`, s.currentURL, string(creds.PAN)); err != nil {
		return err
	}
	if err := s.iso.Client.AtomicFill(ctx, s.iso.SessionID, `input[autocomplete="cc-csc"]`, s.currentURL, string(creds.CVV)); err != nil {
		return err
	}
	if err := s.iso.Client.AtomicFill(ctx, s.iso.SessionID, `input[autocomplete="cc-exp"]`, s.currentURL, expStr); err != nil {
		return err
	}
	if creds.CardholderName != "" {
		_ = s.iso.Client.AtomicFill(ctx, s.iso.SessionID, `input[autocomplete="cc-name"]`, s.currentURL, creds.CardholderName)
	}
	return nil
}

func (s *purchasesCDPSession) SubmitCheckout(ctx context.Context) (*purchases.BrowserCheckoutSnapshot, error) {
	if err := s.iso.Client.AtomicClick(ctx, s.iso.SessionID, `button[type="submit"]`, s.currentURL); err != nil {
		return nil, err
	}
	return s.ReadCheckoutSnapshot(ctx)
}

func (s *purchasesCDPSession) WaitForVerification(ctx context.Context, timeout time.Duration) (*purchases.BrowserCheckoutSnapshot, error) {
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-waitCtx.Done():
			return nil, waitCtx.Err()
		case <-ticker.C:
			snap, err := s.ReadCheckoutSnapshot(waitCtx)
			if err != nil {
				continue
			}
			if !snap.VerificationNeeded {
				return snap, nil
			}
		}
	}
}

func (s *purchasesCDPSession) Close() error {
	if s == nil || s.iso == nil || s.iso.Close == nil {
		return nil
	}
	return s.iso.Close()
}

type purchasesProactiveSource struct {
	service *purchases.Service
}

func (s *purchasesProactiveSource) Name() string {
	return proactive.SourcePurchases
}

func (s *purchasesProactiveSource) Observe(ctx context.Context, since time.Time) ([]proactive.Observation, error) {
	if s == nil || s.service == nil {
		return nil, errors.New("purchases proactive source is not initialized")
	}
	obs, err := s.service.ObserveDeliveries(ctx, since)
	if err != nil {
		return nil, err
	}
	out := make([]proactive.Observation, 0, len(obs))
	for i := range obs {
		item := obs[i]
		out = append(out, proactive.Observation{
			Source:     proactive.SourcePurchases,
			ExternalID: item.OrderID,
			Category:   "delivery",
			StateKey:   item.DeliveryStatus + ":" + item.DisputeStatus,
			Priority:   cmp.Or(item.Priority, proactive.PriorityInfo),
			Title:      item.Title,
			Summary:    item.Summary,
			Attributes: map[string]any{
				"order_id":        item.OrderID,
				"merchant_name":   item.MerchantName,
				"delivery_status": item.DeliveryStatus,
				"dispute_status":  item.DisputeStatus,
				"tracking_number": item.TrackingNumber,
				"carrier":         item.Carrier,
			},
			OccurredAt: item.OccurredAt,
		})
	}
	return out, nil
}

type appPurchasesServiceAdapter struct {
	svc *purchases.Service
}

func newAppPurchasesServiceAdapter(svc *purchases.Service) appchannel.PurchasesService {
	if svc == nil {
		return nil
	}
	return &appPurchasesServiceAdapter{svc: svc}
}

func (a *appPurchasesServiceAdapter) ListOrdersAndBudget(ctx context.Context, req *appchannel.PurchasesListRequest) (json.RawMessage, error) {
	orders, err := a.svc.ListOrders(ctx, req.OwnerID, purchases.ListOrdersFilter{
		Status:         req.Status,
		DeliveryStatus: req.DeliveryStatus,
		GoalID:         req.GoalID,
		Limit:          req.Limit,
		Offset:         req.Offset,
	})
	if err != nil {
		return nil, err
	}
	budget, err := a.svc.GetPolicyWithUsage(ctx, req.OwnerID)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(struct {
		Orders []purchases.Order         `json:"orders"`
		Budget purchases.PolicyWithUsage `json:"budget"`
	}{
		Orders: orders,
		Budget: budget,
	})
	if err != nil {
		return nil, err
	}
	return raw, nil
}

func (a *appPurchasesServiceAdapter) GetOrderDetail(ctx context.Context, ownerID, orderID string) (json.RawMessage, error) {
	detail, err := a.svc.GetOrderDetail(ctx, ownerID, orderID)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(detail)
	if err != nil {
		return nil, err
	}
	return raw, nil
}

func (a *appPurchasesServiceAdapter) ReconcileOrder(ctx context.Context, ownerID, orderID string) (json.RawMessage, error) {
	res, err := a.svc.ReconcileOrder(ctx, ownerID, orderID)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(res)
	if err != nil {
		return nil, err
	}
	return raw, nil
}

type appDesktopTalkBridge struct {
	manager func() *talk.Manager
}

func (b *appDesktopTalkBridge) PushScreenShareFrame(ctx context.Context, ownerID, talkSessionID string, jpeg []byte, width, height uint16, seq uint32) error {
	if b == nil || b.manager == nil {
		return desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "talk bridge is unavailable")
	}
	mgr := b.manager()
	if mgr == nil {
		return desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "talk manager is unavailable")
	}
	sess, err := mgr.GetSession(ownerID, talkSessionID)
	if err != nil {
		return err
	}
	return sess.PushVideoFrame(ctx, jpeg, width, height, seq, false, true)
}

type desktopVaultResolver struct{}

func (desktopVaultResolver) LookupVaultSecret(_ context.Context, vaultName string) ([]byte, error) {
	if !secret.ValidVaultName(vaultName) {
		return nil, desktop.Errorf(desktop.ErrorCodeInvalidArgument, "invalid vault secret name")
	}
	val, err := (secret.Reference{Vault: vaultName}).Resolve()
	if err != nil {
		return nil, desktop.Wrapf(desktop.ErrorCodePolicyDenied, err, "resolve vault secret")
	}
	return []byte(val), nil
}

const localAstralKeyFilename = "astral-local-x25519.key"

func loadOrCreateLocalAstralKeypair(dataDir string) (*ecdh.PrivateKey, error) {
	if strings.TrimSpace(dataDir) == "" {
		return ecdh.X25519().GenerateKey(rand.Reader)
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create astral key dir: %w", err)
	}
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return nil, fmt.Errorf("open astral key root: %w", err)
	}
	defer func() { _ = root.Close() }()

	info, statErr := root.Stat(localAstralKeyFilename)
	if statErr == nil {
		if goruntime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
			return nil, fmt.Errorf("astral x25519 key file permissions %o must be 0600", info.Mode().Perm())
		}
		raw, readErr := root.ReadFile(localAstralKeyFilename)
		if readErr != nil {
			return nil, fmt.Errorf("read astral x25519 key: %w", readErr)
		}
		defer clear(raw)
		key, parseErr := ecdh.X25519().NewPrivateKey(raw)
		if parseErr != nil {
			return nil, fmt.Errorf("parse astral x25519 key: %w", parseErr)
		}
		return key, nil
	}
	if !errors.Is(statErr, os.ErrNotExist) {
		return nil, fmt.Errorf("stat astral x25519 key: %w", statErr)
	}
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate astral x25519 key: %w", err)
	}
	tmpName := localAstralKeyFilename + ".tmp-" + rand.Text()
	f, err := root.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create temp astral key file: %w", err)
	}
	rawBytes := key.Bytes()
	_, writeErr := f.Write(rawBytes)
	clear(rawBytes)
	syncErr := f.Sync()
	closeErr := f.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil {
		_ = root.Remove(tmpName)
		return nil, fmt.Errorf("write astral x25519 key: %w", cmp.Or(writeErr, syncErr, closeErr))
	}
	if err := root.Rename(tmpName, localAstralKeyFilename); err != nil {
		_ = root.Remove(tmpName)
		return nil, fmt.Errorf("install astral x25519 key: %w", err)
	}
	if goruntime.GOOS != "windows" {
		if dirFile, dirErr := root.Open("."); dirErr == nil {
			_ = dirFile.Sync()
			_ = dirFile.Close()
		}
	}
	return key, nil
}

func localAstralManifestSHA256(status nodeclientdesktop.OSStatus) string {
	canonical := fmt.Sprintf(
		"local-astral-v1|os=%s|overlay_excl=%t|mouse_hook=%t",
		strings.TrimSpace(status.OS),
		status.OverlayExclusionSupported,
		status.PhysicalMouseHookSupported,
	)
	sum := sha256.Sum256([]byte(canonical))
	return hex.EncodeToString(sum[:])
}

func permissionStatusLabel(granted bool) string {
	if granted {
		return "granted"
	}
	return "denied"
}

type localAstralAbortHook struct {
	mu  sync.RWMutex
	svc *desktop.Service
}

func (h *localAstralAbortHook) attachService(svc *desktop.Service) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.svc = svc
	h.mu.Unlock()
}

func (h *localAstralAbortHook) onAbort(ev nodeclientdesktop.PhysicalOverrideEvent) {
	if h == nil || strings.TrimSpace(ev.SessionID) == "" {
		return
	}
	h.mu.RLock()
	svc := h.svc
	h.mu.RUnlock()
	if svc == nil {
		return
	}
	abortCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = svc.AbortSession(abortCtx, ev.SessionID, "physical_override", cmp.Or(strings.TrimSpace(ev.Reason), "owner_physical_override"))
}

func (h *localAstralAbortHook) onOverlayAction(ev *nodeclientdesktop.DriverEvent) {
	if h == nil || ev == nil || strings.TrimSpace(ev.SessionID) == "" {
		return
	}
	h.mu.RLock()
	svc := h.svc
	h.mu.RUnlock()
	if svc == nil {
		return
	}
	actCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	switch strings.ToLower(strings.TrimSpace(ev.Action)) {
	case "pause":
		_, _ = svc.PauseSession(actCtx, ev.SessionID)
	case "resume":
		_, _ = svc.ResumeSession(actCtx, ev.SessionID)
	}
}

type localAstralNodeInspector struct {
	devices *appdevice.Store
	driver  nodeclientdesktop.NativeDriver
	pubKey  []byte
}

func (i *localAstralNodeInspector) InspectDesktopNode(ctx context.Context, deviceID string) (desktop.NodeDeviceStatus, error) {
	if i == nil || i.devices == nil || i.driver == nil {
		return desktop.NodeDeviceStatus{}, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "local astral inspector unavailable")
	}
	dev, found, err := i.devices.GetDevice(ctx, deviceID)
	if err != nil {
		return desktop.NodeDeviceStatus{}, err
	}
	if !found {
		return desktop.NodeDeviceStatus{}, desktop.Errorf(desktop.ErrorCodePolicyDenied, "desktop device not found")
	}
	status, err := i.driver.OSStatus(ctx)
	if err != nil {
		return desktop.NodeDeviceStatus{}, desktop.Wrapf(desktop.ErrorCodeCapabilityUnavailable, err, "query local astral OS status")
	}
	return desktop.NodeDeviceStatus{
		DeviceID:                 dev.ID,
		OwnerID:                  dev.OwnerID,
		Active:                   dev.Active(),
		HasDesktopUseCapability:  dev.HasCapability(appdevice.CapabilityDesktopUse),
		ManifestSHA256:           localAstralManifestSHA256(status),
		AccessibilityPermission:  permissionStatusLabel(status.AccessibilityGranted),
		ScreenRecordingPerm:      permissionStatusLabel(status.ScreenRecordingGranted),
		ScreenUnlocked:           status.ScreenUnlocked,
		InputMonitoringAvailable: status.InputMonitoringGranted,
		EncryptionPublicKey:      slices.Clone(i.pubKey),
	}, nil
}

type localAstralNodeBackend struct {
	adapter         *nodeclientdesktop.LiveAdapter
	cfg             desktop.Config
	now             func() time.Time
	onOverlayAction func(*nodeclientdesktop.DriverEvent)
}

func (b *localAstralNodeBackend) Start(ctx context.Context, req *desktop.StartBackendRequest) (desktop.BackendSession, error) {
	if b == nil || b.adapter == nil {
		return desktop.BackendSession{}, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "local astral backend unavailable")
	}
	if req == nil {
		return desktop.BackendSession{}, desktop.Errorf(desktop.ErrorCodeInvalidArgument, "start request must not be nil")
	}
	mode := strings.TrimSpace(req.Mode)
	if mode == "" {
		mode = nodeclientdesktop.SessionModeCopilot
	}
	if err := b.adapter.StartSession(ctx, &nodeclientdesktop.LiveSessionConfig{
		SessionID:              req.SessionID,
		DeviceID:               req.DeviceID,
		Mode:                   mode,
		AllowedApps:            req.AllowedApps,
		SensitiveApps:          req.SensitiveApps,
		BuiltinDenylistEnabled: req.BuiltinDenylistEnabled,
		PanicHotkey:            cmp.Or(strings.TrimSpace(req.PanicHotkey), b.cfg.LiveNode.PanicHotkey),
		PhysicalOverridePx:     b.cfg.LiveNode.PhysicalOverridePx,
		MaskPaddingPx:          b.cfg.Perception.MaskPaddingPx,
		OnOverlayAction:        b.onOverlayAction,
	}); err != nil {
		return desktop.BackendSession{}, err
	}
	w, h, parseErr := desktop.ParseResolution(req.Resolution)
	if parseErr != nil {
		w, h = 1280, 800
	}
	return desktop.BackendSession{
		SessionID:     req.SessionID,
		Target:        desktop.TargetNode,
		DeviceID:      req.DeviceID,
		DisplayWidth:  w,
		DisplayHeight: h,
		StartedAt:     b.now().UTC(),
	}, nil
}

func (b *localAstralNodeBackend) Inspect(ctx context.Context, _ string) (*desktop.AccessibilitySnapshot, error) {
	if b == nil || b.adapter == nil {
		return nil, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "local astral backend unavailable")
	}
	snap, err := b.adapter.Snapshot(ctx, nodeclientdesktop.SnapshotOptions{
		MaxNodes: b.cfg.Perception.MaxA11yNodes,
		MaxDepth: b.cfg.Perception.MaxA11yDepth,
	})
	if err != nil {
		return nil, err
	}
	a11yNodes := make([]desktop.A11yNode, 0, len(snap.Elements))
	for i := range snap.Elements {
		el := &snap.Elements[i]
		a11yNodes = append(a11yNodes, desktop.A11yNode{
			RefID:         el.RefID,
			Role:          el.Role,
			Name:          el.Name,
			AppID:         el.AppID,
			WindowTitle:   el.WindowTitle,
			Bounds:        el.Bounds,
			Editable:      el.Editable,
			PasswordField: el.PasswordField,
		})
	}
	return &desktop.AccessibilitySnapshot{
		CapturedAt:   b.now().UTC(),
		FocusedAppID: snap.FocusedApp,
		FocusedRefID: snap.FocusedRef,
		Nodes:        a11yNodes,
		Truncated:    snap.Truncated,
	}, nil
}

func (b *localAstralNodeBackend) CaptureMasked(ctx context.Context, _ string) (*desktop.MaskedCapture, error) {
	if b == nil || b.adapter == nil {
		return nil, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "local astral backend unavailable")
	}
	frame, err := b.adapter.CaptureMaskedFrame(ctx, nodeclientdesktop.CaptureOptions{
		ForceKeyframe: true,
		Format:        "png",
		MaxWidth:      b.cfg.Preview.MaxWidth,
	})
	if err != nil {
		return nil, err
	}
	return &desktop.MaskedCapture{
		PNGBytes:       frame.ImageBytes,
		Width:          frame.Width,
		Height:         frame.Height,
		ScaleFactor:    frame.ScaleFactor,
		DownscaleRatio: frame.DownscaleRatio,
		MaskedRects:    slices.Clone(frame.MaskedRects),
		Perceptual:     frame.PerceptualHash,
		MaskedCount:    frame.MaskedCount,
		CapturedAt:     b.now().UTC(),
	}, nil
}

func (b *localAstralNodeBackend) PerformAction(ctx context.Context, req *desktop.ActionRequest) error {
	if b == nil || b.adapter == nil {
		return desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "local astral backend unavailable")
	}
	if req == nil {
		return desktop.Errorf(desktop.ErrorCodeInvalidArgument, "action request must not be nil")
	}
	return b.adapter.ExecuteAction(ctx, &nodeclientdesktop.ActionParams{
		SessionID:  req.SessionID,
		ActionKind: req.ActionKind,
		NodeRefID:  req.NodeRefID,
		X:          req.X,
		Y:          req.Y,
		Text:       req.Text,
		KeyCombo:   req.KeyCombo,
		ScrollDX:   req.ScrollDeltaX,
		ScrollDY:   req.ScrollDeltaY,
	})
}

func (b *localAstralNodeBackend) InjectSecret(ctx context.Context, req *desktop.SecretInjectRequest) error {
	if b == nil || b.adapter == nil {
		return desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "local astral backend unavailable")
	}
	if req == nil {
		return desktop.Errorf(desktop.ErrorCodeInvalidArgument, "secret inject request must not be nil")
	}
	return b.adapter.InjectSealedSecret(ctx, req.EffectIntentID, req.NodeRefID, req.SealedPayload)
}

func (b *localAstralNodeBackend) SubscribePreview(_ context.Context, _ string, _ int) (<-chan desktop.PreviewFrame, error) {
	if b == nil || b.adapter == nil {
		return nil, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "local astral backend unavailable")
	}
	ch := make(chan desktop.PreviewFrame)
	close(ch)
	return ch, nil
}

func (b *localAstralNodeBackend) Abort(ctx context.Context, _, reason string) error {
	if b == nil || b.adapter == nil {
		return desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "local astral backend unavailable")
	}
	return b.adapter.Abort(ctx, reason)
}

func (b *localAstralNodeBackend) UpdateMode(ctx context.Context, sessionID string, mode desktop.SessionMode) error {
	if b == nil || b.adapter == nil {
		return desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "local astral backend unavailable")
	}
	return b.adapter.UpdateMode(ctx, sessionID, string(mode))
}

func (b *localAstralNodeBackend) Close(ctx context.Context, _ string) error {
	if b == nil || b.adapter == nil {
		return nil
	}
	return b.adapter.Close(ctx)
}

func (b *localAstralNodeBackend) RunEvents(ctx context.Context) {
	if b == nil || b.adapter == nil {
		return
	}
	_ = b.adapter.WatchEvents(ctx)
}

type appDesktopNodeInspector struct {
	devices     *appdevice.Store
	nodesSvc    *nodes.Service
	meshService func() *mesh.Service
}

func (i *appDesktopNodeInspector) InspectDesktopNode(ctx context.Context, deviceID string) (desktop.NodeDeviceStatus, error) {
	if i == nil || i.devices == nil || i.nodesSvc == nil || i.nodesSvc.Store() == nil {
		return desktop.NodeDeviceStatus{}, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "desktop node inspector unavailable")
	}
	dev, found, err := i.devices.GetDevice(ctx, deviceID)
	if err != nil {
		return desktop.NodeDeviceStatus{}, desktop.Wrapf(desktop.ErrorCodePolicyDenied, err, "lookup desktop device")
	}
	if !found {
		return desktop.NodeDeviceStatus{}, desktop.Errorf(desktop.ErrorCodePolicyDenied, "desktop device not found")
	}
	nodeRec, nodeFound, nErr := i.nodesSvc.Store().GetNode(ctx, deviceID)
	if nErr != nil {
		return desktop.NodeDeviceStatus{}, desktop.Wrapf(desktop.ErrorCodePolicyDenied, nErr, "lookup desktop node record")
	}
	status := desktop.NodeDeviceStatus{
		DeviceID:                dev.ID,
		OwnerID:                 dev.OwnerID,
		Active:                  false,
		HasDesktopUseCapability: dev.HasCapability(appdevice.CapabilityDesktopUse),
	}
	if !nodeFound {
		return status, nil
	}
	transportOnline := i.nodesSvc.TransportOnline(deviceID)
	status.Active = dev.Active() && nodeRec.Online && transportOnline && !nodeRec.PanicHalted
	status.ManifestSHA256 = cmp.Or(nodeRec.ExecutionManifestSHA256, nodeRec.CapabilitiesSHA256)
	status.ScreenUnlocked = nodeRec.Online && transportOnline && !nodeRec.PanicHalted
	caps, cErr := i.nodesSvc.Store().ListCapabilities(ctx, deviceID)
	if cErr != nil {
		return desktop.NodeDeviceStatus{}, desktop.Wrapf(desktop.ErrorCodePolicyDenied, cErr, "list desktop node capabilities")
	}
	for idx := range caps {
		c := &caps[idx]
		switch c.CapabilityID {
		case nodes.CapScreenSnapshot:
			status.ScreenRecordingPerm = c.OSPermission
		case nodes.CapCommandsDesktopAction, nodes.CapRemoteBrowserDesktop:
			if status.AccessibilityPermission == "" || c.OSPermission == nodes.OSPermGranted {
				status.AccessibilityPermission = c.OSPermission
			}
			if c.OSPermission == nodes.OSPermGranted {
				status.InputMonitoringAvailable = true
			}
		}
	}
	if i.meshService != nil {
		if mSvc := i.meshService(); mSvc != nil {
			if peers, pErr := mSvc.ListPeers(ctx, dev.OwnerID); pErr == nil {
				meshID := cmp.Or(strings.TrimSpace(nodeRec.MeshNodeID), deviceID)
				for idx := range peers {
					p := &peers[idx]
					if p.NodeID == meshID && p.Status == mesh.PeerStatusActive && strings.EqualFold(p.KEMAlg, mesh.KEMAlgX25519) {
						if rawKEM, dErr := base64.StdEncoding.DecodeString(strings.TrimSpace(p.PubKeyKEMB64)); dErr == nil && len(rawKEM) == 32 {
							status.EncryptionPublicKey = rawKEM
						}
						break
					}
				}
			}
		}
	}
	return status, nil
}

type CompositeDesktopNodeInspector struct {
	local         desktop.NodeDeviceInspector
	localDeviceID string
	remote        desktop.NodeDeviceInspector
	nodesSvc      *nodes.Service
}

func NewCompositeDesktopNodeInspector(local desktop.NodeDeviceInspector, localDeviceID string, remote desktop.NodeDeviceInspector, nodesSvc *nodes.Service) *CompositeDesktopNodeInspector {
	return &CompositeDesktopNodeInspector{
		local:         local,
		localDeviceID: strings.TrimSpace(localDeviceID),
		remote:        remote,
		nodesSvc:      nodesSvc,
	}
}

func isRegisteredRemoteDesktopNode(ctx context.Context, nodesSvc *nodes.Service, deviceID string) bool {
	if nodesSvc == nil || nodesSvc.Store() == nil || strings.TrimSpace(deviceID) == "" {
		return false
	}
	rec, found, err := nodesSvc.Store().GetNode(ctx, strings.TrimSpace(deviceID))
	return err == nil && found && rec.NodeClass == nodes.NodeClassDesktop
}

func (c *CompositeDesktopNodeInspector) InspectDesktopNode(ctx context.Context, deviceID string) (desktop.NodeDeviceStatus, error) {
	if c == nil {
		return desktop.NodeDeviceStatus{}, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "desktop node inspector unavailable")
	}
	trimmed := strings.TrimSpace(deviceID)
	if c.local != nil {
		if c.localDeviceID != "" && trimmed == c.localDeviceID {
			return c.local.InspectDesktopNode(ctx, deviceID)
		}
		if c.remote == nil || (c.localDeviceID == "" && !isRegisteredRemoteDesktopNode(ctx, c.nodesSvc, trimmed)) {
			return c.local.InspectDesktopNode(ctx, deviceID)
		}
	}
	if c.remote != nil {
		return c.remote.InspectDesktopNode(ctx, deviceID)
	}
	return desktop.NodeDeviceStatus{}, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "desktop node inspector unavailable")
}

type remoteDesktopSessionTarget struct {
	ownerID  string
	deviceID string
}

type remoteNodeDesktopBackend struct {
	nodesSvc *nodes.Service
	timeout  time.Duration
	now      func() time.Time

	mu       sync.Mutex
	sessions map[string]remoteDesktopSessionTarget
	unsubs   map[string]func()
}

func newRemoteNodeDesktopBackend(nodesSvc *nodes.Service, timeout time.Duration, now func() time.Time) *remoteNodeDesktopBackend {
	if now == nil {
		now = time.Now
	}
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	return &remoteNodeDesktopBackend{
		nodesSvc: nodesSvc,
		timeout:  timeout,
		now:      now,
		sessions: make(map[string]remoteDesktopSessionTarget),
		unsubs:   make(map[string]func()),
	}
}

func (b *remoteNodeDesktopBackend) callRPC(ctx context.Context, ownerID, deviceID, sessionID, method string, payload any) (json.RawMessage, error) {
	if b == nil || b.nodesSvc == nil {
		return nil, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "live desktop node transport is not connected")
	}
	var raw json.RawMessage
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return nil, desktop.Wrapf(desktop.ErrorCodeInvalidArgument, err, "marshal remote desktop rpc %s", method)
		}
		raw = encoded
	}
	res, err := b.nodesSvc.SendDesktopRPC(ctx, ownerID, deviceID, sessionID, method, raw, b.timeout)
	if err != nil {
		return nil, desktop.Wrapf(desktop.ErrorCodeBackendFailed, err, "remote desktop rpc %s", method)
	}
	if !res.OK {
		code := desktop.ErrorCodeBackendFailed
		if strings.TrimSpace(res.ErrorCode) != "" {
			code = desktop.ErrorCode(strings.TrimSpace(res.ErrorCode))
		}
		return nil, desktop.Errorf(code, "%s", cmp.Or(strings.TrimSpace(res.ErrorMessage), "remote desktop rpc failed"))
	}
	return res.Payload, nil
}

func (b *remoteNodeDesktopBackend) sessionTarget(sessionID string) (remoteDesktopSessionTarget, error) {
	if b == nil {
		return remoteDesktopSessionTarget{}, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "remote desktop backend unavailable")
	}
	b.mu.Lock()
	target, ok := b.sessions[sessionID]
	b.mu.Unlock()
	if !ok {
		return remoteDesktopSessionTarget{}, desktop.Errorf(desktop.ErrorCodeSessionNotFound, "remote desktop session not registered")
	}
	return target, nil
}

func (b *remoteNodeDesktopBackend) Start(ctx context.Context, req *desktop.StartBackendRequest) (desktop.BackendSession, error) {
	if req == nil || strings.TrimSpace(req.DeviceID) == "" {
		return desktop.BackendSession{}, desktop.Errorf(desktop.ErrorCodeInvalidArgument, "device_id is required for remote desktop session")
	}
	raw, err := b.callRPC(ctx, req.OwnerID, req.DeviceID, req.SessionID, "desktop.start", req)
	if err != nil {
		return desktop.BackendSession{}, err
	}
	b.mu.Lock()
	b.sessions[req.SessionID] = remoteDesktopSessionTarget{
		ownerID:  req.OwnerID,
		deviceID: req.DeviceID,
	}
	b.mu.Unlock()
	var sess desktop.BackendSession
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &sess)
	}
	if sess.SessionID == "" {
		sess.SessionID = req.SessionID
	}
	sess.Target = desktop.TargetNode
	sess.DeviceID = req.DeviceID
	if sess.DisplayWidth <= 0 || sess.DisplayHeight <= 0 {
		sess.DisplayWidth = 1280
		sess.DisplayHeight = 800
	}
	if sess.StartedAt.IsZero() {
		sess.StartedAt = b.now().UTC()
	}
	return sess, nil
}

func (b *remoteNodeDesktopBackend) Inspect(ctx context.Context, sessionID string) (*desktop.AccessibilitySnapshot, error) {
	target, err := b.sessionTarget(sessionID)
	if err != nil {
		return nil, err
	}
	raw, err := b.callRPC(ctx, target.ownerID, target.deviceID, sessionID, "desktop.inspect", nil)
	if err != nil {
		return nil, err
	}
	var snap desktop.AccessibilitySnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return nil, desktop.Wrapf(desktop.ErrorCodeBackendFailed, err, "decode remote accessibility snapshot")
	}
	return &snap, nil
}

func (b *remoteNodeDesktopBackend) CaptureMasked(ctx context.Context, sessionID string) (*desktop.MaskedCapture, error) {
	target, err := b.sessionTarget(sessionID)
	if err != nil {
		return nil, err
	}
	raw, err := b.callRPC(ctx, target.ownerID, target.deviceID, sessionID, "desktop.capture_masked", nil)
	if err != nil {
		return nil, err
	}
	var capFrame desktop.MaskedCapture
	if err := json.Unmarshal(raw, &capFrame); err != nil {
		return nil, desktop.Wrapf(desktop.ErrorCodeBackendFailed, err, "decode remote masked capture")
	}
	return &capFrame, nil
}

func (b *remoteNodeDesktopBackend) PerformAction(ctx context.Context, req *desktop.ActionRequest) error {
	if req == nil {
		return desktop.Errorf(desktop.ErrorCodeInvalidArgument, "action request required")
	}
	target, err := b.sessionTarget(req.SessionID)
	if err != nil {
		return err
	}
	_, err = b.callRPC(ctx, target.ownerID, target.deviceID, req.SessionID, "desktop.action", req)
	return err
}

func (b *remoteNodeDesktopBackend) InjectSecret(ctx context.Context, req *desktop.SecretInjectRequest) error {
	if req == nil {
		return desktop.Errorf(desktop.ErrorCodeInvalidArgument, "secret inject request required")
	}
	target, err := b.sessionTarget(req.SessionID)
	if err != nil {
		return err
	}
	_, err = b.callRPC(ctx, target.ownerID, target.deviceID, req.SessionID, "desktop.inject_secret", req)
	return err
}

func (b *remoteNodeDesktopBackend) UpdateMode(ctx context.Context, sessionID string, mode desktop.SessionMode) error {
	target, err := b.sessionTarget(sessionID)
	if err != nil {
		return err
	}
	_, err = b.callRPC(ctx, target.ownerID, target.deviceID, sessionID, "desktop.mode", map[string]string{"mode": string(mode)})
	return err
}

func (b *remoteNodeDesktopBackend) SubscribePreview(ctx context.Context, sessionID string, _ int) (<-chan desktop.PreviewFrame, error) {
	target, err := b.sessionTarget(sessionID)
	if err != nil {
		return nil, err
	}
	if b.nodesSvc == nil {
		return nil, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "node preview transport unavailable")
	}
	nodeCh, unsub := b.nodesSvc.SubscribeDesktopPreview(target.deviceID, sessionID)
	b.mu.Lock()
	if prev := b.unsubs[sessionID]; prev != nil {
		prev()
	}
	b.unsubs[sessionID] = unsub
	b.mu.Unlock()
	return desktop.BridgePreviewFrames(ctx, nodeCh, unsub, func(frame nodes.DesktopPreviewFrame) desktop.PreviewFrame {
		return desktop.PreviewFrame{
			SessionID:  frame.SessionID,
			Seq:        frame.Seq,
			MediaType:  "image/jpeg",
			Bytes:      frame.JPEGBytes,
			Width:      frame.Width,
			Height:     frame.Height,
			CapturedAt: b.now().UTC(),
		}
	}), nil
}

func (b *remoteNodeDesktopBackend) Abort(ctx context.Context, sessionID, _ string) error {
	b.mu.Lock()
	target, ok := b.sessions[sessionID]
	delete(b.sessions, sessionID)
	if unsub := b.unsubs[sessionID]; unsub != nil {
		delete(b.unsubs, sessionID)
		unsub()
	}
	b.mu.Unlock()
	if !ok || b.nodesSvc == nil {
		return nil
	}
	return b.nodesSvc.SendSignedAbort(ctx, target.deviceID)
}

func (b *remoteNodeDesktopBackend) Close(ctx context.Context, sessionID string) error {
	b.mu.Lock()
	target, ok := b.sessions[sessionID]
	delete(b.sessions, sessionID)
	if unsub := b.unsubs[sessionID]; unsub != nil {
		delete(b.unsubs, sessionID)
		unsub()
	}
	b.mu.Unlock()
	if !ok {
		return nil
	}
	_, _ = b.callRPC(ctx, target.ownerID, target.deviceID, sessionID, "desktop.close", nil)
	return nil
}

type CompositeDesktopNodeBackend struct {
	local         *localAstralNodeBackend
	localDeviceID string
	remote        *remoteNodeDesktopBackend

	mu         sync.Mutex
	isLocalSes map[string]bool
}

func NewCompositeDesktopNodeBackend(local *localAstralNodeBackend, localDeviceID string, remote *remoteNodeDesktopBackend) *CompositeDesktopNodeBackend {
	return &CompositeDesktopNodeBackend{
		local:         local,
		localDeviceID: strings.TrimSpace(localDeviceID),
		remote:        remote,
		isLocalSes:    make(map[string]bool),
	}
}

func (c *CompositeDesktopNodeBackend) routeLocal(ctx context.Context, deviceID string) bool {
	if c == nil || c.local == nil {
		return false
	}
	trimmed := strings.TrimSpace(deviceID)
	if c.localDeviceID != "" {
		return trimmed == c.localDeviceID
	}
	if c.remote == nil {
		return true
	}
	return !isRegisteredRemoteDesktopNode(ctx, c.remote.nodesSvc, trimmed)
}

func (c *CompositeDesktopNodeBackend) backendForSession(sessionID string) desktop.DesktopBackend {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	useLocal := c.isLocalSes[sessionID]
	c.mu.Unlock()
	if useLocal && c.local != nil {
		return c.local
	}
	if c.remote != nil {
		return c.remote
	}
	if c.local != nil {
		return c.local
	}
	return nil
}

func (c *CompositeDesktopNodeBackend) Start(ctx context.Context, req *desktop.StartBackendRequest) (desktop.BackendSession, error) {
	if c == nil {
		return desktop.BackendSession{}, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "live desktop node backend unavailable")
	}
	if req == nil {
		return desktop.BackendSession{}, desktop.Errorf(desktop.ErrorCodeInvalidArgument, "start request required")
	}
	if c.routeLocal(ctx, req.DeviceID) {
		sess, err := c.local.Start(ctx, req)
		if err != nil {
			return desktop.BackendSession{}, err
		}
		c.mu.Lock()
		c.isLocalSes[req.SessionID] = true
		c.mu.Unlock()
		return sess, nil
	}
	if c.remote == nil {
		return desktop.BackendSession{}, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "live desktop node transport is not connected")
	}
	sess, err := c.remote.Start(ctx, req)
	if err != nil {
		return desktop.BackendSession{}, err
	}
	c.mu.Lock()
	c.isLocalSes[req.SessionID] = false
	c.mu.Unlock()
	return sess, nil
}

func (c *CompositeDesktopNodeBackend) Inspect(ctx context.Context, sessionID string) (*desktop.AccessibilitySnapshot, error) {
	b := c.backendForSession(sessionID)
	if b == nil {
		return nil, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "live desktop node backend unavailable")
	}
	return b.Inspect(ctx, sessionID)
}

func (c *CompositeDesktopNodeBackend) CaptureMasked(ctx context.Context, sessionID string) (*desktop.MaskedCapture, error) {
	b := c.backendForSession(sessionID)
	if b == nil {
		return nil, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "live desktop node backend unavailable")
	}
	return b.CaptureMasked(ctx, sessionID)
}

func (c *CompositeDesktopNodeBackend) PerformAction(ctx context.Context, req *desktop.ActionRequest) error {
	if req == nil {
		return desktop.Errorf(desktop.ErrorCodeInvalidArgument, "action request required")
	}
	b := c.backendForSession(req.SessionID)
	if b == nil {
		return desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "live desktop node backend unavailable")
	}
	return b.PerformAction(ctx, req)
}

func (c *CompositeDesktopNodeBackend) InjectSecret(ctx context.Context, req *desktop.SecretInjectRequest) error {
	if req == nil {
		return desktop.Errorf(desktop.ErrorCodeInvalidArgument, "secret inject request required")
	}
	b := c.backendForSession(req.SessionID)
	if b == nil {
		return desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "live desktop node backend unavailable")
	}
	return b.InjectSecret(ctx, req)
}

func (c *CompositeDesktopNodeBackend) SubscribePreview(ctx context.Context, sessionID string, fps int) (<-chan desktop.PreviewFrame, error) {
	b := c.backendForSession(sessionID)
	if b == nil {
		return nil, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "live desktop node backend unavailable")
	}
	return b.SubscribePreview(ctx, sessionID, fps)
}

func (c *CompositeDesktopNodeBackend) UpdateMode(ctx context.Context, sessionID string, mode desktop.SessionMode) error {
	b := c.backendForSession(sessionID)
	if b == nil {
		return desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "live desktop node backend unavailable")
	}
	if aware, ok := b.(desktop.ModeAwareBackend); ok {
		return aware.UpdateMode(ctx, sessionID, mode)
	}
	return nil
}

func (c *CompositeDesktopNodeBackend) Abort(ctx context.Context, sessionID, reason string) error {
	if c == nil {
		return desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "live desktop node backend unavailable")
	}
	b := c.backendForSession(sessionID)
	c.mu.Lock()
	delete(c.isLocalSes, sessionID)
	c.mu.Unlock()
	if b == nil {
		return desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "live desktop node backend unavailable")
	}
	return b.Abort(ctx, sessionID, reason)
}

func (c *CompositeDesktopNodeBackend) Close(ctx context.Context, sessionID string) error {
	if c == nil {
		return desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "live desktop node backend unavailable")
	}
	b := c.backendForSession(sessionID)
	c.mu.Lock()
	delete(c.isLocalSes, sessionID)
	c.mu.Unlock()
	if b == nil {
		return desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "live desktop node backend unavailable")
	}
	return b.Close(ctx, sessionID)
}

type appDesktopNodeDirectory struct {
	devices        *appdevice.Store
	nodesSvc       *nodes.Service
	localInspector desktop.NodeDeviceInspector
}

func (d *appDesktopNodeDirectory) ListPairedDesktopNodes(ctx context.Context, ownerID string) ([]desktop.DesktopNodeInfo, error) {
	if d == nil || d.devices == nil || d.nodesSvc == nil || d.nodesSvc.Store() == nil {
		return nil, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "desktop node directory unavailable")
	}
	recs, err := d.nodesSvc.Store().ListNodes(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(recs))
	out := make([]desktop.DesktopNodeInfo, 0, len(recs))
	for i := range recs {
		n := &recs[i]
		if n.NodeClass != nodes.NodeClassDesktop {
			continue
		}
		dev, found, dErr := d.devices.GetDevice(ctx, n.DeviceID)
		if dErr != nil || !found || dev == nil || !dev.Active() || !dev.HasCapability(appdevice.CapabilityDesktopUse) {
			continue
		}
		displayName := cmp.Or(strings.TrimSpace(dev.Name), n.DeviceID)
		hasGrounder := false
		if caps, cErr := d.nodesSvc.Store().ListCapabilities(ctx, n.DeviceID); cErr == nil {
			for idx := range caps {
				if caps[idx].CapabilityID == nodes.CapLocalVisionGrounder && caps[idx].OwnerEnabled && caps[idx].OSSupported {
					hasGrounder = true
					break
				}
			}
		}
		online := n.Online && d.nodesSvc.TransportOnline(n.DeviceID) && !n.PanicHalted
		seen[n.DeviceID] = struct{}{}
		out = append(out, desktop.DesktopNodeInfo{
			DeviceID:         n.DeviceID,
			DisplayName:      displayName,
			OS:               n.OSPlatform,
			Online:           online,
			ScreenUnlocked:   online,
			HasLocalGrounder: hasGrounder,
			ManifestSHA256:   cmp.Or(n.ExecutionManifestSHA256, n.CapabilitiesSHA256),
		})
	}
	if d.localInspector != nil {
		devs, lErr := d.devices.ListDevices(ctx, ownerID)
		if lErr == nil {
			for i := range devs {
				dev := &devs[i]
				if _, already := seen[dev.ID]; already {
					continue
				}
				if !dev.Active() || !dev.HasCapability(appdevice.CapabilityDesktopUse) {
					continue
				}
				status, iErr := d.localInspector.InspectDesktopNode(ctx, dev.ID)
				if iErr != nil {
					continue
				}
				seen[dev.ID] = struct{}{}
				out = append(out, desktop.DesktopNodeInfo{
					DeviceID:       dev.ID,
					DisplayName:    cmp.Or(strings.TrimSpace(dev.Name), dev.ID),
					OS:             goruntime.GOOS,
					Online:         status.Active,
					ScreenUnlocked: status.ScreenUnlocked,
					ManifestSHA256: status.ManifestSHA256,
				})
			}
		}
	}
	return out, nil
}

type appRemoteAbortBroadcaster struct {
	nodesSvc *nodes.Service
}

func (b *appRemoteAbortBroadcaster) BroadcastNodeAbort(ctx context.Context, deviceID string) error {
	if b == nil || b.nodesSvc == nil {
		return desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "remote node abort broadcaster unavailable")
	}
	return b.nodesSvc.SendSignedAbort(ctx, deviceID)
}

type appNodeGrounderTransport struct {
	nodesSvc *nodes.Service
}

func (t *appNodeGrounderTransport) GroundOnNode(ctx context.Context, ownerID, nodeID, targetDescription string, jpegBytes []byte, timeout time.Duration) (desktop.GroundResult, error) {
	if t == nil || t.nodesSvc == nil {
		return desktop.GroundResult{}, desktop.Errorf(desktop.ErrorCodeLocalGrounderUnavailable, "node grounder transport unavailable")
	}
	res, err := t.nodesSvc.SendGrounderRPC(ctx, ownerID, nodeID, targetDescription, jpegBytes, timeout)
	if err != nil {
		return desktop.GroundResult{}, desktop.Wrapf(desktop.ErrorCodeLocalGrounderUnavailable, err, "remote node vision grounder failed")
	}
	if !res.OK {
		return desktop.GroundResult{}, desktop.Errorf(desktop.ErrorCodeLocalGrounderUnavailable, "%s", cmp.Or(strings.TrimSpace(res.ErrorMessage), "remote node vision grounder returned error"))
	}
	return desktop.GroundResult{
		XNorm:        res.XNorm,
		YNorm:        res.YNorm,
		Confidence:   res.Confidence,
		ElementLabel: res.ElementLabel,
		Provider:     "remote_node_grounder",
	}, nil
}

type appDesktopServiceAdapter struct {
	svc     *desktop.Service
	liveCfg *atomic.Pointer[appconfig.Config]
	cfg     *appconfig.Config
	vault   *secret.Vault
	meshMod *mesh.Module
}

func newAppDesktopServiceAdapter(svc *desktop.Service, liveCfg *atomic.Pointer[appconfig.Config], cfg *appconfig.Config, vault *secret.Vault, meshMod *mesh.Module) appchannel.DesktopService {
	if svc == nil && liveCfg == nil && cfg == nil {
		return nil
	}
	return &appDesktopServiceAdapter{svc: svc, liveCfg: liveCfg, cfg: cfg, vault: vault, meshMod: meshMod}
}

func (a *appDesktopServiceAdapter) activeConfig() *appconfig.Config {
	if a == nil {
		return nil
	}
	if a.liveCfg != nil {
		if loaded := a.liveCfg.Load(); loaded != nil {
			return loaded
		}
	}
	return a.cfg
}

func (a *appDesktopServiceAdapter) AbortSession(ctx context.Context, dev *appdevice.Device, sessionID, source, reason string) (json.RawMessage, error) {
	if a.svc == nil {
		return nil, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "desktop service is unavailable")
	}
	if dev == nil {
		return nil, desktop.Errorf(desktop.ErrorCodePolicyDenied, "authenticated owner device required")
	}
	if a == nil || a.svc == nil {
		return nil, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "desktop service is unavailable")
	}
	rec, err := a.svc.AbortSessionForOwner(ctx, dev.OwnerID, sessionID, source, reason)
	if err != nil {
		return nil, err
	}
	return json.Marshal(rec)
}

func (a *appDesktopServiceAdapter) PauseSession(ctx context.Context, dev *appdevice.Device, sessionID string) (json.RawMessage, error) {
	if a.svc == nil {
		return nil, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "desktop service is unavailable")
	}
	if dev == nil {
		return nil, desktop.Errorf(desktop.ErrorCodePolicyDenied, "authenticated owner device required")
	}
	if a == nil || a.svc == nil {
		return nil, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "desktop service is unavailable")
	}
	rec, err := a.svc.PauseSessionForOwner(ctx, dev.OwnerID, sessionID)
	if err != nil {
		return nil, err
	}
	return json.Marshal(rec)
}

func (a *appDesktopServiceAdapter) ResumeSession(ctx context.Context, dev *appdevice.Device, sessionID string) (json.RawMessage, error) {
	if a.svc == nil {
		return nil, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "desktop service is unavailable")
	}
	if dev == nil {
		return nil, desktop.Errorf(desktop.ErrorCodePolicyDenied, "authenticated owner device required")
	}
	if a == nil || a.svc == nil {
		return nil, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "desktop service is unavailable")
	}
	rec, err := a.svc.ResumeSessionForOwner(ctx, dev.OwnerID, sessionID)
	if err != nil {
		return nil, err
	}
	return json.Marshal(rec)
}

func (a *appDesktopServiceAdapter) TransitionSessionMode(ctx context.Context, dev *appdevice.Device, sessionID, mode string) (status int, raw json.RawMessage, err error) {
	if a.svc == nil {
		return 0, nil, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "desktop service is unavailable")
	}
	if dev == nil {
		return 0, nil, desktop.Errorf(desktop.ErrorCodePolicyDenied, "authenticated owner device required")
	}
	if a == nil || a.svc == nil {
		return 0, nil, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "desktop service is unavailable")
	}
	res, err := a.svc.TransitionSessionMode(ctx, &desktop.TransitionModeInput{
		OwnerID:       dev.OwnerID,
		SessionID:     sessionID,
		RequestedMode: desktop.SessionMode(strings.TrimSpace(mode)),
	})
	if err != nil {
		return 0, nil, err
	}
	if res.ApprovalRequired {
		encoded, mErr := json.Marshal(struct {
			SessionID       string              `json:"session_id"`
			ApprovalTokenID string              `json:"approval_token_id"`
			RequestedMode   desktop.SessionMode `json:"requested_mode"`
		}{
			SessionID:       res.SessionID,
			ApprovalTokenID: res.ApprovalTokenID,
			RequestedMode:   res.RequestedMode,
		})
		return http.StatusAccepted, encoded, mErr
	}
	encoded, mErr := json.Marshal(struct {
		SessionID string               `json:"session_id"`
		Mode      desktop.SessionMode  `json:"mode"`
		State     desktop.SessionState `json:"state"`
	}{
		SessionID: res.SessionID,
		Mode:      res.Mode,
		State:     res.State,
	})
	return http.StatusOK, encoded, mErr
}

func (a *appDesktopServiceAdapter) CompileSessionSkill(ctx context.Context, dev *appdevice.Device, sessionID string, req *appchannel.DesktopCompileSkillRequest) (status int, raw json.RawMessage, err error) {
	if dev == nil || req == nil {
		return 0, nil, desktop.Errorf(desktop.ErrorCodeInvalidArgument, "device and compile request are required")
	}
	if a == nil || a.svc == nil {
		return 0, nil, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "desktop service is unavailable")
	}
	res, err := a.svc.CompileSkill(ctx, &desktop.CompileSkillInput{
		OwnerID:     dev.OwnerID,
		SessionID:   sessionID,
		SkillName:   req.SkillName,
		Description: req.Description,
		ForceNew:    req.ForceNew,
	})
	if err != nil {
		return 0, nil, err
	}
	encoded, mErr := json.Marshal(res)
	if mErr != nil {
		return 0, nil, mErr
	}
	if res.AlreadyCompiled {
		return http.StatusOK, encoded, nil
	}
	return http.StatusCreated, encoded, nil
}

type appDesktopSkillDraftStager struct {
	engine       *skills.Engine
	root         string
	secretSource secret.Source
}

func (s *appDesktopSkillDraftStager) StageDesktopSkillDraft(ctx context.Context, input *desktop.SkillDraftInput) (desktop.SkillDraftResult, error) {
	if s == nil || s.engine == nil || strings.TrimSpace(s.root) == "" {
		return desktop.SkillDraftResult{}, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "skills engine is unavailable for skill compilation")
	}
	if input == nil {
		return desktop.SkillDraftResult{}, desktop.Errorf(desktop.ErrorCodeInvalidArgument, "skill draft input is required")
	}
	var screen secret.Screen
	if s.secretSource != nil {
		snap, err := s.secretSource.Snapshot(ctx)
		if err != nil {
			return desktop.SkillDraftResult{}, desktop.Wrapf(desktop.ErrorCodeBackendFailed, err, "load secret screen")
		}
		screen = snap
	}
	refs := make([]skills.DraftFile, 0, len(input.References))
	for _, r := range input.References {
		refs = append(refs, skills.DraftFile{
			Path:    r.Path,
			Content: r.Content,
		})
	}
	summary, err := s.engine.StageDraftPackage(ctx, &skills.DraftSpec{
		Name:                  input.Name,
		Description:           input.Description,
		Instructions:          input.Instructions,
		RequestedCapabilities: slices.Clone(input.RequestedCapabilities),
		References:            refs,
		AuthoredTaintSource:   input.AuthoredTaintSource,
	}, s.root, screen)
	if err != nil {
		return desktop.SkillDraftResult{}, err
	}
	return desktop.SkillDraftResult{
		SkillID: cmp.Or(strings.TrimSpace(summary.ID), strings.TrimSpace(input.Name)),
		Digest:  summary.Digest,
		State:   "quarantined",
	}, nil
}

func (a *appDesktopServiceAdapter) ResolveAstralProfile(_ context.Context, dev *appdevice.Device) (json.RawMessage, error) {
	if dev == nil {
		return nil, desktop.Errorf(desktop.ErrorCodePolicyDenied, "authenticated owner device required")
	}
	var candidates []desktop.AstralProviderCandidate
	preferredAdapter := ""
	speechConfigured := false
	groundingPreset := desktop.GroundingPresetCloudLive
	if cfg := a.activeConfig(); cfg != nil {
		preferredAdapter = cfg.Talk.Realtime.Adapter
		groundingPreset = cfg.Desktop.Grounding.Preset
		if strings.EqualFold(strings.TrimSpace(groundingPreset), desktop.GroundingPresetLocalOnly) {
			allowLAN := cfg.Desktop.Grounding.AllowLANLocalHTTP
			sttID := strings.TrimSpace(cfg.Speech.STTProvider)
			ttsID := strings.TrimSpace(cfg.Speech.TTSProvider)
			speechConfigured = (sttID != "" && isStrictLocalSpeechProvider(&cfg.Speech, sttID, allowLAN, nil)) ||
				(ttsID != "" && isStrictLocalSpeechProvider(&cfg.Speech, ttsID, allowLAN, nil))
		} else {
			speechConfigured = strings.TrimSpace(cfg.Speech.STTProvider) != "" || strings.TrimSpace(cfg.Speech.TTSProvider) != ""
		}
		defNames := slices.Sorted(maps.Keys(cfg.Models.Definitions))
		for _, name := range defNames {
			def := cfg.Models.Definitions[name]
			resolved, err := cfg.Models.ResolveDefinition(&def)
			if err != nil {
				continue
			}
			candidates = append(candidates, desktop.AstralProviderCandidate{
				Protocol:     resolved.Protocol,
				ProviderName: resolved.ProviderName,
				BaseURL:      resolved.BaseURL,
				ModelName:    def.Model,
				HasAPIKey:    !resolved.APIKeyRef.IsZero(),
				Vision:       def.Capabilities.Vision,
				Audio:        def.Capabilities.Audio,
				EgressZone:   def.Capabilities.EffectiveEgressZone(),
			})
		}
	}
	prof := desktop.ResolveAstralProfileForPreset(candidates, preferredAdapter, speechConfigured, groundingPreset)
	return json.Marshal(prof)
}

func (a *appDesktopServiceAdapter) pairedPeerIPs(ctx context.Context, ownerID string) []netip.Addr {
	if a == nil || a.meshMod == nil || a.meshMod.Service() == nil || a.meshMod.Service().Store() == nil || strings.TrimSpace(ownerID) == "" {
		return nil
	}
	peers, err := a.meshMod.Service().Store().ListActivePeers(ctx, ownerID)
	if err != nil || len(peers) == 0 {
		return nil
	}
	seen := make(map[netip.Addr]struct{}, len(peers))
	out := make([]netip.Addr, 0, len(peers))
	for i := range peers {
		raw := strings.TrimSpace(peers[i].Endpoint)
		if raw == "" {
			continue
		}
		host := raw
		if strings.Contains(raw, "://") {
			if u, pErr := url.Parse(raw); pErr == nil {
				host = u.Hostname()
			}
		} else if h, _, sErr := net.SplitHostPort(raw); sErr == nil {
			host = h
		}
		host = strings.Trim(strings.TrimSpace(host), "[]")
		if host == "" || strings.Contains(host, "%") {
			continue
		}
		addr, pErr := netip.ParseAddr(host)
		if pErr != nil {
			continue
		}
		addr = addr.Unmap()
		if _, dup := seen[addr]; dup {
			continue
		}
		seen[addr] = struct{}{}
		out = append(out, addr)
	}
	return out
}

func (a *appDesktopServiceAdapter) ProbeLocalGrounder(ctx context.Context, dev *appdevice.Device, req *appchannel.DesktopGrounderProbeRequest) (json.RawMessage, error) {
	if dev == nil || req == nil {
		return nil, desktop.Errorf(desktop.ErrorCodeInvalidArgument, "device and probe request are required")
	}
	var keyRef secret.Ref
	if rawRef := strings.TrimSpace(req.APIKeyRef); rawRef != "" {
		parsed, err := secret.ParseRef(rawRef)
		if err != nil {
			return nil, desktop.Wrapf(desktop.ErrorCodeInvalidArgument, err, "invalid api_key_ref")
		}
		if _, isVault := parsed.VaultName(); !isVault {
			return nil, desktop.Errorf(desktop.ErrorCodeInvalidArgument, "grounder probe api_key_ref must use a vault:// reference")
		}
		keyRef = parsed
	}
	var timeout time.Duration
	if a != nil && a.cfg != nil && a.cfg.Desktop.Grounding.Timeout > 0 {
		timeout = time.Duration(a.cfg.Desktop.Grounding.Timeout)
	}
	res, err := desktop.ProbeLocalGrounder(ctx, &desktop.ProbeGrounderRequest{
		EndpointURL:       req.EndpointURL,
		AllowLANLocalHTTP: req.AllowLANLocalHTTP,
		APIKeyRef:         keyRef,
		PairedPeerIPs:     a.pairedPeerIPs(ctx, dev.OwnerID),
		SecretResolver:    &appGroundingSecretResolver{vault: a.vault},
		Timeout:           timeout,
	})
	if err != nil {
		return nil, err
	}
	return json.Marshal(res)
}

func (a *appDesktopServiceAdapter) ListDesktopNodes(ctx context.Context, dev *appdevice.Device) (json.RawMessage, error) {
	if dev == nil {
		return nil, desktop.Errorf(desktop.ErrorCodePolicyDenied, "authenticated owner device required")
	}
	if a == nil || a.svc == nil {
		return nil, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "desktop service is unavailable")
	}
	list, err := a.svc.ListDesktopNodes(ctx, dev.OwnerID)
	if err != nil {
		return nil, err
	}
	if list == nil {
		list = []desktop.DesktopNodeInfo{}
	}
	return json.Marshal(struct {
		Nodes []desktop.DesktopNodeInfo `json:"nodes"`
	}{Nodes: list})
}

func (a *appDesktopServiceAdapter) ListDesktopSessions(ctx context.Context, dev *appdevice.Device, limit int) (json.RawMessage, error) {
	if dev == nil {
		return nil, desktop.Errorf(desktop.ErrorCodePolicyDenied, "authenticated owner device required")
	}
	if a == nil || a.svc == nil {
		return nil, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "desktop service is unavailable")
	}
	list, err := a.svc.ListDesktopSessions(ctx, dev.OwnerID, limit)
	if err != nil {
		return nil, err
	}
	if list == nil {
		list = []desktop.SessionRecord{}
	}
	return json.Marshal(struct {
		Sessions []desktop.SessionRecord `json:"sessions"`
	}{Sessions: list})
}

func (a *appDesktopServiceAdapter) PanicAllSessions(ctx context.Context, dev *appdevice.Device, reason string) (json.RawMessage, error) {
	if dev == nil {
		return nil, desktop.Errorf(desktop.ErrorCodePolicyDenied, "authenticated owner device required")
	}
	if a == nil || a.svc == nil {
		return nil, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "desktop service is unavailable")
	}
	res, err := a.svc.AbortAllActiveSessions(ctx, dev.OwnerID, reason)
	if err != nil {
		return nil, err
	}
	return json.Marshal(res)
}

type appGroundingSecretResolver struct {
	vault *secret.Vault
}

func (r *appGroundingSecretResolver) ResolveRef(_ context.Context, ref secret.Ref) (string, error) {
	if name, ok := ref.VaultName(); ok {
		if r == nil || r.vault == nil {
			return "", desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "secret vault is unavailable")
		}
		val := strings.TrimSpace(r.vault.Raw(name))
		if val == "" {
			return "", desktop.Errorf(desktop.ErrorCodePolicyDenied, "vault secret %q not found", name)
		}
		return val, nil
	}
	return ref.Reference().Resolve()
}

func extractPeerIPsFromEndpoints(endpoints []string) []netip.Addr {
	if len(endpoints) == 0 {
		return nil
	}
	seen := make(map[netip.Addr]struct{}, len(endpoints))
	out := make([]netip.Addr, 0, len(endpoints))
	for _, raw := range endpoints {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		host := trimmed
		if strings.Contains(trimmed, "://") {
			if u, err := url.Parse(trimmed); err == nil {
				host = u.Hostname()
			}
		} else if h, _, err := net.SplitHostPort(trimmed); err == nil {
			host = h
		}
		host = strings.Trim(strings.TrimSpace(host), "[]")
		if host == "" || strings.Contains(host, "%") {
			continue
		}
		addr, err := netip.ParseAddr(host)
		if err != nil {
			continue
		}
		addr = addr.Unmap()
		if _, dup := seen[addr]; dup {
			continue
		}
		seen[addr] = struct{}{}
		out = append(out, addr)
	}
	return out
}

func isStrictLocalSpeechProvider(cfg *speech.Config, providerID string, allowLAN bool, pairedPeerIPs []netip.Addr) bool {
	if cfg == nil {
		return false
	}
	p, ok := cfg.Providers[strings.TrimSpace(providerID)]
	if !ok || !p.AllowPrivateEndpoint {
		return false
	}
	return desktop.ValidateLocalGrounderURL(p.BaseURL, allowLAN, pairedPeerIPs) == nil
}

func modelRouteIsLocal(models *model.Config, routes model.Routes, ref string) bool {
	if models == nil {
		return false
	}
	name := strings.TrimSpace(ref)
	if name == "" {
		return false
	}
	if r, ok := routes[name]; ok && len(r.Candidates) > 0 {
		for _, candidate := range r.Candidates {
			def, exists := models.Definitions[strings.TrimSpace(candidate)]
			if !exists || strings.TrimSpace(def.Model) == "" || def.Capabilities.EffectiveEgressZone() != model.EgressZoneLocal {
				return false
			}
		}
		return true
	}
	def, ok := models.Definitions[name]
	return ok && strings.TrimSpace(def.Model) != "" && def.Capabilities.EffectiveEgressZone() == model.EgressZoneLocal
}

func validateLocalWSURL(rawURL string, allowLAN bool, pairedPeerIPs []netip.Addr) error {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return desktop.Errorf(desktop.ErrorCodeLocalEgressRequired, "100%% local mode requires a non-empty local generic_omni_ws endpoint")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return desktop.Wrapf(desktop.ErrorCodeLocalEgressRequired, err, "invalid generic_omni_ws endpoint URL")
	}
	switch strings.ToLower(strings.TrimSpace(parsed.Scheme)) {
	case "ws":
		parsed.Scheme = "http"
	case "wss":
		parsed.Scheme = "https"
	default:
		return desktop.Errorf(desktop.ErrorCodeLocalEgressRequired, "generic_omni_ws endpoint must use ws or wss scheme")
	}
	return desktop.ValidateLocalGrounderURL(parsed.String(), allowLAN, pairedPeerIPs)
}

type appLocalOnlyEgressChecker struct {
	liveCfg   *atomic.Pointer[appconfig.Config]
	cfg       *appconfig.Config
	peerIPsFn func(context.Context) []netip.Addr
	nodesSvc  *nodes.Service
}

func (c *appLocalOnlyEgressChecker) VerifyLocalOnlyEgress(ctx context.Context) error {
	var cur *appconfig.Config
	if c != nil && c.liveCfg != nil {
		cur = c.liveCfg.Load()
	}
	if cur == nil && c != nil {
		cur = c.cfg
	}
	if cur == nil {
		return desktop.Errorf(desktop.ErrorCodeLocalEgressRequired, "active configuration unavailable for 100%% local egress verification")
	}
	var peerIPs []netip.Addr
	if c != nil && c.peerIPsFn != nil {
		peerIPs = c.peerIPsFn(ctx)
	}
	allowLAN := cur.Desktop.Grounding.AllowLANLocalHTTP

	agentModelKey := strings.TrimSpace(cur.Models.Routing["agent"])
	if agentModelKey == "" {
		return desktop.Errorf(desktop.ErrorCodeLocalEgressRequired, "100%% local mode requires a local turn LLM configured for models.routing.agent")
	}
	if !modelRouteIsLocal(&cur.Models, cur.ModelRoutes, agentModelKey) {
		return desktop.Errorf(desktop.ErrorCodeLocalEgressRequired, "100%% local mode requires models.routing.agent (%q) and all its route candidates to use egress_zone=local", agentModelKey)
	}
	for _, role := range slices.Sorted(maps.Keys(cur.Models.Routing)) {
		ref := strings.TrimSpace(cur.Models.Routing[role])
		if ref == "" {
			continue
		}
		if !modelRouteIsLocal(&cur.Models, cur.ModelRoutes, ref) {
			return desktop.Errorf(desktop.ErrorCodeLocalEgressRequired, "100%% local mode requires models.routing.%s (%q) to use egress_zone=local", role, ref)
		}
	}
	if cur.Models.Adaptive != nil {
		if edge := strings.TrimSpace(cur.Models.Adaptive.EdgeRoute); edge != "" && !modelRouteIsLocal(&cur.Models, cur.ModelRoutes, edge) {
			return desktop.Errorf(desktop.ErrorCodeLocalEgressRequired, "100%% local mode requires models.adaptive.edge_route (%q) to use egress_zone=local", edge)
		}
		if cur.Models.Adaptive.Enabled {
			if fast := strings.TrimSpace(cur.Models.Adaptive.FastRoute); fast != "" && !modelRouteIsLocal(&cur.Models, cur.ModelRoutes, fast) {
				return desktop.Errorf(desktop.ErrorCodeLocalEgressRequired, "100%% local mode requires models.adaptive.fast_route (%q) to use egress_zone=local", fast)
			}
			if deep := strings.TrimSpace(cur.Models.Adaptive.DeepRoute); deep != "" && !modelRouteIsLocal(&cur.Models, cur.ModelRoutes, deep) {
				return desktop.Errorf(desktop.ErrorCodeLocalEgressRequired, "100%% local mode requires models.adaptive.deep_route (%q) to use egress_zone=local", deep)
			}
		}
	}
	if cur.Agents != nil {
		for i := range cur.Agents.Definitions {
			persona := &cur.Agents.Definitions[i]
			if ref := strings.TrimSpace(persona.ModelRoute); ref != "" && !modelRouteIsLocal(&cur.Models, cur.ModelRoutes, ref) {
				return desktop.Errorf(desktop.ErrorCodeLocalEgressRequired, "100%% local mode requires persona %q model_route (%q) to use egress_zone=local", persona.ID, ref)
			}
			if persona.AdaptiveRouting != nil {
				enabled := cur.Models.Adaptive != nil && cur.Models.Adaptive.Enabled
				if persona.AdaptiveRouting.Enabled != nil {
					enabled = *persona.AdaptiveRouting.Enabled
				}
				if enabled {
					if fast := strings.TrimSpace(persona.AdaptiveRouting.FastRoute); fast != "" && !modelRouteIsLocal(&cur.Models, cur.ModelRoutes, fast) {
						return desktop.Errorf(desktop.ErrorCodeLocalEgressRequired, "100%% local mode requires persona %q adaptive fast_route (%q) to use egress_zone=local", persona.ID, fast)
					}
					if deep := strings.TrimSpace(persona.AdaptiveRouting.DeepRoute); deep != "" && !modelRouteIsLocal(&cur.Models, cur.ModelRoutes, deep) {
						return desktop.Errorf(desktop.ErrorCodeLocalEgressRequired, "100%% local mode requires persona %q adaptive deep_route (%q) to use egress_zone=local", persona.ID, deep)
					}
				}
			}
		}
	}

	adapter := strings.ToLower(strings.TrimSpace(cur.Talk.Realtime.Adapter))
	switch adapter {
	case multimodal.AdapterGeminiLive, multimodal.AdapterOpenAIWS:
		return desktop.Errorf(desktop.ErrorCodeLocalEgressRequired, "100%% local mode forbids cloud realtime adapter %q", adapter)
	case multimodal.AdapterGenericOmniWS:
		if err := validateLocalWSURL(cur.Talk.Realtime.OmniWS.EndpointURL, allowLAN, peerIPs); err != nil {
			return desktop.Wrapf(desktop.ErrorCodeLocalEgressRequired, err, "100%% local mode requires local generic_omni_ws endpoint")
		}
	case "", multimodal.AdapterCascade:
		checkSpeechProvider := func(field, providerID string) error {
			trimmed := strings.TrimSpace(providerID)
			if trimmed == "" {
				return nil
			}
			if !isStrictLocalSpeechProvider(&cur.Speech, trimmed, allowLAN, peerIPs) {
				return desktop.Errorf(desktop.ErrorCodeLocalEgressRequired, "100%% local mode forbids non-local speech provider %q in %s", trimmed, field)
			}
			return nil
		}
		if err := checkSpeechProvider("speech.stt_provider", cur.Speech.STTProvider); err != nil {
			return err
		}
		for _, fb := range cur.Speech.STTFallback {
			if err := checkSpeechProvider("speech.stt_fallback", fb); err != nil {
				return err
			}
		}
		if err := checkSpeechProvider("speech.tts_provider", cur.Speech.TTSProvider); err != nil {
			return err
		}
		for _, fb := range cur.Speech.TTSFallback {
			if err := checkSpeechProvider("speech.tts_fallback", fb); err != nil {
				return err
			}
		}
	default:
		return desktop.Errorf(desktop.ErrorCodeLocalEgressRequired, "100%% local mode forbids unknown realtime adapter %q", adapter)
	}
	grounderNodeID := strings.TrimSpace(cur.Desktop.Grounding.GrounderNodeID)
	if grounderNodeID != "" && strings.TrimSpace(cur.Desktop.Grounding.LocalEndpointURL) == "" {
		if c.nodesSvc == nil || c.nodesSvc.Store() == nil {
			return desktop.Errorf(desktop.ErrorCodeLocalEgressRequired, "nodes service unavailable to verify paired grounder node %q", grounderNodeID)
		}
		nodeRec, found, err := c.nodesSvc.Store().GetNode(ctx, grounderNodeID)
		if err != nil {
			return desktop.Wrapf(desktop.ErrorCodeLocalEgressRequired, err, "verify paired grounder node")
		}
		if !found || nodeRec.PanicHalted {
			return desktop.Errorf(desktop.ErrorCodeLocalEgressRequired, "100%% local mode requires an active paired grounder node %q", grounderNodeID)
		}
		capRec, capFound, cErr := c.nodesSvc.Store().GetCapability(ctx, grounderNodeID, nodes.CapLocalVisionGrounder)
		if cErr != nil {
			return desktop.Wrapf(desktop.ErrorCodeLocalEgressRequired, cErr, "verify vision.grounder capability on node %q", grounderNodeID)
		}
		if !capFound || !capRec.OwnerEnabled || !capRec.OSSupported {
			return desktop.Errorf(desktop.ErrorCodeLocalEgressRequired, "100%% local mode requires vision.grounder enabled on paired node %q", grounderNodeID)
		}
		return nil
	}
	if err := desktop.ValidateLocalGrounderURL(cur.Desktop.Grounding.LocalEndpointURL, allowLAN, peerIPs); err != nil {
		return desktop.Wrapf(desktop.ErrorCodeLocalEgressRequired, err, "100%% local mode requires a valid local grounder endpoint")
	}
	return nil
}

type appCloudVisionGrounder struct {
	models  *model.BudgetedSource
	liveCfg *atomic.Pointer[appconfig.Config]
	cfg     *appconfig.Config
}

func (g *appCloudVisionGrounder) selectVisionModelID(cur *appconfig.Config) string {
	if cur == nil {
		return ""
	}
	tryCandidate := func(ref string) string {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			return ""
		}
		if r, ok := cur.ModelRoutes[ref]; ok {
			for _, cand := range r.Candidates {
				if def, exists := cur.Models.Definitions[cand]; exists && def.Capabilities.Vision && strings.TrimSpace(def.Model) != "" {
					return cand
				}
			}
		}
		if def, exists := cur.Models.Definitions[ref]; exists && def.Capabilities.Vision && strings.TrimSpace(def.Model) != "" {
			return ref
		}
		return ""
	}
	for _, role := range []string{"vision", "agent", "default"} {
		if id := tryCandidate(cur.Models.Routing[role]); id != "" {
			return id
		}
	}
	for _, id := range slices.Sorted(maps.Keys(cur.Models.Definitions)) {
		def := cur.Models.Definitions[id]
		if def.Capabilities.Vision && strings.TrimSpace(def.Model) != "" {
			return id
		}
	}
	return ""
}

func (g *appCloudVisionGrounder) Ground(ctx context.Context, req *desktop.GroundRequest) (desktop.GroundResult, error) {
	if g == nil || g.models == nil || req == nil || req.MaskedFrame == nil {
		return desktop.GroundResult{}, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "cloud vision grounder is unavailable")
	}
	var cur *appconfig.Config
	if g.liveCfg != nil {
		cur = g.liveCfg.Load()
	}
	if cur == nil {
		cur = g.cfg
	}
	defID := g.selectVisionModelID(cur)
	if defID == "" {
		return desktop.GroundResult{}, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "no vision-capable model configured for cloud grounding")
	}
	llmModel, err := g.models.LLM(ctx, defID)
	if err != nil {
		return desktop.GroundResult{}, desktop.Wrapf(desktop.ErrorCodeCapabilityUnavailable, err, "resolve cloud vision grounder model %q", defID)
	}
	frameBytes, err := desktop.DownscaleMaskedFrameForGrounder(req.MaskedFrame.PNGBytes)
	if err != nil {
		return desktop.GroundResult{}, err
	}
	prompt := fmt.Sprintf(
		`Locate the UI element described as %q. Reply ONLY with strict JSON {"x_norm":0..1000,"y_norm":0..1000,"confidence":0.0..1.0,"element_label":"..."}.`,
		strings.TrimSpace(req.TargetDescription),
	)
	var outText strings.Builder
	for resp, callErr := range llmModel.GenerateContent(ctx, &aurallm.LLMRequest{
		Contents: []*aurallm.Content{
			{
				Role: aurallm.RoleUser,
				Parts: []*aurallm.Part{
					{Text: prompt},
					{InlineData: &aurallm.Blob{MIMEType: "image/png", Data: frameBytes}},
				},
			},
		},
	}, false) {
		if callErr != nil {
			return desktop.GroundResult{}, desktop.Wrapf(desktop.ErrorCodeCapabilityUnavailable, callErr, "cloud vision grounder call failed")
		}
		if resp != nil && resp.Content != nil {
			for _, part := range resp.Content.Parts {
				if part != nil && part.Text != "" {
					outText.WriteString(part.Text)
				}
			}
		}
	}
	parsed, err := desktop.ParseGroundResponseContent(outText.String())
	if err != nil {
		return desktop.GroundResult{}, err
	}
	return desktop.GroundResult{
		XNorm:        int(math.Round(parsed.XNorm)),
		YNorm:        int(math.Round(parsed.YNorm)),
		Confidence:   parsed.Confidence,
		ElementLabel: parsed.ElementLabel,
		Provider:     "cloud_vision",
	}, nil
}

func (a *appDesktopServiceAdapter) RelayOwnerInput(ctx context.Context, dev *appdevice.Device, sessionID string, input *appchannel.DesktopInputRelay) error {
	if a.svc == nil {
		return desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "desktop service is unavailable")
	}
	if dev == nil {
		return desktop.Errorf(desktop.ErrorCodePolicyDenied, "authenticated owner device required")
	}
	if a == nil || a.svc == nil {
		return desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "desktop service is unavailable")
	}
	if input == nil {
		return desktop.Errorf(desktop.ErrorCodeInvalidArgument, "input payload is required")
	}
	return a.svc.RelayOwnerInputForOwner(ctx, dev.OwnerID, sessionID, &desktop.ActionRequest{
		SessionID:    sessionID,
		ActionKind:   input.ActionKind,
		NodeRefID:    input.NodeRefID,
		X:            input.X,
		Y:            input.Y,
		Text:         input.Text,
		KeyCombo:     input.KeyCombo,
		ScrollDeltaX: input.ScrollDeltaX,
		ScrollDeltaY: input.ScrollDeltaY,
	})
}

func (a *appDesktopServiceAdapter) ListAudit(ctx context.Context, dev *appdevice.Device, sessionID string, limit int) (json.RawMessage, error) {
	if a.svc == nil {
		return nil, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "desktop service is unavailable")
	}
	if dev == nil {
		return nil, desktop.Errorf(desktop.ErrorCodePolicyDenied, "authenticated owner device required")
	}
	if a == nil || a.svc == nil {
		return nil, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "desktop service is unavailable")
	}
	entries, err := a.svc.ListAuditForOwner(ctx, dev.OwnerID, sessionID, limit)
	if err != nil {
		return nil, err
	}
	if entries == nil {
		entries = []desktop.ActionAuditEntry{}
	}
	return json.Marshal(entries)
}

func (a *appDesktopServiceAdapter) RequestPolicyUpdate(ctx context.Context, dev *appdevice.Device, deviceID string, req *appchannel.DesktopPolicyRequest) (json.RawMessage, error) {
	if a.svc == nil {
		return nil, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "desktop service is unavailable")
	}
	if dev == nil || req == nil {
		return nil, desktop.Errorf(desktop.ErrorCodeInvalidArgument, "device and policy request are required")
	}
	if a == nil || a.svc == nil {
		return nil, desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "desktop service is unavailable")
	}
	requireUnlocked := true
	if req.RequireScreenUnlocked != nil {
		requireUnlocked = *req.RequireScreenUnlocked
	}
	builtinDenylist := true
	if req.BuiltinDenylistEnabled != nil {
		builtinDenylist = *req.BuiltinDenylistEnabled
	}
	pending, err := a.svc.RequestNodePolicyUpdate(ctx, &desktop.NodePolicy{
		DeviceID:               deviceID,
		OwnerID:                dev.OwnerID,
		OwnerEnabled:           true,
		AllowedApps:            req.AllowedApps,
		SensitiveApps:          req.SensitiveApps,
		BuiltinDenylistEnabled: &builtinDenylist,
		ManifestSHA256:         req.ManifestSHA256,
		RequireScreenUnlocked:  requireUnlocked,
		PanicHotkey:            req.PanicHotkey,
		ApprovedBy:             dev.PrincipalID,
	})
	if err != nil {
		return nil, err
	}
	return json.Marshal(pending)
}

func (a *appDesktopServiceAdapter) RevokePolicy(ctx context.Context, dev *appdevice.Device, deviceID string) error {
	if a.svc == nil {
		return desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "desktop service is unavailable")
	}
	if dev == nil {
		return desktop.Errorf(desktop.ErrorCodePolicyDenied, "authenticated owner device required")
	}
	if a == nil || a.svc == nil {
		return desktop.Errorf(desktop.ErrorCodeCapabilityUnavailable, "desktop service is unavailable")
	}
	return a.svc.RevokeNodePolicyForOwner(ctx, dev.OwnerID, deviceID)
}

type lateRemoteExecutor struct {
	mu     sync.RWMutex
	remote toolbroker.RemoteExecutor
}

func (l *lateRemoteExecutor) Bind(remote toolbroker.RemoteExecutor) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.remote = remote
	l.mu.Unlock()
}

func (l *lateRemoteExecutor) current() toolbroker.RemoteExecutor {
	if l == nil {
		return nil
	}
	l.mu.RLock()
	remote := l.remote
	l.mu.RUnlock()
	return remote
}

func (l *lateRemoteExecutor) EvaluateTarget(ctx context.Context, req *toolbroker.ToolRequest, def *tools.Definition) (toolbroker.RemoteTargetDecision, error) {
	if remote := l.current(); remote != nil {
		return remote.EvaluateTarget(ctx, req, def)
	}
	if req != nil && req.ExecutionTarget.IsNode() && toolbroker.IsRemoteRoutableTool(def) {
		return toolbroker.RemoteTargetDecision{}, operation.NotPerformed(nodes.ErrorCodeRemoteNodeOffline, fault.New(nodes.ErrorCodeRemoteNodeOffline, "remote node executor is unavailable"))
	}
	return toolbroker.RemoteTargetDecision{Routed: false}, nil
}

func (l *lateRemoteExecutor) ExecuteRemote(ctx context.Context, req *toolbroker.ToolRequest, decision *toolbroker.RemoteTargetDecision, constraints policyapproval.Constraints) (toolbroker.ToolResult, error) {
	if remote := l.current(); remote != nil {
		return remote.ExecuteRemote(ctx, req, decision, constraints)
	}
	return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(nodes.ErrorCodeRemoteNodeOffline), fault.New(nodes.ErrorCodeRemoteNodeOffline, "remote node executor is unavailable"))
}

func buildStandaloneNodeRunner(cfg *appconfig.Config, nodeCfg *nodeclient.NodeConfig, creds *nodeclient.Credentials) (*nodeclient.Runner, bool, error) {
	if nodeCfg == nil || nodeCfg.Role != appdevice.RoleStandalone || !nodeCfg.RemoteExecEnabled {
		return nil, false, nil
	}
	if cfg != nil && cfg.Mesh.Enabled && cfg.Mesh.Role != mesh.RoleStandby {
		return nil, false, errors.New("standalone remote execution tunnel requires mesh.role to be standby to preserve single-leader fencing")
	}
	if creds == nil || strings.TrimSpace(creds.ServerURL) == "" || strings.TrimSpace(creds.BearerToken) == "" {
		return nil, false, nil
	}
	if err := nodeclient.ValidateNodeConfig(nodeCfg); err != nil {
		return nil, false, err
	}
	return &nodeclient.Runner{
		Creds:  creds,
		Config: nodeCfg,
		Replay: nodeclient.NewReplayCache(),
		Outbox: nodeclient.NewEventOutbox(),
	}, true, nil
}

func (b *build) maybeStartStandaloneNodeTunnel(ctx context.Context, cfg *appconfig.Config, logger *slog.Logger) error {
	cfgPath := strings.TrimSpace(os.Getenv("AURA_NODE_CONFIG_PATH"))
	if cfgPath == "" {
		return nil
	}
	nodeCfg, err := nodeclient.LoadNodeConfig(cfgPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if nodeCfg.Role != appdevice.RoleStandalone || !nodeCfg.RemoteExecEnabled {
		return nil
	}
	credsPath := strings.TrimSpace(os.Getenv("AURA_NODE_CREDENTIALS_PATH"))
	if credsPath == "" {
		if defaultPath, pErr := nodeclient.DefaultCredentialsPath(); pErr == nil {
			credsPath = defaultPath
		}
	}
	if credsPath == "" {
		return nil
	}
	creds, err := nodeclient.LoadCredentials(credsPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	runner, ok, err := buildStandaloneNodeRunner(cfg, nodeCfg, creds)
	if err != nil || !ok {
		return err
	}
	if logger != nil {
		logger.InfoContext(ctx, "starting embedded standalone node tunnel", "component", "standalone_node_tunnel", "server_url", creds.ServerURL)
	}
	return b.group.Add(server.Background("standalone_node_tunnel", func(runCtx context.Context) {
		if runErr := runner.Run(runCtx); runErr != nil && runCtx.Err() == nil && logger != nil {
			logger.WarnContext(runCtx, "embedded standalone node tunnel stopped", "component", "standalone_node_tunnel", "error", runErr)
		}
	}))
}

type projectTargetResolver struct {
	store    *workspace.ProjectStore
	sessions turnstore.SessionService
	registry *auraagent.Registry
	nodesSvc func() *nodes.Service
}

func (r *projectTargetResolver) ResolveTurnProject(ctx context.Context, req *turn.TurnRequest) (*turn.ExecutionTarget, bool, error) {
	if r == nil {
		return nil, false, fault.New(turn.ErrorCodeInvalidArgument, "project target resolver must not be nil")
	}
	if req == nil {
		return nil, false, nil
	}
	return r.resolve(ctx, req.SessionID, req.PrincipalID, req.PrincipalClass, req.AgentID, req.ExecutionTarget, false)
}

func (r *projectTargetResolver) ResolveProject(ctx context.Context, req *toolbroker.ToolRequest) (*turn.ExecutionTarget, bool, error) {
	if r == nil {
		return nil, false, fault.New(toolbroker.ResultInvalidArgument, "project target resolver must not be nil")
	}
	if req == nil {
		return nil, false, nil
	}
	return r.resolve(ctx, req.SessionID, req.PrincipalID, req.PrincipalClass, req.AgentID, req.ExecutionTarget, true)
}

func (r *projectTargetResolver) resolve(
	ctx context.Context,
	sessionID string,
	principalID string,
	principalClass principal.Class,
	agentID string,
	current *turn.ExecutionTarget,
	forTool bool,
) (*turn.ExecutionTarget, bool, error) {
	projectID := ""
	if current != nil {
		projectID = strings.TrimSpace(current.ProjectID)
	}
	if projectID == "" && strings.TrimSpace(sessionID) != "" && r.sessions != nil {
		if sess, err := r.sessions.Get(ctx, sessionID); err == nil {
			projectID = strings.TrimSpace(sess.ProjectID)
		}
	}
	if projectID == "" {
		cloned := current.Clone()
		return cloned, cloned != nil, nil
	}

	if principalClass != principal.ClassOwner {
		if forTool {
			return nil, false, toolbroker.NotPerformed(toolbroker.ErrorCodeToolTierDenied, fault.New(toolbroker.ResultToolTierDenied, "owner project access is restricted to authenticated owner principals"))
		}
		return nil, false, nil
	}
	if r.registry != nil && strings.TrimSpace(agentID) != "" {
		lookup := appPersonaAudienceLookup{registry: r.registry}
		if !lookup.IsOwnerAudience(agentID) {
			if forTool {
				return nil, false, toolbroker.NotPerformed(toolbroker.ErrorCodeToolTierDenied, fault.New(toolbroker.ResultToolTierDenied, "owner project access is restricted to owner-audience personas"))
			}
			return nil, false, nil
		}
	}

	if r.store == nil {
		if forTool {
			return nil, false, toolbroker.NotPerformed(toolbroker.ErrorCodeProjectNotFound, fault.New(toolbroker.ResultPolicyDenied, "project store is unavailable"))
		}
		return &turn.ExecutionTarget{ProjectID: projectID}, true, nil
	}

	ownerID := strings.TrimSpace(principalID)
	if ownerID == "" {
		ownerID = principal.OwnerID
	}
	proj, err := r.store.GetProject(ctx, ownerID, projectID)
	if err != nil {
		if forTool {
			if code, ok := fault.CodeOf[workspace.ErrorCode](err); ok && code == workspace.ErrorCodeProjectNotFound {
				return nil, false, toolbroker.NotPerformed(toolbroker.ErrorCodeProjectNotFound, fault.New(toolbroker.ResultPolicyDenied, err.Error()))
			}
			return nil, false, toolbroker.NotPerformed(toolbroker.ErrorCodeProjectRootUnavailable, fault.New(toolbroker.ResultPolicyDenied, err.Error()))
		}
		return &turn.ExecutionTarget{ProjectID: projectID}, true, nil
	}
	if proj.Archived {
		if forTool {
			return nil, false, toolbroker.NotPerformed(toolbroker.ErrorCodeProjectArchived, fault.New(toolbroker.ResultPolicyDenied, "project is archived"))
		}
		return &turn.ExecutionTarget{ProjectID: proj.ID}, true, nil
	}

	folders := make([]turn.ResolvedProjectFolder, 0, len(proj.Folders))
	var mode string
	var deviceID string
	var primaryWorkspaceAlias string
	for i := range proj.Folders {
		f := proj.Folders[i]
		switch f.Location {
		case workspace.FolderLocationStation:
			mode = turn.ExecutionTargetModeStation
			if forTool {
				if !f.OwnerApproved {
					return nil, false, toolbroker.NotPerformed(toolbroker.ErrorCodeProjectUnapproved, fault.New(toolbroker.ResultPolicyDenied, fmt.Sprintf("station folder %q is not approved by owner", f.Alias)))
				}
				validated, vErr := workspace.ValidateStationFolderPath(f.RootPath, r.store.StorageDataRoot(), nil)
				if vErr != nil {
					return nil, false, toolbroker.NotPerformed(toolbroker.ErrorCodeProjectRootUnavailable, fault.New(toolbroker.ResultPolicyDenied, fmt.Sprintf("station folder %q root is unavailable", f.Alias)))
				}
				if strings.TrimSpace(f.RootDigestSHA256) != "" && validated.RootDigestSHA256 != strings.TrimSpace(f.RootDigestSHA256) {
					return nil, false, toolbroker.NotPerformed(toolbroker.ErrorCodeProjectRootUnavailable, fault.New(toolbroker.ResultPolicyDenied, fmt.Sprintf("station folder %q root digest mismatch", f.Alias)))
				}
				f.RootPath = validated.CanonicalPath
			}
		case workspace.FolderLocationNode:
			mode = turn.ExecutionTargetModeNode
			if deviceID == "" {
				deviceID = f.DeviceID
			}
			if f.IsPrimary || primaryWorkspaceAlias == "" {
				primaryWorkspaceAlias = f.WorkspaceAlias
			}
			if forTool {
				var nSvc *nodes.Service
				if r.nodesSvc != nil {
					nSvc = r.nodesSvc()
				}
				if nSvc == nil {
					return nil, false, toolbroker.NotPerformed(string(nodes.ErrorCodeRemoteNodeOffline), fault.New(toolbroker.ResultPolicyDenied, "remote node service is unavailable"))
				}
				if _, preErr := nSvc.PreflightTarget(ctx, ownerID, f.DeviceID, f.WorkspaceAlias); preErr != nil {
					code := string(nodes.ErrorCodeRemoteNodeOffline)
					if nCode, ok := fault.CodeOf[nodes.ErrorCode](preErr); ok {
						code = string(nCode)
					}
					return nil, false, toolbroker.NotPerformed(code, fault.New(toolbroker.ResultPolicyDenied, preErr.Error()))
				}
			}
		}
		folders = append(folders, turn.ResolvedProjectFolder{
			ID:             f.ID,
			Alias:          f.Alias,
			Location:       f.Location,
			DeviceID:       f.DeviceID,
			RootPath:       f.RootPath,
			WorkspaceAlias: f.WorkspaceAlias,
			ReadOnly:       f.ReadOnly,
			IsPrimary:      f.IsPrimary,
			RootDigest:     f.RootDigestSHA256,
		})
	}

	resolved := &turn.ExecutionTarget{
		ProjectID:           proj.ID,
		Mode:                mode,
		DeviceID:            deviceID,
		WorkspaceAlias:      primaryWorkspaceAlias,
		ProjectSlug:         proj.Slug,
		ProjectName:         proj.Name,
		ProjectInstructions: proj.Instructions,
		Folders:             folders,
	}
	primaryAlias := ""
	if primary, ok := resolved.PrimaryFolder(); ok {
		primaryAlias = primary.Alias
	}
	resolved.TargetDigest = toolbroker.TargetBindingDigest(resolved, primaryAlias)
	return resolved, true, nil
}

type appProjectNodeChecker struct {
	nodesSvc func() *nodes.Service
}

func (c *appProjectNodeChecker) VerifyApprovedWorkspace(ctx context.Context, ownerID, deviceID, workspaceAlias string) error {
	if c == nil || c.nodesSvc == nil {
		return fault.New(nodes.ErrorCodeRemoteNodeOffline, "nodes service is unavailable")
	}
	svc := c.nodesSvc()
	if svc == nil {
		return fault.New(nodes.ErrorCodeRemoteNodeOffline, "nodes service is unavailable")
	}
	_, err := svc.PreflightTarget(ctx, ownerID, deviceID, workspaceAlias)
	return err
}

type appRemoteWorkspaceReader struct {
	svc      *nodes.Service
	redactor appchannel.SecretRedactor
}

func newAppRemoteWorkspaceReader(svc *nodes.Service, redactor appchannel.SecretRedactor) appchannel.RemoteWorkspaceReader {
	if svc == nil {
		return nil
	}
	return &appRemoteWorkspaceReader{svc: svc, redactor: redactor}
}

func (r *appRemoteWorkspaceReader) executeRemoteTool(ctx context.Context, ownerID, deviceID, workspaceAlias, capabilityID, toolName string, args map[string]any) (json.RawMessage, error) {
	if r == nil || r.svc == nil {
		return nil, fault.New(nodes.ErrorCodeRemoteNodeOffline, "remote node service is unavailable")
	}
	if _, err := r.svc.PreflightTarget(ctx, ownerID, deviceID, workspaceAlias); err != nil {
		return nil, err
	}
	rawArgs, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	res, err := r.svc.RemoteExecutor().ExecuteRemote(ctx, &toolbroker.ToolRequest{
		PrincipalID:    ownerID,
		PrincipalClass: principal.ClassOwner,
		ToolName:       toolName,
		ToolVersion:    tools.Version,
		Arguments:      rawArgs,
	}, &toolbroker.RemoteTargetDecision{
		Routed:         true,
		DeviceID:       deviceID,
		WorkspaceAlias: workspaceAlias,
		CapabilityID:   capabilityID,
	}, policyapproval.Constraints{Timeout: 15 * time.Second})
	if err != nil {
		return nil, err
	}
	return res.Output, nil
}

func (r *appRemoteWorkspaceReader) Tree(ctx context.Context, ownerID, deviceID, workspaceAlias, relPath string, depth int) (json.RawMessage, error) {
	args := map[string]any{"path": relPath}
	if relPath == "" {
		args["path"] = "."
	}
	if depth > 0 {
		args["max_depth"] = depth
	}
	raw, err := r.executeRemoteTool(ctx, ownerID, deviceID, workspaceAlias, nodes.CapRemoteWorkspaceRead, "list_dir", args)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Entries []struct {
			Name      string `json:"name"`
			Path      string `json:"path"`
			Kind      string `json:"kind"`
			Type      string `json:"type"`
			SizeBytes int64  `json:"size_bytes"`
			Size      int64  `json:"size"`
		} `json:"entries"`
		Truncated bool `json:"truncated"`
	}
	_ = json.Unmarshal(raw, &payload)
	entries := make([]map[string]any, 0, len(payload.Entries))
	for i := range payload.Entries {
		e := payload.Entries[i]
		kind := e.Kind
		if kind == "" {
			kind = e.Type
		}
		if kind == "" {
			kind = "file"
		}
		size := e.SizeBytes
		if size == 0 {
			size = e.Size
		}
		p := e.Path
		if p == "" {
			p = e.Name
		}
		entries = append(entries, map[string]any{
			"name":        e.Name,
			"path":        p,
			"kind":        kind,
			"size_bytes":  size,
			"modified_at": time.Time{},
		})
	}
	return json.Marshal(map[string]any{
		"root_label": workspaceAlias,
		"path":       relPath,
		"entries":    entries,
		"truncated":  payload.Truncated,
	})
}

func (r *appRemoteWorkspaceReader) File(ctx context.Context, ownerID, deviceID, workspaceAlias, relPath string) (json.RawMessage, error) {
	raw, err := r.executeRemoteTool(ctx, ownerID, deviceID, workspaceAlias, nodes.CapRemoteWorkspaceRead, "read_file", map[string]any{
		"path": relPath,
	})
	if err != nil {
		return nil, err
	}
	var payload struct {
		Content   string `json:"content"`
		Truncated bool   `json:"truncated"`
		SizeBytes int64  `json:"size_bytes"`
	}
	_ = json.Unmarshal(raw, &payload)
	size := payload.SizeBytes
	if size == 0 {
		size = int64(len(payload.Content))
	}
	content := payload.Content
	if r.redactor != nil && content != "" {
		content = r.redactor.Redact(content)
	}
	return json.Marshal(map[string]any{
		"path":       relPath,
		"binary":     false,
		"size_bytes": size,
		"truncated":  payload.Truncated,
		"content":    content,
	})
}

func (r *appRemoteWorkspaceReader) Diff(ctx context.Context, ownerID, deviceID, workspaceAlias string) (json.RawMessage, error) {
	raw, err := r.executeRemoteTool(ctx, ownerID, deviceID, workspaceAlias, nodes.CapRemoteWorkspaceRead, "git_diff", map[string]any{})
	if err != nil {
		return nil, err
	}
	var payload struct {
		Diff      string `json:"diff"`
		Output    string `json:"output"`
		Truncated bool   `json:"truncated"`
	}
	_ = json.Unmarshal(raw, &payload)
	diff := payload.Diff
	if diff == "" {
		diff = payload.Output
	}
	if r.redactor != nil && diff != "" {
		diff = r.redactor.Redact(diff)
	}
	return json.Marshal(map[string]any{
		"source":    "git",
		"diff":      diff,
		"truncated": payload.Truncated,
		"files":     []any{},
	})
}

func sanitizeProjectsResource(raw json.RawMessage) (json.RawMessage, error) {
	type safeFolder struct {
		Alias     string `json:"alias"`
		Location  string `json:"location"`
		ReadOnly  bool   `json:"read_only"`
		IsPrimary bool   `json:"is_primary"`
	}
	var listResp struct {
		Rows []struct {
			ID       string       `json:"id"`
			Slug     string       `json:"slug"`
			Name     string       `json:"name"`
			HostKind string       `json:"host_kind"`
			Folders  []safeFolder `json:"folders"`
			Archived bool         `json:"archived"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(raw, &listResp); err != nil {
		return nil, err
	}
	type safeProject struct {
		ID       string       `json:"id"`
		Slug     string       `json:"slug"`
		Name     string       `json:"name"`
		HostKind string       `json:"host_kind"`
		Folders  []safeFolder `json:"folders"`
		Online   bool         `json:"online"`
		Archived bool         `json:"archived"`
	}
	out := make([]safeProject, 0, len(listResp.Rows))
	for i := range listResp.Rows {
		p := &listResp.Rows[i]
		folders := p.Folders
		if folders == nil {
			folders = []safeFolder{}
		}
		out = append(out, safeProject{
			ID:       p.ID,
			Slug:     p.Slug,
			Name:     p.Name,
			HostKind: p.HostKind,
			Folders:  folders,
			Online:   p.HostKind != workspace.ProjectHostKindNode,
			Archived: p.Archived,
		})
	}
	return json.Marshal(map[string]any{"projects": out})
}

func newChatSessionID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("chat session id: %w", err)
	}
	return "sess_" + hex.EncodeToString(raw[:]), nil
}

type diagnosticsReloadHook struct {
	store     *diagnostics.Store
	forwarder *diagnostics.SentryForwarder
}

func (h diagnosticsReloadHook) Name() string { return "diagnostics" }

func (h diagnosticsReloadHook) WatchedSections() []string { return []string{"diagnostics"} }

func (h diagnosticsReloadHook) ApplyConfig(_ context.Context, cfg *appconfig.Config) error {
	if cfg == nil {
		return nil
	}
	if h.store != nil {
		h.store.UpdateConfig(cfg.Diagnostics)
	}
	if h.forwarder != nil {
		return h.forwarder.UpdateConfig(cfg.Diagnostics)
	}
	return nil
}

type channelsRelayReloadHook struct {
	appServerRef *atomic.Pointer[appchannel.Server]
}

func (h channelsRelayReloadHook) Name() string { return "channels" }

func (h channelsRelayReloadHook) WatchedSections() []string { return []string{"channels"} }

func (h channelsRelayReloadHook) ApplyConfig(_ context.Context, cfg *appconfig.Config) error {
	if cfg == nil || h.appServerRef == nil {
		return nil
	}
	srv := h.appServerRef.Load()
	if srv == nil || srv.Handler() == nil {
		return nil
	}
	if err := srv.Handler().ApplyWebConfig(&cfg.Channels.App); err != nil {
		return err
	}
	if err := srv.Handler().ApplyPhoneAddress(cfg.Channels.App.PhoneAddress); err != nil {
		return err
	}
	return srv.Handler().ApplyRelayConfig(cfg.Channels.App.Relay)
}

type appDiagnosticsService struct {
	store          *diagnostics.Store
	scrubber       *diagnostics.Scrubber
	forwarder      *diagnostics.SentryForwarder
	limitations    *limitation.SQLiteStore
	vault          *secret.Vault
	healthFindings func(ctx context.Context) []health.Finding
}

func newAppDiagnosticsService(
	store *diagnostics.Store,
	scrubber *diagnostics.Scrubber,
	forwarder *diagnostics.SentryForwarder,
	limitations *limitation.SQLiteStore,
	vault *secret.Vault,
	healthFindings func(ctx context.Context) []health.Finding,
) appchannel.DiagnosticsService {
	if store == nil {
		return nil
	}
	if scrubber == nil {
		scrubber = diagnostics.NewScrubber(vault)
	}
	return &appDiagnosticsService{
		store:          store,
		scrubber:       scrubber,
		forwarder:      forwarder,
		limitations:    limitations,
		vault:          vault,
		healthFindings: healthFindings,
	}
}

func (s *appDiagnosticsService) Ingest(ctx context.Context, deviceID string, events []diagnostics.Report) (*appchannel.DiagnosticsIngestResult, error) {
	if s == nil || s.store == nil {
		return nil, fault.New(diagnostics.ErrorCodeStorage, "diagnostics store is unavailable")
	}
	out := &appchannel.DiagnosticsIngestResult{
		GroupIDs: make([]string, 0, len(events)),
		Outcomes: make([]diagnostics.IngestOutcome, 0, len(events)),
	}
	seenGroups := make(map[string]struct{}, len(events))
	for i := range events {
		oc, err := s.store.Record(ctx, deviceID, &events[i], s.scrubber)
		if err != nil {
			return nil, err
		}
		out.Accepted++
		if oc.Deduplicated {
			out.Deduplicated++
		}
		if _, exists := seenGroups[oc.Group.ID]; !exists {
			seenGroups[oc.Group.ID] = struct{}{}
			out.GroupIDs = append(out.GroupIDs, oc.Group.ID)
		}
		out.Outcomes = append(out.Outcomes, oc)
		if !oc.Ignored && s.forwarder != nil {
			s.forwarder.Enqueue(&oc.Group, &oc.Event)
		}
	}
	if summary, err := s.store.Summary(ctx, s.sentryEnabled()); err == nil {
		out.OpenGroupsCount = summary.OpenGroups
	}
	return out, nil
}

func (s *appDiagnosticsService) List(ctx context.Context, filter diagnostics.ListFilter) (*appchannel.DiagnosticsListResponse, error) {
	if s == nil || s.store == nil {
		return nil, fault.New(diagnostics.ErrorCodeStorage, "diagnostics store is unavailable")
	}
	page, err := s.store.List(ctx, filter)
	if err != nil {
		return nil, err
	}
	summary, err := s.store.Summary(ctx, s.sentryEnabled())
	if err != nil {
		return nil, err
	}
	var findings []health.Finding
	if s.healthFindings != nil {
		findings = s.healthFindings(ctx)
	}
	if findings == nil {
		findings = []health.Finding{}
	}
	return &appchannel.DiagnosticsListResponse{
		Summary:        summary,
		HealthFindings: findings,
		Groups:         page.Groups,
		NextCursor:     page.NextCursor,
	}, nil
}

func (s *appDiagnosticsService) Get(ctx context.Context, groupID string) (*appchannel.DiagnosticsDetailResponse, error) {
	if s == nil || s.store == nil {
		return nil, fault.New(diagnostics.ErrorCodeStorage, "diagnostics store is unavailable")
	}
	group, events, err := s.store.Get(ctx, groupID)
	if err != nil {
		return nil, err
	}
	return &appchannel.DiagnosticsDetailResponse{
		Group:  group,
		Events: events,
	}, nil
}

func (s *appDiagnosticsService) SetStatus(ctx context.Context, groupID, status string) (diagnostics.ErrorGroup, int, error) {
	if s == nil || s.store == nil {
		return diagnostics.ErrorGroup{}, 0, fault.New(diagnostics.ErrorCodeStorage, "diagnostics store is unavailable")
	}
	group, err := s.store.SetStatus(ctx, groupID, status)
	if err != nil {
		return diagnostics.ErrorGroup{}, 0, err
	}
	openCount := 0
	if summary, sErr := s.store.Summary(ctx, s.sentryEnabled()); sErr == nil {
		openCount = summary.OpenGroups
	}
	return group, openCount, nil
}

func (s *appDiagnosticsService) PromoteLimitation(ctx context.Context, groupID, note string) (diagnostics.ErrorGroup, string, error) {
	if s == nil || s.store == nil {
		return diagnostics.ErrorGroup{}, "", fault.New(diagnostics.ErrorCodeStorage, "diagnostics store is unavailable")
	}
	if s.limitations == nil {
		return diagnostics.ErrorGroup{}, "", fault.New(diagnostics.ErrorCodeStorage, "limitation store is unavailable")
	}
	group, _, err := s.store.Get(ctx, groupID)
	if err != nil {
		return diagnostics.ErrorGroup{}, "", err
	}
	category := limitation.CategoryOther
	signalKind := limitation.SignalTurnFailed
	if group.Kind == diagnostics.KindAPIError || group.Kind == diagnostics.KindOperationError {
		category = limitation.CategoryToolFailure
		signalKind = limitation.SignalToolError
	}
	severity := limitation.SeverityMedium
	switch group.Severity {
	case diagnostics.SeverityFatal:
		severity = limitation.SeverityCritical
	case diagnostics.SeverityError:
		severity = limitation.SeverityHigh
	}
	summary := limitation.SanitizeObservedText(group.Title, limitation.MaxSummaryBytes, s.vault)
	if summary == "" {
		summary = "client error on " + group.ClientPlatform
	}
	var detailParts []string
	if group.SampleMessage != "" {
		detailParts = append(detailParts, group.SampleMessage)
	}
	if group.RouteOrScreen != "" {
		detailParts = append(detailParts, "route="+group.RouteOrScreen)
	}
	if cleanNote := strings.TrimSpace(note); cleanNote != "" {
		detailParts = append(detailParts, "note="+cleanNote)
	}
	detail := limitation.SanitizeObservedText(strings.Join(detailParts, " | "), limitation.MaxDetailBytes, s.vault)
	excerpt := limitation.SanitizeObservedText(group.SampleStack, limitation.MaxExcerptBytes, s.vault)

	rec, err := s.limitations.Record(ctx, &limitation.RecordInput{
		Category:        category,
		CapabilityGroup: "client_" + group.ClientPlatform,
		SignalKind:      signalKind,
		SubjectKey:      "client_error:" + group.ID,
		Origin:          limitation.OriginObserved,
		Status:          limitation.StatusOpen,
		Severity:        severity,
		Summary:         summary,
		Detail:          detail,
		PrincipalClass:  principal.ClassOwner,
		ErrorCode:       group.ErrorCode,
		Excerpt:         excerpt,
		IdempotencyKey:  "client_error_promote:" + group.ID,
	})
	if err != nil {
		return diagnostics.ErrorGroup{}, "", err
	}
	updated, err := s.store.SetLimitationEntryID(ctx, group.ID, rec.ID)
	if err != nil {
		return diagnostics.ErrorGroup{}, "", err
	}
	return updated, rec.ID, nil
}

func (s *appDiagnosticsService) Delete(ctx context.Context, groupID string) (int, error) {
	if s == nil || s.store == nil {
		return 0, fault.New(diagnostics.ErrorCodeStorage, "diagnostics store is unavailable")
	}
	if err := s.store.Delete(ctx, groupID); err != nil {
		return 0, err
	}
	openCount := 0
	if summary, sErr := s.store.Summary(ctx, s.sentryEnabled()); sErr == nil {
		openCount = summary.OpenGroups
	}
	return openCount, nil
}

func (s *appDiagnosticsService) sentryEnabled() bool {
	return s != nil && s.forwarder != nil && s.forwarder.Enabled()
}

const longJobNotifyThreshold = 60 * time.Second

type ownerNotifier struct {
	db            *sql.DB
	cfg           *appconfig.Config
	liveCfg       *atomic.Pointer[appconfig.Config]
	registry      *auraagent.Registry
	vault         *secret.Vault
	sessions      turnstore.SessionService
	approvalCards durable.ApprovalCardStore
	clarStore     durable.ClarificationStore
	staffMod      *staff.Module
	pushRef       atomic.Pointer[appdevice.PushDispatcher]
}

func (n *ownerNotifier) currentConfig() *appconfig.Config {
	if n != nil && n.liveCfg != nil {
		if loaded := n.liveCfg.Load(); loaded != nil {
			return loaded
		}
	}
	if n == nil {
		return nil
	}
	return n.cfg
}

func (n *ownerNotifier) dispatcher() *appdevice.PushDispatcher {
	if n == nil {
		return nil
	}
	return n.pushRef.Load()
}

func (n *ownerNotifier) isPrivateWork(ctx context.Context, sessionID, agentID string) bool {
	if privacy.PrivacyModeFromContext(ctx) == string(privacy.ModeLocalOnly) {
		return true
	}
	cfg := n.currentConfig()
	if cfg != nil && cfg.Privacy.Mode == privacy.ModeLocalOnly {
		return true
	}
	resolvedAgent := strings.TrimSpace(agentID)
	if resolvedAgent == "" && strings.TrimSpace(sessionID) != "" && n.sessions != nil {
		if sess, err := n.sessions.Get(ctx, strings.TrimSpace(sessionID)); err == nil && strings.TrimSpace(sess.AgentID) != "" {
			resolvedAgent = strings.TrimSpace(sess.AgentID)
		}
	}
	if resolvedAgent != "" && n.registry != nil {
		if def, ok := n.registry.Lookup(resolvedAgent); ok && strings.EqualFold(strings.TrimSpace(def.PrivacyMode), string(privacy.ModeLocalOnly)) {
			return true
		}
	}
	if n.db != nil {
		var hasConfMeeting bool
		if err := n.db.QueryRowContext(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM meeting
				WHERE confidential = 1 AND status IN ('draft', 'capturing', 'synthesizing')
			)`).Scan(&hasConfMeeting); err == nil && hasConfMeeting {
			return true
		}
		if strings.TrimSpace(sessionID) != "" && cfg != nil && cfg.Desktop.Grounding.Preset == desktop.GroundingPresetLocalOnly {
			var hasActiveDesktop bool
			if err := n.db.QueryRowContext(ctx, `
				SELECT EXISTS (
					SELECT 1 FROM desktop_session
					WHERE conversation_session_id = ?
					  AND state IN ('starting', 'active', 'paused_owner', 'paused_doom_loop', 'paused_unexpected_dialog')
				)`, strings.TrimSpace(sessionID)).Scan(&hasActiveDesktop); err == nil && hasActiveDesktop {
				return true
			}
		}
	}
	return false
}

func (n *ownerNotifier) scrubText(raw string) string {
	text := strings.TrimSpace(raw)
	if text == "" {
		return ""
	}
	var vaultRef *secret.Vault
	if n != nil {
		vaultRef = n.vault
	}
	if vaultRef != nil {
		text = vaultRef.Redact(text)
	}
	if _, matched := secret.MatchSensitive(text, vaultRef); matched {
		return ""
	}
	return strings.TrimSpace(strings.Join(strings.Fields(text), " "))
}

func privateNotificationTitle(eventType, approvalKind, normalTitle string) string {
	switch eventType {
	case appdevice.PushEventApproval:
		if approvalKind == durable.ApprovalKindPairing {
			return "Is this your device?"
		}
		return "Aura needs your OK"
	case appdevice.PushEventClarification:
		return "Aura has a question"
	case appdevice.PushEventIncomingCall:
		return "Aura is calling"
	case appdevice.PushEventTurnCompleted:
		if normalTitle == "Changes are ready" {
			return "Changes are ready"
		}
		return "Aura is done"
	case appdevice.PushEventJobFailed:
		return "Something didn't work"
	case appdevice.PushEventProactiveAlert:
		if normalTitle == "Paused at the limit" {
			return "Paused at the limit"
		}
		return "Message from Aura"
	default:
		return "Message from Aura"
	}
}

func (n *ownerNotifier) applyPrivacyAndRedaction(ctx context.Context, sessionID, agentID, eventType, approvalKind, title, text string) (outTitle, outText string) {
	if n.isPrivateWork(ctx, sessionID, agentID) {
		return privateNotificationTitle(eventType, approvalKind, title), ""
	}
	outTitle = n.scrubText(title)
	outText = n.scrubText(text)
	if outTitle == "" {
		outTitle = privateNotificationTitle(eventType, approvalKind, title)
	}
	return outTitle, outText
}

func (n *ownerNotifier) sessionTitle(ctx context.Context, sessionID string) string {
	if n == nil || n.sessions == nil || strings.TrimSpace(sessionID) == "" {
		return ""
	}
	sess, err := n.sessions.Get(ctx, strings.TrimSpace(sessionID))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(sess.Title)
}

func plainToolLabelForPush(toolName string) string {
	name := strings.TrimSpace(toolName)
	if name == "" {
		return "Use a tool"
	}
	actionLabels := map[string]string{
		"shell_exec":       "Run a command",
		"code_exec":        "Run code",
		"code_mode":        "Run code",
		"write_file":       "Write a file",
		"edit_file":        "Edit a file",
		"multi_edit":       "Edit files",
		"read_file":        "Read a file",
		"list_dir":         "List files",
		"grep_search":      "Search files",
		"find_files":       "Find files",
		"send_email":       "Send an email",
		"web_fetch":        "Read a web page",
		"web_search":       "Search the web",
		"git_commit":       "Commit changes",
		"git_push":         "Push git changes",
		"git_status":       "Check git status",
		"git_diff":         "Check git diff",
		"browser_navigate": "Open a web page",
		"browser_click":    "Click in the browser",
		"browser_type":     "Type in the browser",
	}
	if lbl, ok := actionLabels[name]; ok {
		return lbl
	}
	if strings.HasPrefix(name, "browser_") {
		return "Use the browser"
	}
	if strings.HasPrefix(name, "git_") {
		return "Run a git action"
	}
	if strings.HasPrefix(name, "desktop_") || strings.HasPrefix(name, "desktop.") {
		return "Control the desktop"
	}
	if strings.HasPrefix(name, "smarthome") {
		return "Control a smart device"
	}
	return "Use a tool"
}

func firstLineOfText(raw string) string {
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func firstSentenceOfText(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	firstLine := firstLineOfText(trimmed)
	if firstLine == "" {
		return ""
	}
	for i, r := range firstLine {
		if r == '.' || r == '!' || r == '?' {
			end := i + utf8.RuneLen(r)
			if end == len(firstLine) {
				return firstLine
			}
			next, _ := utf8.DecodeRuneInString(firstLine[end:])
			if unicode.IsSpace(next) {
				return strings.TrimSpace(firstLine[:end])
			}
		}
	}
	return firstLine
}

func formatMinorCurrencyAmount(minor int64, currency string) string {
	cur := strings.ToUpper(strings.TrimSpace(currency))
	whole := minor / 100
	frac := minor % 100
	if frac < 0 {
		frac = -frac
	}
	if cur == "" {
		return fmt.Sprintf("%d.%02d", whole, frac)
	}
	return fmt.Sprintf("%s %d.%02d", cur, whole, frac)
}

func formatBroadcastNoticeNotification(req *broadcast.SendRequest) (title, text string, bypassQuiet bool) {
	if req == nil {
		return "Message from Aura", "", false
	}
	title = "Message from Aura"
	producer := strings.ToLower(strings.TrimSpace(req.Producer))
	key := strings.ToLower(strings.TrimSpace(req.IdempotencyKey + " " + req.OriginKey))
	if producer == "proactive" {
		switch {
		case strings.Contains(key, "morning_brief"):
			title = "Your morning brief"
		case strings.Contains(key, "evening_brief"):
			title = "Your evening brief"
		case strings.Contains(key, "watch") || strings.Contains(key, "proactive:bundle:"):
			title = "Something you asked Aura to watch"
		}
	}
	return title, firstLineOfText(req.Text), req.Priority == broadcast.PriorityUrgent
}

func (n *ownerNotifier) NotifyApprovalCard(ctx context.Context, card *durable.ApprovalCard, onlyDeviceID string) error {
	disp := n.dispatcher()
	if disp == nil || card == nil {
		return nil
	}
	kind := card.EffectiveKind()
	var title string
	text := ""
	bypassQuiet := true
	excludeDeviceID := ""

	switch kind {
	case durable.ApprovalKindPairing:
		title = "Is this your device?"
		if card.PairingPayloadJSON != "" {
			var pp struct {
				DeviceName string `json:"device_name"`
				DeviceID   string `json:"device_id"`
			}
			if json.Unmarshal([]byte(card.PairingPayloadJSON), &pp) == nil {
				text = strings.TrimSpace(pp.DeviceName)
				excludeDeviceID = strings.TrimSpace(pp.DeviceID)
			}
		}
		if text == "" {
			text = "New device"
		}
	case durable.ApprovalKindPurchase:
		title = "Aura wants to buy something"
		if card.PurchasePayloadJSON != "" {
			var p struct {
				MerchantName string `json:"merchant_name"`
				TotalMinor   int64  `json:"total_minor"`
				Currency     string `json:"currency"`
			}
			if json.Unmarshal([]byte(card.PurchasePayloadJSON), &p) == nil {
				amt := formatMinorCurrencyAmount(p.TotalMinor, p.Currency)
				if strings.TrimSpace(p.MerchantName) != "" {
					text = strings.TrimSpace(p.MerchantName) + " · " + amt
				} else {
					text = amt
				}
			}
		}
	case durable.ApprovalKindTurn:
		title = "Aura needs your OK"
		toolLabel := plainToolLabelForPush(card.ToolName)
		if card.AskJSON != "" {
			var parsedAsk struct {
				Title string `json:"title"`
			}
			if json.Unmarshal([]byte(card.AskJSON), &parsedAsk) == nil && strings.TrimSpace(parsedAsk.Title) != "" {
				toolLabel = strings.TrimSpace(parsedAsk.Title)
			}
		}
		chatName := n.sessionTitle(ctx, card.SessionID)
		if chatName != "" {
			text = toolLabel + ", in " + chatName
		} else {
			text = toolLabel
		}
	case durable.ApprovalKindSelfImprove:
		title = "Aura needs your OK"
		text = "Self-improvement proposal"
		bypassQuiet = false
	case durable.ApprovalKindDeviceGrant:
		title = "Aura needs your OK"
		text = "New ability for a device"
		bypassQuiet = false
		if card.FullArgumentsText != nil && strings.TrimSpace(*card.FullArgumentsText) != "" {
			var gp struct {
				DeviceID string `json:"device_id"`
			}
			if json.Unmarshal([]byte(*card.FullArgumentsText), &gp) == nil {
				excludeDeviceID = strings.TrimSpace(gp.DeviceID)
			}
		}
	default:
		title = "Aura needs your OK"
		text = "Approval request"
		bypassQuiet = false
	}

	title, text = n.applyPrivacyAndRedaction(ctx, card.SessionID, card.PersonaID, appdevice.PushEventApproval, kind, title, text)
	priority := appdevice.PushPriorityNormal
	if bypassQuiet {
		priority = appdevice.PushPriorityUrgent
	}
	return disp.Notify(ctx, &appdevice.NotifyRequest{
		OwnerID:          principal.OwnerID,
		EventType:        appdevice.PushEventApproval,
		RefID:            card.TokenID,
		Title:            title,
		Text:             text,
		Priority:         priority,
		ExpiresAt:        card.ExpiresAt,
		BypassQuietHours: bypassQuiet,
		ExcludeDeviceID:  excludeDeviceID,
		OnlyDeviceID:     onlyDeviceID,
	})
}

func (n *ownerNotifier) NotifyClarification(ctx context.Context, rec *durable.PendingClarification, onlyDeviceID string) error {
	disp := n.dispatcher()
	if disp == nil || rec == nil {
		return nil
	}
	questionText := ""
	if rec.QuestionsJSON != "" {
		var qs []durable.ClarificationQuestion
		if json.Unmarshal([]byte(rec.QuestionsJSON), &qs) == nil && len(qs) > 0 {
			idx := rec.CurrentIndex
			if idx < 0 || idx >= len(qs) {
				idx = 0
			}
			questionText = strings.TrimSpace(qs[idx].Prompt)
		}
	}
	title, text := n.applyPrivacyAndRedaction(ctx, rec.SessionID, rec.PersonaID, appdevice.PushEventClarification, "", "Aura has a question", questionText)
	return disp.Notify(ctx, &appdevice.NotifyRequest{
		OwnerID:          principal.OwnerID,
		EventType:        appdevice.PushEventClarification,
		RefID:            rec.TokenID,
		Title:            title,
		Text:             text,
		Priority:         appdevice.PushPriorityUrgent,
		ExpiresAt:        rec.ExpiresAt,
		BypassQuietHours: true,
		OnlyDeviceID:     onlyDeviceID,
	})
}

func (n *ownerNotifier) NotifyStaffClarification(ctx context.Context, ownerID string, rec *staff.ClarificationRecord, onlyDeviceID string) error {
	disp := n.dispatcher()
	if disp == nil || rec == nil {
		return nil
	}
	heading := "Aura has a question"
	privacyAgentID := rec.ParentAgentID
	if rec.OwnerOnly {
		privacyAgentID = rec.SpecialistAgentID
		if n.registry != nil {
			if def, ok := n.registry.Lookup(rec.SpecialistAgentID); ok && strings.TrimSpace(def.Name) != "" {
				heading = strings.TrimSpace(def.Name) + " has a question"
			} else if strings.TrimSpace(rec.SpecialistAgentID) != "" {
				heading = strings.TrimSpace(rec.SpecialistAgentID) + " has a question"
			}
		} else if strings.TrimSpace(rec.SpecialistAgentID) != "" {
			heading = strings.TrimSpace(rec.SpecialistAgentID) + " has a question"
		}
	}
	title, text := n.applyPrivacyAndRedaction(ctx, rec.ParentSessionID, privacyAgentID, appdevice.PushEventClarification, "", heading, rec.Question)
	return disp.Notify(ctx, &appdevice.NotifyRequest{
		OwnerID:          cmp.Or(strings.TrimSpace(ownerID), principal.OwnerID),
		EventType:        appdevice.PushEventClarification,
		RefID:            rec.TokenID,
		Title:            title,
		Text:             text,
		Priority:         appdevice.PushPriorityUrgent,
		ExpiresAt:        rec.ExpiresAt,
		BypassQuietHours: true,
		OnlyDeviceID:     onlyDeviceID,
	})
}

func (n *ownerNotifier) hasTeamPushSent(ctx context.Context, eventType, refID string) bool {
	if n == nil || n.db == nil || strings.TrimSpace(eventType) == "" || strings.TrimSpace(refID) == "" {
		return false
	}
	var exists bool
	if err := n.db.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM app_push_delivery
			WHERE event_type = ? AND ref_id = ?
		)`, eventType, refID).Scan(&exists); err == nil && exists {
		return true
	}
	return false
}

func (n *ownerNotifier) NotifyTeamGroupChangesReady(ctx context.Context, ownerID string, group *appchannel.TeamGroup) error {
	disp := n.dispatcher()
	if disp == nil || group == nil {
		return nil
	}
	refID := fmt.Sprintf("team_group:%s:%d", group.ID, max(group.Round, 1))
	if n.hasTeamPushSent(ctx, appdevice.PushEventTurnCompleted, refID) {
		return nil
	}
	privacyAgentID := ""
	for i := range group.Tasks {
		if group.Tasks[i].Private {
			privacyAgentID = group.Tasks[i].Persona.ID
			break
		}
	}
	title, text := n.applyPrivacyAndRedaction(ctx, group.SessionID, privacyAgentID, appdevice.PushEventTurnCompleted, "", "Changes are ready", group.Title)
	return disp.Notify(ctx, &appdevice.NotifyRequest{
		OwnerID:          cmp.Or(strings.TrimSpace(ownerID), principal.OwnerID),
		EventType:        appdevice.PushEventTurnCompleted,
		RefID:            refID,
		CollapseKey:      refID + ":changes_ready",
		Title:            title,
		Text:             text,
		Priority:         appdevice.PushPriorityNormal,
		TTL:              24 * time.Hour,
		BypassQuietHours: false,
	})
}

func (n *ownerNotifier) NotifyTeamGroupPausedAtLimit(ctx context.Context, ownerID string, group *appchannel.TeamGroup) error {
	disp := n.dispatcher()
	if disp == nil || group == nil {
		return nil
	}
	refID := fmt.Sprintf("team_group:%s:%d", group.ID, max(group.Round, 1))
	if n.hasTeamPushSent(ctx, appdevice.PushEventProactiveAlert, refID) {
		return nil
	}
	privacyAgentID := ""
	for i := range group.Tasks {
		if group.Tasks[i].Private {
			privacyAgentID = group.Tasks[i].Persona.ID
			break
		}
	}
	title, text := n.applyPrivacyAndRedaction(ctx, group.SessionID, privacyAgentID, appdevice.PushEventProactiveAlert, "", "Paused at the limit", group.Title)
	return disp.Notify(ctx, &appdevice.NotifyRequest{
		OwnerID:          cmp.Or(strings.TrimSpace(ownerID), principal.OwnerID),
		EventType:        appdevice.PushEventProactiveAlert,
		RefID:            refID,
		CollapseKey:      refID + ":paused_limit",
		Title:            title,
		Text:             text,
		Priority:         appdevice.PushPriorityTimeSensitive,
		TTL:              24 * time.Hour,
		BypassQuietHours: false,
	})
}

func (n *ownerNotifier) NotifyIncomingCall(ctx context.Context, ownerID string, payload *telephony.IncomingCallPush) error {
	disp := n.dispatcher()
	if disp == nil || payload == nil {
		return nil
	}
	caller := cmp.Or(strings.TrimSpace(payload.CallerLabel), "Aura")
	title, text := n.applyPrivacyAndRedaction(ctx, "", "", appdevice.PushEventIncomingCall, "", "Aura is calling", caller)
	return disp.Notify(ctx, &appdevice.NotifyRequest{
		OwnerID:          cmp.Or(strings.TrimSpace(ownerID), principal.OwnerID),
		EventType:        appdevice.PushEventIncomingCall,
		RefID:            payload.CallID,
		Title:            title,
		Text:             text,
		Priority:         appdevice.PushPriorityUrgent,
		TTL:              60 * time.Second,
		BypassQuietHours: true,
	})
}

func (n *ownerNotifier) NotifyWorkChangesReady(ctx context.Context, ownerID string, run *child.Run, kind string) error {
	disp := n.dispatcher()
	if disp == nil || run == nil {
		return nil
	}
	title, text := n.applyPrivacyAndRedaction(ctx, run.ParentSessionID, run.AgentID, appdevice.PushEventTurnCompleted, "", "Changes are ready", run.TaskSummary)
	return disp.Notify(ctx, &appdevice.NotifyRequest{
		OwnerID:          cmp.Or(strings.TrimSpace(ownerID), principal.OwnerID),
		EventType:        appdevice.PushEventTurnCompleted,
		RefID:            "live_agents:" + kind + ":" + run.ID,
		Title:            title,
		Text:             text,
		Priority:         appdevice.PushPriorityNormal,
		TTL:              24 * time.Hour,
		BypassQuietHours: false,
	})
}

func (n *ownerNotifier) NotifyBackgroundWorkFailed(ctx context.Context, ownerID string, run *child.Run, kind string) error {
	disp := n.dispatcher()
	if disp == nil || run == nil {
		return nil
	}
	title, text := n.applyPrivacyAndRedaction(ctx, run.ParentSessionID, run.AgentID, appdevice.PushEventJobFailed, "", "Something didn't work", run.TaskSummary)
	return disp.Notify(ctx, &appdevice.NotifyRequest{
		OwnerID:          cmp.Or(strings.TrimSpace(ownerID), principal.OwnerID),
		EventType:        appdevice.PushEventJobFailed,
		RefID:            "live_agents:" + kind + ":" + run.ID,
		Title:            title,
		Text:             text,
		Priority:         appdevice.PushPriorityNormal,
		TTL:              24 * time.Hour,
		BypassQuietHours: false,
	})
}

func broadcastPushPriority(req *broadcast.SendRequest) string {
	if req == nil {
		return appdevice.PushPriorityNormal
	}
	switch strings.TrimSpace(req.Priority) {
	case broadcast.PriorityUrgent:
		return appdevice.PushPriorityUrgent
	case broadcast.PriorityWarning:
		return appdevice.PushPriorityTimeSensitive
	default:
		return appdevice.PushPriorityNormal
	}
}

func (n *ownerNotifier) NotifyBroadcastNotice(ctx context.Context, req *broadcast.SendRequest, refID string) error {
	disp := n.dispatcher()
	if disp == nil || req == nil || strings.TrimSpace(refID) == "" {
		return nil
	}
	rawTitle, rawText, bypassQuiet := formatBroadcastNoticeNotification(req)
	title, text := n.applyPrivacyAndRedaction(ctx, "", "", appdevice.PushEventProactiveAlert, "", rawTitle, rawText)
	return disp.Notify(ctx, &appdevice.NotifyRequest{
		OwnerID:          principal.OwnerID,
		EventType:        appdevice.PushEventProactiveAlert,
		RefID:            refID,
		Title:            title,
		Text:             text,
		Priority:         broadcastPushPriority(req),
		CollapseKey:      "broadcast:" + refID,
		TTL:              24 * time.Hour,
		BypassQuietHours: bypassQuiet,
	})
}

func (n *ownerNotifier) NotifyFailedUpdate(ctx context.Context, jobID string) error {
	disp := n.dispatcher()
	if disp == nil || strings.TrimSpace(jobID) == "" {
		return nil
	}
	title, text := n.applyPrivacyAndRedaction(ctx, "", "", appdevice.PushEventProactiveAlert, "", "The update didn't work", "Aura went back to the version before")
	return disp.Notify(ctx, &appdevice.NotifyRequest{
		OwnerID:          principal.OwnerID,
		EventType:        appdevice.PushEventProactiveAlert,
		RefID:            "selfupdate:" + strings.TrimSpace(jobID),
		Title:            title,
		Text:             text,
		Priority:         appdevice.PushPriorityNormal,
		TTL:              24 * time.Hour,
		BypassQuietHours: false,
	})
}

func (n *ownerNotifier) ResolveRef(ctx context.Context, ownerID, eventType, refID string) error {
	disp := n.dispatcher()
	if disp == nil {
		return nil
	}
	return disp.ResolveByRef(ctx, ownerID, eventType, refID)
}

func (n *ownerNotifier) NotifyOpenItemsForBackgroundedPhone(ctx context.Context, ownerID, deviceID string) {
	if n == nil || n.dispatcher() == nil || strings.TrimSpace(deviceID) == "" {
		return
	}
	if n.approvalCards != nil {
		if cards, err := n.approvalCards.ListOpenCards(ctx, "", 50); err == nil {
			for i := range cards {
				card := &cards[i]
				if ownerID == principal.OwnerID || card.OwnerActor == ownerID {
					_ = n.NotifyApprovalCard(ctx, card, deviceID)
				}
			}
		}
	}
	if n.clarStore != nil {
		if clars, err := n.clarStore.ListOpen(ctx, "", 50); err == nil {
			for i := range clars {
				rec := &clars[i]
				if ownerID == principal.OwnerID || rec.OwnerActor == ownerID {
					_ = n.NotifyClarification(ctx, rec, deviceID)
				}
			}
		}
	}
	if n.staffMod != nil && n.staffMod.Store() != nil {
		if recs, err := n.staffMod.Store().ListPendingByParent(ctx, "", 50); err == nil {
			for i := range recs {
				rec := &recs[i]
				_ = n.NotifyStaffClarification(ctx, ownerID, rec, deviceID)
			}
		}
	}
}

type timeInterval struct {
	start time.Time
	end   time.Time
}

func mergedIntervalDuration(intervals []timeInterval, clampStart, clampEnd time.Time) time.Duration {
	if len(intervals) == 0 || !clampEnd.After(clampStart) {
		return 0
	}
	clamped := make([]timeInterval, 0, len(intervals))
	for _, iv := range intervals {
		s := iv.start
		e := iv.end
		if s.Before(clampStart) {
			s = clampStart
		}
		if e.After(clampEnd) {
			e = clampEnd
		}
		if e.After(s) {
			clamped = append(clamped, timeInterval{start: s, end: e})
		}
	}
	if len(clamped) == 0 {
		return 0
	}
	slices.SortFunc(clamped, func(a, b timeInterval) int {
		if a.start.Before(b.start) {
			return -1
		}
		if a.start.After(b.start) {
			return 1
		}
		return 0
	})
	var total time.Duration
	cur := clamped[0]
	for i := 1; i < len(clamped); i++ {
		next := clamped[i]
		if !next.start.After(cur.end) {
			if next.end.After(cur.end) {
				cur.end = next.end
			}
		} else {
			total += cur.end.Sub(cur.start)
			cur = next
		}
	}
	total += cur.end.Sub(cur.start)
	return total
}

func queryOwnerWaitIntervals(ctx context.Context, db *sql.DB, sessionID, turnID string) []timeInterval {
	if db == nil || strings.TrimSpace(sessionID) == "" {
		return nil
	}
	var out []timeInterval
	appendFromQuery := func(query string, args ...any) {
		rows, err := db.QueryContext(ctx, query, args...)
		if err != nil {
			return
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var startRaw, endRaw sql.NullString
			if scanErr := rows.Scan(&startRaw, &endRaw); scanErr != nil || !startRaw.Valid || !endRaw.Valid || startRaw.String == "" || endRaw.String == "" {
				continue
			}
			s, err1 := time.Parse(time.RFC3339Nano, startRaw.String)
			e, err2 := time.Parse(time.RFC3339Nano, endRaw.String)
			if err1 == nil && err2 == nil && e.After(s) {
				out = append(out, timeInterval{start: s.UTC(), end: e.UTC()})
			}
		}
		_ = rows.Err()
	}
	if strings.TrimSpace(turnID) != "" {
		appendFromQuery(`SELECT created_at, resolved_at FROM durable_approval_card WHERE session_id = ? AND turn_id = ? AND resolved_at <> ''`, sessionID, turnID)
		appendFromQuery(`SELECT created_at, resolved_at FROM pending_clarification WHERE session_id = ? AND turn_id = ? AND resolved_at <> ''`, sessionID, turnID)
	} else {
		appendFromQuery(`SELECT created_at, resolved_at FROM durable_approval_card WHERE session_id = ? AND resolved_at <> ''`, sessionID)
		appendFromQuery(`SELECT created_at, resolved_at FROM pending_clarification WHERE session_id = ? AND resolved_at <> ''`, sessionID)
		appendFromQuery(`SELECT created_at, resolved_at FROM staff_clarification WHERE child_session_id = ? AND resolved_at IS NOT NULL AND resolved_at <> ''`, sessionID)
	}
	return out
}

func computeTurnActiveDuration(ctx context.Context, db *sql.DB, req *turn.TurnRequest, events []turn.Event) time.Duration {
	if req == nil || strings.TrimSpace(req.SessionID) == "" || strings.TrimSpace(req.TurnID) == "" {
		return 0
	}
	var turnStart, turnEnd time.Time
	observe := func(ts time.Time) {
		if ts.IsZero() {
			return
		}
		u := ts.UTC()
		if turnStart.IsZero() || u.Before(turnStart) {
			turnStart = u
		}
		if turnEnd.IsZero() || u.After(turnEnd) {
			turnEnd = u
		}
	}
	for i := range events {
		observe(events[i].CreatedAt)
	}
	if db != nil {
		var minRaw, maxRaw sql.NullString
		if err := db.QueryRowContext(ctx, `
			SELECT MIN(created_at), MAX(created_at)
			FROM runtime_event
			WHERE session_id = ? AND turn_id = ?`, req.SessionID, req.TurnID).Scan(&minRaw, &maxRaw); err == nil {
			if minRaw.Valid && minRaw.String != "" {
				if t, pErr := time.Parse(time.RFC3339Nano, minRaw.String); pErr == nil {
					observe(t)
				}
			}
			if maxRaw.Valid && maxRaw.String != "" {
				if t, pErr := time.Parse(time.RFC3339Nano, maxRaw.String); pErr == nil {
					observe(t)
				}
			}
		}
	}

	var active time.Duration
	if !turnStart.IsZero() && turnEnd.After(turnStart) {
		waits := queryOwnerWaitIntervals(ctx, db, req.SessionID, req.TurnID)
		waitDur := mergedIntervalDuration(waits, turnStart, turnEnd)
		span := turnEnd.Sub(turnStart)
		if span > waitDur {
			active += span - waitDur
		}
	}

	if db == nil {
		return active
	}
	seenChild := map[string]bool{}
	addChild := func(childID, childSessID, createdRaw string, completedRaw sql.NullString, updatedRaw string) {
		if childID == "" || seenChild[childID] {
			return
		}
		seenChild[childID] = true
		cStart, err1 := time.Parse(time.RFC3339Nano, createdRaw)
		if err1 != nil {
			return
		}
		endStr := updatedRaw
		if completedRaw.Valid && completedRaw.String != "" {
			endStr = completedRaw.String
		}
		cEnd, err2 := time.Parse(time.RFC3339Nano, endStr)
		if err2 != nil || !cEnd.After(cStart) {
			return
		}
		cWaits := queryOwnerWaitIntervals(ctx, db, childSessID, "")
		cWaitDur := mergedIntervalDuration(cWaits, cStart.UTC(), cEnd.UTC())
		cSpan := cEnd.UTC().Sub(cStart.UTC())
		if cSpan > cWaitDur {
			active += cSpan - cWaitDur
		}
	}

	if rows, err := db.QueryContext(ctx, `
		SELECT id, child_session_id, created_at, completed_at, updated_at
		FROM child_run
		WHERE parent_session_id = ? AND parent_turn_id = ?`, req.SessionID, req.TurnID); err == nil {
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var cid, csess, cAt, uAt string
			var compAt sql.NullString
			if scanErr := rows.Scan(&cid, &csess, &cAt, &compAt, &uAt); scanErr == nil {
				addChild(cid, csess, cAt, compAt, uAt)
			}
		}
		_ = rows.Err()
	}
	if req.Wakeup != nil && strings.TrimSpace(req.Wakeup.ChildID) != "" {
		var cid, csess, cAt, uAt string
		var compAt sql.NullString
		if err := db.QueryRowContext(ctx, `
			SELECT id, child_session_id, created_at, completed_at, updated_at
			FROM child_run
			WHERE id = ?`, strings.TrimSpace(req.Wakeup.ChildID)).Scan(&cid, &csess, &cAt, &compAt, &uAt); err == nil {
			addChild(cid, csess, cAt, compAt, uAt)
		}
	}
	return active
}

func extractFinalAssistantText(events []turn.Event) string {
	for i := len(events) - 1; i >= 0; i-- {
		ev := &events[i]
		if ev.Kind != turn.EventKindMessageCompleted || len(ev.Payload) == 0 {
			continue
		}
		var msg struct {
			Role  string `json:"role"`
			Text  string `json:"text"`
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		}
		if err := json.Unmarshal(ev.Payload, &msg); err != nil {
			continue
		}
		if msg.Role != "" && msg.Role != "model" && msg.Role != "assistant" {
			continue
		}
		if t := strings.TrimSpace(msg.Text); t != "" {
			return t
		}
		var parts []string
		for _, p := range msg.Parts {
			if t := strings.TrimSpace(p.Text); t != "" {
				parts = append(parts, t)
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, " ")
		}
	}
	return ""
}

func (n *ownerNotifier) hasOpenTurnQuestion(ctx context.Context, sessionID, turnID string) bool {
	if n == nil || n.db == nil || strings.TrimSpace(sessionID) == "" {
		return false
	}
	var openClar bool
	if err := n.db.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM pending_clarification
			WHERE session_id = ? AND turn_id = ? AND state = 'pending'
		)`, sessionID, turnID).Scan(&openClar); err == nil && openClar {
		return true
	}
	var openApp bool
	if err := n.db.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM durable_approval_card
			WHERE session_id = ? AND turn_id = ? AND state = 'pending'
		)`, sessionID, turnID).Scan(&openApp); err == nil && openApp {
		return true
	}
	return false
}

func (n *ownerNotifier) NotifyLongJobDone(ctx context.Context, req *turn.TurnRequest, outcome turn.Outcome, events []turn.Event) error {
	disp := n.dispatcher()
	if disp == nil || req == nil {
		return nil
	}
	if outcome.TerminalKind != turn.EventKindTurnCompleted {
		return nil
	}
	if req.PrincipalClass != principal.ClassOwner || req.Origin == turn.OriginChild {
		return nil
	}
	if n.hasOpenTurnQuestion(ctx, req.SessionID, req.TurnID) {
		return nil
	}
	active := computeTurnActiveDuration(ctx, n.db, req, events)
	if active <= longJobNotifyThreshold {
		return nil
	}
	chatName := n.sessionTitle(ctx, req.SessionID)
	normalTitle := "Aura is done"
	if chatName != "" {
		normalTitle = "Done: " + chatName
	}
	rawAnswer := firstSentenceOfText(extractFinalAssistantText(events))
	title, text := n.applyPrivacyAndRedaction(ctx, req.SessionID, req.AgentID, appdevice.PushEventTurnCompleted, "", normalTitle, rawAnswer)
	return disp.Notify(ctx, &appdevice.NotifyRequest{
		OwnerID:          cmp.Or(strings.TrimSpace(req.PrincipalID), principal.OwnerID),
		EventType:        appdevice.PushEventTurnCompleted,
		RefID:            "turn:" + req.TurnID,
		Title:            title,
		Text:             text,
		Priority:         appdevice.PushPriorityNormal,
		TTL:              24 * time.Hour,
		BypassQuietHours: false,
	})
}

type longJobPushOutcomeHook struct {
	notifier *ownerNotifier
}

func (h longJobPushOutcomeHook) AfterTurnOutcome(ctx context.Context, req *turn.TurnRequest, outcome turn.Outcome, events []turn.Event) error {
	if h.notifier == nil {
		return nil
	}
	return h.notifier.NotifyLongJobDone(ctx, req, outcome, events)
}

type appPushFallbackGuard struct {
	db *sql.DB
}

func (g *appPushFallbackGuard) ShouldSendFallback(ctx context.Context, eventType, refID string) bool {
	if g == nil || g.db == nil || strings.TrimSpace(refID) == "" {
		return true
	}
	switch eventType {
	case appdevice.PushEventApproval:
		var state string
		if err := g.db.QueryRowContext(ctx, `SELECT state FROM durable_approval_card WHERE token_id = ?`, refID).Scan(&state); err == nil {
			if state != durable.ApprovalCardStatePending {
				return false
			}
		}
		var hasMessengerSibling bool
		if err := g.db.QueryRowContext(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM durable_approval_delivery
				WHERE token_id = ? AND closed = 0 AND surface IN ('telegram', 'discord')
			)`, refID).Scan(&hasMessengerSibling); err == nil && hasMessengerSibling {
			return false
		}
		return true
	case appdevice.PushEventClarification:
		var state string
		if err := g.db.QueryRowContext(ctx, `SELECT state FROM pending_clarification WHERE token_id = ?`, refID).Scan(&state); err == nil {
			if state != durable.ClarificationStatePending {
				return false
			}
			var hasMessengerSibling bool
			if sErr := g.db.QueryRowContext(ctx, `
				SELECT EXISTS (
					SELECT 1 FROM pending_clarification_delivery
					WHERE token_id = ? AND closed = 0 AND surface IN ('telegram', 'discord')
				)`, refID).Scan(&hasMessengerSibling); sErr == nil && hasMessengerSibling {
				return false
			}
			return true
		}
		if err := g.db.QueryRowContext(ctx, `SELECT state FROM staff_clarification WHERE token_id = ?`, refID).Scan(&state); err == nil {
			return state == staff.ClarificationStatePending
		}
		return true
	case appdevice.PushEventIncomingCall:
		var state string
		if err := g.db.QueryRowContext(ctx, `SELECT state FROM telephony_call WHERE id = ?`, refID).Scan(&state); err == nil {
			return state == "dialing" || state == "ringing"
		}
		return true
	default:
		return false
	}
}

type appPushForegroundTracker struct {
	appServerRef *atomic.Pointer[appchannel.Server]
}

func (t *appPushForegroundTracker) IsDeviceForeground(deviceID string) bool {
	if t == nil || t.appServerRef == nil {
		return false
	}
	srv := t.appServerRef.Load()
	if srv == nil || srv.Handler() == nil {
		return false
	}
	return srv.Handler().IsDeviceForeground(deviceID)
}

type appPushEventObserver struct {
	appServerRef *atomic.Pointer[appchannel.Server]
}

func (o *appPushEventObserver) OnPushStateChanged(ownerID, deviceID, state, provider string) {
	if o == nil || o.appServerRef == nil {
		return
	}
	srv := o.appServerRef.Load()
	if srv == nil || srv.Handler() == nil {
		return
	}
	srv.Handler().PublishDevicePushChanged(ownerID, deviceID, state, provider)
}

func (o *appPushEventObserver) OnPushTestResult(ownerID, deviceID, deliveryID, result string, afterMS int64) {
	if o == nil || o.appServerRef == nil {
		return
	}
	srv := o.appServerRef.Load()
	if srv == nil || srv.Handler() == nil {
		return
	}
	srv.Handler().PublishPushTestResult(ownerID, deviceID, deliveryID, result, afterMS)
}

const (
	teamRecentWindow    = 24 * time.Hour
	maxTeamFocusEntries = 512
	maxTeamPushEntries  = 1024
	maxTeamTaskPreview  = 280
)

type appTeamService struct {
	db            *sql.DB
	sessions      turnstore.SessionService
	turnStore     *turnstore.TurnStore
	childMod      *child.Module
	staffMod      *staff.Module
	registry      *auraagent.Registry
	ledger        *usage.Ledger
	approvalCards durable.ApprovalCardStore
	vault         *secret.Vault
	clock         func() time.Time

	focusMu    sync.Mutex
	focusTools map[string]string
}

func newAppTeamService(
	db *sql.DB,
	childMod *child.Module,
	staffMod *staff.Module,
	registry *auraagent.Registry,
	ledger *usage.Ledger,
	approvalCards durable.ApprovalCardStore,
	vault *secret.Vault,
	clock func() time.Time,
) *appTeamService {
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	var sessions turnstore.SessionService
	var ts *turnstore.TurnStore
	if db != nil {
		sessions = turnstore.NewSessionService(db)
		ts = turnstore.NewTurnStore(db)
	}
	return &appTeamService{
		db:            db,
		sessions:      sessions,
		turnStore:     ts,
		childMod:      childMod,
		staffMod:      staffMod,
		registry:      registry,
		ledger:        ledger,
		approvalCards: approvalCards,
		vault:         vault,
		clock:         clock,
		focusTools:    make(map[string]string),
	}
}

func (s *appTeamService) setFocusTool(childID, focusTool string, isTerminal bool) {
	if s == nil || strings.TrimSpace(childID) == "" {
		return
	}
	cid := strings.TrimSpace(childID)
	s.focusMu.Lock()
	defer s.focusMu.Unlock()
	if s.focusTools == nil {
		s.focusTools = make(map[string]string)
	}
	if isTerminal {
		delete(s.focusTools, cid)
		return
	}
	if strings.TrimSpace(focusTool) != "" {
		if len(s.focusTools) >= maxTeamFocusEntries {
			clear(s.focusTools)
		}
		s.focusTools[cid] = strings.TrimSpace(focusTool)
	}
}

func (s *appTeamService) focusToolFor(childID string) string {
	if s == nil || strings.TrimSpace(childID) == "" {
		return ""
	}
	s.focusMu.Lock()
	defer s.focusMu.Unlock()
	return s.focusTools[strings.TrimSpace(childID)]
}

func (s *appTeamService) sessionMeta(ctx context.Context, sessionID string) (ownerID, title string) {
	if s == nil || s.sessions == nil || strings.TrimSpace(sessionID) == "" {
		return "", ""
	}
	sess, err := s.sessions.Get(ctx, strings.TrimSpace(sessionID))
	if err != nil {
		return "", ""
	}
	return strings.TrimSpace(sess.OwnerID), s.redact(sess.Title)
}

func (s *appTeamService) redact(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ""
	}
	var vault *secret.Vault
	if s != nil {
		vault = s.vault
	}
	out := secret.RedactSensitive(trimmed, vault)
	var screen secret.Screen
	if vault != nil {
		screen = vault
	}
	if _, matched := secret.MatchSensitive(out, screen); matched {
		return "[REDACTED]"
	}
	return out
}

func truncateTeamRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxRunes])
}

func (s *appTeamService) personaRef(agentID string) appchannel.TeamPersonaRef {
	id := strings.TrimSpace(agentID)
	name := id
	isBuiltin := false
	if s != nil && s.registry != nil && id != "" {
		if def, ok := s.registry.Lookup(id); ok {
			if strings.TrimSpace(def.Name) != "" {
				name = strings.TrimSpace(def.Name)
			}
			isBuiltin = def.IsBuiltin
		}
	}
	return appchannel.TeamPersonaRef{
		ID:        id,
		Name:      name,
		IsBuiltin: isBuiltin,
	}
}

func isRetryableTeamError(errCode, taskState string) bool {
	if taskState == staff.TaskStateCancelled || taskState == staff.TaskStateSkipped {
		return true
	}
	switch strings.TrimSpace(errCode) {
	case "provider_rate_limited", "provider_error", "model_unavailable", "deadline_exceeded", "interrupted", "group_budget_exceeded":
		return true
	default:
		return taskState == staff.TaskStateFailed
	}
}

func (s *appTeamService) teamTaskChanges(ctx context.Context, run *child.Run) appchannel.TeamTaskChanges {
	if run == nil || strings.TrimSpace(run.WorktreeBranch) == "" {
		return appchannel.TeamTaskChanges{State: "none"}
	}
	branch := strings.TrimSpace(run.WorktreeBranch)
	switch strings.TrimSpace(run.HarvestState) {
	case "merged":
		return appchannel.TeamTaskChanges{State: "merged", Branch: branch, Files: 0}
	case "discarded", "cleaned":
		return appchannel.TeamTaskChanges{State: "discarded", Branch: branch, Files: 0}
	}
	if strings.TrimSpace(run.WorkspaceRoot) == "" {
		return appchannel.TeamTaskChanges{State: "none", Branch: branch}
	}
	inspected, err := workspace.InspectWorktree(ctx, run.WorkspaceRoot, run.WorktreeBaseCommit)
	if err != nil {
		return appchannel.TeamTaskChanges{State: "none", Branch: branch}
	}
	files := len(inspected.ChangedFiles)
	if inspected.CommitsAhead > 0 || inspected.Dirty || files > 0 {
		return appchannel.TeamTaskChanges{State: "ready", Branch: branch, Files: files}
	}
	return appchannel.TeamTaskChanges{State: "none", Branch: branch, Files: 0}
}

func (s *appTeamService) pendingApprovalForSession(ctx context.Context, childSessionID string) *appchannel.TeamTaskApproval {
	if s == nil || s.approvalCards == nil || strings.TrimSpace(childSessionID) == "" {
		return nil
	}
	cards, err := s.approvalCards.ListOpenCards(ctx, strings.TrimSpace(childSessionID), 1)
	if err != nil || len(cards) == 0 {
		return nil
	}
	card := &cards[0]
	summary := plainToolLabelForPush(card.ToolName)
	if card.AskJSON != "" {
		var parsed struct {
			Title string `json:"title"`
		}
		if json.Unmarshal([]byte(card.AskJSON), &parsed) == nil && strings.TrimSpace(parsed.Title) != "" {
			summary = strings.TrimSpace(parsed.Title)
		}
	}
	return &appchannel.TeamTaskApproval{
		TokenID: card.TokenID,
		Summary: s.redact(summary),
	}
}

func (s *appTeamService) buildTeamTaskFromRecord(
	ctx context.Context,
	t *staff.GroupTaskRecord,
	run *child.Run,
	clarByChild map[string]staff.ClarificationRecord,
) appchannel.TeamTask {
	after := t.AfterPositions()
	if after == nil {
		after = []int{}
	}
	var startedAt *time.Time
	var completedAt *time.Time
	var costMicros int64
	var preview string
	var errView *appchannel.TeamTaskError
	isPrivate := t.Private
	focusTool := ""
	changes := appchannel.TeamTaskChanges{State: "none"}
	var approvalView *appchannel.TeamTaskApproval

	if run != nil {
		if run.Private {
			isPrivate = true
		}
		if !run.CreatedAt.IsZero() {
			ts := run.CreatedAt.UTC()
			startedAt = &ts
		}
		if !run.CompletedAt.IsZero() {
			ts := run.CompletedAt.UTC()
			completedAt = &ts
		}
		costMicros = run.CostMicros
		preview = truncateTeamRunes(s.redact(run.ResultOutput), maxTeamTaskPreview)
		if t.State == staff.TaskStateStarting || t.State == staff.TaskStateRunning || run.State == child.StatusRunning {
			focusTool = s.focusToolFor(run.ID)
		}
		changes = s.teamTaskChanges(ctx, run)
		approvalView = s.pendingApprovalForSession(ctx, run.ChildSessionID)
	} else if !t.ClaimedAt.IsZero() {
		ts := t.ClaimedAt.UTC()
		startedAt = &ts
	}

	errCode := strings.TrimSpace(t.ErrorCode)
	if errCode == "" && run != nil {
		errCode = strings.TrimSpace(run.ErrorCode)
	}
	if errCode != "" || t.State == staff.TaskStateFailed {
		msg := ""
		if run != nil && strings.TrimSpace(run.ErrorMessage) != "" {
			msg = firstSentenceOfText(s.redact(run.ErrorMessage))
		}
		if msg == "" && errCode != "" {
			msg = staff.FixedErrorSentence(errCode)
		}
		if msg == "" {
			msg = "Task failed."
		}
		errView = &appchannel.TeamTaskError{
			Code:      errCode,
			Message:   msg,
			Retryable: isRetryableTeamError(errCode, t.State),
		}
	}

	var questionView *appchannel.TeamTaskQuestion
	if strings.TrimSpace(t.ChildID) != "" {
		if clar, ok := clarByChild[t.ChildID]; ok {
			questionView = &appchannel.TeamTaskQuestion{
				TokenID:   clar.TokenID,
				Text:      s.redact(clar.Question),
				ExpiresAt: clar.ExpiresAt.UTC(),
			}
		}
	}

	return appchannel.TeamTask{
		Position:    t.Position,
		Title:       s.redact(t.Title),
		State:       t.State,
		Attempt:     max(t.Attempt, 1),
		After:       after,
		Persona:     s.personaRef(t.AgentID),
		ChildID:     t.ChildID,
		FocusTool:   focusTool,
		StartedAt:   startedAt,
		CompletedAt: completedAt,
		CostMicros:  costMicros,
		Private:     isPrivate,
		StaleInput:  t.StaleInput,
		Preview:     preview,
		Error:       errView,
		Changes:     changes,
		Question:    questionView,
		Approval:    approvalView,
	}
}

func (s *appTeamService) buildTeamGroup(ctx context.Context, g *staff.GroupRecord, sessionTitle string) (appchannel.TeamGroup, error) {
	tasks, err := s.staffMod.Store().ListGroupTasks(ctx, g.ID)
	if err != nil {
		return appchannel.TeamGroup{}, err
	}
	childIDs := make([]string, 0, len(tasks))
	for i := range tasks {
		if strings.TrimSpace(tasks[i].ChildID) != "" {
			childIDs = append(childIDs, tasks[i].ChildID)
		}
	}
	clarByChild := make(map[string]staff.ClarificationRecord)
	if len(childIDs) > 0 {
		if clars, cErr := s.staffMod.Store().ListPendingByChildIDs(ctx, childIDs); cErr == nil {
			for i := range clars {
				clarByChild[clars[i].ChildID] = clars[i]
			}
		}
	}

	queued := g.State == staff.GroupStateWorking || g.State == staff.GroupStateChecking
	needsYou := g.State == staff.GroupStatePausedLimit
	if g.CheckState == staff.CheckStateStarting || g.CheckState == staff.CheckStateRunning {
		queued = false
	}

	counts := appchannel.TeamGroupCounts{Total: len(tasks)}
	teamTasks := make([]appchannel.TeamTask, 0, len(tasks))
	for i := range tasks {
		t := &tasks[i]
		if t.State == staff.TaskStateStarting || t.State == staff.TaskStateRunning {
			queued = false
		}
		switch t.State {
		case staff.TaskStateDone:
			counts.Done++
		case staff.TaskStateFailed:
			counts.Failed++
		}
		var runPtr *child.Run
		if strings.TrimSpace(t.ChildID) != "" && s.childMod != nil && s.childMod.Store() != nil {
			if run, found, rErr := s.childMod.Store().GetRun(ctx, t.ChildID); rErr == nil && found {
				runCopy := run
				runPtr = &runCopy
			}
		}
		tt := s.buildTeamTaskFromRecord(ctx, t, runPtr, clarByChild)
		if tt.Question != nil || tt.Approval != nil {
			needsYou = true
		}
		teamTasks = append(teamTasks, tt)
	}

	var spentMicros int64
	costKnown := true
	if s.ledger != nil {
		if st, sErr := s.ledger.GroupStatus(ctx, staff.GroupUsageKey(g.ID)); sErr == nil && st != nil {
			spentMicros = st.UsedMicros()
		}
		if known, kErr := s.ledger.GroupCostKnown(ctx, staff.GroupUsageKey(g.ID)); kErr == nil {
			costKnown = known
		}
	}

	checkState := g.CheckState
	switch checkState {
	case staff.CheckStateDue, staff.CheckStateStarting:
		checkState = staff.CheckStateRunning
	case "":
		checkState = staff.CheckStateNone
	}
	checkView := appchannel.TeamCheck{
		State:    checkState,
		Findings: []appchannel.TeamCheckFinding{},
	}
	if strings.TrimSpace(g.CheckJSON) != "" {
		var verdict staff.CheckVerdict
		if json.Unmarshal([]byte(g.CheckJSON), &verdict) == nil {
			checkView.Summary = s.redact(verdict.Summary)
			for i := range verdict.Findings {
				f := &verdict.Findings[i]
				checkView.Findings = append(checkView.Findings, appchannel.TeamCheckFinding{
					Severity:   f.Severity,
					Location:   s.redact(f.Location),
					Issue:      s.redact(f.Issue),
					Suggestion: s.redact(f.Suggestion),
				})
			}
		}
	}

	var completedAt *time.Time
	if !g.CompletedAt.IsZero() {
		ts := g.CompletedAt.UTC()
		completedAt = &ts
	}
	return appchannel.TeamGroup{
		ID:            g.ID,
		SessionID:     g.SessionID,
		SessionTitle:  sessionTitle,
		Title:         s.redact(g.Title),
		State:         g.State,
		Round:         max(g.Round, 1),
		Queued:        queued,
		NeedsYou:      needsYou,
		Tainted:       g.Tainted,
		Counts:        counts,
		SpentMicros:   spentMicros,
		MaxCostMicros: g.MaxCostMicros,
		CostKnown:     costKnown,
		Tasks:         teamTasks,
		Check:         checkView,
		CreatedAt:     g.CreatedAt.UTC(),
		UpdatedAt:     g.UpdatedAt.UTC(),
		CompletedAt:   completedAt,
	}, nil
}

func mapUngroupedChildStates(childState string) (groupState, taskState string, queued bool) {
	switch childState {
	case child.StatusQueued:
		return staff.GroupStateWorking, staff.TaskStateWaiting, true
	case child.StatusRunning:
		return staff.GroupStateWorking, staff.TaskStateRunning, false
	case child.StatusSucceeded:
		return staff.GroupStateDone, staff.TaskStateDone, false
	case child.StatusCancelled:
		return staff.GroupStateCancelled, staff.TaskStateCancelled, false
	default:
		return staff.GroupStateFailed, staff.TaskStateFailed, false
	}
}

func (s *appTeamService) buildTeamGroupFromUngroupedChild(ctx context.Context, run *child.Run, sessionID, sessionTitle string) appchannel.TeamGroup {
	groupState, taskState, queued := mapUngroupedChildStates(run.State)
	var clarByChild map[string]staff.ClarificationRecord
	if s.staffMod != nil && s.staffMod.Store() != nil {
		if clars, err := s.staffMod.Store().ListPendingByChildIDs(ctx, []string{run.ID}); err == nil && len(clars) > 0 {
			clarByChild = map[string]staff.ClarificationRecord{clars[0].ChildID: clars[0]}
		}
	}
	title := s.redact(run.TaskSummary)
	pRef := s.personaRef(run.AgentID)
	if title == "" {
		title = cmp.Or(pRef.Name, "Background task")
	}
	syntheticTask := staff.GroupTaskRecord{
		Position:  1,
		Title:     title,
		AgentID:   run.AgentID,
		State:     taskState,
		Attempt:   max(run.Generation, 1),
		ChildID:   run.ID,
		Private:   run.Private,
		ErrorCode: run.ErrorCode,
		CreatedAt: run.CreatedAt,
		UpdatedAt: run.UpdatedAt,
	}
	tt := s.buildTeamTaskFromRecord(ctx, &syntheticTask, run, clarByChild)
	needsYou := tt.Question != nil || tt.Approval != nil
	counts := appchannel.TeamGroupCounts{Total: 1}
	switch taskState {
	case staff.TaskStateDone:
		counts.Done = 1
	case staff.TaskStateFailed:
		counts.Failed = 1
	}
	costKnown := true
	if s.ledger != nil && strings.TrimSpace(run.ResultModel) != "" {
		costKnown = s.ledger.ModelHasPrice(run.ResultModel)
	}
	var completedAt *time.Time
	if !run.CompletedAt.IsZero() {
		ts := run.CompletedAt.UTC()
		completedAt = &ts
	}
	return appchannel.TeamGroup{
		ID:            "child:" + run.ID,
		SessionID:     sessionID,
		SessionTitle:  sessionTitle,
		Title:         title,
		State:         groupState,
		Round:         max(run.Generation, 1),
		Queued:        queued,
		NeedsYou:      needsYou,
		Tainted:       run.ParentTainted,
		Counts:        counts,
		SpentMicros:   run.CostMicros,
		MaxCostMicros: 0,
		CostKnown:     costKnown,
		Tasks:         []appchannel.TeamTask{tt},
		Check: appchannel.TeamCheck{
			State:    staff.CheckStateNone,
			Findings: []appchannel.TeamCheckFinding{},
		},
		CreatedAt:   run.CreatedAt.UTC(),
		UpdatedAt:   run.UpdatedAt.UTC(),
		CompletedAt: completedAt,
	}
}

func (s *appTeamService) isUngroupedChild(ctx context.Context, run *child.Run) bool {
	if run == nil || run.GroupBound {
		return false
	}
	if s.staffMod != nil && s.staffMod.Store() != nil {
		if _, inGroup, err := s.staffMod.Store().GetGroupChild(ctx, run.ID); err == nil && inGroup {
			return false
		}
	}
	return true
}

func teamGroupMatchesView(view string, settled bool, updatedAt time.Time, completedAt *time.Time, cutoff time.Time) bool {
	switch view {
	case "active":
		return !settled
	case "recent":
		if !settled {
			return false
		}
		ts := updatedAt
		if completedAt != nil && !completedAt.IsZero() {
			ts = *completedAt
		}
		return !ts.Before(cutoff)
	default:
		return true
	}
}

func (s *appTeamService) ListGroups(ctx context.Context, filter *appchannel.TeamGroupFilter) ([]appchannel.TeamGroup, error) {
	if s == nil || s.childMod == nil || s.childMod.Store() == nil {
		return nil, staff.Errorf(staff.ErrorCodeUnavailable, "team service is unavailable")
	}
	if filter == nil {
		return []appchannel.TeamGroup{}, nil
	}
	ownerID := strings.TrimSpace(filter.OwnerID)
	if ownerID == "" {
		return []appchannel.TeamGroup{}, nil
	}
	view := strings.ToLower(strings.TrimSpace(filter.View))
	if view == "" {
		view = "active"
	}
	limit := filter.Limit
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	sessionFilter := strings.TrimSpace(filter.SessionID)
	cutoff := s.clock().UTC().Add(-teamRecentWindow)
	out := make([]appchannel.TeamGroup, 0)

	if s.staffMod != nil && s.staffMod.Store() != nil {
		var groups []staff.GroupRecord
		var err error
		if view == "active" && sessionFilter == "" {
			groups, err = s.staffMod.Store().ListOpenGroups(ctx, 256)
		} else {
			groups, err = s.staffMod.Store().ListGroups(ctx, sessionFilter, "", 256)
		}
		if err != nil {
			return nil, err
		}
		for i := range groups {
			g := &groups[i]
			if sessionFilter != "" && g.SessionID != sessionFilter {
				continue
			}
			sessOwner, sessTitle := s.sessionMeta(ctx, g.SessionID)
			if sessOwner != ownerID {
				continue
			}
			var completedPtr *time.Time
			if !g.CompletedAt.IsZero() {
				ts := g.CompletedAt.UTC()
				completedPtr = &ts
			}
			if !teamGroupMatchesView(view, staff.IsSettledGroupState(g.State), g.UpdatedAt, completedPtr, cutoff) {
				continue
			}
			built, bErr := s.buildTeamGroup(ctx, g, sessTitle)
			if bErr != nil {
				return nil, bErr
			}
			out = append(out, built)
		}
	}

	var runs []child.Run
	var rErr error
	if sessionFilter != "" {
		runs, rErr = s.childMod.Store().ListByParentSession(ctx, sessionFilter, "", 256)
	} else {
		runs, rErr = s.childMod.Store().List(ctx, "", 256)
	}
	if rErr != nil {
		return nil, rErr
	}
	for i := range runs {
		run := &runs[i]
		if !s.isUngroupedChild(ctx, run) {
			continue
		}
		targetSession := strings.TrimSpace(run.ParentSessionID)
		if targetSession == "" {
			targetSession = strings.TrimSpace(run.ChildSessionID)
		}
		if sessionFilter != "" && run.ParentSessionID != sessionFilter && run.ChildSessionID != sessionFilter {
			continue
		}
		sessOwner, sessTitle := s.sessionMeta(ctx, targetSession)
		if sessOwner != ownerID {
			continue
		}
		var completedPtr *time.Time
		if !run.CompletedAt.IsZero() {
			ts := run.CompletedAt.UTC()
			completedPtr = &ts
		}
		if !teamGroupMatchesView(view, isTerminalChildRunState(run.State), run.UpdatedAt, completedPtr, cutoff) {
			continue
		}
		out = append(out, s.buildTeamGroupFromUngroupedChild(ctx, run, targetSession, sessTitle))
	}

	slices.SortStableFunc(out, func(a, b appchannel.TeamGroup) int {
		if a.UpdatedAt.After(b.UpdatedAt) {
			return -1
		}
		if b.UpdatedAt.After(a.UpdatedAt) {
			return 1
		}
		return strings.Compare(b.ID, a.ID)
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *appTeamService) GetGroup(ctx context.Context, ownerID, groupID string) (appchannel.TeamGroup, bool, error) {
	if s == nil || s.childMod == nil || s.childMod.Store() == nil {
		return appchannel.TeamGroup{}, false, staff.Errorf(staff.ErrorCodeUnavailable, "team service is unavailable")
	}
	trimmedOwner := strings.TrimSpace(ownerID)
	trimmedID := strings.TrimSpace(groupID)
	if trimmedOwner == "" || trimmedID == "" {
		return appchannel.TeamGroup{}, false, nil
	}
	if childID, isChild := strings.CutPrefix(trimmedID, "child:"); isChild {
		run, found, err := s.childMod.Store().GetRun(ctx, childID)
		if err != nil || !found || !s.isUngroupedChild(ctx, &run) {
			return appchannel.TeamGroup{}, false, err
		}
		targetSession := strings.TrimSpace(run.ParentSessionID)
		if targetSession == "" {
			targetSession = strings.TrimSpace(run.ChildSessionID)
		}
		sessOwner, sessTitle := s.sessionMeta(ctx, targetSession)
		if sessOwner != trimmedOwner {
			return appchannel.TeamGroup{}, false, nil
		}
		return s.buildTeamGroupFromUngroupedChild(ctx, &run, targetSession, sessTitle), true, nil
	}
	if s.staffMod == nil || s.staffMod.Store() == nil {
		return appchannel.TeamGroup{}, false, nil
	}
	g, found, err := s.staffMod.Store().GetGroup(ctx, trimmedID)
	if err != nil || !found {
		return appchannel.TeamGroup{}, false, err
	}
	sessOwner, sessTitle := s.sessionMeta(ctx, g.SessionID)
	if sessOwner != trimmedOwner {
		return appchannel.TeamGroup{}, false, nil
	}
	built, err := s.buildTeamGroup(ctx, &g, sessTitle)
	if err != nil {
		return appchannel.TeamGroup{}, false, err
	}
	return built, true, nil
}

func (s *appTeamService) childTraceEvents(ctx context.Context, childSessionID string, limit int) []appchannel.ActivityTraceEvent {
	traceEvents := []appchannel.ActivityTraceEvent{}
	if s.sessions == nil || strings.TrimSpace(childSessionID) == "" {
		return traceEvents
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var afterSeq uint64
	if s.turnStore != nil {
		if latestSeq, seqErr := s.turnStore.LatestSessionSequence(ctx, childSessionID); seqErr == nil && latestSeq > uint64(limit) {
			afterSeq = latestSeq - uint64(limit)
		}
	}
	rawEvents, evErr := s.sessions.ListEvents(ctx, childSessionID, afterSeq, limit)
	if evErr != nil {
		return traceEvents
	}
	summarizer := &appActivityService{vault: s.vault}
	traceEvents = make([]appchannel.ActivityTraceEvent, 0, len(rawEvents))
	for i := range rawEvents {
		traceEvents = append(traceEvents, summarizer.summarizeTraceEvent(&rawEvents[i]))
	}
	return traceEvents
}

func (s *appTeamService) GetTaskDetail(ctx context.Context, ownerID, childID string, limit int) (appchannel.TeamTaskDetailResponse, bool, error) {
	if s == nil || s.childMod == nil || s.childMod.Store() == nil {
		return appchannel.TeamTaskDetailResponse{}, false, staff.Errorf(staff.ErrorCodeUnavailable, "team service is unavailable")
	}
	trimmedOwner := strings.TrimSpace(ownerID)
	trimmedChild := strings.TrimSpace(childID)
	if trimmedOwner == "" || trimmedChild == "" {
		return appchannel.TeamTaskDetailResponse{}, false, nil
	}
	run, found, err := s.childMod.Store().GetRun(ctx, trimmedChild)
	if err != nil || !found {
		return appchannel.TeamTaskDetailResponse{}, false, err
	}
	targetSession := strings.TrimSpace(run.ParentSessionID)
	if targetSession == "" {
		targetSession = strings.TrimSpace(run.ChildSessionID)
	}
	sessOwner, sessTitle := s.sessionMeta(ctx, targetSession)
	if sessOwner != trimmedOwner {
		return appchannel.TeamTaskDetailResponse{}, false, nil
	}

	if s.staffMod != nil && s.staffMod.Store() != nil {
		if gc, inGroup, gcErr := s.staffMod.Store().GetGroupChild(ctx, trimmedChild); gcErr == nil && inGroup {
			g, gFound, gErr := s.staffMod.Store().GetGroup(ctx, gc.GroupID)
			if gErr == nil && gFound {
				if gOwner, gTitle := s.sessionMeta(ctx, g.SessionID); gOwner != trimmedOwner {
					return appchannel.TeamTaskDetailResponse{}, false, nil
				} else {
					sessTitle = gTitle
				}
				built, bErr := s.buildTeamGroup(ctx, &g, sessTitle)
				if bErr != nil {
					return appchannel.TeamTaskDetailResponse{}, false, bErr
				}
				var matchedTask appchannel.TeamTask
				matched := false
				for i := range built.Tasks {
					if built.Tasks[i].ChildID == trimmedChild || (gc.HasPosition && built.Tasks[i].Position == gc.Position) {
						matchedTask = built.Tasks[i]
						matched = true
						break
					}
				}
				asked := s.redact(run.TaskSummary)
				if gc.HasPosition {
					if tasks, tErr := s.staffMod.Store().ListGroupTasks(ctx, g.ID); tErr == nil {
						for i := range tasks {
							if tasks[i].Position == gc.Position {
								if storedReq, dErr := tasks[i].DecodeRequest(); dErr == nil && strings.TrimSpace(storedReq.Prompt) != "" {
									asked = s.redact(storedReq.Prompt)
								}
								if !matched {
									matchedTask = s.buildTeamTaskFromRecord(ctx, &tasks[i], &run, nil)
									matched = true
								}
								break
							}
						}
					}
				}
				if !matched {
					synth := s.buildTeamGroupFromUngroupedChild(ctx, &run, g.SessionID, sessTitle)
					matchedTask = synth.Tasks[0]
				}
				return appchannel.TeamTaskDetailResponse{
					GroupID: g.ID,
					Task:    matchedTask,
					Asked:   asked,
					Output:  s.redact(run.ResultOutput),
					Events:  s.childTraceEvents(ctx, run.ChildSessionID, limit),
				}, true, nil
			}
		}
	}

	if !s.isUngroupedChild(ctx, &run) {
		return appchannel.TeamTaskDetailResponse{}, false, nil
	}
	grp := s.buildTeamGroupFromUngroupedChild(ctx, &run, targetSession, sessTitle)
	return appchannel.TeamTaskDetailResponse{
		GroupID: grp.ID,
		Task:    grp.Tasks[0],
		Asked:   s.redact(run.TaskSummary),
		Output:  s.redact(run.ResultOutput),
		Events:  s.childTraceEvents(ctx, run.ChildSessionID, limit),
	}, true, nil
}

func (s *appTeamService) SessionCounts(ctx context.Context, ownerID string, sessionIDs []string) (map[string]appchannel.SessionTeamCounts, error) {
	result := make(map[string]appchannel.SessionTeamCounts, len(sessionIDs))
	if s == nil || len(sessionIDs) == 0 || strings.TrimSpace(ownerID) == "" {
		return result, nil
	}
	wanted := make(map[string]struct{}, len(sessionIDs))
	for _, sid := range sessionIDs {
		if trimmed := strings.TrimSpace(sid); trimmed != "" {
			wanted[trimmed] = struct{}{}
		}
	}
	if len(wanted) == 0 {
		return result, nil
	}
	active, err := s.ListGroups(ctx, &appchannel.TeamGroupFilter{
		OwnerID: ownerID,
		View:    "active",
		Limit:   100,
	})
	if err != nil {
		return nil, err
	}
	for i := range active {
		g := &active[i]
		if _, ok := wanted[g.SessionID]; !ok {
			continue
		}
		cur := result[g.SessionID]
		if g.State == staff.GroupStateWorking || g.State == staff.GroupStateChecking {
			cur.Working++
		}
		if g.NeedsYou {
			cur.NeedsYou++
		}
		result[g.SessionID] = cur
	}
	return result, nil
}

type httpTeamServiceAdapter struct {
	teamSvc  *appTeamService
	staffMod *staff.Module
	childMod *child.Module
}

func newHTTPTeamServiceAdapter(teamSvc *appTeamService, staffMod *staff.Module, childMod *child.Module) *httpTeamServiceAdapter {
	if teamSvc == nil {
		return nil
	}
	return &httpTeamServiceAdapter{
		teamSvc:  teamSvc,
		staffMod: staffMod,
		childMod: childMod,
	}
}

func (a *httpTeamServiceAdapter) ListGroups(ctx context.Context, filter *httpchat.TeamGroupFilter) ([]json.RawMessage, error) {
	if a == nil || a.teamSvc == nil {
		return nil, staff.Errorf(staff.ErrorCodeUnavailable, "team service is unavailable")
	}
	var f *appchannel.TeamGroupFilter
	if filter != nil {
		f = &appchannel.TeamGroupFilter{
			OwnerID:   filter.OwnerID,
			SessionID: filter.SessionID,
			View:      filter.View,
			Limit:     filter.Limit,
		}
	}
	groups, err := a.teamSvc.ListGroups(ctx, f)
	if err != nil {
		return nil, err
	}
	out := make([]json.RawMessage, 0, len(groups))
	for i := range groups {
		raw, mErr := json.Marshal(groups[i])
		if mErr != nil {
			return nil, mErr
		}
		out = append(out, raw)
	}
	return out, nil
}

func (a *httpTeamServiceAdapter) GetGroup(ctx context.Context, ownerID, groupID string) (json.RawMessage, bool, error) {
	if a == nil || a.teamSvc == nil {
		return nil, false, staff.Errorf(staff.ErrorCodeUnavailable, "team service is unavailable")
	}
	group, found, err := a.teamSvc.GetGroup(ctx, ownerID, groupID)
	if err != nil || !found {
		return nil, false, err
	}
	raw, err := json.Marshal(group)
	if err != nil {
		return nil, false, err
	}
	return raw, true, nil
}

func (a *httpTeamServiceAdapter) SubscribeGroup(groupID string, fn func(payload json.RawMessage, settled bool)) (unsubscribe func()) {
	if a == nil || a.teamSvc == nil || fn == nil || strings.TrimSpace(groupID) == "" {
		return func() {}
	}
	targetID := strings.TrimSpace(groupID)
	emit := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		group, found, err := a.teamSvc.GetGroup(ctx, principal.OwnerID, targetID)
		if err != nil || !found {
			return
		}
		raw, mErr := json.Marshal(group)
		if mErr != nil {
			return
		}
		fn(raw, staff.IsSettledGroupState(group.State))
	}
	var unsubs []func()
	if childID, isChild := strings.CutPrefix(targetID, "child:"); isChild {
		if a.childMod != nil && a.childMod.ActivityBus() != nil {
			unsubs = append(unsubs, a.childMod.ActivityBus().Subscribe(func(ev child.ActivityEvent) {
				if ev.ChildID == childID {
					emit()
				}
			}))
		}
	} else {
		if a.staffMod != nil && a.staffMod.GroupBus() != nil {
			unsubs = append(unsubs, a.staffMod.GroupBus().Subscribe(func(id string) {
				if id == targetID {
					emit()
				}
			}))
		}
		if a.childMod != nil && a.childMod.ActivityBus() != nil {
			unsubs = append(unsubs, a.childMod.ActivityBus().Subscribe(func(ev child.ActivityEvent) {
				if a.staffMod == nil || a.staffMod.Store() == nil || strings.TrimSpace(ev.ChildID) == "" {
					return
				}
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				if gc, ok, err := a.staffMod.Store().GetGroupChild(ctx, ev.ChildID); err == nil && ok && gc.GroupID == targetID {
					emit()
				}
			}))
		}
	}
	if a.staffMod != nil && a.staffMod.Clarifications() != nil && a.staffMod.Clarifications().Bus() != nil {
		unsubs = append(unsubs, a.staffMod.Clarifications().Bus().SubscribeLifecycle(func(rec *staff.ClarificationRecord) {
			if rec == nil || strings.TrimSpace(rec.ChildID) == "" {
				return
			}
			if childID, isChild := strings.CutPrefix(targetID, "child:"); isChild {
				if rec.ChildID == childID {
					emit()
				}
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if gc, ok, err := a.staffMod.Store().GetGroupChild(ctx, rec.ChildID); err == nil && ok && gc.GroupID == targetID {
				emit()
			}
		}))
	}
	return func() {
		for _, u := range unsubs {
			if u != nil {
				u()
			}
		}
	}
}

func (a *httpTeamServiceAdapter) MessageTask(ctx context.Context, req *httpchat.TeamMessageRequest) (httpchat.TeamMessageResult, error) {
	if a == nil || a.teamSvc == nil || a.staffMod == nil || a.staffMod.Service() == nil {
		return httpchat.TeamMessageResult{}, staff.Errorf(staff.ErrorCodeUnavailable, "team messaging is unavailable")
	}
	if req == nil {
		return httpchat.TeamMessageResult{}, staff.Errorf(staff.ErrorCodeInvalidArgument, "message request is required")
	}
	group, found, err := a.teamSvc.GetGroup(ctx, req.OwnerID, req.GroupID)
	if err != nil {
		return httpchat.TeamMessageResult{}, err
	}
	if !found {
		return httpchat.TeamMessageResult{}, staff.Errorf(staff.ErrorCodeGroupNotFound, "group %q not found", req.GroupID)
	}
	belongs := false
	for i := range group.Tasks {
		if group.Tasks[i].ChildID == req.ChildID {
			belongs = true
			break
		}
	}
	if !belongs {
		return httpchat.TeamMessageResult{}, staff.Errorf(staff.ErrorCodeNotFound, "child %q not found in group %q", req.ChildID, req.GroupID)
	}
	resp, err := a.staffMod.Service().Message(ctx, &staff.MessageRequest{
		PrincipalClass:       principal.ClassOwner,
		OwnerID:              req.OwnerID,
		IsAgent:              false,
		ParentSessionID:      group.SessionID,
		RequireParentSession: true,
		ChildID:              req.ChildID,
		Message:              req.Message,
		Interrupt:            req.Interrupt,
		Background:           true,
	})
	if err != nil {
		return httpchat.TeamMessageResult{}, err
	}
	return httpchat.TeamMessageResult{
		GroupID:       cmp.Or(resp.GroupID, group.ID),
		Round:         resp.Round,
		ChildID:       resp.ChildID,
		State:         resp.State,
		DeliveredMode: resp.DeliveredMode,
	}, nil
}

func (a *httpTeamServiceAdapter) CancelGroup(ctx context.Context, ownerID, groupID string) (httpchat.TeamCancelResult, error) {
	if a == nil || a.teamSvc == nil {
		return httpchat.TeamCancelResult{}, staff.Errorf(staff.ErrorCodeUnavailable, "team cancellation is unavailable")
	}
	group, found, err := a.teamSvc.GetGroup(ctx, ownerID, groupID)
	if err != nil {
		return httpchat.TeamCancelResult{}, err
	}
	if !found {
		return httpchat.TeamCancelResult{}, staff.Errorf(staff.ErrorCodeGroupNotFound, "group %q not found", groupID)
	}
	if childID, isChild := strings.CutPrefix(group.ID, "child:"); isChild {
		if a.staffMod == nil || a.staffMod.Service() == nil {
			return httpchat.TeamCancelResult{}, staff.Errorf(staff.ErrorCodeUnavailable, "team cancellation is unavailable")
		}
		targets, cErr := a.staffMod.Service().PrepareCancel(ctx, &staff.CancelRequest{
			ParentSessionID: group.SessionID,
			ChildID:         childID,
		})
		if cErr != nil {
			return httpchat.TeamCancelResult{}, cErr
		}
		_ = a.staffMod.Service().FinalizeCancel(ctx, targets)
		ids := make([]string, 0, len(targets))
		for i := range targets {
			ids = append(ids, targets[i].ChildID)
		}
		return httpchat.TeamCancelResult{GroupID: group.ID, CancelledIDs: ids, State: "cancelled"}, nil
	}
	if a.staffMod == nil || a.staffMod.Service() == nil {
		return httpchat.TeamCancelResult{}, staff.Errorf(staff.ErrorCodeUnavailable, "team cancellation is unavailable")
	}
	targets, err := a.staffMod.Service().PrepareCancel(ctx, &staff.CancelRequest{
		ParentSessionID: group.SessionID,
		GroupID:         group.ID,
	})
	if err != nil {
		return httpchat.TeamCancelResult{}, err
	}
	_ = a.staffMod.Service().FinalizeCancel(ctx, targets)
	ids := make([]string, 0, len(targets))
	for i := range targets {
		ids = append(ids, targets[i].ChildID)
	}
	return httpchat.TeamCancelResult{GroupID: group.ID, CancelledIDs: ids, State: "cancelled"}, nil
}

type appTeamBridge struct {
	svc      *appTeamService
	emitter  *appchannel.ActivityEmitter
	notifier *ownerNotifier

	mu         sync.Mutex
	unsubs     []func()
	sentPushes map[string]struct{}
	closed     bool
}

func newAppTeamBridge(svc *appTeamService, emitter *appchannel.ActivityEmitter, notifier *ownerNotifier) *appTeamBridge {
	b := &appTeamBridge{
		svc:        svc,
		emitter:    emitter,
		notifier:   notifier,
		sentPushes: make(map[string]struct{}),
	}
	if svc == nil {
		return b
	}
	if svc.staffMod != nil && svc.staffMod.GroupBus() != nil {
		b.unsubs = append(b.unsubs, svc.staffMod.GroupBus().Subscribe(func(groupID string) {
			b.emitGroup(groupID, false)
		}))
	}
	if svc.childMod != nil && svc.childMod.ActivityBus() != nil {
		b.unsubs = append(b.unsubs, svc.childMod.ActivityBus().Subscribe(func(ev child.ActivityEvent) {
			if strings.TrimSpace(ev.ChildID) == "" {
				return
			}
			svc.setFocusTool(ev.ChildID, ev.FocusTool, !ev.Progress && isTerminalChildRunState(ev.State))
			b.emitChildGroup(ev.ChildID, !ev.Progress)
		}))
	}
	if svc.staffMod != nil && svc.staffMod.Clarifications() != nil && svc.staffMod.Clarifications().Bus() != nil {
		b.unsubs = append(b.unsubs, svc.staffMod.Clarifications().Bus().SubscribeLifecycle(func(rec *staff.ClarificationRecord) {
			if rec != nil && strings.TrimSpace(rec.ChildID) != "" {
				b.emitChildGroup(rec.ChildID, true)
			}
		}))
	}
	return b
}

func (b *appTeamBridge) OnApprovalCardSession(ctx context.Context, sessionID string) {
	if b == nil || b.svc == nil || b.svc.childMod == nil || b.svc.childMod.Store() == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	run, found, err := b.svc.childMod.Store().GetByChildSession(ctx, strings.TrimSpace(sessionID))
	if err == nil && found && strings.TrimSpace(run.ID) != "" {
		b.emitChildGroupWithCtx(ctx, run.ID, true)
	}
}

func (b *appTeamBridge) Close() {
	if b == nil {
		return
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	unsubs := b.unsubs
	b.unsubs = nil
	b.mu.Unlock()
	for _, u := range unsubs {
		if u != nil {
			u()
		}
	}
}

func (b *appTeamBridge) markPushOnce(key string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return false
	}
	if b.sentPushes == nil {
		b.sentPushes = make(map[string]struct{})
	}
	if _, seen := b.sentPushes[key]; seen {
		return false
	}
	if len(b.sentPushes) >= maxTeamPushEntries {
		clear(b.sentPushes)
	}
	b.sentPushes[key] = struct{}{}
	return true
}

func (b *appTeamBridge) emitChildGroup(childID string, immediate bool) {
	if b == nil || b.svc == nil || strings.TrimSpace(childID) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	b.emitChildGroupWithCtx(ctx, childID, immediate)
}

func (b *appTeamBridge) emitChildGroupWithCtx(ctx context.Context, childID string, immediate bool) {
	if b == nil || b.svc == nil || strings.TrimSpace(childID) == "" {
		return
	}
	if b.svc.staffMod != nil && b.svc.staffMod.Store() != nil {
		if gc, ok, err := b.svc.staffMod.Store().GetGroupChild(ctx, childID); err == nil && ok {
			b.emitGroupWithCtx(ctx, gc.GroupID, immediate)
			return
		}
	}
	if b.svc.childMod != nil && b.svc.childMod.Store() != nil {
		if run, ok, err := b.svc.childMod.Store().GetRun(ctx, childID); err == nil && ok && b.svc.isUngroupedChild(ctx, &run) {
			b.emitGroupWithCtx(ctx, "child:"+run.ID, immediate)
		}
	}
}

func (b *appTeamBridge) emitGroup(groupID string, immediate bool) {
	if b == nil || b.svc == nil || strings.TrimSpace(groupID) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	b.emitGroupWithCtx(ctx, groupID, immediate)
}

func (b *appTeamBridge) emitGroupWithCtx(ctx context.Context, groupID string, immediate bool) {
	if b == nil || b.svc == nil || strings.TrimSpace(groupID) == "" {
		return
	}
	b.mu.Lock()
	closed := b.closed
	b.mu.Unlock()
	if closed {
		return
	}
	group, found, err := b.svc.GetGroup(ctx, principal.OwnerID, groupID)
	if err != nil || !found {
		return
	}
	if b.emitter != nil {
		b.emitter.PublishTeamGroupUpdated(principal.OwnerID, &group, immediate || group.NeedsYou || staff.IsSettledGroupState(group.State))
	}
	if b.notifier == nil || strings.HasPrefix(group.ID, "child:") {
		return
	}
	if group.State == staff.GroupStatePausedLimit {
		pushKey := fmt.Sprintf("%s:%d:paused_limit", group.ID, max(group.Round, 1))
		if b.markPushOnce(pushKey) {
			_ = b.notifier.NotifyTeamGroupPausedAtLimit(ctx, principal.OwnerID, &group)
		}
	}
	if staff.IsSettledGroupState(group.State) {
		hasReadyChanges := false
		for i := range group.Tasks {
			if group.Tasks[i].Changes.State == "ready" {
				hasReadyChanges = true
				break
			}
		}
		if hasReadyChanges {
			pushKey := fmt.Sprintf("%s:%d:changes_ready", group.ID, max(group.Round, 1))
			if b.markPushOnce(pushKey) {
				_ = b.notifier.NotifyTeamGroupChangesReady(ctx, principal.OwnerID, &group)
			}
		}
	}
}

type staffTerminalChecklistSubscriber struct {
	staffMod *staff.Module
	registry *auraagent.Registry
	vault    *secret.Vault
}

func newStaffTerminalChecklistSubscriber(staffMod *staff.Module, registry *auraagent.Registry, vault *secret.Vault) *staffTerminalChecklistSubscriber {
	if staffMod == nil || staffMod.GroupBus() == nil || staffMod.Store() == nil {
		return nil
	}
	return &staffTerminalChecklistSubscriber{
		staffMod: staffMod,
		registry: registry,
		vault:    vault,
	}
}

func (s *staffTerminalChecklistSubscriber) SubscribeChecklist(sessionID string, fn func(terminal.TeamChecklistSnapshot)) (unsubscribe func()) {
	if s == nil || s.staffMod == nil || s.staffMod.GroupBus() == nil || fn == nil || strings.TrimSpace(sessionID) == "" {
		return func() {}
	}
	targetSession := strings.TrimSpace(sessionID)
	emitGroup := func(groupID string) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		g, found, err := s.staffMod.Store().GetGroup(ctx, groupID)
		if err != nil || !found || g.SessionID != targetSession {
			return
		}
		tasks, tErr := s.staffMod.Store().ListGroupTasks(ctx, g.ID)
		if tErr != nil {
			return
		}
		cu := checklistUpdateFromStaffGroup(ctx, &g, tasks, s.staffMod.Store(), s.registry, s.vault)
		steps := make([]terminal.TeamChecklistStep, 0, len(cu.Steps))
		for i := range cu.Steps {
			steps = append(steps, terminal.TeamChecklistStep{
				Title:       cu.Steps[i].Title,
				Status:      cu.Steps[i].Status,
				OwnerWorker: cu.Steps[i].OwnerWorker,
			})
		}
		fn(terminal.TeamChecklistSnapshot{
			SessionID: g.SessionID,
			Title:     cu.Title,
			Focus:     cu.Focus,
			State:     cu.State,
			Steps:     steps,
		})
	}
	return s.staffMod.GroupBus().Subscribe(emitGroup)
}

type staffOwnerClarificationBridge struct {
	staffMod *staff.Module
	registry *auraagent.Registry
	vault    *secret.Vault
	telegram []*telegram.Adapter
	discord  []*discord.Adapter
	terminal *terminal.StaffClarificationBridge

	mu     sync.Mutex
	unsub  func()
	closed bool
}

func newStaffOwnerClarificationBridge(
	staffMod *staff.Module,
	channels []runtimechannelhost.ChannelPort,
	registry *auraagent.Registry,
	vault *secret.Vault,
	termBridge *terminal.StaffClarificationBridge,
) *staffOwnerClarificationBridge {
	b := &staffOwnerClarificationBridge{
		staffMod: staffMod,
		registry: registry,
		vault:    vault,
		terminal: termBridge,
	}
	for _, ch := range channels {
		switch a := ch.(type) {
		case *telegram.Adapter:
			a.BindOwnerQuestions(b)
			b.telegram = append(b.telegram, a)
		case *discord.Adapter:
			a.BindOwnerQuestions(b)
			b.discord = append(b.discord, a)
		case *bridgedPresenceChannel:
			switch inner := a.ChannelPort.(type) {
			case *telegram.Adapter:
				inner.BindOwnerQuestions(b)
				b.telegram = append(b.telegram, inner)
			case *discord.Adapter:
				inner.BindOwnerQuestions(b)
				b.discord = append(b.discord, inner)
			}
		}
	}
	if staffMod != nil && staffMod.Clarifications() != nil && staffMod.Clarifications().Bus() != nil {
		b.unsub = staffMod.Clarifications().Bus().SubscribeLifecycle(b.onLifecycle)
	}
	return b
}

func (b *staffOwnerClarificationBridge) Close() {
	if b == nil {
		return
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	unsub := b.unsub
	b.unsub = nil
	b.mu.Unlock()
	if unsub != nil {
		unsub()
	}
}

func (b *staffOwnerClarificationBridge) AnswerOwnerQuestion(ctx context.Context, tokenID, answer, answeredBy string) error {
	if b == nil || b.staffMod == nil || b.staffMod.Clarifications() == nil {
		return staff.Errorf(staff.ErrorCodeUnavailable, "staff clarification service is unavailable")
	}
	rec, payload, err := b.staffMod.Clarifications().PrepareAnswer(ctx, &staff.AnswerInput{
		TokenID:    strings.TrimSpace(tokenID),
		Answer:     answer,
		AnsweredBy: strings.TrimSpace(answeredBy),
		IsAgent:    false,
	})
	if err != nil {
		return err
	}
	return b.staffMod.Clarifications().DeliverAnswerSignal(ctx, &rec, payload)
}

func (b *staffOwnerClarificationBridge) CancelOwnerQuestion(ctx context.Context, tokenID string) error {
	if b == nil || b.staffMod == nil || b.staffMod.Clarifications() == nil {
		return staff.Errorf(staff.ErrorCodeUnavailable, "staff clarification service is unavailable")
	}
	return b.staffMod.Clarifications().CancelAndSignal(ctx, strings.TrimSpace(tokenID), time.Now().UTC())
}

func (b *staffOwnerClarificationBridge) personaName(agentID string) string {
	id := strings.TrimSpace(agentID)
	if id == "" {
		return "Worker"
	}
	if b != nil && b.registry != nil {
		if def, ok := b.registry.Lookup(id); ok && strings.TrimSpace(def.Name) != "" {
			return strings.TrimSpace(def.Name)
		}
	}
	return id
}

func (b *staffOwnerClarificationBridge) redact(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ""
	}
	var vault *secret.Vault
	if b != nil {
		vault = b.vault
	}
	out := secret.RedactSensitive(trimmed, vault)
	var screen secret.Screen
	if vault != nil {
		screen = vault
	}
	if _, matched := secret.MatchSensitive(out, screen); matched {
		return "[REDACTED]"
	}
	return out
}

func (b *staffOwnerClarificationBridge) onLifecycle(rec *staff.ClarificationRecord) {
	if b == nil || rec == nil || !rec.OwnerOnly || strings.TrimSpace(rec.TokenID) == "" {
		return
	}
	b.mu.Lock()
	closed := b.closed
	b.mu.Unlock()
	if closed {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	prompt := kitclarify.OwnerQuestionPrompt{
		TokenID:          rec.TokenID,
		ChildID:          rec.ChildID,
		ParentSessionID:  rec.ParentSessionID,
		PersonaName:      b.personaName(rec.SpecialistAgentID),
		Question:         b.redact(rec.Question),
		ContextSummary:   b.redact(rec.ContextSummary),
		ReplyContextJSON: rec.ParentReplyContextJSON,
		State:            rec.State,
	}

	channelName, accountName, _ := strings.Cut(strings.TrimSpace(rec.ParentOrigin), ":")
	if channelName == "" {
		switch {
		case strings.HasPrefix(rec.ParentSessionID, "telegram:"):
			channelName = "telegram"
		case strings.HasPrefix(rec.ParentSessionID, "discord:"):
			channelName = "discord"
		case strings.HasPrefix(rec.ParentSessionID, "sess_"):
			channelName = "terminal"
		}
	}
	if accountName == "" {
		if parts := strings.Split(rec.ParentSessionID, ":"); len(parts) >= 2 && (parts[0] == "telegram" || parts[0] == "discord") {
			accountName = parts[1]
		}
	}

	switch channelName {
	case "telegram":
		var target *telegram.Adapter
		for _, a := range b.telegram {
			if accountName != "" && a.AccountName() == accountName {
				target = a
				break
			}
		}
		if target == nil && len(b.telegram) > 0 {
			target = b.telegram[0]
		}
		if target != nil {
			if rec.State == staff.ClarificationStatePending {
				_ = target.OpenOwnerQuestion(ctx, &prompt)
			} else {
				_ = target.CloseOwnerQuestion(ctx, &prompt)
			}
		}
	case "discord":
		var target *discord.Adapter
		for _, a := range b.discord {
			if accountName != "" && a.AccountName() == accountName {
				target = a
				break
			}
		}
		if target == nil && len(b.discord) > 0 {
			target = b.discord[0]
		}
		if target != nil {
			if rec.State == staff.ClarificationStatePending {
				_ = target.OpenOwnerQuestion(ctx, &prompt)
			} else {
				_ = target.CloseOwnerQuestion(ctx, &prompt)
			}
		}
	case "terminal":
		if b.terminal != nil {
			if rec.State == staff.ClarificationStatePending {
				b.terminal.Enqueue(&prompt)
			} else {
				b.terminal.Close(rec.TokenID)
			}
		}
	}
}

type inboxWiringDeps struct {
	db            *sql.DB
	hub           *turn.SessionHub
	approvalCards durable.ApprovalCardStore
	clarifyStore  durable.ClarificationStore
	checkpoints   *workspace.CheckpointManager
	projects      *workspace.ProjectStore
	staffMod      *staff.Module
	clock         func() time.Time
}

type inboxClockAdapter struct {
	fn func() time.Time
}

func (c inboxClockAdapter) Now() time.Time {
	return c.fn().UTC()
}

func (c inboxClockAdapter) Timer(d time.Duration) <-chan time.Time {
	if d <= 0 {
		ch := make(chan time.Time, 1)
		ch <- c.Now()
		return ch
	}
	return time.NewTimer(d).C
}

func groupPausedTime(g *staff.GroupRecord) time.Time {
	if g != nil && !g.PausedAt.IsZero() {
		return g.PausedAt
	}
	if g != nil {
		return g.UpdatedAt
	}
	return time.Time{}
}

func buildAppInbox(deps *inboxWiringDeps) (appchannel.InboxService, appchannel.InboxEffects, func(), error) {
	if deps == nil || deps.db == nil {
		return nil, nil, nil, nil
	}
	clock := deps.clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	approvalCards := durablesqlite.NewApprovalCardStore(deps.db)
	clarifyStore := durablesqlite.NewClarificationStore(deps.db)
	turns := turnstore.NewTurnStore(deps.db)
	pairings, err := principal.NewPairingStore(deps.db, turns)
	if err != nil {
		return nil, nil, nil, err
	}
	handoffs, err := handoff.NewSQLiteStore(deps.db)
	if err != nil {
		return nil, nil, nil, err
	}
	staffStore, err := staff.NewSQLiteStore(deps.db)
	if err != nil {
		return nil, nil, nil, err
	}
	wfStore, err := workflow.NewStore(deps.db, turns)
	if err != nil {
		return nil, nil, nil, err
	}
	goalsStore, err := goals.NewSQLiteStore(deps.db)
	if err != nil {
		return nil, nil, nil, err
	}
	improveStore, err := selfimprove.NewSQLiteStore(deps.db, nil, clock)
	if err != nil {
		return nil, nil, nil, err
	}
	schedStore, err := schedule.NewSQLiteStore(deps.db)
	if err != nil {
		return nil, nil, nil, err
	}
	reviewerStore, err := reviewer.NewStore(deps.db)
	if err != nil {
		return nil, nil, nil, err
	}
	effectJournal, err := effect.NewJournal(deps.db, effect.Options{
		Turns: turns,
		Clock: inboxClockAdapter{fn: clock},
	})
	if err != nil {
		return nil, nil, nil, err
	}
	standingGrants := principal.NewStandingGrantStore(deps.db)
	allowRules := shellexec.NewAllowStore(deps.db)

	hooks := inbox.NewSourceHooks()
	var unsubs []func()
	if deps.staffMod != nil {
		if bus := deps.staffMod.ClarificationBus(); bus != nil {
			unsubs = append(unsubs, bus.SubscribeLifecycle(func(*staff.ClarificationRecord) {
				hooks.Emit(principal.OwnerID)
			}))
		}
		if gbus := deps.staffMod.GroupBus(); gbus != nil {
			unsubs = append(unsubs, gbus.Subscribe(func(string) {
				hooks.Emit(principal.OwnerID)
			}))
		}
	}
	if deps.hub != nil {
		hubCtx, hubCancel := context.WithCancel(context.Background())
		sub := deps.hub.Subscribe(hubCtx, principal.OwnerID, "", 0)
		done := make(chan struct{})
		go func() {
			defer close(done)
			for {
				select {
				case <-hubCtx.Done():
					return
				case frame, ok := <-sub.Frames():
					if !ok {
						return
					}
					if frame.Stream == turn.HubStreamApproval {
						hooks.Emit(principal.OwnerID)
					}
				}
			}
		}()
		unsubs = append(unsubs, func() {
			hubCancel()
			sub.Close()
			<-done
		})
	}

	sources := []inbox.InboxSource{
		&inbox.FuncSource{
			SourceName: "permission",
			Hooks:      hooks,
			OpenFn: func(ctx context.Context, ownerID string) ([]inbox.Item, error) {
				cards, err := approvalCards.ListAllOpenCards(ctx)
				if err != nil {
					return nil, err
				}
				var out []inbox.Item
				for i := range cards {
					c := &cards[i]
					kind := c.EffectiveKind()
					if kind != durable.ApprovalKindTurn && kind != "" {
						continue
					}
					if c.OwnerActor != "" && c.OwnerActor != ownerID {
						continue
					}
					out = append(out, mapApprovalCardToInboxItem(c, inbox.KindPermission, inbox.GroupWaits, false))
				}
				return out, nil
			},
		},
		&inbox.FuncSource{
			SourceName: "device",
			Hooks:      hooks,
			OpenFn: func(ctx context.Context, ownerID string) ([]inbox.Item, error) {
				cards, err := approvalCards.ListAllOpenCards(ctx)
				if err != nil {
					return nil, err
				}
				var out []inbox.Item
				for i := range cards {
					c := &cards[i]
					kind := c.EffectiveKind()
					if kind != durable.ApprovalKindPairing && kind != durable.ApprovalKindDeviceGrant {
						continue
					}
					if c.OwnerActor != "" && c.OwnerActor != ownerID {
						continue
					}
					out = append(out, mapApprovalCardToInboxItem(c, inbox.KindDevice, inbox.GroupWaits, false))
				}
				return out, nil
			},
		},
		&inbox.FuncSource{
			SourceName: "guest_pairing",
			Hooks:      hooks,
			OpenFn: func(ctx context.Context, ownerID string) ([]inbox.Item, error) {
				reqs, err := pairings.Pending(ctx, clock())
				if err != nil {
					return nil, err
				}
				out := make([]inbox.Item, 0, len(reqs))
				for i := range reqs {
					r := &reqs[i]
					exp := r.ExpiresAt
					channel, sender, hasColon := strings.Cut(r.Account, ":")
					if !hasColon {
						channel = r.Account
						sender = r.PrincipalID
					}
					label := fallbackString(sender, r.PrincipalID)
					out = append(out, inbox.Item{
						ID:        r.PrincipalID,
						Kind:      inbox.KindGuestPairing,
						Group:     inbox.GroupWaits,
						Status:    inbox.StatusOpen,
						Title:     "Guest pairing request from " + label,
						Subtitle:  channel,
						Summary:   fmt.Sprintf("Somebody asked to pair on %s. Enter the code they shared to allow access.", fallbackString(channel, "this channel")),
						ActorName: label,
						CreatedAt: r.CreatedAt,
						ExpiresAt: &exp,
						Device: &inbox.DeviceDetail{
							DeviceName:   label,
							DeviceClass:  "guest",
							Channel:      channel,
							PrincipalID:  r.PrincipalID,
							CodeRequired: true,
						},
						Technical: &inbox.TechnicalDetails{
							Extra: r.PrincipalID,
						},
					})
				}
				return out, nil
			},
		},
		&inbox.FuncSource{
			SourceName: "purchase",
			Hooks:      hooks,
			OpenFn: func(ctx context.Context, ownerID string) ([]inbox.Item, error) {
				cards, err := approvalCards.ListAllOpenCards(ctx)
				if err != nil {
					return nil, err
				}
				var out []inbox.Item
				for i := range cards {
					c := &cards[i]
					if c.EffectiveKind() != durable.ApprovalKindPurchase {
						continue
					}
					if c.OwnerActor != "" && c.OwnerActor != ownerID {
						continue
					}
					out = append(out, mapApprovalCardToInboxItem(c, inbox.KindPurchase, inbox.GroupWaits, false))
				}
				return out, nil
			},
		},
		&inbox.FuncSource{
			SourceName: "question",
			Hooks:      hooks,
			OpenFn: func(ctx context.Context, ownerID string) ([]inbox.Item, error) {
				turnQs, err := clarifyStore.ListAllOpen(ctx)
				if err != nil {
					return nil, err
				}
				staffQs, err := staffStore.ListAllPendingClarifications(ctx)
				if err != nil {
					return nil, err
				}
				out := make([]inbox.Item, 0, len(turnQs)+len(staffQs))
				for i := range turnQs {
					out = append(out, mapTurnClarificationToInboxItem(&turnQs[i], false))
				}
				for i := range staffQs {
					out = append(out, mapStaffClarificationToInboxItem(&staffQs[i], false))
				}
				return out, nil
			},
		},
		&inbox.FuncSource{
			SourceName: "visitor",
			Hooks:      hooks,
			OpenFn: func(ctx context.Context, ownerID string) ([]inbox.Item, error) {
				list, err := handoffs.ListOpen(ctx)
				if err != nil {
					return nil, err
				}
				out := make([]inbox.Item, 0, len(list))
				for i := range list {
					out = append(out, mapHandoffToInboxItem(&list[i], false))
				}
				return out, nil
			},
		},
		&inbox.FuncSource{
			SourceName: "team_limit",
			Hooks:      hooks,
			OpenFn: func(ctx context.Context, ownerID string) ([]inbox.Item, error) {
				groups, err := staffStore.ListPausedLimitGroups(ctx)
				if err != nil {
					return nil, err
				}
				out := make([]inbox.Item, 0, len(groups))
				for i := range groups {
					g := &groups[i]
					title := fallbackString(g.Title, "Team run paused at spending limit")
					out = append(out, inbox.Item{
						ID:        g.ID,
						Kind:      inbox.KindTeamLimit,
						Group:     inbox.GroupWaits,
						Status:    inbox.StatusOpen,
						Title:     title,
						Summary:   fmt.Sprintf("Your team paused after reaching its limit of $%.2f.", float64(g.MaxCostMicros)/1_000_000),
						SessionID: g.SessionID,
						CreatedAt: groupPausedTime(g),
						TeamLimit: &inbox.TeamLimitDetail{
							GroupID:      g.ID,
							Title:        title,
							BudgetMicros: g.MaxCostMicros,
							CapUSD:       float64(g.MaxCostMicros) / 1_000_000,
						},
						Technical: &inbox.TechnicalDetails{
							SessionID: g.SessionID,
							Extra:     g.ID,
						},
					})
				}
				return out, nil
			},
		},
		&inbox.FuncSource{
			SourceName: "workflow",
			Hooks:      hooks,
			OpenFn: func(ctx context.Context, ownerID string) ([]inbox.Item, error) {
				now := clock()
				props, err := wfStore.Proposals(ctx, workflow.ProposalProposed, now)
				if err != nil {
					return nil, err
				}
				runs, err := wfStore.Runs(ctx, workflow.RunSuspended)
				if err != nil {
					return nil, err
				}
				var out []inbox.Item
				for _, p := range props {
					if p.PrincipalID != "" && p.PrincipalID != ownerID {
						continue
					}
					exp := p.CreatedAt.Add(workflow.ProposalTTL)
					name := ""
					goal := ""
					if p.Spec != nil {
						name = p.Spec.Name
						goal = p.Spec.Goal
					}
					out = append(out, inbox.Item{
						ID:             p.ID,
						Kind:           inbox.KindWorkflow,
						Group:          inbox.GroupDecide,
						Status:         inbox.StatusOpen,
						Title:          fallbackString(name, "New routine proposal"),
						Summary:        fallbackString(p.PlanText, goal),
						OutsideContent: p.Tainted,
						OutsideLabel:   outsideLabel(p.Tainted, ""),
						SessionID:      p.SessionID,
						CreatedAt:      p.CreatedAt,
						ExpiresAt:      &exp,
						Workflow: &inbox.WorkflowDetail{
							ProposalID: p.ID,
							Name:       name,
							PlanText:   p.PlanText,
							Goal:       goal,
						},
						Technical: &inbox.TechnicalDetails{
							Digest:    p.Digest,
							SessionID: p.SessionID,
							Extra:     p.ID,
						},
					})
				}
				for _, run := range runs {
					if run.Origin.PrincipalID != "" && run.Origin.PrincipalID != ownerID {
						continue
					}
					steps, sErr := wfStore.Steps(ctx, run.ID)
					if sErr != nil {
						continue
					}
					def, _ := wfStore.Definition(ctx, run.DefinitionID, run.DefinitionVersion)
					for _, st := range steps {
						if st.Status != workflow.StepRunning {
							continue
						}
						isApproval := false
						if def != nil {
							for i := range def.Steps {
								specStep := &def.Steps[i]
								if specStep.ID == st.StepID && specStep.Executor.Kind == workflow.KindApproval {
									isApproval = true
									break
								}
							}
						}
						if !isApproval {
							continue
						}
						name := run.DefinitionID
						if def != nil && def.Name != "" {
							name = def.Name
						}
						out = append(out, inbox.Item{
							ID:             run.ID + ":" + st.StepID,
							Kind:           inbox.KindWorkflow,
							Group:          inbox.GroupDecide,
							Status:         inbox.StatusOpen,
							Title:          name + " needs approval to continue",
							Summary:        fallbackString(run.Goal, "Waiting for your decision on this step."),
							OutsideContent: run.Origin.Tainted || st.Tainted,
							OutsideLabel:   outsideLabel(run.Origin.Tainted || st.Tainted, ""),
							SessionID:      run.Origin.SessionID,
							CreatedAt:      st.UpdatedAt,
							Workflow: &inbox.WorkflowDetail{
								RunID:        run.ID,
								StepID:       st.StepID,
								DefinitionID: run.DefinitionID,
								Version:      run.DefinitionVersion,
								Name:         name,
								Goal:         run.Goal,
							},
							Technical: &inbox.TechnicalDetails{
								SessionID: run.Origin.SessionID,
								Extra:     run.ID + "/" + st.StepID,
							},
						})
					}
				}
				return out, nil
			},
		},
		&inbox.FuncSource{
			SourceName: "goal",
			Hooks:      hooks,
			OpenFn: func(ctx context.Context, ownerID string) ([]inbox.Item, error) {
				list, err := goalsStore.ListNonTerminalGoals(ctx, ownerID)
				if err != nil {
					return nil, err
				}
				var out []inbox.Item
				for i := range list {
					g := &list[i]
					switch g.Status {
					case goals.StatusPendingApproval:
						summary := g.Summary
						planRev := g.ActivePlanRevision
						planDigest := ""
						if plan, found, pErr := goalsStore.PendingApprovalPlan(ctx, g.ID); pErr == nil && found {
							if plan.Summary != "" {
								summary = plan.Summary
							}
							planRev = plan.Revision
							planDigest = plan.PlanDigest
						}
						out = append(out, inbox.Item{
							ID:             g.ID,
							Kind:           inbox.KindGoal,
							Group:          inbox.GroupDecide,
							Status:         inbox.StatusOpen,
							Title:          fallbackString(g.Title, "Goal plan ready for review"),
							Summary:        fallbackString(summary, g.Intent),
							OutsideContent: g.TaintedExternal,
							OutsideLabel:   outsideLabel(g.TaintedExternal, ""),
							SessionID:      g.OriginSessionID,
							CreatedAt:      g.UpdatedAt,
							Goal: &inbox.GoalDetail{
								GoalID:       g.ID,
								PlanRevision: planRev,
								PlanDigest:   planDigest,
								Status:       g.Status,
								Summary:      summary,
								BudgetMicros: g.BudgetMicros,
							},
							Technical: &inbox.TechnicalDetails{
								SessionID: g.OriginSessionID,
								Extra:     g.ID,
							},
						})
					case goals.StatusPausedBudget:
						out = append(out, inbox.Item{
							ID:             g.ID,
							Kind:           inbox.KindGoal,
							Group:          inbox.GroupDecide,
							Status:         inbox.StatusOpen,
							Title:          fallbackString(g.Title, "Goal paused on budget"),
							Summary:        fallbackString(g.PauseReason, "This goal paused after reaching its budget limit."),
							OutsideContent: g.TaintedExternal,
							OutsideLabel:   outsideLabel(g.TaintedExternal, ""),
							SessionID:      g.OriginSessionID,
							CreatedAt:      g.UpdatedAt,
							Goal: &inbox.GoalDetail{
								GoalID:       g.ID,
								PlanRevision: g.ActivePlanRevision,
								Status:       g.Status,
								Summary:      g.Summary,
								PauseReason:  g.PauseReason,
								BudgetMicros: g.BudgetMicros,
							},
							Technical: &inbox.TechnicalDetails{
								SessionID: g.OriginSessionID,
								Extra:     g.ID,
							},
						})
					}
				}
				return out, nil
			},
		},
		&inbox.FuncSource{
			SourceName: "improvement",
			Hooks:      hooks,
			OpenFn: func(ctx context.Context, ownerID string) ([]inbox.Item, error) {
				props, err := improveStore.ListAwaitingApprovalProposals(ctx)
				if err != nil {
					return nil, err
				}
				cards, err := approvalCards.ListAllOpenCards(ctx)
				if err != nil {
					return nil, err
				}
				cardsByToken := make(map[string]*durable.ApprovalCard)
				for i := range cards {
					c := &cards[i]
					if c.EffectiveKind() == durable.ApprovalKindSelfImprove {
						cardsByToken[c.TokenID] = c
					}
				}
				usedTokens := make(map[string]struct{})
				var out []inbox.Item
				for i := range props {
					p := props[i]
					item := inbox.Item{
						ID:        p.ID,
						Kind:      inbox.KindImprovement,
						Group:     inbox.GroupDecide,
						Status:    inbox.StatusOpen,
						Title:     fallbackString(p.Title, "Suggested improvement"),
						Summary:   fallbackString(p.ApprovalReason, p.Rationale),
						TokenID:   p.ApprovalTokenID,
						CreatedAt: p.CreatedAt,
						Improvement: &inbox.ImprovementDetail{
							ProposalID:    p.ID,
							Kind:          p.Kind,
							Zone:          p.Zone,
							TargetKey:     p.TargetKey,
							Rationale:     p.Rationale,
							ApprovalToken: p.ApprovalTokenID,
						},
						Technical: &inbox.TechnicalDetails{
							TokenID: p.ApprovalTokenID,
							Digest:  p.ArtifactDigest,
							Extra:   p.ID,
						},
					}
					if p.ReviewerVerdict != "" {
						item.Reviewer = &inbox.ReviewerSummary{
							Signal:  p.ReviewerVerdict,
							Summary: p.ReviewerRationale,
							Flagged: p.ReviewerVerdict != "approve",
						}
					}
					if card, ok := cardsByToken[p.ApprovalTokenID]; ok {
						usedTokens[card.TokenID] = struct{}{}
						item.PreviewDigest = card.PreviewDigest
						item.RequestDigest = card.ArgumentsDigest
						item.UnlockRequired = card.RequiresAppUnlock()
						var askCard ask.Card
						if card.AskJSON != "" {
							_ = json.Unmarshal([]byte(card.AskJSON), &askCard)
						}
						item.FullViewRequired = card.FullArgumentsText != nil || askCard.DetailTruncated
						if card.ExpiresAt.After(time.Time{}) {
							exp := card.ExpiresAt
							item.ExpiresAt = &exp
						}
					}
					out = append(out, item)
				}
				for tokenID, card := range cardsByToken {
					if _, dup := usedTokens[tokenID]; dup {
						continue
					}
					if card.OwnerActor != "" && card.OwnerActor != ownerID {
						continue
					}
					item := mapApprovalCardToInboxItem(card, inbox.KindImprovement, inbox.GroupDecide, false)
					item.Improvement = &inbox.ImprovementDetail{
						ProposalID:    card.ApprovalID,
						ApprovalToken: card.TokenID,
					}
					out = append(out, item)
				}
				return out, nil
			},
		},
		&inbox.FuncSource{
			SourceName: "unsure",
			Hooks:      hooks,
			OpenFn: func(ctx context.Context, ownerID string) ([]inbox.Item, error) {
				cutoff := clock().Add(-inbox.UnsureStuckAfter)
				intents, err := effectJournal.ListUnknownBefore(ctx, ownerID, cutoff)
				if err != nil {
					return nil, err
				}
				var out []inbox.Item
				for i := range intents {
					in := &intents[i]
					if strings.TrimSpace(in.SessionID) == "" {
						continue
					}
					stuck := in.UpdatedAt
					if in.FinishedAt != nil && !in.FinishedAt.IsZero() {
						stuck = *in.FinishedAt
					}
					actionName := humanizeActionName(strings.TrimSpace(in.Provider + "." + in.Operation))
					out = append(out, inbox.Item{
						ID:        in.ID,
						Kind:      inbox.KindUnsure,
						Group:     inbox.GroupDecide,
						Status:    inbox.StatusOpen,
						Title:     "Could not tell if " + actionName + " finished",
						Summary:   "Aura lost touch before confirming whether it went through.",
						SessionID: in.SessionID,
						TurnID:    in.TurnID,
						CreatedAt: in.PreparedAt,
						Unsure: &inbox.UnsureDetail{
							IntentID:   in.ID,
							ToolName:   strings.TrimSpace(in.Provider + "." + in.Operation),
							Target:     actionName,
							State:      string(in.State),
							StuckSince: &stuck,
						},
						Technical: &inbox.TechnicalDetails{
							EffectID:  in.ID,
							ToolName:  in.Provider + "." + in.Operation,
							Digest:    in.RequestDigest,
							SessionID: in.SessionID,
							TurnID:    in.TurnID,
						},
					})
				}
				return out, nil
			},
		},
		&inbox.FuncSource{
			SourceName: "automation",
			Hooks:      hooks,
			OpenFn: func(ctx context.Context, ownerID string) ([]inbox.Item, error) {
				jobs, err := schedStore.ListFailingActiveJobs(ctx)
				if err != nil {
					return nil, err
				}
				out := make([]inbox.Item, 0, len(jobs))
				for i := range jobs {
					fj := &jobs[i]
					lastAt := fj.LastFailureAt
					if lastAt.IsZero() {
						lastAt = fj.Job.UpdatedAt
					}
					out = append(out, inbox.Item{
						ID:             fj.Job.ID,
						Kind:           inbox.KindAutomation,
						Group:          inbox.GroupProblem,
						Status:         inbox.StatusOpen,
						Title:          fallbackString(fj.Job.Name, "Scheduled job") + " failed 3 times in a row",
						Summary:        "Recent runs failed before completing. You can open it or pause the schedule.",
						OutsideContent: fj.Job.Tainted,
						OutsideLabel:   outsideLabel(fj.Job.Tainted, fj.Job.TaintSource),
						CreatedAt:      lastAt,
						Automation: &inbox.AutomationDetail{
							JobID:               fj.Job.ID,
							Name:                fj.Job.Name,
							Prompt:              fj.Job.Prompt,
							WorkflowID:          fj.Job.WorkflowID,
							ConsecutiveFailures: 3,
							LastError:           fj.LastErrorCode,
							LastRunAt:           &lastAt,
						},
						Technical: &inbox.TechnicalDetails{
							Extra: fj.Job.ID,
						},
					})
				}
				return out, nil
			},
		},
	}

	doneSources := []inbox.DoneSource{
		&inbox.FuncDoneSource{
			SourceName: "done_cards",
			SettledFn: func(ctx context.Context, ownerID string, since time.Time) ([]inbox.Item, error) {
				cards, err := approvalCards.ListSettledCardsSince(ctx, since)
				if err != nil {
					return nil, err
				}
				var out []inbox.Item
				for i := range cards {
					c := &cards[i]
					if c.OwnerActor != "" && c.OwnerActor != ownerID {
						continue
					}
					kind := inbox.KindPermission
					group := inbox.GroupWaits
					switch c.EffectiveKind() {
					case durable.ApprovalKindPairing, durable.ApprovalKindDeviceGrant:
						kind = inbox.KindDevice
						group = inbox.GroupWaits
					case durable.ApprovalKindPurchase:
						kind = inbox.KindPurchase
						group = inbox.GroupWaits
					case durable.ApprovalKindSelfImprove:
						kind = inbox.KindImprovement
						group = inbox.GroupDecide
					}
					out = append(out, mapApprovalCardToInboxItem(c, kind, group, true))
				}
				return out, nil
			},
		},
		&inbox.FuncDoneSource{
			SourceName: "done_questions",
			SettledFn: func(ctx context.Context, ownerID string, since time.Time) ([]inbox.Item, error) {
				turnQs, err := clarifyStore.ListSettledSince(ctx, since)
				if err != nil {
					return nil, err
				}
				staffQs, err := staffStore.ListSettledClarificationsSince(ctx, since)
				if err != nil {
					return nil, err
				}
				out := make([]inbox.Item, 0, len(turnQs)+len(staffQs))
				for i := range turnQs {
					out = append(out, mapTurnClarificationToInboxItem(&turnQs[i], true))
				}
				for i := range staffQs {
					out = append(out, mapStaffClarificationToInboxItem(&staffQs[i], true))
				}
				return out, nil
			},
		},
		&inbox.FuncDoneSource{
			SourceName: "done_visitors",
			SettledFn: func(ctx context.Context, ownerID string, since time.Time) ([]inbox.Item, error) {
				list, err := handoffs.ListReleasedSince(ctx, since)
				if err != nil {
					return nil, err
				}
				out := make([]inbox.Item, 0, len(list))
				for i := range list {
					out = append(out, mapHandoffToInboxItem(&list[i], true))
				}
				return out, nil
			},
		},
		&inbox.FuncDoneSource{
			SourceName: "done_unsure",
			SettledFn: func(ctx context.Context, ownerID string, since time.Time) ([]inbox.Item, error) {
				list, err := effectJournal.ListOwnerResolvedSince(ctx, ownerID, since)
				if err != nil {
					return nil, err
				}
				var out []inbox.Item
				for i := range list {
					in := &list[i]
					if strings.TrimSpace(in.Intent.SessionID) == "" {
						continue
					}
					if in.OwnerID != "" && in.OwnerID != ownerID {
						continue
					}
					decidedAt := in.Intent.UpdatedAt
					if in.Intent.ReconciledAt != nil && !in.Intent.ReconciledAt.IsZero() {
						decidedAt = *in.Intent.ReconciledAt
					}
					status := inbox.StatusResolved
					summary := "Marked as succeeded after owner check."
					if in.Intent.State == effect.StateFailed {
						status = inbox.StatusFailed
						summary = "Marked as did not happen after owner check."
					}
					actionName := humanizeActionName(strings.TrimSpace(in.Intent.Provider + "." + in.Intent.Operation))
					out = append(out, inbox.Item{
						ID:        in.Intent.ID,
						Kind:      inbox.KindUnsure,
						Group:     inbox.GroupDecide,
						Status:    status,
						Title:     "Checked " + actionName,
						Summary:   summary,
						SessionID: in.Intent.SessionID,
						TurnID:    in.Intent.TurnID,
						CreatedAt: in.Intent.PreparedAt,
						DecidedAt: &decidedAt,
						Unsure: &inbox.UnsureDetail{
							IntentID:   in.Intent.ID,
							ToolName:   strings.TrimSpace(in.Intent.Provider + "." + in.Intent.Operation),
							Target:     actionName,
							State:      string(in.Intent.State),
							Resolution: status,
							Reason:     "owner checked",
						},
						Technical: &inbox.TechnicalDetails{
							EffectID:  in.Intent.ID,
							ToolName:  in.Intent.Provider + "." + in.Intent.Operation,
							Digest:    in.Intent.RequestDigest,
							SessionID: in.Intent.SessionID,
							TurnID:    in.Intent.TurnID,
						},
					})
				}
				return out, nil
			},
		},
	}

	svc := inbox.NewService(&inbox.Deps{
		Sources:       sources,
		DoneSources:   doneSources,
		StandingRules: standingRulesAdapter{grants: standingGrants, allows: allowRules},
		ReviewerStats: reviewerStatsAdapter{store: reviewerStore},
		Sessions:      sessionMetaAdapter{turns: turns, projects: deps.projects},
		Rewinds:       rewindEligibilityAdapter{checkpoints: deps.checkpoints},
		Clock:         clock,
	})

	cleanup := func() {
		for _, fn := range unsubs {
			if fn != nil {
				fn()
			}
		}
		svc.Close()
	}

	return appInboxServiceAdapter{svc: svc}, effectJournal, cleanup, nil
}

type standingRulesAdapter struct {
	grants principal.StandingGrantStore
	allows *shellexec.AllowStore
}

func (a standingRulesAdapter) ListStandingRules(ctx context.Context, _ string, now time.Time) ([]inbox.StandingRule, error) {
	var out []inbox.StandingRule
	if a.grants != nil {
		list, err := a.grants.List(ctx, "", now)
		if err != nil {
			return nil, err
		}
		for i := range list {
			g := &list[i]
			exp := g.ExpiresAt
			out = append(out, inbox.StandingRule{
				ID:        g.ID,
				Kind:      "standing_grant",
				Rule:      g.ToolName,
				Scope:     g.AgentID,
				Label:     "Allow " + humanizeActionName(g.ToolName) + " for 7 days",
				CreatedAt: g.GrantedAt,
				ExpiresAt: &exp,
				Revocable: true,
				ToolName:  g.ToolName,
			})
		}
	}
	if a.allows != nil {
		rules, err := a.allows.ListActive(ctx)
		if err != nil {
			return nil, err
		}
		for i := range rules {
			r := &rules[i]
			out = append(out, inbox.StandingRule{
				ID:        r.ID,
				Kind:      "exec_allow_rule",
				Rule:      r.Pattern,
				Label:     fallbackString(r.Label, "Allow command "+r.Pattern),
				CreatedAt: r.CreatedAt,
				Revocable: true,
				Pattern:   r.Pattern,
			})
		}
	}
	return out, nil
}

type reviewerStatsAdapter struct {
	store *reviewer.Store
}

func (a reviewerStatsAdapter) CountApprovedSince(ctx context.Context, _ string, since time.Time) (int, error) {
	if a.store == nil {
		return 0, nil
	}
	return a.store.CountAllowedDecisionsSince(ctx, since)
}

type sessionMetaAdapter struct {
	turns    *turnstore.TurnStore
	projects *workspace.ProjectStore
}

func (a sessionMetaAdapter) LookupSessions(ctx context.Context, ownerID string, sessionIDs []string) (map[string]inbox.SessionMeta, error) {
	out := make(map[string]inbox.SessionMeta, len(sessionIDs))
	if a.turns == nil {
		return out, nil
	}
	meta, err := a.turns.SessionMetaByIDs(ctx, ownerID, sessionIDs)
	if err != nil {
		return nil, err
	}
	projNames := make(map[string]string)
	for id, m := range meta {
		projName := ""
		if m.ProjectID != "" && a.projects != nil {
			if cached, ok := projNames[m.ProjectID]; ok {
				projName = cached
			} else if proj, pErr := a.projects.GetProject(ctx, ownerID, m.ProjectID); pErr == nil {
				projName = proj.Name
				projNames[m.ProjectID] = projName
			}
		}
		out[id] = inbox.SessionMeta{
			ID:          m.ID,
			Title:       m.Title,
			ProjectID:   m.ProjectID,
			ProjectName: projName,
			Exists:      true,
		}
	}
	return out, nil
}

type rewindEligibilityAdapter struct {
	checkpoints *workspace.CheckpointManager
}

func (a rewindEligibilityAdapter) LookupRewind(ctx context.Context, sessionID, turnID string) (*inbox.RewindInfo, error) {
	if a.checkpoints == nil || !a.checkpoints.Enabled() || turn.IsReservedSessionID(sessionID) {
		return nil, fault.New(inbox.ErrorCodeNotFound, "rewind unavailable")
	}
	chk, found, err := a.checkpoints.GetForSessionTurn(ctx, sessionID, turnID)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fault.New(inbox.ErrorCodeNotFound, "rewind unavailable")
	}
	if chk.FolderID == "worktree" || strings.TrimSpace(chk.WorkspaceRoot) == "" {
		return nil, fault.New(inbox.ErrorCodeNotFound, "rewind unavailable")
	}
	if info, statErr := os.Stat(chk.WorkspaceRoot); statErr != nil || !info.IsDir() {
		return nil, fault.New(inbox.ErrorCodeNotFound, "rewind directory unavailable")
	}
	return &inbox.RewindInfo{
		SessionID:     chk.SessionID,
		TurnID:        chk.TurnID,
		CheckpointID:  chk.ID,
		EventSequence: chk.EventSequence,
		WorkspaceRoot: chk.WorkspaceRoot,
		Label:         chk.Label,
		CreatedAt:     chk.CreatedAt,
	}, nil
}

func mapApprovalCardToInboxItem(c *durable.ApprovalCard, kind, group string, settled bool) inbox.Item {
	status := inbox.StatusOpen
	if settled {
		switch c.State {
		case durable.ApprovalCardStateExpired:
			status = inbox.StatusExpired
		default:
			if durable.IsApprovedDecision(c.Decision) {
				status = inbox.StatusApproved
			} else {
				status = inbox.StatusDenied
			}
		}
	}
	var askCard ask.Card
	if c.AskJSON != "" {
		_ = json.Unmarshal([]byte(c.AskJSON), &askCard)
	}
	title := fallbackString(askCard.Title, c.CardText)
	if title == "" {
		title = "Allow " + humanizeActionName(c.ToolName) + "?"
	}
	summary := fallbackString(askCard.Detail, c.CardText)
	if askCard.More != "" && summary == "" {
		summary = askCard.More
	}
	var previewLines []string
	if askCard.More != "" {
		previewLines = append(previewLines, askCard.More)
	}
	canAllowStanding := (c.StandingAllowed && c.StandingTTL > 0 && c.RequesterClass == string(principal.ClassTrusted)) || c.ScopedGrantKey != ""
	item := inbox.Item{
		ID:               c.TokenID,
		Kind:             kind,
		Group:            group,
		Status:           status,
		Title:            title,
		Subtitle:         askCard.From,
		Summary:          summary,
		Why:              askCard.Says,
		Risk:             c.RiskClass,
		PreviewLines:     previewLines,
		OutsideContent:   c.TaintSource != "" || askCard.Outside,
		OutsideLabel:     outsideLabel(c.TaintSource != "" || askCard.Outside, c.TaintSource),
		FullViewRequired: c.FullArgumentsText != nil || askCard.DetailTruncated,
		UnlockRequired:   c.RequiresAppUnlock(),
		CanAllowStanding: canAllowStanding,
		RuleLabel:        fallbackString(c.ScopedGrantLabel, askCard.Every),
		ActorName:        c.PersonaID,
		SessionID:        c.SessionID,
		TurnID:           c.TurnID,
		CreatedAt:        c.CreatedAt,
		TokenID:          c.TokenID,
		PreviewDigest:    c.PreviewDigest,
		RequestDigest:    c.ArgumentsDigest,
		DecidedByDevice:  c.ResolvedDeviceLabel,
		Technical: &inbox.TechnicalDetails{
			TokenID:       c.TokenID,
			ToolName:      c.ToolName,
			Digest:        c.ArgumentsDigest,
			PreviewDigest: c.PreviewDigest,
			SessionID:     c.SessionID,
			TurnID:        c.TurnID,
		},
	}
	if c.ScopedGrantKey != "" {
		item.StandingRuleKind = "exec_allow_rule"
	} else if c.StandingAllowed {
		item.StandingRuleKind = "standing_grant"
	}
	if !c.ExpiresAt.IsZero() {
		exp := c.ExpiresAt
		item.ExpiresAt = &exp
	}
	if !c.ResolvedAt.IsZero() {
		dec := c.ResolvedAt
		item.DecidedAt = &dec
	}
	if c.ReviewerAssessmentJSON != "" {
		var raw struct {
			Signal         string   `json:"signal"`
			Summary        string   `json:"summary"`
			MatchedRuleIDs []string `json:"matched_rule_ids"`
		}
		if json.Unmarshal([]byte(c.ReviewerAssessmentJSON), &raw) == nil && (raw.Signal != "" || raw.Summary != "") {
			sig := strings.ToLower(strings.TrimSpace(raw.Signal))
			flagged := sig != "" && sig != "routine" && sig != "safe" && sig != "approve"
			item.Reviewer = &inbox.ReviewerSummary{
				Signal:         raw.Signal,
				Summary:        raw.Summary,
				MatchedRuleIDs: raw.MatchedRuleIDs,
				Flagged:        flagged,
			}
		}
	}
	if c.PurchasePayloadJSON != "" {
		var p struct {
			Merchant    string `json:"merchant"`
			Amount      string `json:"amount"`
			Currency    string `json:"currency"`
			Summary     string `json:"summary"`
			Destination string `json:"destination"`
		}
		if json.Unmarshal([]byte(c.PurchasePayloadJSON), &p) == nil {
			item.Purchase = &inbox.PurchaseDetail{
				Merchant:    p.Merchant,
				Amount:      p.Amount,
				Currency:    p.Currency,
				Summary:     p.Summary,
				Destination: p.Destination,
			}
			if title == "" && p.Summary != "" {
				item.Title = p.Summary
			}
		}
	}
	if c.PairingPayloadJSON != "" {
		var d struct {
			DeviceID    string   `json:"device_id"`
			DeviceName  string   `json:"device_name"`
			DeviceClass string   `json:"device_class"`
			MatchNumber string   `json:"match_number"`
			Abilities   []string `json:"abilities"`
		}
		if json.Unmarshal([]byte(c.PairingPayloadJSON), &d) == nil {
			item.Device = &inbox.DeviceDetail{
				DeviceID:    d.DeviceID,
				DeviceName:  d.DeviceName,
				DeviceClass: d.DeviceClass,
				MatchNumber: d.MatchNumber,
				Abilities:   d.Abilities,
			}
			if d.DeviceName != "" {
				item.Title = fmt.Sprintf("New device %s wants to connect", d.DeviceName)
			}
		}
	}
	return item
}

func mapTurnClarificationToInboxItem(rec *durable.PendingClarification, settled bool) inbox.Item {
	var rawQs []durable.ClarificationQuestion
	_ = json.Unmarshal([]byte(rec.QuestionsJSON), &rawQs)
	steps := make([]inbox.QuestionStep, 0, len(rawQs))
	prompt := ""
	for i := range rawQs {
		q := &rawQs[i]
		if i == 0 {
			prompt = q.Prompt
		}
		opts := make([]inbox.QuestionOption, 0, len(q.Options))
		for j := range q.Options {
			opts = append(opts, inbox.QuestionOption{
				Label:       q.Options[j].Label,
				Description: q.Options[j].Description,
			})
		}
		steps = append(steps, inbox.QuestionStep{
			ID:          q.ID,
			Prompt:      q.Prompt,
			Options:     opts,
			MultiSelect: q.MultiSelect,
		})
	}
	status := inbox.StatusOpen
	if settled {
		if rec.State == durable.ClarificationStateExpired {
			status = inbox.StatusExpired
		} else {
			status = inbox.StatusAnswered
		}
	}
	item := inbox.Item{
		ID:              rec.TokenID,
		Kind:            inbox.KindQuestion,
		Group:           inbox.GroupWaits,
		Status:          status,
		Title:           fallbackString(prompt, "Aura has a question"),
		Summary:         prompt,
		ActorName:       rec.PersonaID,
		SessionID:       rec.SessionID,
		TurnID:          rec.TurnID,
		CreatedAt:       rec.CreatedAt,
		TokenID:         rec.TokenID,
		DecidedByDevice: rec.ResolvedDeviceLabel,
		Question: &inbox.QuestionDetail{
			Kind:      "turn",
			TokenID:   rec.TokenID,
			Prompt:    prompt,
			Questions: steps,
			TimedOut:  rec.State == durable.ClarificationStateExpired,
		},
		Technical: &inbox.TechnicalDetails{
			TokenID:   rec.TokenID,
			SessionID: rec.SessionID,
			TurnID:    rec.TurnID,
		},
	}
	if !rec.ExpiresAt.IsZero() {
		exp := rec.ExpiresAt
		item.ExpiresAt = &exp
	}
	if !rec.ResolvedAt.IsZero() {
		dec := rec.ResolvedAt
		item.DecidedAt = &dec
	}
	return item
}

func mapStaffClarificationToInboxItem(rec *staff.ClarificationRecord, settled bool) inbox.Item {
	status := inbox.StatusOpen
	if settled {
		if rec.State == staff.ClarificationStateExpired {
			status = inbox.StatusExpired
		} else {
			status = inbox.StatusAnswered
		}
	}
	item := inbox.Item{
		ID:             rec.TokenID,
		Kind:           inbox.KindQuestion,
		Group:          inbox.GroupWaits,
		Status:         status,
		Title:          fallbackString(rec.Question, "Team member has a question"),
		Summary:        fallbackString(rec.ContextSummary, rec.Question),
		OutsideContent: rec.Tainted,
		OutsideLabel:   outsideLabel(rec.Tainted, ""),
		ActorName:      rec.SpecialistAgentID,
		SessionID:      rec.ParentSessionID,
		TurnID:         rec.ParentTurnID,
		CreatedAt:      rec.CreatedAt,
		TokenID:        rec.TokenID,
		Question: &inbox.QuestionDetail{
			Kind:         "staff",
			TokenID:      rec.TokenID,
			Prompt:       rec.Question,
			Role:         rec.SpecialistAgentID,
			DelegationID: rec.ChildID,
			Answer:       rec.Answer,
			TimedOut:     rec.State == staff.ClarificationStateExpired,
		},
		Technical: &inbox.TechnicalDetails{
			TokenID:   rec.TokenID,
			SessionID: rec.ParentSessionID,
			TurnID:    rec.ParentTurnID,
			Extra:     rec.ChildID,
		},
	}
	if !rec.ExpiresAt.IsZero() {
		exp := rec.ExpiresAt
		item.ExpiresAt = &exp
	}
	if !rec.ResolvedAt.IsZero() {
		dec := rec.ResolvedAt
		item.DecidedAt = &dec
	}
	return item
}

func mapHandoffToInboxItem(h *handoff.Handoff, settled bool) inbox.Item {
	status := inbox.StatusOpen
	if settled {
		status = inbox.StatusReturned
	}
	item := inbox.Item{
		ID:        h.SessionID,
		Kind:      inbox.KindVisitor,
		Group:     inbox.GroupWaits,
		Status:    status,
		Title:     "Reply waiting for " + fallbackString(h.PrincipalID, fallbackString(h.Channel, "visitor")),
		Subtitle:  h.Channel,
		Summary:   fallbackString(h.Reason, "This conversation was handed to you to answer."),
		ActorName: h.PrincipalID,
		SessionID: h.SessionID,
		CreatedAt: h.OpenedAt,
		Visitor: &inbox.VisitorDetail{
			SessionID:      h.SessionID,
			Channel:        h.Channel,
			Account:        h.Account,
			PrincipalID:    h.PrincipalID,
			Reason:         h.Reason,
			ReplyChannelID: h.ReplyChannelID,
			ReplyThreadID:  h.ReplyThreadID,
		},
		Technical: &inbox.TechnicalDetails{
			SessionID: h.SessionID,
		},
	}
	if !h.ReleasedAt.IsZero() {
		dec := h.ReleasedAt
		item.DecidedAt = &dec
	}
	return item
}

func humanizeActionName(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "this action"
	}
	known := map[string]string{
		"email.send":           "sending an email",
		"email.reply":          "sending an email reply",
		"github.issue.create":  "creating a GitHub issue",
		"github.issue.comment": "commenting on a GitHub issue",
		"files.read":           "reading files",
		"files.write":          "editing files",
		"files.edit":           "editing files",
		"multi_edit":           "editing multiple files",
		"exec":                 "running commands",
		"shell_exec":           "running commands",
		"code_execute":         "running code",
		"browser_navigate":     "opening a webpage",
		"web_fetch":            "fetching a webpage",
	}
	lower := strings.ToLower(trimmed)
	if label, ok := known[lower]; ok {
		return label
	}
	cleaned := strings.NewReplacer(".", " ", "_", " ", "-", " ", "/", " ").Replace(lower)
	fields := strings.Fields(cleaned)
	if len(fields) == 0 {
		return "this action"
	}
	return strings.Join(fields, " ")
}

func outsideLabel(tainted bool, source string) string {
	if !tainted {
		return ""
	}
	switch {
	case strings.Contains(source, "mail") || strings.Contains(source, "message") || strings.Contains(source, "discord") || strings.Contains(source, "telegram"):
		return "From a message"
	case strings.Contains(source, "web") || strings.Contains(source, "fetch") || strings.Contains(source, "browser"):
		return "From a page"
	default:
		return "From outside content"
	}
}

func fallbackString(primary, fallback string) string {
	if strings.TrimSpace(primary) != "" {
		return primary
	}
	return fallback
}

type appInboxServiceAdapter struct {
	svc *inbox.Service
}

func (a appInboxServiceAdapter) Open(ctx context.Context, req appchannel.InboxListRequest) (appchannel.InboxListResponse, error) {
	res, err := a.svc.Open(ctx, &inbox.ListRequest{
		OwnerID:   req.OwnerID,
		View:      req.View,
		SessionID: req.SessionID,
		Cursor:    req.Cursor,
		Limit:     req.Limit,
	})
	if err != nil {
		return appchannel.InboxListResponse{}, err
	}
	return convertInboxListResult(&res), nil
}

func (a appInboxServiceAdapter) Count(ctx context.Context, ownerID string) (appchannel.InboxCounts, error) {
	c, err := a.svc.Count(ctx, ownerID)
	if err != nil {
		return appchannel.InboxCounts{}, err
	}
	return appchannel.InboxCounts{
		Needs:         c.Needs,
		UpdatesUnseen: c.UpdatesUnseen,
		Unavailable:   c.Unavailable,
	}, nil
}

func (a appInboxServiceAdapter) Get(ctx context.Context, ownerID, kind, id string) (appchannel.InboxItemResponse, error) {
	res, err := a.svc.Get(ctx, ownerID, kind, id)
	if err != nil {
		return appchannel.InboxItemResponse{}, err
	}
	var converted *appchannel.InboxItem
	if res.Item != nil {
		c := convertInboxItem(res.Item)
		converted = &c
	}
	return appchannel.InboxItemResponse{
		Item:    converted,
		Settled: res.Settled,
	}, nil
}

func (a appInboxServiceAdapter) SessionNeedsCounts(ctx context.Context, ownerID string) (map[string]int, error) {
	return a.svc.SessionNeedsCounts(ctx, ownerID)
}

func (a appInboxServiceAdapter) Subscribe(fn func(ownerID string)) func() {
	return a.svc.Subscribe(fn)
}

func convertInboxListResult(res *inbox.ListResult) appchannel.InboxListResponse {
	items := make([]appchannel.InboxItem, len(res.Items))
	for i := range res.Items {
		items[i] = convertInboxItem(&res.Items[i])
	}
	var summary *appchannel.InboxDoneSummary
	if res.DoneSummary != nil {
		rules := make([]appchannel.InboxStandingRule, len(res.DoneSummary.StandingRules))
		for i := range res.DoneSummary.StandingRules {
			r := res.DoneSummary.StandingRules[i]
			rules[i] = appchannel.InboxStandingRule{
				ID:         r.ID,
				Kind:       r.Kind,
				Rule:       r.Rule,
				Scope:      r.Scope,
				Label:      r.Label,
				ProjectID:  r.ProjectID,
				CreatedAt:  r.CreatedAt,
				ExpiresAt:  r.ExpiresAt,
				Revocable:  r.Revocable,
				ToolName:   r.ToolName,
				Pattern:    r.Pattern,
				GrantKeyID: r.GrantKeyID,
			}
		}
		summary = &appchannel.InboxDoneSummary{
			StandingRules:        rules,
			ReviewerDecisions30d: res.DoneSummary.ReviewerDecisions30d,
		}
	}
	return appchannel.InboxListResponse{
		View:          res.View,
		Needs:         res.Needs,
		UpdatesUnseen: res.UpdatesUnseen,
		Items:         items,
		NextCursor:    res.NextCursor,
		Unavailable:   res.Unavailable,
		DoneSummary:   summary,
	}
}

func convertInboxItem(src *inbox.Item) appchannel.InboxItem {
	var out appchannel.InboxItem
	raw, err := json.Marshal(src)
	if err == nil {
		_ = json.Unmarshal(raw, &out)
	}
	return out
}
