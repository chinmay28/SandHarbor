package com.sandvault.gallery.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class ServerAddressTest {
    @Test
    fun everySpellingOfAServerIsOneOrigin() {
        val want = "http://192.168.1.20:8123"
        for (typed in listOf(
            "192.168.1.20", " 192.168.1.20:8123 ", "http://192.168.1.20:8123/",
            "http://192.168.1.20:8123/gallery/", "HTTP://192.168.1.20:8123/gallery/#/albums",
        )) {
            assertEquals(typed, want, ServerAddress.normalize(typed))
        }
    }

    @Test
    fun aSchemeDecidesThePortWhenNoneIsGiven() {
        assertEquals("https://vault.example.com", ServerAddress.normalize("https://Vault.Example.com/"))
        assertEquals("https://vault.example.com:8443", ServerAddress.normalize("https://vault.example.com:8443"))
        assertEquals("http://nas.local:8123", ServerAddress.normalize("http://nas.local"))
        assertEquals("http://nas.local", ServerAddress.normalize("nas.local:80"))
        assertEquals("http://[::1]:8123", ServerAddress.normalize("[::1]"))
        assertEquals("http://[fe80::1]:9000", ServerAddress.normalize("[fe80::1]:9000"))
    }

    @Test
    fun whatCannotBeAnAddressIsRefused() {
        for (typed in listOf("", "   ", "ftp://nas", "nas:port", "nas:0", "nas:70000", "my nas", "[::1", "[::1]x", "http:///x")) {
            assertNull(typed, ServerAddress.normalize(typed))
        }
    }

    @Test
    fun onlyTheServersOwnPagesAreItsOwn() {
        val origin = "http://nas.local:8123"
        assertEquals("http://nas.local:8123/gallery/", ServerAddress.galleryPage(origin))
        assertTrue(ServerAddress.isOwn("http://nas.local:8123/gallery/#/albums", origin))
        assertTrue(ServerAddress.isOwn(origin, origin))
        assertFalse(ServerAddress.isOwn("http://nas.local:81234/", origin))
        assertFalse(ServerAddress.isOwn("https://example.com/", origin))
        assertFalse(ServerAddress.isOwn("http://nas.local:8123/", null))
    }
}
