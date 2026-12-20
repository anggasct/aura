package dev.aura.mobile

import dev.aura.mobile.protocol.AmbientActuationSpec
import dev.aura.mobile.protocol.AmbientActuatorItem
import dev.aura.mobile.protocol.AmbientNodeItem
import dev.aura.mobile.protocol.AmbientPreconditionSpec
import dev.aura.mobile.protocol.AmbientRuleUpsertSpec
import dev.aura.mobile.protocol.MeshPeerItem
import dev.aura.mobile.protocol.SovereignParsers
import dev.aura.mobile.ui.screens.ambientNodeAllowedActions
import dev.aura.mobile.ui.screens.meshPeerAllowedActions
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.boolean
import kotlinx.serialization.json.int
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class AmbientAndMeshAuditFixTest {
    @Test
    fun parseAmbientNodesRecognizesActiveStatusOnlineAndActuators() {
        val json = Json.parseToJsonElement(
            """{"rows":[
                {
                    "id":"hub-1",
                    "name":"Living Hub",
                    "node_class":"smart_home",
                    "pubkey_alg":"ed25519",
                    "status":"active",
                    "capabilities_sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
                    "last_seen_at":"2026-12-20T18:00:00Z",
                    "online":true,
                    "os_permission_granted":true,
                    "hazard_classes":["reversible_env","security_critical"],
                    "actuators":[
                        {"id":"living_light","hazard_class":"reversible_env","os_permission_granted":true,"supported_actions":["on","off","toggle"]},
                        {"id":"front_lock","hazard_class":"security_critical","os_permission_granted":true,"action_schema":{"properties":{"action":{"enum":["lock","unlock"]}}}}
                    ]
                },
                {
                    "id":"hub-2",
                    "name":"Active Without Online Field",
                    "node_class":"smart_home",
                    "status":"active",
                    "last_seen_at":"2026-12-20T18:00:00Z"
                },
                {
                    "id":"hub-3",
                    "name":"Pending Watch",
                    "node_class":"wearable",
                    "status":"pending"
                },
                {
                    "id":"hub-4",
                    "name":"Revoked Lock",
                    "node_class":"smart_home",
                    "status":"revoked",
                    "online":true
                }
            ]}""",
        )

        val nodes = SovereignParsers.parseAmbientNodes(json)
        assertEquals(4, nodes.size)

        val active = nodes[0]
        assertEquals("active", active.status)
        assertTrue(active.ownerApproved)
        assertTrue(active.online)
        assertTrue(active.osPermissionGranted)
        assertEquals(2, active.actuators.size)
        assertEquals("living_light", active.actuators[0].actuatorId)
        assertEquals(listOf("on", "off", "toggle"), active.actuators[0].supportedActions)
        assertEquals("front_lock", active.actuators[1].actuatorId)
        assertEquals(listOf("lock", "unlock"), active.actuators[1].supportedActions)

        val activeDerivedOnline = nodes[1]
        assertEquals("active", activeDerivedOnline.status)
        assertTrue(activeDerivedOnline.ownerApproved)
        assertTrue(activeDerivedOnline.online)

        val pending = nodes[2]
        assertEquals("pending", pending.status)
        assertFalse(pending.ownerApproved)
        assertFalse(pending.online)

        val revoked = nodes[3]
        assertEquals("revoked", revoked.status)
        assertFalse(revoked.ownerApproved)
        assertFalse(revoked.online)
    }

    @Test
    fun buildAmbientActuateInputMatchesBackendContractForNormalAndCriticalActuators() {
        val node = AmbientNodeItem(
            nodeId = "hub-1",
            status = "active",
            ownerApproved = true,
            actuators = listOf(
                AmbientActuatorItem("living_light", "reversible_env", true, listOf("on", "off")),
                AmbientActuatorItem("front_lock", "security_critical", true, listOf("lock", "unlock")),
            ),
        )
        val nowMs = 1_797_789_600_000L

        val normalSpec = SovereignParsers.encodeAmbientActuationSpec(
            AmbientActuationSpec(actuatorId = "living_light", action = "on"),
        )
        val normalBuilt = SovereignParsers.buildAmbientActuateInput("hub-1", "reversible_env", normalSpec, node, nowMs)
        assertNotNull(normalBuilt)
        assertEquals("ambient.actuate", normalBuilt!!.first)
        assertEquals("hub-1", normalBuilt.second["node_id"]?.jsonPrimitive?.content)
        assertEquals("living_light", normalBuilt.second["actuator_id"]?.jsonPrimitive?.content)
        assertEquals("on", normalBuilt.second["action"]?.jsonPrimitive?.content)
        assertNull(normalBuilt.second["hazard_class"])

        val missingPrecondSpec = SovereignParsers.encodeAmbientActuationSpec(
            AmbientActuationSpec(actuatorId = "front_lock", action = "unlock"),
        )
        assertNull(SovereignParsers.buildAmbientActuateInput("hub-1", "security_critical", missingPrecondSpec, node, nowMs))

        val selfReportedSpec = SovereignParsers.encodeAmbientActuationSpec(
            AmbientActuationSpec(
                actuatorId = "front_lock",
                action = "unlock",
                preconditions = listOf(
                    AmbientPreconditionSpec(
                        name = "owner_home",
                        sourceNodeId = "hub-1",
                        expectedState = "home",
                        actualState = "home",
                        verified = true,
                    ),
                ),
            ),
        )
        assertNull(SovereignParsers.buildAmbientActuateInput("hub-1", "security_critical", selfReportedSpec, node, nowMs))

        val validCriticalSpec = SovereignParsers.encodeAmbientActuationSpec(
            AmbientActuationSpec(
                actuatorId = "front_lock",
                action = "unlock",
                preconditions = listOf(
                    AmbientPreconditionSpec(
                        name = "owner_home",
                        sourceNodeId = "phone-1",
                        expectedState = "home",
                        actualState = "home",
                        verified = true,
                    ),
                ),
            ),
        )
        val critBuilt = SovereignParsers.buildAmbientActuateInput("hub-1", "security_critical", validCriticalSpec, node, nowMs)
        assertNotNull(critBuilt)
        assertEquals("ambient.actuate-critical", critBuilt!!.first)
        assertEquals("front_lock", critBuilt.second["actuator_id"]?.jsonPrimitive?.content)
        assertNull(critBuilt.second["hazard_class"])
        val preconds = critBuilt.second["preconditions"]?.jsonArray
        assertNotNull(preconds)
        assertEquals(1, preconds!!.size)
        val firstPc = preconds[0].jsonObject
        assertEquals("owner_home", firstPc["name"]?.jsonPrimitive?.content)
        assertEquals("phone-1", firstPc["source_node_id"]?.jsonPrimitive?.content)
        assertEquals("2026-12-20T18:00:00Z", firstPc["verified_at"]?.jsonPrimitive?.content)
        assertTrue(firstPc["verified"]?.jsonPrimitive?.boolean == true)
    }

    @Test
    fun buildAmbientRuleUpsertInputUsesExactBackendSchemaAndBlocksCriticalDirectActuate() {
        val nodes = listOf(
            AmbientNodeItem(
                nodeId = "hub-1",
                status = "active",
                ownerApproved = true,
                actuators = listOf(
                    AmbientActuatorItem("living_light", "reversible_env", true, listOf("on", "off")),
                    AmbientActuatorItem("front_lock", "security_critical", true, listOf("unlock")),
                ),
            ),
        )

        val directActuateSpec = SovereignParsers.encodeAmbientRuleUpsertSpec(
            AmbientRuleUpsertSpec(
                nodeFilterIds = listOf("phone-1"),
                targetNodeId = "hub-1",
                actuatorId = "living_light",
                action = "on",
                cooldownSeconds = 45,
            ),
        )
        val built = SovereignParsers.buildAmbientRuleUpsertInput(
            name = "Arrive Lights",
            eventKind = "presence.arrive",
            actionKind = "direct_actuate",
            rawTargetNodeOrSpec = directActuateSpec,
            hazardClass = "reversible_env",
            nodes = nodes,
        )
        assertNotNull(built)
        assertEquals("Arrive Lights", built!!["name"]?.jsonPrimitive?.content)
        assertEquals("presence.arrive", built["event_kind"]?.jsonPrimitive?.content)
        assertEquals("direct_actuate", built["action_kind"]?.jsonPrimitive?.content)
        assertEquals(45, built["cooldown_seconds"]?.jsonPrimitive?.int)
        assertNull(built["trigger_event"])
        assertNull(built["target_node_id"])
        assertNull(built["hazard_class"])
        val filterIds = built["node_filter"]?.jsonObject?.get("node_ids")?.jsonArray?.map { it.jsonPrimitive.content }
        assertEquals(listOf("phone-1"), filterIds)
        val actionCfg = built["action_config"]?.jsonObject
        assertNotNull(actionCfg)
        assertEquals("hub-1", actionCfg!!["target_node_id"]?.jsonPrimitive?.content)
        assertEquals("living_light", actionCfg["actuator_id"]?.jsonPrimitive?.content)
        assertEquals("on", actionCfg["action"]?.jsonPrimitive?.content)

        val blockedCritSpec = SovereignParsers.encodeAmbientRuleUpsertSpec(
            AmbientRuleUpsertSpec(
                targetNodeId = "hub-1",
                actuatorId = "front_lock",
                action = "unlock",
            ),
        )
        assertNull(
            SovereignParsers.buildAmbientRuleUpsertInput(
                name = "Illegal Lock Rule",
                eventKind = "presence.arrive",
                actionKind = "direct_actuate",
                rawTargetNodeOrSpec = blockedCritSpec,
                hazardClass = "security_critical",
                nodes = nodes,
            ),
        )

        val missingActuatorSpec = SovereignParsers.encodeAmbientRuleUpsertSpec(
            AmbientRuleUpsertSpec(targetNodeId = "unknown-node", actuatorId = "", action = "on"),
        )
        assertNull(
            SovereignParsers.buildAmbientRuleUpsertInput(
                name = "Missing Actuator",
                eventKind = "presence.arrive",
                actionKind = "direct_actuate",
                rawTargetNodeOrSpec = missingActuatorSpec,
                hazardClass = "reversible_env",
                nodes = nodes,
            ),
        )

        val notifySpec = SovereignParsers.encodeAmbientRuleUpsertSpec(
            AmbientRuleUpsertSpec(message = "Welcome home", priority = "info", cooldownSeconds = 15),
        )
        val notifyBuilt = SovereignParsers.buildAmbientRuleUpsertInput(
            name = "Arrive Notify",
            eventKind = "presence.arrive",
            actionKind = "direct_notify",
            rawTargetNodeOrSpec = notifySpec,
            hazardClass = "informational",
            nodes = nodes,
        )
        assertNotNull(notifyBuilt)
        assertEquals("Welcome home", notifyBuilt!!["action_config"]?.jsonObject?.get("message")?.jsonPrimitive?.content)
        assertEquals("info", notifyBuilt["action_config"]?.jsonObject?.get("priority")?.jsonPrimitive?.content)
    }

    @Test
    fun parseMeshStatusMatchesBackendSnapshotAndPeersKeys() {
        val statusJson = Json.parseToJsonElement(
            """{
                "enabled":true,
                "node_id":"node-home",
                "node_name":"Home Station",
                "role":"primary",
                "relay_group_id":"grp-abc123",
                "active_peers":2,
                "current_key_epoch":4,
                "crypto_suite":"x25519-hkdf-sha256-aes256gcm",
                "leader_node_id":"node-home",
                "fencing_epoch":7,
                "lease_expires_at":"2026-12-20T18:05:00Z",
                "is_active_leader":true,
                "causal_entries":120,
                "pending_entries":3,
                "relay_configured":true,
                "relay_reachable":true,
                "withholding_suspected":true
            }""",
        )
        val peersJson = Json.parseToJsonElement(
            """{"rows":[
                {
                    "node_id":"node-standby",
                    "name":"Laptop Standby",
                    "role":"standby",
                    "sig_alg":"ed25519",
                    "pubkey_sig_b64":"c2lnLXB1Yi1rZXk=",
                    "kem_alg":"x25519",
                    "pubkey_kem_b64":"a2VtLXB1Yi1rZXk=",
                    "pubkey_fingerprint":"deadbeef",
                    "status":"pending",
                    "endpoint":"https://laptop.local:8443",
                    "last_sync_at":""
                }
            ]}""",
        )

        val parsed = SovereignParsers.parseMeshStatus(statusJson, peersJson)
        assertTrue(parsed.enabled)
        assertEquals("node-home", parsed.localNodeId)
        assertEquals("primary", parsed.localRole)
        assertEquals("grp-abc123", parsed.relayGroupId)
        assertEquals(4L, parsed.keyEpoch)
        assertEquals(7L, parsed.fencingEpoch)
        assertEquals(3L, parsed.syncLagEntries)
        assertTrue(parsed.relayConfigured)
        assertTrue(parsed.relayReachable)
        assertTrue(parsed.withholdingSuspected)
        assertEquals(1, parsed.peers.size)

        val peer = parsed.peers[0]
        assertEquals("c2lnLXB1Yi1rZXk=", peer.pubkeySigB64)
        assertEquals("a2VtLXB1Yi1rZXk=", peer.pubkeyKemB64)
        assertEquals("https://laptop.local:8443", peer.endpoint)

        val approvePayload = SovereignParsers.buildMeshApprovePeerInput(peer)
        assertNotNull(approvePayload)
        assertEquals("node-standby", approvePayload!!["node_id"]?.jsonPrimitive?.content)
        assertEquals("Laptop Standby", approvePayload["name"]?.jsonPrimitive?.content)
        assertEquals("c2lnLXB1Yi1rZXk=", approvePayload["pubkey_sig_b64"]?.jsonPrimitive?.content)
        assertEquals("a2VtLXB1Yi1rZXk=", approvePayload["pubkey_kem_b64"]?.jsonPrimitive?.content)
        assertEquals("https://laptop.local:8443", approvePayload["endpoint"]?.jsonPrimitive?.content)

        assertNull(SovereignParsers.buildMeshApprovePeerInput(peer.copy(status = "revoked")))
        assertNull(SovereignParsers.buildMeshApprovePeerInput(peer.copy(pubkeySigB64 = "")))
    }

    @Test
    fun revokedAmbientNodesAndMeshPeersSuppressAllMutationActions() {
        val pendingNode = AmbientNodeItem(nodeId = "n-p", status = "pending", ownerApproved = false)
        val activeNode = AmbientNodeItem(nodeId = "n-a", status = "active", ownerApproved = true)
        val revokedNode = AmbientNodeItem(nodeId = "n-r", status = "revoked", ownerApproved = false)

        val pPolicy = ambientNodeAllowedActions(pendingNode)
        assertTrue(pPolicy.canApprove)
        assertFalse(pPolicy.canActuate)
        assertTrue(pPolicy.canRevoke)
        assertFalse(pPolicy.isRevoked)

        val aPolicy = ambientNodeAllowedActions(activeNode)
        assertFalse(aPolicy.canApprove)
        assertTrue(aPolicy.canActuate)
        assertTrue(aPolicy.canRevoke)
        assertFalse(aPolicy.isRevoked)

        val rPolicy = ambientNodeAllowedActions(revokedNode)
        assertFalse(rPolicy.canApprove)
        assertFalse(rPolicy.canActuate)
        assertFalse(rPolicy.canRevoke)
        assertTrue(rPolicy.isRevoked)

        val pendingPeer = MeshPeerItem(nodeId = "p-1", role = "standby", status = "pending")
        val activeStandby = MeshPeerItem(nodeId = "p-2", role = "standby", status = "active")
        val activeLeader = MeshPeerItem(nodeId = "p-3", role = "standby", status = "active")
        val revokedPeer = MeshPeerItem(nodeId = "p-4", role = "standby", status = "revoked")
        val mobileEdgePeer = MeshPeerItem(nodeId = "p-5", role = "mobile_edge", status = "active")

        val mpPending = meshPeerAllowedActions(pendingPeer, isLeader = false)
        assertTrue(mpPending.canApprove)
        assertFalse(mpPending.canFailover)
        assertTrue(mpPending.canRevoke)
        assertFalse(mpPending.isRevoked)

        val mpActive = meshPeerAllowedActions(activeStandby, isLeader = false)
        assertFalse(mpActive.canApprove)
        assertTrue(mpActive.canFailover)
        assertTrue(mpActive.canRevoke)

        val mpLeader = meshPeerAllowedActions(activeLeader, isLeader = true)
        assertFalse(mpLeader.canApprove)
        assertFalse(mpLeader.canFailover)
        assertTrue(mpLeader.canRevoke)

        val mpRevoked = meshPeerAllowedActions(revokedPeer, isLeader = false)
        assertFalse(mpRevoked.canApprove)
        assertFalse(mpRevoked.canFailover)
        assertFalse(mpRevoked.canRevoke)
        assertTrue(mpRevoked.isRevoked)

        val mpMobile = meshPeerAllowedActions(mobileEdgePeer, isLeader = false)
        assertFalse(mpMobile.canApprove)
        assertFalse(mpMobile.canFailover)
        assertFalse(mpMobile.canRevoke)
    }

    @Test
    fun epochMsToUtcRfc3339FormatsDeterministically() {
        assertEquals("2026-12-20T18:00:00Z", SovereignParsers.epochMsToUtcRfc3339(1_797_789_600_000L))
        assertEquals("1970-01-01T00:00:01Z", SovereignParsers.epochMsToUtcRfc3339(1_000L))
        assertEquals("", SovereignParsers.epochMsToUtcRfc3339(0L))
    }
}
