package dev.vandra.android

import org.junit.Assert.*
import org.junit.Test
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit

class FileWorkerTest {
    @Test fun slowStorageDoesNotBlockTheCallerAndCleanupPrecedesNewWork() {
        val entered = CountDownLatch(1)
        val release = CountDownLatch(1)
        val finished = CountDownLatch(1)
        val events = mutableListOf<String>()
        val caller = Thread.currentThread()
        val worker = FileWorker { events.add("cleanup") }
        assertTrue(worker.submit {
            assertNotSame(caller, Thread.currentThread())
            entered.countDown()
            release.await(5, TimeUnit.SECONDS)
            events.add("write")
        })
        assertTrue(entered.await(5, TimeUnit.SECONDS))
        assertTrue(worker.submit { events.add("old page") })
        worker.clear()
        assertTrue(worker.submit { events.add("new page"); finished.countDown() })
        release.countDown()
        assertTrue(finished.await(5, TimeUnit.SECONDS))
        assertEquals(listOf("write", "cleanup", "new page"), events)
    }

    @Test fun queuedStorageRequestsAreBounded() {
        val entered = CountDownLatch(1)
        val release = CountDownLatch(1)
        val cleaned = CountDownLatch(1)
        val worker = FileWorker { cleaned.countDown() }
        worker.submit { entered.countDown(); release.await(5, TimeUnit.SECONDS) }
        assertTrue(entered.await(5, TimeUnit.SECONDS))
        repeat(16) { assertTrue(worker.submit { fail("discarded request ran") }) }
        assertFalse(worker.submit { fail("overflow request ran") })
        worker.clear()
        release.countDown()
        assertTrue(cleaned.await(5, TimeUnit.SECONDS))
    }
}
