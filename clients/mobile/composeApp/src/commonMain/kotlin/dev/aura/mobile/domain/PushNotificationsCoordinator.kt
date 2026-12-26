package dev.aura.mobile.domain

import dev.aura.mobile.crypto.AuraCrypto
import dev.aura.mobile.crypto.PlatformCrypto
import dev.aura.mobile.crypto.PushDeliveryDeduper
import dev.aura.mobile.crypto.WebPushCrypto
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.protocol.AppApiException
import dev.aura.mobile.protocol.ConfigDocumentResponse
import dev.aura.mobile.protocol.EncryptedPushPayload
import dev.aura.mobile.protocol.PushOptionsResponse
import dev.aura.mobile.protocol.PushRegistrationRequest
import dev.aura.mobile.security.PairedDeviceState
import dev.aura.mobile.security.SecureCredentialStore
import kotlinx.coroutines.CancellationException
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.contentOrNull

data class UnifiedPushDistributorInfo(
    val packageName: String,
    val displayName: String,
)

data class UnifiedPushEndpointResult(
    val url: String,
    val p256dh: String,
    val auth: String,
)

interface PlatformPushBridge {
    fun hasNotificationPermission(): Boolean
    fun isFirebaseConfigured(): Boolean
    fun firebaseProjectId(): String
    fun detectUnifiedPushDistributor(): UnifiedPushDistributorInfo?
    suspend fun getFirebaseToken(): String?
    suspend fun deleteFirebaseToken()
    suspend fun registerUnifiedPush(
        distributorPackage: String,
        vapidPublicKey: String,
    ): UnifiedPushEndpointResult?
    suspend fun unregisterUnifiedPush()
    fun scheduleWeeklyRefresh()
    fun scheduleRetryRefresh()
    fun cancelScheduledRefresh()
    fun clearDeduper() = Unit
}

object NoOpPlatformPushBridge : PlatformPushBridge {
    override fun hasNotificationPermission(): Boolean = false
    override fun isFirebaseConfigured(): Boolean = false
    override fun firebaseProjectId(): String = ""
    override fun detectUnifiedPushDistributor(): UnifiedPushDistributorInfo? = null
    override suspend fun getFirebaseToken(): String? = null
    override suspend fun deleteFirebaseToken() = Unit
    override suspend fun registerUnifiedPush(
        distributorPackage: String,
        vapidPublicKey: String,
    ): UnifiedPushEndpointResult? = null
    override suspend fun unregisterUnifiedPush() = Unit
    override fun scheduleWeeklyRefresh() = Unit
    override fun scheduleRetryRefresh() = Unit
    override fun cancelScheduledRefresh() = Unit
}

enum class PushUiStatus {
    READY_TO_ASK,
    ACTIVE,
    OFF_BY_OWNER,
    PERMISSION_DENIED,
    UNAVAILABLE,
    SERVICE_UNREACHABLE,
    GATEWAY_FORBIDDEN,
    REGISTRATION_LOST,
}

data class PushConsentDisclosure(
    val providerKind: String,
    val distributorName: String?,
    val summary: String,
    val learnMore: String,
)

data class PushAvailabilitySnapshot(
    val status: PushUiStatus,
    val disclosure: PushConsentDisclosure,
    val options: PushOptionsResponse? = null,
    val distributor: UnifiedPushDistributorInfo? = null,
)

data class ServerQuietHoursSnapshot(
    val loaded: Boolean = false,
    val enabled: Boolean = true,
    val start: String = "23:00",
    val end: String = "07:00",
    val timezone: String = "",
    val isFromDefault: Boolean = false,
    val canEdit: Boolean = false,
    val locked: Boolean = false,
)

sealed interface PushRegistrationResult {
    data class Registered(
        val updatedState: PairedDeviceState,
        val provider: String,
        val distributorName: String? = null,
    ) : PushRegistrationResult

    data object PermissionDenied : PushRegistrationResult
    data object ServiceUnreachable : PushRegistrationResult
    data object GatewayForbidden : PushRegistrationResult
    data object Unavailable : PushRegistrationResult
}

object PushCopy {
    const val PERMISSION_DENIED_TITLE = "Notifications are off on your phone"
    const val PERMISSION_DENIED_BODY = "Notifications are off on your phone. Until then, questions wait in Inbox."
    const val UNAVAILABLE_BODY = "This phone can't receive notifications while Aura is closed. Questions wait in Inbox."
    const val SERVICE_UNREACHABLE_BODY = "Couldn't turn on notifications. Aura tries again by itself."
    const val GATEWAY_FORBIDDEN_BODY = "Notifications through Aura's service are turned off on your computer."
    const val REGISTRATION_LOST_BODY = "Notifications don't reach this phone"
    const val OFF_BY_OWNER_BODY = "Off. Questions wait in Inbox."

    const val CONSENT_GATEWAY = "Messages pass through Aura's service and Google. Only this phone can read them."
    const val CONSENT_FCM = "Messages pass through Google. Only this phone can read them."
    fun consentUnifiedPush(distributorName: String): String =
        "Messages pass through ${distributorName.ifBlank { "your push app" }}. Only this phone can read them."

    const val LEARN_MORE_GATEWAY =
        "Aura's service sees your server's key, this phone's Google token, your server's address, and the time, size, and priority of each message. Google sees the token, and the time, size, and priority. Neither sees the title, text, event type, or reference."
    const val LEARN_MORE_FCM =
        "Google sees this phone's token, and the time, size, and priority of each message. It cannot see the title, text, event type, or reference."
    fun learnMoreUnifiedPush(distributorName: String): String =
        "${distributorName.ifBlank { "Your push app" }} sees your server's address, and the time, size, and priority of each encrypted message. It cannot see the title, text, event type, or reference."

    fun disclosureFor(providerKind: String, distributorName: String? = null): PushConsentDisclosure =
        when (providerKind) {
            "unifiedpush" -> {
                val label = distributorName?.trim()?.ifEmpty { null } ?: "UnifiedPush"
                PushConsentDisclosure(
                    providerKind = "unifiedpush",
                    distributorName = label,
                    summary = consentUnifiedPush(label),
                    learnMore = learnMoreUnifiedPush(label),
                )
            }
            "fcm" -> PushConsentDisclosure(
                providerKind = "fcm",
                distributorName = null,
                summary = CONSENT_FCM,
                learnMore = LEARN_MORE_FCM,
            )
            else -> PushConsentDisclosure(
                providerKind = "gateway",
                distributorName = null,
                summary = CONSENT_GATEWAY,
                learnMore = LEARN_MORE_GATEWAY,
            )
        }
}

fun parseServerQuietHoursSnapshot(
    doc: ConfigDocumentResponse?,
    hasConfigAdmin: Boolean,
): ServerQuietHoursSnapshot {
    if (doc == null) {
        return ServerQuietHoursSnapshot(loaded = false, canEdit = false)
    }
    val broadcastObj = doc.config["broadcast"] as? JsonObject
    val qhObj = broadcastObj?.get("quiet_hours") as? JsonObject
    val ownerObj = doc.config["owner"] as? JsonObject

    val enabled = (qhObj?.get("enabled") as? JsonPrimitive)?.booleanOrNull ?: true
    val start = (qhObj?.get("start") as? JsonPrimitive)?.contentOrNull?.trim().orEmpty().ifBlank { "23:00" }
    val end = (qhObj?.get("end") as? JsonPrimitive)?.contentOrNull?.trim().orEmpty().ifBlank { "07:00" }
    val ownerTz = (ownerObj?.get("timezone") as? JsonPrimitive)?.contentOrNull?.trim().orEmpty()
    val broadcastTz = (broadcastObj?.get("timezone") as? JsonPrimitive)?.contentOrNull?.trim().orEmpty()
    val tz = ownerTz.ifBlank { broadcastTz }

    val gitopsLocked = doc.configMode.equals("gitops_locked", ignoreCase = true)
    val pointers = listOf(
        "/broadcast/quiet_hours/enabled",
        "/broadcast/quiet_hours/start",
        "/broadcast/quiet_hours/end",
    )
    val anyLocked = gitopsLocked || pointers.any { doc.provenance[it]?.locked == true }
    val allDefault = !anyLocked && pointers.all { ptr ->
        val prov = doc.provenance[ptr]
        prov == null || (prov.source.equals("default", ignoreCase = true) && !prov.locked)
    }

    return ServerQuietHoursSnapshot(
        loaded = true,
        enabled = enabled,
        start = start,
        end = end,
        timezone = tz,
        isFromDefault = allDefault,
        canEdit = hasConfigAdmin && !anyLocked,
        locked = anyLocked,
    )
}

class PushNotificationsCoordinator(
    private val api: AuraApiClient,
    private val credentialStore: SecureCredentialStore,
    private val platformPush: PlatformPushBridge = NoOpPlatformPushBridge,
    private val nowMs: () -> Long = { 0L },
) {
    suspend fun inspectAvailability(paired: PairedDeviceState): PushAvailabilitySnapshot {
        val firebaseAvailable = platformPush.isFirebaseConfigured()
        val firebaseProjectId = platformPush.firebaseProjectId().trim()
        val distributor = platformPush.detectUnifiedPushDistributor()

        val options = try {
            api.getPushOptions(paired.baseUrl, paired.credential)
        } catch (c: CancellationException) {
            throw c
        } catch (_: Exception) {
            val fallbackDisclosure = when {
                firebaseAvailable -> PushCopy.disclosureFor("gateway")
                distributor != null -> PushCopy.disclosureFor("unifiedpush", distributor.displayName)
                else -> PushCopy.disclosureFor("gateway")
            }
            return PushAvailabilitySnapshot(
                status = PushUiStatus.SERVICE_UNREACHABLE,
                disclosure = fallbackDisclosure,
                options = null,
                distributor = distributor,
            )
        }

        val canGateway = "gateway" in options.providers && options.gatewayUrl.isNotBlank() && firebaseAvailable
        val canOwnFcm = "fcm" in options.providers &&
            firebaseAvailable &&
            options.fcmProjectId.isNotBlank() &&
            options.fcmProjectId == firebaseProjectId
        val canUnifiedPush = "unifiedpush" in options.providers && distributor != null

        val disclosure = when {
            canGateway -> PushCopy.disclosureFor("gateway")
            canOwnFcm -> PushCopy.disclosureFor("fcm")
            canUnifiedPush -> PushCopy.disclosureFor("unifiedpush", distributor?.displayName)
            firebaseAvailable -> PushCopy.disclosureFor("gateway")
            else -> PushCopy.disclosureFor("gateway")
        }

        val status = when {
            !paired.pushProvider.isNullOrBlank() && !paired.pushTarget.isNullOrBlank() && platformPush.hasNotificationPermission() ->
                PushUiStatus.ACTIVE
            canGateway || canOwnFcm || canUnifiedPush -> PushUiStatus.READY_TO_ASK
            "gateway" !in options.providers && firebaseAvailable && !canOwnFcm && distributor == null ->
                PushUiStatus.GATEWAY_FORBIDDEN
            else -> PushUiStatus.UNAVAILABLE
        }

        return PushAvailabilitySnapshot(
            status = status,
            disclosure = disclosure,
            options = options,
            distributor = distributor,
        )
    }

    suspend fun register(
        paired: PairedDeviceState,
        markConsent: Boolean = true,
    ): PushRegistrationResult {
        if (!platformPush.hasNotificationPermission()) {
            return PushRegistrationResult.PermissionDenied
        }

        val options = try {
            api.getPushOptions(paired.baseUrl, paired.credential)
        } catch (c: CancellationException) {
            throw c
        } catch (_: Exception) {
            if (markConsent) {
                credentialStore.save(paired.copy(pushConsentGiven = true))
            }
            platformPush.scheduleRetryRefresh()
            return PushRegistrationResult.ServiceUnreachable
        }

        val firebaseAvailable = platformPush.isFirebaseConfigured()
        val firebaseProjectId = platformPush.firebaseProjectId().trim()
        val distributor = platformPush.detectUnifiedPushDistributor()

        var working = if (markConsent && !paired.pushConsentGiven) {
            paired.copy(pushConsentGiven = true).also { credentialStore.save(it) }
        } else {
            paired
        }

        var gatewayTransientFailure = false

        if ("gateway" in options.providers && options.gatewayUrl.isNotBlank() && firebaseAvailable) {
            val attempt = tryRegisterGateway(working, options.gatewayUrl, firebaseProjectId)
            when (attempt) {
                is AttemptResult.Success -> {
                    platformPush.scheduleWeeklyRefresh()
                    return PushRegistrationResult.Registered(attempt.state, "gateway")
                }
                AttemptResult.TransientFailure -> {
                    gatewayTransientFailure = true
                }
                AttemptResult.Refused -> Unit
            }
        }

        if ("fcm" in options.providers &&
            firebaseAvailable &&
            options.fcmProjectId.isNotBlank() &&
            options.fcmProjectId == firebaseProjectId
        ) {
            val attempt = tryRegisterOwnFcm(working, firebaseProjectId)
            when (attempt) {
                is AttemptResult.Success -> {
                    platformPush.scheduleWeeklyRefresh()
                    return PushRegistrationResult.Registered(attempt.state, "fcm")
                }
                AttemptResult.TransientFailure -> {
                    gatewayTransientFailure = true
                }
                AttemptResult.Refused -> Unit
            }
        }

        if ("unifiedpush" in options.providers && distributor != null) {
            val attempt = tryRegisterUnifiedPush(working, distributor, options.vapidPublicKey)
            when (attempt) {
                is AttemptResult.Success -> {
                    platformPush.scheduleWeeklyRefresh()
                    return PushRegistrationResult.Registered(attempt.state, "unifiedpush", distributor.displayName)
                }
                AttemptResult.TransientFailure -> {
                    gatewayTransientFailure = true
                }
                AttemptResult.Refused -> Unit
            }
        }

        if (gatewayTransientFailure) {
            platformPush.scheduleRetryRefresh()
            return PushRegistrationResult.ServiceUnreachable
        }
        if ("gateway" !in options.providers && firebaseAvailable && distributor == null) {
            return PushRegistrationResult.GatewayForbidden
        }
        return PushRegistrationResult.Unavailable
    }

    suspend fun turnOff(paired: PairedDeviceState): PairedDeviceState {
        api.unregisterPush(paired.baseUrl, paired.credential)
        ignoreNonCancellation { platformPush.deleteFirebaseToken() }
        ignoreNonCancellation { platformPush.unregisterUnifiedPush() }
        platformPush.cancelScheduledRefresh()
        val updated = paired.copy(
            pushProvider = null,
            pushTarget = null,
            pushConsentGiven = false,
            pushRegisteredAtMs = 0L,
            unifiedPushDistributor = null,
            unifiedPushDistributorName = null,
        )
        credentialStore.save(updated)
        return updated
    }

    suspend fun syncPermissionOnStart(paired: PairedDeviceState): PairedDeviceState {
        val hasPerm = platformPush.hasNotificationPermission()
        if (!hasPerm && (!paired.pushProvider.isNullOrBlank() || !paired.pushTarget.isNullOrBlank())) {
            ignoreNonCancellation { api.unregisterPush(paired.baseUrl, paired.credential) }
            ignoreNonCancellation { platformPush.deleteFirebaseToken() }
            ignoreNonCancellation { platformPush.unregisterUnifiedPush() }
            platformPush.cancelScheduledRefresh()
            val updated = paired.copy(
                pushProvider = null,
                pushTarget = null,
                pushRegisteredAtMs = 0L,
            )
            credentialStore.save(updated)
            return updated
        }
        return paired
    }

    suspend fun cleanupOnDisconnect() {
        ignoreNonCancellation { platformPush.deleteFirebaseToken() }
        ignoreNonCancellation { platformPush.unregisterUnifiedPush() }
        platformPush.cancelScheduledRefresh()
        platformPush.clearDeduper()
    }

    suspend fun registerUnifiedPushEndpointDirect(
        paired: PairedDeviceState,
        endpoint: UnifiedPushEndpointResult,
        distributor: UnifiedPushDistributorInfo?,
    ): PairedDeviceState {
        api.registerPush(
            baseUrl = paired.baseUrl,
            credential = paired.credential,
            request = PushRegistrationRequest(
                pushProvider = "unifiedpush",
                pushTarget = endpoint.url,
                p256dh = endpoint.p256dh,
                auth = endpoint.auth,
            ),
        )
        val updated = paired.copy(
            pushProvider = "unifiedpush",
            pushTarget = endpoint.url,
            pushConsentGiven = true,
            pushRegisteredAtMs = nowMs(),
            unifiedPushDistributor = distributor?.packageName ?: paired.unifiedPushDistributor,
            unifiedPushDistributorName = distributor?.displayName ?: paired.unifiedPushDistributorName,
        )
        credentialStore.save(updated)
        platformPush.scheduleWeeklyRefresh()
        return updated
    }

    private sealed interface AttemptResult {
        data class Success(val state: PairedDeviceState) : AttemptResult
        data object Refused : AttemptResult
        data object TransientFailure : AttemptResult
    }

    private suspend fun tryRegisterGateway(
        paired: PairedDeviceState,
        gatewayUrl: String,
        firebaseProjectId: String,
    ): AttemptResult {
        val fcmToken = try {
            platformPush.getFirebaseToken()?.trim().orEmpty()
        } catch (c: CancellationException) {
            throw c
        } catch (_: Exception) {
            ""
        }
        if (fcmToken.isEmpty()) return AttemptResult.Refused

        val (serverKeyB64Url, pairedWithServerKey) = resolveServerKeyB64Url(paired)
            ?: return AttemptResult.TransientFailure
        val withKeys = ensureWebPushKeys(pairedWithServerKey)

        val gwResp = try {
            api.registerWithPushGateway(
                gatewayUrl = gatewayUrl,
                token = fcmToken,
                projectId = firebaseProjectId,
                serverKeyB64Url = serverKeyB64Url,
            )
        } catch (c: CancellationException) {
            throw c
        } catch (_: IllegalArgumentException) {
            return AttemptResult.Refused
        } catch (err: AppApiException) {
            return if (err.statusCode in 400..499 && err.statusCode != 429) {
                AttemptResult.Refused
            } else {
                AttemptResult.TransientFailure
            }
        } catch (_: Exception) {
            return AttemptResult.TransientFailure
        }

        val handle = gwResp.handle.trim()
        if (handle.isEmpty()) return AttemptResult.TransientFailure

        return try {
            api.registerPush(
                baseUrl = withKeys.baseUrl,
                credential = withKeys.credential,
                request = PushRegistrationRequest(
                    pushProvider = "gateway",
                    pushTarget = handle,
                    p256dh = withKeys.pushP256PubKeyB64Url,
                    auth = withKeys.pushAuthSecretB64Url,
                ),
            )
            val saved = withKeys.copy(
                pushProvider = "gateway",
                pushTarget = handle,
                pushConsentGiven = true,
                pushRegisteredAtMs = nowMs(),
                unifiedPushDistributor = null,
                unifiedPushDistributorName = null,
            )
            credentialStore.save(saved)
            AttemptResult.Success(saved)
        } catch (c: CancellationException) {
            throw c
        } catch (err: AppApiException) {
            if (err.statusCode == 409 && err.errorCode == "push_not_available") {
                AttemptResult.Refused
            } else if (err.statusCode in 400..499 && err.statusCode != 429) {
                AttemptResult.Refused
            } else {
                AttemptResult.TransientFailure
            }
        } catch (_: Exception) {
            AttemptResult.TransientFailure
        }
    }

    private suspend fun tryRegisterOwnFcm(
        paired: PairedDeviceState,
        firebaseProjectId: String,
    ): AttemptResult {
        val fcmToken = try {
            platformPush.getFirebaseToken()?.trim().orEmpty()
        } catch (c: CancellationException) {
            throw c
        } catch (_: Exception) {
            ""
        }
        if (fcmToken.isEmpty()) return AttemptResult.Refused

        val withKeys = ensureWebPushKeys(paired)
        return try {
            api.registerPush(
                baseUrl = withKeys.baseUrl,
                credential = withKeys.credential,
                request = PushRegistrationRequest(
                    pushProvider = "fcm",
                    pushTarget = fcmToken,
                    p256dh = withKeys.pushP256PubKeyB64Url,
                    auth = withKeys.pushAuthSecretB64Url,
                    projectId = firebaseProjectId,
                ),
            )
            val saved = withKeys.copy(
                pushProvider = "fcm",
                pushTarget = fcmToken,
                pushConsentGiven = true,
                pushRegisteredAtMs = nowMs(),
                unifiedPushDistributor = null,
                unifiedPushDistributorName = null,
            )
            credentialStore.save(saved)
            AttemptResult.Success(saved)
        } catch (c: CancellationException) {
            throw c
        } catch (err: AppApiException) {
            if (err.statusCode in 400..499 && err.statusCode != 429) {
                AttemptResult.Refused
            } else {
                AttemptResult.TransientFailure
            }
        } catch (_: Exception) {
            AttemptResult.TransientFailure
        }
    }

    private suspend fun tryRegisterUnifiedPush(
        paired: PairedDeviceState,
        distributor: UnifiedPushDistributorInfo,
        vapidPublicKey: String,
    ): AttemptResult {
        val endpoint = try {
            platformPush.registerUnifiedPush(distributor.packageName, vapidPublicKey)
        } catch (c: CancellationException) {
            throw c
        } catch (_: Exception) {
            null
        } ?: return AttemptResult.Refused

        if (endpoint.url.isBlank() || endpoint.p256dh.isBlank() || endpoint.auth.isBlank()) {
            return AttemptResult.Refused
        }
        return try {
            api.registerPush(
                baseUrl = paired.baseUrl,
                credential = paired.credential,
                request = PushRegistrationRequest(
                    pushProvider = "unifiedpush",
                    pushTarget = endpoint.url,
                    p256dh = endpoint.p256dh,
                    auth = endpoint.auth,
                ),
            )
            val saved = paired.copy(
                pushProvider = "unifiedpush",
                pushTarget = endpoint.url,
                pushConsentGiven = true,
                pushRegisteredAtMs = nowMs(),
                unifiedPushDistributor = distributor.packageName,
                unifiedPushDistributorName = distributor.displayName,
            )
            credentialStore.save(saved)
            AttemptResult.Success(saved)
        } catch (c: CancellationException) {
            throw c
        } catch (err: AppApiException) {
            if (err.statusCode in 400..499 && err.statusCode != 429) {
                AttemptResult.Refused
            } else {
                AttemptResult.TransientFailure
            }
        } catch (_: Exception) {
            AttemptResult.TransientFailure
        }
    }

    private suspend fun ensureWebPushKeys(paired: PairedDeviceState): PairedDeviceState {
        if (WebPushCrypto.isValidKeyMaterial(
                paired.pushP256PubKeyB64Url,
                paired.pushP256PrivKeyB64Url,
                paired.pushAuthSecretB64Url,
            )
        ) {
            return paired
        }
        val keys = WebPushCrypto.generateKeyMaterial()
        val updated = paired.copy(
            pushP256PubKeyB64Url = keys.publicKeyB64Url,
            pushP256PrivKeyB64Url = keys.privateKeyB64Url,
            pushAuthSecretB64Url = keys.authSecretB64Url,
        )
        credentialStore.save(updated)
        return updated
    }

    private suspend fun resolveServerKeyB64Url(paired: PairedDeviceState): Pair<String, PairedDeviceState>? {
        val stored = paired.serverPublicKeyB64?.trim()
        if (!stored.isNullOrEmpty()) {
            val raw = runCatching { PlatformCrypto.base64Decode(stored) }.getOrNull()
            if (raw != null && raw.size == 32) {
                return PlatformCrypto.base64UrlEncode(raw) to paired
            }
        }
        val nonce = AuraCrypto.generateChallengeNonceHex()
        val proof = try {
            api.getIdentity(paired.baseUrl, nonce)
        } catch (c: CancellationException) {
            throw c
        } catch (_: Exception) {
            return null
        }
        runCatching {
            AuraCrypto.verifyIdentityProof(
                proof = proof,
                expectedNonceHex = nonce,
                expectedFingerprint = paired.serverFingerprint,
                expectedBaseUrl = paired.baseUrl,
            )
        }.onFailure { return null }

        val raw = runCatching { PlatformCrypto.base64Decode(proof.publicKeyEd25519) }.getOrNull()
            ?: return null
        if (raw.size != 32) return null
        val updated = paired.copy(serverPublicKeyB64 = proof.publicKeyEd25519)
        credentialStore.save(updated)
        return PlatformCrypto.base64UrlEncode(raw) to updated
    }
}

private suspend inline fun ignoreNonCancellation(crossinline block: suspend () -> Unit) {
    try {
        block()
    } catch (c: CancellationException) {
        throw c
    } catch (_: Exception) {
    }
}

enum class PushNotificationChannel {
    APPROVALS,
    TASKS,
    PROACTIVE,
}

data class PushDisplaySpec(
    val channel: PushNotificationChannel,
    val tag: String?,
    val notificationId: Int,
    val title: String,
    val text: String,
    val event: String,
    val ref: String,
    val deliveryId: String,
    val highPriority: Boolean,
    val visibilityPrivate: Boolean = true,
)

sealed interface PushHandleOutcome {
    data class Shown(val spec: PushDisplaySpec, val ackSucceeded: Boolean) : PushHandleOutcome
    data class ResolvedDismissed(val tag: String?, val notificationId: Int, val ref: String) : PushHandleOutcome
    data object DuplicateIgnored : PushHandleOutcome
    data object PermissionMissingAckedNotShown : PushHandleOutcome
    data object DecryptFailedNeedsReregister : PushHandleOutcome
}

class PushMessageProcessor(
    private val deduper: PushDeliveryDeduper,
    private val hasNotificationPermission: () -> Boolean,
    private val showNotification: (PushDisplaySpec) -> Boolean,
    private val cancelNotification: (tag: String?, notificationId: Int) -> Unit,
    private val sendAck: suspend (deliveryId: String, shown: Boolean) -> Boolean,
    private val triggerReregister: suspend () -> Unit,
) {
    companion object {
        fun notificationIdForRef(ref: String, deliveryId: String = ""): Int {
            val key = ref.trim().ifEmpty { deliveryId.trim() }
            return key.hashCode()
        }

        fun buildDisplaySpec(payload: EncryptedPushPayload): PushDisplaySpec {
            val event = payload.event.trim().lowercase()
            val (channel, highPriority) = when (event) {
                "approval", "clarification", "incoming_call", "test" ->
                    PushNotificationChannel.APPROVALS to true
                "turn_completed", "job_failed", "update_failed" ->
                    PushNotificationChannel.TASKS to false
                else ->
                    PushNotificationChannel.PROACTIVE to false
            }
            val title = payload.title.ifBlank { fallbackTitleForEvent(event) }
            val ref = payload.ref.trim()
            val tag = ref.ifEmpty { null }
            val notifId = notificationIdForRef(ref, payload.deliveryId)
            return PushDisplaySpec(
                channel = channel,
                tag = tag,
                notificationId = notifId,
                title = title,
                text = payload.text,
                event = event,
                ref = ref,
                deliveryId = payload.deliveryId.trim(),
                highPriority = highPriority,
                visibilityPrivate = true,
            )
        }

        private fun fallbackTitleForEvent(event: String): String = when (event) {
            "approval" -> "Aura needs your OK"
            "clarification" -> "Aura has a question"
            "incoming_call" -> "Aura is calling"
            "turn_completed" -> "Aura is done"
            "job_failed" -> "Something didn't work"
            "update_failed" -> "The update didn't work"
            "reminder" -> "Reminder"
            "test" -> "It works"
            else -> "Message from Aura"
        }
    }

    suspend fun handleGatewayMessage(
        paired: PairedDeviceState,
        encodedBody: String,
    ): PushHandleOutcome {
        val priv = paired.pushP256PrivKeyB64Url
        val auth = paired.pushAuthSecretB64Url
        if (priv.isNullOrBlank() || auth.isNullOrBlank()) {
            ignoreNonCancellation { triggerReregister() }
            return PushHandleOutcome.DecryptFailedNeedsReregister
        }
        val payload = WebPushCrypto.decryptGatewayPayload(priv, auth, encodedBody)
        if (payload == null) {
            ignoreNonCancellation { triggerReregister() }
            return PushHandleOutcome.DecryptFailedNeedsReregister
        }
        return handleDecryptedPayload(payload)
    }

    suspend fun handleUnifiedPushBytes(
        plaintext: ByteArray,
        decrypted: Boolean,
    ): PushHandleOutcome {
        if (!decrypted) {
            ignoreNonCancellation { triggerReregister() }
            return PushHandleOutcome.DecryptFailedNeedsReregister
        }
        val payload = WebPushCrypto.parseDecryptedPayload(plaintext)
        if (payload == null) {
            ignoreNonCancellation { triggerReregister() }
            return PushHandleOutcome.DecryptFailedNeedsReregister
        }
        return handleDecryptedPayload(payload)
    }

    suspend fun handleDecryptedPayload(payload: EncryptedPushPayload): PushHandleOutcome {
        val event = payload.event.trim().lowercase()
        if (event == "resolved") {
            val ref = payload.ref.trim()
            if (ref.isEmpty()) {
                return PushHandleOutcome.ResolvedDismissed(tag = null, notificationId = 0, ref = "")
            }
            val id = notificationIdForRef(ref, payload.deliveryId)
            cancelNotification(ref, id)
            return PushHandleOutcome.ResolvedDismissed(tag = ref, notificationId = id, ref = ref)
        }

        val deliveryId = payload.deliveryId.trim()
        if (deliveryId.isEmpty()) {
            return PushHandleOutcome.DecryptFailedNeedsReregister
        }

        if (!hasNotificationPermission()) {
            if (deduper.contains(deliveryId)) {
                return PushHandleOutcome.DuplicateIgnored
            }
            ignoreNonCancellation { sendAck(deliveryId, false) }
            return PushHandleOutcome.PermissionMissingAckedNotShown
        }

        if (!deduper.markIfNew(deliveryId)) {
            return PushHandleOutcome.DuplicateIgnored
        }

        val spec = buildDisplaySpec(payload)
        val posted = showNotification(spec)
        if (!posted) {
            deduper.remove(deliveryId)
            ignoreNonCancellation { sendAck(deliveryId, false) }
            return PushHandleOutcome.PermissionMissingAckedNotShown
        }

        val acked = try {
            sendAck(deliveryId, true)
        } catch (c: CancellationException) {
            throw c
        } catch (_: Exception) {
            false
        }
        return PushHandleOutcome.Shown(spec = spec, ackSucceeded = acked)
    }
}
