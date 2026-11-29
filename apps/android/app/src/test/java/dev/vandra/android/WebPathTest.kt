package dev.vandra.android

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class WebPathTest {
    private val files = setOf("index.html", "assets/app.js", "a+b.png")

    private fun file(target: String) = WebPath.file(target) { it in files }

    @Test
    fun servesFilesAndThePageForRoutes() {
        assertEquals("index.html", file("/"))
        assertEquals("assets/app.js", file("/assets/app.js?v=1"))
        assertEquals("a+b.png", file("/a+b.png"))
        assertEquals("index.html", file("/s/abc"))
        assertNull(file("/assets/missing.js"))
    }

    @Test
    fun refusesPathsThatCouldLeaveTheFolder() {
        for (target in listOf("../x", "//evil/x", "/../secret", "/a/%2e%2e/b", "/a\\b", "/a%00b", "/%zz")) {
            assertNull(target, WebPath.resolve(target))
        }
    }
}
