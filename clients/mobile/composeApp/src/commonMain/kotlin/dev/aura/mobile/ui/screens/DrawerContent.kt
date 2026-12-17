package dev.aura.mobile.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.AuraUiState
import dev.aura.mobile.ui.theme.LocalAuraColors

@Composable
fun DrawerContent(
    state: AuraUiState,
    onNewSession: () -> Unit,
    onOpenInbox: () -> Unit,
    onSelectPersona: (String) -> Unit,
    onSelectSession: (SessionSummary) -> Unit,
    onRenameSession: (SessionSummary) -> Unit,
    onOpenSettings: () -> Unit,
) {
    val c = LocalAuraColors.current
    var query by remember { mutableStateOf("") }
    val filtered = remember(state.sessions, query) {
        val q = query.trim().lowercase()
        if (q.isEmpty()) {
            state.sessions
        } else {
            state.sessions.filter {
                it.title.lowercase().contains(q) ||
                    it.id.lowercase().contains(q) ||
                    it.agentId.lowercase().contains(q) ||
                    it.origin.lowercase().contains(q)
            }
        }
    }

    Column(
        modifier = Modifier
            .fillMaxHeight()
            .width(312.dp)
            .background(c.bg)
            .statusBarsPadding()
            .navigationBarsPadding(),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 16.dp, vertical = 10.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Text(
                text = "Aura",
                style = MaterialTheme.typography.headlineSmall,
                color = c.ink,
            )
            IconButton(onClick = onNewSession) {
                Icon(AuraIcons.EditNew, contentDescription = "New session", tint = c.ink2, modifier = Modifier.size(20.dp))
            }
        }

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 16.dp)
                .clip(RoundedCornerShape(10.dp))
                .background(c.surface)
                .padding(horizontal = 12.dp, vertical = 9.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Icon(AuraIcons.Search, contentDescription = null, tint = c.ink3, modifier = Modifier.size(15.dp))
            Box(modifier = Modifier.weight(1f)) {
                if (query.isEmpty()) {
                    Text("Search all channels", style = MaterialTheme.typography.bodyMedium, color = c.ink3)
                }
                BasicTextField(
                    value = query,
                    onValueChange = { query = it },
                    textStyle = MaterialTheme.typography.bodyMedium.copy(color = c.ink),
                    cursorBrush = SolidColor(c.ink),
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth(),
                )
            }
        }

        Spacer(modifier = Modifier.height(10.dp))

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 10.dp)
                .clip(RoundedCornerShape(10.dp))
                .clickable(onClick = onOpenInbox)
                .padding(horizontal = 10.dp, vertical = 11.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Text("Approvals & Inbox", style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium), color = c.ink)
            if (state.openApprovalsCount > 0) {
                Text(
                    text = "${state.openApprovalsCount} open",
                    style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                    color = c.warn,
                )
            }
        }

        Text(
            text = "Personas",
            style = MaterialTheme.typography.labelSmall,
            color = c.ink3,
            modifier = Modifier.padding(start = 18.dp, top = 12.dp, bottom = 8.dp),
        )

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 16.dp),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            listOf("main", "engineer", "reviewer", "researcher").forEach { persona ->
                val active = state.activePersona.equals(persona, ignoreCase = true)
                Box(
                    modifier = Modifier
                        .clip(RoundedCornerShape(8.dp))
                        .background(if (active) c.primaryBg else c.bg)
                        .border(1.dp, if (active) c.primaryBg else c.hairline, RoundedCornerShape(8.dp))
                        .clickable { onSelectPersona(persona) }
                        .padding(horizontal = 9.dp, vertical = 5.dp),
                ) {
                    Text(
                        text = persona.replaceFirstChar { it.uppercase() },
                        style = MaterialTheme.typography.labelMedium,
                        color = if (active) c.primaryFg else c.ink2,
                    )
                }
            }
        }

        Text(
            text = "History",
            style = MaterialTheme.typography.labelSmall,
            color = c.ink3,
            modifier = Modifier.padding(start = 18.dp, top = 16.dp, bottom = 6.dp),
        )

        LazyColumn(
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth()
                .padding(horizontal = 10.dp),
            verticalArrangement = Arrangement.spacedBy(2.dp),
        ) {
            items(items = filtered, key = { it.id }) { session ->
                val isCurrent = session.id == state.activeSessionId
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(10.dp))
                        .background(if (isCurrent) c.surface2 else c.bg)
                        .clickable { onSelectSession(session) }
                        .padding(start = 10.dp, end = 4.dp, top = 8.dp, bottom = 8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    Column(
                        modifier = Modifier.weight(1f),
                        verticalArrangement = Arrangement.spacedBy(3.dp),
                    ) {
                        Text(
                            text = sessionDisplayTitle(session),
                            style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                            color = c.ink,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            Text(
                                text = session.origin.ifBlank { "app" }.replaceFirstChar { it.uppercase() },
                                style = MaterialTheme.typography.labelSmall,
                                color = c.ink3,
                            )
                            Text(
                                text = session.agentId,
                                style = MaterialTheme.typography.labelSmall,
                                color = c.ink3,
                            )
                        }
                    }
                    IconButton(
                        onClick = { onRenameSession(session) },
                        modifier = Modifier.size(30.dp),
                    ) {
                        Icon(
                            AuraIcons.EditNew,
                            contentDescription = "Rename session",
                            tint = c.ink3,
                            modifier = Modifier.size(14.dp),
                        )
                    }
                }
            }
        }

        HorizontalDivider(color = c.hairline)
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .clickable(onClick = onOpenSettings)
                .padding(horizontal = 16.dp, vertical = 14.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Column {
                Text(
                    text = state.paired?.deviceName ?: "Owner",
                    style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
                    color = c.ink,
                )
                Text(
                    text = "Ed25519 verified",
                    style = MaterialTheme.typography.labelSmall,
                    color = c.ink3,
                )
            }
            Icon(AuraIcons.Settings, contentDescription = "Settings", tint = c.ink2, modifier = Modifier.size(19.dp))
        }
    }
}

private fun sessionDisplayTitle(session: SessionSummary): String {
    if (session.title.isNotBlank()) return session.title
    val tail = session.id.substringAfterLast('/')
    return "${session.agentId} · ${tail.take(16)}"
}
