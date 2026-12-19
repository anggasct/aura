package dev.aura.mobile.protocol

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

@Serializable
data class PurchaseLineItem(
    val name: String,
    val sku: String = "",
    val quantity: Int = 1,
    @SerialName("unit_price_minor") val unitPriceMinor: Long = 0L,
    @SerialName("total_minor") val totalMinor: Long = 0L,
)

@Serializable
data class PurchaseApprovalCardPayload(
    @SerialName("order_id") val orderId: String,
    @SerialName("order_digest") val orderDigest: String,
    @SerialName("merchant_name") val merchantName: String,
    @SerialName("merchant_domain") val merchantDomain: String,
    @SerialName("merchant_mcc") val merchantMcc: String = "",
    @SerialName("checkout_mode") val checkoutMode: String = "browser",
    val currency: String = "USD",
    @SerialName("subtotal_minor") val subtotalMinor: Long = 0L,
    @SerialName("shipping_minor") val shippingMinor: Long = 0L,
    @SerialName("tax_minor") val taxMinor: Long = 0L,
    @SerialName("fees_minor") val feesMinor: Long = 0L,
    @SerialName("total_minor") val totalMinor: Long = 0L,
    @SerialName("max_charge_minor") val maxChargeMinor: Long = 0L,
    @SerialName("card_ttl_seconds") val cardTtlSeconds: Long = 900L,
    @SerialName("line_items") val lineItems: List<PurchaseLineItem> = emptyList(),
    @SerialName("shipping_address_summary") val shippingAddressSummary: String = "",
    @SerialName("estimated_delivery") val estimatedDelivery: String = "",
    @SerialName("return_policy_summary") val returnPolicySummary: String = "",
    val tainted: Boolean = false,
    @SerialName("taint_source") val taintSource: String = "",
    @SerialName("daily_limit_minor") val dailyLimitMinor: Long = 0L,
    @SerialName("daily_remaining_minor") val dailyRemainingMinor: Long = 0L,
    @SerialName("monthly_limit_minor") val monthlyLimitMinor: Long = 0L,
    @SerialName("monthly_remaining_minor") val monthlyRemainingMinor: Long = 0L,
    @SerialName("expires_at") val expiresAt: String = "",
)
