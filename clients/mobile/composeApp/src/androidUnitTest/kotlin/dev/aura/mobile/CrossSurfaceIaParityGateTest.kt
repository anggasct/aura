package dev.aura.mobile

import dev.aura.mobile.protocol.DiscoveredModel
import dev.aura.mobile.protocol.OperationDataParser
import dev.aura.mobile.security.AuraPalette
import dev.aura.mobile.security.AuraThemeMode
import dev.aura.mobile.ui.state.ConfigPatchBuilders
import dev.aura.mobile.ui.state.ConfigSectionTab
import dev.aura.mobile.ui.state.ControlPlaneDomainCatalog
import dev.aura.mobile.ui.state.ExtendedChannelConfigView
import dev.aura.mobile.ui.state.InboxTab
import dev.aura.mobile.ui.state.ModelRole
import dev.aura.mobile.ui.state.OperationsHubTab
import dev.aura.mobile.ui.state.SettingsGroupId
import dev.aura.mobile.ui.state.SetupWizardUiState
import dev.aura.mobile.ui.state.UnifiedSettingsCatalog
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import java.io.File
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

class CrossSurfaceIaParityGateTest {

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

    @Test
    fun mobileSettingsGroupsAndDomainsMatchCanonicalSurfaceIaContract() {
        val raw = File(locateRepoRoot(), "testdata/golden/app-contracts.json").readText()
        val surfaceIa = Json.parseToJsonElement(raw).jsonObject["surface_ia"]!!.jsonObject

        val expectedGroups = surfaceIa["settings_groups"]!!.jsonArray.map { el ->
            val obj = el.jsonObject
            Triple(
                obj["id"]!!.jsonPrimitive.content,
                obj["label"]!!.jsonPrimitive.content,
                obj["scope"]!!.jsonPrimitive.content,
            )
        }
        val actualGroups = SettingsGroupId.entries.map { Triple(it.id, it.label, it.scope) }
        assertEquals(expectedGroups, actualGroups, "Mobile Settings groups drifted from surface_ia")

        val expectedDomains = surfaceIa["settings_domains"]!!.jsonArray.map { el ->
            val obj = el.jsonObject
            listOf(
                obj["id"]!!.jsonPrimitive.content,
                obj["group"]!!.jsonPrimitive.content,
                obj["label"]!!.jsonPrimitive.content,
                (obj["config_sections"] as? JsonArray)
                    ?.map { it.jsonPrimitive.content }
                    ?.sorted()
                    ?.joinToString(",")
                    .orEmpty(),
            )
        }
        val actualDomains = UnifiedSettingsCatalog.SERVER_DOMAINS.map { d ->
            listOf(d.id, d.group.id, d.label, d.configSections.sorted().joinToString(","))
        }
        assertEquals(expectedDomains, actualDomains, "Mobile Settings domains drifted from surface_ia")

        val expectedPalettes = surfaceIa["palettes"]!!.jsonArray.map { it.jsonObject["id"]!!.jsonPrimitive.content }
        assertEquals(listOf("graphite", "stone", "pine"), expectedPalettes)
        assertEquals(3, AuraPalette.entries.size)

        val expectedThemeModes = surfaceIa["theme_modes"]!!.jsonArray.map { it.jsonPrimitive.content }
        assertEquals(expectedThemeModes, AuraThemeMode.entries.map { it.name.lowercase() })

        val owned = mutableMapOf<String, ConfigSectionTab>()
        for (tab in ControlPlaneDomainCatalog.DOMAIN_TABS) {
            for (sec in tab.sectionKeys) {
                val prev = owned.put(sec, tab)
                assertEquals(null, prev, "Config section $sec owned by multiple Mobile tabs ($prev and $tab)")
            }
        }
    }

    @Test
    fun setupWizardDefaultsSafePostureAndPatchBuildersHandlePricingAndMatrix() {
        val defaultWizard = SetupWizardUiState()
        assertEquals("auto_safe", defaultWizard.approvalMode)
        assertEquals(10, defaultWizard.dailyLimitDollars)

        val capPatch = ConfigPatchBuilders.buildCapabilitiesPatch(listOf("public-web", "provider-search", "provider-search"))
        val enabledList = capPatch["capabilities"]!!.jsonObject["enabled"]!!.jsonArray.map { it.jsonPrimitive.content }
        assertEquals(listOf("provider-search", "public-web"), enabledList)

        val rolePatch = ConfigPatchBuilders.buildToggleModelRolePatch(
            providerId = "opencode-go",
            model = DiscoveredModel(id = "deepseek-v4.1-flash", contextTokens = 128_000),
            role = ModelRole.PRIMARY,
        )
        val defs = rolePatch["models"]!!.jsonObject["definitions"]!!.jsonObject
        val firstDef = defs.values.first().jsonObject
        assertEquals(true, firstDef["capabilities"]!!.jsonObject["unmetered"]!!.jsonPrimitive.booleanOrNull)

        val matrixPatch = ConfigPatchBuilders.buildExtendedChannelPatch(
            ExtendedChannelConfigView(
                kind = "matrix",
                enabled = true,
                homeserverUrl = "https://matrix.example.com",
                userId = "@aura:example.com",
                accessTokenRef = "vault://matrix_token",
            ),
        )
        val matrixCaps = matrixPatch["capabilities"]!!.jsonObject["enabled"]!!.jsonArray.map { it.jsonPrimitive.content }
        assertTrue("matrix-native" in matrixCaps)
    }

    @Test
    fun mobileInboxOperationsAndTeamMatchCanonicalSurfaceIaContract() {
        val raw = File(locateRepoRoot(), "testdata/golden/app-contracts.json").readText()
        val surfaceIa = Json.parseToJsonElement(raw).jsonObject["surface_ia"]!!.jsonObject
        assertEquals(2, surfaceIa["version"]?.jsonPrimitive?.content?.toIntOrNull())

        val topDestinations = surfaceIa["top_destinations"]!!.jsonArray.map { el ->
            el.jsonObject["id"]!!.jsonPrimitive.content to el.jsonObject["label"]!!.jsonPrimitive.content
        }
        assertTrue(("team" to "Team") in topDestinations, "surface_ia top_destinations must include team -> Team")
        assertTrue(topDestinations.none { it.first == "live_agents" }, "surface_ia must not include live_agents")
        assertEquals(null, surfaceIa["live_agent_kinds"], "surface_ia v2 must remove live_agent_kinds")

        val expectedInboxTabs = surfaceIa["inbox_tabs"]!!.jsonArray.map { el ->
            el.jsonObject["id"]!!.jsonPrimitive.content to el.jsonObject["label"]!!.jsonPrimitive.content
        }
        assertEquals(expectedInboxTabs, InboxTab.entries.map { it.id to it.label })

        val expectedOpsTabs = surfaceIa["operations_tabs"]!!.jsonArray.map { el ->
            el.jsonObject["id"]!!.jsonPrimitive.content to el.jsonObject["label"]!!.jsonPrimitive.content
        }
        assertEquals(expectedOpsTabs, OperationsHubTab.entries.map { it.id to it.label })

        val goalsPayload = Json.parseToJsonElement(
            """{"rows":[{"id":"g_1","title":"Ship Aura v2","status":"active","budget_micros":2500000,"deadline_at":"2027-01-15"}]}""",
        )
        val goals = OperationDataParser.parseGoals(goalsPayload)
        assertEquals(1, goals.size)
        assertEquals("Ship Aura v2", goals[0].title)
        assertEquals(2_500_000L, goals[0].budgetMicros)
    }
}
