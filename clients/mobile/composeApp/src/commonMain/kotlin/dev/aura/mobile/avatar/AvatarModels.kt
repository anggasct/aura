package dev.aura.mobile.avatar

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

@Serializable
enum class AvatarPresetId(val wireValue: String, val label: String) {
    @SerialName("obsidian_orb")
    OBSIDIAN_ORB("obsidian_orb", "Obsidian Orb"),

    @SerialName("cyan_prism")
    CYAN_PRISM("cyan_prism", "Cyan Prism"),

    @SerialName("tactical_halo")
    TACTICAL_HALO("tactical_halo", "Tactical Halo"),

    @SerialName("geometric_glyph")
    GEOMETRIC_GLYPH("geometric_glyph", "Geometric Glyph"),

    @SerialName("minimal_waveform")
    MINIMAL_WAVEFORM("minimal_waveform", "Minimal Waveform"),

    @SerialName("custom_stylized")
    CUSTOM_STYLIZED("custom_stylized", "Stylized"),

    @SerialName("none")
    NONE("none", "Off"),
    ;

    companion object {
        fun fromWire(raw: String?): AvatarPresetId = entries.firstOrNull {
            it.wireValue.equals(raw?.trim(), ignoreCase = true)
        } ?: OBSIDIAN_ORB
    }
}

@Serializable
enum class AvatarDisplayScope(val wireValue: String, val label: String) {
    @SerialName("off")
    OFF("off", "Off"),

    @SerialName("talk_only")
    TALK_ONLY("talk_only", "Talk Only"),

    @SerialName("talk_and_home")
    TALK_AND_HOME("talk_and_home", "Talk & Home"),
    ;

    companion object {
        fun fromWire(raw: String?): AvatarDisplayScope = entries.firstOrNull {
            it.wireValue.equals(raw?.trim(), ignoreCase = true)
        } ?: TALK_AND_HOME
    }
}

@Serializable
enum class AvatarRenderQuality(val wireValue: String, val label: String) {
    @SerialName("auto")
    AUTO("auto", "Auto"),

    @SerialName("standard")
    STANDARD("standard", "Standard"),

    @SerialName("minimal")
    MINIMAL("minimal", "Minimal"),
    ;

    companion object {
        fun fromWire(raw: String?): AvatarRenderQuality = entries.firstOrNull {
            it.wireValue.equals(raw?.trim(), ignoreCase = true)
        } ?: AUTO
    }
}

@Serializable
enum class AvatarAccentToken(val wireValue: String, val label: String, val coreHex: Long, val shellHex: Long, val rimHex: Long) {
    @SerialName("electric_cyan")
    ELECTRIC_CYAN("electric_cyan", "Electric Cyan", 0xFF22D3EE, 0xFF0A0A0B, 0xFF38BDF8),

    @SerialName("obsidian_silver")
    OBSIDIAN_SILVER("obsidian_silver", "Obsidian Silver", 0xFFE2E8F0, 0xFF0A0A0B, 0xFF94A3B8),

    @SerialName("emerald_pulse")
    EMERALD_PULSE("emerald_pulse", "Emerald Pulse", 0xFF34D399, 0xFF09110E, 0xFF10B981),

    @SerialName("amber_signal")
    AMBER_SIGNAL("amber_signal", "Amber Signal", 0xFFFBBF24, 0xFF120E08, 0xFFF59E0B),

    @SerialName("violet_prism")
    VIOLET_PRISM("violet_prism", "Violet Prism", 0xFFA78BFA, 0xFF0E0A14, 0xFF8B5CF6),
    ;

    companion object {
        fun fromWire(raw: String?): AvatarAccentToken = entries.firstOrNull {
            it.wireValue.equals(raw?.trim(), ignoreCase = true)
        } ?: ELECTRIC_CYAN
    }
}

@Serializable
enum class AvatarCognitiveState(val wireValue: String, val label: String, val priority: Int) {
    @SerialName("error")
    ERROR("error", "Attention Needed", 7),

    @SerialName("awaiting_approval")
    AWAITING_APPROVAL("awaiting_approval", "Awaiting Approval", 6),

    @SerialName("speaking")
    SPEAKING("speaking", "Speaking", 5),

    @SerialName("listening")
    LISTENING("listening", "Listening", 4),

    @SerialName("thinking")
    THINKING("thinking", "Thinking", 3),

    @SerialName("working_in_background")
    WORKING_IN_BACKGROUND("working_in_background", "Working", 2),

    @SerialName("idle")
    IDLE("idle", "Ready", 1),
    ;

    companion object {
        fun fromWire(raw: String?): AvatarCognitiveState = entries.firstOrNull {
            it.wireValue.equals(raw?.trim(), ignoreCase = true)
        } ?: IDLE
    }
}

@Serializable
enum class AvatarViseme(val wireValue: String) {
    @SerialName("sil")
    SIL("sil"),

    @SerialName("AA")
    AA("AA"),

    @SerialName("EE")
    EE("EE"),

    @SerialName("OO")
    OO("OO"),

    @SerialName("FF")
    FF("FF"),

    @SerialName("TH")
    TH("TH"),
    ;

    companion object {
        fun fromWire(raw: String?): AvatarViseme = entries.firstOrNull {
            it.wireValue.equals(raw?.trim(), ignoreCase = true)
        } ?: SIL
    }
}

@Serializable
enum class AvatarProsody(val wireValue: String) {
    @SerialName("neutral")
    NEUTRAL("neutral"),

    @SerialName("warm")
    WARM("warm"),

    @SerialName("focused")
    FOCUSED("focused"),

    @SerialName("alert")
    ALERT("alert"),
    ;

    companion object {
        fun fromWire(raw: String?): AvatarProsody = entries.firstOrNull {
            it.wireValue.equals(raw?.trim(), ignoreCase = true)
        } ?: NEUTRAL
    }
}

enum class AvatarRenderTier {
    FULL_SHADER_60FPS,
    VECTOR_30FPS,
    MINIMAL_STATIC,
    OFF,
}

enum class AvatarSurface {
    TALK,
    HOME,
}

enum class ThermalState {
    NOMINAL,
    LIGHT,
    MODERATE,
    SEVERE,
}

@Serializable
data class AvatarPalette(
    val core: String = "#22D3EE",
    val shell: String = "#0A0A0B",
    val rim: String = "#38BDF8",
)

@Serializable
data class AvatarRigManifest(
    val schema: String = "avatar_rig.v1",
    val geometry: String = "obsidian_orb",
    val palette: AvatarPalette = AvatarPalette(),
    @SerialName("motion_scale")
    val motionScale: Float = 1.0f,
    @SerialName("viseme_gain")
    val visemeGain: Float = 1.0f,
)

@Serializable
data class AvatarProfile(
    @SerialName("agent_id")
    val agentId: String = "main",
    @SerialName("preset_id")
    val presetId: AvatarPresetId = AvatarPresetId.OBSIDIAN_ORB,
    @SerialName("display_scope")
    val displayScope: AvatarDisplayScope = AvatarDisplayScope.TALK_AND_HOME,
    @SerialName("render_quality")
    val renderQuality: AvatarRenderQuality = AvatarRenderQuality.AUTO,
    @SerialName("accent_token")
    val accentToken: AvatarAccentToken = AvatarAccentToken.ELECTRIC_CYAN,
    @SerialName("likeness_class")
    val likenessClass: String = "synthetic_ai",
    @SerialName("consent_id")
    val consentId: String = "",
    @SerialName("rig_manifest")
    val rigManifest: AvatarRigManifest = AvatarRigManifest(),
    val version: Long = 1L,
    @SerialName("updated_at")
    val updatedAt: String = "",
)

@Serializable
data class AvatarVisemeFrame(
    @SerialName("talk_id")
    val talkId: String = "",
    @SerialName("agent_id")
    val agentId: String = "main",
    @SerialName("generation_id")
    val generationId: Long = 0L,
    @SerialName("audio_offset_ms")
    val audioOffsetMs: Long = 0L,
    val rms: Float = 0f,
    val viseme: AvatarViseme = AvatarViseme.SIL,
    val prosody: AvatarProsody = AvatarProsody.NEUTRAL,
)

@Serializable
data class AvatarStateFrame(
    @SerialName("agent_id")
    val agentId: String = "main",
    @SerialName("session_id")
    val sessionId: String = "",
    val state: AvatarCognitiveState = AvatarCognitiveState.IDLE,
    @SerialName("generation_id")
    val generationId: Long = 0L,
    val detail: String = "",
)

data class AvatarVisemeWeights(
    val rms: Float = 0f,
    val openJaw: Float = 0f,
    val vowelSpread: Float = 0f,
    val roundedLip: Float = 0f,
    val fricative: Float = 0f,
    val dominant: AvatarViseme = AvatarViseme.SIL,
)
