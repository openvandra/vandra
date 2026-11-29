package dev.vandra.android

import java.net.URLDecoder

// WebPath maps a request's path to a file of the bundled web client.
object WebPath {
    // resolve is target's file under the web folder, or null for a path
    // that could leave it.
    fun resolve(target: String): String? {
        if (!target.startsWith("/") || target.startsWith("//")) return null
        val raw = target.substringBefore('?')
        val path = try {
            // A plus is itself in a path, not a space.
            URLDecoder.decode(raw.replace("+", "%2B"), Charsets.UTF_8)
        } catch (_: IllegalArgumentException) {
            return null
        }
        if (path.contains('\u0000') || path.contains('\\')) return null
        val parts = path.split('/').filter { it.isNotEmpty() }
        if (parts.any { it == ".." || it == "." }) return null
        return if (parts.isEmpty()) "index.html" else parts.joinToString("/")
    }

    // file is the file to serve for target: the file itself, or for an
    // app route (no extension) the page.
    fun file(target: String, exists: (String) -> Boolean): String? {
        val file = resolve(target) ?: return null
        if (exists(file)) return file
        if (file.substringAfterLast('/').contains('.')) return null
        return "index.html"
    }
}
