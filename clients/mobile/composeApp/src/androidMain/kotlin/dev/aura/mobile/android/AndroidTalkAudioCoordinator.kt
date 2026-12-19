package dev.aura.mobile.android

import android.content.Context
import android.media.AudioAttributes
import android.media.AudioDeviceInfo
import android.media.AudioFocusRequest
import android.media.AudioManager
import android.os.Build
import android.util.Log
import dev.aura.mobile.protocol.TalkBargeInAction
import dev.aura.mobile.protocol.TalkPreferences
import dev.aura.mobile.protocol.TalkSessionState
import dev.aura.mobile.talk.AudioFocusEvent
import dev.aura.mobile.talk.AudioOutputRoute
import dev.aura.mobile.talk.TalkAudioCallbacks
import dev.aura.mobile.talk.TalkAudioCoordinator
import dev.aura.mobile.talk.TalkAudioSessionPort
import dev.aura.mobile.ui.state.AppRoute
import dev.aura.mobile.ui.state.AuraAppController
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.launch

class AndroidTalkAudioCoordinator(
    context: Context,
    private val scope: CoroutineScope,
    private val controller: AuraAppController,
    recorder: AndroidVoiceRecorder,
    player: AndroidVoicePlayer,
    speechRecognizer: AndroidOnDeviceSpeechRecognizer,
    speechSynthesizer: AndroidDeviceSpeechSynthesizer,
) {
    companion object {
        private const val LOG_TAG = "AuraTalkAudio"
    }

    private val audioSession: AndroidCommunicationAudioSession = AndroidCommunicationAudioSession(
        context = context.applicationContext,
        onFocusChanged = { focusEvent ->
            scope.launch {
                delegate.onAudioFocusChanged(focusEvent)
            }
        },
    )

    private val delegate: TalkAudioCoordinator = TalkAudioCoordinator(
        callbacks = object : TalkAudioCallbacks {
            override fun onDeviceSpeechAvailabilityChanged(available: Boolean) {
                controller.onDeviceSpeechAvailabilityChanged(available)
            }

            override fun onMicPermissionChanged(granted: Boolean) {
                controller.onMicPermissionChanged(granted)
            }

            override fun onOnDeviceSpeechPartial(text: String) {
                controller.onOnDeviceSpeechPartial(text)
            }

            override fun onOnDeviceSpeechFinal(text: String) {
                controller.onOnDeviceSpeechFinal(text)
            }

            override fun onMicRmsUpdated(rms: Float) {
                controller.onMicRmsUpdated(rms)
            }

            override fun onTriggerBargeIn(action: TalkBargeInAction) {
                controller.triggerBargeIn(action)
            }

            override fun onErrorMessage(message: String) {
                controller.showToast(message)
            }
        },
        recorder = recorder,
        player = player,
        speechRecognizer = speechRecognizer,
        speechSynthesizer = speechSynthesizer,
        audioSession = audioSession,
        awaitSpeechRecognizerStop = { speechRecognizer.stopListeningAndAwait() },
    )

    fun sync(
        route: AppRoute,
        talk: TalkSessionState,
        prefs: TalkPreferences,
        hasMicPermission: Boolean,
    ) {
        scope.launch {
            delegate.sync(route, talk, prefs, hasMicPermission)
        }
    }

    fun isAcousticBargeInAllowed(talk: TalkSessionState, prefs: TalkPreferences): Boolean =
        dev.aura.mobile.talk.isAcousticBargeInAllowed(talk, prefs, audioSession.currentOutputRoute())

    fun onVadBargeInDetected() {
        delegate.onVadBargeInDetected()
    }

    fun stopPlaybackImmediately() {
        delegate.stopPlaybackImmediately()
    }

    fun stopAllAudio(stopPlayback: Boolean, releaseSession: Boolean = false) {
        scope.launch {
            delegate.stopAllAudio(stopPlayback = stopPlayback, releaseSession = releaseSession)
        }
    }

    fun release() {
        scope.launch {
            delegate.release()
        }
    }

    private class AndroidCommunicationAudioSession(
        context: Context,
        private val onFocusChanged: (AudioFocusEvent) -> Unit,
    ) : TalkAudioSessionPort {
        private data class SavedState(
            val previousMode: Int,
            val previousSpeakerphoneOn: Boolean,
            val focusRequest: AudioFocusRequest?,
            val setCommunicationDevice: Boolean,
        )

        private val audioManager = context.getSystemService(Context.AUDIO_SERVICE) as? AudioManager
        private var savedState: SavedState? = null

        @Suppress("DEPRECATION")
        override fun ensureCommunicationSession(): AudioOutputRoute {
            val am = audioManager ?: return AudioOutputRoute.LOUDSPEAKER
            if (savedState != null) {
                return applyPreferredOutputRoute(am)
            }

            val prevMode = runCatching { am.mode }.getOrDefault(AudioManager.MODE_NORMAL)
            val prevSpeaker = runCatching { am.isSpeakerphoneOn }.getOrDefault(false)

            val focusAttrs = AudioAttributes.Builder()
                .setUsage(AudioAttributes.USAGE_VOICE_COMMUNICATION)
                .setContentType(AudioAttributes.CONTENT_TYPE_SPEECH)
                .build()

            val focusReq = AudioFocusRequest.Builder(AudioManager.AUDIOFOCUS_GAIN_TRANSIENT_EXCLUSIVE)
                .setAudioAttributes(focusAttrs)
                .setAcceptsDelayedFocusGain(false)
                .setOnAudioFocusChangeListener { change ->
                    val mapped = when (change) {
                        AudioManager.AUDIOFOCUS_GAIN -> AudioFocusEvent.GAIN
                        AudioManager.AUDIOFOCUS_LOSS -> AudioFocusEvent.LOSS
                        AudioManager.AUDIOFOCUS_LOSS_TRANSIENT -> AudioFocusEvent.LOSS_TRANSIENT
                        AudioManager.AUDIOFOCUS_LOSS_TRANSIENT_CAN_DUCK -> AudioFocusEvent.LOSS_TRANSIENT_CAN_DUCK
                        else -> null
                    }
                    if (mapped != null) {
                        Log.w(LOG_TAG, "Audio focus transition: $mapped")
                        onFocusChanged(mapped)
                    }
                }
                .build()

            runCatching { am.requestAudioFocus(focusReq) }
            runCatching { am.mode = AudioManager.MODE_IN_COMMUNICATION }

            var setCommDevice = false
            val route = applyPreferredOutputRoute(am) { applied -> setCommDevice = applied }

            savedState = SavedState(
                previousMode = prevMode,
                previousSpeakerphoneOn = prevSpeaker,
                focusRequest = focusReq,
                setCommunicationDevice = setCommDevice,
            )
            Log.w(LOG_TAG, "Acquired communication audio session route=$route")
            return route
        }

        override fun currentOutputRoute(): AudioOutputRoute {
            val am = audioManager ?: return AudioOutputRoute.LOUDSPEAKER
            return applyPreferredOutputRoute(am)
        }

        @Suppress("DEPRECATION")
        override fun releaseCommunicationSession() {
            val am = audioManager ?: return
            val saved = savedState ?: return
            savedState = null

            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                runCatching { am.clearCommunicationDevice() }
            } else {
                runCatching { am.isSpeakerphoneOn = saved.previousSpeakerphoneOn }
            }
            runCatching { am.mode = AudioManager.MODE_NORMAL }
            saved.focusRequest?.let { req ->
                runCatching { am.abandonAudioFocusRequest(req) }
            }
            Log.w(LOG_TAG, "Released communication audio session")
        }

        @Suppress("DEPRECATION")
        private fun applyPreferredOutputRoute(
            am: AudioManager,
            onCommDeviceSet: (Boolean) -> Unit = {},
        ): AudioOutputRoute {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                return runCatching {
                    val devices = am.availableCommunicationDevices
                    val bt = devices.firstOrNull {
                        it.type == AudioDeviceInfo.TYPE_BLE_HEADSET ||
                            it.type == AudioDeviceInfo.TYPE_BLUETOOTH_SCO
                    }
                    val wired = devices.firstOrNull {
                        it.type == AudioDeviceInfo.TYPE_WIRED_HEADSET ||
                            it.type == AudioDeviceInfo.TYPE_USB_HEADSET
                    }
                    val speaker = devices.firstOrNull {
                        it.type == AudioDeviceInfo.TYPE_BUILTIN_SPEAKER
                    }
                    val preferred = bt ?: wired ?: speaker
                    if (preferred != null) {
                        val applied = am.setCommunicationDevice(preferred)
                        onCommDeviceSet(applied)
                    }
                    when {
                        bt != null -> AudioOutputRoute.BLUETOOTH_HEADSET
                        wired != null -> AudioOutputRoute.WIRED_HEADSET
                        else -> AudioOutputRoute.LOUDSPEAKER
                    }
                }.getOrDefault(AudioOutputRoute.LOUDSPEAKER)
            }

            return runCatching {
                val outputs = am.getDevices(AudioManager.GET_DEVICES_OUTPUTS)
                val hasBt = outputs.any {
                    it.type == AudioDeviceInfo.TYPE_BLUETOOTH_SCO ||
                        it.type == AudioDeviceInfo.TYPE_BLUETOOTH_A2DP
                }
                val hasWired = outputs.any {
                    it.type == AudioDeviceInfo.TYPE_WIRED_HEADSET ||
                        it.type == AudioDeviceInfo.TYPE_WIRED_HEADPHONES ||
                        it.type == AudioDeviceInfo.TYPE_USB_HEADSET
                }
                am.isSpeakerphoneOn = !hasBt && !hasWired
                when {
                    hasBt -> AudioOutputRoute.BLUETOOTH_HEADSET
                    hasWired -> AudioOutputRoute.WIRED_HEADSET
                    else -> AudioOutputRoute.LOUDSPEAKER
                }
            }.getOrDefault(AudioOutputRoute.LOUDSPEAKER)
        }
    }
}
