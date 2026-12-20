package dev.aura.mobile

import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.ConfigSchemaFieldMeta
import dev.aura.mobile.protocol.ConfigSchemaParser
import dev.aura.mobile.ui.components.SchemaFormEngine
import dev.aura.mobile.ui.state.ConfigDocumentParsers
import dev.aura.mobile.ui.state.ConfigPatchBuilders
import dev.aura.mobile.ui.state.ConfigSectionTab
import dev.aura.mobile.ui.state.ControlPlaneDomainCatalog
import dev.aura.mobile.ui.state.EmailAccountConfigView
import dev.aura.mobile.ui.state.ExtendedChannelConfigView
import dev.aura.mobile.ui.state.SELF_IMPROVE_CONFIG_ZONE_LEVELS
import dev.aura.mobile.ui.state.SELF_IMPROVE_ZONE_LEVELS
import dev.aura.mobile.ui.state.SelfImprovementConfigView
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.boolean
import kotlinx.serialization.json.int
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.long
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File

class ConfigParityGateTest {

    private fun locateGoldenConfigSchemaFile(): File {
        var dir: File? = File(System.getProperty("user.dir") ?: ".").absoluteFile
        repeat(8) {
            val candidate = dir?.let { File(it, "testdata/golden/config.schema.json") }
            if (candidate != null && candidate.isFile) {
                return candidate
            }
            dir = dir?.parentFile
        }
        error("Could not locate testdata/golden/config.schema.json from ${System.getProperty("user.dir")}")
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

    private fun findByPointer(sections: List<ConfigSchemaFieldMeta>, pointer: String): ConfigSchemaFieldMeta? {
        fun visit(node: ConfigSchemaFieldMeta): ConfigSchemaFieldMeta? {
            if (node.pointer == pointer) return node
            for (child in node.children) {
                visit(child)?.let { return it }
            }
            node.items?.let { visit(it)?.let { found -> return found } }
            node.additionalProperties?.let { visit(it)?.let { found -> return found } }
            return null
        }
        for (sec in sections) {
            visit(sec)?.let { return it }
        }
        return null
    }

    @Test
    fun goldenSchemaParsesAllSectionsRecursivelyAndReachesEveryMutableSectionOnMobile() {
        val schemaFile = locateGoldenConfigSchemaFile()
        val schemaObj = AuraWireJson.parseToJsonElement(schemaFile.readText()).jsonObject
        val sections = ConfigSchemaParser.parseSections(schemaObj)

        assertTrue("Expected at least 70 top-level config sections, got ${sections.size}", sections.size >= 70)

        val maxDepth = ConfigSchemaParser.maxTreeDepth(sections)
        assertTrue("Recursive schema parser must descend past depth 3 to depth 5+, got $maxDepth", maxDepth >= 5)

        val tier3Keys = sections.filter { it.isReadOnlyTier3 }.map { it.key }.toSet()
        for (bootstrapKey in ControlPlaneDomainCatalog.TIER3_BOOTSTRAP_SECTIONS) {
            assertTrue("Missing Tier-3 bootstrap section $bootstrapKey", bootstrapKey in tier3Keys)
        }

        val mutableSections = sections.filterNot { it.isReadOnlyTier3 }
        assertTrue("Expected at least 66 mutable sections, got ${mutableSections.size}", mutableSections.size >= 66)

        val unmappedMutable = mutableListOf<String>()
        for (sec in mutableSections) {
            val mappedTab = ControlPlaneDomainCatalog.tabForSection(sec.key, sec.group)
            if (mappedTab == ConfigSectionTab.ADVANCED_INSPECTOR) {
                unmappedMutable.add("${sec.key} (group=${sec.group})")
            }
        }
        assertEquals(
            "Every mutable section must map to a dedicated curated Control Plane domain tab",
            emptyList<String>(),
            unmappedMutable,
        )

        assertNotNull("depth-2 self_improvement.zones.skills must be parsed", findByPointer(sections, "/self_improvement/zones/skills"))
        assertNotNull("depth-2 self_improvement.zones.configuration must be parsed", findByPointer(sections, "/self_improvement/zones/configuration"))
        assertNotNull("depth-2 knowledge.embedding.model must be parsed", findByPointer(sections, "/knowledge/embedding/model"))
        assertNotNull("depth-2 channels.email.accounts must be parsed", findByPointer(sections, "/channels/email/accounts"))
        assertNotNull("depth-2 speech.tts must be parsed", findByPointer(sections, "/speech/tts"))
        assertNotNull("depth-2 tools.web_search must be parsed", findByPointer(sections, "/tools/web_search"))

        val emailAccounts = findByPointer(sections, "/channels/email/accounts")!!
        assertNotNull("channels.email.accounts items schema must be parsed", emailAccounts.items)
        val imapNode = emailAccounts.items!!.children.firstOrNull { it.key == "imap" }
        assertNotNull("channels.email.accounts[].imap must be parsed recursively", imapNode)
        assertTrue(
            "channels.email.accounts[].imap.password_ref must be parsed at depth 4+",
            imapNode!!.children.any { it.key == "password_ref" && it.depth >= 4 },
        )
    }

    @Test
    fun enrichedSchemaMetadataEnumsBoundsWidgetsAndSecretRefsParseAccurately() {
        val enrichedFixture = AuraWireJson.parseToJsonElement(
            """
            {
              "type": "object",
              "properties": {
                "self_improvement": {
                  "type": "object",
                  "x-aura-tier": 1,
                  "x-aura-reload": "hot",
                  "x-aura-group": "self_improvement",
                  "x-aura-label": "Self-Improvement",
                  "x-aura-order": 40,
                  "properties": {
                    "per_proposal_budget_micros": {
                      "type": "integer",
                      "minimum": 50000,
                      "maximum": 5000000,
                      "x-aura-label": "Per-Proposal Budget",
                      "x-aura-unit": "usd_micros",
                      "x-aura-widget": "usd_micros",
                      "x-aura-biometric": "on_lower"
                    },
                    "zones": {
                      "type": "object",
                      "properties": {
                        "skills": {
                          "type": "string",
                          "enum": ["off", "propose_only", "build_and_approve", "auto_if_proven"],
                          "x-aura-widget": "segmented"
                        },
                        "configuration": {
                          "type": "string",
                          "enum": ["off", "propose_only"],
                          "x-aura-widget": "segmented"
                        }
                      }
                    }
                  }
                },
                "smarthome": {
                  "type": "object",
                  "x-aura-group": "smarthome",
                  "properties": {
                    "token_ref": {
                      "type": "string",
                      "x-aura-secret-ref": true,
                      "x-aura-widget": "secret_ref"
                    }
                  }
                }
              }
            }
            """.trimIndent(),
        ).jsonObject

        val sections = ConfigSchemaParser.parseSections(enrichedFixture)
        val budget = findByPointer(sections, "/self_improvement/per_proposal_budget_micros")!!
        assertEquals("Per-Proposal Budget", budget.displayLabel)
        assertEquals("usd_micros", budget.widget)
        assertEquals("usd_micros", budget.unit)
        assertEquals(50_000.0, budget.minimum!!, 0.1)
        assertEquals(5_000_000.0, budget.maximum!!, 0.1)
        assertEquals("on_lower", budget.biometric)

        val skillsZone = findByPointer(sections, "/self_improvement/zones/skills")!!
        assertEquals(SELF_IMPROVE_ZONE_LEVELS, skillsZone.enumValues)
        assertEquals("segmented", skillsZone.widget)

        val configZone = findByPointer(sections, "/self_improvement/zones/configuration")!!
        assertEquals(SELF_IMPROVE_CONFIG_ZONE_LEVELS, configZone.enumValues)

        val tokenRef = findByPointer(sections, "/smarthome/token_ref")!!
        assertTrue(tokenRef.secretRef)
        assertEquals("secret_ref", tokenRef.widget)
    }

    @Test
    fun selfImprovementCuratedPatchCoversAll16FieldsAnd5ZonesWithHardConfigCap() {
        val sampleConfig = AuraWireJson.parseToJsonElement(
            """
            {
              "self_improvement": {
                "enabled": false,
                "benchmark_gate_enabled": true,
                "cycle_interval": "24h",
                "curation_interval": "168h",
                "pass_interval": "5m",
                "approval_ttl": "168h",
                "max_proposals_per_cycle": 2,
                "per_proposal_budget_micros": 500000,
                "proposer_model_route": "default",
                "reviewer_model_route": "auxiliary",
                "destination_alias": "owner",
                "stale_skill_days": 30,
                "stale_routine_days": 45,
                "reject_cooldown_occurrences": 3,
                "log_retention": "720h",
                "zones": {
                  "skills": "build_and_approve",
                  "routines": "auto_if_proven",
                  "instructions": "propose_only",
                  "curation": "off",
                  "configuration": "propose_only"
                }
              },
              "limitations": {
                "enabled": true,
                "eval": {"judge_route": "default"}
              }
            }
            """.trimIndent(),
        ).jsonObject

        val parsed = ConfigDocumentParsers.parseSelfImprovement(sampleConfig)
        assertFalse(parsed.enabled)
        assertEquals("build_and_approve", parsed.zoneSkills)
        assertEquals("auto_if_proven", parsed.zoneRoutines)
        assertEquals("propose_only", parsed.zoneConfiguration)
        assertEquals(45, parsed.staleRoutineDays)

        val updatedView = SelfImprovementConfigView(
            enabled = true,
            benchmarkGateEnabled = true,
            cycleInterval = "12h",
            curationInterval = "72h",
            passInterval = "2m",
            approvalTtl = "48h",
            maxProposalsPerCycle = 4,
            perProposalBudgetMicros = 1_250_000L,
            proposerModelRoute = "primary",
            reviewerModelRoute = "auxiliary",
            destinationAlias = "owner",
            staleSkillDays = 14,
            staleRoutineDays = 21,
            rejectCooldownOccurrences = 5,
            logRetention = "360h",
            zoneSkills = "auto_if_proven",
            zoneRoutines = "build_and_approve",
            zoneInstructions = "propose_only",
            zoneCuration = "auto_if_proven",
            zoneConfiguration = "auto_if_proven",
            limitationsEnabled = true,
            limitationsJudgeRoute = "default",
        )
        val patch = ConfigPatchBuilders.buildSelfImprovementPatch(updatedView, existingConfig = sampleConfig)
        val si = patch["self_improvement"]!!.jsonObject
        assertTrue(si["enabled"]!!.jsonPrimitive.boolean)
        assertEquals("12h", si["cycle_interval"]!!.jsonPrimitive.content)
        assertEquals("72h", si["curation_interval"]!!.jsonPrimitive.content)
        assertEquals("2m", si["pass_interval"]!!.jsonPrimitive.content)
        assertEquals("48h", si["approval_ttl"]!!.jsonPrimitive.content)
        assertEquals(4, si["max_proposals_per_cycle"]!!.jsonPrimitive.int)
        assertEquals(1_250_000L, si["per_proposal_budget_micros"]!!.jsonPrimitive.long)
        assertEquals("primary", si["proposer_model_route"]!!.jsonPrimitive.content)
        assertEquals("auxiliary", si["reviewer_model_route"]!!.jsonPrimitive.content)
        assertEquals("owner", si["destination_alias"]!!.jsonPrimitive.content)
        assertEquals(14, si["stale_skill_days"]!!.jsonPrimitive.int)
        assertEquals(21, si["stale_routine_days"]!!.jsonPrimitive.int)
        assertEquals(5, si["reject_cooldown_occurrences"]!!.jsonPrimitive.int)
        assertEquals("360h", si["log_retention"]!!.jsonPrimitive.content)

        val zones = si["zones"]!!.jsonObject
        assertEquals("auto_if_proven", zones["skills"]!!.jsonPrimitive.content)
        assertEquals("build_and_approve", zones["routines"]!!.jsonPrimitive.content)
        assertEquals("propose_only", zones["instructions"]!!.jsonPrimitive.content)
        assertEquals("auto_if_proven", zones["curation"]!!.jsonPrimitive.content)
        assertEquals(
            "zones.configuration MUST be hard-capped to propose_only",
            "propose_only",
            zones["configuration"]!!.jsonPrimitive.content,
        )
    }

    @Test
    fun recursiveSchemaPatchBuilderPreservesSiblingsAcrossDepth1To6AndValidatesWidgets() {
        val existingRoot = AuraWireJson.parseToJsonElement(
            """
            {
              "knowledge": {
                "enabled": true,
                "embedding": {
                  "model": "text-embedding-3-small",
                  "batch_size": 32,
                  "nested": {
                    "l4": {
                      "l5": {
                        "target": "old",
                        "sibling": "keep_me"
                      }
                    }
                  }
                }
              },
              "logging": {
                "level": "info",
                "format": "json"
              }
            }
            """.trimIndent(),
        ).jsonObject

        val batchPatch = SchemaFormEngine.buildBatchMinimalPatch(
            edits = mapOf(
                "/logging/level" to JsonPrimitive("debug"),
                "/knowledge/embedding/model" to JsonPrimitive("text-embedding-3-large"),
                "/knowledge/embedding/nested/l4/l5/target" to JsonPrimitive("new_val"),
                "/knowledge/embedding/batch_size" to JsonPrimitive(32),
            ),
            existingRoot = existingRoot,
        )
        assertFalse(
            "Unchanged leaf batch_size must be omitted from minimal merge patch",
            batchPatch["knowledge"]!!.jsonObject["embedding"]!!.jsonObject.containsKey("batch_size"),
        )
        val merged = applyRfc7396MergePatch(existingRoot, batchPatch)
        assertEquals("debug", merged["logging"]!!.jsonObject["level"]!!.jsonPrimitive.content)
        assertEquals("json", merged["logging"]!!.jsonObject["format"]!!.jsonPrimitive.content)
        assertEquals("text-embedding-3-large", merged["knowledge"]!!.jsonObject["embedding"]!!.jsonObject["model"]!!.jsonPrimitive.content)
        assertEquals(32, merged["knowledge"]!!.jsonObject["embedding"]!!.jsonObject["batch_size"]!!.jsonPrimitive.int)
        val l5 = merged["knowledge"]!!.jsonObject["embedding"]!!.jsonObject["nested"]!!.jsonObject["l4"]!!.jsonObject["l5"]!!.jsonObject
        assertEquals("new_val", l5["target"]!!.jsonPrimitive.content)
        assertEquals("keep_me", l5["sibling"]!!.jsonPrimitive.content)

        assertEquals(250_000L, SchemaFormEngine.parseUsdMicros("0.25"))
        assertEquals(250_000L, SchemaFormEngine.parseUsdMicros("$0.25"))
        assertEquals("0.25", SchemaFormEngine.formatUsdMicros(250_000L))
        assertTrue(SchemaFormEngine.isValidGoDuration("24h"))
        assertTrue(SchemaFormEngine.isValidGoDuration("1h30m"))
        assertFalse(SchemaFormEngine.isValidGoDuration("24days"))
        assertTrue(SchemaFormEngine.isValidByteSize("512 MiB"))
        assertTrue(SchemaFormEngine.isValidVaultSecretRef("vault://openai_api_key"))
        assertFalse(SchemaFormEngine.isValidVaultSecretRef("file:///etc/aura/key"))
        assertTrue(SchemaFormEngine.isLegacyFileRef("file:///etc/aura/key"))

        val slackPatch = ConfigPatchBuilders.buildExtendedChannelPatch(
            ExtendedChannelConfigView(
                kind = "slack",
                enabled = true,
                mode = "socket",
                botTokenRef = "vault://slack_bot_token",
                appTokenRef = "vault://slack_app_token",
            ),
        )
        assertEquals("socket", slackPatch["channels"]!!.jsonObject["slack"]!!.jsonObject["mode"]!!.jsonPrimitive.content)

        val emailPatch = ConfigPatchBuilders.buildExtendedChannelPatch(
            ExtendedChannelConfigView(
                kind = "email",
                enabled = true,
                emailAccounts = listOf(
                    EmailAccountConfigView(
                        name = "work",
                        fromAddress = "aura@work.example",
                        imapHost = "imap.work.example",
                        imapPort = 993,
                        imapPasswordRef = "vault://work_imap_pw",
                        smtpHost = "smtp.work.example",
                        smtpPort = 587,
                        smtpPasswordRef = "vault://work_smtp_pw",
                    ),
                ),
            ),
        )
        val emailAccounts = emailPatch["channels"]!!.jsonObject["email"]!!.jsonObject["accounts"]!!.jsonArray
        assertEquals(1, emailAccounts.size)
        assertEquals("vault://work_imap_pw", emailAccounts[0].jsonObject["imap"]!!.jsonObject["password_ref"]!!.jsonPrimitive.content)

        val fileBlocked = runCatching {
            ConfigPatchBuilders.buildExtendedChannelPatch(
                ExtendedChannelConfigView(
                    kind = "slack",
                    enabled = true,
                    botTokenRef = "file:///etc/aura/slack-token",
                ),
            )
        }
        assertTrue("Multi-channel patch builder must reject file:// refs", fileBlocked.isFailure)
    }
}
