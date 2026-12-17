package dev.aura.mobile

import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.TurnEvent
import dev.aura.mobile.protocol.TurnEventExtractor
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class TurnEventExtractorTest {
    @Test
    fun extractsNestedAdkEventTextWithoutThrowingOnObjectContent() {
        val userRaw = """
            {
              "ID": "appturn_1-ev-2",
              "SessionID": "main/app/g2oysiql6jjlcphebaksqfofbe",
              "Sequence": 3,
              "Author": "user",
              "Kind": "turn.message",
              "Payload": {
                "content": {
                  "role": "user",
                  "parts": [{"text": "helo"}]
                },
                "actions": {"artifactDelta": {}, "stateDelta": {}}
              }
            }
        """.trimIndent()
        val modelRaw = """
            {
              "ID": "appturn_1-ev-3",
              "SessionID": "main/app/g2oysiql6jjlcphebaksqfofbe",
              "Sequence": 4,
              "Author": "Aura",
              "Kind": "turn.message",
              "Payload": {
                "content": {
                  "role": "model",
                  "parts": [{"text": "Helo! Ada yang bisa aku bantu?"}]
                },
                "finishReason": "STOP"
              }
            }
        """.trimIndent()

        val userEv = AuraWireJson.decodeFromString<TurnEvent>(userRaw)
        val modelEv = AuraWireJson.decodeFromString<TurnEvent>(modelRaw)

        assertTrue(TurnEventExtractor.isUser(userEv))
        assertEquals("helo", TurnEventExtractor.extractText(userEv))

        assertFalse(TurnEventExtractor.isUser(modelEv))
        assertEquals("Helo! Ada yang bisa aku bantu?", TurnEventExtractor.extractText(modelEv))
    }

    @Test
    fun skipsFunctionOnlyAndInternalEventsSafely() {
        val toolResp = AuraWireJson.decodeFromString<TurnEvent>(
            """
            {
              "ID": "ev-tool",
              "Sequence": 2,
              "Author": "Aura",
              "Kind": "turn.message",
              "Payload": {
                "content": {
                  "parts": [{"functionResponse": {"id": "call_1", "name": "web_fetch", "response": {"ok": true}}}]
                }
              }
            }
            """.trimIndent(),
        )
        val accepted = AuraWireJson.decodeFromString<TurnEvent>(
            """
            {
              "ID": "turn_1",
              "Sequence": 1,
              "Author": "local-owner",
              "Kind": "turn.accepted",
              "Payload": {"origin": "app", "agent_id": "main"}
            }
            """.trimIndent(),
        )
        val failed = AuraWireJson.decodeFromString<TurnEvent>(
            """
            {
              "ID": "turn_fail",
              "Sequence": 5,
              "Author": "local-owner",
              "Kind": "turn.failed",
              "Payload": {"code": "turn_deadline_exceeded", "detail": "turn deadline elapsed"}
            }
            """.trimIndent(),
        )

        assertEquals("", TurnEventExtractor.extractText(toolResp))
        assertEquals("", TurnEventExtractor.extractText(accepted))
        assertEquals("Turn failed: turn deadline elapsed", TurnEventExtractor.extractText(failed))
    }

    @Test
    fun extractsNestedContentImageArtifactsAndFlatFallbacks() {
        val imgEv = AuraWireJson.decodeFromString<TurnEvent>(
            """
            {
              "ID": "ev-img",
              "Sequence": 6,
              "Author": "user",
              "Kind": "turn.message",
              "Payload": {
                "content": {
                  "role": "user",
                  "parts": [
                    {"text": "check this"},
                    {"image": {"artifact_id": "art_123"}}
                  ]
                }
              }
            }
            """.trimIndent(),
        )
        assertEquals("check this", TurnEventExtractor.extractText(imgEv))
        assertEquals(listOf("art_123"), TurnEventExtractor.extractImageArtifactIds(imgEv))
    }
}
