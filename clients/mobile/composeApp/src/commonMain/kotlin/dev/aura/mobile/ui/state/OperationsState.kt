package dev.aura.mobile.ui.state

import dev.aura.mobile.protocol.CronJobItem
import dev.aura.mobile.protocol.CronRunItem
import dev.aura.mobile.protocol.FederationPeerItem
import dev.aura.mobile.protocol.FederationTaskItem
import dev.aura.mobile.protocol.HandoffItem
import dev.aura.mobile.protocol.McpServerItem
import dev.aura.mobile.protocol.MemoryEntryItem
import dev.aura.mobile.protocol.OperationPreviewView
import dev.aura.mobile.protocol.PluginItem
import dev.aura.mobile.protocol.ProfileFactItem
import dev.aura.mobile.protocol.WorkflowProposalItem
import dev.aura.mobile.protocol.WorkflowRunItem
import kotlinx.serialization.json.JsonElement

enum class OperationsHubTab(val label: String) {
    HANDOFFS("Handoffs"),
    WORKFLOWS("Workflows"),
    SCHEDULES("Schedules"),
    MEMORY_PROFILE("Memory & Profile"),
}

enum class InboxTab(val label: String) {
    APPROVALS("Approvals"),
    UPDATES("Updates"),
}

enum class WorkflowProposalAction {
    INSPECT,
    REJECT,
    APPROVE,
}

fun workflowProposalActionsFor(item: WorkflowProposalItem): List<WorkflowProposalAction> =
    if (item.isPendingDecision) {
        listOf(
            WorkflowProposalAction.INSPECT,
            WorkflowProposalAction.REJECT,
            WorkflowProposalAction.APPROVE,
        )
    } else {
        listOf(WorkflowProposalAction.INSPECT)
    }

enum class IntegrationsTab(val label: String) {
    PLUGINS("Plugins"),
    MCP("MCP"),
    FEDERATION("Federation"),
}

data class OperationsHubState(
    val activeTab: OperationsHubTab = OperationsHubTab.HANDOFFS,
    val loading: Boolean = false,
    val error: String? = null,
    val handoffs: List<HandoffItem> = emptyList(),
    val workflowRuns: List<WorkflowRunItem> = emptyList(),
    val workflowProposals: List<WorkflowProposalItem> = emptyList(),
    val cronJobs: List<CronJobItem> = emptyList(),
    val cronRunsByJobId: Map<String, List<CronRunItem>> = emptyMap(),
    val expandedCronJobIds: Set<String> = emptySet(),
    val loadingCronRunsJobId: String? = null,
    val pollingCronJobId: String? = null,
    val memoryQuery: String = "",
    val memoryEntries: List<MemoryEntryItem> = emptyList(),
    val memorySearching: Boolean = false,
    val profileFacts: List<ProfileFactItem> = emptyList(),
    val memorySovereign: MemorySovereignState = MemorySovereignState(),
    val busyActionId: String? = null,
) {
    fun hasContentForActiveTab(): Boolean = when (activeTab) {
        OperationsHubTab.HANDOFFS -> handoffs.isNotEmpty()
        OperationsHubTab.WORKFLOWS -> workflowRuns.isNotEmpty() || workflowProposals.isNotEmpty()
        OperationsHubTab.SCHEDULES -> cronJobs.isNotEmpty()
        OperationsHubTab.MEMORY_PROFILE -> memoryEntries.isNotEmpty() || profileFacts.isNotEmpty()
    }
    fun tabBadgeCount(tab: OperationsHubTab): Int = when (tab) {
        OperationsHubTab.HANDOFFS -> handoffs.count {
            it.state.equals("open", ignoreCase = true) || it.state.isBlank()
        }
        OperationsHubTab.WORKFLOWS -> workflowProposals.count { it.isPendingDecision } +
            workflowRuns.count { it.isWaitingApproval }
        OperationsHubTab.SCHEDULES -> cronJobs.count { it.tainted }
        OperationsHubTab.MEMORY_PROFILE -> profileFacts.count {
            it.conflict || it.status.lowercase() in setOf("candidate", "unverified", "conflict", "pending")
        }
    }

    val badgeCount: Int
        get() = tabBadgeCount(OperationsHubTab.HANDOFFS) +
            tabBadgeCount(OperationsHubTab.WORKFLOWS) +
            tabBadgeCount(OperationsHubTab.MEMORY_PROFILE)
}

data class IntegrationsHubState(
    val activeTab: IntegrationsTab = IntegrationsTab.PLUGINS,
    val loading: Boolean = false,
    val error: String? = null,
    val plugins: List<PluginItem> = emptyList(),
    val mcpServers: List<McpServerItem> = emptyList(),
    val federationAvailable: Boolean = false,
    val federationPeers: List<FederationPeerItem> = emptyList(),
    val federationTasks: List<FederationTaskItem> = emptyList(),
    val busyItemId: String? = null,
)

data class OperationConfirmSheetState(
    val operationId: String,
    val title: String = "",
    val preview: OperationPreviewView? = null,
    val loadingPreview: Boolean = false,
    val submitting: Boolean = false,
    val forceRefreshChallenge: Boolean = false,
    val staleWarning: String? = null,
    val error: String? = null,
    val input: JsonElement? = null,
    val sessionId: String? = null,
    val onSuccessRefreshTarget: String? = null,
)

data class OperationDetailSheetState(
    val title: String,
    val subtitle: String = "",
    val lines: List<String> = emptyList(),
    val untrusted: Boolean = false,
    val loading: Boolean = false,
)
