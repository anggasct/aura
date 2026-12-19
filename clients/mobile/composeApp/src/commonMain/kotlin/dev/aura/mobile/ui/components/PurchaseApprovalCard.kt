package dev.aura.mobile.ui.components

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Button
import androidx.compose.material3.Card
import androidx.compose.material3.CardDefaults
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import dev.aura.mobile.protocol.PurchaseApprovalCardPayload

@Composable
fun PurchaseApprovalCard(
    payload: PurchaseApprovalCardPayload,
    advisoryNote: String? = null,
    submitting: Boolean = false,
    onAuthenticateAndPay: () -> Unit,
    onDecline: () -> Unit,
    modifier: Modifier = Modifier,
) {
    Card(
        modifier = modifier.fillMaxWidth(),
        shape = RoundedCornerShape(16.dp),
        colors = CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.surfaceContainerLow),
    ) {
        Column(
            modifier = Modifier.fillMaxWidth().padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Column(modifier = Modifier.weight(1f)) {
                    Text(
                        text = payload.merchantName,
                        style = MaterialTheme.typography.titleMedium,
                        fontWeight = FontWeight.SemiBold,
                    )
                    Text(
                        text = payload.merchantDomain,
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                    )
                }
                Surface(
                    shape = RoundedCornerShape(999.dp),
                    color = MaterialTheme.colorScheme.secondaryContainer,
                ) {
                    Text(
                        text = if (payload.checkoutMode == "connector") "Connector" else "Isolated Browser",
                        style = MaterialTheme.typography.labelSmall,
                        modifier = Modifier.padding(horizontal = 10.dp, vertical = 4.dp),
                    )
                }
            }

            if (payload.tainted) {
                Surface(
                    shape = RoundedCornerShape(8.dp),
                    color = MaterialTheme.colorScheme.errorContainer,
                ) {
                    Text(
                        text = "Session viewed untrusted content — verify merchant and total before authenticating.",
                        style = MaterialTheme.typography.labelSmall,
                        color = MaterialTheme.colorScheme.onErrorContainer,
                        modifier = Modifier.fillMaxWidth().padding(10.dp),
                    )
                }
            }

            Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                Text(
                    text = formatMinorAmount(payload.totalMinor, payload.currency),
                    style = MaterialTheme.typography.headlineMedium,
                    fontWeight = FontWeight.Bold,
                )
                Text(
                    text = "Single-use virtual card cap: ${formatMinorAmount(payload.maxChargeMinor, payload.currency)} · TTL ${payload.cardTtlSeconds / 60}m",
                    style = MaterialTheme.typography.labelSmall,
                    color = MaterialTheme.colorScheme.primary,
                )
            }

            HorizontalDivider()

            Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                PurchaseAmountRow("Subtotal", payload.subtotalMinor, payload.currency)
                if (payload.shippingMinor > 0L) {
                    PurchaseAmountRow("Shipping", payload.shippingMinor, payload.currency)
                }
                if (payload.taxMinor > 0L) {
                    PurchaseAmountRow("Tax", payload.taxMinor, payload.currency)
                }
                if (payload.feesMinor > 0L) {
                    PurchaseAmountRow("Fees", payload.feesMinor, payload.currency)
                }
            }

            if (payload.lineItems.isNotEmpty()) {
                HorizontalDivider()
                Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    payload.lineItems.forEach { item ->
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.SpaceBetween,
                        ) {
                            Text(
                                text = "${item.quantity}x ${item.name}",
                                style = MaterialTheme.typography.bodySmall,
                                modifier = Modifier.weight(1f),
                            )
                            Text(
                                text = formatMinorAmount(item.totalMinor, payload.currency),
                                style = MaterialTheme.typography.bodySmall,
                            )
                        }
                    }
                }
            }

            if (payload.shippingAddressSummary.isNotBlank() || payload.returnPolicySummary.isNotBlank()) {
                HorizontalDivider()
                if (payload.shippingAddressSummary.isNotBlank()) {
                    Text(
                        text = "Ship to: ${payload.shippingAddressSummary}",
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                    )
                }
                if (payload.returnPolicySummary.isNotBlank()) {
                    Text(
                        text = "Returns: ${payload.returnPolicySummary}",
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                    )
                }
            }

            if (payload.dailyLimitMinor > 0L || payload.monthlyLimitMinor > 0L) {
                HorizontalDivider()
                if (payload.dailyLimitMinor > 0L) {
                    BudgetProgressRow(
                        label = "Daily remaining",
                        remaining = payload.dailyRemainingMinor,
                        limit = payload.dailyLimitMinor,
                        currency = payload.currency,
                    )
                }
                if (payload.monthlyLimitMinor > 0L) {
                    BudgetProgressRow(
                        label = "Monthly remaining",
                        remaining = payload.monthlyRemainingMinor,
                        limit = payload.monthlyLimitMinor,
                        currency = payload.currency,
                    )
                }
            }

            if (!advisoryNote.isNullOrBlank()) {
                Surface(
                    shape = RoundedCornerShape(8.dp),
                    color = MaterialTheme.colorScheme.surfaceVariant,
                ) {
                    Text(
                        text = "Advisory: $advisoryNote",
                        style = MaterialTheme.typography.labelSmall,
                        modifier = Modifier.fillMaxWidth().padding(10.dp),
                    )
                }
            }

            Spacer(modifier = Modifier.height(4.dp))

            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                OutlinedButton(
                    onClick = onDecline,
                    enabled = !submitting,
                    modifier = Modifier.weight(1f),
                ) {
                    Text("Decline")
                }
                Button(
                    onClick = onAuthenticateAndPay,
                    enabled = !submitting,
                    modifier = Modifier.weight(1.4f),
                ) {
                    Text("Authenticate & Pay")
                }
            }
        }
    }
}

@Composable
private fun PurchaseAmountRow(label: String, amountMinor: Long, currency: String) {
    Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        Text(
            text = label,
            style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
        Text(
            text = formatMinorAmount(amountMinor, currency),
            style = MaterialTheme.typography.bodySmall,
        )
    }
}

@Composable
private fun BudgetProgressRow(label: String, remaining: Long, limit: Long, currency: String) {
    val usedFraction = if (limit > 0L) {
        ((limit - remaining).coerceIn(0L, limit).toFloat() / limit.toFloat())
    } else {
        1f
    }
    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Text(text = label, style = MaterialTheme.typography.labelSmall)
            Text(
                text = "${formatMinorAmount(remaining, currency)} / ${formatMinorAmount(limit, currency)}",
                style = MaterialTheme.typography.labelSmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
        }
        LinearProgressIndicator(
            progress = { usedFraction },
            modifier = Modifier.fillMaxWidth(),
        )
    }
}

private fun formatMinorAmount(minor: Long, currency: String): String {
    val sign = if (minor < 0L) "-" else ""
    val absVal = if (minor < 0L) -minor else minor
    val major = absVal / 100L
    val frac = (absVal % 100L).toString().padStart(2, '0')
    return "$sign$currency $major.$frac"
}
