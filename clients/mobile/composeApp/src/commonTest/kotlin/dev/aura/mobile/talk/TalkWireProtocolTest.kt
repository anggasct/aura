package dev.aura.mobile.talk

import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.BinaryAudioFrame
import dev.aura.mobile.protocol.HubFrame
import dev.aura.mobile.protocol.TalkAudioEndPayload
import dev.aura.mobile.protocol.TalkBargeInAction
import dev.aura.mobile.protocol.TalkBargeInPayload
import dev.aura.mobile.protocol.TalkEndPayload
import dev.aura.mobile.protocol.TalkErrorPayload
import dev.aura.mobile.protocol.TalkSpeakTextPayload
import dev.aura.mobile.protocol.TalkStartPayload
import dev.aura.mobile.protocol.TalkStartedPayload
import dev.aura.mobile.protocol.TalkStatePayload
import dev.aura.mobile.protocol.TalkTranscriptPayload
import dev.aura.mobile.protocol.TalkUtterancePayload
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.jsonPrimitive
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

class TalkWireProtocolTest {

    @Test
    fun binaryAudioFrameConstantsMatchSharedWireContract() {
        assertEquals(0x10.toByte(), BinaryAudioFrame.TAG_IN)
        assertEquals(0x11.toByte(), BinaryAudioFrame.TAG_OUT)
        assertEquals(0x01.toByte(), BinaryAudioFrame.FLAG_GAP)
        assertEquals(0x02.toByte(), BinaryAudioFrame.FLAG_END_OF_UTTERANCE)
        assertEquals(1u.toUShort(), BinaryAudioFrame.CODEC_PCM16_16K_MONO)
    }

    @Test
    fun outboundTalkPayloadsAlwaysEncodeRequiredDefaults() {
        val startJson = AuraWireJson.encodeToJsonElement(
            TalkStartPayload.serializer(),
            TalkStartPayload(sessionId = "main/app/abc"),
        ) as JsonObject
        assertEquals("main/app/abc", startJson["session_id"]?.jsonPrimitive?.content)
        assertEquals("main", startJson["agent_id"]?.jsonPrimitive?.content)
        assertEquals("auto", startJson["mode"]?.jsonPrimitive?.content)
        assertEquals("auto", startJson["tts_mode"]?.jsonPrimitive?.content)
        assertEquals("auto", startJson["language"]?.jsonPrimitive?.content)
        assertTrue(startJson.containsKey("voice"))

        val uttJson = AuraWireJson.encodeToJsonElement(
            TalkUtterancePayload.serializer(),
            TalkUtterancePayload(talkId = "tk_1", text = "cek email"),
        ) as JsonObject
        assertEquals("tk_1", uttJson["talk_id"]?.jsonPrimitive?.content)
        assertEquals("cek email", uttJson["text"]?.jsonPrimitive?.content)
        assertEquals("true", uttJson["final"]?.jsonPrimitive?.content)
        assertEquals("steer", uttJson["delivery_mode"]?.jsonPrimitive?.content)

        val bargeJson = AuraWireJson.encodeToJsonElement(
            TalkBargeInPayload.serializer(),
            TalkBargeInPayload(talkId = "tk_1", generationId = 2L, action = TalkBargeInAction.INTERRUPT_SPEECH.wireValue),
        ) as JsonObject
        assertEquals("tk_1", bargeJson["talk_id"]?.jsonPrimitive?.content)
        assertEquals("2", bargeJson["generation_id"]?.jsonPrimitive?.content)
        assertEquals("interrupt_speech", bargeJson["action"]?.jsonPrimitive?.content)

        val endJson = AuraWireJson.encodeToJsonElement(
            TalkEndPayload.serializer(),
            TalkEndPayload(talkId = "tk_1"),
        ) as JsonObject
        assertEquals("tk_1", endJson["talk_id"]?.jsonPrimitive?.content)
    }

    @Test
    fun decodesAllInboundTalkHubFramesCleanly() {
        val startedFrame = AuraWireJson.decodeFromString<HubFrame>(
            """{"stream":"audio","type":"talk.started","payload":{"talk_id":"tk_42","session_id":"main/app/xyz","mode":"on_device","effective_stt":"device","effective_tts":"device","generation_id":1}}""",
        )
        val started = AuraWireJson.decodeFromJsonElement<TalkStartedPayload>(startedFrame.payload!!)
        assertEquals("tk_42", started.talkId)
        assertEquals("on_device", started.mode)
        assertEquals("device", started.effectiveStt)
        assertEquals("device", started.effectiveTts)
        assertEquals(1L, started.generationId)

        val stateFrame = AuraWireJson.decodeFromString<HubFrame>(
            """{"stream":"audio","type":"talk.state","payload":{"talk_id":"tk_42","state":"working","generation_id":2,"active_tool":"code_mode_run","work_running":true}}""",
        )
        val state = AuraWireJson.decodeFromJsonElement<TalkStatePayload>(stateFrame.payload!!)
        assertEquals("working", state.state)
        assertEquals(2L, state.generationId)
        assertEquals("code_mode_run", state.activeTool)
        assertTrue(state.workRunning)

        val transcriptFrame = AuraWireJson.decodeFromString<HubFrame>(
            """{"stream":"audio","type":"talk.transcript","payload":{"talk_id":"tk_42","role":"assistant","text":"Checking your inbox now.","final":true,"generation_id":2}}""",
        )
        val transcript = AuraWireJson.decodeFromJsonElement<TalkTranscriptPayload>(transcriptFrame.payload!!)
        assertEquals("assistant", transcript.role)
        assertEquals("Checking your inbox now.", transcript.text)
        assertTrue(transcript.final)

        val speakFrame = AuraWireJson.decodeFromString<HubFrame>(
            """{"stream":"audio","type":"talk.speak_text","payload":{"talk_id":"tk_42","generation_id":2,"seq":1,"text":"Hello there.","final":false}}""",
        )
        val speak = AuraWireJson.decodeFromJsonElement<TalkSpeakTextPayload>(speakFrame.payload!!)
        assertEquals(2L, speak.generationId)
        assertEquals(1, speak.seq)
        assertEquals("Hello there.", speak.text)

        val endAudioFrame = AuraWireJson.decodeFromString<HubFrame>(
            """{"stream":"audio","type":"talk.audio_end","payload":{"talk_id":"tk_42","generation_id":2}}""",
        )
        val audioEnd = AuraWireJson.decodeFromJsonElement<TalkAudioEndPayload>(endAudioFrame.payload!!)
        assertEquals(2L, audioEnd.generationId)

        val errFrame = AuraWireJson.decodeFromString<HubFrame>(
            """{"stream":"audio","type":"talk.error","payload":{"talk_id":"tk_42","code":"tts_unavailable","message":"No TTS key","fallback":"device_tts"}}""",
        )
        val err = AuraWireJson.decodeFromJsonElement<TalkErrorPayload>(errFrame.payload!!)
        assertEquals("tts_unavailable", err.code)
        assertEquals("device_tts", err.fallback)
    }
}
