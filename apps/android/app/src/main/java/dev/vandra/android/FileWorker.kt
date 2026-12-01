package dev.vandra.android

// Cleanup and cancellation have their own slots, independent of the
// bounded request queue. Only live or currently running jobs need a cancel slot.
internal class FileWorker(
    private val onCancel: (String) -> Unit = {},
    private val cleanup: () -> Unit,
) {
    private data class Request(val id: String?, val run: () -> Unit)
    private val lock = Object()
    private val queued = ArrayDeque<Request>()
    private val active = mutableSetOf<String>()
    private val cancelled = mutableSetOf<String>()
    private var running: String? = null
    private var clearing = false

    init {
        Thread({
            while (true) {
                val task = synchronized(lock) {
                    while (!clearing && cancelled.isEmpty() && queued.isEmpty()) lock.wait()
                    when {
                        clearing -> {
                            clearing = false
                            cleanup
                        }
                        cancelled.isNotEmpty() -> {
                            val id = cancelled.first()
                            cancelled.remove(id)
                            val discard: () -> Unit = { onCancel(id) }
                            discard
                        }
                        else -> {
                            val request = queued.removeFirst()
                            running = request.id
                            request.run
                        }
                    }
                }
                try { task() } finally { synchronized(lock) { running = null } }
            }
        }, "vandra-files").apply { isDaemon = true }.start()
    }

    fun submit(id: String? = null, task: () -> Unit): Boolean = synchronized(lock) {
        if (queued.size >= 16) return false
        queued.addLast(Request(id, task))
        lock.notifyAll()
        true
    }

    fun keep(id: String) = synchronized(lock) { active.add(id) }
    fun release(id: String) = synchronized(lock) { active.remove(id) }

    fun cancel(id: String) = synchronized(lock) {
        queued.removeAll { it.id == id }
        // active has at most four files; a start in progress can add one
        // more distinct id. Unknown ids never consume cancellation slots.
        if (id in active || id == running) cancelled.add(id)
        lock.notifyAll()
    }

    fun clear() = synchronized(lock) {
        queued.clear()
        cancelled.clear()
        clearing = true
        lock.notifyAll()
    }
}
