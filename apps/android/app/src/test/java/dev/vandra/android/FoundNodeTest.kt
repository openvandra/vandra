package dev.vandra.android

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class FoundNodeTest {
    private val net = "ab".repeat(32)
    private val key = "cd".repeat(32)
    private val home = FoundNode.Local(FoundNode.ipv4("192.168.1.30")!!, 24)

    private fun txt(vararg extra: Pair<String, String>) =
        mapOf("v" to "1", "net" to net, "key" to key, "name" to "Studio Mac", *extra)
            .mapValues { it.value.toByteArray() }

    @Test
    fun takesTheAddressOnThePhonesOwnNetwork() {
        val found = FoundNode.from(txt("addrs" to "172.17.0.1,192.168.1.20"), 7878, emptyList(), listOf(home))
        assertEquals("192.168.1.20:7878", found?.address)
        // Elsewhere, the first local address listed.
        val away = FoundNode.from(txt("addrs" to "8.8.8.8,172.17.0.1,192.168.1.20"), 7878, emptyList(), emptyList())
        assertEquals("172.17.0.1:7878", away?.address)
    }

    @Test
    fun rejectsWhatIsNotAWellFormedAdvertisement() {
        val addrs = "addrs" to "192.168.1.20"
        for (bad in listOf(
            txt(addrs) + ("v" to "2".toByteArray()),
            txt(addrs) + ("net" to "AB".repeat(32).toByteArray()),
            txt(addrs) + ("key" to "cd".toByteArray()),
            txt(addrs) + ("name" to "\u0007".toByteArray()),
            txt("addrs" to "8.8.8.8,999.1.1.1,studio.local"),
        )) assertNull(FoundNode.from(bad, 7878, emptyList(), listOf(home)))
        assertNull(FoundNode.from(txt(addrs), 0, emptyList(), listOf(home)))
    }

    @Test
    fun spellsNamesSafelyForThePage() {
        val found = FoundNode.from(txt("addrs" to "192.168.1.20", "name" to "a\"b\\c\u0001", "network" to "Home"), 7878, emptyList(), listOf(home))!!
        assertEquals(
            """{"kind":"nearby","nodes":[{"network":"$net","key":"$key","name":"a\"b\\c","networkName":"Home","address":"192.168.1.20:7878"}]}""",
            FoundNode.json(listOf(found)),
        )
    }
}
