package dev.aura.mobile.storage

import android.content.ContentValues
import android.content.Context
import dev.aura.mobile.protocol.ActivityRunsResponse
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.CommandCatalog
import dev.aura.mobile.protocol.CommandCatalogSnapshot
import dev.aura.mobile.protocol.InboxCachedSnapshot
import dev.aura.mobile.protocol.ListProjectsResponse
import dev.aura.mobile.protocol.NodeEventFrame
import dev.aura.mobile.protocol.NodeGeofence
import dev.aura.mobile.protocol.NodeNotificationFilter
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.protocol.TeamCachedSnapshot
import dev.aura.mobile.protocol.TurnEvent
import dev.aura.mobile.security.AndroidSecureCredentialStore
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import net.zetetic.database.sqlcipher.SQLiteDatabase
import net.zetetic.database.sqlcipher.SQLiteOpenHelper
import java.io.File

class AndroidEncryptedLocalStore(
    context: Context,
    private val credentialStore: AndroidSecureCredentialStore,
) : AuraLocalStore, AutoCloseable {
    companion object {
        private const val DB_NAME = "aura_mobile_encrypted.db"
        private const val DB_VERSION = 2
    }

    private val appContext = context.applicationContext
    private val mutex = Mutex()
    private val helperLock = Any()
    private var helper: DbHelper? = null

    private suspend fun db(): SQLiteDatabase {
        synchronized(helperLock) {
            val existing = helper
            if (existing != null) return existing.writableDatabase
        }
        System.loadLibrary("sqlcipher")
        val passphrase = credentialStore.loadOrCreateDatabasePassphrase()
        return synchronized(helperLock) {
            val existing = helper
            if (existing != null) {
                existing.writableDatabase
            } else {
                val created = DbHelper(appContext, passphrase)
                helper = created
                created.writableDatabase
            }
        }
    }

    override fun close() {
        val current = synchronized(helperLock) {
            val h = helper
            helper = null
            h
        }
        runCatching { current?.close() }
    }

    override suspend fun upsertSessions(sessions: List<SessionSummary>) = mutex.withLock {
        withContext(Dispatchers.IO) {
            val d = db()
            d.beginTransaction()
            try {
                for (s in sessions) {
                    val cv = ContentValues().apply {
                        put("id", s.id)
                        put("updated_at", s.updatedAt)
                        put("payload_json", AuraWireJson.encodeToString(SessionSummary.serializer(), s))
                    }
                    d.insertWithOnConflict("sessions", null, cv, SQLiteDatabase.CONFLICT_REPLACE)
                }
                d.setTransactionSuccessful()
            } finally {
                d.endTransaction()
            }
        }
    }

    override suspend fun listSessions(): List<SessionSummary> = mutex.withLock {
        withContext(Dispatchers.IO) {
            val out = mutableListOf<SessionSummary>()
            db().rawQuery("SELECT payload_json FROM sessions ORDER BY updated_at DESC, id DESC", null).use { c ->
                while (c.moveToNext()) {
                    out.add(AuraWireJson.decodeFromString(SessionSummary.serializer(), c.getString(0)))
                }
            }
            out
        }
    }

    override suspend fun deleteSession(sessionId: String) = mutex.withLock {
        withContext(Dispatchers.IO) {
            val d = db()
            d.beginTransaction()
            try {
                d.delete("outbox", "session_id = ?", arrayOf(sessionId))
                d.delete("events", "session_id = ?", arrayOf(sessionId))
                d.delete("sessions", "id = ?", arrayOf(sessionId))
                d.setTransactionSuccessful()
            } finally {
                d.endTransaction()
            }
        }
    }

    override suspend fun upsertEvents(sessionId: String, events: List<TurnEvent>) = mutex.withLock {
        withContext(Dispatchers.IO) {
            val d = db()
            d.beginTransaction()
            try {
                for (ev in events) {
                    val cv = ContentValues().apply {
                        put("session_id", sessionId)
                        put("sequence", ev.sequence)
                        put("payload_json", AuraWireJson.encodeToString(TurnEvent.serializer(), ev))
                    }
                    d.insertWithOnConflict("events", null, cv, SQLiteDatabase.CONFLICT_REPLACE)
                }
                d.setTransactionSuccessful()
            } finally {
                d.endTransaction()
            }
        }
    }

    override suspend fun listEvents(sessionId: String): List<TurnEvent> = mutex.withLock {
        withContext(Dispatchers.IO) {
            val out = mutableListOf<TurnEvent>()
            db().rawQuery(
                "SELECT payload_json FROM events WHERE session_id = ? ORDER BY sequence ASC",
                arrayOf(sessionId),
            ).use { c ->
                while (c.moveToNext()) {
                    out.add(AuraWireJson.decodeFromString(TurnEvent.serializer(), c.getString(0)))
                }
            }
            out
        }
    }

    override suspend fun latestEventSequence(sessionId: String): Long = mutex.withLock {
        withContext(Dispatchers.IO) {
            db().rawQuery(
                "SELECT COALESCE(MAX(sequence), 0) FROM events WHERE session_id = ?",
                arrayOf(sessionId),
            ).use { c ->
                if (c.moveToFirst()) c.getLong(0) else 0L
            }
        }
    }

    override suspend fun replaceOpenApprovals(approvals: List<ApprovalCardView>) = mutex.withLock {
        withContext(Dispatchers.IO) {
            val d = db()
            d.beginTransaction()
            try {
                d.delete("approvals", "state IN ('opening', 'pending')", null)
                for (a in approvals) {
                    val cv = ContentValues().apply {
                        put("token_id", a.tokenId)
                        put("state", a.state)
                        put("created_at", a.createdAt)
                        put("payload_json", AuraWireJson.encodeToString(ApprovalCardView.serializer(), a))
                    }
                    d.insertWithOnConflict("approvals", null, cv, SQLiteDatabase.CONFLICT_REPLACE)
                }
                d.setTransactionSuccessful()
            } finally {
                d.endTransaction()
            }
        }
    }

    override suspend fun upsertApproval(approval: ApprovalCardView) = mutex.withLock {
        withContext(Dispatchers.IO) {
            val cv = ContentValues().apply {
                put("token_id", approval.tokenId)
                put("state", approval.state)
                put("created_at", approval.createdAt)
                put("payload_json", AuraWireJson.encodeToString(ApprovalCardView.serializer(), approval))
            }
            db().insertWithOnConflict("approvals", null, cv, SQLiteDatabase.CONFLICT_REPLACE)
            Unit
        }
    }

    override suspend fun listApprovals(): List<ApprovalCardView> = mutex.withLock {
        withContext(Dispatchers.IO) {
            val out = mutableListOf<ApprovalCardView>()
            db().rawQuery("SELECT payload_json FROM approvals ORDER BY created_at DESC", null).use { c ->
                while (c.moveToNext()) {
                    out.add(AuraWireJson.decodeFromString(ApprovalCardView.serializer(), c.getString(0)))
                }
            }
            out
        }
    }

    override suspend fun replaceOpenClarifications(clarifications: List<ClarificationView>) = mutex.withLock {
        withContext(Dispatchers.IO) {
            val d = db()
            d.beginTransaction()
            try {
                d.delete("clarifications", "state IN ('opening', 'pending')", null)
                for (cl in clarifications) {
                    val cv = ContentValues().apply {
                        put("token_id", cl.tokenId)
                        put("state", cl.state)
                        put("created_at", cl.createdAt)
                        put("payload_json", AuraWireJson.encodeToString(ClarificationView.serializer(), cl))
                    }
                    d.insertWithOnConflict("clarifications", null, cv, SQLiteDatabase.CONFLICT_REPLACE)
                }
                d.setTransactionSuccessful()
            } finally {
                d.endTransaction()
            }
        }
    }

    override suspend fun upsertClarification(clarification: ClarificationView) = mutex.withLock {
        withContext(Dispatchers.IO) {
            val cv = ContentValues().apply {
                put("token_id", clarification.tokenId)
                put("state", clarification.state)
                put("created_at", clarification.createdAt)
                put("payload_json", AuraWireJson.encodeToString(ClarificationView.serializer(), clarification))
            }
            db().insertWithOnConflict("clarifications", null, cv, SQLiteDatabase.CONFLICT_REPLACE)
            Unit
        }
    }

    override suspend fun listClarifications(): List<ClarificationView> = mutex.withLock {
        withContext(Dispatchers.IO) {
            val out = mutableListOf<ClarificationView>()
            db().rawQuery("SELECT payload_json FROM clarifications ORDER BY created_at DESC", null).use { c ->
                while (c.moveToNext()) {
                    out.add(AuraWireJson.decodeFromString(ClarificationView.serializer(), c.getString(0)))
                }
            }
            out
        }
    }

    override suspend fun enqueueOutbox(message: OutboxMessage) = mutex.withLock {
        withContext(Dispatchers.IO) {
            val cv = ContentValues().apply {
                put("idempotency_key", message.idempotencyKey)
                put("session_id", message.sessionId)
                put("state", message.state.name)
                put("created_at_ms", message.createdAtMs)
                put("effort_hint", message.effortHint.orEmpty())
                put("payload_json", AuraWireJson.encodeToString(OutboxMessage.serializer(), message))
            }
            db().insertWithOnConflict("outbox", null, cv, SQLiteDatabase.CONFLICT_REPLACE)
            Unit
        }
    }

    override suspend fun listPendingOutbox(): List<OutboxMessage> = mutex.withLock {
        withContext(Dispatchers.IO) {
            val out = mutableListOf<OutboxMessage>()
            db().rawQuery(
                "SELECT payload_json FROM outbox WHERE state IN ('QUEUED', 'SENDING') ORDER BY created_at_ms ASC",
                null,
            ).use { c ->
                while (c.moveToNext()) {
                    out.add(AuraWireJson.decodeFromString(OutboxMessage.serializer(), c.getString(0)))
                }
            }
            out
        }
    }

    override suspend fun listOutboxForSession(sessionId: String): List<OutboxMessage> = mutex.withLock {
        withContext(Dispatchers.IO) {
            val out = mutableListOf<OutboxMessage>()
            db().rawQuery(
                "SELECT payload_json FROM outbox WHERE session_id = ? AND state != 'SENT' ORDER BY created_at_ms ASC",
                arrayOf(sessionId),
            ).use { c ->
                while (c.moveToNext()) {
                    out.add(AuraWireJson.decodeFromString(OutboxMessage.serializer(), c.getString(0)))
                }
            }
            out
        }
    }

    override suspend fun markOutboxState(
        idempotencyKey: String,
        state: OutboxState,
        attempts: Int,
        lastError: String?,
    ) = mutex.withLock {
        withContext(Dispatchers.IO) {
            val existing = db().rawQuery(
                "SELECT payload_json FROM outbox WHERE idempotency_key = ?",
                arrayOf(idempotencyKey),
            ).use { c ->
                if (c.moveToFirst()) AuraWireJson.decodeFromString(OutboxMessage.serializer(), c.getString(0)) else null
            } ?: return@withContext

            val updated = existing.copy(state = state, attempts = attempts, lastError = lastError)
            val cv = ContentValues().apply {
                put("state", state.name)
                put("payload_json", AuraWireJson.encodeToString(OutboxMessage.serializer(), updated))
            }
            db().update("outbox", cv, "idempotency_key = ?", arrayOf(idempotencyKey))
            Unit
        }
    }

    override suspend fun deleteOutbox(idempotencyKey: String) = mutex.withLock {
        withContext(Dispatchers.IO) {
            db().delete("outbox", "idempotency_key = ?", arrayOf(idempotencyKey))
            Unit
        }
    }

    override suspend fun enqueueNodeEvent(event: NodeEventFrame) = mutex.withLock {
        withContext(Dispatchers.IO) {
            val cv = ContentValues().apply {
                put("dedupe_key", event.dedupeKey)
                put("occurred_at", event.occurredAt)
                put("payload_json", AuraWireJson.encodeToString(NodeEventFrame.serializer(), event))
            }
            db().insertWithOnConflict("node_event_outbox", null, cv, SQLiteDatabase.CONFLICT_IGNORE)
            Unit
        }
    }

    override suspend fun listPendingNodeEvents(limit: Int): List<NodeEventFrame> = mutex.withLock {
        withContext(Dispatchers.IO) {
            val out = mutableListOf<NodeEventFrame>()
            db().rawQuery(
                "SELECT payload_json FROM node_event_outbox ORDER BY occurred_at ASC LIMIT ?",
                arrayOf(limit.coerceIn(1, 100).toString()),
            ).use { c ->
                while (c.moveToNext()) {
                    out += AuraWireJson.decodeFromString(NodeEventFrame.serializer(), c.getString(0))
                }
            }
            out
        }
    }

    override suspend fun deleteNodeEvent(dedupeKey: String) = mutex.withLock {
        withContext(Dispatchers.IO) {
            db().delete("node_event_outbox", "dedupe_key = ?", arrayOf(dedupeKey))
            Unit
        }
    }

    override suspend fun upsertNodeGeofence(geofence: NodeGeofence) = mutex.withLock {
        withContext(Dispatchers.IO) {
            val cv = ContentValues().apply {
                put("place_id", geofence.placeId)
                put("name", geofence.name)
                put("latitude", geofence.latitude)
                put("longitude", geofence.longitude)
                put("radius_meters", geofence.radiusMeters)
                put("updated_at_ms", geofence.updatedAtMs)
            }
            db().insertWithOnConflict("node_geofence", null, cv, SQLiteDatabase.CONFLICT_REPLACE)
            Unit
        }
    }

    override suspend fun listNodeGeofences(): List<NodeGeofence> = mutex.withLock {
        withContext(Dispatchers.IO) {
            val out = mutableListOf<NodeGeofence>()
            db().rawQuery(
                "SELECT place_id, name, latitude, longitude, radius_meters, updated_at_ms FROM node_geofence ORDER BY name ASC",
                null,
            ).use { c ->
                while (c.moveToNext()) {
                    out += NodeGeofence(
                        placeId = c.getString(0),
                        name = c.getString(1),
                        latitude = c.getDouble(2),
                        longitude = c.getDouble(3),
                        radiusMeters = c.getDouble(4),
                        updatedAtMs = c.getLong(5),
                    )
                }
            }
            out
        }
    }

    override suspend fun deleteNodeGeofence(placeId: String) = mutex.withLock {
        withContext(Dispatchers.IO) {
            db().delete("node_geofence", "place_id = ?", arrayOf(placeId))
            Unit
        }
    }

    override suspend fun upsertNodeNotificationFilter(filter: NodeNotificationFilter) = mutex.withLock {
        withContext(Dispatchers.IO) {
            val cv = ContentValues().apply {
                put("package_name", filter.packageName)
                put("mode", filter.mode)
                put("updated_at_ms", filter.updatedAtMs)
            }
            db().insertWithOnConflict("node_notification_filter", null, cv, SQLiteDatabase.CONFLICT_REPLACE)
            Unit
        }
    }

    override suspend fun listNodeNotificationFilters(): List<NodeNotificationFilter> = mutex.withLock {
        withContext(Dispatchers.IO) {
            val out = mutableListOf<NodeNotificationFilter>()
            db().rawQuery(
                "SELECT package_name, mode, updated_at_ms FROM node_notification_filter ORDER BY package_name ASC",
                null,
            ).use { c ->
                while (c.moveToNext()) {
                    out += NodeNotificationFilter(
                        packageName = c.getString(0),
                        mode = c.getString(1),
                        updatedAtMs = c.getLong(2),
                    )
                }
            }
            out
        }
    }

    override suspend fun deleteNodeNotificationFilter(packageName: String) = mutex.withLock {
        withContext(Dispatchers.IO) {
            db().delete("node_notification_filter", "package_name = ?", arrayOf(packageName))
            Unit
        }
    }

    override suspend fun saveCommandCatalog(snapshot: CommandCatalogSnapshot) = mutex.withLock {
        withContext(Dispatchers.IO) {
            val cv = ContentValues().apply {
                put("id", "default")
                put("etag", snapshot.etag)
                put("payload_json", AuraWireJson.encodeToString(CommandCatalog.serializer(), snapshot.catalog))
                put("updated_at_ms", snapshot.updatedAtMs)
            }
            db().insertWithOnConflict("command_catalog_cache", null, cv, SQLiteDatabase.CONFLICT_REPLACE)
            Unit
        }
    }

    override suspend fun loadCommandCatalog(): CommandCatalogSnapshot? = mutex.withLock {
        withContext(Dispatchers.IO) {
            db().rawQuery(
                "SELECT etag, payload_json, updated_at_ms FROM command_catalog_cache WHERE id = 'default'",
                null,
            ).use { c ->
                if (!c.moveToFirst()) return@use null
                val etag = c.getString(0)
                val catalog = AuraWireJson.decodeFromString(CommandCatalog.serializer(), c.getString(1))
                val updatedAtMs = c.getLong(2)
                CommandCatalogSnapshot(etag = etag, catalog = catalog, updatedAtMs = updatedAtMs)
            }
        }
    }

    override suspend fun saveActivitySnapshot(snapshot: ActivityRunsResponse, updatedAtMs: Long) = mutex.withLock {
        withContext(Dispatchers.IO) {
            val cv = ContentValues().apply {
                put("id", "default")
                put("payload_json", AuraWireJson.encodeToString(ActivityRunsResponse.serializer(), snapshot))
                put("updated_at_ms", updatedAtMs)
            }
            db().insertWithOnConflict("activity_runs_cache", null, cv, SQLiteDatabase.CONFLICT_REPLACE)
            Unit
        }
    }

    override suspend fun loadActivitySnapshot(): ActivityRunsResponse? = mutex.withLock {
        withContext(Dispatchers.IO) {
            db().rawQuery(
                "SELECT payload_json FROM activity_runs_cache WHERE id = 'default'",
                null,
            ).use { c ->
                if (!c.moveToFirst()) return@use null
                runCatching {
                    AuraWireJson.decodeFromString(ActivityRunsResponse.serializer(), c.getString(0))
                }.getOrNull()
            }
        }
    }

    override suspend fun saveProjectsSnapshot(snapshot: ListProjectsResponse, updatedAtMs: Long) = mutex.withLock {
        withContext(Dispatchers.IO) {
            val cv = ContentValues().apply {
                put("id", "default")
                put("payload_json", AuraWireJson.encodeToString(ListProjectsResponse.serializer(), snapshot))
                put("updated_at_ms", updatedAtMs)
            }
            db().insertWithOnConflict("projects_cache", null, cv, SQLiteDatabase.CONFLICT_REPLACE)
            Unit
        }
    }

    override suspend fun loadProjectsSnapshot(): ListProjectsResponse? = mutex.withLock {
        withContext(Dispatchers.IO) {
            db().rawQuery(
                "SELECT payload_json FROM projects_cache WHERE id = 'default'",
                null,
            ).use { c ->
                if (!c.moveToFirst()) return@use null
                runCatching {
                    AuraWireJson.decodeFromString(ListProjectsResponse.serializer(), c.getString(0))
                }.getOrNull()
            }
        }
    }

    override suspend fun saveInboxSnapshot(view: String, snapshot: InboxCachedSnapshot) = mutex.withLock {
        withContext(Dispatchers.IO) {
            val cv = ContentValues().apply {
                put("view", view)
                put("payload_json", AuraWireJson.encodeToString(InboxCachedSnapshot.serializer(), snapshot))
                put("updated_at_ms", snapshot.updatedAtMs)
            }
            db().insertWithOnConflict("inbox_snapshot_cache", null, cv, SQLiteDatabase.CONFLICT_REPLACE)
            Unit
        }
    }

    override suspend fun loadInboxSnapshot(view: String): InboxCachedSnapshot? = mutex.withLock {
        withContext(Dispatchers.IO) {
            db().rawQuery(
                "SELECT payload_json FROM inbox_snapshot_cache WHERE view = ?",
                arrayOf(view),
            ).use { c ->
                if (!c.moveToFirst()) return@use null
                runCatching {
                    AuraWireJson.decodeFromString(InboxCachedSnapshot.serializer(), c.getString(0))
                }.getOrNull()
            }
        }
    }

    override suspend fun saveTeamSnapshot(snapshot: TeamCachedSnapshot) = mutex.withLock {
        withContext(Dispatchers.IO) {
            val cv = ContentValues().apply {
                put("id", "default")
                put("payload_json", AuraWireJson.encodeToString(TeamCachedSnapshot.serializer(), snapshot))
                put("updated_at_ms", snapshot.updatedAtMs)
            }
            db().insertWithOnConflict("team_groups_cache", null, cv, SQLiteDatabase.CONFLICT_REPLACE)
            Unit
        }
    }

    override suspend fun loadTeamSnapshot(): TeamCachedSnapshot? = mutex.withLock {
        withContext(Dispatchers.IO) {
            db().rawQuery(
                "SELECT payload_json FROM team_groups_cache WHERE id = 'default'",
                null,
            ).use { c ->
                if (!c.moveToFirst()) return@use null
                runCatching {
                    AuraWireJson.decodeFromString(TeamCachedSnapshot.serializer(), c.getString(0))
                }.getOrNull()
            }
        }
    }

    override suspend fun upsertMeshKeyEpoch(record: MeshKeyEpochRecord) = mutex.withLock {
        withContext(Dispatchers.IO) {
            val cv = ContentValues().apply {
                put("epoch", record.epoch)
                put("crypto_suite", record.cryptoSuite)
                put("unwrapped_key_b64", record.unwrappedKeyB64)
                put("created_at_ms", record.createdAtMs)
            }
            db().insertWithOnConflict("mesh_key_epoch_cache", null, cv, SQLiteDatabase.CONFLICT_REPLACE)
            Unit
        }
    }

    override suspend fun getMeshKeyEpoch(epoch: Long): MeshKeyEpochRecord? = mutex.withLock {
        withContext(Dispatchers.IO) {
            db().rawQuery(
                "SELECT epoch, crypto_suite, unwrapped_key_b64, created_at_ms FROM mesh_key_epoch_cache WHERE epoch = ?",
                arrayOf(epoch.toString()),
            ).use { c ->
                if (!c.moveToFirst()) return@use null
                MeshKeyEpochRecord(
                    epoch = c.getLong(0),
                    cryptoSuite = c.getString(1),
                    unwrappedKeyB64 = c.getString(2),
                    createdAtMs = c.getLong(3),
                )
            }
        }
    }

    override suspend fun listMeshKeyEpochs(): List<MeshKeyEpochRecord> = mutex.withLock {
        withContext(Dispatchers.IO) {
            val out = mutableListOf<MeshKeyEpochRecord>()
            db().rawQuery(
                "SELECT epoch, crypto_suite, unwrapped_key_b64, created_at_ms FROM mesh_key_epoch_cache ORDER BY epoch ASC",
                null,
            ).use { c ->
                while (c.moveToNext()) {
                    out.add(
                        MeshKeyEpochRecord(
                            epoch = c.getLong(0),
                            cryptoSuite = c.getString(1),
                            unwrappedKeyB64 = c.getString(2),
                            createdAtMs = c.getLong(3),
                        ),
                    )
                }
            }
            out
        }
    }

    override suspend fun upsertMeshCausalEntry(record: MeshCausalEntryRecord) = mutex.withLock {
        withContext(Dispatchers.IO) {
            val cv = ContentValues().apply {
                put("entry_id", record.entryId)
                put("origin_node_id", record.originNodeId)
                put("sender_seq", record.senderSeq)
                put("key_epoch", record.keyEpoch)
                put("hlc_ts", record.hlcTs)
                put("stream_kind", record.streamKind)
                put("payload_sha256", record.payloadSha256)
                put("applied_at_ms", record.appliedAtMs)
            }
            db().insertWithOnConflict("mesh_causal_cache", null, cv, SQLiteDatabase.CONFLICT_REPLACE)
            Unit
        }
    }

    override suspend fun hasMeshCausalEntry(entryId: String): Boolean = mutex.withLock {
        withContext(Dispatchers.IO) {
            db().rawQuery(
                "SELECT 1 FROM mesh_causal_cache WHERE entry_id = ? LIMIT 1",
                arrayOf(entryId),
            ).use { c -> c.moveToFirst() }
        }
    }

    override suspend fun listMeshCausalEntries(): List<MeshCausalEntryRecord> = mutex.withLock {
        withContext(Dispatchers.IO) {
            val out = mutableListOf<MeshCausalEntryRecord>()
            db().rawQuery(
                "SELECT entry_id, origin_node_id, sender_seq, key_epoch, hlc_ts, stream_kind, payload_sha256, applied_at_ms FROM mesh_causal_cache ORDER BY applied_at_ms ASC",
                null,
            ).use { c ->
                while (c.moveToNext()) {
                    out.add(
                        MeshCausalEntryRecord(
                            entryId = c.getString(0),
                            originNodeId = c.getString(1),
                            senderSeq = c.getLong(2),
                            keyEpoch = c.getLong(3),
                            hlcTs = c.getString(4),
                            streamKind = c.getString(5),
                            payloadSha256 = c.getString(6),
                            appliedAtMs = c.getLong(7),
                        ),
                    )
                }
            }
            out
        }
    }

    override suspend fun upsertMeshPendingCausal(record: MeshPendingCausalRecord) = mutex.withLock {
        withContext(Dispatchers.IO) {
            val cv = ContentValues().apply {
                put("entry_id", record.entryId)
                put("origin_node_id", record.originNodeId)
                put("sender_seq", record.senderSeq)
                put("missing_parents_json", record.missingParentsJson)
                put("envelope_blob", record.envelopeB64.encodeToByteArray())
                put("received_at_ms", record.receivedAtMs)
            }
            db().insertWithOnConflict("mesh_pending_causal_local", null, cv, SQLiteDatabase.CONFLICT_REPLACE)
            Unit
        }
    }

    override suspend fun listMeshPendingCausal(): List<MeshPendingCausalRecord> = mutex.withLock {
        withContext(Dispatchers.IO) {
            val out = mutableListOf<MeshPendingCausalRecord>()
            db().rawQuery(
                "SELECT entry_id, origin_node_id, sender_seq, missing_parents_json, envelope_blob, received_at_ms FROM mesh_pending_causal_local ORDER BY received_at_ms ASC",
                null,
            ).use { c ->
                while (c.moveToNext()) {
                    out.add(
                        MeshPendingCausalRecord(
                            entryId = c.getString(0),
                            originNodeId = c.getString(1),
                            senderSeq = c.getLong(2),
                            missingParentsJson = c.getString(3),
                            envelopeB64 = c.getBlob(4).decodeToString(),
                            receivedAtMs = c.getLong(5),
                        ),
                    )
                }
            }
            out
        }
    }

    override suspend fun deleteMeshPendingCausal(entryId: String) = mutex.withLock {
        withContext(Dispatchers.IO) {
            db().delete("mesh_pending_causal_local", "entry_id = ?", arrayOf(entryId))
            Unit
        }
    }

    override suspend fun upsertMeshSyncCursor(record: MeshSyncCursorRecord) = mutex.withLock {
        withContext(Dispatchers.IO) {
            val cv = ContentValues().apply {
                put("peer_node_id", record.peerNodeId)
                put("last_acked_hlc", record.lastAckedHlc)
                put("last_sender_seq", record.lastSenderSeq)
                put("last_relay_seq", record.lastRelaySeq)
                put("updated_at_ms", record.updatedAtMs)
            }
            db().insertWithOnConflict("mesh_sync_cursor", null, cv, SQLiteDatabase.CONFLICT_REPLACE)
            Unit
        }
    }

    override suspend fun getMeshSyncCursor(peerNodeId: String): MeshSyncCursorRecord? = mutex.withLock {
        withContext(Dispatchers.IO) {
            db().rawQuery(
                "SELECT peer_node_id, last_acked_hlc, last_sender_seq, last_relay_seq, updated_at_ms FROM mesh_sync_cursor WHERE peer_node_id = ?",
                arrayOf(peerNodeId),
            ).use { c ->
                if (!c.moveToFirst()) return@use null
                MeshSyncCursorRecord(
                    peerNodeId = c.getString(0),
                    lastAckedHlc = c.getString(1),
                    lastSenderSeq = c.getLong(2),
                    lastRelaySeq = c.getLong(3),
                    updatedAtMs = c.getLong(4),
                )
            }
        }
    }

    override suspend fun listMeshSyncCursors(): List<MeshSyncCursorRecord> = mutex.withLock {
        withContext(Dispatchers.IO) {
            val out = mutableListOf<MeshSyncCursorRecord>()
            db().rawQuery(
                "SELECT peer_node_id, last_acked_hlc, last_sender_seq, last_relay_seq, updated_at_ms FROM mesh_sync_cursor ORDER BY peer_node_id ASC",
                null,
            ).use { c ->
                while (c.moveToNext()) {
                    out.add(
                        MeshSyncCursorRecord(
                            peerNodeId = c.getString(0),
                            lastAckedHlc = c.getString(1),
                            lastSenderSeq = c.getLong(2),
                            lastRelaySeq = c.getLong(3),
                            updatedAtMs = c.getLong(4),
                        ),
                    )
                }
            }
            out
        }
    }

    override suspend fun purgeTombstonedTarget(targetKind: String, targetId: String) = mutex.withLock {
        withContext(Dispatchers.IO) {
            val d = db()
            d.beginTransaction()
            try {
                when (targetKind.lowercase()) {
                    "session" -> {
                        d.delete("outbox", "session_id = ?", arrayOf(targetId))
                        d.delete("events", "session_id = ?", arrayOf(targetId))
                        d.delete("sessions", "id = ?", arrayOf(targetId))
                    }
                    "approval" -> {
                        d.delete("approvals", "token_id = ?", arrayOf(targetId))
                    }
                    "clarification" -> {
                        d.delete("clarifications", "token_id = ?", arrayOf(targetId))
                    }
                    else -> {
                        d.delete("outbox", "session_id = ? OR idempotency_key = ?", arrayOf(targetId, targetId))
                        d.delete("events", "session_id = ?", arrayOf(targetId))
                        d.delete("sessions", "id = ?", arrayOf(targetId))
                    }
                }
                d.delete("inbox_snapshot_cache", null, null)
                d.delete("team_groups_cache", null, null)
                d.setTransactionSuccessful()
            } finally {
                d.endTransaction()
            }
        }
    }

    override suspend fun enqueueEdgeTriageOutbox(record: EdgeTriageOutboxRecord) = mutex.withLock {
        withContext(Dispatchers.IO) {
            val cv = ContentValues().apply {
                put("event_id", record.eventId)
                put("payload_json", record.payloadJson)
                put("created_at_ms", record.createdAtMs)
            }
            db().insertWithOnConflict("edge_triage_outbox", null, cv, SQLiteDatabase.CONFLICT_REPLACE)
            Unit
        }
    }

    override suspend fun listEdgeTriageOutbox(limit: Int): List<EdgeTriageOutboxRecord> = mutex.withLock {
        withContext(Dispatchers.IO) {
            val out = mutableListOf<EdgeTriageOutboxRecord>()
            db().rawQuery(
                "SELECT event_id, payload_json, created_at_ms FROM edge_triage_outbox ORDER BY created_at_ms ASC LIMIT ?",
                arrayOf(limit.coerceAtLeast(1).toString()),
            ).use { c ->
                while (c.moveToNext()) {
                    out.add(
                        EdgeTriageOutboxRecord(
                            eventId = c.getString(0),
                            payloadJson = c.getString(1),
                            createdAtMs = c.getLong(2),
                        ),
                    )
                }
            }
            out
        }
    }

    override suspend fun deleteEdgeTriageOutbox(eventId: String) = mutex.withLock {
        withContext(Dispatchers.IO) {
            db().delete("edge_triage_outbox", "event_id = ?", arrayOf(eventId))
            Unit
        }
    }

    override suspend fun upsertLocalSlmModel(record: LocalSlmModelRecord) = mutex.withLock {
        withContext(Dispatchers.IO) {
            val cv = ContentValues().apply {
                put("model_id", record.modelId)
                put("display_name", record.displayName)
                put("file_path", record.filePath)
                put("sha256", record.sha256)
                put("size_bytes", record.sizeBytes)
                put("active", if (record.active) 1 else 0)
                put("installed_at_ms", record.installedAtMs)
            }
            db().insertWithOnConflict("local_slm_models", null, cv, SQLiteDatabase.CONFLICT_REPLACE)
            Unit
        }
    }

    override suspend fun listLocalSlmModels(): List<LocalSlmModelRecord> = mutex.withLock {
        withContext(Dispatchers.IO) {
            val out = mutableListOf<LocalSlmModelRecord>()
            db().rawQuery(
                "SELECT model_id, display_name, file_path, sha256, size_bytes, active, installed_at_ms FROM local_slm_models ORDER BY installed_at_ms DESC",
                null,
            ).use { c ->
                while (c.moveToNext()) {
                    out.add(
                        LocalSlmModelRecord(
                            modelId = c.getString(0),
                            displayName = c.getString(1),
                            filePath = c.getString(2),
                            sha256 = c.getString(3),
                            sizeBytes = c.getLong(4),
                            active = c.getInt(5) != 0,
                            installedAtMs = c.getLong(6),
                        ),
                    )
                }
            }
            out
        }
    }

    override suspend fun setActiveLocalSlmModel(modelId: String?) = mutex.withLock {
        withContext(Dispatchers.IO) {
            val d = db()
            d.beginTransaction()
            try {
                d.execSQL("UPDATE local_slm_models SET active = 0")
                if (!modelId.isNullOrBlank()) {
                    d.execSQL("UPDATE local_slm_models SET active = 1 WHERE model_id = ?", arrayOf(modelId))
                }
                d.setTransactionSuccessful()
            } finally {
                d.endTransaction()
            }
        }
    }

    override suspend fun deleteLocalSlmModel(modelId: String) = mutex.withLock {
        withContext(Dispatchers.IO) {
            db().delete("local_slm_models", "model_id = ?", arrayOf(modelId))
            Unit
        }
    }

    override suspend fun wipeAll() = mutex.withLock {
        withContext(Dispatchers.IO) {
            close()
            val dbFile = appContext.getDatabasePath(DB_NAME)
            dbFile.delete()
            File("${dbFile.path}-wal").delete()
            File("${dbFile.path}-shm").delete()
            File(appContext.cacheDir, "attachments").deleteRecursively()
            File(appContext.filesDir, "models").deleteRecursively()
            Unit
        }
    }

    private class DbHelper(
        context: Context,
        passphrase: ByteArray,
    ) : SQLiteOpenHelper(context, DB_NAME, passphrase, null, DB_VERSION, DB_VERSION, null, null, false) {
        override fun onCreate(db: SQLiteDatabase) {
            db.execSQL(
                "CREATE TABLE sessions (id TEXT PRIMARY KEY, updated_at TEXT NOT NULL, payload_json TEXT NOT NULL)",
            )
            db.execSQL(
                "CREATE TABLE events (session_id TEXT NOT NULL, sequence INTEGER NOT NULL, payload_json TEXT NOT NULL, PRIMARY KEY(session_id, sequence))",
            )
            db.execSQL(
                "CREATE TABLE approvals (token_id TEXT PRIMARY KEY, state TEXT NOT NULL, created_at TEXT NOT NULL, payload_json TEXT NOT NULL)",
            )
            db.execSQL(
                "CREATE TABLE clarifications (token_id TEXT PRIMARY KEY, state TEXT NOT NULL, created_at TEXT NOT NULL, payload_json TEXT NOT NULL)",
            )
            db.execSQL(
                "CREATE TABLE outbox (idempotency_key TEXT PRIMARY KEY, session_id TEXT NOT NULL, state TEXT NOT NULL, created_at_ms INTEGER NOT NULL, payload_json TEXT NOT NULL)",
            )
            db.execSQL(
                "CREATE TABLE IF NOT EXISTS node_event_outbox (dedupe_key TEXT PRIMARY KEY, occurred_at TEXT NOT NULL, payload_json TEXT NOT NULL)",
            )
            ensureIndexes(db)
        }

        override fun onOpen(db: SQLiteDatabase) {
            super.onOpen(db)
            db.rawQuery("PRAGMA journal_mode=WAL", null).use { c -> c.moveToFirst() }
            ensureIndexes(db)
        }

        override fun onUpgrade(db: SQLiteDatabase, oldVersion: Int, newVersion: Int) {
            if (oldVersion < 2) {
                db.execSQL(
                    "CREATE TABLE IF NOT EXISTS node_event_outbox (dedupe_key TEXT PRIMARY KEY, occurred_at TEXT NOT NULL, payload_json TEXT NOT NULL)",
                )
            }
        }

        private fun ensureIndexes(db: SQLiteDatabase) {
            db.execSQL("CREATE INDEX IF NOT EXISTS idx_outbox_session_state ON outbox(session_id, state)")
            db.execSQL("CREATE INDEX IF NOT EXISTS idx_approvals_state ON approvals(state)")
            db.execSQL(
                "CREATE TABLE IF NOT EXISTS command_catalog_cache (id TEXT PRIMARY KEY, etag TEXT NOT NULL, payload_json TEXT NOT NULL, updated_at_ms INTEGER NOT NULL)",
            )
            db.execSQL(
                "CREATE TABLE IF NOT EXISTS node_geofence (place_id TEXT PRIMARY KEY, name TEXT NOT NULL, latitude REAL NOT NULL, longitude REAL NOT NULL, radius_meters REAL NOT NULL, updated_at_ms INTEGER NOT NULL)",
            )
            db.execSQL(
                "CREATE TABLE IF NOT EXISTS node_notification_filter (package_name TEXT PRIMARY KEY, mode TEXT NOT NULL CHECK (mode IN ('allow','deny')), updated_at_ms INTEGER NOT NULL)",
            )
            db.execSQL(
                "CREATE TABLE IF NOT EXISTS activity_runs_cache (id TEXT PRIMARY KEY, payload_json TEXT NOT NULL, updated_at_ms INTEGER NOT NULL)",
            )
            db.execSQL(
                "CREATE TABLE IF NOT EXISTS projects_cache (id TEXT PRIMARY KEY, payload_json TEXT NOT NULL, updated_at_ms INTEGER NOT NULL)",
            )
            db.execSQL(
                "CREATE TABLE IF NOT EXISTS inbox_snapshot_cache (view TEXT PRIMARY KEY, payload_json TEXT NOT NULL, updated_at_ms INTEGER NOT NULL)",
            )
            db.execSQL(
                "CREATE TABLE IF NOT EXISTS team_groups_cache (id TEXT PRIMARY KEY, payload_json TEXT NOT NULL, updated_at_ms INTEGER NOT NULL)",
            )
            db.execSQL(
                "CREATE TABLE IF NOT EXISTS mesh_key_epoch_cache (epoch INTEGER PRIMARY KEY, crypto_suite TEXT NOT NULL, unwrapped_key_b64 TEXT NOT NULL, created_at_ms INTEGER NOT NULL)",
            )
            db.execSQL(
                "CREATE TABLE IF NOT EXISTS mesh_causal_cache (entry_id TEXT PRIMARY KEY, origin_node_id TEXT NOT NULL, sender_seq INTEGER NOT NULL, key_epoch INTEGER NOT NULL, hlc_ts TEXT NOT NULL, stream_kind TEXT NOT NULL, payload_sha256 TEXT NOT NULL, applied_at_ms INTEGER NOT NULL, UNIQUE (origin_node_id, sender_seq))",
            )
            db.execSQL(
                "CREATE TABLE IF NOT EXISTS mesh_pending_causal_local (entry_id TEXT PRIMARY KEY, origin_node_id TEXT NOT NULL, sender_seq INTEGER NOT NULL, missing_parents_json TEXT NOT NULL, envelope_blob BLOB NOT NULL, received_at_ms INTEGER NOT NULL)",
            )
            db.execSQL(
                "CREATE TABLE IF NOT EXISTS mesh_sync_cursor (peer_node_id TEXT PRIMARY KEY, last_acked_hlc TEXT NOT NULL, last_sender_seq INTEGER NOT NULL, last_relay_seq INTEGER NOT NULL, updated_at_ms INTEGER NOT NULL)",
            )
            db.execSQL(
                "CREATE TABLE IF NOT EXISTS edge_triage_outbox (event_id TEXT PRIMARY KEY, payload_json TEXT NOT NULL, created_at_ms INTEGER NOT NULL)",
            )
            db.execSQL(
                "CREATE TABLE IF NOT EXISTS local_slm_models (model_id TEXT PRIMARY KEY, display_name TEXT NOT NULL, file_path TEXT NOT NULL, sha256 TEXT NOT NULL, size_bytes INTEGER NOT NULL, active INTEGER NOT NULL DEFAULT 0, installed_at_ms INTEGER NOT NULL)",
            )
            ensureOutboxEffortColumn(db)
        }

        private fun ensureOutboxEffortColumn(db: SQLiteDatabase) {
            var hasEffort = false
            db.rawQuery("PRAGMA table_info(outbox)", null).use { c ->
                val nameIdx = c.getColumnIndex("name")
                while (c.moveToNext()) {
                    if (nameIdx >= 0 && c.getString(nameIdx) == "effort_hint") {
                        hasEffort = true
                        break
                    }
                }
            }
            if (!hasEffort) {
                db.execSQL("ALTER TABLE outbox ADD COLUMN effort_hint TEXT NOT NULL DEFAULT ''")
            }
        }
    }
}
