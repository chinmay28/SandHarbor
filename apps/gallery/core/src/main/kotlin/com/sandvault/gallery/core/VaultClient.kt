package com.sandvault.gallery.core

import org.json.JSONArray
import org.json.JSONObject
import java.io.IOException
import java.io.InputStream
import java.io.OutputStream
import java.net.HttpURLConnection
import java.net.URL

/** A request the server refused, with the reason it gave. */
class VaultException(val status: Int, val code: String, message: String) : IOException(message) {
    /** The session ended — the vault locked — and unlocking again will mend it. */
    val locked: Boolean get() = status == 401 && code != "WRONG_PASSWORD"
}

/**
 * The few things the app asks a SAND Vault server itself, rather than through
 * the page: opening a session with the vault's password, and backing a file
 * up through the gallery's upload endpoint.
 *
 * It holds the session cookie once [unlock] has succeeded; [session] is that
 * cookie's value, which the app also hands to its WebView so the page and the
 * backup are one session.
 */
class VaultClient(
    private val origin: String,
    private val connectTimeoutMs: Int = 15_000,
    private val readTimeoutMs: Int = 120_000,
) : BackupTarget {
    @Volatile
    var session: String? = null

    /** Whether there is a vault at the address, and whether this session is open. */
    data class Status(val initialized: Boolean, val unlocked: Boolean)

    fun status(): Status {
        val body = JSONObject(request("GET", "/api/vault"))
        return Status(body.optBoolean("initialized"), body.optBoolean("unlocked"))
    }

    /** Opens a session; throws [VaultException] for a wrong password. */
    fun unlock(password: String) {
        val conn = open("POST", "/api/vault/unlock")
        conn.doOutput = true
        conn.setRequestProperty("Content-Type", "application/json")
        conn.outputStream.use { it.write(JSONObject().put("password", password).toString().toByteArray()) }
        finish(conn)
        val cookie = conn.headerFields.entries
            .filter { it.key.equals("Set-Cookie", ignoreCase = true) }
            .flatMap { it.value }
            .firstOrNull { it.startsWith("$SESSION_COOKIE=") }
            ?: throw VaultException(conn.responseCode, "NO_SESSION", "the server opened no session")
        session = cookie.substringAfter('=').substringBefore(';')
    }

    /** Whether the gallery has been set up in this vault — a home folder chosen. */
    fun gallerySetUp(): Boolean = JSONObject(request("GET", "/api/gallery")).optBoolean("configured")

    /**
     * For each item, whether the vault already holds it where an upload would
     * file it. [tzMinutes] is the device's offset east of UTC, which decides
     * the month a picture taken near midnight belongs to.
     */
    override fun held(items: List<MediaItem>, tzMinutes: Int): List<Boolean> {
        if (items.isEmpty()) return emptyList()
        val files = JSONArray()
        for (item in items) {
            files.put(JSONObject().put("name", item.name).put("size", item.size).put("mod", item.takenMs))
        }
        val body = JSONObject().put("tz", tzMinutes).put("files", files).toString()
        val answer = JSONObject(request("POST", "/api/gallery/uploads/check", body)).optJSONArray("held")
        return List(items.size) { answer != null && answer.optBoolean(it) }
    }

    /**
     * Sends one file. The server files it under the gallery's upload root by
     * the year and month of [MediaItem.takenMs]; [thumb], when given, is the
     * JPEG the vault keeps as its thumbnail, so the picture has one before
     * any browser has seen it.
     *
     * The server never refuses a name that is taken — it stores a second
     * copy beside the first — so ask [held] before sending.
     */
    override fun upload(item: MediaItem, content: InputStream, thumb: ByteArray?, tzMinutes: Int) {
        val conn = open("POST", "/api/gallery/uploads")
        val form = Multipart()
        conn.doOutput = true
        conn.setRequestProperty("Content-Type", form.contentType)
        // Streamed: a film is not read into memory to be sent.
        conn.setChunkedStreamingMode(64 * 1024)
        conn.outputStream.use { out ->
            form.field(out, "tz", tzMinutes.toString())
            form.field(out, "mod-0", item.takenMs.toString())
            if (thumb != null) form.file(out, "thumb-0", "thumb.jpg", "image/jpeg", thumb.inputStream())
            form.file(out, "files[]", item.name, "application/octet-stream", content)
            form.end(out)
        }
        val body = JSONObject(finish(conn))
        val result = body.optJSONArray("results")?.optJSONObject(0)
            ?: throw VaultException(conn.responseCode, "NO_RESULT", "the server did not say what became of ${item.name}")
        if (!result.optBoolean("ok")) {
            throw VaultException(
                conn.responseCode,
                "UPLOAD_FAILED",
                result.optString("error").ifEmpty { "the vault did not store ${item.name}" },
            )
        }
    }

    private fun request(method: String, path: String, json: String? = null): String {
        val conn = open(method, path)
        if (json != null) {
            conn.doOutput = true
            conn.setRequestProperty("Content-Type", "application/json")
            conn.outputStream.use { it.write(json.toByteArray()) }
        }
        return finish(conn)
    }

    private fun open(method: String, path: String): HttpURLConnection {
        val conn = URL(origin + path).openConnection() as HttpURLConnection
        conn.requestMethod = method
        conn.connectTimeout = connectTimeoutMs
        conn.readTimeout = readTimeoutMs
        conn.instanceFollowRedirects = false
        conn.setRequestProperty("Accept", "application/json")
        session?.let { conn.setRequestProperty("Cookie", "$SESSION_COOKIE=$it") }
        return conn
    }

    /** Reads the answer, or throws what the server said was wrong. */
    private fun finish(conn: HttpURLConnection): String {
        try {
            val status = conn.responseCode
            val text = (if (status < 400) conn.inputStream else conn.errorStream)?.use { it.readBytes().decodeToString() } ?: ""
            if (status < 400) return text
            val parsed = runCatching { JSONObject(text) }.getOrNull()
            throw VaultException(
                status,
                parsed?.optString("code").orEmpty(),
                parsed?.optString("error")?.takeIf { it.isNotEmpty() } ?: "the server answered $status",
            )
        } finally {
            conn.disconnect()
        }
    }

    companion object {
        const val SESSION_COOKIE = "sand_session"
    }
}

/** Writes a multipart/form-data body a part at a time, straight to the wire. */
class Multipart(private val boundary: String = "sand-" + java.util.UUID.randomUUID()) {
    val contentType: String get() = "multipart/form-data; boundary=$boundary"

    fun field(out: OutputStream, name: String, value: String) {
        out.write("--$boundary\r\nContent-Disposition: form-data; name=\"${quote(name)}\"\r\n\r\n$value\r\n".toByteArray())
    }

    fun file(out: OutputStream, name: String, filename: String, type: String, content: InputStream) {
        out.write(
            ("--$boundary\r\nContent-Disposition: form-data; name=\"${quote(name)}\"; filename=\"${quote(filename)}\"\r\n" +
                "Content-Type: $type\r\n\r\n").toByteArray(),
        )
        content.copyTo(out, 64 * 1024)
        out.write("\r\n".toByteArray())
    }

    fun end(out: OutputStream) {
        out.write("--$boundary--\r\n".toByteArray())
    }

    /** A name inside a quoted header value: no quote, and no line of its own. */
    private fun quote(text: String): String =
        text.replace("\\", "\\\\").replace("\"", "%22").replace("\r", "%0D").replace("\n", "%0A")
}
