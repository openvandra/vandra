package dev.vandra.android

import android.content.Context
import android.content.Intent
import android.content.pm.PackageInfo
import android.content.pm.PackageManager
import androidx.core.content.FileProvider
import org.json.JSONObject
import java.io.File
import java.net.HttpURLConnection
import java.net.URL
import java.security.MessageDigest
import java.util.concurrent.Executors

// AppUpdate checks the stable channel's release manifest for a newer
// Vandra apk and, when asked, downloads it and hands it to the system
// installer. The installer only replaces Vandra with an apk signed as the
// one installed is, and AppUpdate checks the same before it offers one, so
// a tampered manifest cannot install a foreign build. The page drives it
// over the shell bridge and hears each state back as a "kind":"app" event.
object AppUpdate {
    // manifestURL mirrors internal/node/selfupdate: the stable channel's
    // manifest, whose "android" file is this apk's.
    private const val manifestURL =
        "https://github.com/Bowl42/vandra-releases/releases/latest/download/stable.json"

    // The manifest is small; an apk is bounded so a bad URL cannot fill
    // the disk.
    private const val maxManifest = 1 shl 20
    private const val maxApk = 256L shl 20

    // updatesDir holds the one apk being installed, under the cache.
    private const val updatesDir = "updates"

    // authoritySuffix names the FileProvider in the manifest.
    const val AUTHORITY_SUFFIX = ".updates"

    private val io = Executors.newSingleThreadExecutor()

    // script tells the page this shell installs its own updates, and the
    // version it runs, before it loads.
    fun script(version: String, code: Long) =
        "window.vandraApp = {\"version\":${jsonString(version)},\"code\":$code};"

    // check fetches the manifest and tells report whether a newer apk is
    // offered.
    fun check(context: Context, report: (String) -> Unit) = io.execute {
        try {
            val found = fetchManifest()
            report(
                if (found != null && found.built > installedCode(context)) {
                    event(context, "available", found.version, found.notes, null)
                } else {
                    event(context, "current", null, null, null)
                },
            )
        } catch (e: Exception) {
            report(event(context, "error", null, null, e.message ?: "check failed"))
        }
    }

    // install downloads the offered apk and opens the system installer.
    fun install(context: Context, report: (String) -> Unit) = io.execute {
        try {
            val found = fetchManifest()
            if (found == null || found.built <= installedCode(context)) {
                report(event(context, "current", null, null, null))
                return@execute
            }
            report(event(context, "downloading", found.version, found.notes, null))
            val apk = download(context, found)
            verifySignature(context, apk)
            launchInstall(context, apk)
            report(event(context, "ready", found.version, found.notes, null))
        } catch (e: Exception) {
            report(event(context, "error", null, null, e.message ?: "update failed"))
        }
    }

    private data class Found(
        val version: String,
        val built: Long,
        val url: String,
        val sha256: String,
        val notes: String?,
    )

    private fun fetchManifest(): Found? {
        val body = read(URL(manifestURL), maxManifest).toString(Charsets.UTF_8)
        // The envelope's manifest is base64-encoded JSON, as its Ed25519
        // signature covers; the apk's own signature is the install gate, so
        // the bytes are read here without verifying that signature again.
        val signed = java.util.Base64.getDecoder().decode(JSONObject(body).getString("manifest"))
        val manifest = JSONObject(String(signed, Charsets.UTF_8))
        val apk = manifest.getJSONObject("files").optJSONObject("android") ?: return null
        val url = apk.getString("url")
        if (!url.startsWith("https://")) return null
        val notes = manifest.optString("notes").takeIf { it.startsWith("https://") }
        return Found(manifest.getString("version"), manifest.getLong("built"), url, apk.getString("sha256").lowercase(), notes)
    }

    private fun download(context: Context, found: Found): File {
        val dir = File(context.cacheDir, updatesDir).apply { mkdirs() }
        dir.listFiles()?.forEach { it.delete() }
        val apk = File(dir, "Vandra.apk")
        val digest = MessageDigest.getInstance("SHA-256")
        val conn = URL(found.url).openConnection() as HttpURLConnection
        try {
            conn.connectTimeout = 15000
            conn.readTimeout = 30000
            if (conn.responseCode != 200) throw Exception("update HTTP ${conn.responseCode}")
            conn.inputStream.use { input ->
                apk.outputStream().use { out ->
                    val buf = ByteArray(1 shl 16)
                    var total = 0L
                    while (true) {
                        val n = input.read(buf)
                        if (n < 0) break
                        total += n
                        if (total > maxApk) throw Exception("update too large")
                        digest.update(buf, 0, n)
                        out.write(buf, 0, n)
                    }
                }
            }
        } finally {
            conn.disconnect()
        }
        val got = digest.digest().joinToString("") { "%02x".format(it) }
        if (got != found.sha256) {
            apk.delete()
            throw Exception("update digest mismatch")
        }
        return apk
    }

    // verifySignature fails unless the downloaded apk is signed as the
    // running app is: the same check the installer makes, made before the
    // user is sent to it.
    private fun verifySignature(context: Context, apk: File) {
        val pm = context.packageManager
        val ours = signers(pm.getPackageInfo(context.packageName, PackageManager.GET_SIGNING_CERTIFICATES))
        val archive = pm.getPackageArchiveInfo(apk.path, PackageManager.GET_SIGNING_CERTIFICATES)
            ?: run { apk.delete(); throw Exception("unreadable update") }
        if (ours.isEmpty() || ours != signers(archive)) {
            apk.delete()
            throw Exception("update not signed by Vandra")
        }
    }

    private fun signers(info: PackageInfo): Set<String> {
        val certs = info.signingInfo?.apkContentsSigners ?: return emptySet()
        val md = MessageDigest.getInstance("SHA-256")
        return certs.map { md.digest(it.toByteArray()).joinToString("") { b -> "%02x".format(b) } }.toSet()
    }

    private fun launchInstall(context: Context, apk: File) {
        val uri = FileProvider.getUriForFile(context, context.packageName + AUTHORITY_SUFFIX, apk)
        context.startActivity(
            Intent(Intent.ACTION_VIEW).apply {
                setDataAndType(uri, "application/vnd.android.package-archive")
                addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_ACTIVITY_NEW_TASK)
            },
        )
    }

    private fun read(url: URL, max: Int): ByteArray {
        val conn = url.openConnection() as HttpURLConnection
        try {
            conn.connectTimeout = 15000
            conn.readTimeout = 30000
            if (conn.responseCode != 200) throw Exception("manifest HTTP ${conn.responseCode}")
            conn.inputStream.use { input ->
                val out = java.io.ByteArrayOutputStream()
                val buf = ByteArray(1 shl 14)
                while (true) {
                    val n = input.read(buf)
                    if (n < 0) break
                    if (out.size() + n > max) throw Exception("manifest too large")
                    out.write(buf, 0, n)
                }
                return out.toByteArray()
            }
        } finally {
            conn.disconnect()
        }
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
