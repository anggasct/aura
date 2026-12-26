package dev.aura.mobile.relay

import dev.aura.mobile.crypto.PlatformCrypto
import dev.aura.mobile.protocol.AuraWireJson
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.serialization.Serializable
import kotlin.concurrent.Volatile

object RelayMuxConstants {
    const val HEADER_SIZE = 10
    const val MAX_CHUNK_BYTES = 65_536
    const val MAX_STREAMS = 32
    const val CONN_WINDOW_BYTES = 512 * 1024L
    const val STREAM_WINDOW_BYTES = 256 * 1024L
    const val MAX_WS_MESSAGE_BYTES = 1024 * 1024L

    const val FLAG_EOF: Byte = 0x01
    const val FLAG_FIN: Byte = 0x01

    const val FRAME_OPEN_HTTP: Byte = 0x01
    const val FRAME_HTTP_RESP_HEAD: Byte = 0x02
    const val FRAME_STREAM_DATA: Byte = 0x03
    const val FRAME_OPEN_WS: Byte = 0x04
    const val FRAME_WS_ACCEPT: Byte = 0x05
    const val FRAME_WS_TEXT: Byte = 0x06
    const val FRAME_WS_BIN: Byte = 0x07
    const val FRAME_WS_CLOSE: Byte = 0x08
    const val FRAME_WINDOW_UPDATE: Byte = 0x09
    const val FRAME_STREAM_RST: Byte = 0x0A
    const val FRAME_PING: Byte = 0x0B
    const val FRAME_PONG: Byte = 0x0C

    const val RST_NORMAL: Int = 0
    const val RST_PROTOCOL_ERROR: Int = 1
    const val RST_FLOW_CONTROL: Int = 2
    const val RST_FRAME_TOO_LARGE: Int = 3
    const val RST_STREAM_LIMIT: Int = 4
    const val RST_CANCELLED: Int = 5
    const val RST_INTERNAL: Int = 6

    const val MAX_CTRL_QUEUE_FRAMES = 512
    const val MAX_DATA_QUEUE_FRAMES = 256
    const val MAX_PING_PAYLOAD = 64
    const val MAX_CLOSE_REASON_LEN = 256
}

data class MuxFrame(
    val type: Byte,
    val flags: Byte = 0,
    val streamId: Int = 0,
    val payload: ByteArray = ByteArray(0),
)

@Serializable
data class MuxOpenHttpPayload(
    val method: String,
    val path: String,
    val headers: Map<String, List<String>> = emptyMap(),
)

@Serializable
data class MuxHttpRespHeadPayload(
    val status: Int,
    val headers: Map<String, List<String>> = emptyMap(),
)

@Serializable
data class MuxOpenWsPayload(
    val path: String,
    val headers: Map<String, List<String>> = emptyMap(),
)

@Serializable
data class MuxWsAcceptPayload(
    val headers: Map<String, List<String>> = emptyMap(),
)

data class MuxWsMessage(
    val binary: Boolean,
    val data: ByteArray,
)

data class MuxWsCloseInfo(
    val code: Int,
    val reason: String,
)

interface MuxFrameTransport {
    suspend fun readFrame(): ByteArray
    suspend fun writeFrame(frame: ByteArray)
    suspend fun close()
}

data class RelayMuxCallbacks(
    val onOpenHttp: (suspend (stream: RelayMuxStream, head: MuxOpenHttpPayload) -> Unit)? = null,
    val onOpenWs: (suspend (stream: RelayMuxStream, head: MuxOpenWsPayload) -> Unit)? = null,
)

object MuxCodec {
    fun isControlFrame(frameType: Byte): Boolean = when (frameType) {
        RelayMuxConstants.FRAME_OPEN_HTTP,
        RelayMuxConstants.FRAME_HTTP_RESP_HEAD,
        RelayMuxConstants.FRAME_OPEN_WS,
        RelayMuxConstants.FRAME_WS_ACCEPT,
        RelayMuxConstants.FRAME_WS_CLOSE,
        RelayMuxConstants.FRAME_WINDOW_UPDATE,
        RelayMuxConstants.FRAME_STREAM_RST,
        RelayMuxConstants.FRAME_PING,
        RelayMuxConstants.FRAME_PONG,
        -> true
        else -> false
    }

    fun encodeFrame(frame: MuxFrame): ByteArray {
        if (frame.payload.size > RelayMuxConstants.MAX_CHUNK_BYTES) {
            throw RelayProtocolException("mux frame payload exceeds 64 KiB")
        }
        val out = ByteArray(RelayMuxConstants.HEADER_SIZE + frame.payload.size)
        out[0] = frame.type
        out[1] = frame.flags
        writeIntBE(out, 2, frame.streamId)
        writeIntBE(out, 6, frame.payload.size)
        frame.payload.copyInto(out, RelayMuxConstants.HEADER_SIZE)
        return out
    }

    fun decodeFrame(raw: ByteArray): MuxFrame {
        if (raw.size < RelayMuxConstants.HEADER_SIZE) {
            throw RelayProtocolException("mux frame shorter than 10-byte header")
        }
        val payloadLen = readIntBE(raw, 6)
        if (payloadLen < 0 || payloadLen > RelayMuxConstants.MAX_CHUNK_BYTES) {
            throw RelayProtocolException("mux frame payload length exceeds 64 KiB")
        }
        if (RelayMuxConstants.HEADER_SIZE + payloadLen != raw.size) {
            throw RelayProtocolException("mux frame payload length mismatch")
        }
        return MuxFrame(
            type = raw[0],
            flags = raw[1],
            streamId = readIntBE(raw, 2),
            payload = raw.copyOfRange(RelayMuxConstants.HEADER_SIZE, raw.size),
        )
    }

    fun encodeWindowUpdate(delta: Int): ByteArray {
        val out = ByteArray(4)
        writeIntBE(out, 0, delta)
        return out
    }

    fun decodeWindowUpdate(payload: ByteArray): Int {
        if (payload.size != 4) {
            throw RelayProtocolException("window_update payload must be 4 bytes")
        }
        val delta = readIntBE(payload, 0)
        if (delta <= 0) {
            throw RelayProtocolException("window_update increment must be positive")
        }
        return delta
    }

    fun encodeStreamRst(code: Int): ByteArray {
        val out = ByteArray(4)
        writeIntBE(out, 0, code)
        return out
    }

    fun decodeStreamRst(payload: ByteArray): Int {
        if (payload.size != 4) {
            throw RelayProtocolException("stream_rst payload must be 4 bytes")
        }
        return readIntBE(payload, 0)
    }

    fun encodeWsClose(code: Int, reason: String): ByteArray {
        val reasonBytes = reason.encodeToByteArray().let {
            if (it.size > RelayMuxConstants.MAX_CLOSE_REASON_LEN) {
                it.copyOfRange(0, RelayMuxConstants.MAX_CLOSE_REASON_LEN)
            } else {
                it
            }
        }
        val out = ByteArray(2 + reasonBytes.size)
        out[0] = ((code ushr 8) and 0xFF).toByte()
        out[1] = (code and 0xFF).toByte()
        reasonBytes.copyInto(out, 2)
        return out
    }

    fun decodeWsClose(payload: ByteArray): MuxWsCloseInfo {
        if (payload.isEmpty()) {
            return MuxWsCloseInfo(code = 1000, reason = "")
        }
        if (payload.size < 2) {
            throw RelayProtocolException("ws_close payload shorter than 2 bytes")
        }
        val code = ((payload[0].toInt() and 0xFF) shl 8) or (payload[1].toInt() and 0xFF)
        val reason = payload.copyOfRange(2, payload.size).decodeToString()
        return MuxWsCloseInfo(code = code, reason = reason)
    }

    internal fun rstReasonText(code: Int): String = when (code) {
        RelayMuxConstants.RST_NORMAL -> "stream closed"
        RelayMuxConstants.RST_PROTOCOL_ERROR -> "stream protocol error"
        RelayMuxConstants.RST_FLOW_CONTROL -> "stream flow control error"
        RelayMuxConstants.RST_FRAME_TOO_LARGE -> "stream frame too large"
        RelayMuxConstants.RST_STREAM_LIMIT -> "stream limit exceeded"
        RelayMuxConstants.RST_CANCELLED -> "stream cancelled"
        else -> "stream reset"
    }

    private fun writeIntBE(dst: ByteArray, offset: Int, value: Int) {
        dst[offset] = (value ushr 24).toByte()
        dst[offset + 1] = (value ushr 16).toByte()
        dst[offset + 2] = (value ushr 8).toByte()
        dst[offset + 3] = value.toByte()
    }

    private fun readIntBE(src: ByteArray, offset: Int): Int =
        ((src[offset].toInt() and 0xFF) shl 24) or
            ((src[offset + 1].toInt() and 0xFF) shl 16) or
            ((src[offset + 2].toInt() and 0xFF) shl 8) or
            (src[offset + 3].toInt() and 0xFF)
}

class RelayMuxSession(
    private val transport: MuxFrameTransport,
    private val parentScope: CoroutineScope,
    private val callbacks: RelayMuxCallbacks = RelayMuxCallbacks(),
    private val maxStreams: Int = RelayMuxConstants.MAX_STREAMS,
) {
    private val sessionJob = SupervisorJob(parentScope.coroutineContext[Job])
    private val scope = CoroutineScope(parentScope.coroutineContext + sessionJob)

    private val mu = Mutex()
    private var nextStreamId: Int = 0
    private val streams = LinkedHashMap<Int, RelayMuxStream>()
    private var connSendWindow: Long = RelayMuxConstants.CONN_WINDOW_BYTES
    private var connRecvWindow: Long = RelayMuxConstants.CONN_WINDOW_BYTES
    private var connRecvConsumed: Long = 0L
    private var sendWindowSignal = CompletableDeferred<Unit>()
    private val ctrlQueue = ArrayDeque<ByteArray>()
    private val dataQueue = ArrayDeque<ByteArray>()
    private val writeSignal = Channel<Unit>(Channel.CONFLATED)
    private val pings = LinkedHashMap<String, CompletableDeferred<Unit>>()
    private var closed: Boolean = false
    @kotlin.concurrent.Volatile
    private var isClosingOrClosed: Boolean = false
    private var closeCause: Throwable? = null
    private val doneDeferred = CompletableDeferred<Unit>()

    private var started: Boolean = false

    val isClosed: Boolean
        get() = isClosingOrClosed || doneDeferred.isCompleted

    fun start() {
        if (started) return
        started = true
        scope.launch { writeLoop() }
        scope.launch { readLoop() }
    }

    suspend fun awaitClosed() {
        doneDeferred.await()
    }

    suspend fun close(cause: Throwable? = null) {
        closeWithError(cause ?: RelayProtocolException("mux session closed"))
    }

    suspend fun openHttp(head: MuxOpenHttpPayload): RelayMuxStream {
        val payload = AuraWireJson.encodeToString(MuxOpenHttpPayload.serializer(), head).encodeToByteArray()
        if (payload.size > RelayMuxConstants.MAX_CHUNK_BYTES) {
            throw RelayProtocolException("open_http headers exceed frame limit")
        }
        val stream = allocateOutboundStream(isWs = false)
        try {
            enqueueControl(
                MuxFrame(
                    type = RelayMuxConstants.FRAME_OPEN_HTTP,
                    streamId = stream.id,
                    payload = payload,
                ),
            )
            return stream
        } catch (c: CancellationException) {
            withContext(NonCancellable) {
                removeStream(stream.id)
                stream.forceClose(c)
            }
            throw c
        } catch (e: Exception) {
            removeStream(stream.id)
            stream.forceClose(e)
            throw e
        }
    }

    suspend fun openWs(head: MuxOpenWsPayload): RelayMuxStream {
        val payload = AuraWireJson.encodeToString(MuxOpenWsPayload.serializer(), head).encodeToByteArray()
        if (payload.size > RelayMuxConstants.MAX_CHUNK_BYTES) {
            throw RelayProtocolException("open_ws headers exceed frame limit")
        }
        val stream = allocateOutboundStream(isWs = true)
        try {
            enqueueControl(
                MuxFrame(
                    type = RelayMuxConstants.FRAME_OPEN_WS,
                    streamId = stream.id,
                    payload = payload,
                ),
            )
            stream.waitWsAccept()
            return stream
        } catch (c: CancellationException) {
            withContext(NonCancellable) {
                stream.reset(RelayMuxConstants.RST_CANCELLED)
            }
            throw c
        } catch (e: Exception) {
            stream.reset(RelayMuxConstants.RST_CANCELLED)
            throw e
        }
    }

    suspend fun ping() {
        val nonce = PlatformCrypto.randomBytes(8)
        val key = nonce.joinToString("") { b ->
            val v = b.toInt() and 0xFF
            v.toString(16).padStart(2, '0')
        }
        val waiter = CompletableDeferred<Unit>()
        mu.withLock {
            if (closed) {
                throw closeCause ?: RelayProtocolException("mux session is closed")
            }
            pings[key] = waiter
        }
        try {
            enqueueControl(
                MuxFrame(
                    type = RelayMuxConstants.FRAME_PING,
                    streamId = 0,
                    payload = nonce,
                ),
            )
            waiter.await()
        } catch (c: CancellationException) {
            withContext(NonCancellable) {
                mu.withLock { pings.remove(key) }
            }
            throw c
        } catch (e: Exception) {
            mu.withLock { pings.remove(key) }
            throw e
        }
    }

    private suspend fun allocateOutboundStream(isWs: Boolean): RelayMuxStream = mu.withLock {
        if (closed) {
            throw closeCause ?: RelayProtocolException("mux session is closed")
        }
        if (streams.size >= maxStreams) {
            throw RelayProtocolException("maximum concurrent mux streams reached")
        }
        nextStreamId++
        if (nextStreamId <= 0) {
            nextStreamId = 1
        }
        val sid = nextStreamId
        val st = RelayMuxStream(this, sid, isWs)
        streams[sid] = st
        st
    }

    private suspend fun acceptInboundStream(sid: Int, isWs: Boolean): RelayMuxStream = mu.withLock {
        if (closed) {
            throw closeCause ?: RelayProtocolException("mux session is closed")
        }
        if (streams.containsKey(sid)) {
            throw RelayProtocolException("duplicate stream id")
        }
        if (streams.size >= maxStreams) {
            throw RelayProtocolException("maximum concurrent mux streams reached")
        }
        val st = RelayMuxStream(this, sid, isWs)
        streams[sid] = st
        st
    }

    internal suspend fun removeStream(sid: Int) {
        val removed = mu.withLock {
            val st = streams.remove(sid)
            if (st != null) {
                notifySendWindowLocked()
            }
            st
        }
        if (removed != null) {
            val dropped = removed.drainUnreadBytes()
            if (dropped > 0L) {
                creditConnRecv(dropped)
            }
        }
    }

    internal suspend fun wakeSendWaiters() {
        mu.withLock {
            notifySendWindowLocked()
        }
    }

    internal suspend fun enqueueControl(frame: MuxFrame) {
        val raw = MuxCodec.encodeFrame(frame)
        var overflow = false
        mu.withLock {
            if (closed) {
                throw closeCause ?: RelayProtocolException("mux session is closed")
            }
            if (ctrlQueue.size >= RelayMuxConstants.MAX_CTRL_QUEUE_FRAMES) {
                overflow = true
            } else {
                ctrlQueue.addLast(raw)
            }
        }
        if (overflow) {
            val err = RelayProtocolException("mux control queue overflow")
            closeWithError(err)
            throw err
        }
        writeSignal.trySend(Unit)
    }

    internal suspend fun enqueueData(stream: RelayMuxStream, frame: MuxFrame) {
        val raw = MuxCodec.encodeFrame(frame)
        val need = frame.payload.size.toLong()
        if (need > 0L) {
            consumeSendWindow(stream, need)
        }
        var overflow = false
        mu.withLock {
            if (closed) {
                throw closeCause ?: RelayProtocolException("mux session is closed")
            }
            if (dataQueue.size >= RelayMuxConstants.MAX_DATA_QUEUE_FRAMES) {
                overflow = true
            } else {
                dataQueue.addLast(raw)
            }
        }
        if (overflow) {
            val err = RelayProtocolException("mux data queue overflow")
            closeWithError(err)
            throw err
        }
        writeSignal.trySend(Unit)
    }

    private suspend fun consumeSendWindow(stream: RelayMuxStream, need: Long) {
        while (true) {
            var waiter: CompletableDeferred<Unit>? = null
            mu.withLock {
                if (closed) {
                    throw closeCause ?: RelayProtocolException("mux session is closed")
                }
                if (stream.isClosedNow()) {
                    throw stream.closeErrorOrDefault()
                }
                if (connSendWindow >= need && stream.sendWindow >= need) {
                    connSendWindow -= need
                    stream.sendWindow -= need
                    return
                }
                waiter = sendWindowSignal
            }
            waiter?.await()
        }
    }

    private fun notifySendWindowLocked() {
        val old = sendWindowSignal
        sendWindowSignal = CompletableDeferred()
        old.complete(Unit)
    }

    internal suspend fun creditConnRecv(n: Long) {
        if (n <= 0L) return
        var delta = 0
        mu.withLock {
            if (!closed) {
                connRecvConsumed += n
                if (connRecvConsumed >= RelayMuxConstants.CONN_WINDOW_BYTES / 4L) {
                    delta = connRecvConsumed.coerceAtMost(Int.MAX_VALUE.toLong()).toInt()
                    connRecvWindow += delta.toLong()
                    connRecvConsumed -= delta.toLong()
                }
            }
        }
        if (delta > 0) {
            try {
                enqueueControl(
                    MuxFrame(
                        type = RelayMuxConstants.FRAME_WINDOW_UPDATE,
                        streamId = 0,
                        payload = MuxCodec.encodeWindowUpdate(delta),
                    ),
                )
            } catch (c: CancellationException) {
                throw c
            } catch (_: Exception) {
            }
        }
    }

    internal suspend fun updateStreamRecvCredit(stream: RelayMuxStream, n: Long) {
        if (n <= 0L) return
        var streamDelta = 0
        mu.withLock {
            if (!closed) {
                stream.recvConsumed += n
                if (stream.recvConsumed >= RelayMuxConstants.STREAM_WINDOW_BYTES / 4L) {
                    streamDelta = stream.recvConsumed.coerceAtMost(Int.MAX_VALUE.toLong()).toInt()
                    stream.recvWindow += streamDelta.toLong()
                    stream.recvConsumed -= streamDelta.toLong()
                }
            }
        }
        if (streamDelta > 0) {
            try {
                enqueueControl(
                    MuxFrame(
                        type = RelayMuxConstants.FRAME_WINDOW_UPDATE,
                        streamId = stream.id,
                        payload = MuxCodec.encodeWindowUpdate(streamDelta),
                    ),
                )
            } catch (c: CancellationException) {
                throw c
            } catch (_: Exception) {
            }
        }
        creditConnRecv(n)
    }

    private suspend fun popNextWriteFrame(): ByteArray? = mu.withLock {
        when {
            ctrlQueue.isNotEmpty() -> ctrlQueue.removeFirst()
            dataQueue.isNotEmpty() -> dataQueue.removeFirst()
            else -> null
        }
    }

    private suspend fun writeLoop() {
        try {
            while (!doneDeferred.isCompleted) {
                val frame = popNextWriteFrame()
                if (frame != null) {
                    transport.writeFrame(frame)
                    continue
                }
                val recv = writeSignal.receiveCatching()
                if (recv.isClosed) break
            }
        } catch (c: CancellationException) {
            closeWithError(c)
        } catch (e: Exception) {
            closeWithError(e)
        }
    }

    private suspend fun readLoop() {
        try {
            while (!doneDeferred.isCompleted) {
                val raw = transport.readFrame()
                val frame = MuxCodec.decodeFrame(raw)
                handleFrame(frame)
            }
        } catch (c: CancellationException) {
            closeWithError(c)
        } catch (e: Exception) {
            closeWithError(e)
        }
    }

    private suspend fun handleFrame(frame: MuxFrame) {
        when (frame.type) {
            RelayMuxConstants.FRAME_PING -> {
                if (frame.payload.size > RelayMuxConstants.MAX_PING_PAYLOAD) {
                    throw RelayProtocolException("ping payload too large")
                }
                enqueueControl(
                    MuxFrame(
                        type = RelayMuxConstants.FRAME_PONG,
                        streamId = 0,
                        payload = frame.payload,
                    ),
                )
            }
            RelayMuxConstants.FRAME_PONG -> {
                val key = frame.payload.joinToString("") { b ->
                    (b.toInt() and 0xFF).toString(16).padStart(2, '0')
                }
                val waiter = mu.withLock { pings.remove(key) }
                waiter?.complete(Unit)
            }
            RelayMuxConstants.FRAME_WINDOW_UPDATE -> {
                val delta = MuxCodec.decodeWindowUpdate(frame.payload).toLong()
                var overflowStream: RelayMuxStream? = null
                mu.withLock {
                    if (frame.streamId == 0) {
                        if (connSendWindow > Int.MAX_VALUE.toLong() - delta) {
                            throw RelayProtocolException("connection send window overflow")
                        }
                        connSendWindow += delta
                        notifySendWindowLocked()
                    } else {
                        val st = streams[frame.streamId]
                        if (st != null) {
                            if (st.sendWindow > Int.MAX_VALUE.toLong() - delta) {
                                overflowStream = st
                            } else {
                                st.sendWindow += delta
                                notifySendWindowLocked()
                            }
                        }
                    }
                }
                overflowStream?.reset(RelayMuxConstants.RST_FLOW_CONTROL)
            }
            RelayMuxConstants.FRAME_OPEN_HTTP -> {
                if (frame.streamId == 0) {
                    throw RelayProtocolException("open_http stream_id must be non-zero")
                }
                val head = try {
                    AuraWireJson.decodeFromString(MuxOpenHttpPayload.serializer(), frame.payload.decodeToString())
                } catch (_: Exception) {
                    enqueueControl(
                        MuxFrame(
                            type = RelayMuxConstants.FRAME_STREAM_RST,
                            streamId = frame.streamId,
                            payload = MuxCodec.encodeStreamRst(RelayMuxConstants.RST_PROTOCOL_ERROR),
                        ),
                    )
                    return
                }
                val st = try {
                    acceptInboundStream(frame.streamId, isWs = false)
                } catch (_: RelayProtocolException) {
                    enqueueControl(
                        MuxFrame(
                            type = RelayMuxConstants.FRAME_STREAM_RST,
                            streamId = frame.streamId,
                            payload = MuxCodec.encodeStreamRst(RelayMuxConstants.RST_STREAM_LIMIT),
                        ),
                    )
                    return
                }
                val handler = callbacks.onOpenHttp
                if (handler == null) {
                    st.reset(RelayMuxConstants.RST_PROTOCOL_ERROR)
                    return
                }
                scope.launch { handler(st, head) }
            }
            RelayMuxConstants.FRAME_OPEN_WS -> {
                if (frame.streamId == 0) {
                    throw RelayProtocolException("open_ws stream_id must be non-zero")
                }
                val head = try {
                    AuraWireJson.decodeFromString(MuxOpenWsPayload.serializer(), frame.payload.decodeToString())
                } catch (_: Exception) {
                    enqueueControl(
                        MuxFrame(
                            type = RelayMuxConstants.FRAME_STREAM_RST,
                            streamId = frame.streamId,
                            payload = MuxCodec.encodeStreamRst(RelayMuxConstants.RST_PROTOCOL_ERROR),
                        ),
                    )
                    return
                }
                val st = try {
                    acceptInboundStream(frame.streamId, isWs = true)
                } catch (_: RelayProtocolException) {
                    enqueueControl(
                        MuxFrame(
                            type = RelayMuxConstants.FRAME_STREAM_RST,
                            streamId = frame.streamId,
                            payload = MuxCodec.encodeStreamRst(RelayMuxConstants.RST_STREAM_LIMIT),
                        ),
                    )
                    return
                }
                val handler = callbacks.onOpenWs
                if (handler == null) {
                    st.reset(RelayMuxConstants.RST_PROTOCOL_ERROR)
                    return
                }
                scope.launch { handler(st, head) }
            }
            RelayMuxConstants.FRAME_HTTP_RESP_HEAD -> {
                val st = mu.withLock { streams[frame.streamId] } ?: return
                val head = try {
                    AuraWireJson.decodeFromString(MuxHttpRespHeadPayload.serializer(), frame.payload.decodeToString())
                } catch (_: Exception) {
                    st.reset(RelayMuxConstants.RST_PROTOCOL_ERROR)
                    return
                }
                st.deliverRespHead(head)
            }
            RelayMuxConstants.FRAME_WS_ACCEPT -> {
                val st = mu.withLock { streams[frame.streamId] } ?: return
                val head = if (frame.payload.isEmpty()) {
                    MuxWsAcceptPayload()
                } else {
                    try {
                        AuraWireJson.decodeFromString(MuxWsAcceptPayload.serializer(), frame.payload.decodeToString())
                    } catch (_: Exception) {
                        st.reset(RelayMuxConstants.RST_PROTOCOL_ERROR)
                        return
                    }
                }
                st.deliverWsAccept(head)
            }
            RelayMuxConstants.FRAME_STREAM_DATA -> handleDataFrame(frame)
            RelayMuxConstants.FRAME_WS_TEXT,
            RelayMuxConstants.FRAME_WS_BIN,
            -> handleWsDataFrame(frame)
            RelayMuxConstants.FRAME_WS_CLOSE -> {
                val st = mu.withLock { streams[frame.streamId] } ?: return
                val info = try {
                    MuxCodec.decodeWsClose(frame.payload)
                } catch (_: RelayProtocolException) {
                    st.reset(RelayMuxConstants.RST_PROTOCOL_ERROR)
                    return
                }
                st.deliverWsClose(info)
                removeStream(frame.streamId)
            }
            RelayMuxConstants.FRAME_STREAM_RST -> {
                val st = mu.withLock { streams[frame.streamId] } ?: return
                val code = MuxCodec.decodeStreamRst(frame.payload)
                st.forceClose(RelayProtocolException(MuxCodec.rstReasonText(code)))
                removeStream(frame.streamId)
            }
            else -> throw RelayProtocolException("unknown mux frame type: ${frame.type}")
        }
    }

    private suspend fun handleDataFrame(frame: MuxFrame) {
        val n = frame.payload.size.toLong()
        var target: RelayMuxStream? = null
        var creditUnknown = false
        var flowErrorStream: RelayMuxStream? = null
        mu.withLock {
            if (n > connRecvWindow) {
                throw RelayProtocolException("connection receive window exceeded")
            }
            val st = streams[frame.streamId]
            if (st == null) {
                connRecvWindow -= n
                creditUnknown = true
            } else if (n > st.recvWindow) {
                flowErrorStream = st
            } else {
                connRecvWindow -= n
                st.recvWindow -= n
                target = st
            }
        }
        if (creditUnknown) {
            creditConnRecv(n)
            return
        }
        if (flowErrorStream != null) {
            flowErrorStream?.reset(RelayMuxConstants.RST_FLOW_CONTROL)
            return
        }
        target?.deliverData(
            payload = frame.payload,
            eof = (frame.flags.toInt() and RelayMuxConstants.FLAG_EOF.toInt()) != 0,
        )
    }

    private suspend fun handleWsDataFrame(frame: MuxFrame) {
        val n = frame.payload.size.toLong()
        var target: RelayMuxStream? = null
        var creditUnknown = false
        var flowErrorStream: RelayMuxStream? = null
        mu.withLock {
            if (n > connRecvWindow) {
                throw RelayProtocolException("connection receive window exceeded")
            }
            val st = streams[frame.streamId]
            if (st == null) {
                connRecvWindow -= n
                creditUnknown = true
            } else if (n > st.recvWindow) {
                flowErrorStream = st
            } else {
                connRecvWindow -= n
                st.recvWindow -= n
                target = st
            }
        }
        if (creditUnknown) {
            creditConnRecv(n)
            return
        }
        if (flowErrorStream != null) {
            flowErrorStream?.reset(RelayMuxConstants.RST_FLOW_CONTROL)
            return
        }
        val st = target ?: return
        val outcome = st.deliverWsChunk(
            binaryMsg = frame.type == RelayMuxConstants.FRAME_WS_BIN,
            payload = frame.payload,
            fin = (frame.flags.toInt() and RelayMuxConstants.FLAG_FIN.toInt()) != 0,
        )
        if (outcome.rstCode != null) {
            creditConnRecv(n)
            st.reset(outcome.rstCode)
        } else if (outcome.earlyCredit > 0L) {
            updateStreamRecvCredit(st, outcome.earlyCredit)
        }
    }

    private suspend fun closeWithError(err: Throwable) {
        val streamsToClose: List<RelayMuxStream>
        val pingsToFail: List<CompletableDeferred<Unit>>
        val alreadyClosed = mu.withLock {
            if (closed) {
                streamsToClose = emptyList()
                pingsToFail = emptyList()
                true
            } else {
                closed = true
                isClosingOrClosed = true
                closeCause = err
                streamsToClose = streams.values.toList()
                streams.clear()
                pingsToFail = pings.values.toList()
                pings.clear()
                notifySendWindowLocked()
                false
            }
        }
        if (alreadyClosed) return
        for (st in streamsToClose) {
            st.forceClose(err)
        }
        for (p in pingsToFail) {
            p.completeExceptionally(err)
        }
        writeSignal.close()
        doneDeferred.complete(Unit)
        try {
            transport.close()
        } catch (_: Exception) {
        }
        sessionJob.cancel()
    }
}

class RelayMuxStream internal constructor(
    private val session: RelayMuxSession,
    val id: Int,
    val isWs: Boolean,
) {
    internal data class WsChunkOutcome(
        val earlyCredit: Long = 0L,
        val rstCode: Int? = null,
    )

    private data class DataChunk(
        val data: ByteArray,
        val eof: Boolean,
    )

    private data class WsQueuedMessage(
        val msg: MuxWsMessage,
        val creditSize: Long,
    )

    internal var sendWindow: Long = RelayMuxConstants.STREAM_WINDOW_BYTES
    internal var recvWindow: Long = RelayMuxConstants.STREAM_WINDOW_BYTES
    internal var recvConsumed: Long = 0L

    private val mu = Mutex()
    @Volatile
    private var closed: Boolean = false
    @Volatile
    private var closeCause: Throwable? = null
    private var wsCloseInfo: MuxWsCloseInfo? = null
    private var wsFragCreditBytes: Long = 0L

    private val dataChunks = ArrayDeque<DataChunk>()
    private var dataEof: Boolean = false
    private val dataSignal = Channel<Unit>(Channel.CONFLATED)
    private var unreadBytes: Long = 0L

    private var wsFragActive: Boolean = false
    private var wsFragBinary: Boolean = false
    private val wsFragParts = ArrayList<ByteArray>()
    private var wsFragLength: Long = 0L
    private var wsReadLimit: Long = RelayMuxConstants.MAX_WS_MESSAGE_BYTES
    private val wsMessages = ArrayDeque<WsQueuedMessage>()
    private val wsSignal = Channel<Unit>(Channel.CONFLATED)

    private val respHeadDeferred = CompletableDeferred<MuxHttpRespHeadPayload>()
    private val wsAcceptDeferred = CompletableDeferred<MuxWsAcceptPayload>()

    internal fun isClosedNow(): Boolean = closed

    internal fun closeErrorOrDefault(): Throwable =
        closeCause ?: RelayProtocolException("mux stream closed")

    suspend fun wsCloseReason(): MuxWsCloseInfo? = mu.withLock { wsCloseInfo }

    suspend fun setWsReadLimit(limit: Long) {
        val clamped = if (limit <= 0L || limit > RelayMuxConstants.MAX_WS_MESSAGE_BYTES) {
            RelayMuxConstants.MAX_WS_MESSAGE_BYTES
        } else {
            limit
        }
        mu.withLock { wsReadLimit = clamped }
    }

    internal suspend fun forceClose(err: Throwable) {
        val newlyClosed = mu.withLock {
            if (closed) {
                false
            } else {
                closed = true
                closeCause = err
                true
            }
        }
        if (!newlyClosed) return
        if (!respHeadDeferred.isCompleted) {
            respHeadDeferred.completeExceptionally(err)
        }
        if (!wsAcceptDeferred.isCompleted) {
            wsAcceptDeferred.completeExceptionally(err)
        }
        dataSignal.trySend(Unit)
        wsSignal.trySend(Unit)
        session.wakeSendWaiters()
    }

    internal suspend fun drainUnreadBytes(): Long = mu.withLock {
        val dropped = unreadBytes
        unreadBytes = 0L
        dataChunks.clear()
        wsFragParts.clear()
        wsFragLength = 0L
        wsMessages.clear()
        dropped
    }

    internal fun deliverRespHead(head: MuxHttpRespHeadPayload) {
        respHeadDeferred.complete(head)
    }

    suspend fun readHttpRespHead(): MuxHttpRespHeadPayload = respHeadDeferred.await()

    suspend fun writeHttpRespHead(head: MuxHttpRespHeadPayload) {
        val raw = AuraWireJson.encodeToString(MuxHttpRespHeadPayload.serializer(), head).encodeToByteArray()
        session.enqueueControl(
            MuxFrame(
                type = RelayMuxConstants.FRAME_HTTP_RESP_HEAD,
                streamId = id,
                payload = raw,
            ),
        )
    }

    internal fun deliverWsAccept(head: MuxWsAcceptPayload) {
        wsAcceptDeferred.complete(head)
    }

    suspend fun waitWsAccept(): MuxWsAcceptPayload = wsAcceptDeferred.await()

    suspend fun writeWsAccept(head: MuxWsAcceptPayload = MuxWsAcceptPayload()) {
        val raw = AuraWireJson.encodeToString(MuxWsAcceptPayload.serializer(), head).encodeToByteArray()
        session.enqueueControl(
            MuxFrame(
                type = RelayMuxConstants.FRAME_WS_ACCEPT,
                streamId = id,
                payload = raw,
            ),
        )
    }

    internal suspend fun deliverData(payload: ByteArray, eof: Boolean) {
        val dropBytes = mu.withLock {
            if (closed) {
                payload.size.toLong()
            } else {
                if (payload.isNotEmpty() || eof) {
                    dataChunks.addLast(DataChunk(payload, eof))
                    unreadBytes += payload.size.toLong()
                }
                if (eof) {
                    dataEof = true
                }
                0L
            }
        }
        if (dropBytes > 0L) {
            session.creditConnRecv(dropBytes)
            return
        }
        dataSignal.trySend(Unit)
    }

    suspend fun readDataChunk(): Pair<ByteArray, Boolean>? {
        while (true) {
            var chunk: DataChunk? = null
            var isEof = false
            var err: Throwable? = null
            mu.withLock {
                if (dataChunks.isNotEmpty()) {
                    chunk = dataChunks.removeFirst()
                    unreadBytes -= (chunk?.data?.size ?: 0).toLong()
                } else if (dataEof) {
                    isEof = true
                } else if (closed) {
                    err = closeCause ?: RelayProtocolException("mux stream closed")
                }
            }
            val c = chunk
            if (c != null) {
                if (c.data.isNotEmpty()) {
                    session.updateStreamRecvCredit(this, c.data.size.toLong())
                }
                return c.data to c.eof
            }
            if (isEof) return null
            if (err != null) throw err
            dataSignal.receive()
        }
    }

    suspend fun writeData(data: ByteArray, eof: Boolean) {
        if (data.isEmpty()) {
            if (!eof) return
            session.enqueueData(
                this,
                MuxFrame(
                    type = RelayMuxConstants.FRAME_STREAM_DATA,
                    flags = RelayMuxConstants.FLAG_EOF,
                    streamId = id,
                ),
            )
            return
        }
        var offset = 0
        while (offset < data.size) {
            val end = minOf(offset + RelayMuxConstants.MAX_CHUNK_BYTES, data.size)
            val chunk = data.copyOfRange(offset, end)
            offset = end
            val flags = if (eof && offset == data.size) RelayMuxConstants.FLAG_EOF else 0.toByte()
            session.enqueueData(
                this,
                MuxFrame(
                    type = RelayMuxConstants.FRAME_STREAM_DATA,
                    flags = flags,
                    streamId = id,
                    payload = chunk,
                ),
            )
        }
    }

    internal suspend fun deliverWsChunk(binaryMsg: Boolean, payload: ByteArray, fin: Boolean): WsChunkOutcome {
        var closedDrop = 0L
        val outcome = mu.withLock {
            if (closed) {
                closedDrop = payload.size.toLong()
                return@withLock WsChunkOutcome()
            }
            if (!wsFragActive) {
                wsFragActive = true
                wsFragBinary = binaryMsg
                wsFragParts.clear()
                wsFragLength = 0L
                wsFragCreditBytes = 0L
            } else if (wsFragBinary != binaryMsg) {
                return@withLock WsChunkOutcome(rstCode = RelayMuxConstants.RST_PROTOCOL_ERROR)
            }
            if (wsFragLength + payload.size.toLong() > wsReadLimit) {
                return@withLock WsChunkOutcome(rstCode = RelayMuxConstants.RST_FRAME_TOO_LARGE)
            }
            if (payload.isNotEmpty()) {
                wsFragParts.add(payload)
                wsFragLength += payload.size.toLong()
            }
            var earlyCredit = 0L
            if (!fin && wsMessages.isEmpty()) {
                earlyCredit = payload.size.toLong()
            } else {
                wsFragCreditBytes += payload.size.toLong()
                unreadBytes += payload.size.toLong()
            }
            if (fin) {
                val assembled = ByteArray(wsFragLength.toInt())
                var pos = 0
                for (part in wsFragParts) {
                    part.copyInto(assembled, pos)
                    pos += part.size
                }
                wsMessages.addLast(
                    WsQueuedMessage(
                        msg = MuxWsMessage(binary = wsFragBinary, data = assembled),
                        creditSize = wsFragCreditBytes,
                    ),
                )
                wsFragActive = false
                wsFragParts.clear()
                wsFragLength = 0L
                wsFragCreditBytes = 0L
            }
            WsChunkOutcome(earlyCredit = earlyCredit)
        }
        if (closedDrop > 0L) {
            session.creditConnRecv(closedDrop)
        }
        if (fin && outcome.rstCode == null) {
            wsSignal.trySend(Unit)
        }
        return outcome
    }

    internal suspend fun deliverWsClose(info: MuxWsCloseInfo) {
        mu.withLock { wsCloseInfo = info }
        forceClose(RelayProtocolException("websocket closed by peer"))
    }

    suspend fun readWsMessage(): MuxWsMessage? {
        while (true) {
            var queued: WsQueuedMessage? = null
            var extraCredit = 0L
            var isClosed = false
            mu.withLock {
                if (wsMessages.isNotEmpty()) {
                    queued = wsMessages.removeFirst()
                    val credit = queued?.creditSize ?: 0L
                    unreadBytes -= credit
                    if (wsMessages.isEmpty() && wsFragActive && wsFragCreditBytes > 0L) {
                        extraCredit = wsFragCreditBytes
                        wsFragCreditBytes = 0L
                        unreadBytes -= extraCredit
                    }
                } else if (closed) {
                    isClosed = true
                }
            }
            val item = queued
            if (item != null) {
                val totalCredit = item.creditSize + extraCredit
                if (totalCredit > 0L) {
                    session.updateStreamRecvCredit(this, totalCredit)
                }
                return item.msg
            }
            if (isClosed) return null
            wsSignal.receive()
        }
    }

    suspend fun writeWsMessage(binary: Boolean, data: ByteArray) {
        val frameType = if (binary) RelayMuxConstants.FRAME_WS_BIN else RelayMuxConstants.FRAME_WS_TEXT
        if (data.isEmpty()) {
            session.enqueueData(
                this,
                MuxFrame(
                    type = frameType,
                    flags = RelayMuxConstants.FLAG_FIN,
                    streamId = id,
                ),
            )
            return
        }
        var offset = 0
        while (offset < data.size) {
            val end = minOf(offset + RelayMuxConstants.MAX_CHUNK_BYTES, data.size)
            val chunk = data.copyOfRange(offset, end)
            offset = end
            val flags = if (offset == data.size) RelayMuxConstants.FLAG_FIN else 0.toByte()
            session.enqueueData(
                this,
                MuxFrame(
                    type = frameType,
                    flags = flags,
                    streamId = id,
                    payload = chunk,
                ),
            )
        }
    }

    suspend fun closeWs(code: Int, reason: String) = withContext(NonCancellable) {
        try {
            session.enqueueControl(
                MuxFrame(
                    type = RelayMuxConstants.FRAME_WS_CLOSE,
                    streamId = id,
                    payload = MuxCodec.encodeWsClose(code, reason),
                ),
            )
        } catch (_: Exception) {
        }
        forceClose(RelayProtocolException("websocket closed locally"))
        session.removeStream(id)
    }

    suspend fun reset(code: Int) = withContext(NonCancellable) {
        try {
            session.enqueueControl(
                MuxFrame(
                    type = RelayMuxConstants.FRAME_STREAM_RST,
                    streamId = id,
                    payload = MuxCodec.encodeStreamRst(code),
                ),
            )
        } catch (_: Exception) {
        }
        forceClose(RelayProtocolException(MuxCodec.rstReasonText(code)))
        session.removeStream(id)
    }

    suspend fun finish() = withContext(NonCancellable) {
        forceClose(RelayProtocolException("mux stream finished"))
        session.removeStream(id)
    }
}
