package dev.vandra.android

import android.content.ContentResolver
import android.content.ContentUris
import android.content.ContentValues
import android.content.Context
import android.net.Uri
import android.os.Bundle
import android.os.Environment
import android.os.Handler
import android.os.Looper
import android.provider.MediaStore
import android.util.Base64
import org.json.JSONObject
import java.io.OutputStream

// Only the trusted main frame calls this. Incomplete files stay pending and
// are removed when the page goes away; each write is at most 48 KiB.
class FileDownloads private constructor(private val context: Context) {
    companion object {
        private var instance: FileDownloads? = null

        // Activity recreation shares the same worker and its cleanup order.
        fun get(context: Context): FileDownloads = instance
            ?: FileDownloads(context.applicationContext).also { instance = it }
    }
    private data class Job(val uri: Uri, val stream: OutputStream)
    private val jobs = mutableMapOf<String, Job>()
    private val resolver get() = context.contentResolver
    private val main = Handler(Looper.getMainLooper())
    private var generation = 0
    private var recovered = false
    private val worker = FileWorker(onCancel = { discard(it) }) {
        discardAll()
        runCatching { recover() }
    }

    init {
        worker.clear()
    }

    // Recovery runs once per process, before new pending files are created.
    // A provider failure is retried by the next request, never by deleting
    // files already active in this process.
    private fun recover() {
        if (recovered) return
        val collection = MediaStore.Downloads.EXTERNAL_CONTENT_URI
        val query = Bundle().apply {
            putInt(MediaStore.QUERY_ARG_MATCH_PENDING, MediaStore.MATCH_INCLUDE)
            putString(
                ContentResolver.QUERY_ARG_SQL_SELECTION,
                "${MediaStore.Downloads.IS_PENDING} = 1 AND ${MediaStore.Downloads.OWNER_PACKAGE_NAME} = ?",
            )
            putStringArray(ContentResolver.QUERY_ARG_SQL_SELECTION_ARGS, arrayOf(context.packageName))
        }
        val cursor = resolver.query(collection, arrayOf(MediaStore.Downloads._ID), query, null)
            ?: error("could not read pending downloads")
        cursor.use {
            while (it.moveToNext()) {
                resolver.delete(ContentUris.withAppendedId(collection, it.getLong(0)), null, null)
            }
        }
        recovered = true
    }

    fun receive(body: String, reply: (String) -> Unit): Boolean {
        if (body.length > 67_000) return true
        val message = try { JSONObject(body) } catch (_: Exception) { return false }
        if (message.optString("kind") != "file") return false
        val id = message.optString("id")
        if (!id.matches(Regex("[a-f0-9-]{36}"))) return true
        if (message.opt("op") == "abort" && message.opt("id") is String && message.opt("data") is String) {
            worker.cancel(id)
            reply(JSONObject().put("kind", "file").put("id", id).toString())
            return true
        }
        val page = generation
        if (!worker.submit(id) {
            val answer = process(message, id)
            main.post { if (page == generation) reply(answer) }
        }) {
            reply(JSONObject().put("kind", "file").put("id", id)
                .put("error", "Too many file requests").toString())
        }
        return true
    }

    private fun process(message: JSONObject, id: String): String {
        val answer = JSONObject().put("kind", "file").put("id", id)
        try {
            recover()
            require(message.opt("id") is String && message.opt("op") is String && message.opt("data") is String) {
                "invalid file request"
            }
            val data = message.optString("data")
            when (message.optString("op")) {
                "start" -> {
                    require(jobs.size < 4 && !jobs.containsKey(id)) { "too many files" }
                    require(data.isNotBlank() && data.length <= 255) { "invalid file name" }
                    val name = data.map { if (it == '/' || it == '\\' || it.code < 32) '-' else it }.joinToString("")
                    val values = ContentValues().apply {
                        put(MediaStore.Downloads.DISPLAY_NAME, name)
                        put(MediaStore.Downloads.MIME_TYPE, "application/octet-stream")
                        put(MediaStore.Downloads.RELATIVE_PATH, Environment.DIRECTORY_DOWNLOADS)
                        put(MediaStore.Downloads.IS_PENDING, 1)
                    }
                    val uri = resolver.insert(MediaStore.Downloads.EXTERNAL_CONTENT_URI, values)
                        ?: error("could not create file")
                    try {
                        val stream = resolver.openOutputStream(uri) ?: error("could not open file")
                        jobs[id] = Job(uri, stream)
                        worker.keep(id)
                    } catch (e: Exception) {
                        resolver.delete(uri, null, null)
                        throw e
                    }
                }
                "write" -> {
                    require(data.length <= 65_536) { "file chunk too large" }
                    val job = jobs[id] ?: error("no file")
                    job.stream.write(Base64.decode(data, Base64.NO_WRAP))
                }
                "close" -> {
                    val job = jobs[id] ?: error("no file")
                    job.stream.close()
                    check(resolver.update(job.uri, ContentValues().apply {
                        put(MediaStore.Downloads.IS_PENDING, 0)
                    }, null, null) == 1) { "could not publish file" }
                    jobs.remove(id)
                    worker.release(id)
                }
                else -> error("unknown file operation")
            }
        } catch (_: Exception) {
            discard(id)
            answer.put("error", "Could not save file")
        }
        return answer.toString()
    }

    private fun discard(id: String) {
        worker.release(id)
        val job = jobs.remove(id) ?: return
        runCatching { job.stream.close() }
        runCatching { resolver.delete(job.uri, null, null) }
    }

    private fun discardAll() {
        jobs.keys.toList().forEach(::discard)
    }

    fun clear() {
        generation++
        worker.clear()
    }
}
