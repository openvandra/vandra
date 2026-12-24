package dev.vandra.android

import android.Manifest
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import java.io.File

internal fun needsRestart(started: Long, installed: Long) = installed > started

internal fun Context.freshTask() = Intent(this, MainActivity::class.java)
    .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TASK)

internal data class UpdateMarker(val target: Long, val time: Long) {
    private fun recent(now: Long) = time > 0 && now - time in 0..120_000L
    fun matches(code: Long, now: Long) = target == code && recent(now)
}

// Both receivers run on the main thread. Consume even a mismatched or expired
// marker so it cannot be used for a later, unrelated package replacement.
internal fun takeUpdateMarker(values: Map<String, *>, clear: () -> Boolean): UpdateMarker? {
    val target = values["target"] as? Long ?: return null
    val time = values["time"] as? Long ?: return null
    return if (clear()) UpdateMarker(target, time) else null
}

class UpdateReplaced : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        if (intent.action != Intent.ACTION_MY_PACKAGE_REPLACED) return
        with(context) {
            File(cacheDir, UpdateDownload.updatesDir).deleteRecursively()
            val store = updateStore()
            val marker = takeUpdateMarker(store.all) { store.edit().clear().commit() } ?: return
            val code = packageManager.getPackageInfo(packageName, 0).longVersionCode
            if (!marker.matches(code, System.currentTimeMillis())) return
            if (packageManager.getInstallSourceInfo(packageName).initiatingPackageName != packageName) return
            if (checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) return
            val manager = getSystemService(NotificationManager::class.java) ?: return
            val channel = NotificationChannel("updates", "App updates", NotificationManager.IMPORTANCE_HIGH)
            manager.createNotificationChannel(channel)
            val open = PendingIntent.getActivity(context, 0, freshTask(), PendingIntent.FLAG_IMMUTABLE)
            manager.notify(1, Notification.Builder(context, channel.id)
                .setSmallIcon(android.R.drawable.stat_sys_download_done)
                .setContentTitle("Vandra updated")
                .setContentText("Tap to open")
                .setContentIntent(open)
                .setAutoCancel(true)
                .build())
        }
    }
}
