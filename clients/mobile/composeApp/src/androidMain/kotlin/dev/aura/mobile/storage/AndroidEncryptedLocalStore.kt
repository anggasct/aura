package dev.aura.mobile.storage

import android.content.ContentValues
import android.content.Context
import dev.aura.mobile.protocol.ActivityRunsResponse
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.CommandCatalog
import dev.aura.mobile.protocol.CommandCatalogSnapshot
import dev.aura.mobile.protocol.NodeEventFrame
import dev.aura.mobile.protocol.NodeGeofence
import dev.aura.mobile.protocol.NodeNotificationFilter
import dev.aura.mobile.protocol.SessionSummary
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

    override suspend fun wipeAll() = mutex.withLock {
        withContext(Dispatchers.IO) {
            close()
            val dbFile = appContext.getDatabasePath(DB_NAME)
            dbFile.delete()
            File("${dbFile.path}-wal").delete()
            File("${dbFile.path}-shm").delete()
            File(appContext.cacheDir, "attachments").deleteRecursively()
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
