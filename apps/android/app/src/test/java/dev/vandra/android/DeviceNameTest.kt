package dev.vandra.android

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class DeviceNameTest {
    @Test
    fun takesTheOwnersNameElseMakerAndModel() {
        assertEquals("Kitchen phone", DeviceName.of(" Kitchen phone\n", "acme", "F100"))
        assertEquals("Acme F100", DeviceName.of(null, "acme", "F100"))
        assertEquals("Google Pixel 9", DeviceName.of("", "Google", "Pixel 9"))
        assertEquals("samsung SM-F946B", DeviceName.of("\u0007", "samsung", "samsung SM-F946B"))
        assertEquals("Android", DeviceName.of(null, "", ""))
    }

    @Test
    fun cutsALongNameToWholeCharactersWithinTheRostersBound() {
        val name = DeviceName.of("折".repeat(30), "acme", "F100")
        assertTrue(name.toByteArray(Charsets.UTF_8).size <= 64)
        assertEquals("折".repeat(21), name)
    }

    @Test
    fun namesThePhoneToThePageAsAString() {
        assertEquals("""window.vandraDevice = "a\"b\\c\u000a</script>";""", DeviceName.script("a\"b\\c\n</script>"))
    }
}
