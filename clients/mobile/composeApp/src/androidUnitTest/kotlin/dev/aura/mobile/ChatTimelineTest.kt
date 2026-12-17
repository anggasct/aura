package dev.aura.mobile

import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.TurnEvent
import dev.aura.mobile.protocol.TurnEventExtractor
import dev.aura.mobile.ui.state.AssistantSegment
import dev.aura.mobile.ui.state.ChatTimelineItem
import dev.aura.mobile.ui.state.CompletedToolCall
import dev.aura.mobile.ui.state.buildChatTimeline
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertIs
import kotlin.test.assertTrue

class ChatTimelineTest {

    private fun decodeEvent(raw: String): TurnEvent = AuraWireJson.decodeFromString(raw)

    @Test
    fun nonChatAndSystemEventsProduceZeroEmptyTimelineItems() {
        val events = listOf(
            decodeEvent("""{"ID":"e1","SessionID":"s1","Sequence":1,"Author":"owner","Kind":"turn.accepted","Payload":{"origin":"app"}}"""),
            decodeEvent("""{"ID":"e2","SessionID":"s1","Sequence":2,"Author":"user","Kind":"turn.message","Payload":{"content":{"role":"user","parts":[{"text":"Halo Aura"}]}}}"""),
            decodeEvent("""{"ID":"e3","SessionID":"s1","Sequence":3,"Author":"system","Kind":"kb.retrieved.v1","Payload":{"hits":3}}"""),
            decodeEvent("""{"ID":"e4","SessionID":"s1","Sequence":4,"Author":"system","Kind":"context.summary.v1","Payload":{"tokens":500}}"""),
            decodeEvent("""{"ID":"e5","SessionID":"s1","Sequence":5,"Author":"system","Kind":"session.tainted.v1","Payload":{"source":"web"}}"""),
            decodeEvent("""{"ID":"e6","SessionID":"s1","Sequence":6,"Author":"system","Kind":"todo.updated","Payload":{"items":[]}}"""),
            decodeEvent("""{"ID":"e7","SessionID":"s1","Sequence":7,"Author":"system","Kind":"health.transition","Payload":{"state":"ok"}}"""),
            decodeEvent("""{"ID":"e8","SessionID":"s1","Sequence":8,"Author":"Aura","Kind":"turn.message","Payload":{"content":{"role":"model","parts":[{"thought":true,"text":"internal chain of thought"}]}}}"""),
            decodeEvent("""{"ID":"e9","SessionID":"s1","Sequence":9,"Author":"Aura","Kind":"turn.message","Payload":{"content":{"role":"model","parts":[{"text":"Halo! Ada yang bisa dibantu?"}]}}}"""),
            decodeEvent("""{"ID":"e10","SessionID":"s1","Sequence":10,"Author":"owner","Kind":"turn.completed","Payload":{"status":"ok"}}"""),
        )

        val timeline = buildChatTimeline(events)
        assertEquals(2, timeline.size)

        val user = assertIs<ChatTimelineItem.UserMessage>(timeline[0])
        assertEquals("Halo Aura", user.text)

        val assistant = assertIs<ChatTimelineItem.AssistantTurn>(timeline[1])
        assertEquals(1, assistant.segments.size)
        val textSeg = assertIs<AssistantSegment.Text>(assistant.segments[0])
        assertEquals("Halo! Ada yang bisa dibantu?", textSeg.markdown)
        assertEquals(false, textSeg.isPrelude)
        assertEquals("Halo! Ada yang bisa dibantu?", assistant.copyableText)
        assertEquals("Halo Aura", assistant.retryPrompt)
    }

    @Test
    fun multiStepAssistantTurnGroupsPreludeToolCallsResponsesAndFinalAnswerIntoOneTurn() {
        val events = listOf(
            decodeEvent("""{"ID":"u1","SessionID":"s1","Sequence":1,"Author":"user","Kind":"turn.message","Payload":{"content":{"role":"user","parts":[{"text":"Cek status proaktif dan jadwal"}]}}}"""),
            decodeEvent("""{"ID":"a1","SessionID":"s1","Sequence":2,"Author":"Aura","Kind":"turn.message","Payload":{"content":{"role":"model","parts":[{"text":"Sebentar, aku cek dulu..."},{"functionCall":{"name":"aura_proactive_status"}},{"functionCall":{"name":"memory_search"}}]}}}"""),
            decodeEvent("""{"ID":"r1","SessionID":"s1","Sequence":3,"Author":"user","Kind":"turn.message","Payload":{"content":{"role":"user","parts":[{"functionResponse":{"name":"aura_proactive_status","response":{"ok":true}}},{"functionResponse":{"name":"memory_search","response":{"ok":true}}}]}}}"""),
            decodeEvent("""{"ID":"a2","SessionID":"s1","Sequence":4,"Author":"Aura","Kind":"turn.message","Payload":{"content":{"role":"model","parts":[{"functionCall":{"name":"memory_search"}}]}}}"""),
            decodeEvent("""{"ID":"r2","SessionID":"s1","Sequence":5,"Author":"user","Kind":"turn.message","Payload":{"content":{"role":"user","parts":[{"functionResponse":{"name":"memory_search","response":{"ok":true}}}]}}}"""),
            decodeEvent("""{"ID":"a3","SessionID":"s1","Sequence":6,"Author":"Aura","Kind":"turn.message","Payload":{"content":{"role":"model","parts":[{"text":"Semua aman. Jadwal hari ini kosong."}]}}}"""),
            decodeEvent("""{"ID":"c1","SessionID":"s1","Sequence":7,"Author":"owner","Kind":"turn.completed","Payload":{}}"""),
        )

        val timeline = buildChatTimeline(events)
        assertEquals(2, timeline.size)

        val user = assertIs<ChatTimelineItem.UserMessage>(timeline[0])
        assertEquals("Cek status proaktif dan jadwal", user.text)

        val turn = assertIs<ChatTimelineItem.AssistantTurn>(timeline[1])
        assertEquals(3, turn.segments.size)

        val prelude = assertIs<AssistantSegment.Text>(turn.segments[0])
        assertEquals("Sebentar, aku cek dulu...", prelude.markdown)
        assertTrue(prelude.isPrelude)

        val tools = assertIs<AssistantSegment.ToolsSummary>(turn.segments[1])
        assertEquals(3, tools.totalCalls)
        assertEquals(
            listOf(
                CompletedToolCall("proactive_status", 1),
                CompletedToolCall("memory_search", 2),
            ),
            tools.tools,
        )

        val finalAnswer = assertIs<AssistantSegment.Text>(turn.segments[2])
        assertEquals("Semua aman. Jadwal hari ini kosong.", finalAnswer.markdown)
        assertEquals(false, finalAnswer.isPrelude)

        assertEquals("Semua aman. Jadwal hari ini kosong.", turn.copyableText)
        assertEquals("Cek status proaktif dan jadwal", turn.retryPrompt)
    }

    @Test
    fun thoughtPartsAreExcludedFromExtractedTextAndTimeline() {
        val event = decodeEvent(
            """
            {
              "ID": "th1",
              "SessionID": "s1",
              "Sequence": 1,
              "Author": "Aura",
              "Kind": "turn.message",
              "Payload": {
                "content": {
                  "role": "model",
                  "parts": [
                    {"thought": true, "text": "Secret reasoning step 1"},
                    {"text": "Visible final response"},
                    {"thought": true, "text": "Secret reasoning step 2"}
                  ]
                }
              }
            }
            """.trimIndent(),
        )

        assertEquals("Visible final response", TurnEventExtractor.extractText(event))

        val timeline = buildChatTimeline(listOf(event))
        assertEquals(1, timeline.size)
        val turn = assertIs<ChatTimelineItem.AssistantTurn>(timeline[0])
        assertEquals("Visible final response", turn.copyableText)
    }

    @Test
    fun turnFailedRendersAsFailureNoticeWithDetailAndRetryPrompt() {
        val events = listOf(
            decodeEvent("""{"ID":"u1","SessionID":"s1","Sequence":1,"Author":"user","Kind":"turn.message","Payload":{"content":{"role":"user","parts":[{"text":"Run analysis"}]}}}"""),
            decodeEvent("""{"ID":"f1","SessionID":"s1","Sequence":2,"Author":"system","Kind":"turn.failed","Payload":{"code":"provider_timeout","detail":"Upstream provider timed out"}}"""),
        )

        val timeline = buildChatTimeline(events)
        assertEquals(2, timeline.size)

        val failure = assertIs<ChatTimelineItem.FailureNotice>(timeline[1])
        assertEquals("Upstream provider timed out", failure.detail)
        assertEquals("Run analysis", failure.retryPrompt)
    }
}
