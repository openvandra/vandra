package dev.vandra.android

// Cleanup has its own slot: navigation never waits on storage or loses
// cleanup because the bounded request queue is full.
internal class FileWorker(private val cleanup: () -> Unit) {
    private val lock = Object()
    private val queued = ArrayDeque<() -> Unit>()
    private var clearing = false

    init {
        Thread({
            while (true) {
                val task = synchronized(lock) {
                    while (!clearing && queued.isEmpty()) lock.wait()
                    if (clearing) {
                        clearing = false
                        cleanup
                    } else queued.removeFirst()
                }
                task()
            }
        }, "vandra-files").apply { isDaemon = true }.start()
    }

    fun submit(task: () -> Unit): Boolean = synchronized(lock) {
        if (queued.size >= 16) return false
        queued.addLast(task)
        lock.notifyAll()
        true
    }

    fun clear() = synchronized(lock) {
        queued.clear()
        clearing = true
        lock.notifyAll()
    }
}
