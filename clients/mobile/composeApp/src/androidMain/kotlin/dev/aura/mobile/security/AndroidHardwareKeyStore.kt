package dev.aura.mobile.security

import android.content.Context
import android.os.Build
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.security.keystore.StrongBoxUnavailableException
import android.security.keystore.UserNotAuthenticatedException
import android.util.Log
import androidx.biometric.BiometricManager
import androidx.biometric.BiometricPrompt
import androidx.core.content.ContextCompat
import androidx.fragment.app.FragmentActivity
import dev.aura.mobile.crypto.PlatformCrypto
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withContext
import java.security.KeyPairGenerator
import java.security.KeyStore
import java.security.KeyStoreException
import java.security.PrivateKey
import java.security.ProviderException
import java.security.Signature
import java.security.spec.ECGenParameterSpec
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException

class AndroidHardwareKeyStore(
    context: Context,
    private val activityProvider: () -> FragmentActivity?,
) : HardwareKeyStore {
    companion object {
        private const val LOG_TAG = "AuraSecureStore"
        private const val ANDROID_KEYSTORE = "AndroidKeyStore"
        private const val KEY_ALIAS = "dev.aura.mobile.approval_unlock_ecdsa_p256"
        private const val DEVICE_CREDENTIAL_VALIDITY_SECONDS = 30
        private val P256_SPKI_PREFIX = byteArrayOf(
            0x30, 0x59, 0x30, 0x13, 0x06, 0x07, 0x2a, 0x86.toByte(), 0x48, 0xce.toByte(), 0x3d, 0x02, 0x01,
            0x06, 0x08, 0x2a, 0x86.toByte(), 0x48, 0xce.toByte(), 0x3d, 0x03, 0x01, 0x07, 0x03, 0x42, 0x00,
        )

        fun stripP256SpkiToRawUncompressed(spki: ByteArray): ByteArray {
            if (spki.size == 65 && spki[0] == 0x04.toByte()) {
                return spki.copyOf()
            }
            require(
                spki.size == 91 &&
                    spki[P256_SPKI_PREFIX.size] == 0x04.toByte() &&
                    P256_SPKI_PREFIX.indices.all { spki[it] == P256_SPKI_PREFIX[it] },
            ) {
                "expected 91-byte P-256 X.509 SPKI DER or 65-byte uncompressed point"
            }
            return spki.copyOfRange(P256_SPKI_PREFIX.size, spki.size)
        }
    }

    private val appContext = context.applicationContext

    override suspend fun ensureUnlockKeyPair(): DevicePublicKey = withContext(Dispatchers.IO) {
        val ks = KeyStore.getInstance(ANDROID_KEYSTORE).apply { load(null) }
        if (!ks.containsAlias(KEY_ALIAS)) {
            generateKeyPair(useStrongBox = Build.VERSION.SDK_INT >= Build.VERSION_CODES.P)
        }
        val cert = ks.getCertificate(KEY_ALIAS)
            ?: throw IllegalStateException("hardware unlock certificate missing")
        val rawUncompressed = stripP256SpkiToRawUncompressed(cert.publicKey.encoded)
        DevicePublicKey(
            algorithm = "ecdsa_p256",
            publicKeyB64 = PlatformCrypto.base64Encode(rawUncompressed),
        )
    }

    override suspend fun signApprovalUnlock(
        canonicalMessage: ByteArray,
        promptTitle: String,
        promptSubtitle: String,
    ): UnlockSignature {
        val activity = activityProvider()
            ?: throw IllegalStateException("active FragmentActivity required for biometric unlock")

        val preAuthSignature = withContext(Dispatchers.IO) {
            val ks = KeyStore.getInstance(ANDROID_KEYSTORE).apply { load(null) }
            val privateKey = ks.getKey(KEY_ALIAS, null) as? PrivateKey
                ?: throw IllegalStateException("hardware unlock key missing")
            try {
                Signature.getInstance("SHA256withECDSA").apply {
                    initSign(privateKey)
                }
            } catch (_: UserNotAuthenticatedException) {
                null
            }
        }

        val derBytes = if (preAuthSignature != null && canAuthenticateStrongBiometric()) {
            val authenticatedSignature = authenticateWithCryptoObject(
                activity = activity,
                signature = preAuthSignature,
                promptTitle = promptTitle,
                promptSubtitle = promptSubtitle,
            )
            withContext(Dispatchers.IO) {
                authenticatedSignature.update(canonicalMessage)
                authenticatedSignature.sign()
            }
        } else {
            authenticateDeviceCredential(
                activity = activity,
                promptTitle = promptTitle,
                promptSubtitle = promptSubtitle,
            )
            withContext(Dispatchers.IO) {
                val ks = KeyStore.getInstance(ANDROID_KEYSTORE).apply { load(null) }
                val privateKey = ks.getKey(KEY_ALIAS, null) as? PrivateKey
                    ?: throw IllegalStateException("hardware unlock key missing")
                Signature.getInstance("SHA256withECDSA").run {
                    initSign(privateKey)
                    update(canonicalMessage)
                    sign()
                }
            }
        }

        return UnlockSignature(
            sigFormat = "asn1_der",
            signatureB64 = PlatformCrypto.base64Encode(derBytes),
        )
    }

    override suspend fun deleteUnlockKey() = withContext(Dispatchers.IO) {
        val ks = KeyStore.getInstance(ANDROID_KEYSTORE).apply { load(null) }
        if (ks.containsAlias(KEY_ALIAS)) {
            ks.deleteEntry(KEY_ALIAS)
        }
    }

    private suspend fun authenticateWithCryptoObject(
        activity: FragmentActivity,
        signature: Signature,
        promptTitle: String,
        promptSubtitle: String,
    ): Signature = withContext(Dispatchers.Main) {
        suspendCancellableCoroutine { cont ->
            val executor = ContextCompat.getMainExecutor(activity)
            val prompt = BiometricPrompt(
                activity,
                executor,
                object : BiometricPrompt.AuthenticationCallback() {
                    override fun onAuthenticationSucceeded(result: BiometricPrompt.AuthenticationResult) {
                        if (!cont.isActive) return
                        val unlocked = result.cryptoObject?.signature
                        if (unlocked != null) {
                            cont.resume(unlocked)
                        } else {
                            cont.resumeWithException(IllegalStateException("missing crypto signature after unlock"))
                        }
                    }

                    override fun onAuthenticationError(errorCode: Int, errString: CharSequence) {
                        if (!cont.isActive) return
                        cont.resumeWithException(BiometricCancelledException(errString.toString()))
                    }
                },
            )
            cont.invokeOnCancellation {
                runCatching { prompt.cancelAuthentication() }
            }
            val info = BiometricPrompt.PromptInfo.Builder()
                .setTitle(promptTitle)
                .setSubtitle(promptSubtitle)
                .setAllowedAuthenticators(BiometricManager.Authenticators.BIOMETRIC_STRONG)
                .setNegativeButtonText("Cancel")
                .build()
            prompt.authenticate(info, BiometricPrompt.CryptoObject(signature))
        }
    }

    private suspend fun authenticateDeviceCredential(
        activity: FragmentActivity,
        promptTitle: String,
        promptSubtitle: String,
    ) = withContext(Dispatchers.Main) {
        suspendCancellableCoroutine { cont ->
            val executor = ContextCompat.getMainExecutor(activity)
            val prompt = BiometricPrompt(
                activity,
                executor,
                object : BiometricPrompt.AuthenticationCallback() {
                    override fun onAuthenticationSucceeded(result: BiometricPrompt.AuthenticationResult) {
                        if (cont.isActive) cont.resume(Unit)
                    }

                    override fun onAuthenticationError(errorCode: Int, errString: CharSequence) {
                        if (cont.isActive) cont.resumeWithException(BiometricCancelledException(errString.toString()))
                    }
                },
            )
            cont.invokeOnCancellation {
                runCatching { prompt.cancelAuthentication() }
            }
            val infoBuilder = BiometricPrompt.PromptInfo.Builder()
                .setTitle(promptTitle)
                .setSubtitle(promptSubtitle)
            when (AppLockPolicy.selectPromptMode(Build.VERSION.SDK_INT)) {
                BiometricPromptApiMode.API_30_PLUS_AUTHENTICATORS -> {
                    infoBuilder.setAllowedAuthenticators(
                        BiometricManager.Authenticators.BIOMETRIC_STRONG or
                            BiometricManager.Authenticators.DEVICE_CREDENTIAL,
                    )
                }
                BiometricPromptApiMode.LEGACY_DEVICE_CREDENTIAL_ALLOWED -> {
                    @Suppress("DEPRECATION")
                    infoBuilder.setDeviceCredentialAllowed(true)
                }
            }
            prompt.authenticate(infoBuilder.build())
        }
    }

    private fun canAuthenticateStrongBiometric(): Boolean {
        val status = runCatching {
            BiometricManager.from(appContext).canAuthenticate(BiometricManager.Authenticators.BIOMETRIC_STRONG)
        }.getOrDefault(BiometricManager.BIOMETRIC_ERROR_NO_HARDWARE)
        return status == BiometricManager.BIOMETRIC_SUCCESS
    }

    private fun generateKeyPair(useStrongBox: Boolean) {
        val generator = KeyPairGenerator.getInstance(KeyProperties.KEY_ALGORITHM_EC, ANDROID_KEYSTORE)
        val hasStrongBiometric = canAuthenticateStrongBiometric()
        val builder = KeyGenParameterSpec.Builder(KEY_ALIAS, KeyProperties.PURPOSE_SIGN)
            .setAlgorithmParameterSpec(ECGenParameterSpec("secp256r1"))
            .setDigests(KeyProperties.DIGEST_SHA256)
            .setUserAuthenticationRequired(true)

        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
            if (hasStrongBiometric) {
                builder.setUserAuthenticationParameters(0, KeyProperties.AUTH_BIOMETRIC_STRONG)
            } else {
                builder.setUserAuthenticationParameters(
                    DEVICE_CREDENTIAL_VALIDITY_SECONDS,
                    KeyProperties.AUTH_DEVICE_CREDENTIAL,
                )
            }
        } else {
            @Suppress("DEPRECATION")
            builder.setUserAuthenticationValidityDurationSeconds(
                if (hasStrongBiometric) -1 else DEVICE_CREDENTIAL_VALIDITY_SECONDS,
            )
        }

        if (useStrongBox && Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
            builder.setIsStrongBoxBacked(true)
            try {
                generator.initialize(builder.build())
                generator.generateKeyPair()
                return
            } catch (e: Exception) {
                val strongBoxFailure = e is StrongBoxUnavailableException ||
                    e is ProviderException ||
                    e is KeyStoreException
                if (!strongBoxFailure) throw e
                Log.w(LOG_TAG, "StrongBox key generation unavailable, falling back to TEE")
                builder.setIsStrongBoxBacked(false)
            }
        }
        generator.initialize(builder.build())
        generator.generateKeyPair()
    }
}
