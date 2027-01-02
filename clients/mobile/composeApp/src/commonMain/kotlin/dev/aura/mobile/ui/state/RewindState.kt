package dev.aura.mobile.ui.state

import androidx.compose.runtime.Immutable
import dev.aura.mobile.protocol.RewindCheckpointSummary
import dev.aura.mobile.protocol.WorkspaceCheckpointDiff

@Immutable
data class RewindSheetState(
    val sessionId: String,
    val checkpoints: List<RewindCheckpointSummary> = emptyList(),
    val loading: Boolean = false,
    val error: String? = null,
    val selectedCheckpointId: String? = null,
    val mode: String = "both",
    val previewLoading: Boolean = false,
    val previewDiff: WorkspaceCheckpointDiff? = null,
    val previewError: String? = null,
)
