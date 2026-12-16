package dev.aura.mobile.security

import android.os.Build
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.security.keystore.StrongBoxUnavailableException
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
import java.security.Signature
import java.security.spec.ECGenParameterSpec
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException

class AndroidHardwareKeyStore(
    private val activityProvider: () -> FragmentActivity?,
) : HardwareKeyStore {
    companion object {
        private const val ANDROID_KEYSTORE = "AndroidKeyStore"
        private const val KEY_ALIAS = "dev.aura.mobile.approval_unlock_ecdsa_p256"
    }

    override suspend fun ensureUnlockKeyPair(): DevicePublicKey = withContext(Dispatchers.IO) {
        val ks = KeyStore.getInstance(ANDROID_KEYSTORE).apply { load(null) }
        if (!ks.containsAlias(KEY_ALIAS)) {
            generateKeyPair(useStrongBox = Build.VERSION.SDK_INT >= Build.VERSION_CODES.P)
        }
        val cert = ks.getCertificate(KEY_ALIAS)
            ?: throw IllegalStateException("hardware unlock certificate missing")
        DevicePublicKey(
            algorithm = "ecdsa_p256",
            publicKeyB64 = PlatformCrypto.base64Encode(cert.publicKey.encoded),
        )
    }

    override suspend fun signApprovalUnlock(
        canonicalMessage: ByteArray,
        promptTitle: String,
        promptSubtitle: String,
    ): UnlockSignature {
        val activity = activityProvider()
            ?: throw IllegalStateException("active FragmentActivity required for biometric unlock")

        val signature = withContext(Dispatchers.IO) {
            val ks = KeyStore.getInstance(ANDROID_KEYSTORE).apply { load(null) }
            val privateKey = ks.getKey(KEY_ALIAS, null)
                ?: throw IllegalStateException("hardware unlock key missing")
            Signature.getInstance("SHA256withECDSA").apply {
                initSign(privateKey as java.security.PrivateKey)
            }
        }

        val authenticatedSignature = withContext(Dispatchers.Main) {
            suspendCancellableCoroutine<Signature> { cont ->
                val executor = ContextCompat.getMainExecutor(activity)
                val prompt = BiometricPrompt(
                    activity,
                    executor,
                    object : BiometricPrompt.AuthenticationCallback() {
                        override fun onAuthenticationSucceeded(result: BiometricPrompt.AuthenticationResult) {
                            val unlocked = result.cryptoObject?.signature
                            if (unlocked != null) {
                                cont.resume(unlocked)
                            } else {
                                cont.resumeWithException(IllegalStateException("missing crypto signature after unlock"))
                            }
                        }

                        override fun onAuthenticationError(errorCode: Int, errString: CharSequence) {
                            cont.resumeWithException(BiometricCancelledException(errString.toString()))
                        }
                    },
                )
                val info = BiometricPrompt.PromptInfo.Builder()
                    .setTitle(promptTitle)
                    .setSubtitle(promptSubtitle)
                    .setAllowedAuthenticators(BiometricManager.Authenticators.BIOMETRIC_STRONG)
                    .setNegativeButtonText("Cancel")
                    .build()
                prompt.authenticate(info, BiometricPrompt.CryptoObject(signature))
            }
        }

        val derBytes = withContext(Dispatchers.IO) {
            authenticatedSignature.update(canonicalMessage)
            authenticatedSignature.sign()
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

    private fun generateKeyPair(useStrongBox: Boolean) {
        val generator = KeyPairGenerator.getInstance(KeyProperties.KEY_ALGORITHM_EC, ANDROID_KEYSTORE)
        val builder = KeyGenParameterSpec.Builder(KEY_ALIAS, KeyProperties.PURPOSE_SIGN)
            .setAlgorithmParameterSpec(ECGenParameterSpec("secp256r1"))
            .setDigests(KeyProperties.DIGEST_SHA256)
            .setUserAuthenticationRequired(true)

        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
            builder.setUserAuthenticationParameters(0, KeyProperties.AUTH_BIOMETRIC_STRONG)
        } else {
            @Suppress("DEPRECATION")
            builder.setUserAuthenticationValidityDurationSeconds(-1)
        }

        if (useStrongBox && Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
            builder.setIsStrongBoxBacked(true)
            try {
                generator.initialize(builder.build())
                generator.generateKeyPair()
                return
            } catch (_: StrongBoxUnavailableException) {
                builder.setIsStrongBoxBacked(false)
            }
        }
        generator.initialize(builder.build())
        generator.generateKeyPair()
    }
}
