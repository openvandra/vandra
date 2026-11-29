package dev.vandra.android

// ShellMessage is what the page tells the app: whether the workspace
// shows, the colour at its edges, how to pair, and whether to look for
// Nodes on the local network.
sealed interface ShellMessage {
    data class View(val workspace: Boolean) : ShellMessage
    data class Color(val rgb: Int) : ShellMessage
    data class Pair(val scan: Boolean) : ShellMessage
    data class Discover(val on: Boolean) : ShellMessage
    data class App(val install: Boolean) : ShellMessage

    companion object {
        private val color = Regex("""^\{"kind":"color","color":"#([0-9a-f]{6})"\}$""")

        // parse takes only the exact messages the page sends.
        fun parse(body: String): ShellMessage? = when (body) {
            """{"kind":"view","view":"workspace"}""" -> View(true)
            """{"kind":"view","view":"setup"}""" -> View(false)
            """{"kind":"pair","how":"scan"}""" -> Pair(true)
            """{"kind":"pair","how":"paste"}""" -> Pair(false)
            """{"kind":"discover","on":true}""" -> Discover(true)
            """{"kind":"discover","on":false}""" -> Discover(false)
            """{"kind":"app","do":"check"}""" -> App(false)
            """{"kind":"app","do":"install"}""" -> App(true)
            else -> color.matchEntire(body)?.let { Color(it.groupValues[1].toInt(16)) }
        }
    }
}
