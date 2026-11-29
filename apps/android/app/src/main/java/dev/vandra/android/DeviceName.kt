package dev.vandra.android

// DeviceName is what the app calls this phone when it pairs: the name its
// owner gave it in the system's settings, or else its maker and model.
object DeviceName {
    // The roster holds a name of at most this many bytes.
    private const val MAX_BYTES = 64

    fun of(given: String?, maker: String, model: String): String {
        clean(given.orEmpty()).takeIf { it.isNotEmpty() }?.let { return it }
        val made = maker.replaceFirstChar { it.titlecase() }
        return clean(if (model.startsWith(maker, ignoreCase = true)) model else "$made $model").ifEmpty { "Android" }
    }

    // clean drops control characters and spaces at the ends, and cuts what
    // is left to whole characters within the roster's bound.
    private fun clean(s: String): String {
        var name = s.filterNot(Char::isISOControl).trim()
        while (name.toByteArray(Charsets.UTF_8).size > MAX_BYTES) {
            val end = name.offsetByCodePoints(name.length, -1)
            name = name.substring(0, end)
        }
        return name.trim()
    }

    // script names this phone to the page before it runs.
    fun script(name: String) = "window.vandraDevice = ${jsonString(name)};"
}
