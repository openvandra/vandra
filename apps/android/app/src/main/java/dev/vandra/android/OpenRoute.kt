package dev.vandra.android

// OpenRoute is the page's address for a link the app was given, opened,
// scanned or pasted: the text as it is, in #/open/, for the page to read.
// The app reads nothing of it, so a new kind of link needs no new app.
object OpenRoute {
    private const val UNRESERVED = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-._~"

    fun of(text: String): String? {
        if (text.isEmpty() || text.length > 4096) return null
        // Everything but unreserved ASCII is escaped: the route goes into
        // the page's address and nothing else.
        val escaped = StringBuilder()
        for (b in text.toByteArray(Charsets.UTF_8)) {
            val c = b.toInt() and 0xff
            if (c < 0x80 && UNRESERVED.indexOf(c.toChar()) >= 0) {
                escaped.append(c.toChar())
            } else {
                escaped.append('%').append("0123456789ABCDEF"[c shr 4]).append("0123456789ABCDEF"[c and 15])
            }
        }
        return "${LocalOrigin.URL}#/open/$escaped"
    }
}
