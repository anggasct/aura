package dev.aura.mobile.ui.components

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Icon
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
import androidx.compose.ui.unit.dp
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.DeliveryModeOptions
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.LocalAuraColors

@Composable
fun DeliveryModeSelector(
    selected: String,
    onSelect: (String) -> Unit,
    modifier: Modifier = Modifier,
) {
    val c = LocalAuraColors.current
    Column(
        modifier = modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Text(
            text = "While Aura is replying",
            style = MaterialTheme.typography.labelLarge,
            color = c.ink2,
            modifier = Modifier.padding(bottom = 2.dp),
        )
        DeliveryModeOptions.forEach { option ->
            val isSelected = selected.equals(option.mode, ignoreCase = true)
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .heightIn(min = 52.dp)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(if (isSelected) c.surface2 else c.surface)
                    .border(1.dp, if (isSelected) c.hairlineStrong else c.hairline, RoundedCornerShape(AuraRadius.Md))
                    .semantics { this.selected = isSelected }
                    .clickable(role = Role.RadioButton) { onSelect(option.mode) }
                    .padding(horizontal = 14.dp, vertical = 10.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                Column(
                    modifier = Modifier.weight(1f),
                    verticalArrangement = Arrangement.spacedBy(2.dp),
                ) {
                    Text(
                        text = option.title,
                        style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold),
                        color = c.ink,
                    )
                    Text(
                        text = option.subtitle,
                        style = MaterialTheme.typography.labelMedium,
                        color = c.ink3,
                    )
                }
                Box(modifier = Modifier.size(20.dp), contentAlignment = Alignment.Center) {
                    if (isSelected) {
                        Icon(AuraIcons.Check, contentDescription = null, tint = c.ink, modifier = Modifier.size(18.dp))
                    }
                }
            }
        }
    }
}
