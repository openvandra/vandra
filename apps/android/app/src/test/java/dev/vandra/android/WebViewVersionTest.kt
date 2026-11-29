package dev.vandra.android

import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class WebViewVersionTest {
    @Test
    fun refusesAWebViewWithoutX25519() {
        assertTrue(WebViewVersion.enough("133.0.6943.49"))
        assertFalse(WebViewVersion.enough("124.0.6367.219"))
        assertFalse(WebViewVersion.enough(null))
        assertFalse(WebViewVersion.enough("dev"))
    }
}
