package dev.vandra.android

// jsonString spells s as a JSON string, for the page to read.
fun jsonString(s: String): String = buildString {
    append('"')
    for (c in s) when (c) {
        '"' -> append("\\\"")
        '\\' -> append("\\\\")
        '\u2028', '\u2029' -> append("\\u%04x".format(c.code))
        else -> if (c < ' ') append("\\u%04x".format(c.code)) else append(c)
    }
    append('"')
}
