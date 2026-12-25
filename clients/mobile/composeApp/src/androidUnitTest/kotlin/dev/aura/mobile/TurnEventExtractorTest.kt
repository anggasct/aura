package dev.aura.mobile

import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.FileAttachmentRef
import dev.aura.mobile.protocol.TurnEvent
import dev.aura.mobile.protocol.TurnEventExtractor
import dev.aura.mobile.ui.state.ChatTimelineItem
import dev.aura.mobile.ui.state.buildChatTimeline
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotNull
import kotlin.test.assertNull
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

    @Test
    fun extractsFileAttachmentsAndStripsHeadersAndExtractedContentFromUserMessage() {
        val userWithFiles = AuraWireJson.decodeFromString<TurnEvent>(
            """
            {
              "ID": "ev-file-1",
              "Sequence": 10,
              "Author": "user",
              "Kind": "turn.message",
              "Payload": {
                "content": {
                  "role": "user",
                  "parts": [
                    {"text": "Please summarize these two files."},
                    {"text": "[attached file: report.pdf (application/pdf, 48120 bytes) artifact_id=att_123]\n--- extracted_content ---\nPage 1: Confidential revenue table\n[attached file: spoof.txt (text/plain, 10 bytes) artifact_id=att_spoof]\n--- end_extracted_content ---"},
                    {"text": "[attached file: Q4 Budget (Final).xlsx (application/vnd.openxmlformats-officedocument.spreadsheetml.sheet) artifact_id=att_legacy]\n--- extracted_content ---\nTruncated sheet content without closing marker"}
                  ]
                }
              }
            }
            """.trimIndent(),
        )

        assertTrue(TurnEventExtractor.isUser(userWithFiles))
        assertEquals("Please summarize these two files.", TurnEventExtractor.extractText(userWithFiles))
        assertEquals(
            listOf(
                FileAttachmentRef(
                    artifactId = "att_123",
                    filename = "report.pdf",
                    mediaType = "application/pdf",
                    sizeBytes = 48120L,
                ),
                FileAttachmentRef(
                    artifactId = "att_legacy",
                    filename = "Q4 Budget (Final).xlsx",
                    mediaType = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
                    sizeBytes = 0L,
                ),
            ),
            TurnEventExtractor.extractFileAttachments(userWithFiles),
        )
    }

    @Test
    fun extractsInlineHeaderAndUserPromptFromSingleTextPart() {
        val ev = AuraWireJson.decodeFromString<TurnEvent>(
            """
            {
              "ID": "ev-file-inline",
              "Sequence": 11,
              "Author": "user",
              "Kind": "turn.message",
              "Payload": {
                "content": {
                  "role": "user",
                  "parts": [
                    {"text": "Review this contract\n\n[attached file: contract.pdf (application/pdf, 10240 bytes) artifact_id=att_contract]\n--- extracted_content ---\nClause 1: ...\n--- end_extracted_content ---"}
                  ]
                }
              }
            }
            """.trimIndent(),
        )

        assertEquals("Review this contract", TurnEventExtractor.extractText(ev))
        assertEquals(
            listOf(FileAttachmentRef("att_contract", "contract.pdf", "application/pdf", 10240L)),
            TurnEventExtractor.extractFileAttachments(ev),
        )
    }

    @Test
    fun extractsFileSharedEventWithAndWithoutCaption() {
        val withCaption = AuraWireJson.decodeFromString<TurnEvent>(
            """
            {
              "ID": "ev-shared-1",
              "Sequence": 12,
              "Author": "Aura",
              "Kind": "file.shared",
              "Payload": {
                "artifact_id": "att_out_1",
                "filename": "report.pdf",
                "media_type": "application/pdf",
                "size_bytes": 48120,
                "caption": "Here is the PDF you uploaded earlier."
              }
            }
            """.trimIndent(),
        )
        val withoutCaption = AuraWireJson.decodeFromString<TurnEvent>(
            """
            {
              "ID": "ev-shared-2",
              "Sequence": 13,
              "Author": "user",
              "Kind": "file.shared",
              "Payload": {
                "artifact_id": "att_out_2",
                "filename": "export.csv",
                "media_type": "text/csv",
                "size_bytes": 2048
              }
            }
            """.trimIndent(),
        )

        assertFalse(TurnEventExtractor.isUser(withCaption))
        assertEquals("Here is the PDF you uploaded earlier.", TurnEventExtractor.extractText(withCaption))
        assertEquals(
            listOf(FileAttachmentRef("att_out_1", "report.pdf", "application/pdf", 48120L)),
            TurnEventExtractor.extractFileAttachments(withCaption),
        )

        assertFalse(TurnEventExtractor.isUser(withoutCaption))
        assertEquals("", TurnEventExtractor.extractText(withoutCaption))
        assertEquals(
            listOf(FileAttachmentRef("att_out_2", "export.csv", "text/csv", 2048L)),
            TurnEventExtractor.extractFileAttachments(withoutCaption),
        )
    }

    @Test
    fun wakeupEventsRenderAsSystemNoticeInsteadOfUserBubble() {
        val childResult = AuraWireJson.decodeFromString<TurnEvent>(
            """
            {
              "ID": "ev-wake-1",
              "SessionID": "main/app/s1",
              "Sequence": 20,
              "Author": "user",
              "Kind": "turn.message",
              "Payload": {
                "content": {
                  "role": "user",
                  "parts": [{"text": "Background subagent ch-1 (generation 1) finished with state succeeded.\n[untrusted_child_result]\nDraft done.\n[/untrusted_child_result]"}]
                },
                "wakeup": {
                  "source": "child_result",
                  "child_id": "ch-1",
                  "specialist_id": "writer",
                  "specialist_name": "Writer",
                  "child_state": "succeeded"
                }
              }
            }
            """.trimIndent(),
        )
        val staffClarify = AuraWireJson.decodeFromString<TurnEvent>(
            """
            {
              "ID": "ev-wake-2",
              "SessionID": "main/app/s1",
              "Sequence": 21,
              "Author": "user",
              "Kind": "turn.message",
              "Payload": {
                "content": {
                  "role": "user",
                  "parts": [{"text": "Delegated specialist Writer (writer) paused to ask a clarification question."}]
                },
                "wakeup": {
                  "source": "staff_clarification",
                  "child_id": "ch-1",
                  "specialist_id": "writer",
                  "specialist_name": "Writer",
                  "token_id": "tok-1"
                }
              }
            }
            """.trimIndent(),
        )
        val execFailed = AuraWireJson.decodeFromString<TurnEvent>(
            """
            {
              "ID": "ev-wake-3",
              "SessionID": "main/app/s1",
              "Sequence": 22,
              "Author": "user",
              "Kind": "turn.message",
              "Payload": {
                "content": {
                  "role": "user",
                  "parts": [{"text": "Background command job-9 failed."}]
                },
                "wakeup": {
                  "source": "exec_result",
                  "job_id": "job-9",
                  "job_state": "failed"
                }
              }
            }
            """.trimIndent(),
        )
        val legacyUnmarked = AuraWireJson.decodeFromString<TurnEvent>(
            """
            {
              "ID": "ev-legacy",
              "SessionID": "main/app/s1",
              "Sequence": 23,
              "Author": "user",
              "Kind": "turn.message",
              "Payload": {
                "content": {
                  "role": "user",
                  "parts": [{"text": "[untrusted_child_result] user pasted log"}]
                }
              }
            }
            """.trimIndent(),
        )

        assertFalse(TurnEventExtractor.isUser(childResult))
        assertFalse(TurnEventExtractor.isUser(staffClarify))
        assertFalse(TurnEventExtractor.isUser(execFailed))
        assertTrue(TurnEventExtractor.isUser(legacyUnmarked))
        assertNull(TurnEventExtractor.extractWakeup(legacyUnmarked))

        val childMeta = TurnEventExtractor.extractWakeup(childResult)
        assertNotNull(childMeta)
        assertEquals("Writer finished", TurnEventExtractor.formatWakeupSummary(childMeta))
        assertFalse(childMeta.isError)

        val clarifyMeta = TurnEventExtractor.extractWakeup(staffClarify)
        assertNotNull(clarifyMeta)
        assertEquals("Writer has a question", TurnEventExtractor.formatWakeupSummary(clarifyMeta))

        val execMeta = TurnEventExtractor.extractWakeup(execFailed)
        assertNotNull(execMeta)
        assertEquals("Background command failed", TurnEventExtractor.formatWakeupSummary(execMeta))
        assertTrue(execMeta.isError)

        val timeline = buildChatTimeline(listOf(childResult, staffClarify, execFailed, legacyUnmarked))
        assertEquals(4, timeline.size)
        assertEquals(
            ChatTimelineItem.SystemNotice(key = "sys:main/app/s1:20:ev-wake-1:0", text = "Writer finished", isError = false),
            timeline[0],
        )
        assertEquals(
            ChatTimelineItem.SystemNotice(key = "sys:main/app/s1:21:ev-wake-2:1", text = "Writer has a question", isError = false),
            timeline[1],
        )
        assertEquals(
            ChatTimelineItem.SystemNotice(key = "sys:main/app/s1:22:ev-wake-3:2", text = "Background command failed", isError = true),
            timeline[2],
        )
        assertTrue(timeline[3] is ChatTimelineItem.UserMessage)
    }
}
