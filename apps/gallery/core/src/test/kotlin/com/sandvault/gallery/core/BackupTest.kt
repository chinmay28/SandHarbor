package com.sandvault.gallery.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Test
import java.io.ByteArrayInputStream
import java.io.IOException
import java.io.InputStream

private fun item(name: String, taken: Long = 1_000, folder: String = "Camera", video: Boolean = false, size: Long = 10) =
    MediaItem("content://$folder/$name", name, size, taken, folder, video)

class BackupRulesTest {
    @Test
    fun withNoFoldersChosenOnlyTheCameraIsKept() {
        val rules = BackupRules(enabled = true)
        assertTrue(rules.wants(item("a.jpg")))
        assertTrue(rules.wants(item("a.jpg", folder = "DCIM")))
        assertFalse(rules.wants(item("a.jpg", folder = "Screenshots")))
    }

    @Test
    fun chosenFoldersReplaceTheCamera() {
        val rules = BackupRules(enabled = true, folders = setOf("Screenshots", "WhatsApp Images"))
        assertTrue(rules.wants(item("a.png", folder = "Screenshots")))
        assertFalse(rules.wants(item("a.jpg", folder = "Camera")))
    }

    @Test
    fun filmsAreLeftOutWhenAskedAndBrokenRowsAlways() {
        assertFalse(BackupRules(videos = false).wants(item("a.mp4", video = true)))
        assertTrue(BackupRules(videos = true).wants(item("a.mp4", video = true)))
        assertFalse(BackupRules().wants(item("", folder = "Camera")))
        assertFalse(BackupRules().wants(item("a.jpg", size = 0)))
        assertFalse(BackupRules().wants(item("a.jpg", taken = 0)))
    }

    @Test
    fun aRunWaitsForTheConditionsTheOwnerSet() {
        val wifi = Conditions(online = true, metered = false, charging = false)
        val mobile = wifi.copy(metered = true)
        assertEquals(Blocked.OFF, BackupRules().blockedBy(wifi))
        assertNull(BackupRules(enabled = true).blockedBy(wifi))
        assertEquals(Blocked.OFFLINE, BackupRules(enabled = true).blockedBy(wifi.copy(online = false)))
        assertEquals(Blocked.METERED, BackupRules(enabled = true).blockedBy(mobile))
        assertNull(BackupRules(enabled = true, wifiOnly = false).blockedBy(mobile))
        assertEquals(Blocked.NOT_CHARGING, BackupRules(enabled = true, chargingOnly = true).blockedBy(wifi))
        assertNull(BackupRules(enabled = true, chargingOnly = true).blockedBy(wifi.copy(charging = true)))
    }
}

class LedgerTest {
    @Test
    fun aFileIsTheSameFileWhereverTheDeviceKeepsIt() {
        val ledger = Ledger()
        assertTrue(ledger.add(item("a.jpg", folder = "Camera")))
        assertFalse(ledger.add(item("a.jpg", folder = "Favourites")))
        assertTrue(item("a.jpg", folder = "Elsewhere") in ledger)
        assertFalse(item("a.jpg", taken = 2_000) in ledger)
        assertFalse(item("a.jpg", size = 11) in ledger)
    }

    @Test
    fun itSurvivesBeingWrittenDown() {
        val ledger = Ledger()
        ledger.add(item("a|b.jpg"))
        ledger.add(item("c.jpg", taken = 5))
        val back = Ledger.decode(ledger.encode() + "\n\n")
        assertEquals(2, back.size)
        assertTrue(item("a|b.jpg") in back)
        assertEquals(0, Ledger.decode("").size)
    }
}

private class FakeSource(val all: MutableList<MediaItem>, val gone: Set<String> = emptySet()) : MediaSource {
    override fun items() = all.toList()
    override fun open(item: MediaItem): InputStream? =
        if (item.name in gone) null else ByteArrayInputStream(item.name.toByteArray())
    override fun thumbnail(item: MediaItem): ByteArray? = if (item.video) null else byteArrayOf(1)
}

private class FakeTarget(val heldNames: Set<String> = emptySet()) : BackupTarget {
    val uploads = mutableListOf<String>()
    val thumbs = mutableListOf<Boolean>()
    val asked = mutableListOf<Int>()
    var failOn: Map<String, Exception> = emptyMap()

    override fun held(items: List<MediaItem>, tzMinutes: Int): List<Boolean> {
        asked += items.size
        return items.map { it.name in heldNames }
    }

    override fun upload(item: MediaItem, content: InputStream, thumb: ByteArray?, tzMinutes: Int) {
        failOn[item.name]?.let { throw it }
        assertEquals(item.name, content.readBytes().decodeToString())
        uploads += item.name
        thumbs += thumb != null
    }
}

class BackupRunTest {
    private val rules = BackupRules(enabled = true)

    @Test
    fun itSendsWhatTheVaultLacksOldestFirst() {
        val source = FakeSource(mutableListOf(item("c.jpg", 300), item("a.jpg", 100), item("b.mp4", 200, video = true), item("s.png", 50, "Screenshots")))
        val target = FakeTarget(heldNames = setOf("a.jpg"))
        val ledger = Ledger()
        var saves = 0
        val seen = mutableListOf<String>()
        val report = BackupRun(source, target, ledger, rules, 60, saved = { saves++ }, progress = { done, total, name -> seen += "$done/$total $name" }).run()

        assertEquals(BackupReport(uploaded = 2, alreadyHeld = 1, failed = 0, remaining = 0), report)
        assertEquals(listOf("b.mp4", "c.jpg"), target.uploads)
        assertEquals(listOf(false, true), target.thumbs)
        assertEquals(listOf("0/3 a.jpg", "1/3 b.mp4", "2/3 c.jpg"), seen)
        assertEquals(3, ledger.size)
        assertEquals(3, saves)

        // A second run has nothing to ask about, and asks nothing.
        val again = FakeTarget()
        assertEquals(BackupReport(0, 0, 0, 0), BackupRun(source, again, ledger, rules, 60).run())
        assertTrue(again.asked.isEmpty())
    }

    @Test
    fun aFileTheVaultRefusesIsTriedAgainNextTimeAndTheRestStillGo() {
        val source = FakeSource(mutableListOf(item("a.jpg", 1), item("b.jpg", 2), item("c.jpg", 3)))
        val target = FakeTarget().apply { failOn = mapOf("b.jpg" to VaultException(201, "UPLOAD_FAILED", "no room")) }
        val ledger = Ledger()
        val report = BackupRun(source, target, ledger, rules, 0).run()
        assertEquals(BackupReport(uploaded = 2, alreadyHeld = 0, failed = 1, remaining = 0, error = "b.jpg: no room"), report)
        assertFalse(item("b.jpg", 2) in ledger)
        assertEquals(listOf(item("b.jpg", 2)), BackupRun(source, target, ledger, rules, 0).pending())
    }

    @Test
    fun aLostNetworkStopsTheRunWhereItIs() {
        val source = FakeSource(mutableListOf(item("a.jpg", 1), item("b.jpg", 2), item("c.jpg", 3)))
        val target = FakeTarget().apply { failOn = mapOf("b.jpg" to IOException("connection reset")) }
        val report = BackupRun(source, target, Ledger(), rules, 0).run()
        assertEquals(BackupReport(uploaded = 1, alreadyHeld = 0, failed = 1, remaining = 1, error = "b.jpg: connection reset"), report)
        assertEquals(listOf("a.jpg"), target.uploads)
    }

    @Test
    fun aLockedVaultIsTheCallersToMend() {
        val source = FakeSource(mutableListOf(item("a.jpg", 1)))
        val target = FakeTarget().apply { failOn = mapOf("a.jpg" to VaultException(401, "LOCKED", "vault is locked")) }
        try {
            BackupRun(source, target, Ledger(), rules, 0).run()
            fail("a locked vault was swallowed")
        } catch (e: VaultException) {
            assertTrue(e.locked)
        }
    }

    @Test
    fun aFileDeletedSinceItWasListedIsPassedOver() {
        val source = FakeSource(mutableListOf(item("a.jpg", 1), item("b.jpg", 2)), gone = setOf("a.jpg"))
        val target = FakeTarget()
        assertEquals(BackupReport(1, 0, 0, 0), BackupRun(source, target, Ledger(), rules, 0).run())
        assertEquals(listOf("b.jpg"), target.uploads)
    }

    @Test
    fun itStopsWhenToldAndSaysWhatIsLeft() {
        val source = FakeSource(mutableListOf(item("a.jpg", 1), item("b.jpg", 2), item("c.jpg", 3)))
        val target = FakeTarget()
        val report = BackupRun(source, target, Ledger(), rules, 0, shouldStop = { target.uploads.size >= 1 }).run()
        assertEquals(BackupReport(uploaded = 1, alreadyHeld = 0, failed = 0, remaining = 2), report)
    }

    @Test
    fun theServerIsAskedInPages() {
        val many = MutableList(BackupRun.PAGE + 3) { item("p$it.jpg", it + 1L) }
        val target = FakeTarget(heldNames = many.map { it.name }.toSet())
        val report = BackupRun(FakeSource(many), target, Ledger(), rules, 0).run()
        assertEquals(listOf(BackupRun.PAGE, 3), target.asked)
        assertEquals(many.size, report.alreadyHeld)
    }
}
