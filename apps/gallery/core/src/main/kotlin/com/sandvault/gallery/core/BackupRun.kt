package com.sandvault.gallery.core

import java.io.InputStream

/** The device's side of a backup: what is on it, and how to read it. */
interface MediaSource {
    /** Every picture and film on the device, newest first. */
    fun items(): List<MediaItem>

    /** The file's bytes, or null when it has gone since it was listed. */
    fun open(item: MediaItem): InputStream?

    /** A small JPEG of it for the vault's thumbnail, or null when none can be made. */
    fun thumbnail(item: MediaItem): ByteArray?
}

/** The server's side, as much of [VaultClient] as a backup uses. */
interface BackupTarget {
    fun held(items: List<MediaItem>, tzMinutes: Int): List<Boolean>
    fun upload(item: MediaItem, content: InputStream, thumb: ByteArray?, tzMinutes: Int)
}

/** How a run ended. */
data class BackupReport(
    /** Sent to the vault in this run. */
    val uploaded: Int,
    /** Found to be in the vault already, and noted. */
    val alreadyHeld: Int,
    /** Could not be sent; they are tried again next time. */
    val failed: Int,
    /** Still waiting when the run was told to stop. */
    val remaining: Int,
    /** The first failure's reason, for the owner to read. */
    val error: String? = null,
)

/**
 * One pass of the backup: everything the owner asked to keep that the vault
 * does not hold yet, oldest first, one file at a time.
 *
 * Oldest first so that an interrupted run leaves a gap at the recent end —
 * where the next run starts and where the owner is looking — rather than
 * holes scattered through the past.
 *
 * The [ledger] is updated as files are confirmed, and [saved] is called after
 * each change so the device can persist it; a run killed mid-way has lost
 * nothing it finished.
 */
class BackupRun(
    private val source: MediaSource,
    private val target: BackupTarget,
    private val ledger: Ledger,
    private val rules: BackupRules,
    private val tzMinutes: Int,
    private val saved: (Ledger) -> Unit = {},
    private val progress: (done: Int, total: Int, name: String) -> Unit = { _, _, _ -> },
    private val shouldStop: () -> Boolean = { false },
) {
    /** The files that would be considered, before the server is asked. */
    fun pending(): List<MediaItem> =
        source.items().filter { rules.wants(it) && it !in ledger }.sortedBy { it.takenMs }

    fun run(): BackupReport {
        val pending = pending()
        var uploaded = 0
        var held = 0
        var failed = 0
        var done = 0
        var error: String? = null

        for (page in pending.chunked(PAGE)) {
            if (shouldStop()) break
            val known = target.held(page, tzMinutes)
            for ((i, item) in page.withIndex()) {
                if (shouldStop()) return BackupReport(uploaded, held, failed, pending.size - done, error)
                progress(done, pending.size, item.name)
                if (known.getOrElse(i) { false }) {
                    held++
                    note(item)
                } else {
                    try {
                        val content = source.open(item)
                        if (content == null) {
                            // Deleted from the device since it was listed:
                            // nothing to keep, and nothing to try again.
                            done++
                            continue
                        }
                        content.use { target.upload(item, it, source.thumbnail(item), tzMinutes) }
                        uploaded++
                        note(item)
                    } catch (e: VaultException) {
                        // The vault locked, or was never set up: every file
                        // after this one would fail the same way.
                        if (e.locked || e.code == "NOT_SET_UP") throw e
                        failed++
                        if (error == null) error = "${item.name}: ${e.message}"
                    } catch (e: java.io.IOException) {
                        // The network went: stop, and let the next run resume.
                        failed++
                        return BackupReport(uploaded, held, failed, pending.size - done - 1, "${item.name}: ${e.message}")
                    }
                }
                done++
            }
        }
        return BackupReport(uploaded, held, failed, pending.size - done, error)
    }

    private fun note(item: MediaItem) {
        if (ledger.add(item)) saved(ledger)
    }

    companion object {
        /** How many files the server is asked about at once. */
        const val PAGE = 500
    }
}
