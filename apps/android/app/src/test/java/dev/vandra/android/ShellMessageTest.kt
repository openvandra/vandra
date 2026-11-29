package dev.vandra.android

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class ShellMessageTest {
    @Test
    fun takesOnlyThePagesExactMessages() {
        assertEquals(ShellMessage.View(true), ShellMessage.parse("""{"kind":"view","view":"workspace"}"""))
        assertEquals(ShellMessage.Color(0x1a2b3c), ShellMessage.parse("""{"kind":"color","color":"#1a2b3c"}"""))
        assertEquals(ShellMessage.Pair(true), ShellMessage.parse("""{"kind":"pair","how":"scan"}"""))
        assertEquals(ShellMessage.Pair(false), ShellMessage.parse("""{"kind":"pair","how":"paste"}"""))
        assertEquals(ShellMessage.Discover(true), ShellMessage.parse("""{"kind":"discover","on":true}"""))
        assertEquals(ShellMessage.App(false), ShellMessage.parse("""{"kind":"app","do":"check"}"""))
        assertEquals(ShellMessage.App(true), ShellMessage.parse("""{"kind":"app","do":"install"}"""))
        for (body in listOf(
            """{"kind":"view","view":"other"}""",
            """{"kind":"color","color":"red"}""",
            """{"kind":"view","view":"workspace","x":1}""",
            """{"kind":"pair","how":"https://example.com/#/networks/x"}""",
            """{"kind":"discover","on":"yes"}""",
            """{"kind":"app","do":"download"}""",
        )) assertNull(body, ShellMessage.parse(body))
    }
}
