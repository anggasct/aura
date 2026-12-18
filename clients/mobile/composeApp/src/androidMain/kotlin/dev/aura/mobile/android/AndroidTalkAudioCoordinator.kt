package dev.aura.mobile.android

import dev.aura.mobile.protocol.TalkBackend
import dev.aura.mobile.protocol.TalkBargeInAction
import dev.aura.mobile.protocol.TalkPhase
import dev.aura.mobile.protocol.TalkPreferences
import dev.aura.mobile.protocol.TalkSessionState
import dev.aura.mobile.ui.state.AppRoute
import dev.aura.mobile.ui.state.AuraAppController

/**
 * Arbitrates exclusive microphone ownership on Android between hardware-AEC [AndroidVoiceRecorder]
 * and [AndroidOnDeviceSpeechRecognizer], while coordinating low-latency playback and TTS.
 */
class AndroidTalkAudioCoordinator(
    private val controller: AuraAppController,
    private val recorder: AndroidVoiceRecorder,
    private val player: AndroidVoicePlayer,
    private val speechRecognizer: AndroidOnDeviceSpeechRecognizer,
    private val speechSynthesizer: AndroidDeviceSpeechSynthesizer,
) {
    private enum class ActiveMicOwner {
        NONE,
        RECORDER_TWO_WAY,
        RECORDER_BARGE_IN_MONITOR,
        ON_DEVICE_STT,
    }

    private var activeOwner: ActiveMicOwner = ActiveMicOwner.NONE
    private var lastSttLanguage: String = "auto"

    fun sync(
        route: AppRoute,
        talk: TalkSessionState,
        prefs: TalkPreferences,
        hasMicPermission: Boolean,
    ) {
        controller.onDeviceSpeechAvailabilityChanged(speechRecognizer.isAvailable)
        controller.onMicPermissionChanged(hasMicPermission)

        if (route != AppRoute.VOICE || !talk.active || talk.phase == TalkPhase.ENDED) {
            stopAllAudio(stopPlayback = true)
            return
        }

        if (!hasMicPermission || talk.muted) {
            stopMicCaptureOnly()
            return
        }

        val desiredOwner = when {
            talk.standby -> {
                if (speechRecognizer.isAvailable) ActiveMicOwner.ON_DEVICE_STT else ActiveMicOwner.NONE
            }
            talk.effectiveStt == TalkBackend.SERVER -> {
                ActiveMicOwner.RECORDER_TWO_WAY
            }
            talk.isSpeaking -> {
                if (prefs.bargeInEnabled) ActiveMicOwner.RECORDER_BARGE_IN_MONITOR else ActiveMicOwner.NONE
            }
            else -> {
                if (speechRecognizer.isAvailable) ActiveMicOwner.ON_DEVICE_STT else ActiveMicOwner.RECORDER_TWO_WAY
            }
        }

        if (desiredOwner == activeOwner && (desiredOwner != ActiveMicOwner.ON_DEVICE_STT || lastSttLanguage == prefs.language)) {
            return
        }

        // Stop previous owner before starting the next to prevent AudioRecord/SpeechRecognizer mic contention.
        stopMicCaptureOnly()

        when (desiredOwner) {
            ActiveMicOwner.NONE -> Unit
            ActiveMicOwner.RECORDER_TWO_WAY -> {
                recorder.start(VoiceCaptureMode.STREAM_TWO_WAY)
                activeOwner = ActiveMicOwner.RECORDER_TWO_WAY
            }
            ActiveMicOwner.RECORDER_BARGE_IN_MONITOR -> {
                recorder.start(VoiceCaptureMode.BARGE_IN_MONITOR)
                activeOwner = ActiveMicOwner.RECORDER_BARGE_IN_MONITOR
            }
            ActiveMicOwner.ON_DEVICE_STT -> {
                lastSttLanguage = prefs.language
                speechRecognizer.startListening(
                    language = prefs.language,
                    onPartial = { partial -> controller.onOnDeviceSpeechPartial(partial) },
                    onFinal = { finalText -> controller.onOnDeviceSpeechFinal(finalText) },
                    onRmsChanged = { rms -> controller.onMicRmsUpdated(rms) },
                    onError = { _, message ->
                        controller.showToast(message)
                    },
                )
                activeOwner = ActiveMicOwner.ON_DEVICE_STT
            }
        }
    }

    fun onVadBargeInDetected() {
        player.stopAndFlush()
        speechSynthesizer.stop()
        controller.triggerBargeIn(TalkBargeInAction.INTERRUPT_SPEECH)
    }

    fun stopPlaybackImmediately() {
        player.stopAndFlush()
        speechSynthesizer.stop()
    }

    fun stopAllAudio(stopPlayback: Boolean) {
        stopMicCaptureOnly()
        if (stopPlayback) {
            stopPlaybackImmediately()
        }
    }

    fun release() {
        stopAllAudio(stopPlayback = true)
        speechRecognizer.release()
        speechSynthesizer.release()
        player.release()
    }

    private fun stopMicCaptureOnly() {
        if (activeOwner == ActiveMicOwner.RECORDER_TWO_WAY || activeOwner == ActiveMicOwner.RECORDER_BARGE_IN_MONITOR) {
            recorder.stop()
        }
        if (activeOwner == ActiveMicOwner.ON_DEVICE_STT) {
            speechRecognizer.stopListening()
        }
        activeOwner = ActiveMicOwner.NONE
    }
}
