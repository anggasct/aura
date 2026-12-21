package dev.aura.mobile

import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.FileAttachmentRef
import dev.aura.mobile.protocol.TurnEvent
import dev.aura.mobile.protocol.TurnEventExtractor
import dev.aura.mobile.ui.state.AssistantSegment
import dev.aura.mobile.ui.state.ChatTimelineItem
import dev.aura.mobile.ui.state.CommandTimelineEntry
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
                CompletedToolCall("Proactive Status", 1),
                CompletedToolCall("Searching memory", 2),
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

    @Test
    fun fileOnlyUserMessageIsPreservedWithoutDroppingItem() {
        val events = listOf(
            decodeEvent(
                """
                {
                  "ID": "u-file-only",
                  "SessionID": "s1",
                  "Sequence": 1,
                  "Author": "user",
                  "Kind": "turn.message",
                  "Payload": {
                    "content": {
                      "role": "user",
                      "parts": [
                        {"text": "[attached file: invoice.pdf (application/pdf, 12800 bytes) artifact_id=att_inv]\n--- extracted_content ---\nTotal due: $500\n--- end_extracted_content ---"}
                      ]
                    }
                  }
                }
                """.trimIndent(),
            ),
        )

        val timeline = buildChatTimeline(events)
        assertEquals(1, timeline.size)

        val user = assertIs<ChatTimelineItem.UserMessage>(timeline[0])
        assertEquals("", user.text)
        assertEquals(
            listOf(FileAttachmentRef("att_inv", "invoice.pdf", "application/pdf", 12800L)),
            user.fileAttachments,
        )
    }

    @Test
    fun fileSharedEventsGroupIntoAssistantTurnWithAndWithoutCaption() {
        val events = listOf(
            decodeEvent(
                """
                {
                  "ID": "u1",
                  "SessionID": "s1",
                  "Sequence": 1,
                  "Author": "user",
                  "Kind": "turn.message",
                  "Payload": {
                    "content": {
                      "role": "user",
                      "parts": [
                        {"text": "Send back the PDF"},
                        {"text": "[attached file: report.pdf (application/pdf, 48120 bytes) artifact_id=att_123]\n--- extracted_content ---\nHuge PDF dump\n--- end_extracted_content ---"}
                      ]
                    }
                  }
                }
                """.trimIndent(),
            ),
            decodeEvent("""{"ID":"a1","SessionID":"s1","Sequence":2,"Author":"Aura","Kind":"turn.message","Payload":{"content":{"role":"model","parts":[{"functionCall":{"name":"send_file"}}]}}}"""),
            decodeEvent(
                """
                {
                  "ID": "f1",
                  "SessionID": "s1",
                  "Sequence": 3,
                  "Author": "Aura",
                  "Kind": "file.shared",
                  "Payload": {
                    "artifact_id": "att_123",
                    "filename": "report.pdf",
                    "media_type": "application/pdf",
                    "size_bytes": 48120,
                    "caption": "Here is the PDF you uploaded earlier."
                  }
                }
                """.trimIndent(),
            ),
            decodeEvent("""{"ID":"r1","SessionID":"s1","Sequence":4,"Author":"user","Kind":"turn.message","Payload":{"content":{"role":"user","parts":[{"functionResponse":{"name":"send_file","response":{"ok":true}}}]}}}"""),
            decodeEvent(
                """
                {
                  "ID": "f2",
                  "SessionID": "s1",
                  "Sequence": 5,
                  "Author": "Aura",
                  "Kind": "file.shared",
                  "Payload": {
                    "artifact_id": "att_456",
                    "filename": "summary.csv",
                    "media_type": "text/csv",
                    "size_bytes": 512
                  }
                }
                """.trimIndent(),
            ),
            decodeEvent("""{"ID":"a2","SessionID":"s1","Sequence":6,"Author":"Aura","Kind":"turn.message","Payload":{"content":{"role":"model","parts":[{"text":"Both files are ready above."}]}}}"""),
        )

        val timeline = buildChatTimeline(events)
        assertEquals(2, timeline.size)

        val user = assertIs<ChatTimelineItem.UserMessage>(timeline[0])
        assertEquals("Send back the PDF", user.text)
        assertEquals(
            listOf(FileAttachmentRef("att_123", "report.pdf", "application/pdf", 48120L)),
            user.fileAttachments,
        )

        val turn = assertIs<ChatTimelineItem.AssistantTurn>(timeline[1])
        assertEquals(5, turn.segments.size)

        val tools = assertIs<AssistantSegment.ToolsSummary>(turn.segments[0])
        assertEquals(1, tools.totalCalls)
        assertEquals(listOf(CompletedToolCall("Send File", 1)), tools.tools)

        val caption = assertIs<AssistantSegment.Text>(turn.segments[1])
        assertEquals("Here is the PDF you uploaded earlier.", caption.markdown)

        val firstFiles = assertIs<AssistantSegment.Files>(turn.segments[2])
        assertEquals(
            listOf(FileAttachmentRef("att_123", "report.pdf", "application/pdf", 48120L)),
            firstFiles.files,
        )

        val secondFiles = assertIs<AssistantSegment.Files>(turn.segments[3])
        assertEquals(
            listOf(FileAttachmentRef("att_456", "summary.csv", "text/csv", 512L)),
            secondFiles.files,
        )

        val closing = assertIs<AssistantSegment.Text>(turn.segments[4])
        assertEquals("Both files are ready above.", closing.markdown)
    }

    @Test
    fun standaloneFileSharedEventStartsAssistantTurn() {
        val events = listOf(
            decodeEvent(
                """
                {
                  "ID": "f-solo",
                  "SessionID": "s1",
                  "Sequence": 1,
                  "Author": "Aura",
                  "Kind": "file.shared",
                  "Payload": {
                    "artifact_id": "att_solo",
                    "filename": "digest.pdf",
                    "media_type": "application/pdf",
                    "size_bytes": 9000
                  }
                }
                """.trimIndent(),
            ),
        )

        val timeline = buildChatTimeline(events)
        assertEquals(1, timeline.size)
        val turn = assertIs<ChatTimelineItem.AssistantTurn>(timeline[0])
        assertEquals(1, turn.segments.size)
        val files = assertIs<AssistantSegment.Files>(turn.segments[0])
        assertEquals(
            listOf(FileAttachmentRef("att_solo", "digest.pdf", "application/pdf", 9000L)),
            files.files,
        )
        assertEquals("", turn.copyableText)
    }

    @Test
    fun commandResultInterleavesChronologicallyBeforeSubsequentMessages() {
        val events = listOf(
            decodeEvent("""{"ID":"u1","SessionID":"s1","Sequence":101,"Author":"user","Kind":"turn.message","Payload":{"content":{"role":"user","parts":[{"text":"Before command"}]}}}"""),
            decodeEvent("""{"ID":"a1","SessionID":"s1","Sequence":102,"Author":"Aura","Kind":"turn.message","Payload":{"content":{"role":"model","parts":[{"text":"Reply before command"}]}}}"""),
            decodeEvent("""{"ID":"c1","SessionID":"s1","Sequence":103,"Author":"local-owner","Kind":"turn.completed","Payload":{}}"""),
            decodeEvent("""{"ID":"ch1","SessionID":"s1","Sequence":104,"Author":"","Kind":"channel.requested","Payload":{"operation":"aura.status"}}"""),
            decodeEvent("""{"ID":"ta2","SessionID":"s1","Sequence":105,"Author":"local-owner","Kind":"turn.accepted","Payload":{}}"""),
            decodeEvent("""{"ID":"u2","SessionID":"s1","Sequence":106,"Author":"user","Kind":"turn.message","Payload":{"content":{"role":"user","parts":[{"text":"After command"}]}}}"""),
            decodeEvent("""{"ID":"a2","SessionID":"s1","Sequence":107,"Author":"Aura","Kind":"turn.message","Payload":{"content":{"role":"model","parts":[{"text":"Reply after command"}]}}}"""),
            decodeEvent("""{"ID":"c2","SessionID":"s1","Sequence":108,"Author":"local-owner","Kind":"turn.completed","Payload":{}}"""),
        )
        val commands = listOf(
            CommandTimelineEntry(
                commandId = "cmd_status",
                sessionId = "s1",
                command = "aura",
                operationId = "aura.status",
                lines = listOf("Status: up", "Database: ok"),
                afterSequence = 103L,
            ),
        )

        val timeline = buildChatTimeline(events, commands)
        assertEquals(5, timeline.size)
        assertEquals("Before command", assertIs<ChatTimelineItem.UserMessage>(timeline[0]).text)
        assertEquals("Reply before command", assertIs<ChatTimelineItem.AssistantTurn>(timeline[1]).copyableText)
        val cmd = assertIs<ChatTimelineItem.CommandResult>(timeline[2])
        assertEquals("cmd:cmd_status", cmd.key)
        assertEquals("aura.status", cmd.entry.operationId)
        assertEquals("After command", assertIs<ChatTimelineItem.UserMessage>(timeline[3]).text)
        assertEquals("Reply after command", assertIs<ChatTimelineItem.AssistantTurn>(timeline[4]).copyableText)
    }

    @Test
    fun commandResultInEmptySessionAppearsBeforeFirstChatTurn() {
        val statusCmd = CommandTimelineEntry(
            commandId = "cmd_initial",
            sessionId = "s1",
            command = "aura",
            operationId = "aura.status",
            lines = listOf("Status: up"),
            afterSequence = 0L,
        )

        val initialTimeline = buildChatTimeline(emptyList(), listOf(statusCmd))
        assertEquals(1, initialTimeline.size)
        assertEquals("cmd:cmd_initial", assertIs<ChatTimelineItem.CommandResult>(initialTimeline[0]).key)

        val eventsAfterMessage = listOf(
            decodeEvent("""{"ID":"ta1","SessionID":"s1","Sequence":1,"Author":"local-owner","Kind":"turn.accepted","Payload":{}}"""),
            decodeEvent("""{"ID":"u1","SessionID":"s1","Sequence":2,"Author":"user","Kind":"turn.message","Payload":{"content":{"role":"user","parts":[{"text":"First chat message"}]}}}"""),
            decodeEvent("""{"ID":"a1","SessionID":"s1","Sequence":3,"Author":"Aura","Kind":"turn.message","Payload":{"content":{"role":"model","parts":[{"text":"First reply"}]}}}"""),
        )

        val timelineAfter = buildChatTimeline(eventsAfterMessage, listOf(statusCmd))
        assertEquals(3, timelineAfter.size)
        assertEquals("cmd:cmd_initial", assertIs<ChatTimelineItem.CommandResult>(timelineAfter[0]).key)
        assertEquals("First chat message", assertIs<ChatTimelineItem.UserMessage>(timelineAfter[1]).text)
        assertEquals("First reply", assertIs<ChatTimelineItem.AssistantTurn>(timelineAfter[2]).copyableText)
    }

    @Test
    fun multipleCommandsPreserveInsertionOrderAndPaginatedPrependAnchor() {
        val events = listOf(
            decodeEvent("""{"ID":"u0","SessionID":"s1","Sequence":1,"Author":"user","Kind":"turn.message","Payload":{"content":{"role":"user","parts":[{"text":"Older history"}]}}}"""),
            decodeEvent("""{"ID":"a0","SessionID":"s1","Sequence":2,"Author":"Aura","Kind":"turn.message","Payload":{"content":{"role":"model","parts":[{"text":"Older reply"}]}}}"""),
            decodeEvent("""{"ID":"u1","SessionID":"s1","Sequence":10,"Author":"user","Kind":"turn.message","Payload":{"content":{"role":"user","parts":[{"text":"Middle"}]}}}"""),
            decodeEvent("""{"ID":"a1","SessionID":"s1","Sequence":11,"Author":"Aura","Kind":"turn.message","Payload":{"content":{"role":"model","parts":[{"text":"Middle reply"}]}}}"""),
            decodeEvent("""{"ID":"u2","SessionID":"s1","Sequence":15,"Author":"user","Kind":"turn.message","Payload":{"content":{"role":"user","parts":[{"text":"Latest"}]}}}"""),
        )
        val commands = listOf(
            CommandTimelineEntry(commandId = "cmd_1", sessionId = "s1", command = "aura", lines = listOf("ok"), afterSequence = 11L),
            CommandTimelineEntry(commandId = "cmd_2", sessionId = "s1", command = "help", lines = listOf("/help"), afterSequence = 11L),
            CommandTimelineEntry(commandId = "cmd_3", sessionId = "s1", command = "status", lines = listOf("healthy"), afterSequence = 15L),
        )

        val timeline = buildChatTimeline(events, commands)
        assertEquals(8, timeline.size)
        assertEquals("Older history", assertIs<ChatTimelineItem.UserMessage>(timeline[0]).text)
        assertEquals("Older reply", assertIs<ChatTimelineItem.AssistantTurn>(timeline[1]).copyableText)
        assertEquals("Middle", assertIs<ChatTimelineItem.UserMessage>(timeline[2]).text)
        assertEquals("Middle reply", assertIs<ChatTimelineItem.AssistantTurn>(timeline[3]).copyableText)
        assertEquals("cmd:cmd_1", assertIs<ChatTimelineItem.CommandResult>(timeline[4]).key)
        assertEquals("cmd:cmd_2", assertIs<ChatTimelineItem.CommandResult>(timeline[5]).key)
        assertEquals("Latest", assertIs<ChatTimelineItem.UserMessage>(timeline[6]).text)
        assertEquals("cmd:cmd_3", assertIs<ChatTimelineItem.CommandResult>(timeline[7]).key)
    }

    @Test
    fun inProgressTurnMarksOnlyTrailingUnterminatedTurnAndHidesUnmatchedTools() {
        val events = listOf(
            decodeEvent("""{"ID":"u1","SessionID":"s1","Sequence":1,"Author":"user","Kind":"turn.message","Payload":{"content":{"role":"user","parts":[{"text":"First question"}]}}}"""),
            decodeEvent("""{"ID":"a1","SessionID":"s1","Sequence":2,"Author":"Aura","Kind":"turn.message","Payload":{"content":{"role":"model","parts":[{"text":"First answer"}]}}}"""),
            decodeEvent("""{"ID":"c1","SessionID":"s1","Sequence":3,"Author":"owner","Kind":"turn.completed","Payload":{}}"""),
            decodeEvent("""{"ID":"u2","SessionID":"s1","Sequence":4,"Author":"user","Kind":"turn.message","Payload":{"content":{"role":"user","parts":[{"text":"Check calendar"}]}}}"""),
            decodeEvent("""{"ID":"a2","SessionID":"s1","Sequence":5,"Author":"Aura","Kind":"turn.message","Payload":{"content":{"role":"model","parts":[{"text":"Checking your calendar..."},{"functionCall":{"name":"calendar_list"}}]}}}"""),
        )

        val timeline = buildChatTimeline(events, activeTurnRunning = true)
        assertEquals(4, timeline.size)

        val firstTurn = assertIs<ChatTimelineItem.AssistantTurn>(timeline[1])
        assertEquals(false, firstTurn.isInProgress)

        val liveTurn = assertIs<ChatTimelineItem.AssistantTurn>(timeline[3])
        assertEquals(true, liveTurn.isInProgress)
        assertEquals(1, liveTurn.segments.size)
        val prelude = assertIs<AssistantSegment.Text>(liveTurn.segments[0])
        assertEquals("Checking your calendar...", prelude.markdown)
        assertTrue(prelude.isPrelude)
    }

    @Test
    fun inProgressTurnGraduatesCompletedToolsWhileHidingStillRunningToolsAndMarksPrelude() {
        val events = listOf(
            decodeEvent("""{"ID":"u1","SessionID":"s1","Sequence":1,"Author":"user","Kind":"turn.message","Payload":{"content":{"role":"user","parts":[{"text":"Run two tools"}]}}}"""),
            decodeEvent("""{"ID":"a1","SessionID":"s1","Sequence":2,"Author":"Aura","Kind":"turn.message","Payload":{"content":{"role":"model","parts":[{"text":"Starting lookups..."},{"functionCall":{"name":"memory_search"}},{"functionCall":{"name":"calendar_list"}}]}}}"""),
            decodeEvent("""{"ID":"r1","SessionID":"s1","Sequence":3,"Author":"user","Kind":"turn.message","Payload":{"content":{"role":"user","parts":[{"functionResponse":{"name":"memory_search","response":{"ok":true}}}]}}}"""),
        )

        val timeline = buildChatTimeline(events, activeTurnRunning = true)
        assertEquals(2, timeline.size)
        val liveTurn = assertIs<ChatTimelineItem.AssistantTurn>(timeline[1])
        assertTrue(liveTurn.isInProgress)
        assertEquals(2, liveTurn.segments.size)

        val prelude = assertIs<AssistantSegment.Text>(liveTurn.segments[0])
        assertTrue(prelude.isPrelude)

        val tools = assertIs<AssistantSegment.ToolsSummary>(liveTurn.segments[1])
        assertEquals(1, tools.totalCalls)
        assertEquals(listOf(CompletedToolCall("Searching memory", 1)), tools.tools)
    }

    @Test
    fun inProgressTurnMarksEarlierTextAsPreludeWhenToolsSummaryFollowsWithoutFinalAnswer() {
        val events = listOf(
            decodeEvent("""{"ID":"u1","SessionID":"s1","Sequence":1,"Author":"user","Kind":"turn.message","Payload":{"content":{"role":"user","parts":[{"text":"Check memory"}]}}}"""),
            decodeEvent("""{"ID":"a1","SessionID":"s1","Sequence":2,"Author":"Aura","Kind":"turn.message","Payload":{"content":{"role":"model","parts":[{"text":"Searching now..."},{"functionCall":{"name":"memory_search"}}]}}}"""),
            decodeEvent("""{"ID":"r1","SessionID":"s1","Sequence":3,"Author":"user","Kind":"turn.message","Payload":{"content":{"role":"user","parts":[{"functionResponse":{"name":"memory_search","response":{"ok":true}}}]}}}"""),
        )

        val timeline = buildChatTimeline(events, activeTurnRunning = true)
        val liveTurn = assertIs<ChatTimelineItem.AssistantTurn>(timeline[1])
        assertTrue(liveTurn.isInProgress)
        assertEquals(2, liveTurn.segments.size)
        assertTrue(assertIs<AssistantSegment.Text>(liveTurn.segments[0]).isPrelude)
        assertEquals(1, assertIs<AssistantSegment.ToolsSummary>(liveTurn.segments[1]).totalCalls)
    }

    @Test
    fun completedTurnStaysNotInProgressWhileNextTurnStarts() {
        val events = listOf(
            decodeEvent("""{"ID":"u1","SessionID":"s1","Sequence":1,"Author":"user","Kind":"turn.message","Payload":{"content":{"role":"user","parts":[{"text":"Hello"}]}}}"""),
            decodeEvent("""{"ID":"a1","SessionID":"s1","Sequence":2,"Author":"Aura","Kind":"turn.message","Payload":{"content":{"role":"model","parts":[{"text":"Hi there!"}]}}}"""),
            decodeEvent("""{"ID":"c1","SessionID":"s1","Sequence":3,"Author":"owner","Kind":"turn.completed","Payload":{}}"""),
        )

        val timeline = buildChatTimeline(events, activeTurnRunning = true)
        assertEquals(2, timeline.size)
        val turn = assertIs<ChatTimelineItem.AssistantTurn>(timeline[1])
        assertEquals(false, turn.isInProgress)
        assertEquals(false, assertIs<AssistantSegment.Text>(turn.segments[0]).isPrelude)
    }
}
