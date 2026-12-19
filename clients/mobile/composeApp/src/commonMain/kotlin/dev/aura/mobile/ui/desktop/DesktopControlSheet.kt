package dev.aura.mobile.ui.desktop

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp

data class DesktopPreviewFrameState(
    val sessionId: String,
    val seq: Long,
    val width: Int,
    val height: Int,
    val stepLabel: String = "",
    val crosshairX: Int? = null,
    val crosshairY: Int? = null,
)

data class DesktopSessionUiState(
    val sessionId: String,
    val targetKind: String,
    val state: String,
    val focusedApp: String = "",
    val stepCount: Int = 0,
    val maxSteps: Int = 60,
    val latestFrame: DesktopPreviewFrameState? = null,
)

data class DesktopCommitApprovalState(
    val approvalId: String,
    val sessionId: String,
    val operationId: String,
    val targetSummary: String,
    val appId: String,
    val screenshotArtifactId: String = "",
)

@Composable
fun DesktopControlSheet(
    state: DesktopSessionUiState,
    onTogglePause: (Boolean) -> Unit,
    onPanicAbort: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val isPaused = state.state == "paused_owner"
    val isAborted = state.state == "aborted_panic"

    Surface(
        modifier = modifier.fillMaxWidth(),
        shape = RoundedCornerShape(16.dp),
        tonalElevation = 4.dp,
    ) {
        Column(
            modifier = Modifier.padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Column {
                    Text(
                        text = if (state.targetKind == "node") "Live Desktop Control" else "Virtual Desktop",
                        style = MaterialTheme.typography.titleMedium,
                        fontWeight = FontWeight.SemiBold,
                    )
                    Text(
                        text = "${state.focusedApp.ifBlank { state.targetKind }} • Step ${state.stepCount}/${state.maxSteps}",
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                    )
                }
                Text(
                    text = state.state.uppercase(),
                    style = MaterialTheme.typography.labelSmall,
                    color = if (isAborted) Color(0xFFDC2626) else MaterialTheme.colorScheme.primary,
                    fontWeight = FontWeight.Bold,
                )
            }

            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .height(200.dp)
                    .background(Color(0xFF111827), RoundedCornerShape(12.dp))
                    .border(1.dp, Color(0xFF374151), RoundedCornerShape(12.dp)),
                contentAlignment = Alignment.Center,
            ) {
                val frame = state.latestFrame
                if (frame == null) {
                    Text(
                        text = "Waiting for masked preview frame...",
                        style = MaterialTheme.typography.bodySmall,
                        color = Color(0xFF9CA3AF),
                    )
                } else {
                    Column(horizontalAlignment = Alignment.CenterHorizontally) {
                        Text(
                            text = "Masked Preview #${frame.seq} (${frame.width}x${frame.height})",
                            style = MaterialTheme.typography.labelMedium,
                            color = Color.White,
                        )
                        if (frame.stepLabel.isNotBlank()) {
                            Spacer(modifier = Modifier.height(4.dp))
                            Text(
                                text = frame.stepLabel,
                                style = MaterialTheme.typography.bodySmall,
                                color = Color(0xFFD1D5DB),
                            )
                        }
                        if (frame.crosshairX != null && frame.crosshairY != null) {
                            Spacer(modifier = Modifier.height(4.dp))
                            Text(
                                text = "Target (${frame.crosshairX}, ${frame.crosshairY})",
                                style = MaterialTheme.typography.labelSmall,
                                color = Color(0xFFEF4444),
                            )
                        }
                    }
                }
            }

            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                OutlinedButton(
                    onClick = { onTogglePause(!isPaused) },
                    enabled = !isAborted,
                    modifier = Modifier.weight(1f),
                ) {
                    Text(if (isPaused) "Resume Aura" else "Take Over")
                }

                Button(
                    onClick = onPanicAbort,
                    enabled = !isAborted,
                    colors = ButtonDefaults.buttonColors(
                        containerColor = Color(0xFFDC2626),
                        contentColor = Color.White,
                    ),
                    modifier = Modifier.weight(1f),
                ) {
                    Text("Panic Stop")
                }
            }
        }
    }
}

@Composable
fun DesktopCommitApprovalCard(
    approval: DesktopCommitApprovalState,
    onApprove: () -> Unit,
    onDeny: () -> Unit,
    modifier: Modifier = Modifier,
) {
    Surface(
        modifier = modifier
            .fillMaxWidth()
            .border(1.dp, Color(0xFFEF4444), RoundedCornerShape(14.dp)),
        shape = RoundedCornerShape(14.dp),
        tonalElevation = 2.dp,
    ) {
        Column(
            modifier = Modifier.padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Text(
                text = "Owner Confirmation Required",
                style = MaterialTheme.typography.titleSmall,
                color = Color(0xFFDC2626),
                fontWeight = FontWeight.Bold,
            )
            Text(
                text = "${approval.operationId} • ${approval.appId}",
                style = MaterialTheme.typography.labelMedium,
            )
            Text(
                text = approval.targetSummary,
                style = MaterialTheme.typography.bodyMedium,
            )
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                OutlinedButton(
                    onClick = onDeny,
                    modifier = Modifier.weight(1f),
                ) {
                    Text("Deny")
                }
                Button(
                    onClick = onApprove,
                    modifier = Modifier.weight(1f),
                ) {
                    Text("Approve Once")
                }
            }
        }
    }
}
