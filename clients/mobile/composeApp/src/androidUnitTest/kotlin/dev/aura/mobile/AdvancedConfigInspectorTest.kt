package dev.aura.mobile

import dev.aura.mobile.domain.ConfigControlCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.protocol.ConfigSchemaFetchResult
import dev.aura.mobile.protocol.ConfigSchemaParser
import dev.aura.mobile.security.AuraPalette
import dev.aura.mobile.security.AuraThemeMode
import dev.aura.mobile.security.DevicePublicKey
import dev.aura.mobile.security.HardwareKeyStore
import dev.aura.mobile.security.PairedDeviceState
import dev.aura.mobile.security.SecureCredentialStore
import dev.aura.mobile.security.UnlockSignature
import dev.aura.mobile.ui.state.ConfigControlUiState
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.respond
import io.ktor.http.ContentType
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpStatusCode
import io.ktor.http.headersOf
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class AdvancedConfigInspectorTest {

    private class FakeCredStore(var state: PairedDeviceState) : SecureCredentialStore {
        override suspend fun load(): PairedDeviceState = state
        override suspend fun save(state: PairedDeviceState) { this.state = state }
        override suspend fun updateCursor(hubEpoch: String, lastWsSeq: Long) {}
        override suspend fun updatePreferences(
            appLockEnabled: Boolean?,
            palette: AuraPalette?,
            themeMode: AuraThemeMode?,
            quietHoursEnabled: Boolean?,
        ) {}
        override suspend fun wipeAll() {}
    }

    private class FakeKeyStore : HardwareKeyStore {
        override suspend fun ensureUnlockKeyPair(): DevicePublicKey = DevicePublicKey("ed25519", "AAAA")
        override suspend fun signApprovalUnlock(
            canonicalMessage: ByteArray,
            promptTitle: String,
            promptSubtitle: String,
        ): UnlockSignature = UnlockSignature("ed25519", "cm9sbGJhY2tfc2ln")
        override suspend fun deleteUnlockKey() {}
    }

    @Test
    fun rendersSchemaProvenanceLocksAndRollback() = runTest {
        val jsonHeaders = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString())
        val schemaHeaders = headersOf(
            HttpHeaders.ContentType to listOf("application/schema+json"),
            HttpHeaders.ETag to listOf("\"schema-v1\""),
        )
        var rollbackTargetSeen = -1L

        val engine = MockEngine { req ->
            when (req.url.encodedPath) {
                "/v1/app/config/schema" -> {
                    if (req.headers[HttpHeaders.IfNoneMatch] == "\"schema-v1\"") {
                        respond(content = "", status = HttpStatusCode.NotModified)
                    } else {
                        respond(
                            content = """
                            {
                              "type": "object",
                              "properties": {
                                "models": {
                                  "type": "object",
                                  "x-aura-tier": 1,
                                  "x-aura-reload": "hot",
                                  "x-aura-biometric": "never",
                                  "x-aura-mesh-scope": "global",
                                  "x-aura-group": "models"
                                },
                                "security": {
                                  "type": "object",
                                  "x-aura-tier": 2,
                                  "x-aura-reload": "restart",
                                  "x-aura-biometric": "always",
                                  "x-aura-mesh-scope": "global",
                                  "x-aura-group": "security"
                                },
                                "storage": {
                                  "type": "object",
                                  "x-aura-tier": 3,
                                  "x-aura-reload": "bootstrap",
                                  "x-aura-biometric": "never",
                                  "x-aura-mesh-scope": "node_local",
                                  "x-aura-group": "storage"
                                }
                              }
                            }
                            """.trimIndent(),
                            status = HttpStatusCode.OK,
                            headers = schemaHeaders,
                        )
                    }
                }
                "/v1/app/config" -> respond(
                    content = """
                    {
                      "active_revision": 4,
                      "global_revision": 4,
                      "node_local_revision": 2,
                      "config_mode": "gitops_locked",
                      "safe_mode": false,
                      "pending_restart": true,
                      "pending_restart_fields": ["security.sandbox_mode"],
                      "etag": "\"rev4\"",
                      "config": {},
                      "provenance": {
                        "/models": {"source": "sqlite", "locked": false, "pending_restart": false, "tier": 1, "mesh_scope": "global"},
                        "/security": {"source": "yaml", "locked": true, "pending_restart": true, "tier": 2, "mesh_scope": "global"},
                        "/storage": {"source": "env", "locked": true, "pending_restart": false, "tier": 3, "mesh_scope": "node_local"}
                      }
                    }
                    """.trimIndent(),
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                "/v1/app/config/revisions" -> respond(
                    content = """{"revisions":[{"revision":4,"parent_revision":3,"mesh_scope":"global","tier_applied":2,"restart_required":true,"biometric_verified":true,"reason":"sandbox update"},{"revision":3,"parent_revision":2,"mesh_scope":"global","tier_applied":1,"restart_required":false,"biometric_verified":false,"reason":"model tuning"}]}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                "/v1/app/config/challenge" -> respond(
                    content = """{"nonce":"${"a".repeat(64)}","domain":"aura-config-apply-v1","device_id":"dev_1","action_kind":"config_rollback","base_revision":4,"payload_sha256":"${"b".repeat(64)}","expires_at":"2026-12-19T12:01:00Z"}""",
                    status = HttpStatusCode.OK,
                    headers = jsonHeaders,
                )
                "/v1/app/config/rollback" -> {
                    rollbackTargetSeen = 3L
                    respond(
                        content = """{"revision":5,"active_revision":5,"global_revision":5,"node_local_revision":2,"tier_applied":2,"restart_required":false,"pending_restart":false,"pending_restart_fields":[],"biometric_verified":true,"reloaded_subsystems":["models","security"]}""",
                        status = HttpStatusCode.OK,
                        headers = jsonHeaders,
                    )
                }
                else -> error("Unexpected path: ${req.url.encodedPath}")
            }
        }

        val paired = PairedDeviceState(
            baseUrl = "http://127.0.0.1:8285",
            serverFingerprint = "sha256:${"a".repeat(64)}",
            deviceId = "dev_1",
            credential = "aura_dev_dev_1_cred",
            deviceName = "Owner Phone",
            publicKeyAlg = "ed25519",
            capabilities = listOf("chat", "config_admin"),
        )
        val coordinator = ConfigControlCoordinator(AuraApiClient(engine), FakeKeyStore(), FakeCredStore(paired))

        // 1. Schema fetch + ETag / If-None-Match 304 caching
        val firstSchema = coordinator.fetchSchema()
        assertTrue(firstSchema is ConfigSchemaFetchResult.Updated)
        val updated = firstSchema as ConfigSchemaFetchResult.Updated
        assertEquals("\"schema-v1\"", updated.etag)
        assertEquals(ConfigSchemaFetchResult.NotModified, coordinator.fetchSchema(updated.etag))

        val sections = ConfigSchemaParser.parseSections(updated.schema)
        assertEquals(3, sections.size)
        val secSection = sections.first { it.key == "security" }
        assertEquals(2, secSection.tier)
        assertEquals("always", secSection.biometric)

        // 2. Provenance locks & pending_restart banner state
        val doc = coordinator.fetchConfig()
        val uiState = ConfigControlUiState(
            document = doc,
            schemaEtag = updated.etag,
            schemaSections = sections,
            revisions = coordinator.listRevisions(),
        )
        assertTrue(uiState.pendingRestart)
        assertEquals(listOf("security.sandbox_mode"), uiState.pendingRestartFields)
        assertTrue(uiState.provenanceFor("/storage")!!.locked)
        assertEquals("env", uiState.provenanceFor("/storage")!!.source)
        assertTrue(uiState.provenanceFor("/security")!!.locked)
        assertEquals("yaml", uiState.provenanceFor("/security")!!.source)
        assertFalse(uiState.provenanceFor("/models")!!.locked)

        // 3. 1-click forward rollback appends revision #5
        val rolledBack = coordinator.rollbackToRevision(baseRevision = 4L, targetRevision = 3L, reason = "revert sandbox")
        assertEquals(3L, rollbackTargetSeen)
        assertEquals(5L, rolledBack.revision)
        assertFalse(rolledBack.pendingRestart)
    }
}
