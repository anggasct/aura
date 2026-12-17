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

    @Test
    fun extractsToolCallsToolResponsesAndFailureDetails() {
        val callEv = AuraWireJson.decodeFromString<TurnEvent>(
            """
            {
              "ID": "ev-call",
              "Sequence": 7,
              "Author": "Aura",
              "Kind": "turn.message",
              "Payload": {
                "content": {
                  "role": "model",
                  "parts": [
                    {"thought": true, "text": "thinking"},
                    {"functionCall": {"name": "aura_proactive_status"}}
                  ]
                }
              }
            }
            """.trimIndent(),
        )
        val respEv = AuraWireJson.decodeFromString<TurnEvent>(
            """
            {
              "ID": "ev-resp",
              "Sequence": 8,
              "Author": "user",
              "Kind": "turn.message",
              "Payload": {
                "content": {
                  "role": "user",
                  "parts": [
                    {"functionResponse": {"name": "aura_proactive_status", "response": {"ok": true}}}
                  ]
                }
              }
            }
            """.trimIndent(),
        )
        val failEv = AuraWireJson.decodeFromString<TurnEvent>(
            """
            {
              "ID": "ev-fail",
              "Sequence": 9,
              "Author": "system",
              "Kind": "turn.failed",
              "Payload": {"code": "deadline", "detail": "deadline exceeded"}
            }
            """.trimIndent(),
        )

        assertEquals("", TurnEventExtractor.extractText(callEv))
        assertEquals(listOf("aura_proactive_status"), TurnEventExtractor.extractToolCalls(callEv))
        assertEquals(listOf("aura_proactive_status"), TurnEventExtractor.extractToolResponses(respEv))
        assertTrue(TurnEventExtractor.isTurnFailed(failEv))
        assertEquals("deadline exceeded", TurnEventExtractor.extractFailureDetail(failEv))
    }
}
