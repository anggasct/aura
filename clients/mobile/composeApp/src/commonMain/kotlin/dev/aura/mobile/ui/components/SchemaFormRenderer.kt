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
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.Stable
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

    fun escapeJsonPointerToken(token: String): String =
        token.replace("~", "~0").replace("/", "~1")

    fun unescapeJsonPointerToken(token: String): String =
        token.replace("~1", "/").replace("~0", "~")

    fun appendPointerSegment(parentPointer: String, rawKey: String): String {
        val escaped = escapeJsonPointerToken(rawKey)
        return if (parentPointer == "/" || parentPointer.isEmpty()) {
            "/$escaped"
        } else {
            "${parentPointer.trimEnd('/')}/$escaped"
        }
    }

    fun resolveJsonPointer(root: JsonObject?, pointer: String): JsonElement? {
        if (root == null) return null
        val segments = pointer.trim().removePrefix("/").split('/').filter { it.isNotEmpty() }
        var cur: JsonElement = root
        for (rawSeg in segments) {
            val seg = unescapeJsonPointerToken(rawSeg)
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

    fun resolveEffectiveValue(
        configRoot: JsonObject?,
        pendingEdits: Map<String, JsonElement>,
        pointer: String,
    ): JsonElement? {
        val direct = pendingEdits[pointer]
        if (direct != null) return direct
        val normalized = pointer.trim().trimEnd('/')
        var slashIdx = normalized.lastIndexOf('/')
        while (slashIdx > 0) {
            val parentPtr = normalized.substring(0, slashIdx)
            val parentEdit = pendingEdits[parentPtr]
            if (parentEdit != null) {
                val suffix = normalized.substring(slashIdx)
                return when (parentEdit) {
                    is JsonNull -> JsonNull
                    is JsonObject -> resolveJsonPointer(parentEdit, suffix) ?: resolveJsonPointer(configRoot, pointer)
                    else -> null
                }
            }
            slashIdx = normalized.lastIndexOf('/', slashIdx - 1)
        }
        return resolveJsonPointer(configRoot, pointer)
    }

    fun overlayMapPendingEdits(
        baseMap: JsonObject,
        pointer: String,
        pendingEdits: Map<String, JsonElement>,
    ): JsonObject {
        val prefix = if (pointer == "/" || pointer.isEmpty()) "/" else "${pointer.trimEnd('/')}/"
        val merged = LinkedHashMap<String, JsonElement>(baseMap)
        for ((editPointer, editValue) in pendingEdits.entries.sortedBy { it.key }) {
            if (!editPointer.startsWith(prefix)) continue
            val rest = editPointer.removePrefix(prefix)
            if (rest.isEmpty()) continue
            val slashIdx = rest.indexOf('/')
            if (slashIdx < 0) {
                val rawKey = unescapeJsonPointerToken(rest)
                if (editValue is JsonNull) {
                    merged.remove(rawKey)
                } else {
                    merged[rawKey] = editValue
                }
            } else {
                val rawKey = unescapeJsonPointerToken(rest.substring(0, slashIdx))
                val subPointer = rest.substring(slashIdx)
                val existingChild = merged[rawKey] as? JsonObject ?: JsonObject(emptyMap())
                val subPatch = ConfigPatchBuilders.buildPointerLeafPatch(subPointer, editValue)
                merged[rawKey] = applyOverlayMergePatch(existingChild, subPatch)
            }
        }
        return JsonObject(merged)
    }

    fun pruneAppliedEdits(
        pendingEdits: MutableMap<String, JsonElement>,
        configRoot: JsonObject?,
    ) {
        if (pendingEdits.isEmpty() || configRoot == null) return
        val toRemove = ArrayList<String>()
        for ((pointer, editedVal) in pendingEdits) {
            val currentVal = resolveJsonPointer(configRoot, pointer)
            if ((currentVal == null && editedVal is JsonNull) || (currentVal != null && currentVal == editedVal)) {
                toRemove.add(pointer)
            }
        }
        for (pointer in toRemove) {
            pendingEdits.remove(pointer)
        }
    }

    private fun applyOverlayMergePatch(base: JsonObject, patch: JsonObject): JsonObject {
        val merged = LinkedHashMap<String, JsonElement>(base)
        for ((k, v) in patch) {
            if (v is JsonNull) {
                merged.remove(k)
            } else if (v is JsonObject) {
                val prev = merged[k] as? JsonObject ?: JsonObject(emptyMap())
                merged[k] = applyOverlayMergePatch(prev, v)
            } else {
                merged[k] = v
            }
        }
        return JsonObject(merged)
    }

    fun buildMinimalMergePatch(
        pointer: String,
        newValue: JsonElement,
        existingRoot: JsonObject? = null,
    ): JsonObject {
        val current = resolveJsonPointer(existingRoot, pointer)
        if ((current == null && newValue is JsonNull) || (current != null && current == newValue)) {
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
    val pendingEdits = remember(section.pointer) { mutableStateMapOf<String, JsonElement>() }
    var showRawPatch by remember(section.pointer) { mutableStateOf(false) }

    LaunchedEffect(configRoot) {
        SchemaFormEngine.pruneAppliedEdits(pendingEdits, configRoot)
    }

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

@Stable
private data class SchemaEditorContext(
    val configRoot: JsonObject?,
    val provenance: Map<String, ConfigProvenanceEntry>,
    val pendingEdits: MutableMap<String, JsonElement>,
    val secrets: List<VaultSecretMeta>,
    val modelRoutes: List<String>,
    val broadcastAliases: List<String>,
    val onOpenAddSecret: () -> Unit,
    val onOpenLegacyMigration: (() -> Unit)?,
)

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
    val ctx = SchemaEditorContext(
        configRoot = configRoot,
        provenance = provenance,
        pendingEdits = pendingEdits,
        secrets = secrets,
        modelRoutes = modelRoutes,
        broadcastAliases = broadcastAliases,
        onOpenAddSecret = onOpenAddSecret,
        onOpenLegacyMigration = onOpenLegacyMigration,
    )
    SchemaNodeEditorInternal(
        field = field,
        pointer = pointer,
        ctx = ctx,
        parentLocked = parentLocked,
        depth = depth,
    )
}

@Composable
private fun SchemaNodeEditorInternal(
    field: ConfigSchemaFieldMeta,
    pointer: String,
    ctx: SchemaEditorContext,
    parentLocked: Boolean,
    depth: Int,
) {
    val prov = ctx.provenance[pointer]
    val locked = parentLocked || field.isReadOnlyTier3 || prov?.locked == true
    val lockBadgeText = when {
        field.isReadOnlyTier3 -> "Tier 3 Bootstrap"
        prov?.locked == true && prov.source == "env" -> "Locked by ENV"
        prov?.locked == true && prov.source == "yaml" -> "Locked by YAML"
        prov?.locked == true -> "Locked (${prov.source})"
        else -> null
    }

    if (field.widget == "section" || (field.type == "object" && field.children.isNotEmpty())) {
        SchemaSectionGroupNode(
            field = field,
            pointer = pointer,
            ctx = ctx,
            locked = locked,
            lockBadgeText = lockBadgeText,
            depth = depth,
        )
        return
    }

    SchemaLeafFieldNode(
        field = field,
        pointer = pointer,
        ctx = ctx,
        locked = locked,
        lockBadgeText = lockBadgeText,
        depth = depth,
    )
}

@Composable
private fun SchemaSectionGroupNode(
    field: ConfigSchemaFieldMeta,
    pointer: String,
    ctx: SchemaEditorContext,
    locked: Boolean,
    lockBadgeText: String?,
    depth: Int,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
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
                SchemaNodeEditorInternal(
                    field = grandChild,
                    pointer = SchemaFormEngine.appendPointerSegment(pointer, grandChild.key),
                    ctx = ctx,
                    parentLocked = locked,
                    depth = depth + 1,
                )
            }
        }
    }
}

@Composable
private fun SchemaLeafFieldNode(
    field: ConfigSchemaFieldMeta,
    pointer: String,
    ctx: SchemaEditorContext,
    locked: Boolean,
    lockBadgeText: String?,
    depth: Int,
) {
    val c = LocalAuraColors.current
    val effectiveValue = SchemaFormEngine.resolveEffectiveValue(ctx.configRoot, ctx.pendingEdits, pointer)
    fun setEdit(value: JsonElement) {
        if (!locked) {
            ctx.pendingEdits[pointer] = value
        }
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

        if (field.widget == "kv_map" || (field.type == "object" && field.additionalProperties != null)) {
            SchemaKeyValueMapField(
                field = field,
                pointer = pointer,
                effectiveValue = effectiveValue,
                ctx = ctx,
                locked = locked,
                depth = depth,
            )
        } else {
            SchemaTypedValueEditor(
                field = field,
                pointer = pointer,
                effectiveValue = effectiveValue,
                ctx = ctx,
                locked = locked,
                onSetEdit = ::setEdit,
            )
        }
    }
}

@Composable
private fun SchemaTypedValueEditor(
    field: ConfigSchemaFieldMeta,
    pointer: String,
    effectiveValue: JsonElement?,
    ctx: SchemaEditorContext,
    locked: Boolean,
    onSetEdit: (JsonElement) -> Unit,
) {
    when {
        field.widget == "toggle" || field.type == "boolean" -> {
            SchemaBooleanField(
                effectiveValue = effectiveValue,
                locked = locked,
                onSetEdit = onSetEdit,
            )
        }

        field.widget == "secret_ref" || field.secretRef -> {
            SchemaSecretRefField(
                effectiveValue = effectiveValue,
                secrets = ctx.secrets,
                locked = locked,
                onSetEdit = onSetEdit,
                onOpenAddSecret = ctx.onOpenAddSecret,
                onOpenLegacyMigration = ctx.onOpenLegacyMigration,
            )
        }

        field.enumValues.isNotEmpty() && (field.widget == "segmented" || field.enumValues.size <= 4) -> {
            val cur = (effectiveValue as? JsonPrimitive)?.contentOrNull.orEmpty()
            AuraSegmentedControl(
                options = field.enumValues.map { v ->
                    AuraSegmentOption(v, v.replace('_', ' ').replaceFirstChar { it.uppercase() })
                },
                selected = cur,
                enabled = !locked,
                onSelect = { onSetEdit(JsonPrimitive(it)) },
            )
        }

        field.enumValues.isNotEmpty() -> {
            SchemaEnumSheetField(
                field = field,
                pointer = pointer,
                effectiveValue = effectiveValue,
                locked = locked,
                onSetEdit = onSetEdit,
            )
        }

        field.widget == "usd_micros" || field.widget == "duration" || field.widget == "byte_size" -> {
            SchemaFormattedTextField(
                field = field,
                pointer = pointer,
                effectiveValue = effectiveValue,
                locked = locked,
                onSetEdit = onSetEdit,
            )
        }

        field.widget == "model_route" || field.widget == "broadcast_alias" -> {
            SchemaRouteOrAliasField(
                field = field,
                pointer = pointer,
                effectiveValue = effectiveValue,
                modelRoutes = ctx.modelRoutes,
                broadcastAliases = ctx.broadcastAliases,
                locked = locked,
                onSetEdit = onSetEdit,
            )
        }

        field.widget == "number" || field.type == "integer" || field.type == "number" -> {
            SchemaNumberField(
                field = field,
                pointer = pointer,
                effectiveValue = effectiveValue,
                locked = locked,
                onSetEdit = onSetEdit,
            )
        }

        field.widget == "string_list" || (field.type == "array" && field.items?.type != "object" && field.items?.children.isNullOrEmpty()) -> {
            SchemaStringListField(
                field = field,
                pointer = pointer,
                effectiveValue = effectiveValue,
                locked = locked,
                onSetEdit = onSetEdit,
            )
        }

        field.widget == "object_list" || field.type == "array" -> {
            SchemaObjectListField(
                field = field,
                pointer = pointer,
                effectiveValue = effectiveValue,
                ctx = ctx,
                locked = locked,
                onSetEdit = onSetEdit,
            )
        }

        field.type == "object" && field.children.isNotEmpty() -> {
            SchemaInlineObjectField(
                field = field,
                pointer = pointer,
                effectiveValue = effectiveValue,
                ctx = ctx,
                locked = locked,
                onSetEdit = onSetEdit,
            )
        }

        field.type == "object" && field.additionalProperties != null -> {
            SchemaInlineMapField(
                field = field,
                pointer = pointer,
                effectiveValue = effectiveValue,
                ctx = ctx,
                locked = locked,
                onSetEdit = onSetEdit,
            )
        }

        else -> {
            val cur = (effectiveValue as? JsonPrimitive)?.contentOrNull.orEmpty()
            var draft by remember(pointer, cur) { mutableStateOf(cur) }
            AuraTextField(
                value = draft,
                onValueChange = { next ->
                    draft = next
                    onSetEdit(JsonPrimitive(next))
                },
                placeholder = field.key,
                enabled = !locked,
            )
        }
    }
}

@Composable
private fun SchemaBooleanField(
    effectiveValue: JsonElement?,
    locked: Boolean,
    onSetEdit: (JsonElement) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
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
            onCheckedChange = { onSetEdit(JsonPrimitive(it)) },
        )
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun SchemaSecretRefField(
    effectiveValue: JsonElement?,
    secrets: List<VaultSecretMeta>,
    locked: Boolean,
    onSetEdit: (JsonElement) -> Unit,
    onOpenAddSecret: () -> Unit,
    onOpenLegacyMigration: (() -> Unit)?,
) {
    val c = LocalAuraColors.current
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
            onClick = { onSetEdit(JsonPrimitive("")) },
        )
        secrets.forEach { secret ->
            val ref = "vault://${secret.name}"
            AuraPillChip(
                label = secret.name,
                selected = curRef == ref,
                enabled = !locked,
                onClick = { onSetEdit(JsonPrimitive(ref)) },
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

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun SchemaEnumSheetField(
    field: ConfigSchemaFieldMeta,
    pointer: String,
    effectiveValue: JsonElement?,
    locked: Boolean,
    onSetEdit: (JsonElement) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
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
                            onSetEdit(JsonPrimitive(opt))
                            showPicker = false
                        },
                    )
                }
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun SchemaFormattedTextField(
    field: ConfigSchemaFieldMeta,
    pointer: String,
    effectiveValue: JsonElement?,
    locked: Boolean,
    onSetEdit: (JsonElement) -> Unit,
) {
    when (field.widget) {
        "usd_micros" -> {
            val curMicros = (effectiveValue as? JsonPrimitive)?.longOrNull
            var draft by remember(pointer, curMicros) { mutableStateOf(SchemaFormEngine.formatUsdMicros(curMicros)) }
            val minUsd = field.minimum?.let { "$" + SchemaFormEngine.formatUsdMicros(it.toLong()) }
            val maxUsd = field.maximum?.let { "$" + SchemaFormEngine.formatUsdMicros(it.toLong()) }
            val boundsLabel = listOfNotNull(minUsd, maxUsd).joinToString(" .. ")
            AuraTextField(
                value = draft,
                onValueChange = { next ->
                    draft = next.filter { it.isDigit() || it == '.' }
                    SchemaFormEngine.parseUsdMicros(draft)?.let { micros -> onSetEdit(JsonPrimitive(micros)) }
                },
                label = if (boundsLabel.isNotBlank()) "USD ($boundsLabel)" else "USD",
                placeholder = "0.50",
                enabled = !locked,
            )
        }

        "duration" -> {
            val cur = (effectiveValue as? JsonPrimitive)?.contentOrNull.orEmpty()
            var draft by remember(pointer, cur) { mutableStateOf(cur) }
            val invalid = draft.isNotBlank() && !SchemaFormEngine.isValidGoDuration(draft)
            AuraTextField(
                value = draft,
                onValueChange = { next ->
                    draft = next
                    if (next.isBlank() || SchemaFormEngine.isValidGoDuration(next)) {
                        onSetEdit(JsonPrimitive(next.trim()))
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
                                onSetEdit(JsonPrimitive(preset))
                            },
                        )
                    }
                }
            }
        }

        else -> {
            val cur = (effectiveValue as? JsonPrimitive)?.contentOrNull.orEmpty()
            var draft by remember(pointer, cur) { mutableStateOf(cur) }
            val invalid = draft.isNotBlank() && !SchemaFormEngine.isValidByteSize(draft)
            AuraTextField(
                value = draft,
                onValueChange = { next ->
                    draft = next
                    if (next.isBlank() || SchemaFormEngine.isValidByteSize(next)) {
                        onSetEdit(JsonPrimitive(next.trim()))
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
                                onSetEdit(JsonPrimitive(preset))
                            },
                        )
                    }
                }
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun SchemaRouteOrAliasField(
    field: ConfigSchemaFieldMeta,
    pointer: String,
    effectiveValue: JsonElement?,
    modelRoutes: List<String>,
    broadcastAliases: List<String>,
    locked: Boolean,
    onSetEdit: (JsonElement) -> Unit,
) {
    if (field.widget == "model_route") {
        val cur = (effectiveValue as? JsonPrimitive)?.contentOrNull.orEmpty()
        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalArrangement = Arrangement.spacedBy(2.dp),
        ) {
            AuraPillChip(
                label = "Default",
                selected = cur.isBlank(),
                enabled = !locked,
                onClick = { onSetEdit(JsonPrimitive("")) },
            )
            modelRoutes.forEach { route ->
                AuraPillChip(
                    label = route,
                    selected = cur == route,
                    enabled = !locked,
                    onClick = { onSetEdit(JsonPrimitive(route)) },
                )
            }
        }
        return
    }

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
                    onSetEdit(JsonPrimitive(""))
                },
            )
            broadcastAliases.forEach { alias ->
                AuraPillChip(
                    label = alias,
                    selected = draft == alias,
                    enabled = !locked,
                    onClick = {
                        draft = alias
                        onSetEdit(JsonPrimitive(alias))
                    },
                )
            }
        }
    }
    AuraTextField(
        value = draft,
        onValueChange = { next ->
            draft = next
            onSetEdit(JsonPrimitive(next.trim()))
        },
        placeholder = "owner",
        enabled = !locked,
    )
}

@Composable
private fun SchemaNumberField(
    field: ConfigSchemaFieldMeta,
    pointer: String,
    effectiveValue: JsonElement?,
    locked: Boolean,
    onSetEdit: (JsonElement) -> Unit,
) {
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
                draft.toLongOrNull()?.let { onSetEdit(JsonPrimitive(it)) }
            } else {
                draft.toDoubleOrNull()?.let { onSetEdit(JsonPrimitive(it)) }
            }
        },
        label = rangeHint.ifBlank { null },
        placeholder = "0",
        enabled = !locked,
    )
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun SchemaStringListField(
    field: ConfigSchemaFieldMeta,
    pointer: String,
    effectiveValue: JsonElement?,
    locked: Boolean,
    onSetEdit: (JsonElement) -> Unit,
) {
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
                        onSetEdit(buildJsonArray { updated.forEach { add(JsonPrimitive(it)) } })
                    },
                )
            }
        }
        return
    }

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
                        onSetEdit(buildJsonArray { updated.forEach { add(JsonPrimitive(it)) } })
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
                    onSetEdit(buildJsonArray { updated.forEach { add(JsonPrimitive(it)) } })
                },
            )
        }
    }
}

@Composable
private fun SchemaObjectListField(
    field: ConfigSchemaFieldMeta,
    pointer: String,
    effectiveValue: JsonElement?,
    ctx: SchemaEditorContext,
    locked: Boolean,
    onSetEdit: (JsonElement) -> Unit,
) {
    val arr = (effectiveValue as? JsonArray)?.toList().orEmpty()
    val itemSchema = field.items
    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
        arr.forEachIndexed { idx, elem ->
            val obj = elem as? JsonObject ?: JsonObject(emptyMap())
            SchemaObjectListItemCard(
                pointer = pointer,
                index = idx,
                obj = obj,
                itemSchema = itemSchema,
                ctx = ctx,
                locked = locked,
                onUpdateItem = { updatedObj ->
                    val nextArr = arr.toMutableList().apply { set(idx, updatedObj) }
                    onSetEdit(JsonArray(nextArr))
                },
                onRemoveItem = {
                    val nextArr = arr.toMutableList().apply { removeAt(idx) }
                    onSetEdit(JsonArray(nextArr))
                },
            )
        }
        if (!locked) {
            AuraActionButton(
                label = "Add ${field.displayLabel} Entry",
                leadingIcon = AuraIcons.Plus,
                compact = true,
                onClick = {
                    val template = itemSchema?.let { SchemaFormEngine.defaultElementFor(it) } ?: JsonObject(emptyMap())
                    onSetEdit(JsonArray(arr + template))
                },
            )
        }
    }
}

@Composable
private fun SchemaObjectListItemCard(
    pointer: String,
    index: Int,
    obj: JsonObject,
    itemSchema: ConfigSchemaFieldMeta?,
    ctx: SchemaEditorContext,
    locked: Boolean,
    onUpdateItem: (JsonObject) -> Unit,
    onRemoveItem: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    var itemExpanded by remember(pointer, index) { mutableStateOf(false) }
    val itemSummary = (obj["name"] as? JsonPrimitive)?.contentOrNull
        ?: (obj["id"] as? JsonPrimitive)?.contentOrNull
        ?: (obj["host"] as? JsonPrimitive)?.contentOrNull
        ?: "Item #${index + 1}"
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
                        onClick = onRemoveItem,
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
                SchemaInlinePropertyEditor(
                    propField = propField,
                    propPointer = SchemaFormEngine.appendPointerSegment("$pointer/$index", propField.key),
                    propValue = obj[propField.key],
                    ctx = ctx,
                    locked = locked,
                    onUpdateProp = { newPropVal ->
                        val nextObj = LinkedHashMap<String, JsonElement>(obj).apply {
                            put(propField.key, newPropVal)
                        }
                        onUpdateItem(JsonObject(nextObj))
                    },
                )
            }
        }
    }
}

@Composable
private fun SchemaInlinePropertyEditor(
    propField: ConfigSchemaFieldMeta,
    propPointer: String,
    propValue: JsonElement?,
    ctx: SchemaEditorContext,
    locked: Boolean,
    onUpdateProp: (JsonElement) -> Unit,
) {
    val c = LocalAuraColors.current
    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        Text(propField.displayLabel, style = MaterialTheme.typography.labelSmall, color = c.ink3)
        SchemaTypedValueEditor(
            field = propField,
            pointer = propPointer,
            effectiveValue = propValue,
            ctx = ctx,
            locked = locked,
            onSetEdit = onUpdateProp,
        )
    }
}

@Composable
private fun SchemaInlineObjectField(
    field: ConfigSchemaFieldMeta,
    pointer: String,
    effectiveValue: JsonElement?,
    ctx: SchemaEditorContext,
    locked: Boolean,
    onSetEdit: (JsonElement) -> Unit,
) {
    val c = LocalAuraColors.current
    val obj = effectiveValue as? JsonObject ?: JsonObject(emptyMap())
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(AuraRadius.Sm))
            .background(c.bg)
            .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Sm))
            .padding(8.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        field.children.forEach { child ->
            SchemaInlinePropertyEditor(
                propField = child,
                propPointer = SchemaFormEngine.appendPointerSegment(pointer, child.key),
                propValue = obj[child.key],
                ctx = ctx,
                locked = locked,
                onUpdateProp = { nextChildVal ->
                    val nextObj = LinkedHashMap<String, JsonElement>(obj).apply {
                        put(child.key, nextChildVal)
                    }
                    onSetEdit(JsonObject(nextObj))
                },
            )
        }
    }
}

@Composable
private fun SchemaInlineMapField(
    field: ConfigSchemaFieldMeta,
    pointer: String,
    effectiveValue: JsonElement?,
    ctx: SchemaEditorContext,
    locked: Boolean,
    onSetEdit: (JsonElement) -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    val mapObj = effectiveValue as? JsonObject ?: JsonObject(emptyMap())
    val valueSchema = field.additionalProperties
    var newKey by remember(pointer) { mutableStateOf("") }
    var newVal by remember(pointer) { mutableStateOf("") }
    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
        mapObj.entries.sortedBy { it.key }.forEach { (k, v) ->
            if (v is JsonNull) return@forEach
            val entryPointer = SchemaFormEngine.appendPointerSegment(pointer, k)
            if (valueSchema != null && valueSchema.type == "object" && valueSchema.children.isNotEmpty()) {
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(AuraRadius.Sm))
                        .background(c.surface)
                        .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Sm))
                        .padding(8.dp),
                    verticalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Text(k, style = TextStyle(fontFamily = mono, fontSize = 12.sp, fontWeight = FontWeight.SemiBold, color = c.ink))
                        if (!locked) {
                            IconButton(
                                onClick = {
                                    val next = LinkedHashMap<String, JsonElement>(mapObj).apply { remove(k) }
                                    onSetEdit(JsonObject(next))
                                },
                                modifier = Modifier.size(48.dp),
                            ) {
                                Icon(AuraIcons.Trash, contentDescription = "Remove $k", tint = c.danger, modifier = Modifier.size(16.dp))
                            }
                        }
                    }
                    SchemaInlineObjectField(
                        field = valueSchema.copy(key = k, pointer = entryPointer, title = k, label = k),
                        pointer = entryPointer,
                        effectiveValue = v,
                        ctx = ctx,
                        locked = locked,
                        onSetEdit = { updatedEntry ->
                            val next = LinkedHashMap<String, JsonElement>(mapObj).apply { put(k, updatedEntry) }
                            onSetEdit(JsonObject(next))
                        },
                    )
                }
            } else {
                val valText = when (v) {
                    is JsonPrimitive -> v.content
                    else -> AuraWireJson.encodeToString(JsonElement.serializer(), v)
                }
                SchemaKeyValueScalarEntryRow(
                    keyLabel = k,
                    valueLabel = valText,
                    locked = locked,
                    onRemove = {
                        val next = LinkedHashMap<String, JsonElement>(mapObj).apply { remove(k) }
                        onSetEdit(JsonObject(next))
                    },
                )
            }
        }
        if (!locked) {
            SchemaKeyValueAddRow(
                newKey = newKey,
                newVal = newVal,
                valueIsObject = valueSchema?.type == "object",
                onKeyChange = { newKey = it.trim() },
                onValChange = { newVal = it },
                onAdd = {
                    val cleanKey = newKey.trim()
                    val elem = buildMapEntryElement(valueSchema, newVal)
                    val next = LinkedHashMap<String, JsonElement>(mapObj).apply { put(cleanKey, elem) }
                    onSetEdit(JsonObject(next))
                    newKey = ""
                    newVal = ""
                },
            )
        }
    }
}

@Composable
private fun SchemaKeyValueMapField(
    field: ConfigSchemaFieldMeta,
    pointer: String,
    effectiveValue: JsonElement?,
    ctx: SchemaEditorContext,
    locked: Boolean,
    depth: Int,
) {
    val baseMap = effectiveValue as? JsonObject ?: JsonObject(emptyMap())
    val displayedMap = SchemaFormEngine.overlayMapPendingEdits(baseMap, pointer, ctx.pendingEdits)
    var newKey by remember(pointer) { mutableStateOf("") }
    var newVal by remember(pointer) { mutableStateOf("") }
    val valueSchema = field.additionalProperties
    val objectValueSchema = valueSchema?.takeIf {
        it.type == "object" && (it.children.isNotEmpty() || it.additionalProperties != null)
    }
    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
        displayedMap.entries.sortedBy { it.key }.forEach { (k, v) ->
            if (v is JsonNull) return@forEach
            val entryPointer = SchemaFormEngine.appendPointerSegment(pointer, k)
            val removeEntry = {
                val nestedPrefix = "$entryPointer/"
                val staleKeys = ctx.pendingEdits.keys.filter { it == entryPointer || it.startsWith(nestedPrefix) }
                for (stale in staleKeys) {
                    ctx.pendingEdits.remove(stale)
                }
                if (baseMap.containsKey(k)) {
                    ctx.pendingEdits[entryPointer] = JsonNull
                }
            }
            if (objectValueSchema != null) {
                SchemaKeyValueObjectEntryCard(
                    keyLabel = k,
                    entryPointer = entryPointer,
                    valueSchema = objectValueSchema,
                    ctx = ctx,
                    locked = locked,
                    depth = depth + 1,
                    onRemove = removeEntry,
                )
            } else {
                val valText = when (v) {
                    is JsonPrimitive -> v.content
                    else -> AuraWireJson.encodeToString(JsonElement.serializer(), v)
                }
                SchemaKeyValueScalarEntryRow(
                    keyLabel = k,
                    valueLabel = valText,
                    locked = locked,
                    onRemove = removeEntry,
                )
            }
        }
        if (!locked) {
            SchemaKeyValueAddRow(
                newKey = newKey,
                newVal = newVal,
                valueIsObject = valueSchema?.type == "object",
                onKeyChange = { newKey = it.trim() },
                onValChange = { newVal = it },
                onAdd = {
                    val cleanKey = newKey.trim()
                    val entryPointer = SchemaFormEngine.appendPointerSegment(pointer, cleanKey)
                    val elem = buildMapEntryElement(valueSchema, newVal)
                    ctx.pendingEdits[entryPointer] = elem
                    newKey = ""
                    newVal = ""
                },
            )
        }
    }
}

@Composable
private fun SchemaKeyValueObjectEntryCard(
    keyLabel: String,
    entryPointer: String,
    valueSchema: ConfigSchemaFieldMeta,
    ctx: SchemaEditorContext,
    locked: Boolean,
    depth: Int,
    onRemove: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
    var expanded by remember(entryPointer) { mutableStateOf(false) }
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
                .clickable(role = Role.Button) { expanded = !expanded },
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                keyLabel,
                style = TextStyle(fontFamily = mono, fontSize = 12.sp, fontWeight = FontWeight.SemiBold, color = c.ink),
                modifier = Modifier.weight(1f),
            )
            Row(verticalAlignment = Alignment.CenterVertically) {
                if (!locked) {
                    IconButton(
                        onClick = onRemove,
                        modifier = Modifier.size(48.dp),
                    ) {
                        Icon(AuraIcons.Trash, contentDescription = "Remove $keyLabel", tint = c.danger, modifier = Modifier.size(16.dp))
                    }
                }
                Icon(
                    if (expanded) AuraIcons.ChevronUp else AuraIcons.ChevronDown,
                    contentDescription = null,
                    tint = c.ink3,
                    modifier = Modifier.size(16.dp),
                )
            }
        }
        if (expanded) {
            val childField = valueSchema.copy(
                key = keyLabel,
                pointer = entryPointer,
                title = keyLabel,
                label = keyLabel,
            )
            if (childField.children.isNotEmpty()) {
                childField.children.forEach { grandChild ->
                    SchemaNodeEditorInternal(
                        field = grandChild,
                        pointer = SchemaFormEngine.appendPointerSegment(entryPointer, grandChild.key),
                        ctx = ctx,
                        parentLocked = locked,
                        depth = depth + 1,
                    )
                }
            } else {
                SchemaNodeEditorInternal(
                    field = childField,
                    pointer = entryPointer,
                    ctx = ctx,
                    parentLocked = locked,
                    depth = depth + 1,
                )
            }
        }
    }
}

@Composable
private fun SchemaKeyValueScalarEntryRow(
    keyLabel: String,
    valueLabel: String,
    locked: Boolean,
    onRemove: () -> Unit,
) {
    val c = LocalAuraColors.current
    val mono = LocalAuraMonoFont.current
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
            Text(keyLabel, style = TextStyle(fontFamily = mono, fontSize = 12.sp, fontWeight = FontWeight.SemiBold, color = c.ink))
            Text(valueLabel, style = TextStyle(fontFamily = mono, fontSize = 11.sp, color = c.ink3), maxLines = 2, overflow = TextOverflow.Ellipsis)
        }
        if (!locked) {
            IconButton(
                onClick = onRemove,
                modifier = Modifier.size(48.dp),
            ) {
                Icon(AuraIcons.Trash, contentDescription = "Remove $keyLabel", tint = c.danger, modifier = Modifier.size(16.dp))
            }
        }
    }
}

@Composable
private fun SchemaKeyValueAddRow(
    newKey: String,
    newVal: String,
    valueIsObject: Boolean,
    onKeyChange: (String) -> Unit,
    onValChange: (String) -> Unit,
    onAdd: () -> Unit,
) {
    Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Box(modifier = Modifier.weight(1f)) {
            AuraTextField(
                value = newKey,
                onValueChange = onKeyChange,
                placeholder = "key",
            )
        }
        if (!valueIsObject) {
            Box(modifier = Modifier.weight(1f)) {
                AuraTextField(
                    value = newVal,
                    onValueChange = onValChange,
                    placeholder = "value",
                )
            }
        }
        AuraActionButton(
            label = "Add",
            dense = true,
            enabled = newKey.isNotBlank(),
            onClick = onAdd,
        )
    }
}

private fun buildMapEntryElement(valueSchema: ConfigSchemaFieldMeta?, rawVal: String): JsonElement = when (valueSchema?.type) {
    "boolean" -> JsonPrimitive(rawVal.trim().equals("true", ignoreCase = true))
    "integer" -> JsonPrimitive(rawVal.trim().toLongOrNull() ?: 0L)
    "number" -> JsonPrimitive(rawVal.trim().toDoubleOrNull() ?: 0.0)
    "object" -> SchemaFormEngine.defaultElementFor(valueSchema)
    else -> JsonPrimitive(rawVal.trim())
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
