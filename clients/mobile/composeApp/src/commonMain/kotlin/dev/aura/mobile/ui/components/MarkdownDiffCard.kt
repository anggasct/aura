package dev.aura.mobile.ui.components

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.DisableSelection
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.theme.AuraColors
import dev.aura.mobile.ui.theme.AuraTouchTarget
import kotlinx.coroutines.delay

enum class DiffLineKind {
    ADD,
    DEL,
    HUNK,
    CONTEXT,
}

fun classifyDiffLine(line: String): DiffLineKind = when {
    line.startsWith("+++") || line.startsWith("---") || line.startsWith("@@") -> DiffLineKind.HUNK
    line.startsWith("+") -> DiffLineKind.ADD
    line.startsWith("-") -> DiffLineKind.DEL
    else -> DiffLineKind.CONTEXT
}

@Composable
internal fun AuraDiffCard(
    code: String,
    style: TextStyle,
    c: AuraColors,
    onCopyCode: (String) -> Unit,
) {
    val haptics = LocalHapticFeedback.current
    var copied by remember(code) { mutableStateOf(false) }

    LaunchedEffect(copied) {
        if (copied) {
            delay(1_500L)
            copied = false
        }
    }

    val lines = remember(code) { code.replace("\r\n", "\n").split('\n') }
    val addBg = c.ok.copy(alpha = if (c.isDark) 0.16f else 0.10f)
    val delBg = c.dangerBg
    val hunkBg = c.surface2

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(vertical = 4.dp)
            .clip(RoundedCornerShape(10.dp))
            .background(c.surface)
            .border(1.dp, c.hairline, RoundedCornerShape(10.dp)),
    ) {
        DisableSelection {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(start = 12.dp, end = 4.dp),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    text = "diff",
                    fontFamily = FontFamily.Monospace,
                    fontSize = 11.sp,
                    color = c.ink3,
                )
                Box(
                    modifier = Modifier
                        .defaultMinSize(minWidth = AuraTouchTarget, minHeight = AuraTouchTarget)
                        .clickable(role = Role.Button) {
                            haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                            onCopyCode(code)
                            copied = true
                        },
                    contentAlignment = Alignment.Center,
                ) {
                    Row(
                        modifier = Modifier
                            .clip(RoundedCornerShape(8.dp))
                            .padding(horizontal = 8.dp, vertical = 5.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(4.dp),
                    ) {
                        Icon(
                            imageVector = if (copied) AuraIcons.Check else AuraIcons.Copy,
                            contentDescription = if (copied) "Copied" else "Copy diff",
                            tint = if (copied) c.ok else c.ink2,
                            modifier = Modifier.size(12.dp),
                        )
                        Text(
                            text = if (copied) "Copied" else "Copy",
                            style = MaterialTheme.typography.labelSmall,
                            color = if (copied) c.ok else c.ink2,
                        )
                    }
                }
            }
        }
        HorizontalDivider(color = c.hairline)
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .horizontalScroll(rememberScrollState())
                .padding(vertical = 8.dp),
        ) {
            Column(modifier = Modifier.width(IntrinsicSize.Max)) {
                lines.forEach { line ->
                    val kind = classifyDiffLine(line)
                    val bg = when (kind) {
                        DiffLineKind.ADD -> addBg
                        DiffLineKind.DEL -> delBg
                        DiffLineKind.HUNK -> hunkBg
                        DiffLineKind.CONTEXT -> Color.Transparent
                    }
                    val fg = when (kind) {
                        DiffLineKind.ADD -> c.ok
                        DiffLineKind.DEL -> c.danger
                        DiffLineKind.HUNK -> c.ink2
                        DiffLineKind.CONTEXT -> c.ink
                    }
                    Text(
                        text = line.ifEmpty { " " },
                        style = style.copy(color = fg),
                        softWrap = false,
                        modifier = Modifier
                            .fillMaxWidth()
                            .background(bg)
                            .padding(horizontal = 12.dp, vertical = 1.dp),
                    )
                }
            }
        }
    }
}
