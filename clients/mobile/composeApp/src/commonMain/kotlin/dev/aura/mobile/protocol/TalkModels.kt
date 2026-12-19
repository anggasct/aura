package dev.aura.mobile.protocol

import kotlinx.serialization.EncodeDefault
import kotlinx.serialization.ExperimentalSerializationApi
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

@Serializable
enum class TalkMode(val wireValue: String, val label: String) {
    @SerialName("auto")
    AUTO("auto", "Auto"),

    @SerialName("two_way")
    TWO_WAY("two_way", "Two-Way"),

    @SerialName("on_device")
    ON_DEVICE("on_device", "On-Device"),
    ;

    companion object {
        fun fromWire(raw: String?): TalkMode = when (raw?.trim()?.lowercase()) {
            "two_way" -> TWO_WAY
            "on_device" -> ON_DEVICE
            else -> AUTO
        }
    }
}

@Serializable
enum class TalkTtsMode(val wireValue: String, val label: String) {
    @SerialName("auto")
    AUTO("auto", "Auto"),

    @SerialName("server")
    SERVER("server", "Server"),

    @SerialName("device")
    DEVICE("device", "Device"),
    ;

    companion object {
        fun fromWire(raw: String?): TalkTtsMode = when (raw?.trim()?.lowercase()) {
            "server" -> SERVER
            "device" -> DEVICE
            else -> AUTO
        }
    }
}

@Serializable
enum class TalkBackend(val wireValue: String, val label: String) {
    @SerialName("server")
    SERVER("server", "Server"),

    @SerialName("device")
    DEVICE("device", "On-Device"),
    ;

    companion object {
        fun fromWire(raw: String?): TalkBackend = when (raw?.trim()?.lowercase()) {
            "server" -> SERVER
            else -> DEVICE
        }
    }
}

@Serializable
enum class TalkPhase(val wireValue: String) {
    @SerialName("standby")
    STANDBY("standby"),

    @SerialName("listening")
    LISTENING("listening"),

    @SerialName("thinking")
    THINKING("thinking"),

    @SerialName("working")
    WORKING("working"),

    @SerialName("speaking")
    SPEAKING("speaking"),

    @SerialName("muted")
    MUTED("muted"),

    @SerialName("ended")
    ENDED("ended"),
    ;

    companion object {
        fun fromWire(raw: String?): TalkPhase = when (raw?.trim()?.lowercase()) {
            "standby" -> STANDBY
            "listening" -> LISTENING
            "thinking" -> THINKING
            "working" -> WORKING
            "speaking" -> SPEAKING
            "muted" -> MUTED
            "ended" -> ENDED
            else -> LISTENING
        }
    }
}

enum class TalkBargeInAction(val wireValue: String) {
    INTERRUPT_SPEECH("interrupt_speech"),
    CANCEL_TURN("cancel_turn"),
}

@Serializable
data class TalkPreferences(
    val mode: TalkMode = TalkMode.AUTO,
    val ttsMode: TalkTtsMode = TalkTtsMode.AUTO,
    val language: String = "auto",
    val voice: String = "",
    val wakeWordEnabled: Boolean = false,
    val wakePhrase: String = "Hey Aura",
    val bargeInEnabled: Boolean = true,
    val visionEnabled: Boolean = false,
) {
    fun normalizedWakePhrase(): String = wakePhrase.trim().ifEmpty { "Hey Aura" }
}

@OptIn(ExperimentalSerializationApi::class)
@Serializable
data class TalkStartPayload(
    @SerialName("session_id")
    @EncodeDefault(EncodeDefault.Mode.ALWAYS)
    val sessionId: String,
    @SerialName("agent_id")
    @EncodeDefault(EncodeDefault.Mode.ALWAYS)
    val agentId: String = "main",
    @EncodeDefault(EncodeDefault.Mode.ALWAYS)
    val mode: String = TalkMode.AUTO.wireValue,
    @SerialName("tts_mode")
    @EncodeDefault(EncodeDefault.Mode.ALWAYS)
    val ttsMode: String = TalkTtsMode.AUTO.wireValue,
    @EncodeDefault(EncodeDefault.Mode.ALWAYS)
    val language: String = "auto",
    @EncodeDefault(EncodeDefault.Mode.ALWAYS)
    val voice: String = "",
    @SerialName("vision_enabled")
    val visionEnabled: Boolean = false,
    val adapter: String = "",
)

@OptIn(ExperimentalSerializationApi::class)
@Serializable
data class TalkUtterancePayload(
    @SerialName("talk_id")
    @EncodeDefault(EncodeDefault.Mode.ALWAYS)
    val talkId: String,
    @EncodeDefault(EncodeDefault.Mode.ALWAYS)
    val text: String,
    @EncodeDefault(EncodeDefault.Mode.ALWAYS)
    val language: String = "",
    @EncodeDefault(EncodeDefault.Mode.ALWAYS)
    val final: Boolean = true,
    @SerialName("delivery_mode")
    @EncodeDefault(EncodeDefault.Mode.ALWAYS)
    val deliveryMode: String = "steer",
)

@OptIn(ExperimentalSerializationApi::class)
@Serializable
data class TalkBargeInPayload(
    @SerialName("talk_id")
    @EncodeDefault(EncodeDefault.Mode.ALWAYS)
    val talkId: String,
    @SerialName("generation_id")
    @EncodeDefault(EncodeDefault.Mode.ALWAYS)
    val generationId: Long,
    @EncodeDefault(EncodeDefault.Mode.ALWAYS)
    val action: String = TalkBargeInAction.INTERRUPT_SPEECH.wireValue,
)

@OptIn(ExperimentalSerializationApi::class)
@Serializable
data class TalkEndPayload(
    @SerialName("talk_id")
    @EncodeDefault(EncodeDefault.Mode.ALWAYS)
    val talkId: String,
)

@OptIn(ExperimentalSerializationApi::class)
@Serializable
data class TalkWorkerCancelPayload(
    @SerialName("talk_id")
    @EncodeDefault(EncodeDefault.Mode.ALWAYS)
    val talkId: String,
    @SerialName("call_id")
    @EncodeDefault(EncodeDefault.Mode.ALWAYS)
    val callId: String,
)

@Serializable
data class TalkStartedPayload(
    @SerialName("talk_id") val talkId: String = "",
    @SerialName("session_id") val sessionId: String = "",
    val mode: String = TalkMode.ON_DEVICE.wireValue,
    @SerialName("effective_stt") val effectiveStt: String = TalkBackend.DEVICE.wireValue,
    @SerialName("effective_tts") val effectiveTts: String = TalkBackend.DEVICE.wireValue,
    @SerialName("generation_id") val generationId: Long = 1L,
    val adapter: String = "",
    @SerialName("vision_active") val visionActive: Boolean = false,
)

@Serializable
data class TalkWorkerStatusPayload(
    @SerialName("talk_id") val talkId: String = "",
    @SerialName("call_id") val callId: String = "",
    @SerialName("generation_id") val generationId: Long = 0L,
    @SerialName("tool_name") val toolName: String = "",
    val state: String = "running",
    val summary: String = "",
)

@Serializable
data class TalkTerminatedPayload(
    @SerialName("talk_id") val talkId: String = "",
    val reason: String = "",
    val message: String = "",
)

@Serializable
data class TalkStatePayload(
    @SerialName("talk_id") val talkId: String = "",
    val state: String = TalkPhase.LISTENING.wireValue,
    @SerialName("generation_id") val generationId: Long = 0L,
    @SerialName("active_tool") val activeTool: String = "",
    @SerialName("work_running") val workRunning: Boolean = false,
)

@Serializable
data class TalkTranscriptPayload(
    @SerialName("talk_id") val talkId: String = "",
    val role: String = "user",
    val text: String = "",
    val final: Boolean = true,
    @SerialName("generation_id") val generationId: Long = 0L,
)

@Serializable
data class TalkSpeakTextPayload(
    @SerialName("talk_id") val talkId: String = "",
    @SerialName("generation_id") val generationId: Long = 0L,
    val seq: Int = 0,
    val text: String = "",
    val final: Boolean = false,
)

@Serializable
data class TalkAudioEndPayload(
    @SerialName("talk_id") val talkId: String = "",
    @SerialName("generation_id") val generationId: Long = 0L,
)

@Serializable
data class TalkErrorPayload(
    @SerialName("talk_id") val talkId: String = "",
    val code: String = "",
    val message: String = "",
    val fallback: String = "",
)

// --- UI / State Models ---

data class TalkCaptionEntry(
    val id: String,
    val role: String, // "user" | "assistant" | "system"
    val text: String,
    val final: Boolean = true,
    val generationId: Long = 0L,
)

enum class TalkVisionSource {
    NONE,
    CAMERA_BACK,
    CAMERA_FRONT,
    SCREEN,
}

data class TalkWorkerEntry(
    val callId: String,
    val generationId: Long = 0L,
    val toolName: String,
    val state: String,
    val summary: String = "",
)

data class TalkSessionState(
    val active: Boolean = false,
    val talkId: String = "",
    val sessionId: String = "",
    val phase: TalkPhase = TalkPhase.ENDED,
    val requestedMode: TalkMode = TalkMode.AUTO,
    val negotiatedMode: TalkMode = TalkMode.ON_DEVICE,
    val effectiveStt: TalkBackend = TalkBackend.DEVICE,
    val effectiveTts: TalkBackend = TalkBackend.DEVICE,
    val generationId: Long = 0L,
    val activeTool: String = "",
    val workRunning: Boolean = false,
    val muted: Boolean = false,
    val standby: Boolean = false,
    val micRms: Float = 0f,
    val playbackRms: Float = 0f,
    val partialUserText: String = "",
    val partialAssistantText: String = "",
    val captions: List<TalkCaptionEntry> = emptyList(),
    val lastError: String? = null,
    val fallbackNotice: String? = null,
    val deviceSpeechAvailable: Boolean = true,
    val deviceTtsSpeaking: Boolean = false,
    val serverSpeechDone: Boolean = false,
    val pendingTtsUtterances: Int = 0,
    val micPermissionGranted: Boolean = true,
    val cameraPermissionGranted: Boolean = false,
    val visionCapabilityGranted: Boolean = false,
    val visionActive: Boolean = false,
    val visionSource: TalkVisionSource = TalkVisionSource.NONE,
    val visionTainted: Boolean = false,
    val activeWorkers: List<TalkWorkerEntry> = emptyList(),
    val terminatedReason: String? = null,
    val terminatedMessage: String? = null,
) {
    val isSpeaking: Boolean
        get() = phase == TalkPhase.SPEAKING || deviceTtsSpeaking

    val effectiveRms: Float
        get() = when {
            muted -> 0f
            isSpeaking -> maxOf(playbackRms, micRms * 0.35f)
            else -> micRms
        }

    val modePillLabel: String
        get() = when {
            standby -> "Standby"
            negotiatedMode == TalkMode.TWO_WAY -> "Two-Way"
            else -> "On-Device"
        }
}
