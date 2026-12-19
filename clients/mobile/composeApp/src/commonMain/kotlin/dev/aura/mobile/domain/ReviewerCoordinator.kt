package dev.aura.mobile.domain

import dev.aura.mobile.crypto.AuraCrypto
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.protocol.ReviewerPauseResult
import dev.aura.mobile.protocol.ReviewerResumeRequest
import dev.aura.mobile.protocol.ReviewerRuleUndoResult
import dev.aura.mobile.protocol.UnlockProof
import dev.aura.mobile.security.HardwareKeyStore
import dev.aura.mobile.security.SecureCredentialStore

class ReviewerCoordinator(
    private val api: AuraApiClient,
    private val hardwareKeyStore: HardwareKeyStore,
    private val credentialStore: SecureCredentialStore,
) {
    suspend fun pause(): ReviewerPauseResult {
        val paired = requireNotNull(credentialStore.load()) { "device not paired" }
        return api.pauseReviewer(paired.baseUrl, paired.credential)
    }

    suspend fun resumeWithBiometric(): ReviewerPauseResult {
        val paired = requireNotNull(credentialStore.load()) { "device not paired" }
        val challenge = api.createReviewerResumeChallenge(paired.baseUrl, paired.credential)
        val canonicalMessage = AuraCrypto.buildReviewerResumeMessage(
            deviceId = challenge.deviceId,
            nonce = challenge.nonce,
        )
        val sig = hardwareKeyStore.signApprovalUnlock(
            canonicalMessage = canonicalMessage,
            promptTitle = "Resume Action Reviewer",
            promptSubtitle = "Verify hardware key to re-enable automated approvals",
        )
        val proof = UnlockProof(
            nonce = challenge.nonce,
            sigFormat = sig.sigFormat,
            signatureB64 = sig.signatureB64,
        )
        return api.resumeReviewer(
            baseUrl = paired.baseUrl,
            credential = paired.credential,
            request = ReviewerResumeRequest(unlockProof = proof),
        )
    }

    suspend fun undoRule(ruleId: String, reason: String = ""): ReviewerRuleUndoResult {
        val paired = requireNotNull(credentialStore.load()) { "device not paired" }
        return api.undoReviewerRule(
            baseUrl = paired.baseUrl,
            credential = paired.credential,
            ruleId = ruleId,
            reason = reason,
        )
    }
}
