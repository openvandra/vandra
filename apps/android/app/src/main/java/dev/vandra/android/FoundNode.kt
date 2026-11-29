package dev.vandra.android

// FoundNode is a Node advertising itself on the local network, as the page
// takes it to knock on: its Network, key and name, at an IPv4 address and
// port this phone can reach.
data class FoundNode(
    val network: String,
    val key: String,
    val name: String,
    val networkName: String?,
    val address: String,
) {
    fun json(): String = buildString {
        append("""{"network":"$network","key":"$key","name":""")
        append(jsonString(name))
        networkName?.let { append(""","networkName":""").append(jsonString(it)) }
        append(""","address":"$address"}""")
    }

    // A local network this phone is on: its address and prefix length.
    data class Local(val address: Int, val bits: Int)

    companion object {
        // The advertisement lists at most this many addresses.
        private const val MAX_LISTED = 12
        private const val MAX_NAME = 64
        private val hex32 = Regex("^[0-9a-f]{64}$")

        // from reads an advertisement's TXT entries; of the addresses it
        // lists and those resolved, it takes one on a network this phone is
        // on, or failing that the first on any local network.
        fun from(txt: Map<String, ByteArray?>, port: Int, resolved: List<Int>, local: List<Local>): FoundNode? {
            fun text(field: String) = txt[field]?.toString(Charsets.UTF_8)
            if (text("v") != "1" || port !in 1..65535) return null
            val network = text("net")?.takeIf(hex32::matches) ?: return null
            val key = text("key")?.takeIf(hex32::matches) ?: return null
            val name = text("name")?.let(::clean)?.takeIf { it.isNotEmpty() } ?: return null
            val networkName = text("network")?.let(::clean)?.takeIf { it.isNotEmpty() }
            val listed = text("addrs").orEmpty().split(',').take(MAX_LISTED).mapNotNull(::ipv4)
            val lan = (listed + resolved).filter(::isLan)
            val addr = lan.firstOrNull { a -> local.any { on(a, it) } } ?: lan.firstOrNull() ?: return null
            return FoundNode(network, key, name, networkName, "${dotted(addr)}:$port")
        }

        fun json(nodes: Collection<FoundNode>) =
            """{"kind":"nearby","nodes":[${nodes.joinToString(",") { it.json() }}]}"""

        fun ipv4(s: String): Int? {
            val parts = s.split('.')
            if (parts.size != 4) return null
            var v = 0
            for (p in parts) {
                if (p.isEmpty() || p.length > 3 || !p.all(Char::isDigit)) return null
                val n = p.toInt()
                if (n > 255) return null
                v = (v shl 8) or n
            }
            return v
        }

        private fun dotted(a: Int) = (3 downTo 0).joinToString(".") { ((a ushr (it * 8)) and 0xff).toString() }

        private fun inPrefix(a: Int, net: Int, bits: Int): Boolean {
            val mask = if (bits == 0) 0 else -1 shl (32 - bits)
            return a and mask == net and mask
        }

        // on says a is a host on l: a network's own address names none.
        private fun on(a: Int, l: Local) = inPrefix(a, l.address, l.bits) && (a != l.address || l.bits >= 31)

        // isLan is a private, link-local or shared address, as Nodes serve.
        private fun isLan(a: Int) =
            inPrefix(a, 0x0a000000, 8) || inPrefix(a, 0xac100000.toInt(), 12) ||
                inPrefix(a, 0xc0a80000.toInt(), 16) || inPrefix(a, 0xa9fe0000.toInt(), 16) ||
                inPrefix(a, 0x64400000, 10)

        // clean keeps a name to what can be shown: no control characters,
        // and not too long.
        private fun clean(s: String) = s.filterNot(Char::isISOControl).trim().take(MAX_NAME)
    }
}
