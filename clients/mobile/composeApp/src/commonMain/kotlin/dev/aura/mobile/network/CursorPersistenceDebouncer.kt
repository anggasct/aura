package dev.aura.mobile.network

import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlin.concurrent.Volatile

data class CursorSnapshot(
    val hubEpoch: String = "",
    val wsSeq: Long = 0L,
)

class CursorPersistenceDebouncer(
    private val persist: suspend (hubEpoch: String, wsSeq: Long) -> Unit,
    private val debounceMs: Long = DEFAULT_DEBOUNCE_MS,
) {
    companion object {
        const val DEFAULT_DEBOUNCE_MS: Long = 2_000L
    }

    private val stateMutex = Mutex()
    private val persistMutex = Mutex()

    @Volatile
    private var latestSnapshot: CursorSnapshot = CursorSnapshot()

    private var persistedSnapshot: CursorSnapshot = CursorSnapshot()
    private var scheduledJob: Job? = null

    fun current(): CursorSnapshot = latestSnapshot

    suspend fun seed(hubEpoch: String, wsSeq: Long) {
        stateMutex.withLock {
            val snap = CursorSnapshot(hubEpoch, wsSeq)
            latestSnapshot = snap
            persistedSnapshot = snap
        }
    }

    suspend fun record(scope: CoroutineScope, hubEpoch: String, wsSeq: Long) {
        if (hubEpoch.isBlank() || wsSeq <= 0L) return
        val shouldSchedule = stateMutex.withLock {
            val cur = latestSnapshot
            val advanced = hubEpoch != cur.hubEpoch || wsSeq > cur.wsSeq
            if (!advanced) return@withLock false
            latestSnapshot = CursorSnapshot(hubEpoch, wsSeq)
            scheduledJob?.isActive != true
        }
        if (shouldSchedule) {
            stateMutex.withLock {
                if (scheduledJob?.isActive != true) {
                    scheduledJob = scope.launch {
                        delay(debounceMs)
                        flush()
                    }
                }
            }
        }
    }

    suspend fun flush() {
        persistMutex.withLock {
            while (true) {
                val target = stateMutex.withLock {
                    val cur = latestSnapshot
                    if (cur.hubEpoch.isBlank() || cur.wsSeq <= 0L || cur == persistedSnapshot) {
                        null
                    } else {
                        cur
                    }
                } ?: break

                try {
                    persist(target.hubEpoch, target.wsSeq)
                } catch (c: CancellationException) {
                    throw c
                } catch (_: Exception) {
                    break
                }

                stateMutex.withLock {
                    persistedSnapshot = target
                }
            }
        }
    }

    suspend fun cancelScheduled() {
        val job = stateMutex.withLock {
            val existing = scheduledJob
            scheduledJob = null
            existing
        }
        job?.cancel()
    }
}
