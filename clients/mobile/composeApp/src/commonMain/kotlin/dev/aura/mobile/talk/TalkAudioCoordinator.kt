package dev.aura.mobile.talk

import dev.aura.mobile.protocol.TalkBackend
import dev.aura.mobile.protocol.TalkBargeInAction
import dev.aura.mobile.protocol.TalkPhase
import dev.aura.mobile.protocol.TalkPreferences
import dev.aura.mobile.protocol.TalkSessionState
import dev.aura.mobile.ui.state.AppRoute
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock

enum class AudioOutputRoute {
    LOUDSPEAKER,
    WIRED_HEADSET,
    BLUETOOTH_HEADSET,
}

enum class TalkAudioOwner {
    IDLE,
    ON_DEVICE_STT,
    STREAM_TWO_WAY,
    BARGE_IN_MONITOR,
    PLAYBACK_ONLY,
}

enum class TalkCaptureMode {
    STREAM_TWO_WAY,
    BARGE_IN_MONITOR,
}

enum class AudioFocusEvent {
    GAIN,
    LOSS,
    LOSS_TRANSIENT,
    LOSS_TRANSIENT_CAN_DUCK,
}

interface TalkRecorderPort {
    fun start(mode: TalkCaptureMode)
    suspend fun stopAndJoin()
}

interface TalkPlayerPort {
    fun stopAndFlush()
    fun release()
}

interface TalkAudioSessionPort {
    fun ensureCommunicationSession(): AudioOutputRoute
    fun currentOutputRoute(): AudioOutputRoute
    fun releaseCommunicationSession()
}

interface TalkAudioCallbacks {
    fun onDeviceSpeechAvailabilityChanged(available: Boolean)
    fun onMicPermissionChanged(granted: Boolean)
    fun onOnDeviceSpeechPartial(text: String)
    fun onOnDeviceSpeechFinal(text: String)
    fun onMicRmsUpdated(rms: Float)
    fun onTriggerBargeIn(action: TalkBargeInAction)
    fun onErrorMessage(message: String)
}

fun isAcousticBargeInAllowed(
    talk: TalkSessionState,
    prefs: TalkPreferences,
    outputRoute: AudioOutputRoute,
): Boolean {
    if (!prefs.bargeInEnabled) return false
    val usingDeviceTts = talk.deviceTtsSpeaking || talk.effectiveTts == TalkBackend.DEVICE
    val hasExternalHeadset = outputRoute == AudioOutputRoute.WIRED_HEADSET ||
        outputRoute == AudioOutputRoute.BLUETOOTH_HEADSET
    return !usingDeviceTts || hasExternalHeadset
}

fun resolveDesiredTalkAudioOwner(
    route: AppRoute,
    talk: TalkSessionState,
    prefs: TalkPreferences,
    hasMicPermission: Boolean,
    isDeviceSpeechAvailable: Boolean,
    outputRoute: AudioOutputRoute,
    focusLost: Boolean,
): TalkAudioOwner {
    if (route != AppRoute.VOICE || !talk.active || talk.phase == TalkPhase.ENDED) {
        return TalkAudioOwner.IDLE
    }
    if (focusLost) {
        return TalkAudioOwner.IDLE
    }
    if (!hasMicPermission || talk.muted) {
        return if (talk.isSpeaking) TalkAudioOwner.PLAYBACK_ONLY else TalkAudioOwner.IDLE
    }
    if (talk.standby) {
        return if (prefs.wakeWordEnabled && isDeviceSpeechAvailable) {
            TalkAudioOwner.ON_DEVICE_STT
        } else {
            TalkAudioOwner.IDLE
        }
    }
    if (talk.effectiveStt == TalkBackend.SERVER) {
        return TalkAudioOwner.STREAM_TWO_WAY
    }
    if (talk.isSpeaking) {
        return if (isAcousticBargeInAllowed(talk, prefs, outputRoute)) {
            TalkAudioOwner.BARGE_IN_MONITOR
        } else {
            TalkAudioOwner.PLAYBACK_ONLY
        }
    }
    return if (isDeviceSpeechAvailable) {
        TalkAudioOwner.ON_DEVICE_STT
    } else {
        TalkAudioOwner.STREAM_TWO_WAY
    }
}

class TalkAudioCoordinator(
    private val callbacks: TalkAudioCallbacks,
    private val recorder: TalkRecorderPort,
    private val player: TalkPlayerPort,
    private val speechRecognizer: OnDeviceSpeechRecognizer,
    private val speechSynthesizer: DeviceSpeechSynthesizer,
    private val audioSession: TalkAudioSessionPort,
    private val awaitSpeechRecognizerStop: suspend () -> Unit = { speechRecognizer.stopListening() },
) {
    private data class LastSyncInput(
        val route: AppRoute,
        val talk: TalkSessionState,
        val prefs: TalkPreferences,
        val hasMicPermission: Boolean,
    )

    private val mutex = Mutex()
    private var activeOwner: TalkAudioOwner = TalkAudioOwner.IDLE
    private var communicationSessionActive: Boolean = false
    private var lastSttLanguage: String = "auto"
    private var focusLost: Boolean = false
    private var lastInput: LastSyncInput? = null

    val currentOwner: TalkAudioOwner
        get() = activeOwner

    val isFocusLost: Boolean
        get() = focusLost

    suspend fun sync(
        route: AppRoute,
        talk: TalkSessionState,
        prefs: TalkPreferences,
        hasMicPermission: Boolean,
    ) = mutex.withLock {
        lastInput = LastSyncInput(route, talk, prefs, hasMicPermission)
        syncLocked(route, talk, prefs, hasMicPermission)
    }

    suspend fun onAudioFocusChanged(event: AudioFocusEvent) = mutex.withLock {
        when (event) {
            AudioFocusEvent.LOSS,
            AudioFocusEvent.LOSS_TRANSIENT,
            -> {
                focusLost = true
                stopMicCaptureLocked()
                stopPlaybackLocked()
            }
            AudioFocusEvent.LOSS_TRANSIENT_CAN_DUCK -> Unit
            AudioFocusEvent.GAIN -> {
                if (focusLost) {
                    focusLost = false
                    val input = lastInput
                    if (input != null) {
                        syncLocked(input.route, input.talk, input.prefs, input.hasMicPermission)
                    }
                }
            }
        }
    }

    fun onVadBargeInDetected() {
        stopPlaybackLocked()
        callbacks.onTriggerBargeIn(TalkBargeInAction.INTERRUPT_SPEECH)
    }

    fun stopPlaybackImmediately() {
        stopPlaybackLocked()
    }

    suspend fun stopAllAudio(stopPlayback: Boolean, releaseSession: Boolean = false) = mutex.withLock {
        stopMicCaptureLocked()
        if (stopPlayback) {
            stopPlaybackLocked()
        }
        if (releaseSession && communicationSessionActive) {
            audioSession.releaseCommunicationSession()
            communicationSessionActive = false
        }
    }

    suspend fun release() = mutex.withLock {
        stopMicCaptureLocked()
        stopPlaybackLocked()
        if (communicationSessionActive) {
            audioSession.releaseCommunicationSession()
            communicationSessionActive = false
        }
        speechRecognizer.release()
        speechSynthesizer.release()
        player.release()
    }

    private suspend fun syncLocked(
        route: AppRoute,
        talk: TalkSessionState,
        prefs: TalkPreferences,
        hasMicPermission: Boolean,
    ) {
        callbacks.onDeviceSpeechAvailabilityChanged(speechRecognizer.isAvailable)
        callbacks.onMicPermissionChanged(hasMicPermission)

        val talkSessionLive = route == AppRoute.VOICE && talk.active && talk.phase != TalkPhase.ENDED
        if (!talkSessionLive) {
            focusLost = false
            stopMicCaptureLocked()
            stopPlaybackLocked()
            if (communicationSessionActive) {
                audioSession.releaseCommunicationSession()
                communicationSessionActive = false
            }
            return
        }

        val outputRoute = if (!communicationSessionActive) {
            communicationSessionActive = true
            audioSession.ensureCommunicationSession()
        } else {
            audioSession.currentOutputRoute()
        }

        val desiredOwner = resolveDesiredTalkAudioOwner(
            route = route,
            talk = talk,
            prefs = prefs,
            hasMicPermission = hasMicPermission,
            isDeviceSpeechAvailable = speechRecognizer.isAvailable,
            outputRoute = outputRoute,
            focusLost = focusLost,
        )

        if (desiredOwner == activeOwner &&
            (desiredOwner != TalkAudioOwner.ON_DEVICE_STT || lastSttLanguage == prefs.language)
        ) {
            return
        }

        stopMicCaptureLocked()

        when (desiredOwner) {
            TalkAudioOwner.IDLE -> {
                activeOwner = TalkAudioOwner.IDLE
            }
            TalkAudioOwner.PLAYBACK_ONLY -> {
                activeOwner = TalkAudioOwner.PLAYBACK_ONLY
            }
            TalkAudioOwner.STREAM_TWO_WAY -> {
                recorder.start(TalkCaptureMode.STREAM_TWO_WAY)
                activeOwner = TalkAudioOwner.STREAM_TWO_WAY
            }
            TalkAudioOwner.BARGE_IN_MONITOR -> {
                recorder.start(TalkCaptureMode.BARGE_IN_MONITOR)
                activeOwner = TalkAudioOwner.BARGE_IN_MONITOR
            }
            TalkAudioOwner.ON_DEVICE_STT -> {
                lastSttLanguage = prefs.language
                speechRecognizer.startListening(
                    language = prefs.language,
                    onPartial = { partial -> callbacks.onOnDeviceSpeechPartial(partial) },
                    onFinal = { finalText -> callbacks.onOnDeviceSpeechFinal(finalText) },
                    onRmsChanged = { rms -> callbacks.onMicRmsUpdated(rms) },
                    onError = { _, message -> callbacks.onErrorMessage(message) },
                )
                activeOwner = TalkAudioOwner.ON_DEVICE_STT
            }
        }
    }

    private suspend fun stopMicCaptureLocked() {
        when (activeOwner) {
            TalkAudioOwner.STREAM_TWO_WAY,
            TalkAudioOwner.BARGE_IN_MONITOR,
            -> {
                recorder.stopAndJoin()
            }
            TalkAudioOwner.ON_DEVICE_STT -> {
                awaitSpeechRecognizerStop()
            }
            TalkAudioOwner.IDLE,
            TalkAudioOwner.PLAYBACK_ONLY,
            -> Unit
        }
        activeOwner = TalkAudioOwner.IDLE
    }

    private fun stopPlaybackLocked() {
        player.stopAndFlush()
        speechSynthesizer.stop()
    }
}
