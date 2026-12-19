package dev.aura.mobile.ui.state

import dev.aura.mobile.crypto.ActionReceiptPayload
import dev.aura.mobile.crypto.ReceiptVerificationOutcome
import dev.aura.mobile.mesh.MeshTransportMode
import dev.aura.mobile.protocol.AmbientNodeItem
import dev.aura.mobile.protocol.AmbientRuleItem
import dev.aura.mobile.protocol.ArchiveTombstoneReceipt
import dev.aura.mobile.protocol.ConstitutionStatusView
import dev.aura.mobile.protocol.DelegationGrantItem
import dev.aura.mobile.protocol.MemoryConsolidateResult
import dev.aura.mobile.protocol.MemoryGraphEntityItem
import dev.aura.mobile.protocol.MemoryPlaybookItem
import dev.aura.mobile.protocol.MeshStatusView
import dev.aura.mobile.protocol.PrivacyScrubTestResult
import dev.aura.mobile.protocol.PrivacyStatusView
import dev.aura.mobile.protocol.TrustLadderRowItem
import dev.aura.mobile.storage.LocalSlmModelRecord

enum class MemorySovereignSubTab(val label: String) {
    SEARCH_PROFILE("Search"),
    GRAPH("Graph"),
    PLAYBOOKS("Playbooks"),
    MAINTENANCE("Vault"),
}

enum class PlaybookStatusFilter(val label: String, val wireValue: String) {
    QUARANTINED("Quarantined", "quarantined"),
    VERIFIED("Verified", "verified"),
    ACTIVE("Active", "active"),
    RETIRED("Retired", "retired"),
}

data class MemorySovereignState(
    val activeSubTab: MemorySovereignSubTab = MemorySovereignSubTab.SEARCH_PROFILE,
    val graphAvailable: Boolean = false,
    val playbooksAvailable: Boolean = false,
    val archiveForgetAvailable: Boolean = false,
    val graphQuery: String = "",
    val graphSearching: Boolean = false,
    val graphEntities: List<MemoryGraphEntityItem> = emptyList(),
    val consolidating: Boolean = false,
    val ignoreIdleOnConsolidate: Boolean = false,
    val lastConsolidateResult: MemoryConsolidateResult? = null,
    val playbookFilter: PlaybookStatusFilter = PlaybookStatusFilter.QUARANTINED,
    val playbooksLoading: Boolean = false,
    val playbooks: List<MemoryPlaybookItem> = emptyList(),
    val inspectingPlaybook: MemoryPlaybookItem? = null,
    val lastTombstoneReceipt: ArchiveTombstoneReceipt? = null,
    val rebuildIndicesBusy: Boolean = false,
    val rebuildIndicesStatus: String? = null,
    val error: String? = null,
)

enum class FiduciaryTab(val label: String) {
    CONSTITUTION("Constitution"),
    TRUST_CIRCLES("Trust & Circles"),
    ESTATE("Estate"),
    DELEGATION("Delegation"),
}

data class FiduciaryCenterState(
    val activeTab: FiduciaryTab = FiduciaryTab.CONSTITUTION,
    val loading: Boolean = false,
    val busyAction: String? = null,
    val error: String? = null,
    val constitution: ConstitutionStatusView = ConstitutionStatusView(),
    val trustRows: List<TrustLadderRowItem> = emptyList(),
    val grants: List<DelegationGrantItem> = emptyList(),
    val receipts: List<ActionReceiptPayload> = emptyList(),
    val inspectingReceipt: ActionReceiptPayload? = null,
    val localReceiptVerification: ReceiptVerificationOutcome? = null,
    val serverReceiptVerified: Boolean? = null,
    val serverReceiptVerifyMessage: String? = null,
    val showEstateCheckinSheet: Boolean = false,
) {
    val attentionCount: Int
        get() {
            var count = 0
            if (constitution.halted) count++
            if (constitution.estate?.deadManState == "challenge_pending") count++
            count += trustRows.count { !it.signatureValid }
            return count
        }
}

enum class AmbientFleetTab(val label: String) {
    THIS_DEVICE("This Device"),
    NODE_FLEET("Node Fleet"),
    AMBIENT_RULES("Ambient Rules"),
}

data class AmbientFleetState(
    val activeTab: AmbientFleetTab = AmbientFleetTab.THIS_DEVICE,
    val ambientAvailable: Boolean = false,
    val loading: Boolean = false,
    val busyNodeId: String? = null,
    val error: String? = null,
    val nodes: List<AmbientNodeItem> = emptyList(),
    val rules: List<AmbientRuleItem> = emptyList(),
)

data class PrivacyEdgeState(
    val privacyAvailable: Boolean = false,
    val loading: Boolean = false,
    val error: String? = null,
    val status: PrivacyStatusView = PrivacyStatusView(),
    val testingScrub: Boolean = false,
    val lastScrubResult: PrivacyScrubTestResult? = null,
    val installedModels: List<LocalSlmModelRecord> = emptyList(),
    val slmAvailabilityReason: String = "No local SLM model loaded",
    val slmReady: Boolean = false,
    val pauseOnLowBattery: Boolean = true,
    val pendingEdgeTriageCount: Int = 0,
    val lastOfflineAdvisory: String? = null,
) {
    fun effectiveModeForPersona(personaId: String): String =
        status.personas.firstOrNull { it.personaId == personaId }?.effectiveMode
            ?: status.personas.firstOrNull()?.effectiveMode
            ?: if (status.egressScrubEnabled) "scrub_cloud" else "hybrid"
}

data class MeshSyncState(
    val meshAvailable: Boolean = false,
    val loading: Boolean = false,
    val syncing: Boolean = false,
    val busyPeerId: String? = null,
    val error: String? = null,
    val status: MeshStatusView = MeshStatusView(),
    val transportMode: MeshTransportMode = MeshTransportMode.DIRECT_WS,
    val localWithholdingSuspected: Boolean = false,
) {
    val withholdingAlert: Boolean
        get() = status.withholdingSuspected || localWithholdingSuspected
}
