package dev.aura.mobile

import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.unit.dp
import dev.aura.mobile.security.AuraPalette
import dev.aura.mobile.ui.components.AttentionAction
import dev.aura.mobile.ui.components.AttentionCardKind
import dev.aura.mobile.ui.components.AttentionCardModel
import dev.aura.mobile.ui.components.AttentionSecondaryAction
import dev.aura.mobile.ui.components.AttentionSecondaryStyle
import dev.aura.mobile.ui.components.AuraButtonActionGate
import dev.aura.mobile.ui.components.AuraButtonSize
import dev.aura.mobile.ui.components.AuraButtonSpec
import dev.aura.mobile.ui.components.AuraButtonStyle
import dev.aura.mobile.ui.components.AuraButtonVariant
import dev.aura.mobile.ui.components.AuraListRowState
import dev.aura.mobile.ui.components.AuraLoadErrorVariant
import dev.aura.mobile.ui.components.AuraTabItem
import dev.aura.mobile.ui.components.LegacyAuraPrimitive
import dev.aura.mobile.ui.components.ViewTabItem
import dev.aura.mobile.ui.components.ViewTabNavigationDirection
import dev.aura.mobile.ui.components.WORK_PRIVATE_LABEL
import dev.aura.mobile.ui.components.WorkCardCheckStatus
import dev.aura.mobile.ui.components.WorkCardSecondaryStyle
import dev.aura.mobile.ui.components.WorkCardState
import dev.aura.mobile.ui.components.WorkTaskState
import dev.aura.mobile.ui.components.formatWorkTaskSubtitle
import dev.aura.mobile.ui.components.normalizeAttentionDetails
import dev.aura.mobile.ui.components.resolveAttentionCardPresentation
import dev.aura.mobile.ui.components.resolveAuraButtonAccessibility
import dev.aura.mobile.ui.components.resolveAuraButtonMetrics
import dev.aura.mobile.ui.components.resolveAuraButtonVisuals
import dev.aura.mobile.ui.components.resolveAuraListRowPresentation
import dev.aura.mobile.ui.components.resolveAuraMotionDurationMs
import dev.aura.mobile.ui.components.resolveEmptyStateVisuals
import dev.aura.mobile.ui.components.resolveLoadErrorPresentation
import dev.aura.mobile.ui.components.resolveNextViewTabIndex
import dev.aura.mobile.ui.components.resolveSkeletonRows
import dev.aura.mobile.ui.components.resolveWorkCardSurfaceColors
import dev.aura.mobile.ui.components.resolveWorkCheckPresentation
import dev.aura.mobile.ui.components.resolveWorkGroupStatus
import dev.aura.mobile.ui.components.resolveWorkTaskStatus
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.theme.AuraTokens
import dev.aura.mobile.ui.theme.auraColorsFor
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineExceptionHandler
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.launch
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.BufferedInputStream
import java.io.DataInputStream
import java.io.File
import java.io.InputStream
import java.net.URLDecoder
import java.nio.charset.StandardCharsets
import java.util.jar.JarFile
import kotlin.math.pow

@OptIn(ExperimentalCoroutinesApi::class)
class DesignFoundationComponentsTest {

    private companion object {
        const val COMPOSER_CLASS_NAME = "androidx.compose.runtime.Composer"
        const val MAX_COMPONENT_JVM_PARAMS = 20
        const val MAX_COMPONENT_JVM_LOCALS = 120
        const val CLASSFILE_MAGIC = 0xCAFEBABE.toInt()
        val NEW_COMPONENT_FILES = listOf(
            "AuraButton.kt",
            "AuraListRow.kt",
            "AttentionCard.kt",
            "WorkCard.kt",
            "ViewTabs.kt",
            "Feedback.kt",
        )
        val NEW_COMPONENT_CLASSES = listOf(
            "dev.aura.mobile.ui.components.AuraButtonKt",
            "dev.aura.mobile.ui.components.AuraListRowKt",
            "dev.aura.mobile.ui.components.AttentionCardKt",
            "dev.aura.mobile.ui.components.WorkCardKt",
            "dev.aura.mobile.ui.components.ViewTabsKt",
            "dev.aura.mobile.ui.components.FeedbackKt",
        )
    }

    @Test
    fun auraButtonCoversAllStylesSizesThemesAndDecoupledHitbox() {
        val rowMetrics = resolveAuraButtonMetrics(AuraButtonSize.Row)
        assertEquals(44.dp, rowMetrics.visualHeight)
        assertEquals(48.dp, rowMetrics.touchMinSize)
        assertTrue(rowMetrics.touchMinSize >= 48.dp)
        assertTrue(rowMetrics.visualHeight < rowMetrics.touchMinSize)

        val cardMetrics = resolveAuraButtonMetrics(AuraButtonSize.Card)
        assertEquals(48.dp, cardMetrics.visualHeight)
        assertEquals(48.dp, cardMetrics.touchMinSize)
        assertTrue(cardMetrics.touchMinSize >= 48.dp)

        for (palette in AuraPalette.entries) {
            for (isDark in listOf(false, true)) {
                val colors = auraColorsFor(palette, isDark)
                for (style in AuraButtonStyle.entries) {
                    val active = resolveAuraButtonVisuals(style, colors, busy = false, disabled = false)
                    val busy = resolveAuraButtonVisuals(style, colors, busy = true, disabled = false)
                    val disabled = resolveAuraButtonVisuals(style, colors, busy = false, disabled = true)

                    assertEquals(1f, active.contentAlpha)
                    assertTrue(busy.contentAlpha < 1f)
                    assertTrue(disabled.contentAlpha < busy.contentAlpha)

                    val surfaceBehind = if (style == AuraButtonStyle.Solid) active.background else colors.surface
                    val contrast = contrastRatio(active.foreground, surfaceBehind)
                    assertTrue(
                        "Button $style contrast on $palette (dark=$isDark) was $contrast",
                        contrast >= 4.5,
                    )
                }

                val solid = resolveAuraButtonVisuals(AuraButtonStyle.Solid, colors, busy = false, disabled = false)
                val line = resolveAuraButtonVisuals(AuraButtonStyle.Line, colors, busy = false, disabled = false)
                val ghost = resolveAuraButtonVisuals(AuraButtonStyle.Ghost, colors, busy = false, disabled = false)
                val danger = resolveAuraButtonVisuals(AuraButtonStyle.Danger, colors, busy = false, disabled = false)

                assertEquals(colors.primaryBg, solid.background)
                assertEquals(colors.primaryFg, solid.foreground)
                assertEquals(Color.Transparent, line.background)
                assertEquals(colors.hairlineStrong, line.border)
                assertEquals(Color.Transparent, ghost.border)
                assertEquals(colors.danger, danger.foreground)
            }
        }
    }

    @Test
    fun auraButtonBusyPreventsDoubleFireAndDisabledExposesTrimmedReason() = runTest {
        val gate = AuraButtonActionGate()
        var clicks = 0

        assertFalse(gate.tryInvoke(busy = true, disabled = false) { clicks++ })
        assertFalse(gate.tryInvoke(busy = true, disabled = false) { clicks++ })
        assertEquals(0, clicks)

        assertFalse(gate.tryInvoke(busy = false, disabled = true) { clicks++ })
        assertEquals(0, clicks)

        assertTrue(
            gate.tryInvoke(busy = false, disabled = false) {
                clicks++
                val nested = gate.tryInvoke(busy = false, disabled = false) { clicks++ }
                assertFalse(nested)
            },
        )
        assertEquals(1, clicks)

        val latch = CompletableDeferred<Unit>()
        var asyncClicks = 0
        assertTrue(
            gate.tryLaunch(this, busy = false, disabled = false) {
                asyncClicks++
                latch.await()
            },
        )
        assertFalse(
            gate.tryLaunch(this, busy = false, disabled = false) {
                asyncClicks++
            },
        )
        assertFalse(gate.tryInvoke(busy = false, disabled = false) { asyncClicks++ })
        runCurrent()
        assertEquals(1, asyncClicks)
        assertTrue(gate.isInFlight)

        latch.complete(Unit)
        runCurrent()
        assertFalse(gate.isInFlight)
        assertTrue(gate.tryInvoke(busy = false, disabled = false) { asyncClicks++ })
        assertEquals(2, asyncClicks)

        val cancelLatch = CompletableDeferred<Unit>()
        val job = launch {
            gate.tryLaunch(this, busy = false, disabled = false) {
                cancelLatch.await()
            }
        }
        runCurrent()
        assertTrue(gate.isInFlight)
        job.cancelAndJoin()
        assertFalse(gate.isInFlight)

        var threwSync = false
        try {
            gate.tryInvoke(busy = false, disabled = false) {
                error("boom")
            }
        } catch (_: IllegalStateException) {
            threwSync = true
        }
        assertTrue(threwSync)
        assertFalse(gate.isInFlight)
        assertTrue(gate.tryInvoke(busy = false, disabled = false) { clicks++ })
        assertEquals(2, clicks)

        val caughtErrors = mutableListOf<Throwable>()
        val handler = CoroutineExceptionHandler { _, throwable -> caughtErrors += throwable }
        val supervisorScope = CoroutineScope(coroutineContext + SupervisorJob() + handler)
        assertTrue(
            gate.tryLaunch(supervisorScope, busy = false, disabled = false) {
                error("async boom")
            },
        )
        runCurrent()
        assertEquals(1, caughtErrors.size)
        assertFalse(gate.isInFlight)
        var recoveredAfterAsyncError = false
        assertTrue(
            gate.tryLaunch(supervisorScope, busy = false, disabled = false) {
                recoveredAfterAsyncError = true
            },
        )
        runCurrent()
        assertTrue(recoveredAfterAsyncError)
        assertFalse(gate.isInFlight)
        supervisorScope.cancel()

        val cancelledScope = CoroutineScope(coroutineContext + SupervisorJob())
        cancelledScope.cancel()
        var ranOnCancelledScope = false
        assertFalse(
            gate.tryLaunch(cancelledScope, busy = false, disabled = false) {
                ranOnCancelledScope = true
            },
        )
        assertFalse(ranOnCancelledScope)
        assertFalse(gate.isInFlight)

        val busyA11y = resolveAuraButtonAccessibility(
            AuraButtonSpec(label = "Save", busy = true, busyLabel = "  Saving...  "),
        )
        assertEquals("Saving...", busyA11y.displayLabel)
        assertEquals("Busy", busyA11y.stateDescription)
        assertTrue(busyA11y.isBlocked)
        assertNull(busyA11y.disabledReason)

        val disabledWithReason = resolveAuraButtonAccessibility(
            AuraButtonSpec(
                label = "Start check",
                disabled = true,
                disabledReason = "  Connect a model before running  ",
            ),
        )
        assertEquals("Start check", disabledWithReason.displayLabel)
        assertEquals("Connect a model before running", disabledWithReason.disabledReason)
        assertEquals("Connect a model before running", disabledWithReason.stateDescription)
        assertTrue(disabledWithReason.isBlocked)

        val disabledBlankReason = resolveAuraButtonAccessibility(
            AuraButtonSpec(label = "Unavailable", disabled = true, disabledReason = "   "),
        )
        assertNull(disabledBlankReason.disabledReason)
        assertNull(disabledBlankReason.stateDescription)
        assertTrue(disabledBlankReason.isBlocked)

        val activeWithIgnoredReason = resolveAuraButtonAccessibility(
            AuraButtonSpec(label = "Run", disabled = false, disabledReason = "Not disabled"),
        )
        assertNull(activeWithIgnoredReason.disabledReason)
        assertFalse(activeWithIgnoredReason.isBlocked)
    }

    @Test
    fun auraListRowPairsStatusColorWithIconAndWordInLightAndDark() {
        for (palette in AuraPalette.entries) {
            for (isDark in listOf(false, true)) {
                val colors = auraColorsFor(palette, isDark)

                val normal = resolveAuraListRowPresentation(AuraListRowState.Normal, null, colors)
                assertEquals(Color.Transparent, normal.containerColor)
                assertTrue(normal.showTopDivider)
                assertNull(normal.statusLabel)
                assertNull(normal.statusIcon)

                val failed = resolveAuraListRowPresentation(AuraListRowState.Failed, null, colors)
                assertEquals(colors.dangerBg, failed.containerColor)
                assertFalse(failed.showTopDivider)
                assertEquals("Failed", failed.statusLabel)
                assertEquals(colors.danger, failed.statusColor)
                assertNotNull(failed.statusIcon)

                val needsYou = resolveAuraListRowPresentation(AuraListRowState.NeedsYou, null, colors)
                assertEquals(colors.warnBg, needsYou.containerColor)
                assertFalse(needsYou.showTopDivider)
                assertEquals("Needs you", needsYou.statusLabel)
                assertEquals(colors.warn, needsYou.statusColor)
                assertNotNull(needsYou.statusIcon)

                val custom = resolveAuraListRowPresentation(AuraListRowState.NeedsYou, "  Waiting on you  ", colors)
                assertEquals("Waiting on you", custom.statusLabel)
            }
        }
    }

    @Test
    fun attentionCardEnforcesCalmSurfaceSingleSolidActionAndPlainTextOnly() {
        val untrustedPayload =
            "**Urgent** [click](https://example.invalid) <a href=\"https://evil.invalid\">link</a> <img src=\"x\" />"

        for (palette in AuraPalette.entries) {
            for (isDark in listOf(false, true)) {
                val colors = auraColorsFor(palette, isDark)
                val permissionModel = AttentionCardModel(
                    kind = AttentionCardKind.Permission,
                    title = "Can Aura restart the backup timer?",
                    body = untrustedPayload,
                    source = "Aura",
                    details = listOf("Target: nightly-backup.timer", untrustedPayload),
                    helperText = "Nothing is deleted.",
                    primaryAction = AttentionAction(label = "Allow", onClick = {}),
                    secondaryActions = listOf(
                        AttentionSecondaryAction(
                            label = "Don't allow",
                            style = AttentionSecondaryStyle.Line,
                            onClick = {},
                        ),
                    ),
                )
                val permPresentation = resolveAttentionCardPresentation(permissionModel, colors)
                assertEquals("Permission needed", permPresentation.badgeLabel)
                assertEquals(colors.bgAttention, permPresentation.surfaceColor)
                assertEquals(colors.warn, permPresentation.borderColor)
                assertEquals(colors.warnBg, permPresentation.badgeBgColor)
                assertEquals(1, permPresentation.solidActionCount)
                assertNotNull(permPresentation.icon)

                val questionModel = AttentionCardModel(
                    kind = AttentionCardKind.Question,
                    title = untrustedPayload,
                    source = "Writer asks",
                    secondaryActions = listOf(
                        AttentionSecondaryAction(label = "Keep it formal", onClick = {}),
                    ),
                )
                val qPresentation = resolveAttentionCardPresentation(questionModel, colors)
                assertEquals("Question", qPresentation.badgeLabel)
                assertEquals(colors.bgAttention, qPresentation.surfaceColor)
                assertEquals(0, qPresentation.solidActionCount)
                assertNotEquals(permPresentation.icon, qPresentation.icon)
            }
        }

        assertEquals(
            setOf(AttentionSecondaryStyle.Line, AttentionSecondaryStyle.Ghost, AttentionSecondaryStyle.Danger),
            AttentionSecondaryStyle.entries.toSet(),
        )

        assertEquals(
            listOf("Target: nightly-backup.timer", "Restart takes 3 seconds"),
            normalizeAttentionDetails(listOf("  Target: nightly-backup.timer  ", "", "   ", "\tRestart takes 3 seconds\n")),
        )
        assertTrue(normalizeAttentionDetails(listOf("", "   ", "\n\t")).isEmpty())

        val attentionSrc = readComponentSource("AttentionCard.kt")
        assertFalse(attentionSrc.contains("Markdown"))
        assertFalse(attentionSrc.contains("AnnotatedString"))
        assertFalse(attentionSrc.contains("LinkAnnotation"))
        assertFalse(attentionSrc.contains("ClickableText"))
        assertFalse(attentionSrc.contains("LocalUriHandler"))
        assertFalse(attentionSrc.contains("AsyncImage"))
        assertFalse(attentionSrc.contains("Image("))
        assertTrue(attentionSrc.contains("normalizeAttentionDetails("))
    }

    @Test
    fun workCardCoversEveryGroupStateTaskStateCheckStateAndPrivacyLabelInLightAndDark() {
        val expectedGroupLabels = mapOf(
            WorkCardState.Working to "Working",
            WorkCardState.Queued to "Starts in a moment",
            WorkCardState.NeedsYou to "Needs you",
            WorkCardState.Checking to "Checking",
            WorkCardState.ChangesReady to "Changes ready",
            WorkCardState.Done to "Done",
            WorkCardState.Partial to "Partially ready",
            WorkCardState.Mixed to "Partially ready",
            WorkCardState.PausedLimit to "Paused at limit",
            WorkCardState.Failed to "Failed",
            WorkCardState.Cancelled to "Stopped",
        )
        assertEquals(WorkCardState.entries.size, expectedGroupLabels.size)

        val expectedTaskLabels = mapOf(
            WorkTaskState.Waiting to "Waiting",
            WorkTaskState.Starting to "Starting",
            WorkTaskState.Running to "Working",
            WorkTaskState.NeedsYou to "Needs you",
            WorkTaskState.Paused to "Paused",
            WorkTaskState.Done to "Done",
            WorkTaskState.Failed to "Failed",
            WorkTaskState.Cancelled to "Stopped",
            WorkTaskState.Skipped to "Skipped",
        )
        assertEquals(WorkTaskState.entries.size, expectedTaskLabels.size)

        for (palette in AuraPalette.entries) {
            for (isDark in listOf(false, true)) {
                val colors = auraColorsFor(palette, isDark)
                for ((state, expectedLabel) in expectedGroupLabels) {
                    val status = resolveWorkGroupStatus(state, null, colors)
                    assertEquals(expectedLabel, status.label)
                    assertTrue(
                        "Group state $state must pair color with icon or live dot",
                        status.showLiveDot || status.icon != null,
                    )
                    val surfaces = resolveWorkCardSurfaceColors(state, colors)
                    if (state == WorkCardState.NeedsYou || state == WorkCardState.PausedLimit) {
                        assertEquals(colors.bgAttention, surfaces.background)
                        assertEquals(colors.warn, surfaces.border)
                    } else if (state == WorkCardState.Failed) {
                        assertEquals(colors.surface, surfaces.background)
                        assertNotEquals(colors.hairline, surfaces.border)
                    } else {
                        assertEquals(colors.surface, surfaces.background)
                    }
                }

                for ((taskState, expectedLabel) in expectedTaskLabels) {
                    val taskStatus = resolveWorkTaskStatus(taskState, null, colors)
                    assertEquals(expectedLabel, taskStatus.label)
                    assertTrue(
                        "Task state $taskState must pair color with icon or live dot",
                        taskStatus.showLiveDot || taskStatus.icon != null,
                    )
                }

                val approved = resolveWorkCheckPresentation(WorkCardCheckStatus.Approved, colors)
                val changesRequested = resolveWorkCheckPresentation(WorkCardCheckStatus.ChangesRequested, colors)
                val unavailable = resolveWorkCheckPresentation(WorkCardCheckStatus.Unavailable, colors)
                assertEquals("Checked", approved.label)
                assertEquals(colors.ok, approved.color)
                assertEquals("Check found issues", changesRequested.label)
                assertEquals(colors.warn, changesRequested.color)
                assertEquals("Not checked", unavailable.label)
                assertEquals(colors.ink2, unavailable.color)
                assertNotEquals(approved.label, unavailable.label)
            }
        }

        assertEquals("Kept on this computer", WORK_PRIVATE_LABEL)
        assertEquals("Writer · Drafting email", formatWorkTaskSubtitle("Writer", "Drafting email"))
        assertEquals("Drafting email", formatWorkTaskSubtitle(null, "Drafting email"))
        assertEquals("Writer", formatWorkTaskSubtitle("  Writer  ", "   "))
        assertNull(formatWorkTaskSubtitle(null, null))
        assertEquals(
            setOf(WorkCardSecondaryStyle.Line, WorkCardSecondaryStyle.Ghost, WorkCardSecondaryStyle.Danger),
            WorkCardSecondaryStyle.entries.toSet(),
        )
    }

    @Test
    fun viewTabsSupportsTwoToFourTabsAndSkipsDisabledInNavigation() {
        val fourTabs = listOf(
            ViewTabItem(id = "working", label = "Working now", count = 2),
            ViewTabItem(id = "personas", label = "Personas"),
            ViewTabItem(id = "locked", label = "Locked", disabled = true),
            ViewTabItem(id = "finished", label = "Finished"),
        )
        assertEquals(1, resolveNextViewTabIndex(fourTabs, 0, ViewTabNavigationDirection.Next))
        assertEquals(3, resolveNextViewTabIndex(fourTabs, 1, ViewTabNavigationDirection.Next))
        assertEquals(0, resolveNextViewTabIndex(fourTabs, 3, ViewTabNavigationDirection.Next))
        assertEquals(3, resolveNextViewTabIndex(fourTabs, 0, ViewTabNavigationDirection.Previous))
        assertEquals(1, resolveNextViewTabIndex(fourTabs, 3, ViewTabNavigationDirection.Previous))
        assertEquals(0, resolveNextViewTabIndex(fourTabs, 3, ViewTabNavigationDirection.First))
        assertEquals(3, resolveNextViewTabIndex(fourTabs, 0, ViewTabNavigationDirection.Last))

        val twoTabs = listOf(
            ViewTabItem(id = "a", label = "Active"),
            ViewTabItem(id = "b", label = "Done"),
        )
        assertEquals(1, resolveNextViewTabIndex(twoTabs, 0, ViewTabNavigationDirection.Next))
        assertEquals(0, resolveNextViewTabIndex(twoTabs, 1, ViewTabNavigationDirection.Next))

        val allDisabled = listOf(
            ViewTabItem(id = "x", label = "X", disabled = true),
            ViewTabItem(id = "y", label = "Y", disabled = true),
        )
        assertNull(resolveNextViewTabIndex(allDisabled, 0, ViewTabNavigationDirection.Next))
    }

    @Test
    fun feedbackKeepsSkeletonEmptyFailedAndOfflineVisuallyAndSemanticallyDistinct() {
        assertEquals(1, resolveSkeletonRows(0).size)
        assertEquals(1, resolveSkeletonRows(-2).size)
        assertEquals(3, resolveSkeletonRows(3).size)

        for (palette in AuraPalette.entries) {
            for (isDark in listOf(false, true)) {
                val colors = auraColorsFor(palette, isDark)
                val empty = resolveEmptyStateVisuals(colors)
                val failed = resolveLoadErrorPresentation(
                    variant = AuraLoadErrorVariant.Failed,
                    title = null,
                    lastUpdated = "14:20",
                    colors = colors,
                )
                val offline = resolveLoadErrorPresentation(
                    variant = AuraLoadErrorVariant.Offline,
                    title = null,
                    lastUpdated = "14:20",
                    colors = colors,
                )

                assertEquals("Problem loading", failed.badgeLabel)
                assertEquals("Couldn't load this right now", failed.title)
                assertEquals(LiveRegionMode.Assertive, failed.liveRegionMode)
                assertEquals(colors.danger, failed.accentInkColor)
                assertEquals(colors.dangerBg, failed.badgeBgColor)
                assertNull(failed.lastUpdatedLabel)

                assertEquals("Offline", offline.badgeLabel)
                assertEquals("Can't reach Aura", offline.title)
                assertEquals(LiveRegionMode.Polite, offline.liveRegionMode)
                assertEquals(colors.warn, offline.accentInkColor)
                assertEquals(colors.warnBg, offline.badgeBgColor)
                assertEquals(colors.bgAttention, offline.surfaceColor)
                assertEquals("Last updated 14:20", offline.lastUpdatedLabel)

                assertNotEquals(failed.badgeLabel, offline.badgeLabel)
                assertNotEquals(failed.icon, offline.icon)
                assertNotEquals(failed.surfaceColor, offline.surfaceColor)
                assertNotEquals(failed.borderColor, offline.borderColor)
                assertNotEquals(failed.liveRegionMode, offline.liveRegionMode)

                assertEquals(colors.surface, empty.surfaceColor)
                assertEquals(colors.hairline, empty.borderColor)
                assertNotEquals(empty.borderColor, failed.borderColor)
                assertNotEquals(empty.surfaceColor, offline.surfaceColor)
            }
        }
    }

    @Test
    fun motionDurationHonorsReducedMotionAnd200MsCeiling() {
        assertEquals(0, resolveAuraMotionDurationMs(AuraTokens.Motion.FastMs, reducedMotion = true))
        assertEquals(0, resolveAuraMotionDurationMs(AuraTokens.Motion.NormalMs, reducedMotion = true))
        assertEquals(0, resolveAuraMotionDurationMs(AuraTokens.Motion.MaxMs, reducedMotion = true))
        assertEquals(120, resolveAuraMotionDurationMs(AuraTokens.Motion.FastMs, reducedMotion = false))
        assertEquals(160, resolveAuraMotionDurationMs(AuraTokens.Motion.NormalMs, reducedMotion = false))
        assertEquals(200, resolveAuraMotionDurationMs(AuraTokens.Motion.MaxMs, reducedMotion = false))
        assertEquals(200, resolveAuraMotionDurationMs(500, reducedMotion = false))
        assertEquals(0, resolveAuraMotionDurationMs(-50, reducedMotion = false))
    }

    @Test
    fun sourceContractsEnforceTouchTargetsReducedMotionNoSpinnersNoHexAndLegacyMarkers() {
        val hexLiteralRegex = Regex("""Color\s*\(\s*0x[0-9A-Fa-f]+\s*\)""")
        val bangBangRegex = Regex("""(?<!")!!(?!")""")

        for (fileName in NEW_COMPONENT_FILES) {
            val src = readComponentSource(fileName)
            assertFalse("$fileName must not use CircularProgressIndicator", src.contains("CircularProgressIndicator"))
            assertFalse("$fileName must not use rememberInfiniteTransition", src.contains("rememberInfiniteTransition"))
            assertFalse("$fileName must not use GlobalScope", src.contains("GlobalScope"))
            assertFalse("$fileName must not use non-null assertion (!!)", bangBangRegex.containsMatchIn(src))
            assertFalse("$fileName must not hardcode hex colors", hexLiteralRegex.containsMatchIn(src))
            assertTrue("$fileName must check rememberReducedMotionEnabled()", src.contains("rememberReducedMotionEnabled()"))
        }

        val buttonSrc = readComponentSource("AuraButton.kt")
        val outerHitboxIdx = buttonSrc.indexOf("heightIn(min = metrics.touchMinSize)")
        val outerClickableIdx = buttonSrc.indexOf(".clickable(", startIndex = outerHitboxIdx)
        val innerPaintedIdx = buttonSrc.indexOf(".height(metrics.visualHeight)", startIndex = outerClickableIdx)
        assertTrue(outerHitboxIdx >= 0)
        assertTrue("Outer 48dp Box must hold clickable before inner 44dp Row", outerClickableIdx > outerHitboxIdx)
        assertTrue("Inner visual height must come after outer clickable hitbox", innerPaintedIdx > outerClickableIdx)
        assertTrue(buttonSrc.contains("widthIn(min = metrics.touchMinSize)"))
        assertTrue(buttonSrc.contains("Role.Button"))
        assertTrue(buttonSrc.contains("onClickSuspend: suspend () -> Unit"))
        assertTrue(buttonSrc.contains("rememberCoroutineScope()"))
        assertTrue(buttonSrc.contains("gate.tryLaunch("))
        assertTrue(buttonSrc.contains("gate.isInFlight"))

        val listRowSrc = readComponentSource("AuraListRow.kt")
        val listRowIconDeclIdx = listRowSrc.indexOf("private fun AuraListRowIconBox(")
        val listRowBodyDeclIdx = listRowSrc.indexOf("private fun AuraListRowBody(")
        val listRowOuterSection = listRowSrc.substring(0, listRowIconDeclIdx)
        val listRowBodySection = listRowSrc.substring(listRowBodyDeclIdx)
        assertTrue(listRowIconDeclIdx > 0)
        assertTrue(listRowBodyDeclIdx > listRowIconDeclIdx)
        assertFalse("Leading icon must not sit outside AuraListRowBody", listRowOuterSection.contains("AuraListRowIconBox("))
        assertTrue("Leading icon must sit inside AuraListRowBody", listRowBodySection.contains("AuraListRowIconBox("))
        assertTrue("Trailing AuraButton must remain sibling outside AuraListRowBody", listRowOuterSection.contains("AuraButton("))
        assertFalse("AuraListRowBody must not nest AuraButton inside clickable container", listRowBodySection.contains("AuraButton("))
        assertTrue(listRowBodySection.contains("heightIn(min = AuraTokens.Control.TouchMin)"))
        assertTrue(listRowBodySection.contains("Role.Button"))
        assertTrue(listRowSrc.contains("AuraButtonSize.Row"))

        val tabsSrc = readComponentSource("ViewTabs.kt")
        assertTrue(tabsSrc.contains("selectableGroup()"))
        assertTrue(tabsSrc.contains("Role.Tab"))
        assertTrue(tabsSrc.contains("heightIn(min = AuraTokens.Control.TouchMin)"))
        assertTrue(tabsSrc.contains("widthIn(min = AuraTokens.Control.TouchMin)"))
        assertTrue(tabsSrc.contains("height(AuraTokens.Control.RowHeight)"))
        assertTrue(tabsSrc.contains("List(tabs.size) { FocusRequester() }"))
        assertTrue(tabsSrc.contains("focusRequesters[nextIdx].requestFocus()"))
        val keyEventIdx = tabsSrc.indexOf(".onPreviewKeyEvent")
        val focusReqIdx = tabsSrc.indexOf(".focusRequester(focusRequester)")
        val selectableIdx = tabsSrc.indexOf(".selectable(")
        assertTrue("onPreviewKeyEvent must appear before focusRequester", keyEventIdx in 0 until focusReqIdx)
        assertTrue("focusRequester must appear before selectable", focusReqIdx in 0 until selectableIdx)

        val workCardSrc = readComponentSource("WorkCard.kt")
        val taskRowDeclIdx = workCardSrc.indexOf("private fun WorkCardTaskRow(")
        assertTrue(taskRowDeclIdx > 0)
        val taskRowSection = workCardSrc.substring(taskRowDeclIdx)
        assertTrue(taskRowSection.contains("heightIn(min = AuraTokens.Control.TouchMin)"))
        assertTrue(taskRowSection.contains("clickable(role = Role.Button, onClick = onSelect)"))

        for (fileName in listOf("AttentionCard.kt", "WorkCard.kt", "Feedback.kt")) {
            assertFalse(
                "$fileName should use centralized AuraIcons rather than local ImageVector.Builder",
                readComponentSource(fileName).contains("ImageVector.Builder"),
            )
        }
        assertNotNull(AuraIcons.MessageSquare)
        assertNotNull(AuraIcons.CheckCircle)
        assertNotNull(AuraIcons.StopCircle)
        assertNotNull(AuraIcons.MinusCircle)
        assertNotNull(AuraIcons.WifiOff)
        assertNotNull(AuraIcons.Users)

        val darkColors = auraColorsFor(AuraPalette.MONOCHROME, isDark = true)
        val allDefaultLabels = buildList {
            add(resolveAuraButtonAccessibility(AuraButtonSpec(label = "Save", busy = true)).stateDescription.orEmpty())
            AuraListRowState.entries.forEach { state ->
                resolveAuraListRowPresentation(state, null, darkColors).statusLabel?.let(::add)
            }
            AttentionCardKind.entries.forEach { kind ->
                add(resolveAttentionCardPresentation(AttentionCardModel(kind = kind, title = "Title"), darkColors).badgeLabel)
            }
            WorkCardState.entries.forEach { state ->
                add(resolveWorkGroupStatus(state, null, darkColors).label)
            }
            WorkTaskState.entries.forEach { state ->
                add(resolveWorkTaskStatus(state, null, darkColors).label)
            }
            WorkCardCheckStatus.entries.forEach { status ->
                add(resolveWorkCheckPresentation(status, darkColors).label)
            }
            add(WORK_PRIVATE_LABEL)
            AuraLoadErrorVariant.entries.forEach { variant ->
                val p = resolveLoadErrorPresentation(variant, null, "14:20", darkColors)
                add(p.badgeLabel)
                add(p.title)
                p.lastUpdatedLabel?.let(::add)
            }
        }
        val forbiddenJargon = listOf("delegate", "worktree", "sub-agent", "command center", "live agents", "staff")
        for (label in allDefaultLabels) {
            val lowered = label.lowercase()
            for (term in forbiddenJargon) {
                assertFalse("Default UI label '$label' must not contain jargon '$term'", lowered.contains(term))
            }
        }

        val variantAnnotation = AuraButtonVariant::class.java.getAnnotation(LegacyAuraPrimitive::class.java)
        assertNotNull(variantAnnotation)
        assertEquals("AuraButtonStyle", variantAnnotation?.replacement)

        val tabItemAnnotation = AuraTabItem::class.java.getAnnotation(LegacyAuraPrimitive::class.java)
        assertNotNull(tabItemAnnotation)
        assertEquals("ViewTabItem", tabItemAnnotation?.replacement)

        val primitivesClass = Class.forName("dev.aura.mobile.ui.components.AuraPrimitivesKt")
        val actionBtnMethod = primitivesClass.declaredMethods.firstOrNull { it.name == "AuraActionButton" }
        assertNotNull(actionBtnMethod)
        assertEquals(
            "AuraButton",
            actionBtnMethod?.getAnnotation(LegacyAuraPrimitive::class.java)?.replacement,
        )
        val tabStripMethod = primitivesClass.declaredMethods.firstOrNull { it.name == "AuraTabStrip" }
        assertNotNull(tabStripMethod)
        assertEquals(
            "ViewTabs",
            tabStripMethod?.getAnnotation(LegacyAuraPrimitive::class.java)?.replacement,
        )
    }

    @Test
    fun allDesignFoundationComposablesStayWithinStrictDexParamAndLocalBudgets() {
        val loader = checkNotNull(AuraButtonStyle::class.java.classLoader) { "Missing ClassLoader" }
        val paramViolations = mutableListOf<String>()
        val localViolations = mutableListOf<String>()
        val componentEntries = discoverComponentClassEntries()

        for (className in NEW_COMPONENT_CLASSES) {
            val clazz = loader.loadClass(className)
            var foundComposable = false
            for (method in clazz.declaredMethods) {
                val paramTypes = method.parameterTypes
                if (paramTypes.none { it.name == COMPOSER_CLASS_NAME }) continue
                foundComposable = true
                if (paramTypes.size > MAX_COMPONENT_JVM_PARAMS) {
                    paramViolations += "${clazz.simpleName}.${method.name}: ${paramTypes.size} JVM params (limit $MAX_COMPONENT_JVM_PARAMS)"
                }
            }
            assertTrue("Expected at least one @Composable in $className", foundComposable)

            val simplePrefix = className.substringAfterLast('.')
            val matchingEntries = componentEntries.filter { entry ->
                val entrySimple = entry.binaryName.substringAfterLast('.')
                entrySimple == simplePrefix || entrySimple.startsWith("$simplePrefix$")
            }
            assertTrue("Expected bytecode entries for $className", matchingEntries.isNotEmpty())
            for (entry in matchingEntries) {
                val methods = entry.openStream().use(::readMethodMaxLocals)
                for (method in methods) {
                    if (method.maxLocals >= MAX_COMPONENT_JVM_LOCALS) {
                        localViolations += "${entry.binaryName}.${method.name}: max_locals=${method.maxLocals} (limit < $MAX_COMPONENT_JVM_LOCALS)"
                    }
                }
            }
        }

        assertTrue(
            "Component composables exceeding JVM param budget:\n" + paramViolations.joinToString("\n"),
            paramViolations.isEmpty(),
        )
        assertTrue(
            "Component methods exceeding strict JVM locals budget:\n" + localViolations.joinToString("\n"),
            localViolations.isEmpty(),
        )
    }

    private fun readComponentSource(fileName: String): String {
        val root = locateRepoRoot()
        val file = File(
            root,
            "clients/mobile/composeApp/src/commonMain/kotlin/dev/aura/mobile/ui/components/$fileName",
        )
        assertTrue("Expected component file ${file.path}", file.isFile)
        return file.readText()
    }

    private fun locateRepoRoot(): File {
        var cur = File(System.getProperty("user.dir") ?: ".").canonicalFile
        repeat(8) {
            if (File(cur, "design/tokens.json").isFile) {
                return cur
            }
            cur = cur.parentFile ?: return@repeat
        }
        error("Unable to locate repo root from ${System.getProperty("user.dir")}")
    }

    private data class ClassEntry(
        val binaryName: String,
        val openStream: () -> InputStream,
    )

    private data class MethodLocals(
        val name: String,
        val maxLocals: Int,
    )

    private fun discoverComponentClassEntries(): List<ClassEntry> {
        val packagePath = "dev/aura/mobile/ui/components"
        val seen = LinkedHashMap<String, ClassEntry>()
        val anchorLocation = AuraButtonStyle::class.java.protectionDomain?.codeSource?.location
        if (anchorLocation != null) {
            val decoded = URLDecoder.decode(anchorLocation.path, StandardCharsets.UTF_8.name())
            val rootFile = File(decoded)
            if (rootFile.isDirectory) {
                val pkgDir = File(rootFile, packagePath)
                if (pkgDir.isDirectory) {
                    pkgDir.listFiles()?.forEach { file ->
                        if (file.isFile && file.name.endsWith(".class")) {
                            val simpleName = file.name.removeSuffix(".class")
                            val binaryName = "${packagePath.replace('/', '.')}.$simpleName"
                            seen.putIfAbsent(binaryName, ClassEntry(binaryName) { file.inputStream() })
                        }
                    }
                }
            } else if (rootFile.isFile && rootFile.name.endsWith(".jar")) {
                val prefix = "$packagePath/"
                JarFile(rootFile).use { jar ->
                    val entries = jar.entries()
                    while (entries.hasMoreElements()) {
                        val je = entries.nextElement()
                        if (!je.isDirectory && je.name.startsWith(prefix) && je.name.endsWith(".class")) {
                            val rest = je.name.removePrefix(prefix)
                            if (!rest.contains('/')) {
                                val binaryName = je.name.removeSuffix(".class").replace('/', '.')
                                val bytes = jar.getInputStream(je).use { it.readBytes() }
                                seen.putIfAbsent(binaryName, ClassEntry(binaryName) { bytes.inputStream() })
                            }
                        }
                    }
                }
            }
        }
        return seen.values.toList()
    }

    private fun readMethodMaxLocals(input: InputStream): List<MethodLocals> {
        val din = DataInputStream(BufferedInputStream(input))
        if (din.readInt() != CLASSFILE_MAGIC) return emptyList()
        din.readUnsignedShort()
        din.readUnsignedShort()
        val cpCount = din.readUnsignedShort()
        val utf8Pool = arrayOfNulls<String>(cpCount)
        var idx = 1
        while (idx < cpCount) {
            when (val tag = din.readUnsignedByte()) {
                1 -> utf8Pool[idx] = din.readUTF()
                3, 4, 9, 10, 11, 12, 17, 18 -> skipFully(din, 4)
                5, 6 -> {
                    skipFully(din, 8)
                    idx++
                }
                7, 8, 16, 19, 20 -> skipFully(din, 2)
                15 -> skipFully(din, 3)
                else -> error("Unsupported constant pool tag: $tag")
            }
            idx++
        }
        din.readUnsignedShort()
        din.readUnsignedShort()
        din.readUnsignedShort()
        val interfacesCount = din.readUnsignedShort()
        skipFully(din, interfacesCount * 2L)
        val fieldsCount = din.readUnsignedShort()
        repeat(fieldsCount) {
            skipFully(din, 6)
            val attrCount = din.readUnsignedShort()
            repeat(attrCount) {
                din.readUnsignedShort()
                val attrLen = din.readInt().toLong() and 0xFFFFFFFFL
                skipFully(din, attrLen)
            }
        }
        val methodsCount = din.readUnsignedShort()
        val results = ArrayList<MethodLocals>(methodsCount)
        repeat(methodsCount) {
            din.readUnsignedShort()
            val nameIdx = din.readUnsignedShort()
            din.readUnsignedShort()
            val name = utf8Pool.getOrNull(nameIdx).orEmpty()
            val attrCount = din.readUnsignedShort()
            var maxLocals = -1
            repeat(attrCount) {
                val attrNameIdx = din.readUnsignedShort()
                val attrLen = din.readInt().toLong() and 0xFFFFFFFFL
                if (utf8Pool.getOrNull(attrNameIdx) == "Code" && attrLen >= 4L) {
                    din.readUnsignedShort()
                    maxLocals = din.readUnsignedShort()
                    skipFully(din, attrLen - 4L)
                } else {
                    skipFully(din, attrLen)
                }
            }
            if (maxLocals >= 0) {
                results += MethodLocals(name = name, maxLocals = maxLocals)
            }
        }
        return results
    }

    private fun skipFully(din: DataInputStream, bytes: Long) {
        var remaining = bytes
        while (remaining > 0L) {
            val skipped = din.skip(remaining)
            if (skipped > 0L) {
                remaining -= skipped
            } else {
                if (din.read() == -1) error("Unexpected EOF while skipping $remaining bytes")
                remaining--
            }
        }
    }

    private fun contrastRatio(foreground: Color, background: Color): Double {
        val l1 = relativeLuminance(foreground)
        val l2 = relativeLuminance(background)
        val lighter = maxOf(l1, l2)
        val darker = minOf(l1, l2)
        return (lighter + 0.05) / (darker + 0.05)
    }

    private fun relativeLuminance(color: Color): Double {
        val r = linearizeChannel(color.red.toDouble())
        val g = linearizeChannel(color.green.toDouble())
        val b = linearizeChannel(color.blue.toDouble())
        return 0.2126 * r + 0.7152 * g + 0.0722 * b
    }

    private fun linearizeChannel(channel: Double): Double =
        if (channel <= 0.03928) {
            channel / 12.92
        } else {
            ((channel + 0.055) / 1.055).pow(2.4)
        }
}
