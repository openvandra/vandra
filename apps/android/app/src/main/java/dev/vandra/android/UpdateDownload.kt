package dev.vandra.android

import android.content.Context
import android.content.pm.PackageInfo
import android.content.pm.PackageManager
import org.json.JSONObject
import java.io.File
import java.net.HttpURLConnection
import java.net.URL
import java.security.MessageDigest

internal object UpdateDownload {
    // manifestURL mirrors internal/node/selfupdate: the stable channel's
    // manifest, whose "android" file is this apk's.
    private const val manifestURL =
        "https://github.com/Bowl42/vandra-releases/releases/latest/download/stable.json"

    // The manifest is small; an apk is bounded so a bad URL cannot fill
    // the disk.
    private const val maxManifest = 1 shl 20
    private const val maxApk = 256L shl 20

    // updatesDir holds the one apk being installed, under the cache.
    internal const val updatesDir = "updates"

    data class Found(
        val version: String,
        val built: Long,
        val url: String,
        val sha256: String,
        val notes: String?,
    )

    fun fetchManifest(): Found? {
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

    fun verified(context: Context, found: Found): File {
        val apk = download(context, found)
        verifySignature(context, apk, found.built)
        return apk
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
            throw Exception("update digest mismatch")
        }
        return apk
    }

    // verifySignature fails unless the downloaded apk is signed as the
    // running app is: the same check the installer makes, made before the
    // user is sent to it.
    private fun verifySignature(context: Context, apk: File, code: Long) {
        val pm = context.packageManager
        val ours = signers(pm.getPackageInfo(context.packageName, PackageManager.GET_SIGNING_CERTIFICATES))
        val archive = pm.getPackageArchiveInfo(apk.path, PackageManager.GET_SIGNING_CERTIFICATES)
            ?: throw Exception("unreadable update")
        verifyIdentity(context.packageName, code, ours, archive.packageName, archive.longVersionCode, signers(archive))
    }

    internal fun verifyIdentity(
        name: String, code: Long, ours: Set<String>,
        apkName: String, apkCode: Long, apkSigners: Set<String>,
    ) {
        check(apkName == name && apkCode == code) {
            "Update does not match the release"
        }
        check(ours.isNotEmpty() && ours == apkSigners) { "Update not signed by Vandra" }
    }

    private fun signers(info: PackageInfo): Set<String> {
        val certs = info.signingInfo?.apkContentsSigners ?: return emptySet()
        val md = MessageDigest.getInstance("SHA-256")
        return certs.map { md.digest(it.toByteArray()).joinToString("") { b -> "%02x".format(b) } }.toSet()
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
}
