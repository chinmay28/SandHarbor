package com.sandvault.gallery.core

/**
 * One picture or film on the device, as the backup sees it.
 *
 * [ref] is whatever the device needs to open it again — a content URI on
 * Android — and means nothing here. [folder] is the album the device files it
 * under ("Camera", "Screenshots", "WhatsApp Images"), which is what people
 * choose between when they say what to back up.
 */
data class MediaItem(
    val ref: String,
    val name: String,
    val size: Long,
    val takenMs: Long,
    val folder: String,
    val video: Boolean,
) {
    /**
     * What makes two sightings of a file the same file: its name, its size
     * and when it was taken. Not [ref], which a device hands out afresh after
     * a restore, and not [folder], so moving a picture between albums on the
     * phone does not send it again.
     */
    val key: String get() = "$name|$size|$takenMs"
}

/** What the owner asked for. */
data class BackupRules(
    val enabled: Boolean = false,
    val wifiOnly: Boolean = true,
    val chargingOnly: Boolean = false,
    val videos: Boolean = true,
    /** The device folders to back up; empty means only the camera's. */
    val folders: Set<String> = emptySet(),
) {
    /** Whether an item is one the owner wants kept. */
    fun wants(item: MediaItem): Boolean {
        if (item.video && !videos) return false
        if (item.name.isEmpty() || item.size <= 0 || item.takenMs <= 0) return false
        return if (folders.isEmpty()) item.folder in CAMERA_FOLDERS else item.folder in folders
    }

    /** Whether a backup may run right now, and if not, why. */
    fun blockedBy(now: Conditions): Blocked? = when {
        !enabled -> Blocked.OFF
        !now.online -> Blocked.OFFLINE
        wifiOnly && now.metered -> Blocked.METERED
        chargingOnly && !now.charging -> Blocked.NOT_CHARGING
        else -> null
    }

    companion object {
        /** What cameras call their folder. */
        val CAMERA_FOLDERS = setOf("Camera", "DCIM", "100ANDRO", "100MEDIA")
    }
}

/** What the device is doing at the moment a backup would run. */
data class Conditions(val online: Boolean, val metered: Boolean, val charging: Boolean)

enum class Blocked { OFF, OFFLINE, METERED, NOT_CHARGING }

/**
 * The files this device has already sent, so a backup asks the server only
 * about the ones it has not. It is a convenience and never the truth: the
 * server is asked before anything is sent (see [BackupRun]), so losing it —
 * a reinstall, cleared storage — costs a question, not a second copy.
 */
class Ledger(keys: Collection<String> = emptyList()) {
    private val sent = LinkedHashSet(keys)

    val size: Int get() = sent.size
    operator fun contains(item: MediaItem): Boolean = item.key in sent
    fun add(item: MediaItem): Boolean = sent.add(item.key)

    /** One key a line; a name cannot contain a newline. */
    fun encode(): String = sent.joinToString("\n")

    companion object {
        fun decode(text: String): Ledger = Ledger(text.lineSequence().filter { it.isNotBlank() }.toList())
    }
}
