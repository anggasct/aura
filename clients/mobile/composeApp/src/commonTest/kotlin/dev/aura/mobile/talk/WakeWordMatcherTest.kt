package dev.aura.mobile.talk

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class WakeWordMatcherTest {

    @Test
    fun matchesDefaultWakePhraseCaseAndPunctuationInsensitively() {
        val exact = WakeWordMatcher.match("Hey Aura")
        assertTrue(exact.matched)
        assertEquals("", exact.remainder)

        val punctuated = WakeWordMatcher.match("hey, aura!")
        assertTrue(punctuated.matched)
        assertEquals("", punctuated.remainder)
    }

    @Test
    fun extractsTrailingCommandPreservingCasing() {
        val m1 = WakeWordMatcher.match("Hey Aura, cek email")
        assertTrue(m1.matched)
        assertEquals("cek email", m1.remainder)

        val m2 = WakeWordMatcher.match("HEY AURA — What's on my Calendar today?")
        assertTrue(m2.matched)
        assertEquals("What's on my Calendar today?", m2.remainder)

        val m3 = WakeWordMatcher.match("um hey aura: ringkas berita pagi")
        assertTrue(m3.matched)
        assertEquals("ringkas berita pagi", m3.remainder)
    }

    @Test
    fun rejectsPartialWordBoundaryCollisionsAndUnrelatedSpeech() {
        assertFalse(WakeWordMatcher.match("they aural check").matched)
        assertFalse(WakeWordMatcher.match("hey aurora borealis").matched)
        assertFalse(WakeWordMatcher.match("cuaca hari ini cerah").matched)
        assertFalse(WakeWordMatcher.match("   ").matched)
    }

    @Test
    fun supportsCustomWakePhraseAndBlankFallback() {
        val custom = WakeWordMatcher.match("Halo, Aura! buka jadwal", wakePhrase = "Halo Aura")
        assertTrue(custom.matched)
        assertEquals("buka jadwal", custom.remainder)

        val fallback = WakeWordMatcher.match("hey aura cek status", wakePhrase = "   ")
        assertTrue(fallback.matched)
        assertEquals("cek status", fallback.remainder)
    }
}
