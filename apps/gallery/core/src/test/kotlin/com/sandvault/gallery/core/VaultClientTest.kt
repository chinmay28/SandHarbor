package com.sandvault.gallery.core

import com.sun.net.httpserver.HttpExchange
import com.sun.net.httpserver.HttpServer
import org.json.JSONObject
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Before
import org.junit.Test
import java.net.InetSocketAddress

/** A stand-in for the server: the same paths, answers and cookie. */
class VaultClientTest {
    private lateinit var server: HttpServer
    private lateinit var client: VaultClient
    private val seen = mutableListOf<Triple<String, String, String>>() // path, cookie, body
    private var uploadAnswer = """{"results":[{"name":"2026/12/a.jpg","ok":true}]}"""

    @Before
    fun start() {
        server = HttpServer.create(InetSocketAddress("127.0.0.1", 0), 0)
        fun route(path: String, handle: (HttpExchange, String) -> Pair<Int, String>) {
            server.createContext(path) { ex ->
                val body = ex.requestBody.readBytes().decodeToString()
                seen += Triple(ex.requestURI.path, ex.requestHeaders.getFirst("Cookie").orEmpty(), body)
                val (status, text) = handle(ex, body)
                val bytes = text.toByteArray()
                ex.sendResponseHeaders(status, bytes.size.toLong())
                ex.responseBody.use { it.write(bytes) }
            }
        }
        route("/api/vault") { ex, _ ->
            val open = ex.requestHeaders.getFirst("Cookie") == "sand_session=tok123"
            200 to """{"initialized":true,"unlocked":$open}"""
        }
        route("/api/vault/unlock") { ex, body ->
            if (JSONObject(body).getString("password") == "right") {
                ex.responseHeaders.add("Set-Cookie", "other=1; Path=/")
                ex.responseHeaders.add("Set-Cookie", "sand_session=tok123; Path=/; HttpOnly; SameSite=Strict")
                200 to """{"status":"unlocked"}"""
            } else {
                401 to """{"error":"wrong password","code":"WRONG_PASSWORD"}"""
            }
        }
        route("/api/gallery") { ex, _ ->
            if (ex.requestHeaders.getFirst("Cookie").isNullOrEmpty()) 401 to """{"error":"vault is locked","code":"LOCKED"}"""
            else 200 to """{"configured":true}"""
        }
        route("/api/gallery/uploads/check") { _, _ -> 200 to """{"held":[true,false]}""" }
        route("/api/gallery/uploads") { _, _ -> 201 to uploadAnswer }
        server.start()
        client = VaultClient("http://127.0.0.1:${server.address.port}")
    }

    @After
    fun stop() = server.stop(0)

    private val a = MediaItem("ref", "a \"b\".jpg", 5, 1_766_000_000_000, "Camera", false)

    @Test
    fun unlockingKeepsTheSessionAndSendsItAfter() {
        assertEquals(VaultClient.Status(initialized = true, unlocked = false), client.status())
        client.unlock("right")
        assertEquals("tok123", client.session)
        assertTrue(client.status().unlocked)
        assertTrue(client.gallerySetUp())
        assertEquals("sand_session=tok123", seen.last().second)
    }

    @Test
    fun aWrongPasswordIsNotALockedVault() {
        try {
            client.unlock("wrong")
            fail("a wrong password was accepted")
        } catch (e: VaultException) {
            assertEquals("WRONG_PASSWORD", e.code)
            assertEquals("wrong password", e.message)
            assertFalse(e.locked)
        }
        try {
            client.gallerySetUp()
            fail("a locked vault answered")
        } catch (e: VaultException) {
            assertTrue(e.locked)
        }
    }

    @Test
    fun theCheckSendsNameSizeAndDate() {
        client.session = "tok123"
        assertEquals(listOf(true, false), client.held(listOf(a, a.copy(name = "b.jpg")), 330))
        val body = JSONObject(seen.last().third)
        assertEquals(330, body.getInt("tz"))
        val first = body.getJSONArray("files").getJSONObject(0)
        assertEquals(a.name, first.getString("name"))
        assertEquals(5L, first.getLong("size"))
        assertEquals(a.takenMs, first.getLong("mod"))
        assertTrue(client.held(emptyList(), 0).isEmpty())
    }

    @Test
    fun anUploadIsOneMultipartFormWithItsDateAndThumbnail() {
        client.session = "tok123"
        client.upload(a, "hello".byteInputStream(), byteArrayOf(0x4a, 0x50), -480)
        val body = seen.last().third
        assertTrue(body, body.contains("name=\"tz\"\r\n\r\n-480\r\n"))
        assertTrue(body, body.contains("name=\"mod-0\"\r\n\r\n1766000000000\r\n"))
        assertTrue(body, body.contains("name=\"thumb-0\"; filename=\"thumb.jpg\"\r\nContent-Type: image/jpeg\r\n\r\nJP\r\n"))
        // A quote in a name cannot end the header it is written in.
        assertTrue(body, body.contains("name=\"files[]\"; filename=\"a %22b%22.jpg\""))
        assertTrue(body, body.contains("\r\n\r\nhello\r\n--"))
        assertTrue(body, body.trimEnd().endsWith("--"))

        client.upload(a, "hello".byteInputStream(), null, 0)
        assertFalse(seen.last().third.contains("thumb-0"))
    }

    @Test
    fun aFileTheVaultDidNotStoreIsAnError() {
        uploadAnswer = """{"results":[{"name":"a.jpg","ok":false,"error":"not enough clouds are reachable"}]}"""
        try {
            client.upload(a, "x".byteInputStream(), null, 0)
            fail("a failed upload passed for stored")
        } catch (e: VaultException) {
            assertEquals("not enough clouds are reachable", e.message)
            assertFalse(e.locked)
        }
    }
}
