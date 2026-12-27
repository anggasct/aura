package dev.aura.mobile

import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.GovernanceParsers
import dev.aura.mobile.protocol.IdentityProof
import dev.aura.mobile.protocol.InboxChangedPayload
import dev.aura.mobile.protocol.InboxEffectChallengeRequest
import dev.aura.mobile.protocol.InboxEffectChallengeResponse
import dev.aura.mobile.protocol.InboxEffectMarkRequest
import dev.aura.mobile.protocol.InboxEffectMarkResponse
import dev.aura.mobile.protocol.InboxItemResponse
import dev.aura.mobile.protocol.InboxListResponse
import dev.aura.mobile.protocol.InboxSeenRequest
import dev.aura.mobile.protocol.IssuePairCodeResponse
import dev.aura.mobile.protocol.MemoryAboutTimezoneResponse
import dev.aura.mobile.protocol.OperationDataParser
import dev.aura.mobile.protocol.PairRedeemRequest
import dev.aura.mobile.protocol.PairRedeemResponse
import dev.aura.mobile.protocol.PairStatusResponse
import dev.aura.mobile.protocol.PairedDeviceItem
import dev.aura.mobile.protocol.PushAckRequest
import dev.aura.mobile.protocol.PushOptionsResponse
import dev.aura.mobile.protocol.PushRegistrationRequest
import dev.aura.mobile.protocol.PushRegistrationResponse
import dev.aura.mobile.protocol.PushTestResponse
import dev.aura.mobile.protocol.RelayStatusResponse
import dev.aura.mobile.protocol.SendMessageAboutPayload
import dev.aura.mobile.protocol.SendMessageRequest
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.protocol.TeamGroup
import dev.aura.mobile.protocol.TeamGroupsResponse
import dev.aura.mobile.protocol.TeamTaskDetailResponse
import dev.aura.mobile.protocol.UnlockProof
import dev.aura.mobile.protocol.WebQrLoginApproveRequest
import dev.aura.mobile.protocol.WebQrLoginInspectResponse
import dev.aura.mobile.protocol.WebQrLoginStateResponse
import dev.aura.mobile.protocol.WorkflowRunItem
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.intOrNull
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import java.io.File
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

class CrossSurfaceContractGateTest {

    private data class ParamContract(
        val name: String,
        val kind: String,
        val required: Boolean,
        val surfaces: Set<String>,
        val enumValues: Set<String>,
    )

    private data class OperationContract(
        val id: String,
        val exposure: String,
        val preview: Boolean,
        val freshApproval: Boolean,
        val confirmation: String,
        val params: Map<String, ParamContract>,
        val outputFields: Set<String>,
    )

    private data class RestEndpointContract(
        val method: String,
        val path: String,
    )

    private data class ContractManifest(
        val schemaVersion: Int,
        val operations: Map<String, OperationContract>,
        val restEndpoints: List<RestEndpointContract>,
        val wsStreams: Set<String>,
        val approvalResolveActions: Set<String>,
        val errorCodes: Set<String>,
    )

    private fun locateRepoRoot(): File {
        var cur = File(System.getProperty("user.dir") ?: ".").canonicalFile
        repeat(8) {
            if (File(cur, "testdata/golden/app-contracts.json").isFile) {
                return cur
            }
            cur = cur.parentFile ?: return@repeat
        }
        error("Unable to locate testdata/golden/app-contracts.json from ${System.getProperty("user.dir")}")
    }

    private fun loadManifest(repoRoot: File): ContractManifest {
        val raw = File(repoRoot, "testdata/golden/app-contracts.json").readText()
        val root = Json.parseToJsonElement(raw).jsonObject
        val schemaVersion = root["schema_version"]?.jsonPrimitive?.intOrNull ?: 0

        val ops = mutableMapOf<String, OperationContract>()
        for (el in root["operations"]?.jsonArray ?: JsonArray(emptyList())) {
            val obj = el.jsonObject
            val id = obj["id"]?.jsonPrimitive?.content ?: continue
            val exposure = obj["exposure"]?.jsonPrimitive?.content ?: ""
            val preview = obj["preview"]?.jsonPrimitive?.booleanOrNull ?: false
            val freshApproval = obj["fresh_approval"]?.jsonPrimitive?.booleanOrNull ?: false
            val confirmation = obj["confirmation"]?.jsonPrimitive?.content ?: ""
            val params = mutableMapOf<String, ParamContract>()
            for (pEl in obj["params"]?.jsonArray ?: JsonArray(emptyList())) {
                val pObj = pEl.jsonObject
                val pName = pObj["name"]?.jsonPrimitive?.content ?: continue
                val pKind = pObj["kind"]?.jsonPrimitive?.content ?: ""
                val required = pObj["required"]?.jsonPrimitive?.booleanOrNull ?: false
                val surfaces = (pObj["surfaces"] as? JsonArray)
                    ?.mapNotNull { it.jsonPrimitive.content }
                    ?.toSet()
                    ?: emptySet()
                val enumValues = (pObj["enum"] as? JsonArray)
                    ?.mapNotNull { it.jsonPrimitive.content }
                    ?.toSet()
                    ?: emptySet()
                params[pName] = ParamContract(pName, pKind, required, surfaces, enumValues)
            }
            val outputFields = (obj["output"]?.jsonObject?.get("fields") as? JsonArray)
                ?.mapNotNull { it.jsonPrimitive.content }
                ?.toSet()
                ?: emptySet()
            ops[id] = OperationContract(
                id = id,
                exposure = exposure,
                preview = preview,
                freshApproval = freshApproval,
                confirmation = confirmation,
                params = params,
                outputFields = outputFields,
            )
        }

        val endpoints = (root["rest_endpoints"]?.jsonArray ?: JsonArray(emptyList())).map { el ->
            val obj = el.jsonObject
            RestEndpointContract(
                method = obj["method"]?.jsonPrimitive?.content ?: "",
                path = obj["path"]?.jsonPrimitive?.content ?: "",
            )
        }

        val wsStreams = (root["ws_frames"]?.jsonObject?.get("streams") as? JsonArray)
            ?.map { it.jsonPrimitive.content }
            ?.toSet()
            ?: emptySet()

        val approvalResolveActions = (root["approval_resolve_actions"] as? JsonArray)
            ?.map { it.jsonPrimitive.content }
            ?.toSet()
            ?: emptySet()

        val errorCodes = (root["error_codes"] as? JsonArray)
            ?.map { it.jsonPrimitive.content }
            ?.toSet()
            ?: emptySet()

        return ContractManifest(schemaVersion, ops, endpoints, wsStreams, approvalResolveActions, errorCodes)
    }

    private fun extractBalanced(src: String, openIdx: Int, openChar: Char, closeChar: Char): String? {
        var depth = 0
        var inString = false
        var i = openIdx
        while (i < src.length) {
            val ch = src[i]
            if (inString) {
                if (ch == '\\') {
                    i += 2
                    continue
                }
                if (ch == '"') {
                    inString = false
                }
                i++
                continue
            }
            if (ch == '"') {
                inString = true
                i++
                continue
            }
            if (ch == openChar) {
                depth++
            } else if (ch == closeChar) {
                depth--
                if (depth == 0) {
                    return src.substring(openIdx + 1, i)
                }
            }
            i++
        }
        return null
    }

    private fun normalizeMobilePath(rawPath: String): String {
        val noQuery = rawPath.substringBefore("?")
        val replaced = noQuery
            .replace(Regex("""\$\{[^}]+\}"""), ":param")
            .replace(Regex("""\$[A-Za-z_][A-Za-z0-9_]*"""), ":param")
        return replaced.trimEnd('/')
    }

    private fun pathMatchesContract(contractPath: String, clientPath: String): Boolean {
        val cSegs = contractPath.split('/').filter { it.isNotEmpty() }
        val mSegs = clientPath.split('/').filter { it.isNotEmpty() }
        if (cSegs.size != mSegs.size) {
            return false
        }
        for (i in cSegs.indices) {
            if (cSegs[i].startsWith(':')) {
                continue
            }
            if (cSegs[i] != mSegs[i]) {
                return false
            }
        }
        return true
    }

    @Test
    fun manifestLoadsAndContainsCanonicalContracts() {
        val repoRoot = locateRepoRoot()
        val manifest = loadManifest(repoRoot)
        assertEquals(1, manifest.schemaVersion)
        assertTrue(manifest.operations.size > 50, "Expected > 50 Go operations in manifest")
        assertTrue(manifest.restEndpoints.size > 50, "Expected > 50 REST endpoints in manifest")
        assertTrue(manifest.wsStreams.isNotEmpty(), "Expected WS streams in manifest")
        assertTrue(manifest.errorCodes.size > 10, "Expected error codes in manifest")
    }

    private fun findEnclosingCallArgs(src: String, pos: Int): String? {
        var depth = 0
        var inString = false
        var i = pos - 1
        while (i >= 0) {
            val ch = src[i]
            if (inString) {
                if (ch == '"' && (i == 0 || src[i - 1] != '\\')) {
                    inString = false
                }
                i--
                continue
            }
            if (ch == '"') {
                inString = true
                i--
                continue
            }
            if (ch == ')') {
                depth++
            } else if (ch == '(') {
                if (depth == 0) {
                    return extractBalanced(src, i, '(', ')')
                }
                depth--
            }
            i--
        }
        return null
    }

    private fun extractTopLevelPuts(body: String): List<Pair<String, String>> {
        val out = mutableListOf<Pair<String, String>>()
        val putStartRegex = Regex("""\bput\s*\(""")
        var depth = 0
        var inString = false
        var i = 0
        while (i < body.length) {
            val ch = body[i]
            if (inString) {
                if (ch == '\\') {
                    i += 2
                    continue
                }
                if (ch == '"') {
                    inString = false
                }
                i++
                continue
            }
            if (ch == '"') {
                inString = true
                i++
                continue
            }
            if (ch == '{') {
                depth++
                i++
                continue
            }
            if (ch == '}') {
                depth--
                i++
                continue
            }
            if (depth == 0) {
                val m = putStartRegex.matchAt(body, i)
                if (m != null) {
                    val openParen = m.range.last
                    val args = extractBalanced(body, openParen, '(', ')')
                    if (args != null) {
                        val comma = args.indexOf(',')
                        if (comma > 0) {
                            val keyRaw = args.substring(0, comma).trim()
                            val valRaw = args.substring(comma + 1).trim()
                            val keyMatch = Regex("""^"([a-zA-Z0-9_.-]+)"$""").find(keyRaw)
                            if (keyMatch != null) {
                                out += keyMatch.groupValues[1] to valRaw
                            }
                        }
                        i = openParen + args.length + 2
                        continue
                    }
                }
            }
            i++
        }
        return out
    }

    @Test
    fun mobileOperationCallsMatchGoContractManifest() {
        val repoRoot = locateRepoRoot()
        val manifest = loadManifest(repoRoot)
        val commonMainDir = File(repoRoot, "clients/mobile/composeApp/src/commonMain/kotlin/dev/aura/mobile")
        val ktFiles = commonMainDir.walkTopDown().filter { it.isFile && it.extension == "kt" }.toList()
        assertTrue(ktFiles.isNotEmpty(), "No Kotlin source files found under $commonMainDir")

        val namedOpRegex = Regex("""operationId\s*=\s*"([a-z0-9._-]+)"""")
        val positionalOpRegex = Regex("""\b(?:ops|operationCoordinator)\s*\.\s*(?:execute|preview)\s*\(\s*"([a-z0-9._-]+)"""")
        val challengeOnlyOperationIds = setOf("projects.approve_station_folder")

        val violations = mutableListOf<String>()
        var verifiedCalls = 0

        for (file in ktFiles) {
            val relPath = file.relativeTo(repoRoot).path
            val content = file.readText()

            val callMatches = mutableListOf<Pair<Int, String>>()
            namedOpRegex.findAll(content).forEach { m ->
                callMatches += m.range.first to m.groupValues[1]
            }
            positionalOpRegex.findAll(content).forEach { m ->
                callMatches += m.range.first to m.groupValues[1]
            }

            for ((matchIdx, opId) in callMatches) {
                if (opId in challengeOnlyOperationIds) {
                    continue
                }
                verifiedCalls++
                val spec = manifest.operations[opId]
                if (spec == null) {
                    violations += "$relPath: unknown operationId '$opId'"
                    continue
                }
                if (spec.exposure == "host") {
                    violations += "$relPath: operationId '$opId' is host-only and cannot be called from Mobile"
                    continue
                }

                val callArgs = findEnclosingCallArgs(content, matchIdx) ?: continue
                val buildObjMatch = Regex("""\binput\s*=\s*buildJsonObject\s*\{""").find(callArgs)
                if (buildObjMatch != null) {
                    val braceIdx = buildObjMatch.range.last
                    val body = extractBalanced(callArgs, braceIdx, '{', '}')
                    if (body != null) {
                        val providedKeys = mutableSetOf<String>()
                        for ((key, valueExpr) in extractTopLevelPuts(body)) {
                            providedKeys += key

                            val paramSpec = spec.params[key]
                            if (paramSpec == null) {
                                violations += "$relPath: operation '$opId' passes undeclared input key '$key'"
                                continue
                            }
                            if (paramSpec.enumValues.isNotEmpty()) {
                                val lit = Regex("""^"([^"]+)"$""").find(valueExpr)?.groupValues?.get(1)
                                if (lit != null && lit !in paramSpec.enumValues) {
                                    violations += "$relPath: operation '$opId' passes invalid enum literal '$lit' for '$key' (allowed: ${paramSpec.enumValues})"
                                }
                            }
                        }
                        for ((pName, pSpec) in spec.params) {
                            val appliesToChat = pSpec.surfaces.isEmpty() || "chat" in pSpec.surfaces
                            if (pSpec.required && appliesToChat && pName !in providedKeys) {
                                violations += "$relPath: operation '$opId' omits required input key '$pName'"
                            }
                        }
                    }
                }
            }
        }

        assertTrue(verifiedCalls >= 20, "Expected >= 20 Mobile operation call sites, found $verifiedCalls")
        assertEquals(emptyList(), violations, "Mobile <-> Go operation contract violations:\n${violations.joinToString("\n")}")
    }

    @Test
    fun mobileRestRoutesMatchGoContractManifest() {
        val repoRoot = locateRepoRoot()
        val manifest = loadManifest(repoRoot)
        val networkFiles = listOf(
            File(repoRoot, "clients/mobile/composeApp/src/commonMain/kotlin/dev/aura/mobile/network/AuraApiClient.kt"),
            File(repoRoot, "clients/mobile/composeApp/src/commonMain/kotlin/dev/aura/mobile/network/AuraRealtimeClient.kt"),
        )

        val routeRegex = Regex("""(/v1/app/[^"\s)]+)""")
        val violations = mutableListOf<String>()
        var verifiedRoutes = 0

        for (file in networkFiles) {
            assertTrue(file.isFile, "Missing Mobile client file: ${file.path}")
            val content = file.readText()
            val relPath = file.relativeTo(repoRoot).path

            for (m in routeRegex.findAll(content)) {
                val rawRoute = m.groupValues[1]
                val normalized = normalizeMobilePath(rawRoute)
                verifiedRoutes++

                val matched = manifest.restEndpoints.any { ep -> pathMatchesContract(ep.path, normalized) }
                if (!matched) {
                    violations += "$relPath: REST path '$normalized' (from '$rawRoute') not found in app-contracts.json"
                }
            }
        }

        assertTrue(verifiedRoutes >= 30, "Expected >= 30 Mobile REST routes, found $verifiedRoutes")
        assertEquals(emptyList(), violations, "Mobile <-> Go REST route violations:\n${violations.joinToString("\n")}")
    }

    @Test
    fun approvalResolveActionsAndCrossSurfaceEnumsMatchGoContractManifest() {
        val repoRoot = locateRepoRoot()
        val manifest = loadManifest(repoRoot)

        assertEquals(
            setOf("approve", "reject", "allow_scoped", "allow_standing"),
            manifest.approvalResolveActions,
            "Canonical approval_resolve_actions drifted in app-contracts.json",
        )

        val commonMainDir = File(repoRoot, "clients/mobile/composeApp/src/commonMain/kotlin/dev/aura/mobile")
        val ktFiles = commonMainDir.walkTopDown().filter { it.isFile && it.extension == "kt" }.toList()
        val resolveActionRegex = Regex("""ResolveApprovalRequest\s*\([\s\S]{0,240}?\baction\s*=\s*"([a-z0-9_-]+)"""")
        val approveCallRegex = Regex("""\bapprove\s*\([^)\n]*?\baction\s*=\s*"([a-z0-9_-]+)"""")
        val violations = mutableListOf<String>()
        var verifiedActions = 0

        for (file in ktFiles) {
            val relPath = file.relativeTo(repoRoot).path
            val content = file.readText()
            for (regex in listOf(resolveActionRegex, approveCallRegex)) {
                for (m in regex.findAll(content)) {
                    val action = m.groupValues[1]
                    verifiedActions++
                    if (action !in manifest.approvalResolveActions) {
                        violations += "$relPath: invalid approval resolve action '$action' (allowed: ${manifest.approvalResolveActions})"
                    }
                }
            }
        }
        assertTrue(verifiedActions >= 1, "Expected >= 1 Mobile approval resolve action literal")
        assertEquals(emptyList(), violations, "Approval action contract violations:\n${violations.joinToString("\n")}")

        val workflowRunsOp = requireNotNull(manifest.operations["workflow.runs"]) { "workflow.runs missing from manifest" }
        val statusEnum = workflowRunsOp.params["status"]?.enumValues ?: emptySet()
        assertTrue("suspended" in statusEnum, "workflow.runs status enum must include 'suspended'")
        val nonTerminalStatuses = statusEnum - setOf("succeeded", "failed", "cancelled")
        for (st in nonTerminalStatuses) {
            val run = WorkflowRunItem(id = "run-1", status = st)
            assertTrue(run.isActive, "WorkflowRunItem.isActive must be true for Go non-terminal status '$st'")
        }
        assertTrue(
            WorkflowRunItem(id = "run-1", status = "suspended").isWaitingApproval,
            "WorkflowRunItem.isWaitingApproval must be true for Go 'suspended' runs",
        )

        val workflowInspectOp = requireNotNull(manifest.operations["workflow.inspect"]) { "workflow.inspect missing from manifest" }
        assertTrue("awaiting_step_id" in workflowInspectOp.outputFields, "workflow.inspect must declare awaiting_step_id")
        assertTrue("awaiting_step_kind" in workflowInspectOp.outputFields, "workflow.inspect must declare awaiting_step_kind")

        val devicesGrantOp = requireNotNull(manifest.operations["devices.grant"]) { "devices.grant missing from manifest" }
        assertTrue(devicesGrantOp.preview, "devices.grant must expose preview=true for Mobile openOperationConfirm")
        assertTrue(devicesGrantOp.freshApproval, "devices.grant must expose fresh_approval=true")
        assertEquals("preview_until_apply", devicesGrantOp.confirmation)

        val profileReviewOp = requireNotNull(manifest.operations["profile.review"]) { "profile.review missing from manifest" }
        assertTrue("conflicts_with" in profileReviewOp.outputFields, "profile.review must declare conflicts_with")
        val parsedFacts = OperationDataParser.parseProfileFacts(
            Json.parseToJsonElement("""{"rows":[{"id":"f1","key":"city","value":"Berlin","status":"candidate","conflicts_with":"f0"}]}"""),
        )
        assertEquals(1, parsedFacts.size)
        assertTrue(parsedFacts[0].conflict, "parseProfileFacts must flag conflict=true when conflicts_with is non-blank")
    }

    @Test
    fun pairingAndRelayContractsMatchGoldenManifestAndDecodeRealServerFixtures() {
        val repoRoot = locateRepoRoot()
        val manifest = loadManifest(repoRoot)

        val requiredErrorCodes = setOf(
            "pairing_code_used",
            "pairing_code_invalid",
            "pairing_code_expired",
            "device_limit",
            "phone_unreachable",
            "origin_unknown",
            "relay_unreachable",
            "client_upgrade_required",
        )
        for (code in requiredErrorCodes) {
            assertTrue(code in manifest.errorCodes, "Expected error code '$code' in app-contracts.json")
        }

        val rawRoot = Json.parseToJsonElement(File(repoRoot, "testdata/golden/app-contracts.json").readText()).jsonObject
        val endpoints = (rawRoot["rest_endpoints"] as JsonArray).map { it.jsonObject }
        fun responseFieldsFor(method: String, path: String): Set<String> {
            val ep = endpoints.firstOrNull {
                it["method"]?.jsonPrimitive?.content == method && it["path"]?.jsonPrimitive?.content == path
            } ?: error("Missing endpoint $method $path in app-contracts.json")
            return (ep["response_fields"] as? JsonArray)?.map { it.jsonPrimitive.content }?.toSet() ?: emptySet()
        }

        val identityFields = responseFieldsFor("GET", "/v1/app/identity")
        assertTrue("api_level" in identityFields)
        assertTrue("min_client_version" in identityFields)
        val identityJson = """
            {
              "protocol_version": 1,
              "fingerprint": "sha256:${"a".repeat(64)}",
              "public_key_ed25519": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
              "public_base_url": "https://aura.example.com",
              "nonce": "0123456789abcdef0123456789abcdef",
              "signature": "sig==",
              "relay_route_id": "${"a".repeat(32)}",
              "relay_static_x25519_b64": "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB=",
              "relay_binding_signature_b64": "bindsig==",
              "server_version": "0.1.0",
              "api_level": 2,
              "min_client_version": {"android": "0.1.0"},
              "boot_id": "boot-1"
            }
        """.trimIndent()
        val decodedIdentity = AuraWireJson.decodeFromString(IdentityProof.serializer(), identityJson)
        assertEquals(2, decodedIdentity.apiLevel)
        assertEquals("boot-1", decodedIdentity.bootId)

        val pairCodeFields = responseFieldsFor("POST", "/v1/app/pair/code")
        assertTrue(setOf("code_id", "code", "link", "uri", "phone_ready", "transport_mode").all { it in pairCodeFields })
        val pairCodeJson = """
            {
              "code_id": "code_1",
              "code": "abcd2345-efgh6723ijkl4567",
              "link": "https://aura-relay.kirana.dev/p#v=1",
              "uri": "aura://pair?v=1",
              "phone_ready": true,
              "relay_url": "wss://aura-relay.kirana.dev",
              "relay_route_id": "${"a".repeat(32)}",
              "transport_mode": "relay",
              "cli_command": "aura devices pair",
              "requested_role": "companion",
              "include_mesh": false,
              "fingerprint": "sha256:${"a".repeat(64)}",
              "expires_at": "2026-12-26T12:10:00Z"
            }
        """.trimIndent()
        val decodedCode = AuraWireJson.decodeFromString(IssuePairCodeResponse.serializer(), pairCodeJson)
        assertEquals("code_1", decodedCode.codeId)
        assertTrue(decodedCode.phoneReady)
        assertEquals("relay", decodedCode.transportMode)

        val redeemFields = responseFieldsFor("POST", "/v1/app/pair/redeem")
        assertTrue(setOf("request_id", "poll_token", "expires_at").all { it in redeemFields })
        val redeemReqJson = AuraWireJson.encodeToString(
            PairRedeemRequest.serializer(),
            PairRedeemRequest(
                setupCode = "abcd2345-efgh6723ijkl4567",
                deviceName = "Pixel 9",
                platform = "android",
                publicKeyAlg = "ecdsa_p256",
                publicKeyB64 = "BPub==",
                requestedCapabilities = listOf("chat"),
                match = 1,
            ),
        )
        assertTrue(redeemReqJson.contains("\"match\":1"))
        val decodedRedeem = AuraWireJson.decodeFromString(
            PairRedeemResponse.serializer(),
            """{"request_id":"req_1","poll_token":"poll_1","expires_at":"2026-12-26T12:10:00Z"}""",
        )
        assertEquals("req_1", decodedRedeem.requestId)

        val statusFields = responseFieldsFor("GET", "/v1/app/pair/status/:request_id")
        assertTrue(setOf("request_id", "state", "device_id", "credential").all { it in statusFields })
        val decodedPairStatus = AuraWireJson.decodeFromString(
            PairStatusResponse.serializer(),
            """{"request_id":"req_1","state":"approved","device_id":"dev_1","credential":"aura_dev_1"}""",
        )
        assertEquals("approved", decodedPairStatus.state)

        val relayStatusFields = responseFieldsFor("GET", "/v1/app/relay/status")
        assertTrue(setOf("enabled", "state", "mode", "relay_url", "official_url", "route_id").all { it in relayStatusFields })
        val decodedRelayStatus = AuraWireJson.decodeFromString(
            RelayStatusResponse.serializer(),
            """{"enabled":true,"state":"connected","mode":"official","relay_url":"wss://aura-relay.kirana.dev","official_url":"wss://aura-relay.kirana.dev","route_id":"${"a".repeat(32)}","last_connected_at":"2026-12-26T12:00:00Z","last_error":"","active_clients":1}""",
        )
        assertTrue(decodedRelayStatus.enabled)
        assertEquals("official", decodedRelayStatus.mode)

        val devicesListOp = requireNotNull(manifest.operations["devices.list"])
        assertTrue("via" in devicesListOp.outputFields, "devices.list must declare via in app-contracts.json")
        val decodedDevice = AuraWireJson.decodeFromString(
            PairedDeviceItem.serializer(),
            """{"id":"dev_1","name":"Pixel 9","platform":"android","via":"relay","capabilities":["chat"],"paired_at":"2026-12-26T12:00:00Z","last_seen_at":"2026-12-26T12:01:00Z","status":"active"}""",
        )
        assertEquals("relay", decodedDevice.via)

        val decodedApproval = AuraWireJson.decodeFromString(
            ApprovalCardView.serializer(),
            """{"token_id":"tok_1","kind":"device_pairing","pairing":{"code_id":"code_1","device_name":"Pixel 9","platform":"android","role":"companion","role_label":"Phone or tablet","match_number":"47","via":"relay","abilities":["Chat and see your history"]}}""",
        )
        assertEquals("47", decodedApproval.pairing?.matchNumber)
        assertEquals("relay", decodedApproval.pairing?.via)
    }

    @Test
    fun webQrLoginV2ContractsMatchGoldenManifestAndDecodeRealServerFixtures() {
        val repoRoot = locateRepoRoot()
        val manifest = loadManifest(repoRoot)

        val requiredErrorCodes = setOf(
            "wrong_choice",
            "qr_login_not_pending",
            "qr_login_locked",
            "unlock_proof_required",
            "unlock_proof_invalid",
        )
        for (code in requiredErrorCodes) {
            assertTrue(code in manifest.errorCodes, "Expected error code '$code' in app-contracts.json")
        }

        val rawRoot = Json.parseToJsonElement(File(repoRoot, "testdata/golden/app-contracts.json").readText()).jsonObject
        val endpoints = (rawRoot["rest_endpoints"] as JsonArray).map { it.jsonObject }
        fun endpointObj(method: String, path: String): JsonObject =
            endpoints.firstOrNull {
                it["method"]?.jsonPrimitive?.content == method && it["path"]?.jsonPrimitive?.content == path
            } ?: error("Missing endpoint $method $path in app-contracts.json")

        val inspectEp = endpointObj("GET", "/v1/app/web/qr-login/:login_id/inspect")
        val inspectFields = (inspectEp["response_fields"] as JsonArray).map { it.jsonPrimitive.content }.toSet()
        assertTrue(
            setOf("login_id", "state", "browser_label", "where_kind", "client_ip_prefix", "stay", "choices", "created_at", "expires_at", "expires_in_seconds", "server_time")
                .all { it in inspectFields },
        )
        val inspectJson = """
            {
              "login_id": "wqr_12345678",
              "state": "pending",
              "browser_label": "Chrome on Linux",
              "where_kind": "home",
              "client_ip_prefix": "192.168.1.0/24",
              "stay": true,
              "choices": ["19", "47", "83"],
              "created_at": "2026-12-26T10:00:00Z",
              "expires_at": "2026-12-26T10:03:00Z",
              "expires_in_seconds": 175,
              "server_time": "2026-12-26T10:00:05Z"
            }
        """.trimIndent()
        val decodedInspect = AuraWireJson.decodeFromString(WebQrLoginInspectResponse.serializer(), inspectJson)
        assertEquals("home", decodedInspect.whereKind)
        assertTrue(decodedInspect.stay)
        assertEquals(listOf("19", "47", "83"), decodedInspect.choices)
        assertEquals(175L, decodedInspect.expiresInSeconds)

        val approveEp = endpointObj("POST", "/v1/app/web/qr-login/:login_id/approve")
        val approveReqFields = (approveEp["request_fields"] as JsonArray).map { it.jsonPrimitive.content }.toSet()
        assertEquals(setOf("choice", "unlock_proof"), approveReqFields)
        val encodedApprove = AuraWireJson.encodeToString(
            WebQrLoginApproveRequest.serializer(),
            WebQrLoginApproveRequest(
                choice = "47",
                unlockProof = UnlockProof(
                    nonce = "wqr_12345678",
                    sigFormat = "asn1_der",
                    signatureB64 = "c2ln==",
                ),
            ),
        )
        val approveReqObj = Json.parseToJsonElement(encodedApprove).jsonObject
        assertEquals(approveReqFields, approveReqObj.keys)

        val rejectEp = endpointObj("POST", "/v1/app/web/qr-login/:login_id/reject")
        val rejectFields = (rejectEp["response_fields"] as JsonArray).map { it.jsonPrimitive.content }.toSet()
        assertEquals(setOf("login_id", "state"), rejectFields)
        val decodedReject = AuraWireJson.decodeFromString(
            WebQrLoginStateResponse.serializer(),
            """{"login_id":"wqr_12345678","state":"rejected"}""",
        )
        assertTrue(decodedReject.isRejected)
    }

    @Test
    fun phoneNotificationContractsMatchGoldenManifestAndDecodeRealServerFixtures() {
        val repoRoot = locateRepoRoot()
        val manifest = loadManifest(repoRoot)
        assertTrue("push_not_available" in manifest.errorCodes)

        val rawRoot = Json.parseToJsonElement(File(repoRoot, "testdata/golden/app-contracts.json").readText()).jsonObject
        val endpoints = (rawRoot["rest_endpoints"] as JsonArray).map { it.jsonObject }
        fun endpointObj(method: String, path: String): JsonObject =
            endpoints.firstOrNull {
                it["method"]?.jsonPrimitive?.content == method && it["path"]?.jsonPrimitive?.content == path
            } ?: error("Missing endpoint $method $path in app-contracts.json")

        val optionsEp = endpointObj("GET", "/v1/app/device/push/options")
        val optionsFields = (optionsEp["response_fields"] as JsonArray).map { it.jsonPrimitive.content }.toSet()
        assertEquals(setOf("providers", "gateway_url", "fcm_project_id", "vapid_public_key"), optionsFields)
        val decodedOptions = AuraWireJson.decodeFromString(
            PushOptionsResponse.serializer(),
            """{"providers":["gateway","unifiedpush"],"gateway_url":"https://aura-relay.kirana.dev","fcm_project_id":"","vapid_public_key":"BPubVapidKey"}""",
        )
        assertEquals(listOf("gateway", "unifiedpush"), decodedOptions.providers)
        assertEquals("https://aura-relay.kirana.dev", decodedOptions.gatewayUrl)
        assertEquals("BPubVapidKey", decodedOptions.vapidPublicKey)

        val putEp = endpointObj("PUT", "/v1/app/device/push")
        val putReqFields = (putEp["request_fields"] as JsonArray).map { it.jsonPrimitive.content }.toSet()
        assertTrue(setOf("push_provider", "push_target", "p256dh", "auth", "project_id").all { it in putReqFields })
        val putRespFields = (putEp["response_fields"] as JsonArray).map { it.jsonPrimitive.content }.toSet()
        assertTrue(setOf("device_id", "push_provider", "registered").all { it in putRespFields })
        val decodedPutResp = AuraWireJson.decodeFromString(
            PushRegistrationResponse.serializer(),
            """{"device_id":"dev123456789","push_provider":"gateway","registered":true}""",
        )
        assertEquals("gateway", decodedPutResp.pushProvider)
        assertTrue(decodedPutResp.registered)

        val ackEp = endpointObj("POST", "/v1/app/device/push/ack")
        val ackReqFields = (ackEp["request_fields"] as JsonArray).map { it.jsonPrimitive.content }.toSet()
        assertEquals(setOf("delivery_id", "shown"), ackReqFields)
        val encodedAck = AuraWireJson.encodeToString(
            PushAckRequest.serializer(),
            PushAckRequest(deliveryId = "push_01", shown = true),
        )
        assertEquals(ackReqFields, Json.parseToJsonElement(encodedAck).jsonObject.keys)

        val testEp = endpointObj("POST", "/v1/app/devices/:id/push/test")
        val testRespFields = (testEp["response_fields"] as JsonArray).map { it.jsonPrimitive.content }.toSet()
        assertEquals(setOf("delivery_id"), testRespFields)
        val decodedTest = AuraWireJson.decodeFromString(
            PushTestResponse.serializer(),
            """{"delivery_id":"push_test_1"}""",
        )
        assertEquals("push_test_1", decodedTest.deliveryId)

        endpointObj("DELETE", "/v1/app/devices/:id/push")

        val wsObj = rawRoot["ws_frames"]?.jsonObject ?: error("ws_frames missing")
        val serverTypes = (wsObj["server_types"] as JsonArray).map { it.jsonPrimitive.content }.toSet()
        assertTrue("device.push.changed" in serverTypes)
        assertTrue("push.result" in serverTypes)

        val devicesListOp = requireNotNull(manifest.operations["devices.list"])
        assertTrue("push" in devicesListOp.outputFields)
        val parsedDevices = GovernanceParsers.parsePairedDevices(
            Json.parseToJsonElement(
                """{"rows":[{"id":"dev_1","name":"Pixel 9","platform":"android","via":"relay","push":{"state":"on","provider":"gateway","checked_at":"2026-12-26T12:00:00Z","check_result":"arrived"},"capabilities":"chat,notifications","paired_at":"2026-12-26T10:00:00Z","last_seen_at":"2026-12-26T12:01:00Z","status":"active"}]}""",
            ),
        )
        assertEquals(1, parsedDevices.size)
        assertEquals("on", parsedDevices[0].push?.state)
        assertEquals("gateway", parsedDevices[0].push?.provider)
        assertEquals("arrived", parsedDevices[0].push?.checkResult)
    }

    @Test
    fun inboxContractsMatchGoldenManifestAndDecodeRealServerFixtures() {
        val repoRoot = locateRepoRoot()
        val manifest = loadManifest(repoRoot)

        assertTrue("rewind_conflict" in manifest.errorCodes)
        assertTrue("preview_stale" in manifest.errorCodes)
        assertTrue("capability_denied" in manifest.errorCodes)

        val rawRoot = Json.parseToJsonElement(File(repoRoot, "testdata/golden/app-contracts.json").readText()).jsonObject
        val endpoints = (rawRoot["rest_endpoints"] as JsonArray).map { it.jsonObject }
        fun endpointObj(method: String, path: String): JsonObject =
            endpoints.firstOrNull {
                it["method"]?.jsonPrimitive?.content == method && it["path"]?.jsonPrimitive?.content == path
            } ?: error("Missing endpoint $method $path in app-contracts.json")

        val listEp = endpointObj("GET", "/v1/app/inbox")
        val listRespFields = (listEp["response_fields"] as JsonArray).map { it.jsonPrimitive.content }.toSet()
        assertTrue(setOf("view", "needs", "updates_unseen", "items", "next_cursor", "unavailable", "done_summary").all { it in listRespFields })

        val getEp = endpointObj("GET", "/v1/app/inbox/:kind/:id")
        val getRespFields = (getEp["response_fields"] as JsonArray).map { it.jsonPrimitive.content }.toSet()
        assertEquals(setOf("item", "settled"), getRespFields)

        val seenEp = endpointObj("POST", "/v1/app/inbox/seen")
        val seenReqFields = (seenEp["request_fields"] as JsonArray).map { it.jsonPrimitive.content }.toSet()
        assertEquals(setOf("ids", "all_before"), seenReqFields)

        val effectChalEp = endpointObj("POST", "/v1/app/inbox/effects/:id/challenge")
        val effectChalRespFields = (effectChalEp["response_fields"] as JsonArray).map { it.jsonPrimitive.content }.toSet()
        assertTrue(setOf("nonce", "operation_id", "device_id", "request_digest", "preview_digest", "expires_at").all { it in effectChalRespFields })

        val effectMarkEp = endpointObj("POST", "/v1/app/inbox/effects/:id/mark")
        val effectMarkReqFields = (effectMarkEp["request_fields"] as JsonArray).map { it.jsonPrimitive.content }.toSet()
        assertTrue(setOf("outcome", "succeeded", "request_digest", "preview_digest", "unlock_proof").all { it in effectMarkReqFields })
        val effectMarkRespFields = (effectMarkEp["response_fields"] as JsonArray).map { it.jsonPrimitive.content }.toSet()
        assertEquals(setOf("resolved", "intent_id", "state", "succeeded", "reason"), effectMarkRespFields)

        val msgEp = endpointObj("POST", "/v1/app/sessions/:session_id/messages")
        val msgReqFields = (msgEp["request_fields"] as JsonArray).map { it.jsonPrimitive.content }.toSet()
        assertTrue("about" in msgReqFields)

        val wsObj = rawRoot["ws_frames"]?.jsonObject ?: error("ws_frames missing")
        val serverTypes = (wsObj["server_types"] as JsonArray).map { it.jsonPrimitive.content }.toSet()
        assertTrue("inbox.changed" in serverTypes)

        val needsJson = """
            {
              "view": "needs",
              "needs": 3,
              "updates_unseen": 2,
              "next_cursor": "eyJ2IjoxfQ",
              "unavailable": ["handoff"],
              "items": [
                {
                  "id": "tok_perm_1",
                  "kind": "permission",
                  "group": "waits",
                  "status": "open",
                  "title": "Run a command on home-server?",
                  "subtitle": "From Move nightly backups",
                  "summary": "systemctl --user restart backup.timer",
                  "why": "This starts using the new disk tonight.",
                  "preview_lines": ["and 2 more settings"],
                  "outside_content": false,
                  "full_view_required": true,
                  "unlock_required": true,
                  "can_allow_standing": true,
                  "rule_label": "Always allow this exact command",
                  "standing_rule_kind": "exec_allow_rule",
                  "session_id": "main/app/sess1",
                  "session_title": "Move nightly backups",
                  "created_at": "2026-12-26T09:14:00Z",
                  "token_id": "tok_perm_1",
                  "request_digest": "${"a".repeat(64)}",
                  "preview_digest": "${"b".repeat(64)}",
                  "reviewer": {"signal": "caution", "summary": "restarts a system timer", "matched_rule_ids": ["r_exec_1"], "flagged": true},
                  "technical": {"token_id": "tok_perm_1", "tool_name": "shell_exec", "digest": "${"a".repeat(64)}", "session_id": "main/app/sess1"}
                },
                {
                  "id": "eff_1",
                  "kind": "unsure",
                  "group": "decide",
                  "status": "open",
                  "title": "Could not tell if sending an email finished",
                  "summary": "Aura lost touch before confirming whether it went through.",
                  "session_id": "main/app/sess1",
                  "created_at": "2026-12-26T09:00:00Z",
                  "unsure": {"intent_id": "eff_1", "tool_name": "email.send", "target": "sending an email", "state": "unknown", "stuck_since": "2026-12-26T09:02:00Z"},
                  "technical": {"effect_id": "eff_1", "tool_name": "email.send"}
                },
                {
                  "id": "tok_legacy_fallback",
                  "kind": "permission",
                  "group": "waits",
                  "status": "open",
                  "title": "Allow running commands?",
                  "summary": "ls -la",
                  "created_at": "2026-12-20T09:00:00Z",
                  "token_id": "tok_legacy_fallback"
                }
              ]
            }
        """.trimIndent()
        val decodedNeeds = AuraWireJson.decodeFromString(InboxListResponse.serializer(), needsJson)
        assertEquals("needs", decodedNeeds.view)
        assertEquals(3, decodedNeeds.needs)
        assertEquals(2, decodedNeeds.updatesUnseen)
        assertEquals("eyJ2IjoxfQ", decodedNeeds.nextCursor)
        assertEquals(listOf("handoff"), decodedNeeds.unavailable)
        assertEquals(3, decodedNeeds.items.size)
        assertTrue(decodedNeeds.items[0].fullViewRequired)
        assertEquals("exec_allow_rule", decodedNeeds.items[0].standingRuleKind)
        assertEquals("eff_1", decodedNeeds.items[1].unsure?.intentId)
        assertEquals("Allow running commands?", decodedNeeds.items[2].title)

        val doneJson = """
            {
              "view": "done",
              "needs": 0,
              "updates_unseen": 0,
              "items": [
                {
                  "id": "tok_done_1",
                  "kind": "permission",
                  "group": "waits",
                  "status": "approved",
                  "title": "Change weekend-plan.md?",
                  "session_id": "main/app/sess1",
                  "created_at": "2026-12-26T09:10:00Z",
                  "decided_at": "2026-12-26T09:14:00Z",
                  "decided_by_device": "Pixel 9",
                  "rewind": {"session_id": "main/app/sess1", "turn_id": "turn_1", "checkpoint_id": "cp_1", "event_sequence": 12, "workspace_root": "/home/owner/notes", "created_at": "2026-12-26T09:10:00Z"}
                }
              ],
              "done_summary": {
                "standing_rules": [
                  {"id": "rule_1", "kind": "exec_allow_rule", "rule": "restic snapshots", "label": "restic snapshots on home-server", "created_at": "2026-12-18T10:00:00Z", "revocable": true, "pattern": "restic snapshots"}
                ],
                "reviewer_decisions_30d": 12
              }
            }
        """.trimIndent()
        val decodedDone = AuraWireJson.decodeFromString(InboxListResponse.serializer(), doneJson)
        assertEquals("cp_1", decodedDone.items.first().rewind?.checkpointId)
        assertEquals(12, decodedDone.doneSummary?.reviewerDecisions30d)
        assertEquals(1, decodedDone.doneSummary?.standingRules?.size)

        val singleJson = """{"item":{"id":"tok_perm_1","kind":"permission","group":"waits","status":"approved","title":"Run a command?","created_at":"2026-12-26T09:00:00Z"},"settled":true}"""
        val decodedSingle = AuraWireJson.decodeFromString(InboxItemResponse.serializer(), singleJson)
        assertTrue(decodedSingle.settled)
        assertEquals("tok_perm_1", decodedSingle.item?.id)

        val decodedChanged = AuraWireJson.decodeFromString(InboxChangedPayload.serializer(), """{"needs":4,"updates_unseen":1}""")
        assertEquals(4, decodedChanged.needs)
        assertEquals(1, decodedChanged.updatesUnseen)

        val decodedSession = AuraWireJson.decodeFromString(
            SessionSummary.serializer(),
            """{"id":"main/app/s1","title":"Email","team":{"working":1,"needs_you":2},"needs_you":2}""",
        )
        assertEquals(2, decodedSession.needsYou)
        assertEquals(1, decodedSession.team?.working)

        val encodedSeen = AuraWireJson.encodeToString(InboxSeenRequest.serializer(), InboxSeenRequest(ids = listOf("upd_1")))
        assertTrue(encodedSeen.contains("\"ids\":[\"upd_1\"]"))

        val encodedAbout = AuraWireJson.encodeToString(
            SendMessageRequest.serializer(),
            SendMessageRequest(text = "What changed?", about = SendMessageAboutPayload(inboxUpdate = "upd_1")),
        )
        assertTrue(encodedAbout.contains("\"inbox_update\":\"upd_1\""))

        val encodedEffectChal = AuraWireJson.encodeToString(
            InboxEffectChallengeRequest.serializer(),
            InboxEffectChallengeRequest(outcome = "failed"),
        )
        assertTrue(encodedEffectChal.contains("\"outcome\":\"failed\""))
        val decodedEffectChal = AuraWireJson.decodeFromString(
            InboxEffectChallengeResponse.serializer(),
            """{"nonce":"0123456789abcdef0123456789abcdef","operation_id":"inbox.effect.mark","device_id":"dev1","request_digest":"${"a".repeat(64)}","preview_digest":"${"b".repeat(64)}","expires_at":"2026-12-26T10:00:00Z"}""",
        )
        assertEquals("inbox.effect.mark", decodedEffectChal.operationId)

        val encodedEffectMark = AuraWireJson.encodeToString(
            InboxEffectMarkRequest.serializer(),
            InboxEffectMarkRequest(
                outcome = "failed",
                succeeded = false,
                requestDigest = "a".repeat(64),
                previewDigest = "b".repeat(64),
                unlockProof = UnlockProof(nonce = "n", sigFormat = "asn1_der", signatureB64 = "c2ln=="),
            ),
        )
        assertTrue(encodedEffectMark.contains("\"unlock_proof\""))
        val decodedEffectMark = AuraWireJson.decodeFromString(
            InboxEffectMarkResponse.serializer(),
            """{"resolved":true,"intent_id":"eff_1","state":"failed","succeeded":false,"reason":"owner checked"}""",
        )
        assertTrue(decodedEffectMark.resolved)
        assertEquals("owner checked", decodedEffectMark.reason)
    }

    @Test
    fun teamWorkContractsMatchGoldenManifestAndDecodeRealServerFixtures() {
        val repoRoot = locateRepoRoot()
        val manifest = loadManifest(repoRoot)

        val requiredOps = setOf(
            "staff.cancel",
            "staff.finish",
            "staff.extend",
            "staff.retry",
            "staff.message",
            "staff.show",
            "children.cancel",
            "children.diff",
            "children.merge",
            "children.discard",
        )
        for (opId in requiredOps) {
            assertTrue(opId in manifest.operations, "Expected operation '$opId' in app-contracts.json")
        }

        val rawRoot = Json.parseToJsonElement(File(repoRoot, "testdata/golden/app-contracts.json").readText()).jsonObject
        val endpoints = (rawRoot["rest_endpoints"] as JsonArray).map { it.jsonObject }
        fun endpointFields(method: String, path: String): Set<String> {
            val ep = endpoints.firstOrNull {
                it["method"]?.jsonPrimitive?.content == method && it["path"]?.jsonPrimitive?.content == path
            } ?: error("Missing endpoint $method $path in app-contracts.json")
            return (ep["response_fields"] as? JsonArray)?.map { it.jsonPrimitive.content }?.toSet() ?: emptySet()
        }

        assertTrue(setOf("generated_at", "groups").all { it in endpointFields("GET", "/v1/app/team/groups") })
        assertTrue(
            setOf("id", "session_id", "title", "state", "round", "queued", "needs_you", "tasks", "check", "updated_at")
                .all { it in endpointFields("GET", "/v1/app/team/groups/:group_id") },
        )
        assertTrue(
            setOf("group_id", "task", "asked", "output", "events")
                .all { it in endpointFields("GET", "/v1/app/team/tasks/:child_id") },
        )
        assertTrue("about" in endpointFields("GET", "/v1/app/memory"))

        val wsObj = rawRoot["ws_frames"]?.jsonObject ?: error("ws_frames missing")
        val serverTypes = (wsObj["server_types"] as JsonArray).map { it.jsonPrimitive.content }.toSet()
        assertTrue("team.group.updated" in serverTypes)
        assertTrue("activity" in manifest.wsStreams)

        val groupsJson = """
            {
              "generated_at": "2026-12-27T10:00:00Z",
              "groups": [
                {
                  "id": "sg_1",
                  "session_id": "main/app/sess1",
                  "session_title": "Contract review",
                  "title": "Review vendor contract",
                  "state": "working",
                  "round": 1,
                  "queued": false,
                  "needs_you": true,
                  "tainted": false,
                  "counts": {"total": 2, "done": 1, "failed": 0},
                  "spent_micros": 120000,
                  "max_cost_micros": 2000000,
                  "cost_known": true,
                  "tasks": [
                    {
                      "position": 1,
                      "title": "Draft email",
                      "state": "running",
                      "attempt": 1,
                      "after": [],
                      "persona": {"id": "writer", "name": "Writer", "is_builtin": false},
                      "child_id": "ch_1",
                      "focus_tool": "web_search",
                      "started_at": "2026-12-27T09:58:00Z",
                      "completed_at": null,
                      "cost_micros": 60000,
                      "private": false,
                      "stale_input": false,
                      "preview": "",
                      "error": null,
                      "changes": {"state": "none", "branch": "", "files": 0},
                      "question": {"token_id": "q_1", "text": "Formal or casual?", "expires_at": "2026-12-27T10:30:00Z"},
                      "approval": null
                    },
                    {
                      "position": 2,
                      "title": "Check clauses",
                      "state": "done",
                      "attempt": 1,
                      "after": [],
                      "persona": {"id": "main", "name": "Aura", "is_builtin": true},
                      "child_id": "ch_2",
                      "focus_tool": "",
                      "started_at": "2026-12-27T09:58:00Z",
                      "completed_at": "2026-12-27T09:59:30Z",
                      "cost_micros": 60000,
                      "private": true,
                      "stale_input": false,
                      "preview": "All clauses verified",
                      "error": null,
                      "changes": {"state": "ready", "branch": "aura/wt/ch_2", "files": 3},
                      "question": null,
                      "approval": null
                    }
                  ],
                  "check": {"state": "approved", "summary": "Looks solid", "findings": []},
                  "created_at": "2026-12-27T09:58:00Z",
                  "updated_at": "2026-12-27T10:00:00Z",
                  "completed_at": null
                }
              ]
            }
        """.trimIndent()
        val decodedGroups = AuraWireJson.decodeFromString(TeamGroupsResponse.serializer(), groupsJson)
        assertEquals(1, decodedGroups.groups.size)
        val g = decodedGroups.groups[0]
        assertEquals("sg_1", g.id)
        assertTrue(g.needsYou)
        assertEquals("q_1", g.tasks[0].question?.tokenId)
        assertTrue(g.tasks[1].isPrivate)
        assertEquals("ready", g.tasks[1].changes.state)
        assertEquals(3, g.tasks[1].changes.files)

        val singleGroup = AuraWireJson.decodeFromString(
            TeamGroup.serializer(),
            AuraWireJson.encodeToString(TeamGroup.serializer(), g),
        )
        assertEquals(g.id, singleGroup.id)

        val detailJson = """
            {
              "group_id": "sg_1",
              "task": ${AuraWireJson.encodeToString(dev.aura.mobile.protocol.TeamTask.serializer(), g.tasks[1])},
              "asked": "Verify the liability cap",
              "output": "Cap is 12 months fees.",
              "events": [{"sequence": 1, "kind": "tool.completed", "tool_name": "read_file", "summary": "Read contract.pdf"}]
            }
        """.trimIndent()
        val decodedDetail = AuraWireJson.decodeFromString(TeamTaskDetailResponse.serializer(), detailJson)
        assertEquals("sg_1", decodedDetail.groupId)
        assertEquals("Verify the liability cap", decodedDetail.asked)
        assertEquals(1, decodedDetail.events.size)

        val tzResp = AuraWireJson.decodeFromString(
            MemoryAboutTimezoneResponse.serializer(),
            """{"about":{"timezone":"Asia/Jakarta"}}""",
        )
        assertEquals("Asia/Jakarta", tzResp.about?.timezone)
    }
}
