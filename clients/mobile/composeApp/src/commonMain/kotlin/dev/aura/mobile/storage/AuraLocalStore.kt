package dev.aura.mobile.storage

import dev.aura.mobile.protocol.ActivityRunsResponse
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.CommandCatalogSnapshot
import dev.aura.mobile.protocol.NodeEventFrame
import dev.aura.mobile.protocol.NodeGeofence
import dev.aura.mobile.protocol.NodeNotificationFilter
import dev.aura.mobile.protocol.SessionSummary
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
    val state: OutboxState = OutboxState.QUEUED,
    val attempts: Int = 0,
    val createdAtMs: Long,
    val lastError: String? = null,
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

    suspend fun wipeAll()
}
