package dev.aura.mobile.ui.components

import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.BottomSheetDefaults
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.ui.graphics.Color
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.LocalAuraColors

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun AuraModalBottomSheet(
    visible: Boolean,
    onDismiss: () -> Unit,
    content: @Composable ColumnScope.() -> Unit,
) {
    if (!visible) return
    val c = LocalAuraColors.current
    val sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true)
    ModalBottomSheet(
        onDismissRequest = onDismiss,
        sheetState = sheetState,
        shape = RoundedCornerShape(topStart = AuraRadius.Xl, topEnd = AuraRadius.Xl),
        containerColor = c.bg,
        contentColor = c.ink,
        scrimColor = Color.Black.copy(alpha = if (c.isDark) 0.56f else 0.34f),
        contentWindowInsets = { WindowInsets.ime.union(WindowInsets.navigationBars) },
        dragHandle = {
            BottomSheetDefaults.DragHandle(color = c.hairlineStrong)
        },
        content = content,
    )
}
