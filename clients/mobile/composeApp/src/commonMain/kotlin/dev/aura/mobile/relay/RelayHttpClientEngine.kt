package dev.aura.mobile.relay

import io.ktor.client.engine.HttpClientEngine
import io.ktor.client.engine.HttpClientEngineBase
import io.ktor.client.engine.HttpClientEngineCapability
import io.ktor.client.engine.HttpClientEngineConfig
import io.ktor.client.engine.callContext
import io.ktor.client.plugins.HttpTimeoutCapability
import io.ktor.client.plugins.websocket.WebSocketCapability
import io.ktor.client.request.HttpRequestData
import io.ktor.client.request.HttpResponseData
import io.ktor.http.Headers
import io.ktor.http.HeadersBuilder
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpProtocolVersion
import io.ktor.http.HttpStatusCode
import io.ktor.http.content.OutgoingContent
import io.ktor.util.date.GMTDate
import io.ktor.utils.io.ByteChannel
import io.ktor.utils.io.ByteReadChannel
import io.ktor.utils.io.InternalAPI
import io.ktor.utils.io.close
import io.ktor.utils.io.readAvailable
import io.ktor.utils.io.writeFully
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeout
import kotlinx.coroutines.withTimeoutOrNull

class RelayHttpClientEngine(
    private val directDelegate: HttpClientEngine,
    private val relayManager: RelayTransportManager,
    private val defaultRequestTimeoutMs: Long = DEFAULT_REQUEST_TIMEOUT_MS,
    private val uploadTimeoutMs: Long = UPLOAD_TIMEOUT_MS,
) : HttpClientEngineBase("aura-relay") {
    companion object {
        const val DEFAULT_REQUEST_TIMEOUT_MS: Long = 30_000L
        const val UPLOAD_TIMEOUT_MS: Long = 300_000L
    }

    override val config: HttpClientEngineConfig = HttpClientEngineConfig()

    override val supportedCapabilities: Set<HttpClientEngineCapability<*>> = setOf(
        HttpTimeoutCapability,
        WebSocketCapability,
    )

    @InternalAPI
    override suspend fun execute(data: HttpRequestData): HttpResponseData {
        val callCtx = callContext()
        val host = data.url.host.lowercase()
        val isSynthetic = host.endsWith(RelayProtocol.SYNTHETIC_HOST_SUFFIX)
        val route = relayManager.resolveRouteForHost(host)

        if (isSynthetic) {
            if (route == null) {
                throw RelayProtocolException("No encrypted relay route registered for $host")
            }
            return executeViaRelay(data, route, callCtx)
        }

        if (route == null) {
            val response = directDelegate.execute(data)
            relayManager.recordTransportMode(ActiveTransportMode.DIRECT_HTTPS)
            return response
        }

        if (relayManager.isStickyRelay(host)) {
            if (!isWebSocketRequest(data)) {
                relayManager.triggerBackgroundDirectProbe(host) {
                    probeDirectOrigin(data)
                }
            }
            return executeViaRelay(data, route, callCtx)
        }

        val directResponse = try {
            withTimeoutOrNull(relayManager.directBudgetMs) {
                directDelegate.execute(data)
            }
        } catch (c: CancellationException) {
            throw c
        } catch (_: Exception) {
            null
        }
        if (directResponse != null) {
            relayManager.clearRelaySticky(host)
            relayManager.recordTransportMode(ActiveTransportMode.DIRECT_HTTPS)
            return directResponse
        }
        relayManager.markRelaySticky(host)
        return executeViaRelay(data, route, callCtx)
    }

    override fun close() {
        super.close()
        relayManager.close()
        directDelegate.close()
    }

    @OptIn(InternalAPI::class)
    private suspend fun probeDirectOrigin(template: HttpRequestData): Boolean {
        val probeReq = HttpRequestData(
            url = io.ktor.http.URLBuilder(template.url).apply {
                protocol = if (template.url.protocol.name == "http" || template.url.protocol.name == "ws") {
                    io.ktor.http.URLProtocol.HTTP
                } else {
                    io.ktor.http.URLProtocol.HTTPS
                }
                encodedPathSegments = listOf("v1", "app", "identity")
                parameters.clear()
                parameters.append("nonce", "0123456789abcdef0123456789abcdef")
            }.build(),
            method = io.ktor.http.HttpMethod.Get,
            headers = Headers.Empty,
            body = io.ktor.client.utils.EmptyContent,
            executionContext = Job(),
            attributes = io.ktor.util.Attributes(),
        )
        return try {
            val resp = directDelegate.execute(probeReq)
            resp.statusCode.value in 200..499
        } catch (c: CancellationException) {
            throw c
        } catch (_: Exception) {
            false
        }
    }

    private fun isWebSocketRequest(data: HttpRequestData): Boolean {
        val proto = data.url.protocol.name.lowercase()
        return proto == "ws" || proto == "wss"
    }

    private fun isUploadRequest(data: HttpRequestData): Boolean {
        val path = data.url.encodedPath
        if (path.endsWith("/attachments") || path.contains("/artifacts")) {
            return true
        }
        val contentType = data.body.contentType?.toString().orEmpty().lowercase()
        if (contentType.startsWith("multipart/")) {
            return true
        }
        val len = data.body.contentLength ?: 0L
        return len > RelayMuxConstants.MAX_CHUNK_BYTES.toLong()
    }

    private fun resolveTimeoutMs(data: HttpRequestData): Long {
        val configured = data.getCapabilityOrNull(HttpTimeoutCapability)?.requestTimeoutMillis
        if (isUploadRequest(data)) {
            return maxOf(configured ?: uploadTimeoutMs, uploadTimeoutMs)
        }
        return configured ?: defaultRequestTimeoutMs
    }

    private suspend fun executeViaRelay(
        data: HttpRequestData,
        route: RelayRouteConfig,
        callCtx: kotlin.coroutines.CoroutineContext,
    ): HttpResponseData {
        val isWs = isWebSocketRequest(data)
        val idempotentMethod = data.method == io.ktor.http.HttpMethod.Get ||
            data.method == io.ktor.http.HttpMethod.Head ||
            data.method == io.ktor.http.HttpMethod.Options
        val maxAttempts = if (!isWs && idempotentMethod) 2 else 1
        var attempt = 0
        while (true) {
            attempt++
            val requestTime = GMTDate()
            val (mux, wasCached) = relayManager.getOrConnectSessionWithReuseInfo(route)
            try {
                if (isWs) {
                    val head = MuxOpenWsPayload(
                        path = buildEncodedPathAndQuery(data),
                        headers = collectRequestHeaders(data),
                    )
                    val stream = mux.openWs(head)
                    relayManager.recordTransportMode(ActiveTransportMode.ENCRYPTED_RELAY_E2EE)
                    val wsSession = RelayClientWebSocketSession(
                        muxSession = mux,
                        stream = stream,
                        callContext = callCtx,
                    )
                    return HttpResponseData(
                        statusCode = HttpStatusCode.SwitchingProtocols,
                        requestTime = requestTime,
                        headers = Headers.Empty,
                        version = HttpProtocolVersion.HTTP_1_1,
                        body = wsSession,
                        callContext = callCtx,
                    )
                } else {
                    val timeoutMs = resolveTimeoutMs(data)
                    return withTimeout(timeoutMs) {
                        val head = MuxOpenHttpPayload(
                            method = data.method.value,
                            path = buildEncodedPathAndQuery(data),
                            headers = collectRequestHeaders(data),
                        )
                        val stream = mux.openHttp(head)
                        val uploadJob = CoroutineScope(callCtx).launch {
                            streamRequestBody(stream, data.body, callCtx)
                        }
                        try {
                            val respHead = stream.readHttpRespHead()
                            relayManager.recordTransportMode(ActiveTransportMode.ENCRYPTED_RELAY_E2EE)
                            val responseHeaders = buildKtorHeaders(respHead.headers)
                            val bodyChannel = openResponseBodyChannel(stream, uploadJob, callCtx)
                            HttpResponseData(
                                statusCode = HttpStatusCode.fromValue(respHead.status),
                                requestTime = requestTime,
                                headers = responseHeaders,
                                version = HttpProtocolVersion.HTTP_1_1,
                                body = bodyChannel,
                                callContext = callCtx,
                            )
                        } catch (c: CancellationException) {
                            uploadJob.cancel()
                            withContext(NonCancellable) {
                                stream.reset(RelayMuxConstants.RST_CANCELLED)
                            }
                            throw c
                        } catch (e: Exception) {
                            uploadJob.cancel()
                            stream.reset(RelayMuxConstants.RST_INTERNAL)
                            throw e
                        }
                    }
                }
            } catch (c: CancellationException) {
                throw c
            } catch (e: Exception) {
                if (mux.isClosed) {
                    relayManager.invalidateSession(route.routeId, mux)
                }
                if (attempt < maxAttempts && wasCached && e is RelayProtocolException && mux.isClosed) {
                    continue
                }
                throw e
            }
        }
    }

    private fun buildEncodedPathAndQuery(data: HttpRequestData): String {
        val path = data.url.encodedPath.ifEmpty { "/" }
        val query = data.url.encodedQuery
        return if (query.isEmpty()) path else "$path?$query"
    }

    private fun collectRequestHeaders(data: HttpRequestData): Map<String, List<String>> {
        val out = LinkedHashMap<String, MutableList<String>>()
        fun addHeader(name: String, value: String) {
            if (name.equals(HttpHeaders.AcceptEncoding, ignoreCase = true)) {
                return
            }
            val list = out.getOrPut(name) { ArrayList() }
            list.add(value)
        }
        data.headers.forEach { key, values ->
            for (v in values) {
                addHeader(key, v)
            }
        }
        data.body.headers.forEach { key, values ->
            if (!out.keys.any { it.equals(key, ignoreCase = true) }) {
                for (v in values) {
                    addHeader(key, v)
                }
            }
        }
        data.body.contentType?.let { ct ->
            if (!out.keys.any { it.equals(HttpHeaders.ContentType, ignoreCase = true) }) {
                addHeader(HttpHeaders.ContentType, ct.toString())
            }
        }
        data.body.contentLength?.let { len ->
            if (!out.keys.any { it.equals(HttpHeaders.ContentLength, ignoreCase = true) }) {
                addHeader(HttpHeaders.ContentLength, len.toString())
            }
        }
        return out
    }

    private suspend fun streamRequestBody(
        stream: RelayMuxStream,
        body: OutgoingContent,
        callCtx: kotlin.coroutines.CoroutineContext,
    ) {
        when (body) {
            is OutgoingContent.NoContent -> {
                stream.writeData(ByteArray(0), eof = true)
            }
            is OutgoingContent.ByteArrayContent -> {
                stream.writeData(body.bytes(), eof = true)
            }
            is OutgoingContent.ReadChannelContent -> {
                streamReadChannel(stream, body.readFrom())
            }
            is OutgoingContent.WriteChannelContent -> {
                val pipe = ByteChannel(autoFlush = true)
                val writerJob = CoroutineScope(callCtx).launch {
                    try {
                        body.writeTo(pipe)
                    } catch (c: CancellationException) {
                        pipe.close(c)
                        throw c
                    } catch (e: Exception) {
                        pipe.close(e)
                    } finally {
                        pipe.close()
                    }
                }
                try {
                    streamReadChannel(stream, pipe)
                } finally {
                    writerJob.join()
                }
            }
            is OutgoingContent.ProtocolUpgrade -> {
                stream.writeData(ByteArray(0), eof = true)
            }
            is OutgoingContent.ContentWrapper -> {
                streamRequestBody(stream, body.delegate(), callCtx)
            }
        }
    }

    private suspend fun streamReadChannel(stream: RelayMuxStream, channel: ByteReadChannel) {
        val buf = ByteArray(RelayMuxConstants.MAX_CHUNK_BYTES)
        while (true) {
            val read = channel.readAvailable(buf, 0, buf.size)
            if (read < 0) {
                stream.writeData(ByteArray(0), eof = true)
                break
            }
            if (read > 0) {
                stream.writeData(buf.copyOfRange(0, read), eof = false)
            }
        }
    }

    private fun openResponseBodyChannel(
        stream: RelayMuxStream,
        uploadJob: kotlinx.coroutines.Job,
        callCtx: kotlin.coroutines.CoroutineContext,
    ): ByteReadChannel {
        val channel = ByteChannel(autoFlush = true)
        CoroutineScope(callCtx).launch {
            try {
                while (true) {
                    val next = stream.readDataChunk() ?: break
                    val (bytes, eof) = next
                    if (bytes.isNotEmpty()) {
                        channel.writeFully(bytes)
                    }
                    if (eof) break
                }
                channel.close()
            } catch (c: CancellationException) {
                channel.close(c)
                throw c
            } catch (e: Exception) {
                channel.close(e)
            } finally {
                uploadJob.cancel()
                withContext(NonCancellable) {
                    stream.finish()
                }
            }
        }
        return channel
    }

    private fun buildKtorHeaders(map: Map<String, List<String>>): Headers {
        val builder = HeadersBuilder()
        for ((k, values) in map) {
            for (v in values) {
                builder.append(k, v)
            }
        }
        return builder.build()
    }
}
