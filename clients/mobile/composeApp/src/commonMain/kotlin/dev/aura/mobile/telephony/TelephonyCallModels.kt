package dev.aura.mobile.telephony

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

@Serializable
data class IncomingCallPayload(
    @SerialName("call_id") val callId: String,
    @SerialName("call_token") val callToken: String,
    @SerialName("caller_label") val callerLabel: String = "Aura",
    val reason: String = "",
    val urgent: Boolean = false,
    @SerialName("expires_at") val expiresAt: String = "",
)

@Serializable
data class TelephonyStatePayload(
    @SerialName("call_id") val callId: String,
    val direction: String,
    val transport: String,
    val state: String,
    @SerialName("duration_sec") val durationSec: Int = 0,
    @SerialName("disclosure_played") val disclosurePlayed: Boolean = false,
    @SerialName("recording_active") val recordingActive: Boolean = false,
)

@Serializable
data class TelephonyTranscriptPayload(
    @SerialName("call_id") val callId: String,
    val seq: Int,
    val speaker: String,
    val text: String,
    val tainted: Boolean = false,
)

@Serializable
data class TelephonyFollowUp(
    val kind: String,
    val title: String,
    val details: String,
)

@Serializable
data class TelephonyEndedPayload(
    @SerialName("call_id") val callId: String,
    @SerialName("termination_reason") val terminationReason: String = "",
    @SerialName("duration_sec") val durationSec: Int = 0,
    @SerialName("cost_usd") val costUsd: Double = 0.0,
    val summary: String = "",
    val followups: List<TelephonyFollowUp> = emptyList(),
)

data class TelephonyCallUiState(
    val callId: String = "",
    val direction: String = "",
    val transport: String = "",
    val state: String = "",
    val calleeName: String = "",
    val calleeNumberE164: String = "",
    val durationSec: Int = 0,
    val disclosurePlayed: Boolean = false,
    val recordingActive: Boolean = false,
    val listeningLive: Boolean = false,
    val takenOver: Boolean = false,
    val transcript: List<TelephonyTranscriptPayload> = emptyList(),
    val summary: String = "",
    val followUps: List<TelephonyFollowUp> = emptyList(),
)

object TelephonyFrameTypes {
    const val STREAM_AUDIO = "audio"
    const val RINGING = "telephony.ringing"
    const val STATE = "telephony.state"
    const val TRANSCRIPT = "telephony.transcript"
    const val ENDED = "telephony.ended"
    const val ANSWER = "telephony.answer"
    const val DECLINE = "telephony.decline"
    const val LISTEN = "telephony.listen"
    const val TAKEOVER = "telephony.takeover"
    const val HANGUP = "telephony.hangup"
}
