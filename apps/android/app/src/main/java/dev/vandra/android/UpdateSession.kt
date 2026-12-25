package dev.vandra.android

import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.pm.PackageInstaller
import android.content.pm.PackageInstaller.SessionParams
import android.content.pm.PackageManager
import android.os.Build
import androidx.annotation.RequiresApi
import java.io.File

internal fun Context.updateStore() = getSharedPreferences("app-update", Context.MODE_PRIVATE)

internal fun Context.updateSession() = updateStore().getInt("session", -1)

// A session ID alone cannot recover a confirmation intent after process death.
// Only a fresh callback or the process that submitted it can drive the session.
internal fun resumeSession(exists: Boolean, sameProcess: Boolean, hasPrompt: Boolean) =
    exists && (sameProcess || hasPrompt)

internal fun Context.abandonUpdates(keep: Int = -1) {
    val installer = packageManager.packageInstaller
    installer.mySessions.filter { it.sessionId != keep }.forEach {
        // A session can finish between enumeration and abandonment.
        runCatching { installer.abandonSession(it.sessionId) }
    }
}

@RequiresApi(34)
internal fun Context.commitUpdate(apk: File, code: Long) {
    check(packageManager.canRequestPackageInstalls()) { "Permission to install updates was revoked" }
    abandonUpdates()
    val installer = packageManager.packageInstaller
    val params = SessionParams(SessionParams.MODE_FULL_INSTALL).apply {
        setAppPackageName(packageName)
        setSize(apk.length())
        setInstallReason(PackageManager.INSTALL_REASON_USER)
        setRequireUserAction(SessionParams.USER_ACTION_NOT_REQUIRED)
        // Android only enforces ownership established on initial install.
        setRequestUpdateOwnership(true)
    }
    val id = installer.createSession(params)
    try {
        installer.openSession(id).use { session ->
            session.openWrite("base.apk", 0, apk.length()).use { out ->
                apk.inputStream().use { it.copyTo(out) }
                session.fsync(out)
            }
            apk.delete()
            val callback = PendingIntent.getBroadcast(
                this, id, Intent(this, UpdateStatus::class.java),
                PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_MUTABLE,
            )
            check(updateStore().edit().clear().putInt("session", id)
                .putLong("target", code).putLong("time", System.currentTimeMillis()).commit()) {
                "Could not record update"
            }
            session.commit(callback.intentSender)
        }
    } catch (e: Exception) {
        if (updateSession() == id) updateStore().edit().clear().apply()
        runCatching { installer.abandonSession(id) }
        throw e
    }
}

internal enum class InstallResult(val error: String? = null, val state: String = "error") {
    CONFIRM(state = "ready"),
    SUCCESS(state = "current"),
    CANCEL(state = "available"),
    STORAGE("Not enough storage to install the update"),
    CONFLICT("The update conflicts with an installed package"),
    INCOMPATIBLE("This update is incompatible with your device"),
    INVALID("The update package is invalid"),
    BLOCKED("Installation was blocked by Android"),
    FAILED("Update installation failed"),
}

internal fun installResult(expected: Int, id: Int, status: Int): InstallResult? {
    if (expected < 0 || expected != id) return null
    return when (status) {
        PackageInstaller.STATUS_PENDING_USER_ACTION -> InstallResult.CONFIRM
        PackageInstaller.STATUS_SUCCESS -> InstallResult.SUCCESS
        PackageInstaller.STATUS_FAILURE_ABORTED -> InstallResult.CANCEL
        PackageInstaller.STATUS_FAILURE_STORAGE -> InstallResult.STORAGE
        PackageInstaller.STATUS_FAILURE_CONFLICT -> InstallResult.CONFLICT
        PackageInstaller.STATUS_FAILURE_INCOMPATIBLE -> InstallResult.INCOMPATIBLE
        PackageInstaller.STATUS_FAILURE_INVALID -> InstallResult.INVALID
        PackageInstaller.STATUS_FAILURE_BLOCKED -> InstallResult.BLOCKED
        else -> InstallResult.FAILED
    }
}

class UpdateStatus : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        if (Build.VERSION.SDK_INT < 34) return
        val id = intent.getIntExtra(PackageInstaller.EXTRA_SESSION_ID, -1)
        val status = intent.getIntExtra(PackageInstaller.EXTRA_STATUS, PackageInstaller.STATUS_FAILURE)
        val result = installResult(context.updateSession(), id, status) ?: return
        if (result == InstallResult.CONFIRM) {
            val prompt = intent.getParcelableExtra(Intent.EXTRA_INTENT, Intent::class.java)
            if (prompt != null) return AppUpdate.confirm(prompt)
            return AppUpdate.finish(context, InstallResult.FAILED)
        }
        AppUpdate.finish(context, result)
    }
}
