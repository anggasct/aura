package dev.aura.mobile.protocol

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

@Serializable
data class ClientErrorBreadcrumb(
    val ts: String = "",
    val timestamp: String = "",
    val category: String = "",
    val message: String = "",
) {
    val displayTimestamp: String
        get() = timestamp.ifBlank { ts }
}

@Serializable
data class ClientErrorReport(
    @SerialName("client_platform") val clientPlatform: String,
    val kind: String,
    val severity: String,
    val title: String,
    val message: String,
    val component: String? = null,
    @SerialName("error_code") val errorCode: String? = null,
    @SerialName("route_or_screen") val routeOrScreen: String? = null,
    @SerialName("app_version") val appVersion: String? = null,
    @SerialName("os_version") val osVersion: String? = null,
    @SerialName("http_status") val httpStatus: Int? = null,
    @SerialName("operation_id") val operationId: String? = null,
    @SerialName("stack_trace") val stackTrace: String? = null,
    val breadcrumbs: List<ClientErrorBreadcrumb> = emptyList(),
    @SerialName("request_id") val requestId: String? = null,
)

@Serializable
data class ClientErrorIntakeRequest(
    val events: List<ClientErrorReport>,
)

@Serializable
data class ClientErrorIntakeResponse(
    val accepted: Int = 0,
    val deduplicated: Int = 0,
    @SerialName("group_ids") val groupIds: List<String> = emptyList(),
)

@Serializable
data class ClientErrorSummary(
    @SerialName("open_groups") val openGroups: Int = 0,
    @SerialName("fatal_groups_24h") val fatalGroups24h: Int = 0,
    @SerialName("events_24h") val events24h: Int = 0,
    @SerialName("by_platform") val byPlatform: Map<String, Int> = emptyMap(),
    @SerialName("sentry_forwarding_enabled") val sentryForwardingEnabled: Boolean = false,
)

@Serializable
data class DiagnosticsHealthFinding(
    val component: String = "",
    val checker: String = "",
    val status: String = "",
    val code: String = "",
    val detail: String = "",
    val message: String = "",
) {
    val displayComponent: String
        get() = component.ifBlank { checker }

    val displayDetail: String
        get() = detail.ifBlank { message }
}

@Serializable
data class ClientErrorGroupView(
    val id: String = "",
    val fingerprint: String = "",
    @SerialName("client_platform") val clientPlatform: String = "",
    val kind: String = "",
    val severity: String = "error",
    val status: String = "open",
    val title: String = "",
    val component: String = "",
    @SerialName("error_code") val errorCode: String = "",
    @SerialName("route_or_screen") val routeOrScreen: String = "",
    @SerialName("sample_message") val sampleMessage: String = "",
    @SerialName("sample_stack") val sampleStack: String = "",
    @SerialName("sample_app_version") val sampleAppVersion: String = "",
    @SerialName("occurrence_count") val occurrenceCount: Int = 1,
    @SerialName("affected_devices") val affectedDevices: Int = 1,
    @SerialName("last_device_id") val lastDeviceId: String = "",
    @SerialName("limitation_entry_id") val limitationEntryId: String = "",
    @SerialName("first_seen_at") val firstSeenAt: String = "",
    @SerialName("last_seen_at") val lastSeenAt: String = "",
    @SerialName("resolved_at") val resolvedAt: String = "",
    @SerialName("updated_at") val updatedAt: String = "",
)

@Serializable
data class ClientErrorEventView(
    val id: String = "",
    @SerialName("group_id") val groupId: String = "",
    @SerialName("device_id") val deviceId: String = "",
    @SerialName("client_platform") val clientPlatform: String = "",
    @SerialName("app_version") val appVersion: String = "",
    @SerialName("os_version") val osVersion: String = "",
    @SerialName("route_or_screen") val routeOrScreen: String = "",
    val kind: String = "",
    val severity: String = "error",
    @SerialName("error_code") val errorCode: String = "",
    @SerialName("http_status") val httpStatus: Int = 0,
    @SerialName("operation_id") val operationId: String = "",
    val message: String = "",
    @SerialName("stack_trace") val stackTrace: String = "",
    val breadcrumbs: List<ClientErrorBreadcrumb> = emptyList(),
    @SerialName("breadcrumbs_json") val breadcrumbsJson: String = "",
    @SerialName("request_id") val requestId: String = "",
    @SerialName("created_at") val createdAt: String = "",
) {
    val resolvedBreadcrumbs: List<ClientErrorBreadcrumb>
        get() {
            if (breadcrumbs.isNotEmpty()) return breadcrumbs
            val raw = breadcrumbsJson.trim()
            if (raw.isEmpty() || raw == "[]") return emptyList()
            return runCatching {
                AuraWireJson.decodeFromString<List<ClientErrorBreadcrumb>>(raw)
            }.getOrDefault(emptyList())
        }
}

@Serializable
data class ClientErrorListResponse(
    val summary: ClientErrorSummary = ClientErrorSummary(),
    @SerialName("health_findings") val healthFindings: List<DiagnosticsHealthFinding> = emptyList(),
    val groups: List<ClientErrorGroupView> = emptyList(),
    @SerialName("next_cursor") val nextCursor: String? = null,
)

@Serializable
data class ClientErrorDetailResponse(
    val group: ClientErrorGroupView = ClientErrorGroupView(),
    val events: List<ClientErrorEventView> = emptyList(),
)

@Serializable
data class ClientErrorStatusUpdateRequest(
    val status: String,
)

@Serializable
data class ClientErrorStatusUpdateResponse(
    val group: ClientErrorGroupView = ClientErrorGroupView(),
)

@Serializable
data class ClientErrorPromoteRequest(
    val note: String? = null,
)

@Serializable
data class ClientErrorPromoteResponse(
    val group: ClientErrorGroupView = ClientErrorGroupView(),
    @SerialName("limitation_entry_id") val limitationEntryId: String = "",
)

@Serializable
data class ClientErrorDeleteResponse(
    val deleted: Boolean = false,
    val id: String = "",
)

@Serializable
data class WsDiagnosticsClientErrorPayload(
    val action: String = "",
    @SerialName("group_id") val groupId: String = "",
    @SerialName("client_platform") val clientPlatform: String = "",
    val kind: String = "",
    val severity: String = "error",
    val status: String = "open",
    val title: String = "",
    @SerialName("occurrence_count") val occurrenceCount: Int = 1,
    @SerialName("open_groups_count") val openGroupsCount: Int = 0,
)

interface PendingCrashStore {
    fun readPendingCrash(): ClientErrorReport?
    fun clearPendingCrash()
}

object ClientDiagnosticsScrubber {
    private const val MAX_TITLE = 240
    private const val MAX_COMPONENT = 128
    private const val MAX_ROUTE = 160
    private const val MAX_MESSAGE = 1024
    private const val MAX_STACK = 8192
    private const val MAX_BREADCRUMBS = 15

    private val authHeaderRegex = Regex(
        """(?i)\b(authorization|cookie|set-cookie|x-api-key|x-goog-api-key|x-aura-csrf)\s*[:=]\s*(?:bearer\s+|bot\s+|basic\s+)?[^\s,;]+""",
    )
    private val bearerRegex = Regex("""(?i)\b(bearer|bot)\s+[A-Za-z0-9._~+/=-]{8,}""")
    private val jwtRegex = Regex("""eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}""")
    private val skKeyRegex = Regex("""\b(?:sk-[A-Za-z0-9_-]{12,}|sk-ant-[A-Za-z0-9_-]{12,}|ghp_[A-Za-z0-9]{20,}|xox[baprs]-[A-Za-z0-9-]{12,}|AIza[0-9A-Za-z_-]{20,}|aura_dev_[A-Za-z0-9_-]{10,})\b""")
    private val querySecretRegex = Regex("""(?i)([?&](?:token|access_token|api_key|key|secret|password|auth|sig|signature)=)[^&\s]+""")
    private val emailRegex = Regex("""\b[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}\b""")
    private val unixHomeRegex = Regex("""(/home/|/Users/)[^/\s]+/""")
    private val winHomeRegex = Regex("""([A-Za-z]:\\Users\\)[^\\\s]+\\""")
    private val untrustedTagRegex = Regex("""(?i)</?untrusted[^>]*>""")

    fun scrubText(raw: String, maxLen: Int = MAX_MESSAGE): String {
        if (raw.isEmpty()) return ""
        val cleaned = buildString(raw.length) {
            for (ch in raw) {
                val code = ch.code
                val isBidi = code in 0x202A..0x202E || code in 0x2066..0x2069 || code == 0x200E || code == 0x200F || code == 0x061C
                val isControl = code < 0x20 && ch != '\n' && ch != '\t'
                if (!isBidi && !isControl && code != 0x7F) {
                    append(ch)
                }
            }
        }
        var out = cleaned
        out = authHeaderRegex.replace(out) { "${it.groupValues[1]}: [REDACTED]" }
        out = bearerRegex.replace(out) { "${it.groupValues[1]} [REDACTED]" }
        out = jwtRegex.replace(out, "[REDACTED_JWT]")
        out = skKeyRegex.replace(out, "[REDACTED_KEY]")
        out = querySecretRegex.replace(out) { "${it.groupValues[1]}[REDACTED]" }
        out = emailRegex.replace(out, "[email]")
        out = unixHomeRegex.replace(out) { "${it.groupValues[1]}[user]/" }
        out = winHomeRegex.replace(out) { "${it.groupValues[1]}[user]\\" }
        out = untrustedTagRegex.replace(out, "[marker]")
        return out.trim().take(maxLen)
    }

    fun scrubRoute(raw: String?): String? {
        if (raw.isNullOrBlank()) return null
        val withoutQuery = raw.substringBefore('?')
        return scrubText(withoutQuery, MAX_ROUTE).ifBlank { null }
    }

    fun scrubReport(report: ClientErrorReport): ClientErrorReport {
        val scrubbedBreadcrumbs = report.breadcrumbs
            .takeLast(MAX_BREADCRUMBS)
            .map { bc ->
                val cleanTs = bc.displayTimestamp.take(40)
                ClientErrorBreadcrumb(
                    ts = cleanTs,
                    timestamp = cleanTs,
                    category = scrubText(bc.category, 48),
                    message = scrubText(bc.message, 200),
                )
            }
        return report.copy(
            title = scrubText(report.title, MAX_TITLE).ifBlank { "Client error" },
            message = scrubText(report.message, MAX_MESSAGE),
            component = report.component?.let { scrubText(it, MAX_COMPONENT).ifBlank { null } },
            errorCode = report.errorCode?.let { scrubText(it, 64).ifBlank { null } },
            routeOrScreen = scrubRoute(report.routeOrScreen),
            appVersion = report.appVersion?.take(64),
            osVersion = report.osVersion?.take(64),
            operationId = report.operationId?.let { scrubText(it, 128).ifBlank { null } },
            stackTrace = report.stackTrace?.let { scrubText(it, MAX_STACK).ifBlank { null } },
            breadcrumbs = scrubbedBreadcrumbs,
            requestId = report.requestId?.take(64),
        )
    }

    fun encodeBoundedReportJson(report: ClientErrorReport, maxBytes: Int): String {
        val scrubbed = scrubReport(report)
        val initial = AuraWireJson.encodeToString(ClientErrorReport.serializer(), scrubbed)
        if (initial.encodeToByteArray().size <= maxBytes) {
            return initial
        }

        var current = scrubbed
        val stack = current.stackTrace
        if (!stack.isNullOrEmpty()) {
            val withoutStack = current.copy(stackTrace = null)
            val withoutStackEncoded = AuraWireJson.encodeToString(ClientErrorReport.serializer(), withoutStack)
            if (withoutStackEncoded.encodeToByteArray().size <= maxBytes) {
                return fitStringFieldByBinarySearch(
                    source = stack,
                    maxBytes = maxBytes,
                ) { prefix ->
                    AuraWireJson.encodeToString(
                        ClientErrorReport.serializer(),
                        current.copy(stackTrace = prefix.ifEmpty { null }),
                    )
                }
            }
            current = withoutStack
        }

        if (current.message.isNotEmpty()) {
            val withoutMsg = current.copy(message = "")
            val withoutMsgEncoded = AuraWireJson.encodeToString(ClientErrorReport.serializer(), withoutMsg)
            if (withoutMsgEncoded.encodeToByteArray().size <= maxBytes) {
                return fitStringFieldByBinarySearch(
                    source = current.message,
                    maxBytes = maxBytes,
                ) { prefix ->
                    AuraWireJson.encodeToString(
                        ClientErrorReport.serializer(),
                        current.copy(message = prefix),
                    )
                }
            }
            current = withoutMsg
        }

        if (current.title.isNotEmpty()) {
            return fitStringFieldByBinarySearch(
                source = current.title,
                maxBytes = maxBytes,
            ) { prefix ->
                AuraWireJson.encodeToString(
                    ClientErrorReport.serializer(),
                    current.copy(title = prefix),
                )
            }
        }

        return AuraWireJson.encodeToString(ClientErrorReport.serializer(), current)
    }

    private fun fitStringFieldByBinarySearch(
        source: String,
        maxBytes: Int,
        encode: (String) -> String,
    ): String {
        var lo = 0
        var hi = source.length
        var bestEncoded = encode("")
        while (lo <= hi) {
            val mid = (lo + hi) ushr 1
            val safeMid = if (mid > 0 && mid < source.length && source[mid - 1].isHighSurrogate()) mid - 1 else mid
            val candidate = encode(source.substring(0, safeMid))
            if (candidate.encodeToByteArray().size <= maxBytes) {
                bestEncoded = candidate
                lo = mid + 1
            } else {
                hi = mid - 1
            }
        }
        return bestEncoded
    }
}
