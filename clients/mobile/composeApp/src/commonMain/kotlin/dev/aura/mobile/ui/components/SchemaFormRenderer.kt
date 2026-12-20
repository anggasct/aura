package dev.aura.mobile.ui.components

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.ConfigProvenanceEntry
import dev.aura.mobile.protocol.ConfigSchemaFieldMeta
import dev.aura.mobile.protocol.VaultSecretMeta
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.ConfigPatchBuilders
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.buildJsonArray
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.doubleOrNull
import kotlinx.serialization.json.longOrNull
import kotlin.math.roundToLong

object SchemaFormEngine {
    private val GO_DURATION_REGEX = Regex("""^(?:\d+(?:\.\d+)?(?:ns|us|µs|ms|s|m|h))+$""")
    private val BYTE_SIZE_REGEX = Regex("""^\d+(?:\.\d+)?\s*(?:B|KB|MB|GB|TB|KiB|MiB|GiB|TiB)?$""", RegexOption.IGNORE_CASE)
    private val VAULT_REF_REGEX = Regex("""^vault://[a-z][a-z0-9_.-]{0,63}$""")

    fun resolveJsonPointer(root: JsonObject?, pointer: String): JsonElement? {
        if (root == null) return null
        val segments = pointer.trim().removePrefix("/").split('/').filter { it.isNotEmpty() }
        var cur: JsonElement = root
        for (seg in segments) {
            cur = when (cur) {
                is JsonObject -> cur[seg] ?: return null
                is JsonArray -> {
                    val idx = seg.toIntOrNull() ?: return null
                    cur.getOrNull(idx) ?: return null
                }
                else -> return null
            }
        }
        return cur
    }

    fun buildMinimalMergePatch(
        pointer: String,
        newValue: JsonElement,
        existingRoot: JsonObject? = null,
    ): JsonObject {
        val current = resolveJsonPointer(existingRoot, pointer)
        if (current != null && current == newValue) {
            return JsonObject(emptyMap())
        }
        return ConfigPatchBuilders.buildPointerLeafPatch(pointer, newValue)
    }

    fun buildBatchMinimalPatch(
        edits: Map<String, JsonElement>,
        existingRoot: JsonObject? = null,
    ): JsonObject {
        if (edits.isEmpty()) return JsonObject(emptyMap())
        val patches = ArrayList<JsonObject>()
        for ((pointer, value) in edits.entries.sortedBy { it.key }) {
            val single = buildMinimalMergePatch(pointer, value, existingRoot)
            if (single.isNotEmpty()) {
                patches.add(single)
            }
        }
        return if (patches.isEmpty()) JsonObject(emptyMap()) else ConfigPatchBuilders.mergePatches(*patches.toTypedArray())
    }

    fun parseUsdMicros(raw: String): Long? {
        val cleaned = raw.trim().removePrefix("$").trim()
        if (cleaned.isEmpty()) return null
        val parsed = cleaned.toDoubleOrNull() ?: return null
        if (parsed < 0.0 || parsed.isNaN() || parsed.isInfinite()) return null
        return (parsed * 1_000_000.0).roundToLong()
    }

    fun formatUsdMicros(micros: Long?): String {
        if (micros == null) return ""
        val neg = micros < 0L
        val absVal = if (neg) -micros else micros
        val whole = absVal / 1_000_000L
        val frac = (absVal % 1_000_000L).toString().padStart(6, '0').trimEnd('0')
        val prefix = if (neg) "-" else ""
        return if (frac.isEmpty()) "$prefix$whole" else "$prefix$whole.$frac"
    }

    fun isValidGoDuration(raw: String): Boolean {
        val trimmed = raw.trim()
        return trimmed == "0" || GO_DURATION_REGEX.matches(trimmed)
    }

    fun isValidByteSize(raw: String): Boolean {
        val trimmed = raw.trim()
        return trimmed.isNotEmpty() && BYTE_SIZE_REGEX.matches(trimmed)
    }

    fun isValidVaultSecretRef(raw: String): Boolean {
        val trimmed = raw.trim()
        if (trimmed.isEmpty()) return true
        if (trimmed.startsWith("file://", ignoreCase = true)) return false
        return VAULT_REF_REGEX.matches(trimmed)
    }

    fun isLegacyFileRef(raw: String): Boolean = raw.trim().startsWith("file://", ignoreCase = true)

    fun resolveDynamicModelRoutes(config: JsonObject?): List<String> {
        val out = LinkedHashSet<String>()
        out.add("default")
        out.add("primary")
        out.add("auxiliary")
        (config?.get("model_routes") as? JsonObject)?.keys?.sorted()?.forEach { out.add(it) }
        ((config?.get("models") as? JsonObject)?.get("definitions") as? JsonObject)?.keys?.sorted()?.forEach { out.add(it) }
        return out.toList()
    }

    fun resolveDynamicBroadcastAliases(config: JsonObject?): List<String> {
        val out = LinkedHashSet<String>()
        val bc = config?.get("broadcast") as? JsonObject
        val ownerDest = (bc?.get("owner_destination") as? JsonPrimitive)?.contentOrNull.orEmpty()
        if (ownerDest.isNotBlank()) out.add(ownerDest)
        (bc?.get("destinations") as? JsonObject)?.keys?.sorted()?.forEach { out.add(it) }
        return out.toList()
    }

    fun defaultElementFor(schema: ConfigSchemaFieldMeta): JsonElement = when (schema.type) {
        "boolean" -> JsonPrimitive(false)
        "integer" -> JsonPrimitive(schema.minimum?.toLong() ?: 0L)
        "number" -> JsonPrimitive(schema.minimum ?: 0.0)
        "array" -> JsonArray(emptyList())
        "object" -> {
            if (schema.children.isEmpty()) {
                JsonObject(emptyMap())
            } else {
                JsonObject(
                    schema.children.associate { child ->
                        child.key to defaultElementFor(child)
                    },
                )
            }
        }
        else -> JsonPrimitive(schema.enumValues.firstOrNull().orEmpty())
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun SchemaSectionForm(
    section: ConfigSchemaFieldMeta,
    configRoot: JsonObject?,
    provenance: Map<String, ConfigProvenanceEntry>,
    secrets: List<VaultSecretMeta>,
    onValidateAndPreview: (patch: JsonObject, reason: String) -> Unit,
    onOpenAddSecret: () -> Unit,
    onOpenLegacyMigration: (() -> Unit)? = null,
    initiallyExpanded: Boolean = true,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    var expanded by remember(section.pointer) { mutableStateOf(initiallyExpanded) }
    val pendingEdits = remember(section.pointer, configRoot) { mutableStateMapOf<String, JsonElement>() }
    var showRawPatch by remember(section.pointer) { mutableStateOf(false) }

    val sectionProv = provenance[section.pointer]
    val sectionLocked = section.isReadOnlyTier3 || sectionProv?.locked == true
    val modelRoutes = remember(configRoot) { SchemaFormEngine.resolveDynamicModelRoutes(configRoot) }
    val broadcastAliases = remember(configRoot) { SchemaFormEngine.resolveDynamicBroadcastAliases(configRoot) }

    val computedPatch = remember(pendingEdits.toMap(), configRoot) {
        SchemaFormEngine.buildBatchMinimalPatch(pendingEdits.toMap(), configRoot)
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Lg))
            .background(c.surface)
            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Lg))
            .padding(14.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = 48.dp)
                .clickable(role = Role.Button) { expanded = !expanded },
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                Text(
                    section.displayLabel,
                    style = MaterialTheme.typography.titleMedium,
                    color = c.ink,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                Text(
                    section.pointer,
                    style = TextStyle(fontFamily = mono, fontSize = 11.sp, color = c.ink3),
                )
            }
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                SchemaMetaBadge(
                    text = if (section.isReadOnlyTier3) "Tier 3" else "T${section.tier} · ${section.reload}",
                    accent = if (section.isReadOnlyTier3) c.warn else c.ink2,
                )
                Icon(
                    if (expanded) AuraIcons.ChevronUp else AuraIcons.ChevronDown,
                    contentDescription = if (expanded) "Collapse" else "Expand",
                    tint = c.ink3,
                    modifier = Modifier.size(18.dp),
                )
            }
        }

        if (section.displayHelp.isNotBlank()) {
            Text(section.displayHelp, style = MaterialTheme.typography.bodySmall, color = c.ink2)
        }

        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            if (section.isReadOnlyTier3) {
                SchemaMetaBadge(text = "Tier 3 Bootstrap (Read-Only)", accent = c.warn)
            } else if (sectionProv?.locked == true) {
                val lockLabel = when (sectionProv.source) {
                    "env" -> "Locked by ENV"
                    "yaml" -> "Locked by YAML"
                    else -> "Locked (${sectionProv.source})"
                }
                SchemaMetaBadge(text = lockLabel, accent = c.warn)
            }
            if (section.biometric != "never") {
                SchemaMetaBadge(text = "Biometric: ${section.biometric}", accent = c.ink2)
            }
            SchemaMetaBadge(text = section.meshScope, accent = c.ink3)
        }

        if (expanded) {
            HorizontalDivider(color = c.hairline)
            if (section.children.isNotEmpty()) {
                section.children.forEach { child ->
                    SchemaNodeEditor(
                        field = child,
                        pointer = child.pointer,
                        configRoot = configRoot,
                        provenance = provenance,
                        pendingEdits = pendingEdits,
                        secrets = secrets,
                        modelRoutes = modelRoutes,
                        broadcastAliases = broadcastAliases,
                        parentLocked = sectionLocked,
                        depth = 1,
                        onOpenAddSecret = onOpenAddSecret,
                        onOpenLegacyMigration = onOpenLegacyMigration,
                    )
                }
            } else {
                SchemaNodeEditor(
                    field = section,
                    pointer = section.pointer,
                    configRoot = configRoot,
                    provenance = provenance,
                    pendingEdits = pendingEdits,
                    secrets = secrets,
                    modelRoutes = modelRoutes,
                    broadcastAliases = broadcastAliases,
                    parentLocked = sectionLocked,
                    depth = 0,
                    onOpenAddSecret = onOpenAddSecret,
                    onOpenLegacyMigration = onOpenLegacyMigration,
                )
            }

            if (computedPatch.isNotEmpty() && !sectionLocked) {
                HorizontalDivider(color = c.hairline)
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    AuraPillChip(
                        label = if (showRawPatch) "Hide JSON Patch" else "Raw JSON Patch",
                        compact = true,
                        onClick = { showRawPatch = !showRawPatch },
                    )
                    AuraPillChip(
                        label = "Reset (${pendingEdits.size})",
                        compact = true,
                        onClick = { pendingEdits.clear() },
                    )
                }
                if (showRawPatch) {
                    Text(
                        text = AuraWireJson.encodeToString(JsonObject.serializer(), computedPatch),
                        style = TextStyle(fontFamily = mono, fontSize = 11.sp, color = c.ink2),
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(AuraRadius.Sm))
                            .background(c.bg)
                            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Sm))
                            .padding(10.dp),
                    )
                }
                AuraActionButton(
                    label = "Preview & Apply ${section.displayLabel} (${pendingEdits.size})",
                    variant = AuraButtonVariant.Primary,
                    fullWidth = true,
                    onClick = {
                        onValidateAndPreview(computedPatch, "update ${section.key}")
                    },
                )
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun SchemaNodeEditor(
    field: ConfigSchemaFieldMeta,
    pointer: String,
    configRoot: JsonObject?,
    provenance: Map<String, ConfigProvenanceEntry>,
    pendingEdits: MutableMap<String, JsonElement>,
    secrets: List<VaultSecretMeta>,
    modelRoutes: List<String>,
    broadcastAliases: List<String>,
    parentLocked: Boolean,
    depth: Int,
    onOpenAddSecret: () -> Unit,
    onOpenLegacyMigration: (() -> Unit)? = null,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val prov = provenance[pointer]
    val locked = parentLocked || field.isReadOnlyTier3 || prov?.locked == true
    val effectiveValue = pendingEdits[pointer] ?: SchemaFormEngine.resolveJsonPointer(configRoot, pointer)

    fun setEdit(value: JsonElement) {
        if (!locked) {
            pendingEdits[pointer] = value
        }
    }

    val lockBadgeText = when {
        field.isReadOnlyTier3 -> "Tier 3 Bootstrap"
        prov?.locked == true && prov.source == "env" -> "Locked by ENV"
        prov?.locked == true && prov.source == "yaml" -> "Locked by YAML"
        prov?.locked == true -> "Locked (${prov.source})"
        else -> null
    }

    if (field.widget == "section" || (field.type == "object" && field.children.isNotEmpty())) {
        var subExpanded by remember(pointer) { mutableStateOf(depth <= 1) }
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(AuraRadius.Md))
                .background(if (depth % 2 == 1) c.bg else c.surface2)
                .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                .padding(12.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .heightIn(min = 48.dp)
                    .clickable(role = Role.Button) { subExpanded = !subExpanded },
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    Text(
                        field.displayLabel,
                        style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
                        color = c.ink,
                    )
                    Text(
                        "${field.children.size} fields · $pointer",
                        style = TextStyle(fontFamily = mono, fontSize = 10.5.sp, color = c.ink3),
                    )
                }
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                    if (lockBadgeText != null) {
                        SchemaMetaBadge(text = lockBadgeText, accent = c.warn)
                    }
                    Icon(
                        if (subExpanded) AuraIcons.ChevronUp else AuraIcons.ChevronDown,
                        contentDescription = null,
                        tint = c.ink3,
                        modifier = Modifier.size(16.dp),
                    )
                }
            }
            if (subExpanded) {
                field.children.forEach { grandChild ->
                    SchemaNodeEditor(
                        field = grandChild,
                        pointer = "$pointer/${grandChild.key}",
                        configRoot = configRoot,
                        provenance = provenance,
                        pendingEdits = pendingEdits,
                        secrets = secrets,
                        modelRoutes = modelRoutes,
                        broadcastAliases = broadcastAliases,
                        parentLocked = locked,
                        depth = depth + 1,
                        onOpenAddSecret = onOpenAddSecret,
                        onOpenLegacyMigration = onOpenLegacyMigration,
                    )
                }
            }
        }
        return
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Sm))
            .background(c.bg)
            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Sm))
            .padding(10.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                Text(
                    field.displayLabel,
                    style = MaterialTheme.typography.labelLarge,
                    color = c.ink,
                )
                if (field.displayHelp.isNotBlank()) {
                    Text(
                        field.displayHelp,
                        style = MaterialTheme.typography.bodySmall,
                        color = c.ink3,
                    )
                }
            }
            if (lockBadgeText != null) {
                SchemaMetaBadge(text = lockBadgeText, accent = c.warn)
            } else if (field.biometric != "never") {
                SchemaMetaBadge(text = "Bio: ${field.biometric}", accent = c.ink2)
            }
        }

        when {
            field.widget == "toggle" || field.type == "boolean" -> {
                val checked = (effectiveValue as? JsonPrimitive)?.booleanOrNull ?: false
                Row(
                    modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(
                        if (checked) "Enabled" else "Disabled",
                        style = TextStyle(fontFamily = mono, fontSize = 12.sp, color = if (checked) c.ok else c.ink3),
                    )
                    Switch(
                        checked = checked,
                        enabled = !locked,
                        onCheckedChange = { setEdit(JsonPrimitive(it)) },
                    )
                }
            }

            field.widget == "secret_ref" || field.secretRef -> {
                val curRef = (effectiveValue as? JsonPrimitive)?.contentOrNull.orEmpty()
                if (SchemaFormEngine.isLegacyFileRef(curRef)) {
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(AuraRadius.Sm))
                            .background(c.warnBg)
                            .padding(8.dp),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Text(
                            "Legacy file:// · Migrate to vault://",
                            style = MaterialTheme.typography.labelSmall,
                            color = c.warn,
                            modifier = Modifier.weight(1f),
                        )
                        if (onOpenLegacyMigration != null) {
                            AuraPillChip(
                                label = "Migrate",
                                compact = true,
                                onClick = onOpenLegacyMigration,
                            )
                        }
                    }
                }
                FlowRow(
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                    verticalArrangement = Arrangement.spacedBy(2.dp),
                ) {
                    AuraPillChip(
                        label = "Unset",
                        selected = curRef.isBlank(),
                        enabled = !locked,
                        onClick = { setEdit(JsonPrimitive("")) },
                    )
                    secrets.forEach { secret ->
                        val ref = "vault://${secret.name}"
                        AuraPillChip(
                            label = secret.name,
                            selected = curRef == ref,
                            enabled = !locked,
                            onClick = { setEdit(JsonPrimitive(ref)) },
                        )
                    }
                    if (!locked) {
                        AuraPillChip(
                            label = "+ Add to Vault",
                            leadingIcon = AuraIcons.Plus,
                            onClick = onOpenAddSecret,
                        )
                    }
                }
            }

            field.enumValues.isNotEmpty() && (field.widget == "segmented" || field.enumValues.size <= 4) -> {
                val cur = (effectiveValue as? JsonPrimitive)?.contentOrNull.orEmpty()
                AuraSegmentedControl(
                    options = field.enumValues.map { v ->
                        AuraSegmentOption(v, v.replace('_', ' ').replaceFirstChar { it.uppercase() })
                    },
                    selected = cur,
                    enabled = !locked,
                    onSelect = { setEdit(JsonPrimitive(it)) },
                )
            }

            field.enumValues.isNotEmpty() -> {
                val cur = (effectiveValue as? JsonPrimitive)?.contentOrNull.orEmpty()
                var showPicker by remember(pointer) { mutableStateOf(false) }
                var search by remember(pointer) { mutableStateOf("") }
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(
                        cur.ifBlank { "Not set" },
                        style = TextStyle(fontFamily = mono, fontSize = 12.sp, color = c.ink),
                    )
                    AuraPillChip(
                        label = "Choose",
                        enabled = !locked,
                        onClick = { showPicker = true },
                    )
                }
                AuraModalBottomSheet(visible = showPicker, onDismiss = { showPicker = false }) {
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .verticalScroll(rememberScrollState())
                            .padding(horizontal = 18.dp, vertical = 14.dp),
                        verticalArrangement = Arrangement.spacedBy(10.dp),
                    ) {
                        Text("Select ${field.displayLabel}", style = MaterialTheme.typography.titleMedium, color = c.ink)
                        AuraTextField(
                            value = search,
                            onValueChange = { search = it },
                            placeholder = "Filter options…",
                        )
                        val q = search.trim().lowercase()
                        FlowRow(
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                            verticalArrangement = Arrangement.spacedBy(2.dp),
                        ) {
                            field.enumValues.filter { q.isEmpty() || it.lowercase().contains(q) }.forEach { opt ->
                                AuraPillChip(
                                    label = opt,
                                    selected = opt == cur,
                                    onClick = {
                                        setEdit(JsonPrimitive(opt))
                                        showPicker = false
                                    },
                                )
                            }
                        }
                    }
                }
            }

            field.widget == "usd_micros" -> {
                val curMicros = (effectiveValue as? JsonPrimitive)?.longOrNull
                var draft by remember(pointer, curMicros) { mutableStateOf(SchemaFormEngine.formatUsdMicros(curMicros)) }
                val minUsd = field.minimum?.let { "$" + SchemaFormEngine.formatUsdMicros(it.toLong()) }
                val maxUsd = field.maximum?.let { "$" + SchemaFormEngine.formatUsdMicros(it.toLong()) }
                val boundsLabel = listOfNotNull(minUsd, maxUsd).joinToString(" .. ")
                AuraTextField(
                    value = draft,
                    onValueChange = { next ->
                        draft = next.filter { it.isDigit() || it == '.' }
                        SchemaFormEngine.parseUsdMicros(draft)?.let { micros -> setEdit(JsonPrimitive(micros)) }
                    },
                    label = if (boundsLabel.isNotBlank()) "USD ($boundsLabel)" else "USD",
                    placeholder = "0.50",
                    enabled = !locked,
                )
            }

            field.widget == "duration" -> {
                val cur = (effectiveValue as? JsonPrimitive)?.contentOrNull.orEmpty()
                var draft by remember(pointer, cur) { mutableStateOf(cur) }
                val invalid = draft.isNotBlank() && !SchemaFormEngine.isValidGoDuration(draft)
                AuraTextField(
                    value = draft,
                    onValueChange = { next ->
                        draft = next
                        if (next.isBlank() || SchemaFormEngine.isValidGoDuration(next)) {
                            setEdit(JsonPrimitive(next.trim()))
                        }
                    },
                    label = if (invalid) "DURATION (INVALID GO SYNTAX)" else "DURATION",
                    placeholder = "24h",
                    isError = invalid,
                    enabled = !locked,
                )
                if (!locked) {
                    FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                        for (preset in listOf("5m", "30m", "6h", "24h", "168h")) {
                            AuraPillChip(
                                label = preset,
                                compact = true,
                                selected = draft.trim() == preset,
                                onClick = {
                                    draft = preset
                                    setEdit(JsonPrimitive(preset))
                                },
                            )
                        }
                    }
                }
            }

            field.widget == "byte_size" -> {
                val cur = (effectiveValue as? JsonPrimitive)?.contentOrNull.orEmpty()
                var draft by remember(pointer, cur) { mutableStateOf(cur) }
                val invalid = draft.isNotBlank() && !SchemaFormEngine.isValidByteSize(draft)
                AuraTextField(
                    value = draft,
                    onValueChange = { next ->
                        draft = next
                        if (next.isBlank() || SchemaFormEngine.isValidByteSize(next)) {
                            setEdit(JsonPrimitive(next.trim()))
                        }
                    },
                    label = if (invalid) "BYTE SIZE (e.g. 512 MiB)" else "BYTE SIZE",
                    placeholder = "512 MiB",
                    isError = invalid,
                    enabled = !locked,
                )
                if (!locked) {
                    FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                        for (preset in listOf("64 MiB", "256 MiB", "512 MiB", "2 GiB")) {
                            AuraPillChip(
                                label = preset,
                                compact = true,
                                selected = draft.trim().equals(preset, ignoreCase = true),
                                onClick = {
                                    draft = preset
                                    setEdit(JsonPrimitive(preset))
                                },
                            )
                        }
                    }
                }
            }

            field.widget == "model_route" -> {
                val cur = (effectiveValue as? JsonPrimitive)?.contentOrNull.orEmpty()
                FlowRow(
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                    verticalArrangement = Arrangement.spacedBy(2.dp),
                ) {
                    AuraPillChip(
                        label = "Default",
                        selected = cur.isBlank(),
                        enabled = !locked,
                        onClick = { setEdit(JsonPrimitive("")) },
                    )
                    modelRoutes.forEach { route ->
                        AuraPillChip(
                            label = route,
                            selected = cur == route,
                            enabled = !locked,
                            onClick = { setEdit(JsonPrimitive(route)) },
                        )
                    }
                }
            }

            field.widget == "broadcast_alias" -> {
                val cur = (effectiveValue as? JsonPrimitive)?.contentOrNull.orEmpty()
                var draft by remember(pointer, cur) { mutableStateOf(cur) }
                if (broadcastAliases.isNotEmpty()) {
                    FlowRow(
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                        verticalArrangement = Arrangement.spacedBy(2.dp),
                    ) {
                        AuraPillChip(
                            label = "Default",
                            selected = draft.isBlank(),
                            enabled = !locked,
                            onClick = {
                                draft = ""
                                setEdit(JsonPrimitive(""))
                            },
                        )
                        broadcastAliases.forEach { alias ->
                            AuraPillChip(
                                label = alias,
                                selected = draft == alias,
                                enabled = !locked,
                                onClick = {
                                    draft = alias
                                    setEdit(JsonPrimitive(alias))
                                },
                            )
                        }
                    }
                }
                AuraTextField(
                    value = draft,
                    onValueChange = { next ->
                        draft = next
                        setEdit(JsonPrimitive(next.trim()))
                    },
                    placeholder = "owner",
                    enabled = !locked,
                )
            }

            field.widget == "number" || field.type == "integer" || field.type == "number" -> {
                val isInt = field.type == "integer"
                val curStr = (effectiveValue as? JsonPrimitive)?.contentOrNull.orEmpty()
                var draft by remember(pointer, curStr) { mutableStateOf(curStr) }
                val rangeHint = buildString {
                    if (field.minimum != null) append("min ${if (isInt) field.minimum.toLong() else field.minimum}")
                    if (field.minimum != null && field.maximum != null) append(" · ")
                    if (field.maximum != null) append("max ${if (isInt) field.maximum.toLong() else field.maximum}")
                    if (field.unit.isNotBlank()) {
                        if (isNotEmpty()) append(" · ")
                        append(field.unit)
                    }
                }
                AuraTextField(
                    value = draft,
                    onValueChange = { next ->
                        draft = next.filter { it.isDigit() || it == '-' || (!isInt && it == '.') }
                        if (isInt) {
                            draft.toLongOrNull()?.let { setEdit(JsonPrimitive(it)) }
                        } else {
                            draft.toDoubleOrNull()?.let { setEdit(JsonPrimitive(it)) }
                        }
                    },
                    label = rangeHint.ifBlank { null },
                    placeholder = "0",
                    enabled = !locked,
                )
            }

            field.widget == "string_list" || (field.type == "array" && field.items?.type != "object" && field.items?.children.isNullOrEmpty()) -> {
                val currentItems = (effectiveValue as? JsonArray)
                    ?.mapNotNull { (it as? JsonPrimitive)?.contentOrNull }
                    .orEmpty()
                val enumChoices = field.items?.enumValues.orEmpty()
                if (enumChoices.isNotEmpty()) {
                    FlowRow(
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                        verticalArrangement = Arrangement.spacedBy(2.dp),
                    ) {
                        enumChoices.forEach { choice ->
                            val selected = choice in currentItems
                            AuraPillChip(
                                label = choice,
                                selected = selected,
                                enabled = !locked,
                                onClick = {
                                    val updated = if (selected) currentItems - choice else currentItems + choice
                                    setEdit(buildJsonArray { updated.forEach { add(JsonPrimitive(it)) } })
                                },
                            )
                        }
                    }
                } else {
                    var newItem by remember(pointer) { mutableStateOf("") }
                    if (currentItems.isNotEmpty()) {
                        FlowRow(
                            horizontalArrangement = Arrangement.spacedBy(6.dp),
                            verticalArrangement = Arrangement.spacedBy(2.dp),
                        ) {
                            currentItems.forEachIndexed { idx, item ->
                                AuraPillChip(
                                    label = item,
                                    compact = true,
                                    selected = true,
                                    trailingIcon = if (!locked) AuraIcons.Close else null,
                                    enabled = !locked,
                                    onClick = {
                                        val updated = currentItems.toMutableList().apply { removeAt(idx) }
                                        setEdit(buildJsonArray { updated.forEach { add(JsonPrimitive(it)) } })
                                    },
                                )
                            }
                        }
                    }
                    if (!locked) {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Box(modifier = Modifier.weight(1f)) {
                                AuraTextField(
                                    value = newItem,
                                    onValueChange = { newItem = it },
                                    placeholder = "Add item…",
                                )
                            }
                            AuraActionButton(
                                label = "Add",
                                dense = true,
                                enabled = newItem.isNotBlank(),
                                onClick = {
                                    val updated = currentItems + newItem.trim()
                                    newItem = ""
                                    setEdit(buildJsonArray { updated.forEach { add(JsonPrimitive(it)) } })
                                },
                            )
                        }
                    }
                }
            }

            field.widget == "object_list" || field.type == "array" -> {
                val arr = (effectiveValue as? JsonArray)?.toList().orEmpty()
                val itemSchema = field.items
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    arr.forEachIndexed { idx, elem ->
                        val obj = elem as? JsonObject ?: JsonObject(emptyMap())
                        var itemExpanded by remember(pointer, idx) { mutableStateOf(false) }
                        val itemSummary = (obj["name"] as? JsonPrimitive)?.contentOrNull
                            ?: (obj["id"] as? JsonPrimitive)?.contentOrNull
                            ?: (obj["host"] as? JsonPrimitive)?.contentOrNull
                            ?: "Item #${idx + 1}"
                        Column(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(AuraRadius.Sm))
                                .background(c.surface)
                                .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Sm))
                                .padding(10.dp),
                            verticalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .heightIn(min = 48.dp)
                                    .clickable(role = Role.Button) { itemExpanded = !itemExpanded },
                                horizontalArrangement = Arrangement.SpaceBetween,
                                verticalAlignment = Alignment.CenterVertically,
                            ) {
                                Text(
                                    itemSummary,
                                    style = TextStyle(fontFamily = mono, fontSize = 12.sp, fontWeight = FontWeight.Medium, color = c.ink),
                                    modifier = Modifier.weight(1f),
                                )
                                Row(verticalAlignment = Alignment.CenterVertically) {
                                    if (!locked) {
                                        IconButton(
                                            onClick = {
                                                val updated = arr.toMutableList().apply { removeAt(idx) }
                                                setEdit(JsonArray(updated))
                                            },
                                            modifier = Modifier.size(48.dp),
                                        ) {
                                            Icon(AuraIcons.Trash, contentDescription = "Remove item", tint = c.danger, modifier = Modifier.size(16.dp))
                                        }
                                    }
                                    Icon(
                                        if (itemExpanded) AuraIcons.ChevronUp else AuraIcons.ChevronDown,
                                        contentDescription = null,
                                        tint = c.ink3,
                                        modifier = Modifier.size(16.dp),
                                    )
                                }
                            }
                            if (itemExpanded && itemSchema != null && itemSchema.children.isNotEmpty()) {
                                itemSchema.children.forEach { propField ->
                                    val propVal = obj[propField.key]
                                    val curStr = (propVal as? JsonPrimitive)?.contentOrNull.orEmpty()
                                    var fieldDraft by remember(pointer, idx, propField.key, curStr) { mutableStateOf(curStr) }
                                    fun updateProp(newPropVal: JsonElement) {
                                        val nextObj = LinkedHashMap<String, JsonElement>(obj).apply {
                                            put(propField.key, newPropVal)
                                        }
                                        val nextArr = arr.toMutableList().apply { set(idx, JsonObject(nextObj)) }
                                        setEdit(JsonArray(nextArr))
                                    }
                                    if (propField.type == "boolean") {
                                        val checked = (propVal as? JsonPrimitive)?.booleanOrNull ?: false
                                        Row(
                                            modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp),
                                            horizontalArrangement = Arrangement.SpaceBetween,
                                            verticalAlignment = Alignment.CenterVertically,
                                        ) {
                                            Text(propField.displayLabel, style = MaterialTheme.typography.bodySmall, color = c.ink)
                                            Switch(checked = checked, enabled = !locked, onCheckedChange = { updateProp(JsonPrimitive(it)) })
                                        }
                                    } else if (propField.secretRef || propField.widget == "secret_ref") {
                                        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                                            Text(propField.displayLabel, style = MaterialTheme.typography.labelSmall, color = c.ink3)
                                            FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                                                secrets.forEach { s ->
                                                    val ref = "vault://${s.name}"
                                                    AuraPillChip(
                                                        label = s.name,
                                                        compact = true,
                                                        selected = curStr == ref,
                                                        enabled = !locked,
                                                        onClick = { updateProp(JsonPrimitive(ref)) },
                                                    )
                                                }
                                                if (!locked) {
                                                    AuraPillChip(
                                                        label = "+ Vault",
                                                        compact = true,
                                                        leadingIcon = AuraIcons.Plus,
                                                        onClick = onOpenAddSecret,
                                                    )
                                                }
                                            }
                                        }
                                    } else {
                                        AuraTextField(
                                            value = fieldDraft,
                                            onValueChange = { next ->
                                                fieldDraft = next
                                                val parsed: JsonElement = when (propField.type) {
                                                    "integer" -> next.toLongOrNull()?.let(::JsonPrimitive) ?: JsonPrimitive(0L)
                                                    "number" -> next.toDoubleOrNull()?.let(::JsonPrimitive) ?: JsonPrimitive(0.0)
                                                    else -> JsonPrimitive(next)
                                                }
                                                updateProp(parsed)
                                            },
                                            label = propField.displayLabel,
                                            enabled = !locked,
                                        )
                                    }
                                }
                            }
                        }
                    }
                    if (!locked) {
                        AuraActionButton(
                            label = "Add ${field.displayLabel} Entry",
                            leadingIcon = AuraIcons.Plus,
                            compact = true,
                            onClick = {
                                val template = itemSchema?.let { SchemaFormEngine.defaultElementFor(it) } ?: JsonObject(emptyMap())
                                setEdit(JsonArray(arr + template))
                            },
                        )
                    }
                }
            }

            field.widget == "kv_map" || (field.type == "object" && field.additionalProperties != null) -> {
                val mapObj = effectiveValue as? JsonObject ?: JsonObject(emptyMap())
                var newKey by remember(pointer) { mutableStateOf("") }
                var newVal by remember(pointer) { mutableStateOf("") }
                val valueSchema = field.additionalProperties
                Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    mapObj.entries.sortedBy { it.key }.forEach { (k, v) ->
                        if (v is JsonNull) return@forEach
                        val valText = when (v) {
                            is JsonPrimitive -> v.content
                            else -> AuraWireJson.encodeToString(JsonElement.serializer(), v)
                        }
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(AuraRadius.Sm))
                                .background(c.surface)
                                .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Sm))
                                .padding(horizontal = 10.dp, vertical = 6.dp),
                            horizontalArrangement = Arrangement.SpaceBetween,
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                Text(k, style = TextStyle(fontFamily = mono, fontSize = 12.sp, fontWeight = FontWeight.SemiBold, color = c.ink))
                                Text(valText, style = TextStyle(fontFamily = mono, fontSize = 11.sp, color = c.ink3), maxLines = 2, overflow = TextOverflow.Ellipsis)
                            }
                            if (!locked) {
                                IconButton(
                                    onClick = {
                                        pendingEdits["$pointer/$k"] = JsonNull
                                    },
                                    modifier = Modifier.size(48.dp),
                                ) {
                                    Icon(AuraIcons.Trash, contentDescription = "Remove $k", tint = c.danger, modifier = Modifier.size(16.dp))
                                }
                            }
                        }
                    }
                    if (!locked) {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Box(modifier = Modifier.weight(1f)) {
                                AuraTextField(
                                    value = newKey,
                                    onValueChange = { newKey = it.trim() },
                                    placeholder = "key",
                                )
                            }
                            Box(modifier = Modifier.weight(1f)) {
                                AuraTextField(
                                    value = newVal,
                                    onValueChange = { newVal = it },
                                    placeholder = "value",
                                )
                            }
                            AuraActionButton(
                                label = "Add",
                                dense = true,
                                enabled = newKey.isNotBlank(),
                                onClick = {
                                    val elem: JsonElement = when (valueSchema?.type) {
                                        "boolean" -> JsonPrimitive(newVal.trim().equals("true", ignoreCase = true))
                                        "integer" -> JsonPrimitive(newVal.trim().toLongOrNull() ?: 0L)
                                        "number" -> JsonPrimitive(newVal.trim().toDoubleOrNull() ?: 0.0)
                                        "object" -> valueSchema.let { SchemaFormEngine.defaultElementFor(it) }
                                        else -> JsonPrimitive(newVal.trim())
                                    }
                                    pendingEdits["$pointer/${newKey.trim()}"] = elem
                                    newKey = ""
                                    newVal = ""
                                },
                            )
                        }
                    }
                }
            }

            else -> {
                val cur = (effectiveValue as? JsonPrimitive)?.contentOrNull.orEmpty()
                var draft by remember(pointer, cur) { mutableStateOf(cur) }
                AuraTextField(
                    value = draft,
                    onValueChange = { next ->
                        draft = next
                        setEdit(JsonPrimitive(next))
                    },
                    placeholder = field.key,
                    enabled = !locked,
                )
            }
        }
    }
}

@Composable
private fun SchemaMetaBadge(text: String, accent: Color) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    Box(
        modifier = Modifier
            .clip(RoundedCornerShape(6.dp))
            .background(c.surface2)
            .padding(horizontal = 8.dp, vertical = 4.dp),
    ) {
        Text(text, style = TextStyle(fontFamily = mono, fontSize = 10.5.sp, color = accent))
    }
}
