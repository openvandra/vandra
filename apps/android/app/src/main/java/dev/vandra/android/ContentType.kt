package dev.vandra.android

object ContentType {
    // forFile is file's MIME type and, for text, its charset.
    fun forFile(file: String): Pair<String, String?> =
        when (file.substringAfterLast('.', "").lowercase()) {
            "html" -> "text/html" to "utf-8"
            "js" -> "text/javascript" to "utf-8"
            "css" -> "text/css" to "utf-8"
            "svg" -> "image/svg+xml" to null
            "png" -> "image/png" to null
            "woff2" -> "font/woff2" to null
            "json" -> "application/json" to null
            "webmanifest" -> "application/manifest+json" to null
            "wasm" -> "application/wasm" to null
            "ico" -> "image/x-icon" to null
            "txt" -> "text/plain" to "utf-8"
            else -> "application/octet-stream" to null
        }
}
