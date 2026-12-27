package dev.aura.mobile.storage

import dev.aura.mobile.protocol.ActivityRunsResponse
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.CommandCatalogSnapshot
import dev.aura.mobile.protocol.InboxCachedSnapshot
import dev.aura.mobile.protocol.ListProjectsResponse
import dev.aura.mobile.protocol.NodeEventFrame
import dev.aura.mobile.protocol.NodeGeofence
import dev.aura.mobile.protocol.NodeNotificationFilter
import dev.aura.mobile.protocol.SendMessageAboutPayload
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.protocol.TeamCachedSnapshot
import dev.aura.mobile.protocol.TurnEvent
import kotlinx.serialization.Serializable

@Serializable
enum class OutboxState {
    QUEUED,
    SENDING,
    SENT,
    FAILED,
}

@Serializable
data class OutboxMessage(
    val idempotencyKey: String,
    val sessionId: String,
    val text: String,
    val attachmentIds: List<String> = emptyList(),
    val tierHint: String? = null,
    val effortHint: String? = null,
    val skill: String? = null,
    val projectId: String? = null,
    val about: SendMessageAboutPayload? = null,
    val state: OutboxState = OutboxState.QUEUED,
    val attempts: Int = 0,
    val createdAtMs: Long,
    val lastError: String? = null,
)

@Serializable
data class MeshKeyEpochRecord(
    val epoch: Long,
    val cryptoSuite: String,
    val unwrappedKeyB64: String,
    val createdAtMs: Long,
)

@Serializable
data class MeshCausalEntryRecord(
    val entryId: String,
    val originNodeId: String,
    val senderSeq: Long,
    val keyEpoch: Long,
    val hlcTs: String,
    val streamKind: String,
    val payloadSha256: String,
    val appliedAtMs: Long,
)

@Serializable
data class MeshPendingCausalRecord(
    val entryId: String,
    val originNodeId: String,
    val senderSeq: Long,
    val missingParentsJson: String,
    val envelopeB64: String,
    val receivedAtMs: Long,
)

@Serializable
data class MeshSyncCursorRecord(
    val peerNodeId: String,
    val lastAckedHlc: String,
    val lastSenderSeq: Long,
    val lastRelaySeq: Long,
    val updatedAtMs: Long,
)

@Serializable
data class EdgeTriageOutboxRecord(
    val eventId: String,
    val payloadJson: String,
    val createdAtMs: Long,
)

@Serializable
data class LocalSlmModelRecord(
    val modelId: String,
    val displayName: String,
    val filePath: String,
    val sha256: String,
    val sizeBytes: Long,
    val active: Boolean = false,
    val installedAtMs: Long = 0L,
)

interface AuraLocalStore {
    suspend fun upsertSessions(sessions: List<SessionSummary>)
    suspend fun listSessions(): List<SessionSummary>
    suspend fun deleteSession(sessionId: String) = Unit
    suspend fun upsertEvents(sessionId: String, events: List<TurnEvent>)
    suspend fun listEvents(sessionId: String): List<TurnEvent>
    suspend fun latestEventSequence(sessionId: String): Long

    suspend fun replaceOpenApprovals(approvals: List<ApprovalCardView>)
    suspend fun upsertApproval(approval: ApprovalCardView)
    suspend fun listApprovals(): List<ApprovalCardView>

    suspend fun replaceOpenClarifications(clarifications: List<ClarificationView>)
    suspend fun upsertClarification(clarification: ClarificationView)
    suspend fun listClarifications(): List<ClarificationView>

    suspend fun enqueueOutbox(message: OutboxMessage)
    suspend fun listPendingOutbox(): List<OutboxMessage>
    suspend fun listOutboxForSession(sessionId: String): List<OutboxMessage>
    suspend fun markOutboxState(idempotencyKey: String, state: OutboxState, attempts: Int, lastError: String? = null)
    suspend fun deleteOutbox(idempotencyKey: String)

    suspend fun enqueueNodeEvent(event: NodeEventFrame) = Unit
    suspend fun listPendingNodeEvents(limit: Int = 100): List<NodeEventFrame> = emptyList()
    suspend fun deleteNodeEvent(dedupeKey: String) = Unit

    suspend fun upsertNodeGeofence(geofence: NodeGeofence) = Unit
    suspend fun listNodeGeofences(): List<NodeGeofence> = emptyList()
    suspend fun deleteNodeGeofence(placeId: String) = Unit

    suspend fun upsertNodeNotificationFilter(filter: NodeNotificationFilter) = Unit
    suspend fun listNodeNotificationFilters(): List<NodeNotificationFilter> = emptyList()
    suspend fun deleteNodeNotificationFilter(packageName: String) = Unit

    suspend fun saveCommandCatalog(snapshot: CommandCatalogSnapshot) = Unit
    suspend fun loadCommandCatalog(): CommandCatalogSnapshot? = null

    suspend fun saveActivitySnapshot(snapshot: ActivityRunsResponse, updatedAtMs: Long = 0L) = Unit
    suspend fun loadActivitySnapshot(): ActivityRunsResponse? = null

    suspend fun saveProjectsSnapshot(snapshot: ListProjectsResponse, updatedAtMs: Long = 0L) = Unit
    suspend fun loadProjectsSnapshot(): ListProjectsResponse? = null

    suspend fun saveInboxSnapshot(view: String, snapshot: InboxCachedSnapshot) = Unit
    suspend fun loadInboxSnapshot(view: String): InboxCachedSnapshot? = null

    suspend fun saveTeamSnapshot(snapshot: TeamCachedSnapshot) = Unit
    suspend fun loadTeamSnapshot(): TeamCachedSnapshot? = null

    suspend fun upsertMeshKeyEpoch(record: MeshKeyEpochRecord) = Unit
    suspend fun getMeshKeyEpoch(epoch: Long): MeshKeyEpochRecord? = null
    suspend fun listMeshKeyEpochs(): List<MeshKeyEpochRecord> = emptyList()

    suspend fun upsertMeshCausalEntry(record: MeshCausalEntryRecord) = Unit
    suspend fun hasMeshCausalEntry(entryId: String): Boolean = false
    suspend fun listMeshCausalEntries(): List<MeshCausalEntryRecord> = emptyList()

    suspend fun upsertMeshPendingCausal(record: MeshPendingCausalRecord) = Unit
    suspend fun listMeshPendingCausal(): List<MeshPendingCausalRecord> = emptyList()
    suspend fun deleteMeshPendingCausal(entryId: String) = Unit

    suspend fun upsertMeshSyncCursor(record: MeshSyncCursorRecord) = Unit
    suspend fun getMeshSyncCursor(peerNodeId: String): MeshSyncCursorRecord? = null
    suspend fun listMeshSyncCursors(): List<MeshSyncCursorRecord> = emptyList()

    suspend fun purgeTombstonedTarget(targetKind: String, targetId: String) = Unit

    suspend fun enqueueEdgeTriageOutbox(record: EdgeTriageOutboxRecord) = Unit
    suspend fun listEdgeTriageOutbox(limit: Int = 100): List<EdgeTriageOutboxRecord> = emptyList()
    suspend fun deleteEdgeTriageOutbox(eventId: String) = Unit

    suspend fun upsertLocalSlmModel(record: LocalSlmModelRecord) = Unit
    suspend fun listLocalSlmModels(): List<LocalSlmModelRecord> = emptyList()
    suspend fun setActiveLocalSlmModel(modelId: String?) = Unit
    suspend fun deleteLocalSlmModel(modelId: String) = Unit

    suspend fun wipeAll()
}
