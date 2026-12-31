package com.sandvault.app.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class IncomingSharesTest {
    private var clock = 0L
    private val shares = IncomingShares<String>(armedForMs = 1_000) { clock }

    private fun entry(name: String) = IncomingShares.Entry(SharedItem(name, 3, "text/plain"), "content://$name")

    @Test
    fun `a share waits until the page arms it and opens a picker`() {
        val id = shares.offer(listOf(entry("a"), entry("b")))!!
        assertEquals(listOf("a", "b"), shares.pending()!!.items.map { it.name })
        // A picker the page opened for something else is the person's to choose in.
        assertNull(shares.claim())
        assertTrue(shares.arm(id))
        assertEquals(listOf("content://a", "content://b"), shares.claim())
        // Handed over once.
        assertNull(shares.pending())
        assertNull(shares.claim())
    }

    @Test
    fun `nothing shared is no share`() {
        assertNull(shares.offer(emptyList()))
        assertNull(shares.pending())
    }

    @Test
    fun `arming goes stale, and the share is still there to arm again`() {
        val id = shares.offer(listOf(entry("a")))!!
        assertTrue(shares.arm(id))
        clock += 1_001
        assertNull(shares.claim())
        assertEquals(id, shares.pending()!!.id)
        // The stale arming is spent: a picker right after is still an ordinary one.
        assertNull(shares.claim())
        assertTrue(shares.arm(id))
        clock += 1_000
        assertEquals(listOf("content://a"), shares.claim())
    }

    @Test
    fun `a newer share replaces the one waiting, armed or not`() {
        val old = shares.offer(listOf(entry("old")))!!
        assertTrue(shares.arm(old))
        val new = shares.offer(listOf(entry("new")))!!
        assertNull(shares.claim())
        assertFalse(shares.arm(old))
        assertEquals(new, shares.pending()!!.id)
        // Backing out of the old one's dialog does not lose the new one.
        shares.drop(old)
        assertEquals(new, shares.pending()!!.id)
    }

    @Test
    fun `dropping forgets it`() {
        val id = shares.offer(listOf(entry("a")))!!
        assertTrue(shares.arm(id))
        shares.drop(id)
        assertNull(shares.pending())
        assertNull(shares.claim())
        assertFalse(shares.arm(id))
    }

    @Test
    fun `the nudge never throws on a page without the bridge`() {
        // Checked as text: no JavaScript engine runs in these tests.
        assertTrue(IncomingShares.NUDGE.contains("window.sandApp"))
        assertTrue(IncomingShares.NUDGE.contains("typeof a.shared==='function'"))
        assertTrue(IncomingShares.NUDGE.startsWith("(function(){") && IncomingShares.NUDGE.endsWith("})()"))
    }

    @Test
    fun `shared text is named by its subject, else by when it came`() {
        assertEquals("Trip plan.txt", SharedText.fileName("Trip plan", "2026-12-31 14.05.09"))
        assertEquals("notes.txt", SharedText.fileName("notes.txt", "x"))
        assertEquals("first line.txt", SharedText.fileName("first line\nsecond", "x"))
        assertEquals("Shared text 2026-12-31 14.05.09.txt", SharedText.fileName(null, "2026-12-31 14.05.09"))
        assertEquals("Shared text now.txt", SharedText.fileName("  ", "now"))
        // Nothing of a path or a hidden name survives.
        assertEquals("passwd.txt", SharedText.fileName("../../etc/passwd", "x"))
        assertEquals("Shared text x.txt", SharedText.fileName("...", "x"))
    }
}
