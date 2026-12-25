package dev.aura.mobile.ui.components

import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import dev.aura.mobile.protocol.BudgetLimitFailure

@Immutable
data class BudgetLimitCardPresentation(
    val title: String,
    val body: String,
    val primaryLabel: String,
    val secondaryLabel: String,
    val canRaiseDirectly: Boolean,
    val raisedLimitMicros: Long?,
    val configFieldKey: String?,
)

fun formatUsdAmountFromMicros(micros: Long): String {
    val safe = micros.coerceAtLeast(0L)
    val cents = (safe + 5_000L) / 10_000L
    val whole = cents / 100L
    val remCents = cents % 100L
    return if (remCents == 0L) {
        "$$whole"
    } else {
        "$$whole.${remCents.toString().padStart(2, '0')}"
    }
}

fun resolveBudgetLimitCardPresentation(
    failure: BudgetLimitFailure,
): BudgetLimitCardPresentation {
    val provider = failure.provider.trim().ifBlank { "your AI" }
    val normalizedReason = failure.reason.trim().lowercase()
    val hasLimit = failure.limitMicros > 0L
    val currentLabel = if (hasLimit) formatUsdAmountFromMicros(failure.limitMicros) else null
    val doubledMicros = if (hasLimit) failure.limitMicros.coerceAtMost(Long.MAX_VALUE / 2L) * 2L else null
    val doubledLabel = doubledMicros?.let(::formatUsdAmountFromMicros)

    return when (normalizedReason) {
        "daily" -> {
            val title = if (currentLabel != null) {
                "Today's $currentLabel limit is reached"
            } else {
                "Today's limit is reached"
            }
            val body = "Nothing more goes to $provider until midnight unless you allow it. Your message is kept."
            if (doubledMicros != null && doubledLabel != null) {
                BudgetLimitCardPresentation(
                    title = title,
                    body = body,
                    primaryLabel = "Raise to $doubledLabel a day",
                    secondaryLabel = "Not now",
                    canRaiseDirectly = true,
                    raisedLimitMicros = doubledMicros,
                    configFieldKey = "daily_budget_micros",
                )
            } else {
                BudgetLimitCardPresentation(
                    title = title,
                    body = body,
                    primaryLabel = "Open Budget settings",
                    secondaryLabel = "Not now",
                    canRaiseDirectly = false,
                    raisedLimitMicros = null,
                    configFieldKey = null,
                )
            }
        }
        "monthly" -> {
            val title = if (currentLabel != null) {
                "This month's $currentLabel limit is reached"
            } else {
                "This month's limit is reached"
            }
            val body = "Nothing more goes to $provider until next month unless you allow it. Your message is kept."
            if (doubledMicros != null && doubledLabel != null) {
                BudgetLimitCardPresentation(
                    title = title,
                    body = body,
                    primaryLabel = "Raise to $doubledLabel a month",
                    secondaryLabel = "Not now",
                    canRaiseDirectly = true,
                    raisedLimitMicros = doubledMicros,
                    configFieldKey = "monthly_budget_micros",
                )
            } else {
                BudgetLimitCardPresentation(
                    title = title,
                    body = body,
                    primaryLabel = "Open Budget settings",
                    secondaryLabel = "Not now",
                    canRaiseDirectly = false,
                    raisedLimitMicros = null,
                    configFieldKey = null,
                )
            }
        }
        else -> BudgetLimitCardPresentation(
            title = "A spending limit stopped this",
            body = "Your message is kept. Adjust your limits in Settings, Budget.",
            primaryLabel = "Open Budget settings",
            secondaryLabel = "Not now",
            canRaiseDirectly = false,
            raisedLimitMicros = null,
            configFieldKey = null,
        )
    }
}

@Composable
fun BudgetLimitChatCard(
    failure: BudgetLimitFailure,
    busy: Boolean,
    onRaiseLimit: () -> Unit,
    onOpenBudgetSettings: () -> Unit,
    onDismiss: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val presentation = remember(failure) { resolveBudgetLimitCardPresentation(failure) }
    AttentionCard(
        model = AttentionCardModel(
            kind = AttentionCardKind.Permission,
            badgeLabel = "Spending limit",
            title = presentation.title,
            body = presentation.body,
            primaryAction = AttentionAction(
                label = presentation.primaryLabel,
                busy = busy,
                busyLabel = if (presentation.canRaiseDirectly) "Updating limit…" else null,
                onClick = if (presentation.canRaiseDirectly) onRaiseLimit else onOpenBudgetSettings,
            ),
            secondaryActions = listOf(
                AttentionSecondaryAction(
                    label = presentation.secondaryLabel,
                    style = AttentionSecondaryStyle.Line,
                    disabled = busy,
                    onClick = onDismiss,
                ),
            ),
        ),
        modifier = modifier,
    )
}
