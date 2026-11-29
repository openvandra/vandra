package dev.vandra.android

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class OpenRouteTest {
    @Test
    fun aLinkGoesToThePageAsItIs() {
        assertEquals(
            "${LocalOrigin.URL}#/open/vandra%3A%2F%2Frelays%2Fr.example%23x%3D%C3%A9%20",
            OpenRoute.of("vandra://relays/r.example#x=é "),
        )
        assertNull(OpenRoute.of(""))
        assertNull(OpenRoute.of("a".repeat(4097)))
    }
}
