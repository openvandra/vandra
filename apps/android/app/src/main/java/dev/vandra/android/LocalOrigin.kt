package dev.vandra.android

// The page's origin. Its port is part of the device identity: changing it
// loses the web data kept for the origin. It is the iOS shell's too.
object LocalOrigin {
    const val SCHEME = "http"
    const val HOST = "127.0.0.1"
    const val PORT = 47878
    const val ORIGIN = "$SCHEME://$HOST:$PORT"
    const val URL = "$ORIGIN/"
}
