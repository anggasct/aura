package dev.aura.mobile.talk

import dev.aura.mobile.protocol.TalkBackend
import dev.aura.mobile.protocol.TalkBargeInAction
import dev.aura.mobile.protocol.TalkPhase
import dev.aura.mobile.protocol.TalkPreferences
import dev.aura.mobile.protocol.TalkSessionState
import dev.aura.mobile.ui.state.AppRoute
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.launch
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertIs
import kotlin.test.assertNull
import kotlin.test.assertTrue

@OptIn(ExperimentalCoroutinesApi::class)
class TalkAudioCoordinatorTest {

    private class FakeRecorder : TalkRecorderPort {
        val startedModes = mutableListOf<TalkCaptureMode>()
        var stopGate: CompletableDeferred<Unit>? = null
        var stopStarted = false
        var stopCompleted = false

        override fun start(mode: TalkCaptureMode) {
            startedModes.add(mode)
        }

        override suspend fun stopAndJoin() {
            stopStarted = true
            stopGate?.await()
            stopCompleted = true
        }
    }

    private class FakePlayer : TalkPlayerPort {
        var stopCount = 0
        var released = false
        override fun stopAndFlush() { stopCount++ }
        override fun release() { released = true }
    }

    private class FakeRecognizer : OnDeviceSpeechRecognizer {
        override var isAvailable: Boolean = true
        var startCount = 0
        var stopCount = 0
        var lastLanguage: String = ""

        override fun startListening(
            language: String,
            onPartial: (String) -> Unit,
            onFinal: (String) -> Unit,
            onRmsChanged: (Float) -> Unit,
            onError: (code: Int, message: String) -> Unit,
        ) {
            startCount++
            lastLanguage = language
        }

        override fun stopListening() {
            stopCount++
        }

        override fun release() = Unit
    }

    private class FakeSynthesizer : DeviceSpeechSynthesizer {
        override val isReady: Boolean = true
        var stopCount = 0
        override fun enqueueChunk(
            generationId: Long,
            seq: Int,
            text: String,
            languageHint: String,
            final: Boolean,
            onStart: () -> Unit,
            onDone: (finalChunk: Boolean) -> Unit,
        ) = Unit
        override fun stop() { stopCount++ }
        override fun release() = Unit
    }

    private class FakeAudioSession(var route: AudioOutputRoute = AudioOutputRoute.LOUDSPEAKER) : TalkAudioSessionPort {
        var ensureCalls = 0
        var releaseCalls = 0
        override fun ensureCommunicationSession(): AudioOutputRoute {
            ensureCalls++
            return route
        }
        override fun currentOutputRoute(): AudioOutputRoute = route
        override fun releaseCommunicationSession() { releaseCalls++ }
    }

    private class RecordingCallbacks : TalkAudioCallbacks {
        val bargeIns = mutableListOf<TalkBargeInAction>()
        val errors = mutableListOf<String>()
        override fun onDeviceSpeechAvailabilityChanged(available: Boolean) = Unit
        override fun onMicPermissionChanged(granted: Boolean) = Unit
        override fun onOnDeviceSpeechPartial(text: String) = Unit
        override fun onOnDeviceSpeechFinal(text: String) = Unit
        override fun onMicRmsUpdated(rms: Float) = Unit
        override fun onTriggerBargeIn(action: TalkBargeInAction) { bargeIns.add(action) }
        override fun onErrorMessage(message: String) { errors.add(message) }
    }

    @Test
    fun micTransitionAwaitsRecorderStopAndJoinBeforeStartingSpeechRecognizer() = runTest(UnconfinedTestDispatcher()) {
        val recorder = FakeRecorder()
        val player = FakePlayer()
        val recognizer = FakeRecognizer()
        val synth = FakeSynthesizer()
        val session = FakeAudioSession(AudioOutputRoute.LOUDSPEAKER)
        val callbacks = RecordingCallbacks()
        val coordinator = TalkAudioCoordinator(callbacks, recorder, player, recognizer, synth, session)

        val twoWayTalk = TalkSessionState(
            active = true,
            phase = TalkPhase.LISTENING,
            effectiveStt = TalkBackend.SERVER,
            effectiveTts = TalkBackend.SERVER,
        )
        coordinator.sync(AppRoute.VOICE, twoWayTalk, TalkPreferences(), hasMicPermission = true)
        assertEquals(TalkAudioOwner.STREAM_TWO_WAY, coordinator.currentOwner)
        assertEquals(listOf(TalkCaptureMode.STREAM_TWO_WAY), recorder.startedModes)

        val gate = CompletableDeferred<Unit>()
        recorder.stopGate = gate
        val onDeviceTalk = twoWayTalk.copy(effectiveStt = TalkBackend.DEVICE)

        val transitionJob = launch {
            coordinator.sync(AppRoute.VOICE, onDeviceTalk, TalkPreferences(), hasMicPermission = true)
        }
        runCurrent()

        assertTrue(recorder.stopStarted)
        assertFalse(recorder.stopCompleted)
        assertEquals(0, recognizer.startCount)

        gate.complete(Unit)
        transitionJob.join()

        assertTrue(recorder.stopCompleted)
        assertEquals(1, recognizer.startCount)
        assertEquals(TalkAudioOwner.ON_DEVICE_STT, coordinator.currentOwner)
        assertEquals(0, session.releaseCalls)
    }

    @Test
    fun loudspeakerDeviceTtsDisablesAcousticBargeInWhileHeadsetEnablesIt() = runTest(UnconfinedTestDispatcher()) {
        val recorder = FakeRecorder()
        val player = FakePlayer()
        val recognizer = FakeRecognizer()
        val synth = FakeSynthesizer()
        val session = FakeAudioSession(AudioOutputRoute.LOUDSPEAKER)
        val callbacks = RecordingCallbacks()
        val coordinator = TalkAudioCoordinator(callbacks, recorder, player, recognizer, synth, session)

        val speakingDeviceTts = TalkSessionState(
            active = true,
            phase = TalkPhase.SPEAKING,
            effectiveStt = TalkBackend.DEVICE,
            effectiveTts = TalkBackend.DEVICE,
            deviceTtsSpeaking = true,
        )
        val prefs = TalkPreferences(bargeInEnabled = true)

        coordinator.sync(AppRoute.VOICE, speakingDeviceTts, prefs, hasMicPermission = true)
        assertEquals(TalkAudioOwner.PLAYBACK_ONLY, coordinator.currentOwner)
        assertTrue(recorder.startedModes.isEmpty())

        coordinator.onVadBargeInDetected()
        assertEquals(listOf(TalkBargeInAction.INTERRUPT_SPEECH), callbacks.bargeIns)
        assertEquals(1, player.stopCount)
        assertEquals(1, synth.stopCount)

        session.route = AudioOutputRoute.BLUETOOTH_HEADSET
        coordinator.sync(AppRoute.VOICE, speakingDeviceTts, prefs, hasMicPermission = true)
        assertEquals(TalkAudioOwner.BARGE_IN_MONITOR, coordinator.currentOwner)
        assertEquals(listOf(TalkCaptureMode.BARGE_IN_MONITOR), recorder.startedModes)

        session.route = AudioOutputRoute.WIRED_HEADSET
        coordinator.sync(AppRoute.VOICE, speakingDeviceTts, prefs, hasMicPermission = true)
        assertEquals(TalkAudioOwner.BARGE_IN_MONITOR, coordinator.currentOwner)
    }

    @Test
    fun audioFocusLossPausesCaptureAndPlaybackAndGainResumes() = runTest(UnconfinedTestDispatcher()) {
        val recorder = FakeRecorder()
        val player = FakePlayer()
        val recognizer = FakeRecognizer()
        val synth = FakeSynthesizer()
        val session = FakeAudioSession(AudioOutputRoute.LOUDSPEAKER)
        val callbacks = RecordingCallbacks()
        val coordinator = TalkAudioCoordinator(callbacks, recorder, player, recognizer, synth, session)

        val listeningTalk = TalkSessionState(
            active = true,
            phase = TalkPhase.LISTENING,
            effectiveStt = TalkBackend.DEVICE,
            effectiveTts = TalkBackend.DEVICE,
        )
        coordinator.sync(AppRoute.VOICE, listeningTalk, TalkPreferences(), hasMicPermission = true)
        assertEquals(TalkAudioOwner.ON_DEVICE_STT, coordinator.currentOwner)
        assertEquals(1, recognizer.startCount)

        coordinator.onAudioFocusChanged(AudioFocusEvent.LOSS)
        assertTrue(coordinator.isFocusLost)
        assertEquals(TalkAudioOwner.IDLE, coordinator.currentOwner)
        assertEquals(1, recognizer.stopCount)
        assertEquals(1, player.stopCount)
        assertEquals(1, synth.stopCount)

        coordinator.onAudioFocusChanged(AudioFocusEvent.GAIN)
        assertFalse(coordinator.isFocusLost)
        assertEquals(TalkAudioOwner.ON_DEVICE_STT, coordinator.currentOwner)
        assertEquals(2, recognizer.startCount)
    }

    @Test
    fun speechRecognizerBackoffCapsConsecutiveFatalRetriesAndResolvesLanguageAutoCleanly() {
        val policy = SpeechRecognizerBackoffPolicy()

        val d1 = assertIs<SttBackoffDecision.RetryAfter>(policy.onError(SttErrorKind.FATAL))
        val d2 = assertIs<SttBackoffDecision.RetryAfter>(policy.onError(SttErrorKind.FATAL))
        val d3 = assertIs<SttBackoffDecision.RetryAfter>(policy.onError(SttErrorKind.FATAL))
        val d4 = assertIs<SttBackoffDecision.RetryAfter>(policy.onError(SttErrorKind.FATAL))
        val d5 = assertIs<SttBackoffDecision.StopWithError>(policy.onError(SttErrorKind.FATAL, "Paused"))

        assertEquals(300L, d1.delayMs)
        assertEquals(800L, d2.delayMs)
        assertEquals(2_000L, d3.delayMs)
        assertEquals(5_000L, d4.delayMs)
        assertEquals("Paused", d5.message)

        policy.onSpeechResult()
        assertEquals(0, policy.fatalErrorCount)
        val afterReset = assertIs<SttBackoffDecision.RetryAfter>(policy.onError(SttErrorKind.FATAL))
        assertEquals(300L, afterReset.delayMs)

        val autoEnDevice = resolveSpeechLanguageConfig("auto", "en-US")
        assertNull(autoEnDevice.explicitLanguageTag)
        assertTrue(autoEnDevice.enableLanguageDetection)
        assertEquals(listOf("id-ID", "en-US"), autoEnDevice.allowedDetectionLanguages)

        val autoIdDevice = resolveSpeechLanguageConfig("auto", "in-ID")
        assertNull(autoIdDevice.explicitLanguageTag)
        assertEquals("id-ID", autoIdDevice.preferredLanguageTag)

        val explicitId = resolveSpeechLanguageConfig("id", "en-US")
        assertEquals("id-ID", explicitId.explicitLanguageTag)
        assertFalse(explicitId.enableLanguageDetection)
    }
}
