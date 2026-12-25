package dev.aura.mobile

import dev.aura.mobile.domain.ApprovalCoordinator
import dev.aura.mobile.domain.ConfigControlCoordinator
import dev.aura.mobile.domain.OWNER_PAIRING_CAPABILITIES
import dev.aura.mobile.domain.OutboxCoordinator
import dev.aura.mobile.domain.PairPollOutcome
import dev.aura.mobile.domain.PairingCoordinator
import dev.aura.mobile.domain.RevocationCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.protocol.SetupClaimRequest
import dev.aura.mobile.protocol.TurnEvent
import dev.aura.mobile.security.AuraPalette
import dev.aura.mobile.security.AuraThemeMode
import dev.aura.mobile.security.DevicePublicKey
import dev.aura.mobile.security.HardwareKeyStore
import dev.aura.mobile.security.PairedDeviceState
import dev.aura.mobile.security.SecureCredentialStore
import dev.aura.mobile.security.UnlockSignature
import dev.aura.mobile.storage.AuraLocalStore
import dev.aura.mobile.storage.OutboxMessage
import dev.aura.mobile.storage.OutboxState
import dev.aura.mobile.ui.state.AppRoute
import dev.aura.mobile.ui.state.AuraAppController
import dev.aura.mobile.ui.state.ConfigDocumentParsers
import dev.aura.mobile.ui.state.ConfigPatchBuilders
import dev.aura.mobile.ui.state.ConfigSectionTab
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.MockEngineConfig
import io.ktor.client.engine.mock.respond
import io.ktor.http.ContentType
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpStatusCode
import io.ktor.http.content.TextContent
import io.ktor.http.headersOf
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.advanceUntilIdle
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.boolean
import kotlinx.serialization.json.int
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.long
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class ConfigModelsCrudAndSettingsAuditTest {

    private class FakeCredStore(var state: PairedDeviceState?) : SecureCredentialStore {
        override suspend fun load(): PairedDeviceState? = state
        override suspend fun save(state: PairedDeviceState) { this.state = state }
        override suspend fun updateCursor(hubEpoch: String, lastWsSeq: Long) {}
        override suspend fun updatePreferences(
            appLockEnabled: Boolean?,
            palette: AuraPalette?,
            themeMode: AuraThemeMode?,
            quietHoursEnabled: Boolean?,
        ) {}
        override suspend fun wipeAll() { state = null }
    }

    private class FakeKeyStore : HardwareKeyStore {
        override suspend fun ensureUnlockKeyPair(): DevicePublicKey = DevicePublicKey(
            "ed25519",
            "k1qQDnODEGQvC1OCgufDaRn+vNcxmfs8zasah+gs65M=",
        )
        override suspend fun signApprovalUnlock(
            canonicalMessage: ByteArray,
            promptTitle: String,
            promptSubtitle: String,
        ): UnlockSignature = UnlockSignature("ed25519", "c2lnX29r")
        override suspend fun deleteUnlockKey() {}
    }

    private class FakeLocalStore : AuraLocalStore {
        private val sessions = linkedMapOf<String, SessionSummary>()
        private val events = linkedMapOf<String, List<TurnEvent>>()
        private val approvals = linkedMapOf<String, ApprovalCardView>()
        private val clarifications = linkedMapOf<String, ClarificationView>()
        private val outbox = linkedMapOf<String, OutboxMessage>()

        override suspend fun upsertSessions(sessions: List<SessionSummary>) {
            sessions.forEach { this.sessions[it.id] = it }
        }
        override suspend fun listSessions(): List<SessionSummary> = sessions.values.toList()
        override suspend fun upsertEvents(sessionId: String, events: List<TurnEvent>) { this.events[sessionId] = events }
        override suspend fun listEvents(sessionId: String): List<TurnEvent> = events[sessionId].orEmpty()
        override suspend fun latestEventSequence(sessionId: String): Long = events[sessionId]?.maxOfOrNull { it.sequence } ?: 0L
        override suspend fun replaceOpenApprovals(approvals: List<ApprovalCardView>) {
            this.approvals.clear()
            approvals.forEach { this.approvals[it.tokenId] = it }
        }
        override suspend fun upsertApproval(approval: ApprovalCardView) { approvals[approval.tokenId] = approval }
        override suspend fun listApprovals(): List<ApprovalCardView> = approvals.values.toList()
        override suspend fun replaceOpenClarifications(clarifications: List<ClarificationView>) {
            this.clarifications.clear()
            clarifications.forEach { this.clarifications[it.tokenId] = it }
        }
        override suspend fun upsertClarification(clarification: ClarificationView) { clarifications[clarification.tokenId] = clarification }
        override suspend fun listClarifications(): List<ClarificationView> = clarifications.values.toList()
        override suspend fun enqueueOutbox(message: OutboxMessage) { outbox[message.idempotencyKey] = message }
        override suspend fun listPendingOutbox(): List<OutboxMessage> =
            outbox.values.filter { it.state == OutboxState.QUEUED || it.state == OutboxState.SENDING }
        override suspend fun listOutboxForSession(sessionId: String): List<OutboxMessage> =
            outbox.values.filter { it.sessionId == sessionId && it.state != OutboxState.SENT }
        override suspend fun markOutboxState(idempotencyKey: String, state: OutboxState, attempts: Int, lastError: String?) {
            outbox[idempotencyKey]?.let {
                outbox[idempotencyKey] = it.copy(state = state, attempts = attempts, lastError = lastError)
            }
        }
        override suspend fun deleteOutbox(idempotencyKey: String) { outbox.remove(idempotencyKey) }
        override suspend fun wipeAll() {
            sessions.clear()
            events.clear()
            approvals.clear()
            clarifications.clear()
            outbox.clear()
        }
    }

    private fun simulateGoLoadEffective(
        yamlMap: JsonObject,
        overlayMap: JsonObject,
        patch: JsonObject,
    ): Pair<JsonObject, JsonObject> {
        val nextOverlay = applyRfc7396MergePatch(overlayMap, patch)
        val effective = simulateGoMergeFile(yamlMap, nextOverlay, "")
        return nextOverlay to effective
    }

    private val goMapPaths = setOf(
        "models.providers",
        "models.definitions",
        "models.routing",
        "model_routes",
    )

    private fun simulateGoMergeFile(base: JsonObject, incoming: JsonObject, prefix: String): JsonObject {
        val out = LinkedHashMap<String, JsonElement>(base)
        for ((k, v) in incoming) {
            val path = if (prefix.isEmpty()) k else "$prefix.$k"
            val prev = out[k]
            if (path !in goMapPaths && prev is JsonObject && v is JsonObject) {
                out[k] = simulateGoMergeFile(prev, v, path)
            } else {
                out[k] = v
            }
        }
        return JsonObject(out)
    }

    private fun applyRfc7396MergePatch(target: JsonObject, patch: JsonObject): JsonObject {
        val out = LinkedHashMap<String, JsonElement>(target)
        for ((k, v) in patch) {
            if (v is JsonNull) {
                out.remove(k)
            } else if (v is JsonObject) {
                val prev = out[k] as? JsonObject ?: JsonObject(emptyMap())
                out[k] = applyRfc7396MergePatch(prev, v)
            } else {
                out[k] = v
            }
        }
        return JsonObject(out)
    }

    private fun sampleRouter9LiveConfig(): JsonObject = AuraWireJson.parseToJsonElement(
        """
        {
          "models": {
            "request_timeout": "120s",
            "streaming_idle_timeout": "60s",
            "adaptive": {
              "enabled": true,
              "fast_route": "fast"
            },
            "providers": {
              "router9": {
                "protocol": "openai_chat_compat",
                "base_url": "https://router9.example/v1",
                "auth_scheme": "bearer",
                "session_behavior": "none",
                "headers": {
                  "x-tenant": "acme"
                }
              }
            },
            "definitions": {
              "primary": {
                "provider": "router9",
                "model": "claude-sonnet-4-5",
                "api_key_ref": "env://ROUTER9_API_KEY",
                "capabilities": {
                  "streaming": true,
                  "tools": true,
                  "structured_output": true,
                  "vision": true,
                  "reasoning": true,
                  "context_tokens": 200000,
                  "tokenizer": "claude",
                  "usage_reporting": true,
                  "micros_per_million_input_tokens": 3000000
                }
              },
              "fast": {
                "provider": "router9",
                "model": "gpt-4o-mini",
                "api_key_ref": "env://ROUTER9_API_KEY",
                "capabilities": {
                  "streaming": true,
                  "tools": true,
                  "reasoning": false,
                  "context_tokens": 128000,
                  "tokenizer": "o200k_base",
                  "usage_reporting": true
                }
              }
            },
            "routing": {
              "agent": "primary",
              "compression": "auxiliary"
            }
          },
          "model_routes": {
            "default": {
              "candidates": ["primary", "fast"],
              "max_provider_attempts": 4
            },
            "research": {
              "candidates": ["primary"],
              "max_provider_attempts": 2
            }
          },
          "usage": {
            "currency": "USD",
            "daily_budget_micros": 0,
            "monthly_budget_micros": 75000000
          },
          "agents": {
            "definitions": [
              {
                "id": "main",
                "name": "Aura",
                "description": "Primary assistant",
                "soul": "Be concise and accurate.",
                "model_route": "default",
                "audience": "owner",
                "tools": ["web_search", "read_file"],
                "limits": {
                  "turn_timeout": "5m",
                  "budget_tokens": 48000
                }
              },
              {
                "id": "researcher",
                "name": "Scout",
                "soul_file": "/etc/aura/scout.md",
                "model_route": "default",
                "audience": "trusted",
                "limits": {
                  "budget_tokens": 64000
                }
              }
            ]
          },
          "channels": {
            "telegram": {
              "enabled": true,
              "accounts": [
                {
                  "name": "primary_bot",
                  "persona": "main",
                  "bot_token_ref": "vault://tg_main",
                  "mode": "polling",
                  "allowed_user_ids": ["111222333"],
                  "accept_private_chats": true
                },
                {
                  "name": "alerts_bot",
                  "persona": "researcher",
                  "bot_token_ref": "vault://tg_alerts",
                  "allowed_user_ids": ["444555666"]
                }
              ]
            },
            "discord": {
              "enabled": false,
              "accounts": []
            }
          },
          "security": {
            "approval_mode": "strict",
            "sandbox_mode": "enforce"
          },
          "reviewer": {
            "enabled": false
          },
          "access": {
            "standing_grant_ttl": "72h"
          },
          "broadcast": {
            "timezone": "Asia/Jakarta",
            "quiet_hours": {
              "enabled": true,
              "start": "22:30",
              "end": "06:30"
            },
            "max_digest_items": 15,
            "max_delivery_age": "12h",
            "min_dispatch_gap": "3m"
          }
        }
        """.trimIndent(),
    ).jsonObject

    @Test
    fun parsesRouter9ProviderAndMultiModelDefinitionsWithoutFakeDefaults() {
        val cfg = sampleRouter9LiveConfig()
        val snap = ConfigDocumentParsers.parseModelsBudget(cfg)

        assertEquals(1, snap.providers.size)
        val router9 = snap.providers.first()
        assertEquals("router9", router9.id)
        assertEquals("openai_chat_compat", router9.protocol)
        assertEquals("https://router9.example/v1", router9.baseUrl)
        assertEquals("bearer", router9.authScheme)
        assertEquals("none", router9.sessionBehavior)
        assertEquals("env://ROUTER9_API_KEY", router9.apiKeyRef)
        assertTrue(router9.hasCustomHeaders)

        assertEquals(2, snap.definitions.size)
        val primary = snap.definitions.first { it.key == "primary" }
        assertEquals("router9", primary.provider)
        assertEquals("openai_chat_compat", primary.protocol)
        assertEquals("claude-sonnet-4-5", primary.model)
        assertEquals("", primary.baseUrlOverride)
        assertEquals("https://router9.example/v1", primary.effectiveBaseUrl)
        assertEquals("env://ROUTER9_API_KEY", primary.apiKeyRef)
        assertEquals(200000, primary.contextTokens)
        assertEquals("claude", primary.tokenizer)

        val fast = snap.definitions.first { it.key == "fast" }
        assertEquals("router9", fast.provider)
        assertEquals("gpt-4o-mini", fast.model)
        assertEquals("https://router9.example/v1", fast.effectiveBaseUrl)
        assertEquals(128000, fast.contextTokens)
        assertEquals("o200k_base", fast.tokenizer)

        assertEquals(mapOf("agent" to "primary", "compression" to "auxiliary"), snap.routing)
        assertEquals("agent", snap.defaultRoutingKey)
        assertEquals("primary", snap.defaultRoutingTarget)
        assertEquals(listOf("primary", "fast"), snap.defaultRouteCandidates)
        assertEquals(0L, snap.dailyBudgetMicros)
        assertEquals(75_000_000L, snap.monthlyBudgetMicros)
    }

    @Test
    fun providerAndModelCrudPatchesPreserveYamlSiblingsAndCapabilitiesUnderGoMergeFile() {
        val yamlBase = sampleRouter9LiveConfig()
        var overlay = JsonObject(emptyMap())
        var effective = yamlBase

        val addProviderPatch = ConfigPatchBuilders.buildUpsertProviderPatch(
            providerId = "together",
            protocol = "openai_chat_compat",
            baseUrl = "https://api.together.xyz/v1",
            existingConfig = effective,
        )
        simulateGoLoadEffective(yamlBase, overlay, addProviderPatch).let { (o, e) ->
            overlay = o
            effective = e
        }
        val providersObj = effective["models"]!!.jsonObject["providers"]!!.jsonObject
        assertTrue(providersObj.containsKey("router9"))
        assertTrue(providersObj.containsKey("together"))
        assertEquals(
            "acme",
            providersObj["router9"]!!.jsonObject["headers"]!!.jsonObject["x-tenant"]!!.jsonPrimitive.content,
        )
        assertEquals("bearer", providersObj["together"]!!.jsonObject["auth_scheme"]!!.jsonPrimitive.content)

        val renameTogetherPatch = ConfigPatchBuilders.buildUpsertProviderPatch(
            providerId = "together_v2",
            protocol = "openai_responses",
            baseUrl = "https://api.together.xyz/v2",
            originalProviderId = "together",
            existingConfig = effective,
        )
        simulateGoLoadEffective(yamlBase, overlay, renameTogetherPatch).let { (o, e) ->
            overlay = o
            effective = e
        }
        val renamedProviders = effective["models"]!!.jsonObject["providers"]!!.jsonObject
        assertFalse(renamedProviders.containsKey("together"))
        assertTrue(renamedProviders.containsKey("together_v2"))
        assertTrue(renamedProviders.containsKey("router9"))
        assertEquals(
            "acme",
            renamedProviders["router9"]!!.jsonObject["headers"]!!.jsonObject["x-tenant"]!!.jsonPrimitive.content,
        )

        val deleteTogetherPatch = ConfigPatchBuilders.buildDeleteProviderPatch(
            providerId = "together_v2",
            existingConfig = effective,
        )
        assertEquals(JsonNull, deleteTogetherPatch["models"]!!.jsonObject["providers"]!!.jsonObject["together_v2"])
        simulateGoLoadEffective(yamlBase, overlay, deleteTogetherPatch).let { (o, e) ->
            overlay = o
            effective = e
        }
        assertFalse(effective["models"]!!.jsonObject["providers"]!!.jsonObject.containsKey("together_v2"))
        assertTrue(effective["models"]!!.jsonObject["providers"]!!.jsonObject.containsKey("router9"))

        val existingPrimary = effective["models"]!!.jsonObject["definitions"]!!.jsonObject["primary"]!!.jsonObject
        val editPrimaryPatch = ConfigPatchBuilders.buildUpsertModelDefinitionPatch(
            definitionKey = "primary",
            provider = "router9",
            protocol = null,
            model = "claude-opus-4-6",
            baseUrl = null,
            apiKeyRef = "vault://router9_key",
            contextTokens = 250000,
            tokenizer = "claude",
            existingDefinition = existingPrimary,
            originalDefinitionKey = "primary",
            existingConfig = effective,
        )
        simulateGoLoadEffective(yamlBase, overlay, editPrimaryPatch).let { (o, e) ->
            overlay = o
            effective = e
        }
        val mergedModels = effective["models"]!!.jsonObject
        assertEquals("120s", mergedModels["request_timeout"]!!.jsonPrimitive.content)
        assertTrue(mergedModels["adaptive"]!!.jsonObject["enabled"]!!.jsonPrimitive.boolean)
        val mergedPrimary = mergedModels["definitions"]!!.jsonObject["primary"]!!.jsonObject
        assertEquals("claude-opus-4-6", mergedPrimary["model"]!!.jsonPrimitive.content)
        assertEquals("vault://router9_key", mergedPrimary["api_key_ref"]!!.jsonPrimitive.content)
        val mergedCaps = mergedPrimary["capabilities"]!!.jsonObject
        assertEquals(250000, mergedCaps["context_tokens"]!!.jsonPrimitive.int)
        assertEquals("claude", mergedCaps["tokenizer"]!!.jsonPrimitive.content)
        assertTrue(mergedCaps["streaming"]!!.jsonPrimitive.boolean)
        assertTrue(mergedCaps["tools"]!!.jsonPrimitive.boolean)
        assertTrue(mergedCaps["reasoning"]!!.jsonPrimitive.boolean)
        assertEquals(3000000, mergedCaps["micros_per_million_input_tokens"]!!.jsonPrimitive.int)
        assertTrue(mergedModels["definitions"]!!.jsonObject.containsKey("fast"))

        val addAuxPatch = ConfigPatchBuilders.buildUpsertModelDefinitionPatch(
            definitionKey = "auxiliary",
            provider = "router9",
            protocol = null,
            model = "gpt-4.1-mini",
            baseUrl = null,
            apiKeyRef = "vault://router9_key",
            contextTokens = 128000,
            tokenizer = "o200k_base",
            existingConfig = effective,
        )
        simulateGoLoadEffective(yamlBase, overlay, addAuxPatch).let { (o, e) ->
            overlay = o
            effective = e
        }
        assertTrue(effective["models"]!!.jsonObject["definitions"]!!.jsonObject.containsKey("auxiliary"))
        assertTrue(effective["models"]!!.jsonObject["definitions"]!!.jsonObject.containsKey("primary"))
        assertTrue(effective["models"]!!.jsonObject["definitions"]!!.jsonObject.containsKey("fast"))

        val deleteFastPatch = ConfigPatchBuilders.buildDeleteModelDefinitionPatch(
            definitionKey = "fast",
            existingConfig = effective,
        )
        assertEquals(JsonNull, deleteFastPatch["models"]!!.jsonObject["definitions"]!!.jsonObject["fast"])
        simulateGoLoadEffective(yamlBase, overlay, deleteFastPatch).let { (o, e) ->
            overlay = o
            effective = e
        }
        assertFalse(effective["models"]!!.jsonObject["definitions"]!!.jsonObject.containsKey("fast"))
        assertTrue(effective["models"]!!.jsonObject["definitions"]!!.jsonObject.containsKey("primary"))
        assertTrue(effective["models"]!!.jsonObject["definitions"]!!.jsonObject.containsKey("auxiliary"))

        val routingBudgetPatch = ConfigPatchBuilders.buildRoutingAndBudgetPatch(
            routingUpdates = mapOf(
                "agent" to "primary",
                "default" to "primary",
                "compression" to "fast",
            ),
            defaultCandidates = listOf("primary", "auxiliary"),
            dailySpendCapUsd = 12.5,
            monthlySpendCapUsd = 120.0,
            existingConfig = effective,
        )
        simulateGoLoadEffective(yamlBase, overlay, routingBudgetPatch).let { (o, e) ->
            overlay = o
            effective = e
        }
        val mergedRouting = effective["models"]!!.jsonObject["routing"]!!.jsonObject
        assertFalse(mergedRouting.containsKey("default"))
        assertEquals("primary", mergedRouting["agent"]!!.jsonPrimitive.content)
        assertEquals("auxiliary", mergedRouting["compression"]!!.jsonPrimitive.content)
        val mergedRoutes = effective["model_routes"]!!.jsonObject
        assertEquals(4, mergedRoutes["default"]!!.jsonObject["max_provider_attempts"]!!.jsonPrimitive.int)
        assertTrue(mergedRoutes.containsKey("research"))
        assertEquals(2, mergedRoutes["research"]!!.jsonObject["max_provider_attempts"]!!.jsonPrimitive.int)
        assertEquals("USD", effective["usage"]!!.jsonObject["currency"]!!.jsonPrimitive.content)
        assertEquals(12_500_000L, effective["usage"]!!.jsonObject["daily_budget_micros"]!!.jsonPrimitive.long)
        assertEquals(120_000_000L, effective["usage"]!!.jsonObject["monthly_budget_micros"]!!.jsonPrimitive.long)
    }

    @Test
    fun deletingYamlBackedModelWithEmptyOverlayPreservesPrimary() {
        val yamlBase = sampleRouter9LiveConfig()
        val deleteFast = ConfigPatchBuilders.buildDeleteModelDefinitionPatch("fast", existingConfig = yamlBase)
        val (_, effective) = simulateGoLoadEffective(yamlBase, JsonObject(emptyMap()), deleteFast)
        val defs = effective["models"]!!.jsonObject["definitions"]!!.jsonObject
        assertFalse(defs.containsKey("fast"))
        assertTrue(defs.containsKey("primary"))
        assertTrue(defs["primary"]!!.jsonObject["capabilities"]!!.jsonObject["streaming"]!!.jsonPrimitive.boolean)
    }

    @Test
    fun switchingStandaloneModelToProviderClearsProtocolWithNull() {
        val standaloneDef = AuraWireJson.parseToJsonElement(
            """{"protocol":"openai_chat_compat","model":"llama3.3","base_url":"http://127.0.0.1:11434/v1","capabilities":{"context_tokens":32768,"tokenizer":"heuristic"}}""",
        ).jsonObject
        val patch = ConfigPatchBuilders.buildUpsertModelDefinitionPatch(
            definitionKey = "primary",
            provider = "router9",
            protocol = null,
            model = "gpt-5",
            baseUrl = null,
            apiKeyRef = "vault://router9_key",
            contextTokens = 128000,
            tokenizer = "o200k_base",
            existingDefinition = standaloneDef,
            originalDefinitionKey = "primary",
        )
        val defPatch = patch["models"]!!.jsonObject["definitions"]!!.jsonObject["primary"]!!.jsonObject
        assertEquals("router9", defPatch["provider"]!!.jsonPrimitive.content)
        assertEquals(JsonNull, defPatch["protocol"])
        assertEquals(JsonNull, defPatch["base_url"])
    }

    @Test
    fun allOtherControlPlaneTabsParseRealConfigAndPreserveUntouchedFields() {
        val cfg = sampleRouter9LiveConfig()

        assertEquals(16, ConfigSectionTab.entries.size)
        assertTrue(ConfigSectionTab.SELF_IMPROVEMENT in ConfigSectionTab.entries)
        assertTrue(ConfigSectionTab.REVISIONS in ConfigSectionTab.entries)

        val personas = ConfigDocumentParsers.parsePersonas(cfg)
        assertEquals(2, personas.size)
        assertEquals("main", personas[0].id)
        assertEquals(48000, personas[0].budgetTokens)
        assertEquals("researcher", personas[1].id)
        assertEquals("/etc/aura/scout.md", personas[1].soulFile)

        val personaPatch = ConfigPatchBuilders.buildPersonaInlineSoulAndBudgetPatch(
            personaId = "main",
            personaName = "Aura Prime",
            inlineSoul = "Updated inline soul.",
            budgetTokens = 56000,
            modelRoute = "default",
            audience = "owner",
            existingConfig = cfg,
        )
        val mergedDefs = personaPatch["agents"]!!.jsonObject["definitions"]!!.jsonArray
        assertEquals(2, mergedDefs.size)
        val updatedMain = mergedDefs[0].jsonObject
        assertEquals("Primary assistant", updatedMain["description"]!!.jsonPrimitive.content)
        assertEquals(2, updatedMain["tools"]!!.jsonArray.size)
        assertEquals("5m", updatedMain["limits"]!!.jsonObject["turn_timeout"]!!.jsonPrimitive.content)
        assertEquals(56000, updatedMain["limits"]!!.jsonObject["budget_tokens"]!!.jsonPrimitive.int)

        val tg = ConfigDocumentParsers.parseChannel(cfg, "telegram")
        assertTrue(tg.enabled)
        assertEquals("primary_bot", tg.accountName)
        assertEquals("vault://tg_main", tg.botTokenRef)
        assertEquals(2, tg.accountCount)
        assertEquals(listOf("111222333"), tg.allowedUserIds)

        val discord = ConfigDocumentParsers.parseChannel(cfg, "discord")
        assertFalse(discord.enabled)
        assertEquals("", discord.botTokenRef)

        val tgPatch = ConfigPatchBuilders.buildChannelPatch(
            channelKind = "telegram",
            enabled = true,
            tokenSecretRef = "vault://tg_rotated",
            existingConfig = cfg,
        )
        val tgAccounts = tgPatch["channels"]!!.jsonObject["telegram"]!!.jsonObject["accounts"]!!.jsonArray
        assertEquals(2, tgAccounts.size)
        assertEquals("primary_bot", tgAccounts[0].jsonObject["name"]!!.jsonPrimitive.content)
        assertEquals("vault://tg_rotated", tgAccounts[0].jsonObject["bot_token_ref"]!!.jsonPrimitive.content)
        assertEquals("111222333", tgAccounts[0].jsonObject["allowed_user_ids"]!!.jsonArray[0].jsonPrimitive.content)
        assertEquals("alerts_bot", tgAccounts[1].jsonObject["name"]!!.jsonPrimitive.content)

        val sec = ConfigDocumentParsers.parseSecurity(cfg)
        assertEquals("strict", sec.approvalMode)
        assertEquals("enforce", sec.sandboxMode)
        assertFalse(sec.reviewerEnabled)
        assertEquals("72h", sec.standingGrantTtl)

        val bc = ConfigDocumentParsers.parseBroadcast(cfg)
        assertEquals("Asia/Jakarta", bc.timezone)
        assertTrue(bc.quietHoursEnabled)
        assertEquals("22:30", bc.quietHoursStart)
        assertEquals("06:30", bc.quietHoursEnd)
        assertEquals(15, bc.maxDigestItems)
        assertEquals("12h", bc.maxDeliveryAge)
        assertEquals("3m", bc.minDispatchGap)
    }

    @Test
    fun ownerPairingAndSetupClaimRequestAllRequiredCapabilities() = runTest {
        val claim = SetupClaimRequest(
            setupToken = "tok",
            deviceName = "Owner Phone",
            platform = "android",
            publicKeyAlg = "ed25519",
            publicKeyB64 = "AAAA",
        )
        for (required in listOf("config_admin", "nodes", "vision", "desktop-use")) {
            assertTrue("SetupClaimRequest missing $required", required in claim.requestedCapabilities)
            assertTrue("OWNER_PAIRING_CAPABILITIES missing $required", required in OWNER_PAIRING_CAPABILITIES)
        }

        val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())
        var capturedRedeemBody = ""
        val engine = MockEngine { req ->
            when (req.url.encodedPath) {
                "/v1/app/pair/redeem" -> {
                    capturedRedeemBody = (req.body as? TextContent)?.text.orEmpty()
                    respond(
                        content = """{"request_id":"req_1","poll_token":"poll_1","expires_at":"2026-12-20T19:00:00Z"}""",
                        status = HttpStatusCode.Accepted,
                        headers = jsonHeaders,
                    )
                }
                "/v1/app/pair/status/req_1" -> respond(
                    content = """{"request_id":"req_1","state":"approved","device_id":"dev_new","credential":"aura_dev_dev_new_cred"}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                else -> error("Unexpected path: ${req.url.encodedPath}")
            }
        }
        val credStore = FakeCredStore(null)
        val coordinator = PairingCoordinator(AuraApiClient(engine), FakeKeyStore(), credStore)
        val server = dev.aura.mobile.domain.VerifiedPairingServer(
            uri = dev.aura.mobile.crypto.PairingUri(
                setupCode = "abcd2345-efgh6723ijkl4567",
                serverFingerprint = "sha256:" + "a".repeat(64),
                serverUrl = "https://aura.example.com",
                version = 1,
            ),
            serverFingerprint = "sha256:" + "a".repeat(64),
            canonicalBaseUrl = "https://aura.example.com",
        )
        val pending = coordinator.redeem(server = server, deviceName = "Pixel 9", platform = "android")
        val parsedCaps = AuraWireJson.parseToJsonElement(capturedRedeemBody)
            .jsonObject["requested_capabilities"]!!
            .jsonArray
            .map { it.jsonPrimitive.content }
        for (required in listOf("config_admin", "nodes", "vision", "desktop-use")) {
            assertTrue("PairRedeemRequest missing $required", required in parsedCaps)
        }

        val outcome = coordinator.pollOnce(pending)
        assertTrue(outcome is PairPollOutcome.Approved)
        val saved = (outcome as PairPollOutcome.Approved).state
        for (required in listOf("config_admin", "nodes", "vision", "desktop-use")) {
            assertTrue("Saved PairedDeviceState missing $required", required in saved.capabilities)
        }
    }

    @Test
    fun missingConfigAdminSurfacesActionableStateAndRotateAuthWorks() = runTest {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())
        var configStatus = HttpStatusCode.Forbidden
        var rotateCalled = false
        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req ->
                    when {
                        req.url.encodedPath == "/v1/app/config" && configStatus == HttpStatusCode.Forbidden -> respond(
                            content = """{"error":{"code":"capability_denied","message":"missing required capability: config_admin"}}""",
                            status = HttpStatusCode.Forbidden,
                            headers = jsonHeaders,
                        )
                        req.url.encodedPath == "/v1/app/config" -> respond(
                            content = """{"active_revision":7,"global_revision":7,"node_local_revision":0,"config_mode":"ui","safe_mode":false,"pending_restart":false,"pending_restart_fields":[],"etag":"\"r7\"","config":${sampleRouter9LiveConfig()},"provenance":{}}""",
                            status = HttpStatusCode.OK,
                            headers = jsonHeaders,
                        )
                        req.url.encodedPath == "/v1/app/config/schema" -> respond(
                            content = """{"error":{"code":"unavailable","message":"transient schema error"}}""",
                            status = HttpStatusCode.ServiceUnavailable,
                            headers = jsonHeaders,
                        )
                        req.url.encodedPath == "/v1/app/secrets" -> respond(
                            content = """{"secrets":[]}""",
                            status = HttpStatusCode.OK,
                            headers = jsonHeaders,
                        )
                        req.url.encodedPath == "/v1/app/config/revisions" -> respond(
                            content = """{"revisions":[]}""",
                            status = HttpStatusCode.OK,
                            headers = jsonHeaders,
                        )
                        req.url.encodedPath == "/v1/app/auth/rotate" -> {
                            rotateCalled = true
                            respond(
                                content = """{"device_id":"dev_1","credential":"aura_dev_dev_1_rotated","credential_version":2,"previous_valid_until":"2026-12-20T19:30:00Z"}""",
                                status = HttpStatusCode.OK,
                                headers = jsonHeaders,
                            )
                        }
                        else -> respond(
                            content = """{"sessions":[],"approvals":[],"clarifications":[],"personas":[],"groups":[]}""",
                            status = HttpStatusCode.OK,
                            headers = jsonHeaders,
                        )
                    }
                }
            },
        )
        val paired = PairedDeviceState(
            baseUrl = "http://127.0.0.1:8285",
            serverFingerprint = "sha256:" + "a".repeat(64),
            deviceId = "dev_1",
            credential = "aura_dev_dev_1_initial",
            deviceName = "Owner Phone",
            publicKeyAlg = "ed25519",
            capabilities = listOf("chat"),
        )
        val credStore = FakeCredStore(paired)
        val keyStore = FakeKeyStore()
        val api = AuraApiClient(engine)
        val localStore = FakeLocalStore()
        val realtime = AuraRealtimeClient(api.httpClient, ioDispatcher = dispatcher)
        val controller = AuraAppController(
            scope = backgroundScope,
            api = api,
            realtime = realtime,
            localStore = localStore,
            credentialStore = credStore,
            pairingCoordinator = PairingCoordinator(api, keyStore, credStore),
            outboxCoordinator = OutboxCoordinator(api, localStore, credStore, nowMs = { 1000L }),
            approvalCoordinator = ApprovalCoordinator(api, keyStore, credStore, localStore),
            revocationCoordinator = RevocationCoordinator(realtime, localStore, credStore, keyStore),
            configControlCoordinator = ConfigControlCoordinator(api, keyStore, credStore),
        )
        controller.start()
        runCurrent()

        controller.openConfigControl(ConfigSectionTab.MODELS_BUDGET, returnTo = AppRoute.SETTINGS)
        runCurrent()
        assertEquals(AppRoute.CONFIG_CONTROL, controller.state.value.route)
        assertTrue(controller.state.value.configControl.missingConfigAdmin)
        assertNull(controller.state.value.configControl.document)
        assertTrue(controller.state.value.configControl.error.orEmpty().contains("config_admin"))

        controller.navigateBack()
        assertEquals(AppRoute.SETTINGS, controller.state.value.route)

        configStatus = HttpStatusCode.OK
        controller.openConfigControl(ConfigSectionTab.MODELS_BUDGET, returnTo = AppRoute.SETTINGS)
        runCurrent()
        assertFalse(controller.state.value.configControl.missingConfigAdmin)
        assertNotNull(controller.state.value.configControl.document)
        assertEquals(7L, controller.state.value.configControl.activeRevision)

        controller.rotateCredentialNow()
        runCurrent()
        assertTrue(rotateCalled)
        assertEquals("aura_dev_dev_1_rotated", credStore.load()?.credential)
        assertEquals("aura_dev_dev_1_rotated", controller.state.value.paired?.credential)
        assertFalse(controller.state.value.rotatingCredential)

        controller.openIntegrationsHub(returnTo = AppRoute.SETTINGS)
        assertEquals(AppRoute.INTEGRATIONS, controller.state.value.route)
        controller.navigateBack()
        assertEquals(AppRoute.SETTINGS, controller.state.value.route)

        controller.openPrivacyEdge(returnTo = AppRoute.SETTINGS)
        assertEquals(AppRoute.PRIVACY_EDGE, controller.state.value.route)
        controller.navigateBack()
        assertEquals(AppRoute.SETTINGS, controller.state.value.route)
        realtime.disconnect()
    }
}
