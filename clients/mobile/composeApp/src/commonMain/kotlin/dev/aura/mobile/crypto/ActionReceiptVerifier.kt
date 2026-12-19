package dev.aura.mobile.crypto

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonArray
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

@Serializable
data class ActionReceiptPayload(
    val id: String = "",
    @SerialName("receipt_version") val receiptVersion: String = "",
    @SerialName("owner_id") val ownerId: String = "",
    @SerialName("effect_intent_id") val effectIntentId: String = "",
    @SerialName("grant_id") val grantId: String = "",
    @SerialName("actor_chain") val actorChain: List<String> = emptyList(),
    @SerialName("request_digest") val requestDigest: String = "",
    val outcome: String = "",
    @SerialName("settled_at") val settledAt: String = "",
    @SerialName("sig_alg") val sigAlg: String = "",
    @SerialName("signer_key_id") val signerKeyId: String = "",
    @SerialName("signer_pubkey_b64") val signerPubkeyB64: String = "",
    @SerialName("signature_b64") val signatureB64: String = "",
    @SerialName("created_at") val createdAt: String = "",
)

data class ReceiptVerificationOutcome(
    val verified: Boolean,
    val canonicalJson: String = "",
    val reason: String = "",
)

object ActionReceiptVerifier {
    const val RECEIPT_VERSION_V1 = "aura-receipt.v1"

    fun canonicalizeJcs(element: JsonElement): String = when (element) {
        is JsonNull -> "null"
        is JsonPrimitive -> canonicalPrimitive(element)
        is JsonArray -> element.joinToString(prefix = "[", postfix = "]", separator = ",") {
            canonicalizeJcs(it)
        }
        is JsonObject -> element.entries
            .sortedWith(compareBy { utf16CodeUnitKey(it.key) })
            .joinToString(prefix = "{", postfix = "}", separator = ",") { (k, v) ->
                "${encodeJcsString(k)}:${canonicalizeJcs(v)}"
            }
    }

    fun canonicalReceiptBytes(receipt: ActionReceiptPayload): ByteArray {
        val obj = buildJsonObject {
            put("receipt_version", receipt.receiptVersion)
            put("effect_intent_id", receipt.effectIntentId)
            put("grant_id", receipt.grantId)
            put(
                "actor_chain",
                buildJsonArray {
                    receipt.actorChain.forEach { add(JsonPrimitive(it)) }
                },
            )
            put("request_digest", receipt.requestDigest)
            put("outcome", receipt.outcome)
            put("settled_at", receipt.settledAt)
        }
        return canonicalizeJcs(obj).encodeToByteArray()
    }

    fun verify(
        receipt: ActionReceiptPayload,
        trustedPublicKeysByKeyId: Map<String, Pair<String, ByteArray>> = emptyMap(),
    ): ReceiptVerificationOutcome {
        if (receipt.receiptVersion != RECEIPT_VERSION_V1) {
            return ReceiptVerificationOutcome(false, reason = "unsupported receipt_version: ${receipt.receiptVersion}")
        }
        if (receipt.effectIntentId.isBlank() ||
            receipt.requestDigest.isBlank() ||
            receipt.outcome.isBlank() ||
            receipt.settledAt.isBlank()
        ) {
            return ReceiptVerificationOutcome(false, reason = "receipt missing required fields")
        }
        if (receipt.signerKeyId.isBlank() || receipt.sigAlg.isBlank() || receipt.signatureB64.isBlank()) {
            return ReceiptVerificationOutcome(false, reason = "receipt missing signature metadata")
        }

        val canonicalBytes = canonicalReceiptBytes(receipt)
        val canonicalText = canonicalBytes.decodeToString()
        val sigBytes = runCatching { PlatformCrypto.base64UrlDecode(receipt.signatureB64) }.getOrNull()
            ?: return ReceiptVerificationOutcome(false, canonicalText, "invalid signature_b64 encoding")

        val pinned = trustedPublicKeysByKeyId[receipt.signerKeyId]
        val (effectiveAlg, pubBytes) = if (pinned != null) {
            if (!pinned.first.equals(receipt.sigAlg, ignoreCase = true)) {
                return ReceiptVerificationOutcome(false, canonicalText, "signer algorithm mismatch")
            }
            pinned.first.lowercase() to pinned.second
        } else {
            if (receipt.signerPubkeyB64.isBlank()) {
                return ReceiptVerificationOutcome(false, canonicalText, "unknown signer_key_id: ${receipt.signerKeyId}")
            }
            val decodedPub = runCatching { PlatformCrypto.base64UrlDecode(receipt.signerPubkeyB64) }.getOrNull()
                ?: return ReceiptVerificationOutcome(false, canonicalText, "invalid signer_pubkey_b64 encoding")
            receipt.sigAlg.lowercase() to decodedPub
        }

        val ok = when (effectiveAlg) {
            "ed25519" -> PlatformCrypto.verifyEd25519(pubBytes, canonicalBytes, sigBytes)
            "ecdsa_p256" -> PlatformCrypto.verifyEcdsaP256Der(pubBytes, canonicalBytes, sigBytes)
            else -> return ReceiptVerificationOutcome(false, canonicalText, "unsupported sig_alg: $effectiveAlg")
        }
        return if (ok) {
            ReceiptVerificationOutcome(true, canonicalText, "verified")
        } else {
            ReceiptVerificationOutcome(false, canonicalText, "signature verification failed")
        }
    }

    private fun utf16CodeUnitKey(s: String): String = s

    private fun canonicalPrimitive(p: JsonPrimitive): String {
        if (p.isString) return encodeJcsString(p.content)
        val raw = p.content
        if (raw == "true" || raw == "false") return raw
        val longVal = raw.toLongOrNull()
        if (longVal != null) return longVal.toString()
        val dbl = raw.toDoubleOrNull() ?: return raw
        require(!dbl.isNaN() && !dbl.isInfinite()) { "non-finite JSON number" }
        if (dbl == 0.0) return "0"
        val asLong = dbl.toLong()
        if (dbl == asLong.toDouble() && dbl >= Long.MIN_VALUE.toDouble() && dbl <= Long.MAX_VALUE.toDouble()) {
            return asLong.toString()
        }
        return raw.removeSuffix(".0")
    }

    private fun encodeJcsString(s: String): String {
        val sb = StringBuilder(s.length + 2)
        sb.append('"')
        for (ch in s) {
            when (ch) {
                '"' -> sb.append("\\\"")
                '\\' -> sb.append("\\\\")
                '\b' -> sb.append("\\b")
                '\u000C' -> sb.append("\\f")
                '\n' -> sb.append("\\n")
                '\r' -> sb.append("\\r")
                '\t' -> sb.append("\\t")
                else -> {
                    if (ch.code < 0x20) {
                        sb.append("\\u")
                        sb.append(ch.code.toString(16).padStart(4, '0'))
                    } else {
                        sb.append(ch)
                    }
                }
            }
        }
        sb.append('"')
        return sb.toString()
    }
}
