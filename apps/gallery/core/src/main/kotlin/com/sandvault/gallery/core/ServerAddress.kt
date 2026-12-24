package com.sandvault.gallery.core

/**
 * Turns what somebody typed into the origin of a SAND Vault server.
 *
 * People type "192.168.1.20", "192.168.1.20:8123", "http://nas.local:8123/"
 * or the address of the gallery itself with "/gallery/" on the end. All of
 * those mean the same server, and the app wants one spelling of it: a scheme,
 * a host and a port, with no path.
 */
object ServerAddress {
    /** The port `sand serve` listens on unless told otherwise. */
    const val DEFAULT_PORT = 8123

    /** The normalized origin, or null when the text cannot be an address. */
    fun normalize(typed: String): String? {
        var text = typed.trim()
        if (text.isEmpty()) return null

        var scheme = "http"
        val sep = text.indexOf("://")
        if (sep >= 0) {
            scheme = text.substring(0, sep).lowercase()
            if (scheme != "http" && scheme != "https") return null
            text = text.substring(sep + 3)
        }

        // Anything after the host and port — "/gallery/", "/" — is dropped.
        val slash = text.indexOf('/')
        if (slash >= 0) text = text.substring(0, slash)
        if (text.isEmpty()) return null

        val host: String
        var port: Int? = null
        if (text.startsWith("[")) {
            // An IPv6 literal, [::1]:8123.
            val close = text.indexOf(']')
            if (close < 0) return null
            host = text.substring(0, close + 1)
            val rest = text.substring(close + 1)
            if (rest.isNotEmpty()) {
                if (!rest.startsWith(":")) return null
                port = rest.substring(1).toIntOrNull() ?: return null
            }
        } else {
            val colon = text.lastIndexOf(':')
            if (colon >= 0) {
                host = text.substring(0, colon)
                port = text.substring(colon + 1).toIntOrNull() ?: return null
            } else {
                host = text
            }
        }

        if (host.isEmpty() || host.any { it.isWhitespace() }) return null
        val p = port ?: if (scheme == "https") 443 else DEFAULT_PORT
        if (p !in 1..65535) return null

        val defaultForScheme = (scheme == "http" && p == 80) || (scheme == "https" && p == 443)
        return if (defaultForScheme) "$scheme://${host.lowercase()}" else "$scheme://${host.lowercase()}:$p"
    }

    /** The address of the gallery's page on a normalized origin. */
    fun galleryPage(origin: String): String = "$origin/gallery/"

    /**
     * Whether a URL the WebView is about to open belongs to the server. The
     * page it shows is handed the native bridge and the session, so anything
     * else is opened in the browser instead.
     */
    fun isOwn(url: String, origin: String?): Boolean {
        if (origin == null) return false
        return url == origin || url.startsWith("$origin/")
    }
}
