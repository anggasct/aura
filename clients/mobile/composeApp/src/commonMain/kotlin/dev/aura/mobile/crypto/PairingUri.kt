package dev.aura.mobile.crypto

import dev.aura.mobile.network.ClientRuntimeInfo
import dev.aura.mobile.relay.RelayProtocol

data class PairingUri(
    val version: Int,
    val setupCode: String,
    val serverFingerprint: String,
    val serverUrl: String,
    val relayUrl: String? = null,
    val relayRouteId: String? = null,
    val relayStaticPubKeyB64Url: String? = null,
    val computerName: String? = null,
) {
    val hasRelay: Boolean
        get() = relayUrl != null && relayRouteId != null && relayStaticPubKeyB64Url != null

    val isRelayOnly: Boolean
        get() = hasRelay && RelayProtocol.isRelaySyntheticUrl(serverUrl)

    companion object {
        private val SETUP_CODE_REGEX = Regex("^[a-z2-7]{8}-[a-z2-7]{16}$")
        private val FINGERPRINT_REGEX = Regex("^sha256:[0-9a-f]{64}$")
        private val RAW_B64URL_REGEX = Regex("^[A-Za-z0-9_-]{43}$")

        fun parse(
            raw: String,
            allowedServicesHost: String = ClientRuntimeInfo.officialServicesHost,
        ): PairingUri {
            val trimmed = raw.trim()
            val query = when {
                trimmed.startsWith("aura://pair?") -> {
                    val q = trimmed.substringAfter("aura://pair?")
                    require(!q.contains('#')) { "pairing URI must not contain a fragment" }
                    q
                }
                trimmed.startsWith("https://", ignoreCase = true) -> {
                    extractAppLinkFragment(trimmed, allowedServicesHost)
                }
                else -> throw IllegalArgumentException("unsupported pairing link")
            }

            val params = parseQueryParams(query)
            require(!params["mode"].equals("web-login", ignoreCase = true)) {
                "not a pairing link"
            }

            val version = params["v"]?.toIntOrNull()
                ?: throw IllegalArgumentException("pairing link missing version")
            require(version == 1) { "unsupported pairing link version: $version" }

            val code = params["code"]?.trim()?.lowercase()
                ?: throw IllegalArgumentException("pairing link missing setup code")
            require(SETUP_CODE_REGEX.matches(code)) { "invalid setup code format" }

            val fp = params["fp"]?.trim()?.lowercase()
                ?: throw IllegalArgumentException("pairing link missing server fingerprint")
            require(FINGERPRINT_REGEX.matches(fp)) { "invalid server fingerprint format" }

            val urlRaw = params["url"]?.trim()
                ?: throw IllegalArgumentException("pairing link missing server url")
            val canonicalUrl = CanonicalBaseUrl.normalize(urlRaw)

            val rawRelay = params["relay"]?.trim()?.takeIf { it.isNotEmpty() }
            val rawRoute = params["route"]?.trim()?.lowercase()?.takeIf { it.isNotEmpty() }
            val rawRpk = params["rpk"]?.trim()?.takeIf { it.isNotEmpty() }

            val anyRelayPresent = rawRelay != null || rawRoute != null || rawRpk != null
            val syntheticRouteFromUrl = RelayProtocol.extractRouteIdFromSyntheticUrl(canonicalUrl)
            val isSyntheticHostUrl = RelayProtocol.isRelaySyntheticUrl(canonicalUrl)

            if (isSyntheticHostUrl) {
                require(syntheticRouteFromUrl != null) { "invalid synthetic relay server url" }
                require(anyRelayPresent) { "relay server url requires relay, route, and rpk parameters" }
            }

            val validatedRelayUrl: String?
            val validatedRouteId: String?
            val validatedRpk: String?
            if (anyRelayPresent) {
                require(rawRelay != null && rawRoute != null && rawRpk != null) {
                    "pairing link with relay parameters must include relay, route, and rpk"
                }
                validatedRelayUrl = RelayProtocol.normalizeRelayWssUrl(rawRelay, allowLoopbackWs = true)
                require(RelayProtocol.isValidRouteId(rawRoute)) { "invalid relay route_id format" }
                require(RAW_B64URL_REGEX.matches(rawRpk)) { "invalid relay static public key encoding" }
                val rpkBytes = PlatformCrypto.base64UrlDecode(rawRpk)
                require(rpkBytes.size == 32 && !RelayProtocol.isAllZeroBytes(rpkBytes)) {
                    "invalid relay static X25519 public key"
                }
                if (syntheticRouteFromUrl != null) {
                    require(syntheticRouteFromUrl == rawRoute) {
                        "synthetic relay url route does not match route parameter"
                    }
                }
                validatedRouteId = rawRoute
                validatedRpk = rawRpk
            } else {
                validatedRelayUrl = null
                validatedRouteId = null
                validatedRpk = null
            }

            val computerName = params["name"]?.trim()?.takeIf { it.isNotEmpty() }

            return PairingUri(
                version = version,
                setupCode = code,
                serverFingerprint = fp,
                serverUrl = canonicalUrl,
                relayUrl = validatedRelayUrl,
                relayRouteId = validatedRouteId,
                relayStaticPubKeyB64Url = validatedRpk,
                computerName = computerName,
            )
        }

        internal fun isMatchingAppLink(
            raw: String,
            allowedServicesHost: String = ClientRuntimeInfo.officialServicesHost,
        ): Boolean = try {
            extractAppLinkFragment(raw.trim(), allowedServicesHost).isNotEmpty()
        } catch (_: Exception) {
            false
        }

        internal fun extractAppLinkFragment(
            trimmed: String,
            allowedServicesHost: String,
        ): String {
            require('\u0000' !in trimmed) { "invalid pairing link" }
            val expectedHost = normalizeServicesHost(allowedServicesHost)
            require(expectedHost.isNotEmpty()) { "official services host is not configured" }

            val schemeEnd = trimmed.indexOf("://")
            require(schemeEnd > 0) { "missing scheme" }
            val scheme = trimmed.substring(0, schemeEnd).lowercase()
            require(scheme == "https") { "app link must use https" }

            val rest = trimmed.substring(schemeEnd + 3)
            val hashIdx = rest.indexOf('#')
            require(hashIdx > 0 && hashIdx + 1 < rest.length) { "app link missing fragment parameters" }

            val beforeFragment = rest.substring(0, hashIdx)
            val fragment = rest.substring(hashIdx + 1)
            require('?' !in beforeFragment) { "app link must not carry query parameters" }

            val slashIdx = beforeFragment.indexOf('/')
            require(slashIdx > 0) { "app link missing path" }
            val authority = beforeFragment.substring(0, slashIdx)
            val path = beforeFragment.substring(slashIdx)
            require('@' !in authority && authority.isNotEmpty()) { "invalid app link authority" }
            require(path == "/p") { "unsupported app link path" }

            val actualHost = normalizeServicesAuthority(authority)
            require(actualHost == expectedHost) { "app link host is not trusted" }
            return fragment
        }

        private fun normalizeServicesHost(raw: String): String {
            val cleaned = raw.trim()
                .removePrefix("https://")
                .removePrefix("http://")
                .trimEnd('/')
                .lowercase()
            if (cleaned.isEmpty()) return ""
            return normalizeServicesAuthority(cleaned)
        }

        private fun normalizeServicesAuthority(authority: String): String {
            val trimmed = authority.trim().lowercase()
            require(trimmed.isNotEmpty() && '@' !in trimmed) { "invalid host" }
            if (trimmed.startsWith('[')) {
                val close = trimmed.indexOf(']')
                require(close > 1) { "invalid IPv6 host" }
                val tail = trimmed.substring(close + 1)
                return when {
                    tail.isEmpty() || tail == ":443" -> trimmed.substring(0, close + 1)
                    tail.startsWith(':') -> {
                        val port = tail.substring(1)
                        require(port.isNotEmpty() && port.all { it.isDigit() }) { "invalid port" }
                        trimmed
                    }
                    else -> throw IllegalArgumentException("invalid host port")
                }
            }
            val colon = trimmed.lastIndexOf(':')
            if (colon < 0) return trimmed
            val host = trimmed.substring(0, colon)
            val port = trimmed.substring(colon + 1)
            require(host.isNotEmpty() && port.isNotEmpty() && port.all { it.isDigit() }) { "invalid host port" }
            return if (port == "443") host else "$host:$port"
        }
    }
}

data class SetupUri(
    val serverUrl: String,
    val serverFingerprint: String,
    val setupToken: String,
) {
    companion object {
        private val FINGERPRINT_REGEX = Regex("^sha256:[0-9a-f]{64}$")
        private val TOKEN_REGEX = Regex("^[0-9a-fA-F]{32,128}$")

        fun isSetupUri(raw: String): Boolean = raw.trim().startsWith("aura://setup?")

        fun parse(raw: String): SetupUri {
            val trimmed = raw.trim()
            require(trimmed.startsWith("aura://setup?")) { "setup URI must start with aura://setup?" }
            val query = trimmed.substringAfter("aura://setup?")
            require(!query.contains('#')) { "setup URI must not contain a fragment" }

            val params = parseQueryParams(query)

            val urlRaw = params["url"]?.trim()
                ?: throw IllegalArgumentException("setup URI missing server url")
            val canonicalUrl = CanonicalBaseUrl.normalize(urlRaw)

            val fp = params["fp"]?.trim()?.lowercase()
                ?: throw IllegalArgumentException("setup URI missing server fingerprint")
            require(FINGERPRINT_REGEX.matches(fp)) { "invalid server fingerprint format" }

            val token = params["token"]?.trim()
                ?: throw IllegalArgumentException("setup URI missing setup token")
            require(TOKEN_REGEX.matches(token)) { "invalid setup token format" }

            return SetupUri(
                serverUrl = canonicalUrl,
                serverFingerprint = fp,
                setupToken = token.lowercase(),
            )
        }
    }
}

data class WebLoginQrUri(
    val loginId: String,
    val serverFingerprint: String,
)

sealed interface AuraLink {
    data class Pair(val uri: PairingUri) : AuraLink
    data class Setup(val uri: SetupUri) : AuraLink
    data class WebLogin(val uri: WebLoginQrUri) : AuraLink

    companion object {
        fun parse(
            raw: String,
            allowedServicesHost: String = ClientRuntimeInfo.officialServicesHost,
        ): AuraLink {
            val trimmed = raw.trim()
            return when {
                trimmed.startsWith("https://", ignoreCase = true) ||
                    trimmed.startsWith("http://", ignoreCase = true) -> {
                    if (isWebLoginQrUri(trimmed, allowedServicesHost)) {
                        WebLogin(parseWebLoginQrUri(trimmed, allowedServicesHost))
                    } else {
                        Pair(PairingUri.parse(trimmed, allowedServicesHost))
                    }
                }
                trimmed.startsWith("aura://pair?") ->
                    Pair(PairingUri.parse(trimmed, allowedServicesHost))
                trimmed.startsWith("aura://setup?") ->
                    Setup(SetupUri.parse(trimmed))
                trimmed.startsWith("aura://web-login?") ->
                    WebLogin(parseWebLoginQrUri(trimmed, allowedServicesHost))
                else -> throw IllegalArgumentException("unsupported Aura link")
            }
        }

        fun parseOrNull(
            raw: String,
            allowedServicesHost: String = ClientRuntimeInfo.officialServicesHost,
        ): AuraLink? = try {
            parse(raw, allowedServicesHost)
        } catch (_: Exception) {
            null
        }
    }
}

private val WEB_LOGIN_ID_REGEX = Regex("^[A-Za-z0-9_-]{8,128}$")
private val WEB_LOGIN_FINGERPRINT_REGEX = Regex("^sha256:[0-9a-f]{64}$")

fun isWebLoginQrUri(
    raw: String,
    allowedServicesHost: String = ClientRuntimeInfo.officialServicesHost,
): Boolean {
    val trimmed = raw.trim()
    if (trimmed.startsWith("aura://web-login?")) {
        return true
    }
    if (!trimmed.startsWith("https://", ignoreCase = true)) {
        return false
    }
    val fragment = try {
        PairingUri.extractAppLinkFragment(trimmed, allowedServicesHost)
    } catch (_: Exception) {
        return false
    }
    val params = try {
        parseQueryParams(fragment)
    } catch (_: Exception) {
        return false
    }
    return params["mode"] == "web-login"
}

fun isSupportedAuraQrUri(
    raw: String,
    allowedServicesHost: String = ClientRuntimeInfo.officialServicesHost,
): Boolean {
    val trimmed = raw.trim()
    return trimmed.startsWith("aura://pair?") ||
        trimmed.startsWith("aura://setup?") ||
        isWebLoginQrUri(trimmed, allowedServicesHost) ||
        PairingUri.isMatchingAppLink(trimmed, allowedServicesHost)
}

fun parseWebLoginQrUri(
    raw: String,
    allowedServicesHost: String = ClientRuntimeInfo.officialServicesHost,
): WebLoginQrUri {
    val trimmed = raw.trim()
    val params = when {
        trimmed.startsWith("aura://web-login?") -> {
            val query = trimmed.substringAfter("aura://web-login?")
            require(query.isNotEmpty()) { "web login link missing parameters" }
            require(!query.contains('#')) { "web login link must not contain a fragment" }
            parseQueryParams(query)
        }
        trimmed.startsWith("https://", ignoreCase = true) -> {
            val fragment = PairingUri.extractAppLinkFragment(trimmed, allowedServicesHost)
            val parsed = parseQueryParams(fragment)
            require(parsed["mode"] == "web-login") { "unsupported app link mode" }
            parsed
        }
        else -> throw IllegalArgumentException("unsupported web login link")
    }

    val loginId = params["id"]?.trim()
        ?: throw IllegalArgumentException("web login link missing login id")
    require(WEB_LOGIN_ID_REGEX.matches(loginId)) { "invalid web login id format" }

    val fp = params["fp"]?.trim()?.lowercase()
        ?: throw IllegalArgumentException("web login link missing server fingerprint")
    require(WEB_LOGIN_FINGERPRINT_REGEX.matches(fp)) { "invalid server fingerprint format" }

    return WebLoginQrUri(
        loginId = loginId,
        serverFingerprint = fp,
    )
}

fun verifyWebLoginServerFingerprint(qrFp: String, pairedServerFp: String): Boolean {
    val left = qrFp.trim().lowercase()
    val right = pairedServerFp.trim().lowercase()
    if (!WEB_LOGIN_FINGERPRINT_REGEX.matches(left) || !WEB_LOGIN_FINGERPRINT_REGEX.matches(right)) {
        return false
    }
    val leftBytes = left.encodeToByteArray()
    val rightBytes = right.encodeToByteArray()
    if (leftBytes.size != rightBytes.size) {
        return false
    }
    var diff = 0
    for (i in leftBytes.indices) {
        diff = diff or (leftBytes[i].toInt() xor rightBytes[i].toInt())
    }
    return diff == 0
}

private fun parseQueryParams(query: String): Map<String, String> {
    val params = LinkedHashMap<String, String>()
    for (segment in query.split('&')) {
        if (segment.isEmpty()) continue
        val eq = segment.indexOf('=')
        require(eq > 0) { "malformed query parameter" }
        val key = decodeQueryComponent(segment.substring(0, eq))
        val value = decodeQueryComponent(segment.substring(eq + 1))
        params[key] = value
    }
    return params
}

private fun decodeQueryComponent(input: String): String {
    val bytes = ArrayList<Byte>(input.length)
    var i = 0
    while (i < input.length) {
        val c = input[i]
        when {
            c == '+' -> {
                bytes.add(' '.code.toByte())
                i++
            }
            c == '%' && i + 2 < input.length -> {
                val hi = queryHexNibble(input[i + 1])
                val lo = queryHexNibble(input[i + 2])
                require(hi >= 0 && lo >= 0) { "invalid percent encoding" }
                bytes.add(((hi shl 4) or lo).toByte())
                i += 3
            }
            else -> {
                for (b in c.toString().encodeToByteArray()) {
                    bytes.add(b)
                }
                i++
            }
        }
    }
    return bytes.toByteArray().decodeToString()
}

private fun queryHexNibble(c: Char): Int = when (c) {
    in '0'..'9' -> c - '0'
    in 'a'..'f' -> c - 'a' + 10
    in 'A'..'F' -> c - 'A' + 10
    else -> -1
}

object CanonicalBaseUrl {
    fun normalize(raw: String): String {
        val trimmed = raw.trim()
        require(trimmed.isNotEmpty()) { "base URL must not be empty" }
        require('\u0000' !in trimmed) { "base URL must not contain NUL" }
        val schemeEnd = trimmed.indexOf("://")
        require(schemeEnd > 0) { "base URL must include scheme" }
        val scheme = trimmed.substring(0, schemeEnd).lowercase()
        require(scheme == "https" || scheme == "http") { "unsupported URL scheme: $scheme" }

        val rest = trimmed.substring(schemeEnd + 3)
        require('?' !in rest && '#' !in rest) { "base URL must not include query or fragment" }

        val pathStart = rest.indexOf('/')
        val authority = if (pathStart >= 0) rest.substring(0, pathStart) else rest
        val rawPath = if (pathStart >= 0) rest.substring(pathStart) else ""
        require('@' !in authority) { "base URL must not include userinfo" }
        require(authority.isNotEmpty()) { "base URL must include host" }

        val (host, port) = splitHostPort(authority)
        require(host.isNotEmpty()) { "base URL must include host" }
        val lowerHost = host.lowercase()
        val formattedHost = if (lowerHost.contains(':') && !lowerHost.startsWith('[')) {
            "[$lowerHost]"
        } else {
            lowerHost
        }

        val normalizedPort = when {
            port == null -> ""
            scheme == "https" && port == "443" -> ""
            scheme == "http" && port == "80" -> ""
            else -> ":$port"
        }

        val cleanPath = rawPath.trimEnd('/')
        return "$scheme://$formattedHost$normalizedPort$cleanPath"
    }

    private fun splitHostPort(authority: String): Pair<String, String?> {
        if (authority.startsWith('[')) {
            val close = authority.indexOf(']')
            require(close > 1) { "invalid IPv6 host" }
            val host = authority.substring(0, close + 1)
            val tail = authority.substring(close + 1)
            if (tail.isEmpty()) return host to null
            require(tail.startsWith(':')) { "invalid port delimiter" }
            val port = tail.substring(1)
            require(port.all { it.isDigit() } && port.isNotEmpty()) { "invalid port" }
            return host to port
        }
        val colon = authority.lastIndexOf(':')
        if (colon < 0) return authority to null
        val host = authority.substring(0, colon)
        val port = authority.substring(colon + 1)
        require(port.all { it.isDigit() } && port.isNotEmpty()) { "invalid port" }
        return host to port
    }
}
