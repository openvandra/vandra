package dev.vandra.android

import android.content.Context
import android.content.Intent
import android.os.Build
import android.os.Handler
import android.os.Looper
import java.io.File
import java.util.concurrent.Executors

// AppUpdate checks the stable channel's release manifest for a newer
// Vandra apk and, when asked, downloads it and hands it to the system
// installer. The installer only replaces Vandra with an apk signed as the
// one installed is, and AppUpdate checks the same before it offers one, so
// a tampered manifest cannot install a foreign build. The page drives it
// over the shell bridge and hears each state back as a "kind":"app" event.
object AppUpdate {
    private val main = Handler(Looper.getMainLooper())
    private var foreground: MainActivity? = null
    private var confirmation: Intent? = null
    private var offer: UpdateDownload.Found? = null
    private var busy = false
    private var started = false
    private var last: String? = null
    private val io = Executors.newSingleThreadExecutor()

    // script tells the page this shell installs its own updates, and the
    // version it runs, before it loads.
    fun script(version: String, code: Long) =
        "window.vandraApp = {\"version\":${jsonString(version)},\"code\":$code};"

    fun resume(activity: MainActivity) {
        foreground = activity
        val id = activity.updateSession()
        val exists = id >= 0 && runCatching {
            activity.packageManager.packageInstaller.mySessions.any { it.sessionId == id }
        }.getOrDefault(false)
        val restore = resumeSession(exists, started, confirmation != null)
        if (!started) {
            started = true
            val context = activity.applicationContext
            val keep = if (restore) id else -1
            io.execute { runCatching { context.abandonUpdates(keep) } }
            if (restore) {
                busy = true
                report(activity, InstallResult.CONFIRM.state)
            } else if (id >= 0) {
                // Keep the marker for a replacement broadcast still in flight.
                activity.updateStore().edit().remove("session").apply()
                confirmation = null
            }
        } else if (id >= 0 && !restore) {
            return finish(activity, InstallResult.CANCEL)
        }
        last?.let(activity::reportUpdate)
        confirmation?.let(::confirm)
    }

    fun pause(activity: MainActivity) {
        if (foreground === activity) foreground = null
    }

    internal fun confirm(intent: Intent) {
        confirmation = intent
        val activity = foreground ?: return
        confirmation = null
        try {
            activity.startActivity(intent)
        } catch (_: Exception) {
            finish(activity, InstallResult.FAILED)
        }
    }

    internal fun finish(context: Context, result: InstallResult) {
        confirmation = null
        busy = false
        if (result == InstallResult.SUCCESS) {
            context.updateStore().edit().remove("session").apply()
            offer = null
        } else {
            context.updateStore().edit().clear().apply()
            if (result == InstallResult.CANCEL && offer == null) return check(context)
        }
        report(context, result.state, result.error)
    }

    private fun report(context: Context, state: String, error: String? = null) {
        val json = event(context, state, offer?.version, offer?.notes, error)
        last = json
        foreground?.reportUpdate(json)
    }

    private fun available(context: Context) {
        report(context, if (offer == null) "current" else "available")
    }

    fun check(context: Context) {
        if (busy) {
            last?.let { foreground?.reportUpdate(it) }
            return
        }
        busy = true
        io.execute {
            try {
                val found = UpdateDownload.fetchManifest()?.takeIf { it.built > installedCode(context) }
                main.post {
                    busy = false
                    offer = found
                    available(context)
                }
            } catch (e: Exception) {
                main.post {
                    busy = false
                    report(context, "error", e.message ?: "check failed")
                }
            }
        }
    }

    fun install(context: Context) {
        if (busy || Build.VERSION.SDK_INT < 34) return
        val found = offer ?: return check(context)
        busy = true
        report(context, "downloading")
        if (!context.packageManager.canRequestPackageInstalls()) {
            try {
                val activity = foreground ?: return finish(context, InstallResult.CANCEL)
                activity.requestInstallPermission()
            } catch (_: Exception) {
                finish(context, InstallResult.BLOCKED)
            }
            return
        }
        io.execute {
            try {
                val apk = UpdateDownload.verified(context, found)
                context.commitUpdate(apk, found.built)
                main.post { if (context.updateSession() >= 0) report(context, InstallResult.CONFIRM.state) }
            } catch (e: Exception) {
                main.post {
                    busy = false
                    report(context, "error", e.message ?: "update failed")
                }
            } finally {
                File(context.cacheDir, UpdateDownload.updatesDir).deleteRecursively()
            }
        }
    }

    fun permissionResult(context: Context) {
        busy = false
        if (context.packageManager.canRequestPackageInstalls()) install(context) else available(context)
    }

    private fun installed(context: Context) =
        context.packageManager.getPackageInfo(context.packageName, 0)

    private fun installedCode(context: Context) = installed(context).longVersionCode

    private fun event(context: Context, state: String, available: String?, notes: String?, error: String?) =
        buildString {
            append("""{"kind":"app","state":"""").append(state).append('"')
            append(""","installed":""").append(jsonString(installed(context).versionName ?: "dev"))
            available?.let { append(""","available":""").append(jsonString(it)) }
            notes?.let { append(""","notes":""").append(jsonString(it)) }
            error?.let { append(""","error":""").append(jsonString(it)) }
            append('}')
        }
}
