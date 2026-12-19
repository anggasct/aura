package telemetry

const SemconvVersion = "1.30.0"

const (
	SpanTurn         = "turn"
	SpanModel        = "model"
	SpanTool         = "tool"
	SpanMemoryRecall = "memory_recall"
)

const (
	MetricTurnsTotal            = "runtime.turns.total"
	MetricTurnDuration          = "runtime.turn.duration"
	MetricModelDuration         = "gen_ai.client.operation.duration"
	MetricToolCallsTotal        = "tools.calls.total"
	MetricToolCallDuration      = "tools.call.duration"
	MetricMemoryRecallsTotal    = "memory.recalls.total"
	MetricMemoryRecallDuration  = "memory.recall.duration"
	MetricMemoryRecallDocuments = "memory.recall.documents"
	MetricMCPCallsTotal         = "mcp.calls.total"
	MetricMCPCallDuration       = "mcp.call.duration"
	MetricMCPResponseSize       = "mcp.response.size"

	MetricChildSpawnsTotal  = "child.spawns.total"
	MetricChildSettlesTotal = "child.settles.total"
	MetricChildActive       = "child.active"
	MetricChildBudgetTokens = "child.budget.tokens"
	MetricChildBudgetCost   = "child.budget.cost"

	MetricProfileExtractionsTotal     = "profile.extractions.total"
	MetricProfileExtractionQueueAge   = "profile.extraction.queue_age"
	MetricProfileExtractionQueueDepth = "profile.extraction.queue_depth"
	MetricProfileFactsCount           = "profile.facts.count"
	MetricProfileExpiryLag            = "profile.expiry.lag"
	MetricProfileContextFacts         = "profile.context.facts"
	MetricProfileContextTokens        = "profile.context.tokens"
	MetricProfileContextOverridden    = "profile.context.overridden"

	MetricVisionOperationsTotal   = "vision.operations.total"
	MetricVisionOperationDuration = "vision.operation.duration"

	MetricCodeRunsTotal    = "code.runs.total"
	MetricCodeRunDuration  = "code.run.duration"
	MetricCodeRunCPU       = "code.run.cpu"
	MetricCodeRunOutput    = "code.run.output.bytes"
	MetricCodeRunArtifacts = "code.run.artifact.bytes"

	MetricToolBrokerTaintReliefTotal       = "toolbroker.taint_relief.total"
	MetricToolBrokerTaintedTrustGrantTotal = "toolbroker.tainted_trust_grant.total"
	MetricTurnTaintMarksTotal              = "turn.taint.marks.total"
	MetricWorkspaceTaintRecordsTotal       = "workspace.taint.records.total"
	MetricOperationConfirmationTotal       = "operation.confirmation.total"

	MetricCodeModeRunsTotal       = "aura_code_mode_runs_total"
	MetricCodeModeInnerCallsTotal = "aura_code_mode_inner_calls_total"
	MetricCodeModeRunDuration     = "aura_code_mode_run_duration_seconds"
	MetricCodeModeCallsPerRun     = "aura_code_mode_calls_per_run"

	MetricToolCacheEventsTotal        = "aura.tool.cache.events_total"
	MetricModelAdaptiveDecisionsTotal = "aura.model.adaptive_decisions_total"
	MetricModelEffortDecisionsTotal   = "aura.model.effort_decisions_total"
	MetricTurnDoomLoopEventsTotal     = "aura.turn.doom_loop.events_total"

	MetricBenchmarkRuns          = "aura.benchmark.runs"
	MetricBenchmarkTrials        = "aura.benchmark.trials"
	MetricBenchmarkABVerdicts    = "aura.benchmark.ab_verdicts"
	MetricBenchmarkCostMicros    = "aura.benchmark.cost_micros"
	MetricBenchmarkCacheHitRatio = "aura.benchmark.cache_hit_ratio"

	MetricToolOutputOffloadedTotal                  = "aura.tool.output.offloaded_total"
	MetricToolArtifactInspectTotal                  = "aura.tool.artifact_inspect_total"
	MetricContextMicroCompactMaskedPartsTotal       = "aura.context.micro_compact.masked_parts_total"
	MetricContextMicroCompactSavedBytesTotal        = "aura.context.micro_compact.saved_bytes_total"
	MetricContextMicroCompactWatermarkAdvancesTotal = "aura.context.micro_compact.watermark_advances_total"

	MetricPluginReloadEventsTotal   = "plugin.reload.events.total"
	MetricPluginReloadDrainDuration = "plugin.reload.drain.duration"

	MetricSearchRequestsTotal         = "search.requests.total"
	MetricSearchProviderAttemptsTotal = "search.provider.attempts.total"
	MetricSearchProviderDuration      = "search.provider.duration"

	MetricPrivacyScrubReplacementsTotal = "aura_privacy_scrub_replacements_total"
	MetricEdgeRouteTotal                = "aura_edge_route_total"
)

const (
	AttrChildState  = "child.state"
	AttrChildResult = "child.result"

	AttrPluginReloadAction  = "action"
	AttrPluginReloadOutcome = "outcome"

	AttrSearchProvider      = "search.provider"
	AttrSearchFallbackCount = "search.fallback_count"

	AttrPrivacyPIIClass = "privacy.pii_class"
	AttrEdgeRouteZone   = "edge.route.zone"
	AttrEdgeRouteReason = "edge.route.reason"

	AttrSessionID       = "session.id"
	AttrTurnID          = "turn.id"
	AttrProfileResult   = "profile.result"
	AttrProfileStatus   = "profile.status"
	AttrProfileCategory = "profile.category"
	AttrOrigin          = "turn.origin"
	AttrTerminalKind    = "turn.terminal_kind"
	AttrAgentID         = "agent.id"

	AttrGenAISystem                  = "gen_ai.system"
	AttrGenAIRequestModel            = "gen_ai.request.model"
	AttrGenAIResponseModel           = "gen_ai.response.model"
	AttrGenAIOperationName           = "gen_ai.operation.name"
	AttrGenAIUsageInputCount         = "gen_ai.usage.input_tokens"
	AttrGenAIUsageOutputCount        = "gen_ai.usage.output_tokens"
	AttrGenAIUsageCachedInputCount   = "gen_ai.usage.cached_input_tokens"
	AttrGenAIUsageCacheCreationCount = "gen_ai.usage.cache_creation_tokens"
	AttrGenAIUsageReasoningCount     = "gen_ai.usage.reasoning_tokens"

	AttrToolName   = "tool.name"
	AttrToolStatus = "tool.status"

	AttrToolPolicyOutcome = "tool.policy.outcome"
	AttrToolApproval      = "tool.approval"
	AttrToolExecutor      = "tool.executor"

	AttrToolOutputBucket = "tool.output.bucket"
	AttrToolOutputBytes  = "tool.output.bytes"

	AttrToolCacheOutcome = "aura.tool.cache.outcome"
	AttrToolCacheDomain  = "aura.tool.cache.domain"

	AttrModelAdaptiveTier      = "aura.model.adaptive_tier"
	AttrModelAdaptiveReason    = "aura.model.adaptive_reason"
	AttrModelAdaptiveEscalated = "aura.model.adaptive_escalated"

	AttrModelEffortLevel     = "aura.model.effort_level"
	AttrModelEffortReason    = "aura.model.effort_reason"
	AttrModelEffortEscalated = "aura.model.effort_escalated"

	AttrTurnDoomLoopStage = "aura.turn.doom_loop.stage"
	AttrTurnDoomLoopKind  = "aura.turn.doom_loop.kind"

	AttrBenchmarkMode          = "mode"
	AttrBenchmarkStatus        = "status"
	AttrBenchmarkOutcome       = "outcome"
	AttrBenchmarkLoopTriggered = "loop_triggered"
	AttrBenchmarkVerdict       = "verdict"
	AttrBenchmarkSurface       = "surface"

	AttrToolNameLabel       = "tool_name"
	AttrToolOutputStored    = "stored"
	AttrMicroCompactTrigger = "trigger"

	AttrCodeModeOutcome = "outcome"
	AttrCodeModeTainted = "tainted"

	AttrSemconvVersion = "aura.semconv.version"

	AttrWorkflowRunID  = "aura.workflow.run.id"
	AttrWorkflowStepID = "aura.workflow.step.id"

	AttrModelRoute             = "aura.model.route"
	AttrModelCandidate         = "aura.model.candidate"
	AttrModelFallbackAttempt   = "aura.model.fallback_attempt"
	AttrModelCircuitState      = "aura.model.circuit_state"
	AttrModelCircuitTransition = "aura.model.circuit_transition"
	AttrModelNormalizedResult  = "aura.model.normalized_result"

	AttrRecallOutcome        = "aura.recall.outcome"
	AttrRecallMode           = "aura.recall.mode"
	AttrRecallSummarized     = "aura.recall.summarized"
	AttrRecallDocuments      = "aura.recall.documents"
	AttrRecallScreened       = "aura.recall.screened"
	AttrRecallScores         = "aura.recall.scores"
	AttrRecallSources        = "aura.recall.sources"
	AttrRecallModelSystem    = "aura.recall.model_system"
	AttrRecallModelName      = "aura.recall.model_name"
	AttrRecallSummaryVersion = "aura.recall.summary_version"

	AttrMCPServer    = "mcp.server"
	AttrMCPTransport = "mcp.transport"
	AttrMCPProtocol  = "mcp.protocol"
	AttrMCPTool      = "mcp.tool"
	AttrMCPOutcome   = "mcp.outcome"
	AttrMCPCode      = "mcp.code"

	AttrVisionOperation       = "vision.operation"
	AttrVisionResult          = "vision.result"
	AttrVisionMIME            = "vision.mime"
	AttrVisionVersion         = "vision.transform_version"
	AttrVisionProtocol        = "vision.protocol"
	AttrVisionImages          = "vision.images"
	AttrVisionSizeBucket      = "vision.size_bucket"
	AttrVisionPixelsBucket    = "vision.pixels_bucket"
	AttrVisionDimensionBucket = "vision.dimension_bucket"

	AttrCodeRuntime     = "code.runtime"
	AttrCodeResultClass = "code.result_class"
	AttrCodePhase       = "code.phase"

	AttrAuraToolName       = "aura.tool.name"
	AttrTaintRelief        = "aura.taint.relief"
	AttrOutcome            = "outcome"
	AttrTurnTainted        = "aura.turn.tainted"
	AttrTaintSource        = "aura.taint.source"
	AttrTurnSystemBytes    = "aura.turn.system_bytes"
	AttrTurnToolsCount     = "aura.turn.tools_count"
	AttrTurnToolsBytes     = "aura.turn.tools_bytes"
	AttrTurnHistoryBytes   = "aura.turn.history_bytes"
	AttrTurnRecallBytes    = "aura.turn.recall_bytes"
	AttrTurnFactsBytes     = "aura.turn.facts_bytes"
	AttrTurnSkillsBytes    = "aura.turn.skills_bytes"
	AttrTurnKnowledgeBytes = "aura.turn.knowledge_bytes"
	AttrTurnUserBytes      = "aura.turn.user_bytes"
	AttrWorkspaceTaintKind = "kind"
)

var turnSpanAttrs = []string{
	AttrSessionID,
	AttrTurnID,
	AttrOrigin,
	AttrTerminalKind,
	AttrAgentID,
	AttrSemconvVersion,
	AttrTurnTainted,
	AttrTaintSource,
	AttrTurnSystemBytes,
	AttrTurnToolsCount,
	AttrTurnToolsBytes,
	AttrTurnHistoryBytes,
	AttrTurnRecallBytes,
	AttrTurnFactsBytes,
	AttrTurnSkillsBytes,
	AttrTurnKnowledgeBytes,
	AttrTurnUserBytes,
}

var modelSpanAttrs = []string{
	AttrGenAISystem,
	AttrGenAIRequestModel,
	AttrGenAIResponseModel,
	AttrGenAIOperationName,
	AttrGenAIUsageInputCount,
	AttrGenAIUsageOutputCount,
	AttrGenAIUsageCachedInputCount,
	AttrGenAIUsageCacheCreationCount,
	AttrGenAIUsageReasoningCount,
}

var toolSpanAttrs = []string{
	AttrToolName,
	AttrToolStatus,
	AttrToolPolicyOutcome,
	AttrToolApproval,
	AttrToolExecutor,
	AttrToolOutputBytes,
	AttrOperationID,
	AttrWorkflowRunID,
	AttrWorkflowStepID,
	AttrSemconvVersion,
}

var memoryRecallSpanAttrs = []string{
	AttrRecallOutcome,
	AttrRecallMode,
	AttrRecallSummarized,
	AttrRecallDocuments,
	AttrRecallScreened,
	AttrRecallScores,
	AttrRecallSources,
	AttrRecallModelSystem,
	AttrRecallModelName,
	AttrRecallSummaryVersion,
	AttrSemconvVersion,
}

var metricLabelAttrs = map[string][]string{
	MetricTurnsTotal:                                {AttrOrigin, AttrTerminalKind},
	MetricTurnDuration:                              {AttrOrigin, AttrTerminalKind},
	MetricModelDuration:                             {AttrGenAISystem, AttrGenAIOperationName},
	MetricToolCallsTotal:                            {AttrToolName, AttrToolStatus, AttrToolPolicyOutcome, AttrToolApproval, AttrToolExecutor, AttrToolOutputBucket},
	MetricToolCallDuration:                          {AttrToolName, AttrToolStatus, AttrToolPolicyOutcome, AttrToolApproval, AttrToolExecutor, AttrToolOutputBucket},
	MetricMemoryRecallsTotal:                        {AttrRecallOutcome, AttrRecallMode, AttrRecallModelSystem},
	MetricMemoryRecallDuration:                      {AttrRecallOutcome},
	MetricMemoryRecallDocuments:                     {AttrRecallOutcome},
	MetricMCPCallsTotal:                             {AttrMCPServer, AttrMCPTransport, AttrMCPProtocol, AttrMCPTool, AttrMCPOutcome, AttrMCPCode},
	MetricMCPCallDuration:                           {AttrMCPServer, AttrMCPProtocol, AttrMCPOutcome},
	MetricMCPResponseSize:                           {AttrMCPServer, AttrMCPProtocol, AttrMCPOutcome},
	MetricChildSpawnsTotal:                          {AttrChildResult},
	MetricChildSettlesTotal:                         {AttrChildState, AttrChildResult},
	MetricChildActive:                               {AttrChildState},
	MetricChildBudgetTokens:                         nil,
	MetricChildBudgetCost:                           nil,
	MetricProfileExtractionsTotal:                   {AttrProfileResult},
	MetricProfileExtractionQueueAge:                 {AttrProfileResult},
	MetricProfileFactsCount:                         {AttrProfileStatus, AttrProfileCategory},
	MetricVisionOperationsTotal:                     {AttrVisionOperation, AttrVisionResult, AttrVisionMIME, AttrVisionVersion, AttrVisionProtocol, AttrVisionImages, AttrVisionSizeBucket, AttrVisionPixelsBucket, AttrVisionDimensionBucket},
	MetricCodeRunsTotal:                             {AttrCodeRuntime, AttrCodeResultClass, AttrCodePhase},
	MetricCodeRunDuration:                           {AttrCodeRuntime, AttrCodeResultClass, AttrCodePhase},
	MetricCodeRunCPU:                                {AttrCodeRuntime, AttrCodeResultClass, AttrCodePhase},
	MetricCodeRunOutput:                             {AttrCodeRuntime},
	MetricCodeRunArtifacts:                          {AttrCodeRuntime},
	MetricVisionOperationDuration:                   {AttrVisionOperation, AttrVisionResult, AttrVisionMIME, AttrVisionVersion, AttrVisionProtocol, AttrVisionImages, AttrVisionSizeBucket, AttrVisionPixelsBucket, AttrVisionDimensionBucket},
	MetricToolBrokerTaintReliefTotal:                {AttrAuraToolName, AttrTaintRelief, AttrOutcome},
	MetricToolBrokerTaintedTrustGrantTotal:          {AttrOutcome},
	MetricTurnTaintMarksTotal:                       {AttrTaintSource},
	MetricWorkspaceTaintRecordsTotal:                {AttrWorkspaceTaintKind},
	MetricOperationConfirmationTotal:                {AttrOutcome},
	MetricToolCacheEventsTotal:                      {AttrToolCacheOutcome, AttrToolCacheDomain},
	MetricModelAdaptiveDecisionsTotal:               {AttrModelAdaptiveTier, AttrModelAdaptiveReason, AttrModelAdaptiveEscalated},
	MetricModelEffortDecisionsTotal:                 {AttrModelEffortLevel, AttrModelEffortReason, AttrModelEffortEscalated},
	MetricTurnDoomLoopEventsTotal:                   {AttrTurnDoomLoopStage, AttrTurnDoomLoopKind},
	MetricPluginReloadEventsTotal:                   {AttrPluginReloadAction, AttrPluginReloadOutcome},
	MetricPluginReloadDrainDuration:                 {AttrPluginReloadAction},
	MetricSearchRequestsTotal:                       {AttrSearchProvider, AttrOutcome, AttrSearchFallbackCount},
	MetricSearchProviderAttemptsTotal:               {AttrSearchProvider, AttrOutcome},
	MetricSearchProviderDuration:                    {AttrSearchProvider, AttrOutcome},
	MetricToolOutputOffloadedTotal:                  {AttrToolNameLabel, AttrToolOutputStored},
	MetricToolArtifactInspectTotal:                  {AttrToolNameLabel, AttrOutcome},
	MetricContextMicroCompactMaskedPartsTotal:       {AttrMicroCompactTrigger},
	MetricContextMicroCompactSavedBytesTotal:        nil,
	MetricContextMicroCompactWatermarkAdvancesTotal: {AttrMicroCompactTrigger},
}

func AllowedSpanAttrs(spanName string) []string {
	switch spanName {
	case SpanTurn:
		return turnSpanAttrs
	case SpanModel:
		return modelSpanAttrs
	case SpanTool:
		return toolSpanAttrs
	case SpanMemoryRecall:
		return memoryRecallSpanAttrs
	default:
		return nil
	}
}

func AllowedMetricLabels(metricName string) []string {
	return metricLabelAttrs[metricName]
}
