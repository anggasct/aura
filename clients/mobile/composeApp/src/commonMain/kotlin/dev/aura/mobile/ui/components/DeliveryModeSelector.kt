package dev.aura.mobile.ui.components

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import dev.aura.mobile.ui.state.DeliveryModeOptions
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.LocalAuraColors

@Composable
fun <T> AuraSegmentedControl(
    options: List<Pair<T, String>>,
    selected: T,
    onSelect: (T) -> Unit,
    modifier: Modifier = Modifier,
) {
    val c = LocalAuraColors.current
    Row(
        modifier = modifier
            .fillMaxWidth()
            .heightIn(min = 48.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = 48.dp),
            horizontalArrangement = Arrangement.spacedBy(0.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            options.forEachIndexed { idx, (value, label) ->
                val isSelected = value == selected
                val trackShape = when {
                    options.size == 1 -> RoundedCornerShape(AuraRadius.Sm)
                    idx == 0 -> RoundedCornerShape(topStart = AuraRadius.Sm, bottomStart = AuraRadius.Sm)
                    idx == options.lastIndex -> RoundedCornerShape(topEnd = AuraRadius.Sm, bottomEnd = AuraRadius.Sm)
                    else -> RoundedCornerShape(0.dp)
                }
                Box(
                    modifier = Modifier
                        .weight(1f)
                        .heightIn(min = 48.dp)
                        .semantics { this.selected = isSelected }
                        .clickable(role = Role.RadioButton) { onSelect(value) },
                    contentAlignment = Alignment.Center,
                ) {
                    Box(
                        modifier = Modifier
                            .fillMaxWidth()
                            .height(36.dp)
                            .clip(trackShape)
                            .background(c.surface2)
                            .padding(
                                start = if (idx == 0) 3.dp else 1.5.dp,
                                end = if (idx == options.lastIndex) 3.dp else 1.5.dp,
                                top = 3.dp,
                                bottom = 3.dp,
                            ),
                        contentAlignment = Alignment.Center,
                    ) {
                        Box(
                            modifier = Modifier
                                .fillMaxWidth()
                                .height(30.dp)
                                .clip(RoundedCornerShape(6.dp))
                                .background(if (isSelected) c.surface else c.surface2)
                                .then(
                                    if (isSelected) {
                                        Modifier.border(1.dp, c.hairlineStrong, RoundedCornerShape(6.dp))
                                    } else {
                                        Modifier
                                    },
                                )
                                .padding(horizontal = 6.dp),
                            contentAlignment = Alignment.Center,
                        ) {
                            Text(
                                text = label,
                                style = MaterialTheme.typography.labelMedium.copy(
                                    fontWeight = if (isSelected) FontWeight.SemiBold else FontWeight.Medium,
                                ),
                                color = if (isSelected) c.ink else c.ink2,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                            )
                        }
                    }
                }
            }
        }
    }
}

@Composable
fun DeliveryModeSelector(
    selected: String,
    onSelect: (String) -> Unit,
    modifier: Modifier = Modifier,
) {
    val c = LocalAuraColors.current
    val normalized = selected.trim().lowercase()
    val activeOption = DeliveryModeOptions.firstOrNull { it.mode.equals(normalized, ignoreCase = true) }
        ?: DeliveryModeOptions.first()

    Column(
        modifier = modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        Text(
            text = "While Aura is replying",
            style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.Medium),
            color = c.ink,
        )
        AuraSegmentedControl(
            options = DeliveryModeOptions.map { it.mode to it.title },
            selected = activeOption.mode,
            onSelect = onSelect,
        )
        Text(
            text = activeOption.subtitle,
            style = MaterialTheme.typography.labelMedium,
            color = c.ink3,
        )
    }
}
