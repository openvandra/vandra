package dev.vandra.android

// WebViewVersion is the least system WebView the page runs in: the first
// whose Web Crypto has X25519, which a device's key is.
object WebViewVersion {
    const val LEAST = 133

    fun enough(version: String?): Boolean =
        version?.substringBefore('.')?.toIntOrNull()?.let { it >= LEAST } ?: false
}
