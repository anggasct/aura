package dev.aura.mobile.ui.components

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import dev.aura.mobile.ui.state.DeliveryModeOptions
import dev.aura.mobile.ui.theme.LocalAuraColors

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
            options = DeliveryModeOptions.map { AuraSegmentOption(it.mode, it.title) },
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
