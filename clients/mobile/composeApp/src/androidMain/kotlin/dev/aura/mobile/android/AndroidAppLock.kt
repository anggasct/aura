package dev.aura.mobile.android

import android.os.Build
import androidx.biometric.BiometricManager
import androidx.biometric.BiometricPrompt
import androidx.core.content.ContextCompat
import androidx.fragment.app.FragmentActivity
import dev.aura.mobile.security.AppLockPolicy
import dev.aura.mobile.security.BiometricPromptApiMode

object AndroidAppLock {
    fun buildPromptInfo(
        sdkInt: Int = Build.VERSION.SDK_INT,
        title: String = "Unlock Aura",
        subtitle: String = "Verify your identity to access sessions and approvals",
    ): BiometricPrompt.PromptInfo {
        val builder = BiometricPrompt.PromptInfo.Builder()
            .setTitle(title)
            .setSubtitle(subtitle)
        when (AppLockPolicy.selectPromptMode(sdkInt)) {
            BiometricPromptApiMode.API_30_PLUS_AUTHENTICATORS -> {
                builder.setAllowedAuthenticators(
                    BiometricManager.Authenticators.BIOMETRIC_STRONG or
                        BiometricManager.Authenticators.DEVICE_CREDENTIAL,
                )
            }
            BiometricPromptApiMode.LEGACY_DEVICE_CREDENTIAL_ALLOWED -> {
                @Suppress("DEPRECATION")
                builder.setDeviceCredentialAllowed(true)
            }
        }
        return builder.build()
    }

    fun authenticate(
        activity: FragmentActivity,
        onUnlocked: () -> Unit,
        onError: (String) -> Unit,
    ) {
        val executor = ContextCompat.getMainExecutor(activity)
        val prompt = BiometricPrompt(
            activity,
            executor,
            object : BiometricPrompt.AuthenticationCallback() {
                override fun onAuthenticationSucceeded(result: BiometricPrompt.AuthenticationResult) {
                    onUnlocked()
                }

                override fun onAuthenticationError(errorCode: Int, errString: CharSequence) {
                    onError(errString.toString())
                }
            },
        )
        prompt.authenticate(buildPromptInfo())
    }
}
