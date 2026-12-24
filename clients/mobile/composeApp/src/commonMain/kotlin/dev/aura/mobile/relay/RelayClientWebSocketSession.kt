package dev.aura.mobile.relay

import io.ktor.utils.io.InternalAPI
import io.ktor.websocket.CloseReason
import io.ktor.websocket.DefaultWebSocketSession
import io.ktor.websocket.Frame
import io.ktor.websocket.WebSocketExtension
import io.ktor.websocket.readReason
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Deferred
import kotlinx.coroutines.Job
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.channels.ReceiveChannel
import kotlinx.coroutines.channels.SendChannel
import kotlinx.coroutines.launch
import kotlin.coroutines.CoroutineContext

class RelayClientWebSocketSession(
    private val muxSession: RelayMuxSession,
    private val stream: RelayMuxStream,
    callContext: CoroutineContext,
) : DefaultWebSocketSession {
    private val sessionJob = SupervisorJob(callContext[Job])
    override val coroutineContext: CoroutineContext = callContext + sessionJob
    private val scope = CoroutineScope(coroutineContext)

    override var masking: Boolean = false
    override var maxFrameSize: Long = RelayMuxConstants.MAX_WS_MESSAGE_BYTES
    override val extensions: List<WebSocketExtension<*>> = emptyList()
    override var pingIntervalMillis: Long = 0L
    override var timeoutMillis: Long = 15_000L

    private val closeReasonDeferred = CompletableDeferred<CloseReason>()
    override val closeReason: Deferred<CloseReason> = closeReasonDeferred

    private val incomingChannel = Channel<Frame>(capacity = 64)
    override val incoming: ReceiveChannel<Frame> = incomingChannel

    private val outgoingChannel = Channel<Frame>(capacity = 64)
    override val outgoing: SendChannel<Frame> = outgoingChannel

    init {
        scope.launch { readLoop() }
        scope.launch { writeLoop() }
    }

    @InternalAPI
    override fun start(negotiatedExtensions: List<WebSocketExtension<*>>) {
    }

    override suspend fun send(frame: Frame) {
        outgoingChannel.send(frame)
    }

    override suspend fun flush() {
    }

    @Suppress("OVERRIDE_DEPRECATION")
    override fun terminate() {
        val reason = CloseReason(CloseReason.Codes.NORMAL, "terminated")
        if (!closeReasonDeferred.isCompleted) {
            closeReasonDeferred.complete(reason)
        }
        incomingChannel.close()
        outgoingChannel.close()
        scope.launch(NonCancellable) {
            try {
                stream.closeWs(1000, "terminated")
            } finally {
                sessionJob.cancel()
            }
        }
    }

    private suspend fun readLoop() {
        try {
            while (true) {
                val msg = stream.readWsMessage() ?: break
                val frame = if (msg.binary) {
                    Frame.Binary(fin = true, data = msg.data)
                } else {
                    Frame.Text(fin = true, data = msg.data)
                }
                incomingChannel.send(frame)
            }
            val peerClose = stream.wsCloseReason()
            val reason = if (peerClose != null) {
                CloseReason(peerClose.code.toShort(), peerClose.reason)
            } else {
                CloseReason(CloseReason.Codes.NORMAL, "closed")
            }
            if (!closeReasonDeferred.isCompleted) {
                closeReasonDeferred.complete(reason)
            }
        } catch (c: CancellationException) {
            if (!closeReasonDeferred.isCompleted) {
                closeReasonDeferred.complete(CloseReason(CloseReason.Codes.NORMAL, "cancelled"))
            }
            throw c
        } catch (e: Exception) {
            if (!closeReasonDeferred.isCompleted) {
                closeReasonDeferred.complete(CloseReason(CloseReason.Codes.INTERNAL_ERROR, e.message ?: "error"))
            }
        } finally {
            incomingChannel.close()
            outgoingChannel.close()
        }
    }

    private suspend fun writeLoop() {
        try {
            for (frame in outgoingChannel) {
                when (frame) {
                    is Frame.Text -> stream.writeWsMessage(binary = false, data = frame.data)
                    is Frame.Binary -> stream.writeWsMessage(binary = true, data = frame.data)
                    is Frame.Close -> {
                        val parsed = frame.readReason()
                        val code = parsed?.code?.toInt() ?: 1000
                        val msg = parsed?.message ?: ""
                        stream.closeWs(code, msg)
                        val reason = CloseReason(code.toShort(), msg)
                        if (!closeReasonDeferred.isCompleted) {
                            closeReasonDeferred.complete(reason)
                        }
                        break
                    }
                    is Frame.Ping -> {
                        muxSession.ping()
                    }
                    is Frame.Pong -> Unit
                    else -> Unit
                }
            }
        } catch (c: CancellationException) {
            throw c
        } catch (e: Exception) {
            if (!closeReasonDeferred.isCompleted) {
                closeReasonDeferred.complete(CloseReason(CloseReason.Codes.INTERNAL_ERROR, e.message ?: "write failed"))
            }
        } finally {
            incomingChannel.close()
            outgoingChannel.close()
        }
    }
}
